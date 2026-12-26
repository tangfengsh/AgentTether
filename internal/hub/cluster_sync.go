package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agenttether/internal/protocol"
)

const (
	replicaRoute     = "/v1/hub-pair/exchange"
	replicaLimit     = 24 << 20
	replicaPageRows  = 256
	replicaPageBytes = 768 << 10
)

// ClusterOptions is only used for an explicitly paired home and office Hub.
// The office initiates the exchange, including when it has no inbound access.
type ClusterOptions struct {
	Node, Key, WorkerIdentity    string
	HomeWorker, OfficeWorker     string
	HomeWeb, OfficeWeb           string
	OfficeLAN, OfficeCertificate string
	PeerCA                       []byte
}

type hubCluster struct {
	options           ClusterOptions
	pair              protocol.HubPair
	tables            map[string]replicaTable
	client            *http.Client
	secret            [32]byte
	browserKey        []byte
	lastSync          atomic.Int64
	peerSQLiteWriteAt atomic.Int64
	peerCheckpointAt  int64 // guarded by exchange
	peerReadAt        atomic.Int64
	join              hubJoinWindowState
	peerSpaces        atomic.Bool
	peerWorkflows     atomic.Bool
	peerBots          atomic.Bool
	peerTeams         atomic.Bool
	peerMembers       atomic.Bool
	peerSkills        atomic.Bool
	peerSkillCenter   atomic.Bool
	exchange          sync.Mutex
	outbound          replicaWindow // office only, guarded by exchange
	// The peer has durably applied these rows. Only deletion of our local
	// copies is deferred. Losing this state permits a harmless replay.
	pendingAck   int64 // guarded by exchange
	pendingSince time.Time
	workersMu    sync.Mutex
	standby      map[string]time.Time
	takeovers    map[string]time.Time
	peerWorkers  map[string]bool
}

// Keep the wire limit fixed. A slow primary can drain its backlog in smaller
// transactions, leaving the single SQLite writer available between pages.
type replicaWindow struct {
	rows, fast int
}

func (w replicaWindow) limit() int {
	if w.rows == 0 {
		return replicaPageRows
	}
	return w.rows
}

func (w *replicaWindow) backoff(sent int, heldMS int64) {
	w.fast = 0
	if sent == 0 {
		return
	}
	// Aim for about one second of writer time. For a transport timeout the
	// actual cost is unknown, so halve the page and retry the same checkpoint.
	rows := sent / 2
	if heldMS > 0 {
		// A completed commit also pays a fixed disk flush cost. Repeated
		// slow flushes must not force one transaction per change during
		// catch-up. Timeouts can still shrink below this floor.
		rows = max(min(w.limit(), 8), int(int64(sent)*1000/heldMS))
	}
	w.rows = max(1, rows)
}

func (w *replicaWindow) success(sent int, elapsed time.Duration) {
	if sent == 0 || w.limit() == replicaPageRows {
		return
	}
	if elapsed > 2*time.Second {
		w.fast = 0
		return
	}
	w.fast++
	if w.fast >= 3 {
		w.rows = min(replicaPageRows, w.limit()*2)
		w.fast = 0
	}
}

type replicaExchange struct {
	Bots            bool                   `json:"bots,omitempty"`
	SkillReports    map[string]skillReport `json:"skillReports,omitempty"`
	Pair            string                 `json:"pair"`
	Node            string                 `json:"node"`
	Through         int64                  `json:"through"`
	Changes         []replicaChange        `json:"changes,omitempty"`
	Workers         []string               `json:"workers,omitempty"`
	Spaces          bool                   `json:"spaces,omitempty"`
	Teams           bool                   `json:"teams,omitempty"`
	Workflows       bool                   `json:"workflows,omitempty"`
	Skills          bool                   `json:"skills,omitempty"`
	Members         bool                   `json:"members,omitempty"`
	SkillCenter     bool                   `json:"skillCenter,omitempty"`
	Backlog         int64                  `json:"backlog,omitempty"`
	Checkpoint      *sqliteCheckpoint      `json:"checkpoint,omitempty"`
	SlowRead        *slowRead              `json:"slowRead,omitempty"`
	SlowSQLiteWrite *slowSQLiteWrite       `json:"slowSQLiteWrite,omitempty"`
}

func canonicalClusterURL(raw string) bool {
	value, err := protocol.Origin(raw)
	return err == nil && value == raw && len(value) <= 512
}

// ConfigureCluster runs at startup before the listeners are created.
func (s *Server) ConfigureCluster(ctx context.Context, options ClusterOptions) error {
	if options.Node == "" && options.Key == "" && options.WorkerIdentity == "" && options.HomeWorker == "" && options.OfficeWorker == "" && options.HomeWeb == "" && options.OfficeWeb == "" && len(options.PeerCA) == 0 {
		return nil
	}
	if s.cluster != nil {
		return errors.New("a Hub pair is already configured")
	}
	key, err := protocol.Decode(options.Key)
	if !protocol.ValidHubNode(options.Node) || err != nil || len(key) != 32 || protocol.Encode(key) != options.Key {
		return errors.New("configure a primary or standby Hub and a separate 32-byte Hub pair key")
	}
	if !canonicalClusterURL(options.WorkerIdentity) || !canonicalClusterURL(options.HomeWeb) || !canonicalClusterURL(options.OfficeWeb) ||
		options.HomeWeb == options.OfficeWeb ||
		(options.Node == protocol.OfficeHub && options.WorkerIdentity != s.origin) {
		return errors.New("invalid Hub pair HTTPS addresses or original Hub identity")
	}
	secret := sha256.Sum256(key)
	browserKey := hmac.New(sha256.New, key)
	browserKey.Write([]byte("AgentTether browser handoff v1"))
	pair := protocol.HubPair{
		ID:           protocol.Encode(secret[:]),
		HomeWorker:   options.HomeWorker,
		OfficeWorker: options.OfficeWorker,
	}
	if err := pair.Validate(options.WorkerIdentity); err != nil {
		return err
	}
	if options.Node == protocol.HomeHub {
		if err := (protocol.WorkerEndpoints{LAN: options.OfficeLAN}).Validate(options.WorkerIdentity); err != nil {
			return fmt.Errorf("configure standby Hub LAN route: %w", err)
		}
		options.OfficeCertificate, err = workerInvitationCertificate([]byte(options.OfficeCertificate))
		if err != nil {
			return fmt.Errorf("configure standby Hub certificate: %w", err)
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if len(options.PeerCA) > 0 {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(options.PeerCA) {
			return errors.New("invalid Hub pair CA")
		}
		tr.TLSClientConfig.RootCAs = roots
	}
	// One immutable content row can exceed the normal page size. Allow the
	// public ingress time to stream that row before retrying the same checkpoint.
	client := &http.Client{Transport: tr, Timeout: 110 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	tables, err := openReplica(ctx, s.db, pair.ID, options.Node)
	if err != nil {
		return fmt.Errorf("configure Hub pair storage: %w", err)
	}
	c := &hubCluster{options: options, pair: pair, client: client, secret: secret, browserKey: browserKey.Sum(nil), tables: tables,
		standby: make(map[string]time.Time), takeovers: make(map[string]time.Time)}
	var spacesEnabled bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hub_cluster_spaces WHERE id=1)").Scan(&spacesEnabled); err != nil {
		return err
	}
	c.peerSpaces.Store(spacesEnabled)
	var workflowsEnabled bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hub_cluster_workflows)").Scan(&workflowsEnabled); err != nil {
		return err
	}
	c.peerWorkflows.Store(workflowsEnabled)
	var botsEnabled bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hub_cluster_bots WHERE id=1)").Scan(&botsEnabled); err != nil {
		return err
	}
	c.peerBots.Store(botsEnabled)
	var members bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hub_cluster_members)").Scan(&members); err != nil {
		return err
	}
	c.peerMembers.Store(members)
	var skillsEnabled bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hub_cluster_skills WHERE id=1)").Scan(&skillsEnabled); err != nil {
		return err
	}
	c.peerSkills.Store(skillsEnabled)
	s.cluster = c
	return nil
}

func (s *Server) workerIdentity() string {
	if s.cluster != nil {
		return s.cluster.options.WorkerIdentity
	}
	return s.origin
}

func (s *Server) clusterProfile() *protocol.HubProfile {
	c := s.cluster
	if c == nil {
		return nil
	}
	return &protocol.HubProfile{ID: c.pair.ID, Home: c.options.HomeWeb, Office: c.options.OfficeWeb, Node: c.options.Node}
}

func (s *Server) readReplicaExchange(ctx context.Context) (replicaExchange, error) {
	c := s.cluster
	x := replicaExchange{Pair: c.pair.ID, Node: c.options.Node, Spaces: true, Teams: true, Workflows: true, Bots: true, Members: true, Skills: true, SkillCenter: true}
	if c.options.Node == protocol.HomeHub {
		x.SlowSQLiteWrite = s.lastSlowSQLiteWrite.Load()
		x.SlowRead = s.lastSlowRead.Load()
		x.Checkpoint = s.storage.last.Load()
	}
	s.mu.Lock()
	for id, v := range s.skillReports {
		if time.Now().UnixMilli()-v.Seen < 30000 || v.Expires > time.Now().UnixMilli() {
			if x.SkillReports == nil {
				x.SkillReports = map[string]skillReport{}
			}
			x.SkillReports[id] = v
		}
	}
	for device := range s.online {
		x.Workers = append(x.Workers, device)
	}
	s.mu.Unlock()
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return x, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "SELECT received, COALESCE((SELECT seq FROM sqlite_sequence WHERE name='hub_cluster_log'),0)-MAX(acknowledged,?) FROM hub_cluster_state WHERE id=1", c.pendingAck).Scan(&x.Through, &x.Backlog); err != nil {
		return x, err
	}
	limit := c.outbound.limit()
	byteLimit := replicaPageBytes * limit / replicaPageRows
	rows, err := tx.QueryContext(ctx, "SELECT seq,stamp,table_name,row_key,body FROM hub_cluster_log WHERE seq>? ORDER BY seq LIMIT ?", c.pendingAck, limit)
	if err != nil {
		return x, err
	}
	defer rows.Close()
	var size int
	for rows.Next() {
		var change replicaChange
		var body sql.NullString
		if err := rows.Scan(&change.Seq, &change.Stamp, &change.Table, &change.Key, &body); err != nil {
			return x, err
		}
		// Older peers cannot distinguish a partly seeded workflow from a plain task.
		if !c.peerWorkflows.Load() && change.Table == "tasks" && workflowTaskKey(change.Key) {
			break
		}
		size += len(change.Key) + len(body.String) + 128
		if size > byteLimit && len(x.Changes) > 0 {
			break
		}
		if body.Valid {
			change.Body = json.RawMessage(body.String)
		}
		x.Changes = append(x.Changes, change)
	}
	return x, rows.Err()
}

func (s *Server) applyReplicaExchange(ctx context.Context, x replicaExchange) error {
	c := s.cluster
	if x.Pair != c.pair.ID || !protocol.ValidHubNode(x.Node) || x.Node == c.options.Node || x.Through < 0 || len(x.Changes) > replicaPageRows || len(x.Workers) > 4096 {
		return errors.New("unexpected Hub pair exchange")
	}
	workers := make(map[string]bool, len(x.Workers))
	for _, device := range x.Workers {
		if !protocol.ValidDeviceID(device) {
			return errors.New("invalid replicated Worker presence")
		}
		workers[device] = true
	}
	if x.Through < c.pendingAck {
		return errors.New("peer checkpoint is incompatible with the local database")
	}
	// A small acknowledgement alone used to require a flush on the primary
	// every time a Worker produced output. Retain the log and combine cleanup
	// with the next real exchange. Never delay applying incoming changes.
	if len(x.Changes) == 0 && x.Spaces == c.peerSpaces.Load() && x.Workflows == c.peerWorkflows.Load() && x.Bots == c.peerBots.Load() && x.Skills == c.peerSkills.Load() && x.Members == c.peerMembers.Load() {
		var acked, issued int64
		if err := s.reader().QueryRowContext(ctx, `SELECT acknowledged, COALESCE(
			(SELECT seq FROM sqlite_sequence WHERE name='hub_cluster_log'),0) FROM hub_cluster_state WHERE id=1`).Scan(&acked, &issued); err != nil {
			return err
		}
		if x.Through < acked || x.Through > issued {
			return errors.New("peer checkpoint is incompatible with the local database")
		}
		previous := c.pendingAck
		if x.Through == acked || c.deferCleanup(acked, x.Through) {
			if c.pendingAck > previous {
				s.storage.batched.Add(1)
			}
			c.peerTeams.Store(x.Teams)
			c.peerSkillCenter.Store(x.SkillCenter)
			s.mergeSkillReports(x.SkillReports)
			s.recordPeerPresence(workers)
			return nil
		}
	}
	if err := s.writeReplicaChanges(ctx, x); err != nil {
		return err
	}
	c.pendingAck = 0
	c.pendingSince = time.Time{}
	c.peerSkillCenter.Store(x.SkillCenter)
	s.mergeSkillReports(x.SkillReports)
	s.recordPeerPresence(workers)
	for _, change := range x.Changes {
		switch change.Table {
		case "spaces", "device_spaces":
			s.overview.spaces.Add(1)
			s.presenceChanged()
		case "devices", "device_reply_inbox", "device_session_deletes":
			s.presenceChanged()
		case "observed_sessions", "observed_session_titles", "observed_session_sources", "observed_events", "session_deletions":
			s.overview.sessions.Add(1)
		case "task_approvals", "observed_approvals", "desktop_decisions":
			s.overview.approvals.Add(1)
		case "tasks", "workflow_runs", "workflow_steps", "task_events":
			s.dataChanged()
		}
	}
	return nil
}

func (c *hubCluster) deferCleanup(acked, through int64) bool {
	if c.options.Node != protocol.HomeHub || through-acked >= 64 {
		return false
	}
	if c.pendingAck == 0 {
		c.pendingSince = time.Now()
	} else if time.Since(c.pendingSince) >= 12*time.Second {
		return false
	}
	c.pendingAck = through
	return true
}

// Keep the single writer's timing independent of Worker presence locks.
func (s *Server) writeReplicaChanges(ctx context.Context, x replicaExchange) error {
	c := s.cluster
	batch := &sqliteBatchTiming{Items: len(x.Changes)}
	tx, finish, err := s.beginSQLiteBatch(ctx, "cluster_apply", batch)
	if err != nil {
		return err
	}
	defer finish()
	var receiving, acknowledged, issued int64
	if err = tx.QueryRowContext(ctx, "SELECT received,acknowledged,COALESCE((SELECT seq FROM sqlite_sequence WHERE name='hub_cluster_log'),0) FROM hub_cluster_state WHERE id=1").Scan(&receiving, &acknowledged, &issued); err != nil {
		return err
	}
	if x.Through > issued || x.Through < acknowledged {
		return errors.New("peer checkpoint is incompatible with the local database")
	}
	c.peerTeams.Store(x.Teams)
	if _, err = tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE hub_cluster_state SET applying=1 WHERE id=1"); err != nil {
		return err
	}
	if x.Spaces && !c.peerSpaces.Load() {
		if err := enableSpaceReplication(ctx, tx, c); err != nil {
			return err
		}
	}
	if x.Workflows && !c.peerWorkflows.Load() {
		if err := enableWorkflowReplication(ctx, tx, c); err != nil {
			return err
		}
	} else if !x.Workflows && c.peerWorkflows.Load() {
		return errors.New("peer no longer supports synchronized workflows")
	}
	if x.Bots && !c.peerBots.Load() {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_cluster_bots(id) VALUES(1)"); err != nil {
			return err
		}
		if err := seedReplicaTable(ctx, tx, c.tables["device_bot_dispatch"], c.options.Node); err != nil {
			return err
		}
	} else if !x.Bots && c.peerBots.Load() {
		return errors.New("peer no longer supports Bot assignments")
	}
	if x.Members && !c.peerMembers.Load() {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_cluster_members(id) VALUES(1)"); err != nil {
			return err
		}
		if c.options.Node == protocol.HomeHub {
			for _, spec := range replicaTables {
				if spec.member {
					if err := seedReplicaTable(ctx, tx, c.tables[spec.name], c.options.Node); err != nil {
						return err
					}
				}
			}
		}
	} else if !x.Members && c.peerMembers.Load() {
		return errors.New("peer no longer supports member authorization")
	}
	if x.Skills && !c.peerSkills.Load() {
		if err := enableSkillReplication(ctx, tx, c); err != nil {
			return err
		}
	} else if !x.Skills && c.peerSkills.Load() {
		return errors.New("peer no longer supports synchronized Skills")
	}
	changedRuns := make(map[string]bool)
	previous := int64(0)
	clock := int64(0)
	for _, change := range x.Changes {
		table, known := c.tables[change.Table]
		if !known || change.Seq <= previous || change.Stamp <= 0 || len(change.Key) > 1024 {
			return errors.New("invalid replicated change")
		}
		previous = change.Seq
		if change.Seq <= receiving {
			continue
		}
		if change.Seq != receiving+1 {
			return errors.New("replication gap")
		}
		receiving = change.Seq
		clock = max(clock, change.Stamp)
		var stamp int64
		var node string
		var deleted bool
		err := tx.QueryRowContext(ctx, "SELECT stamp,node,deleted FROM hub_cluster_versions WHERE table_name=? AND row_key=?", change.Table, change.Key).Scan(&stamp, &node, &deleted)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		newer := change.Stamp > stamp || (change.Stamp == stamp && x.Node > node)
		deleting := len(change.Body) == 0
		tombstone := replicaTombstone(change.Table)
		if tombstone && deleted && !deleting {
			continue
		}
		if !newer && !tombstone && deleting {
			continue
		}
		if !newer && !deleting && change.Table != "devices" && change.Table != "tasks" && change.Table != "session_replies" && change.Table != "session_deletions" && change.Table != "spaces" && change.Table != "workflow_runs" && change.Table != "workflow_steps" {
			continue
		}
		if err = applyReplicaRow(ctx, tx, table, change, newer); err != nil {
			return fmt.Errorf("apply %s: %w", change.Table, err)
		}
		if err := reconcileWorkflowChange(ctx, tx, change, changedRuns); err != nil {
			return err
		}
		if newer {
			stamp, node = change.Stamp, x.Node
		} else if !tombstone || !deleting {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO hub_cluster_versions(table_name,row_key,stamp,node,deleted) VALUES(?,?,?,?,?)
			ON CONFLICT(table_name,row_key) DO UPDATE SET stamp=excluded.stamp,node=excluded.node,deleted=excluded.deleted`, change.Table, change.Key, stamp, node, deleting); err != nil {
			return err
		}
	}
	for run := range changedRuns {
		if err := refreshWorkflowStatus(ctx, tx, run, 0); err != nil {
			return err
		}
	}
	if x.Through > acknowledged {
		if _, err = tx.ExecContext(ctx, "DELETE FROM hub_cluster_log WHERE seq<=?", x.Through); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE hub_cluster_state SET applying=0,received=?,acknowledged=?,clock=MAX(clock,?) WHERE id=1", receiving, x.Through, clock); err != nil {
		return err
	}
	for run := range changedRuns {
		if err = s.scheduleTeam(ctx, tx, run); err != nil {
			return err
		}
	}
	err = batch.commit(tx)
	if err != nil {
		return err
	}
	if x.Bots {
		c.peerBots.Store(true)
	}
	if x.Workflows {
		c.peerWorkflows.Store(true)
	}
	if x.Spaces {
		c.peerSpaces.Store(true)
	}
	if x.Members {
		c.peerMembers.Store(true)
	}
	if x.Skills {
		c.peerSkills.Store(true)
	}
	return nil
}

func (s *Server) recordPeerPresence(workers map[string]bool) {
	c := s.cluster
	c.workersMu.Lock()
	changed := !maps.Equal(c.peerWorkers, workers)
	c.peerWorkers = workers
	c.workersMu.Unlock()
	c.lastSync.Store(time.Now().UnixMilli())
	if changed {
		s.overview.devices.Add(1)
	}
}

func enableSkillReplication(ctx context.Context, tx *sql.Tx, c *hubCluster) error {
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_cluster_skills(id) VALUES(1)"); err != nil {
		return err
	}
	if c.options.Node == protocol.HomeHub {
		for _, spec := range replicaTables {
			if spec.skill {
				if err := seedReplicaTable(ctx, tx, c.tables[spec.name], c.options.Node); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func readReplicaMessage(reader io.Reader) (replicaExchange, error) {
	var x replicaExchange
	body, err := io.ReadAll(io.LimitReader(reader, replicaLimit+1))
	if err != nil {
		return x, err
	}
	if len(body) > replicaLimit || json.Unmarshal(body, &x) != nil {
		return x, errors.New("invalid Hub pair message")
	}
	return x, nil
}

func (s *Server) clusterExchange(w http.ResponseWriter, r *http.Request) {
	c := s.cluster
	if c == nil || c.options.Node != protocol.HomeHub {
		http.NotFound(w, r)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw, err := protocol.Decode(token)
	digest := sha256.Sum256(raw)
	if !ok || err != nil || len(raw) != 32 || subtle.ConstantTimeCompare(digest[:], c.secret[:]) != 1 || r.Header.Get("Origin") != "" {
		fail(w, http.StatusUnauthorized, "invalid Hub pair authorization")
		return
	}
	if !c.exchange.TryLock() {
		fail(w, http.StatusServiceUnavailable, "replication in progress")
		return
	}
	defer c.exchange.Unlock()
	incoming, err := readReplicaMessage(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid Hub pair message")
		return
	}
	if err = s.applyReplicaExchange(r.Context(), incoming); err != nil {
		log.Printf("Hub pair exchange: %v", err)
		fail(w, http.StatusConflict, "Hub pair checkpoint or state conflict")
		return
	}
	outgoing, err := s.readReplicaExchange(r.Context())
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, outgoing)
}

func (s *Server) exchangeCluster(ctx context.Context) (bool, error) {
	c := s.cluster
	c.exchange.Lock()
	defer c.exchange.Unlock()
	outgoing, err := s.readReplicaExchange(ctx)
	if err != nil {
		return false, err
	}
	data, err := json.Marshal(outgoing)
	if err != nil {
		return false, err
	}
	u, err := url.JoinPath(c.options.HomeWorker, replicaRoute)
	if err != nil {
		return false, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.options.Key)
	sent := len(outgoing.Changes)
	started := time.Now()
	timeout := func(err error) {
		var e interface{ Timeout() bool }
		if ctx.Err() == nil && errors.As(err, &e) && e.Timeout() {
			c.outbound.backoff(sent, 0)
		}
	}
	response, err := c.client.Do(request)
	if err != nil {
		timeout(err)
		return false, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusGatewayTimeout {
			c.outbound.backoff(sent, 0)
		}
		return false, fmt.Errorf("peer returned HTTP %d", response.StatusCode)
	}
	incoming, err := readReplicaMessage(response.Body)
	if err != nil {
		timeout(err)
		return false, err
	}
	elapsed := time.Since(started)
	if err := s.applyReplicaExchange(ctx, incoming); err != nil {
		return false, err
	}
	if incoming.Backlog > replicaPageRows || outgoing.Backlog > replicaPageRows {
		log.Printf("Hub replication backlog: primary=%d standby=%d", incoming.Backlog, outgoing.Backlog)
	}
	// The primary repeats its last slow sample until a newer one arrives.
	if w := incoming.SlowSQLiteWrite; w != nil && w.Operation == "cluster_apply" && w.At > c.peerSQLiteWriteAt.Load() && w.HeldMS > 2000 && w.WaitMS >= 0 {
		c.outbound.backoff(sent, w.HeldMS)
	} else {
		c.outbound.success(sent, elapsed)
	}
	s.logPeerSQLiteWrite(incoming.SlowSQLiteWrite)
	c.logPeerCheckpoint(incoming.Checkpoint)
	if r := incoming.SlowRead; r != nil && r.At > c.peerReadAt.Load() {
		switch r.Operation {
		case "history", "recent", "search", "summary", "timeline", "acceptances":
			c.peerReadAt.Store(r.At)
			log.Printf("primary Hub slow SQLite read: operation=%s wait_ms=%d query_ms=%d in_use=%d at_ms=%d", r.Operation, r.WaitMS, r.QueryMS, r.InUse, r.At)
		}
	}
	return len(outgoing.Changes) > 0 || len(incoming.Changes) > 0, nil
}

// RunCluster is a no-op for a single Hub or a home node waiting for the office.
func (s *Server) RunCluster(ctx context.Context) {
	if s.cluster == nil || s.cluster.options.Node != protocol.OfficeHub {
		return
	}
	// A restarted standby can already have hours of changes queued. Start
	// small until the primary has acknowledged a few fast transactions.
	s.cluster.exchange.Lock()
	s.cluster.outbound = replicaWindow{rows: 16}
	s.cluster.exchange.Unlock()
	var lastError time.Time
	for ctx.Err() == nil {
		busy, err := s.exchangeCluster(ctx)
		delay := time.Second
		switch {
		case err != nil:
			delay = 3 * time.Second
			if ctx.Err() == nil && time.Since(lastError) > time.Minute {
				log.Printf("Hub pair synchronization paused: %v", err)
				lastError = time.Now()
			}
		case busy:
			delay = 120 * time.Millisecond
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
