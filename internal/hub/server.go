package hub

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const pairingTTL = 5 * time.Minute

type Server struct {
	memberTokens           sync.Map
	db                     *sql.DB
	readDB                 *sql.DB
	sessionReadDB          *sql.DB
	overviewDB, timelineDB *sql.DB
	checkpointDB           *sql.DB
	storage                sqliteStorage
	overview               overviewState
	lastSlowRead           atomic.Pointer[slowRead]
	activity               sync.Map
	lastSlowSQLiteWrite    atomic.Pointer[slowSQLiteWrite]
	origin                 string
	mobileWebOrigin        string
	adminKey               [32]byte
	credentialAuth         adminCredentialAuth
	assets                 http.Handler
	windowsWorkerZIP       string
	windowsWorkerVersion   string
	workerReleases         workerReleases
	harmonyReleases        *os.Root
	workerEndpoints        protocol.WorkerEndpoints
	workerCertificate      string
	computerFolders        bool
	push                   pushConfig
	liveMu                 sync.Mutex
	liveConnections        map[string]map[*websocket.Conn]bool
	appSockets             chan struct{}
	attachmentSlots        chan struct{}
	reports                reportRelay
	cluster                *hubCluster
	primaryUpdates         primaryUpdates

	// Worker mutations serialize with replacement and revocation. Presence
	// reads use mu and never wait on this lock or the SQLite writer.
	workerMu           sync.Mutex
	mu                 sync.Mutex
	skillReports       map[string]skillReport
	online             map[string]*websocket.Conn
	workerSeen         map[string]int64
	workerConnections  map[string]string
	codexServices      map[string]protocol.CodexService
	codexRuntimes      map[string]protocol.CodexRuntime
	projectFolderReads map[string]*queuedProjectFolderRead
	workerLocalReports map[string]reportCapabilities
	workerSessionDiffs map[string]bool
	sessionDiffReads   map[string]*pendingSessionDiff
	handshake          chan struct{}
}

func New(path, origin, adminToken string) (*Server, error) {
	origin, err := protocol.Origin(origin)
	if err != nil {
		return nil, err
	}
	secret, err := protocol.Decode(adminToken)
	if err != nil || len(secret) != 32 {
		return nil, errors.New("admin token must be 32 random bytes encoded as unpadded base64url")
	}
	db, err := openStore(path)
	if err != nil {
		return nil, err
	}
	readDB, err := openReadStore(path, 4)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open Hub read connection: %w", err)
	}
	// Keep session catalog and history reads from occupying connections used
	// for authentication, presence, the live stream, and cluster exchanges.
	var sessionReadDB *sql.DB
	if readDB != nil {
		sessionReadDB, err = openReadStore(path, 2)
		if err != nil {
			_ = readDB.Close()
			_ = db.Close()
			return nil, fmt.Errorf("open Hub session read connections: %w", err)
		}
	}
	s := &Server{db: db, readDB: readDB, sessionReadDB: sessionReadDB, origin: origin, adminKey: sha256.Sum256([]byte(adminToken)),
		online: make(map[string]*websocket.Conn), workerSeen: make(map[string]int64), workerConnections: make(map[string]string), handshake: make(chan struct{}, 32),
		codexServices:      make(map[string]protocol.CodexService),
		codexRuntimes:      make(map[string]protocol.CodexRuntime),
		projectFolderReads: make(map[string]*queuedProjectFolderRead), workerLocalReports: make(map[string]reportCapabilities),
		workerSessionDiffs: make(map[string]bool), sessionDiffReads: make(map[string]*pendingSessionDiff),
		liveConnections: map[string]map[*websocket.Conn]bool{}, appSockets: make(chan struct{}, 32),
		attachmentSlots: make(chan struct{}, 4), reports: reportRelay{
			grants: make(map[string]reportGrant), pending: make(map[string]*pendingLocalReport), uploads: make(chan struct{}, 8),
		}}

	if readDB != nil {
		s.storage.init(path)
		if s.overviewDB, err = openReadStore(path, 2); err == nil {
			s.timelineDB, err = openReadStore(path, 2)
		}
		if err == nil {
			s.checkpointDB, err = openFilePool(path, 1, "rw")
		}
		if err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("open isolated Hub connections: %w", err)
		}
	}
	return s, nil
}

func (s *Server) Close() error {
	s.closeAppStreams("")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.online {
		_ = conn.CloseNow()
	}
	if s.workerReleases.root != nil {
		_ = s.workerReleases.root.Close()
	}
	if s.harmonyReleases != nil {
		_ = s.harmonyReleases.Close()
	}
	if s.primaryUpdates.root != nil {
		_ = s.primaryUpdates.root.Close()
	}
	var err error
	for _, pool := range []*sql.DB{s.overviewDB, s.timelineDB, s.checkpointDB} {
		if pool != nil {
			err = errors.Join(err, pool.Close())
		}
	}
	if s.sessionReadDB != nil {
		err = errors.Join(err, s.sessionReadDB.Close())
	}
	if s.readDB != nil {
		err = errors.Join(err, s.readDB.Close())
	}
	return errors.Join(err, s.db.Close())
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.db.PingContext(r.Context()); err != nil {
			fail(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
		write(w, http.StatusOK, map[string]string{"status": "ok", "version": protocol.ReleaseVersion})
	})
	mux.HandleFunc("POST /v1/admin/pairing-codes", s.admin(s.pair))
	mux.HandleFunc("GET /v1/admin/devices", s.admin(s.list))
	mux.HandleFunc("DELETE /v1/admin/devices/{id}", s.admin(s.revoke))
	mux.HandleFunc("GET /v1/admin/sessions", s.admin(s.sessions))
	mux.HandleFunc("GET /v1/admin/sessions/{id}/events", s.admin(s.sessionEvents))
	mux.HandleFunc("GET /v1/admin/approvals", s.admin(s.approvals))
	mux.HandleFunc("POST /v1/admin/tasks", s.admin(s.createTask))
	mux.HandleFunc("PUT /v1/admin/tasks/{id}/origin", s.admin(s.attachDispatchOrigin))
	mux.HandleFunc("GET /v1/admin/tasks/{id}", s.admin(s.getTask))
	mux.HandleFunc("GET /v1/admin/tasks/{id}/events", s.admin(s.taskEvents))
	mux.HandleFunc("POST /v1/admin/tasks/{id}/controls", s.admin(s.controlTask))
	s.workerRoutes(mux, "direct")
	s.appRoutes(mux)
	if s.assets != nil {
		mux.Handle("GET /", s.assets)
	}
	return securityHeaders(s.origin, mux)
}

func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		digest := sha256.Sum256([]byte(token))
		if !ok || subtle.ConstantTimeCompare(digest[:], s.adminKey[:]) != 1 {
			fail(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func write(w http.ResponseWriter, status int, body any) {
	writeJSON(w, status, w, body)
}

// Only compress successful session lists and timelines. Keep authentication,
// handoff codes and error responses out of the compressed representation.
func writeSessionPage(w http.ResponseWriter, r *http.Request, body any) {
	w.Header().Add("Vary", "Accept-Encoding")
	if !acceptsGzip(r) {
		write(w, http.StatusOK, body)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	out, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	defer out.Close()
	writeJSON(w, http.StatusOK, out, body)
}

func writeJSON(w http.ResponseWriter, status int, out io.Writer, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(out).Encode(body)
}

func fail(w http.ResponseWriter, status int, message string) {
	write(w, status, map[string]string{"error": message})
}

func internalError(w http.ResponseWriter, err error) {
	log.Printf("hub operation failed: %v", err)
	fail(w, http.StatusInternalServerError, "hub operation failed")
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	expires := now.Add(pairingTTL).Unix()
	code, err := s.createCode(r.Context(), now.Unix(), expires)
	if err != nil {
		internalError(w, err)
		return
	}
	settings := protocol.WorkerInvite{Hub: s.workerIdentity(), Code: code, ExpiresAt: expires,
		Certificate: s.workerCertificate, Endpoints: s.workerEndpoints}
	if s.cluster != nil && s.cluster.options.Node == protocol.HomeHub {
		settings.HubPair = &s.cluster.pair
		settings.Certificate = s.cluster.options.OfficeCertificate
		settings.Endpoints = protocol.WorkerEndpoints{LAN: s.cluster.options.OfficeLAN}
	}
	invite, err := settings.Encode()
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusCreated, map[string]any{"code": code, "expiresAt": expires, "invite": invite, "endpoints": settings.Endpoints})
}

func (s *Server) enrollment(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var payload protocol.Enrollment
	if decoder.Decode(&payload) != nil || decoder.Decode(new(any)) != io.EOF ||
		!protocol.ValidName(payload.Name) || !protocol.ValidID(payload.Platform) ||
		!protocol.ValidWorkerOS(payload.Platform) {
		fail(w, http.StatusBadRequest, "invalid enrollment")
		return
	}
	key, keyErr := protocol.Decode(payload.PublicKey)
	code, codeErr := protocol.Decode(payload.Code)
	sig, sigErr := protocol.Decode(payload.Signature)
	if keyErr != nil || codeErr != nil || sigErr != nil || len(key) != ed25519.PublicKeySize || len(code) != 32 {
		fail(w, http.StatusBadRequest, "invalid enrollment")
		return
	}
	id := protocol.DeviceID(key)
	if !ed25519.Verify(key, protocol.Proof("enroll", s.workerIdentity(), id, payload.Code), sig) {
		fail(w, http.StatusUnauthorized, "invalid enrollment proof")
		return
	}
	device := protocol.Device{ID: id, Name: payload.Name, Platform: payload.Platform, Projects: []protocol.Project{}}
	if err := s.enroll(r.Context(), payload.Code, time.Now().Unix(), device, key); err != nil {
		if errors.Is(err, errPairing) {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		internalError(w, err)
		return
	}
	write(w, http.StatusCreated, device)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	devices, err := s.devicesInSpace(r.Context(), space)
	if err != nil {
		internalError(w, err)
		return
	}
	s.mu.Lock()
	for i := range devices {
		if !devices[i].Revoked {
			devices[i].LastSeen = max(devices[i].LastSeen, s.workerSeen[devices[i].ID])
		}
		devices[i].Online = !devices[i].Revoked && s.online[devices[i].ID] != nil
		devices[i].Standby = !devices[i].Revoked && s.workerOnStandby(devices[i].ID)
		devices[i].PeerOnline = !devices[i].Revoked && s.workerOnlineOnPeer(devices[i].ID)
		if devices[i].Online {
			devices[i].Connection = s.workerConnections[devices[i].ID]
			if runtime, ok := s.codexRuntimes[devices[i].ID]; ok {
				devices[i].CodexRuntime = &runtime
			}
		}
		if !s.computerFolders {
			for j := range devices[i].Projects {
				devices[i].Projects[j].FolderRoots = nil
			}
		}
	}
	s.mu.Unlock()
	latest := s.addPublishedWorkerVersions(devices)
	if r.URL.Query().Get("view") == "overview" {
		write(w, http.StatusOK, struct {
			Devices  []protocol.Device `json:"devices"`
			Versions deviceVersions    `json:"versions"`
		}{Devices: devices, Versions: s.deviceVersions(latest)})
		return
	}
	write(w, http.StatusOK, devices)
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	ctx := r.Context()
	tx, finish, err := s.beginSQLiteWrite(ctx, "worker_revoke")
	if err != nil {
		internalError(w, err)
		return
	}
	defer finish()
	result, err := tx.ExecContext(ctx, "UPDATE devices SET revoked = 1 WHERE id = ?", id)
	if err != nil {
		internalError(w, err)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if count == 0 {
		fail(w, http.StatusNotFound, "device not found")
		return
	}
	if err := interruptActive(ctx, tx, id); err != nil {
		internalError(w, err)
		return
	}
	if err := cancelRevokedQueue(ctx, tx, id); err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	s.mu.Lock()
	if conn := s.online[id]; conn != nil {
		s.presenceChanged()
		delete(s.online, id)
		delete(s.workerSeen, id)
		delete(s.workerConnections, id)
		delete(s.codexServices, id)
		delete(s.codexRuntimes, id)
		delete(s.workerLocalReports, id)
		delete(s.workerSessionDiffs, id)
		_ = conn.CloseNow()
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) connect(w http.ResponseWriter, r *http.Request, connection string) {
	if r.Header.Get("Origin") != "" {
		fail(w, http.StatusForbidden, "native worker connection required")
		return
	}
	select {
	case s.handshake <- struct{}{}:
	default:
		fail(w, http.StatusServiceUnavailable, "try again later")
		return
	}
	pending := true
	defer func() {
		if pending {
			<-s.handshake
		}
	}()

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(512 << 10)
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	nonce := protocol.Token()
	if err := wsjson.Write(ctx, conn, protocol.Message{Type: "challenge", Version: protocol.Version, Nonce: nonce}); err != nil {
		return
	}
	var auth protocol.Message
	if wsjson.Read(ctx, conn, &auth) != nil || auth.Type != "authenticate" || auth.Version != protocol.Version || !protocol.ValidDeviceID(auth.DeviceID) {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid authentication message")
		return
	}
	if s.cluster != nil && s.cluster.options.Node == protocol.HomeHub && !auth.HubPairCapable {
		_ = conn.Close(websocket.StatusPolicyViolation, "update the Worker before using the home Hub")
		return
	}
	projects, err := encodeProjects(auth.Projects)
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid projects")
		return
	}

	s.workerMu.Lock()
	err = s.authenticate(ctx, auth, nonce, projects)
	if err == nil {
		s.mu.Lock()
		if previous := s.online[auth.DeviceID]; previous != nil {
			_ = previous.CloseNow()
		}
		s.online[auth.DeviceID] = conn
		delete(s.workerSeen, auth.DeviceID)
		s.workerConnections[auth.DeviceID] = connection
		s.workerLocalReports[auth.DeviceID] = reportCapabilities{
			shared: auth.LocalReports, fromMessage: auth.MessageReports, lan: auth.LANReports, sessionFiles: auth.SessionFiles, memberCheckoutFiles: auth.MemberCheckoutFiles,
		}
		s.workerSessionDiffs[auth.DeviceID] = auth.SessionDiffs
		delete(s.codexServices, auth.DeviceID)
		delete(s.codexRuntimes, auth.DeviceID)
		s.mu.Unlock()
	}
	s.workerMu.Unlock()
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "device authentication refused")
		return
	}
	s.presenceChanged()
	defer s.disconnect(auth.DeviceID, conn)
	s.clearWorkerTakeover(auth.DeviceID)
	<-s.handshake
	pending = false
	ready := protocol.Message{Type: "ready", Version: protocol.Version, ReplyInbox: true, ReplyWriterWait: true, LocalReports: auth.LocalReports,
		WorkerUpdates: true, SessionDeletes: true, WorkerEndpoints: &s.workerEndpoints, SessionDiffs: auth.SessionDiffs,
		TeamWorkflows: auth.TeamWorkflows, WorkflowTasks: auth.WorkflowTasks && (s.cluster == nil || auth.HubPairCapable)}
	if s.cluster != nil && auth.HubPairCapable {
		ready.HubPair = &s.cluster.pair
		ready.HubNode = s.cluster.options.Node
		if ready.HubNode == protocol.HomeHub {
			// The primary relays signed requests to the office release authority.
			ready.WorkerUpdates = s.cluster.options.OfficeWeb != "" && s.cluster.options.Key != ""
			ready.WorkerEndpoints = nil
		}
	}
	if wsjson.Write(ctx, conn, ready) != nil {
		return
	}
	cancel()

	for {
		heartbeatCtx, stop := context.WithTimeout(r.Context(), 45*time.Second)
		var heartbeat protocol.Message
		err := wsjson.Read(heartbeatCtx, conn, &heartbeat)
		stop()
		if err != nil {
			return
		}
		var response protocol.Message
		switch heartbeat.Type {
		case "heartbeat":
			projects, err := encodeProjects(heartbeat.Projects)
			if err != nil || s.recordHeartbeat(r.Context(), auth.DeviceID, conn, projects, heartbeat.DispatchAgents) != nil {
				return
			}
			response.Type = "heartbeat_ack"
		case "task_sync":
			heartbeat.HubPairCapable = ready.HubPair != nil
			heartbeat.WorkflowTasks = ready.WorkflowTasks
			heartbeat.TeamWorkflows = ready.TeamWorkflows
			heartbeat.SharedTurns = auth.SharedTurns
			heartbeat.SharedStages = auth.SharedStages
			heartbeat.BotDispatch = auth.BotDispatch
			heartbeat.SharedTasks = auth.SharedTasks && (s.cluster == nil || s.sharingPrimary())
			heartbeat.TaskModels = auth.TaskModels
			response, err = s.syncTasks(r.Context(), auth.DeviceID, conn, heartbeat)
			if err != nil {
				log.Printf("worker task synchronization failed: %v", err)
				return
			}
		default:
			return
		}
		writeCtx, stop := context.WithTimeout(r.Context(), 5*time.Second)
		err = wsjson.Write(writeCtx, conn, response)
		stop()
		if err != nil {
			return
		}
	}
}

func encodeProjects(projects []protocol.Project) ([]byte, error) {
	if len(projects) > 66 {
		return nil, errors.New("too many projects")
	}
	seen := make(map[string]bool, len(projects))
	for _, p := range projects {
		if (!protocol.ValidObservationScope(p.ID) && p.ID != protocol.DefaultWorkspaceID) || !protocol.ValidName(p.Name) || seen[p.ID] ||
			(p.ID == protocol.AllAgentSessionsID && !p.ObserveOnly) ||
			(p.ID == protocol.DefaultWorkspaceID && p.ObserveOnly) ||
			len(p.CodexThreads) > 64 || len(p.BlockedCodexThreads) > 64 || len(p.TextReplyAgents) > 32 {
			return nil, errors.New("invalid or duplicate project")
		}
		if p.Location != "" && !protocol.ValidName(p.Location) {
			return nil, errors.New("invalid project location")
		}
		if p.CanUseAsSource && (p.ObserveOnly || p.ID == protocol.DefaultWorkspaceID) {
			return nil, errors.New("invalid project source capability")
		}
		if p.CanBrowseFolders && (p.ID != protocol.DefaultWorkspaceID || !p.CanCreateProjects) {
			return nil, errors.New("invalid project folder browser capability")
		}
		if !validProjectFolderRoots(p) {
			return nil, errors.New("invalid project folder roots")
		}
		for _, agent := range p.TextReplyAgents {
			if agent == protocol.AgentCodex || !protocol.ValidAgent(agent) {
				return nil, errors.New("invalid text reply agent")
			}
		}
		seen[p.ID] = true
		for _, threads := range [][]string{p.CodexThreads, p.BlockedCodexThreads} {
			for _, thread := range threads {
				if !protocol.ValidID(thread) {
					return nil, errors.New("invalid Codex thread ID")
				}
			}
		}
	}
	namedProjects := len(projects)
	for _, builtIn := range []string{protocol.AllAgentSessionsID, protocol.DefaultWorkspaceID} {
		if seen[builtIn] {
			namedProjects--
		}
	}
	if namedProjects > 64 {
		return nil, errors.New("too many projects")
	}
	if len(projects) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal(projects)
}

func (s *Server) authenticate(ctx context.Context, msg protocol.Message, nonce string, projects []byte) error {
	var key []byte
	var revoked bool
	if err := s.db.QueryRowContext(ctx, "SELECT public_key,revoked FROM devices WHERE id = ?", msg.DeviceID).
		Scan(&key, &revoked); err != nil {
		return err
	}
	sig, err := protocol.Decode(msg.Signature)
	if err != nil || revoked || len(key) != ed25519.PublicKeySize ||
		!ed25519.Verify(key, protocol.Proof("connect", s.workerIdentity(), msg.DeviceID, nonce), sig) {
		return errors.New("invalid device proof")
	}
	version := msg.WorkerVersion
	if !protocol.ValidReleaseVersion(version) {
		version = ""
	}
	tx, finish, err := s.beginSQLiteWrite(ctx, "worker_connect")
	if err != nil {
		return err
	}
	defer finish()
	if err := updatePresence(ctx, tx, msg.DeviceID, projects); err != nil {
		return err
	}
	if err := saveDispatchAgents(ctx, tx, msg.DeviceID, msg.DispatchAgents); err != nil {
		return err
	}
	if !msg.TeamWorkflows {
		if _, err := tx.ExecContext(ctx, "DELETE FROM workflow_agents WHERE device_id=?", msg.DeviceID); err != nil {
			return err
		}
	}
	workflowCapability := "DELETE FROM device_workflow_tasks WHERE device_id=?"
	if msg.WorkflowTasks && (s.cluster == nil || msg.HubPairCapable) {
		workflowCapability = "INSERT OR IGNORE INTO device_workflow_tasks(device_id) VALUES(?)"
	}
	if _, err := tx.ExecContext(ctx, workflowCapability, msg.DeviceID); err != nil {
		return err
	}
	botCapability := "DELETE FROM device_bot_dispatch WHERE device_id=?"
	if msg.BotDispatch && msg.WorkflowTasks {
		botCapability = "INSERT OR IGNORE INTO device_bot_dispatch(device_id) VALUES(?)"
	}
	if _, err := tx.ExecContext(ctx, botCapability, msg.DeviceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_worker_versions(device_id,version) VALUES(?,?)
		ON CONFLICT(device_id) DO UPDATE SET version=excluded.version`, msg.DeviceID, version); err != nil {
		return err
	}
	return tx.Commit()
}

func updatePresence(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id string, projects []byte) error {
	_, err := db.ExecContext(ctx, "UPDATE devices SET last_seen = ?, projects = ? WHERE id = ? AND revoked = 0",
		time.Now().Unix(), string(projects), id)
	return err
}

func (s *Server) recordHeartbeat(ctx context.Context, id string, conn *websocket.Conn, projects []byte, agents *[]string) error {
	return s.heartbeatAt(ctx, id, conn, projects, agents, time.Now().Unix())
}

// Keep the last contact time live in memory. Persist it on a minute boundary
// relative to the last write, on project changes and on disconnect. Worker
// registration, capability changes and event receipts are still synchronous.
func (s *Server) heartbeatAt(ctx context.Context, id string, conn *websocket.Conn, projects []byte, agents *[]string, now int64) error {
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	s.mu.Lock()
	active := s.online[id] == conn
	s.mu.Unlock()
	if !active {
		return errors.New("worker connection replaced")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	batch := &sqliteBatchTiming{}
	tx, finish, err := s.beginSQLiteBatch(ctx, "worker_heartbeat", batch)
	if err != nil {
		return err
	}
	defer finish()
	presence, err := tx.ExecContext(ctx, `UPDATE devices SET last_seen=?1,projects=?2
		WHERE id=?3 AND revoked=0 AND (last_seen<=?1-60 OR last_seen>?1 OR projects<>?2)`,
		now, string(projects), id)
	if err != nil {
		return err
	}
	if agents != nil {
		if err := saveDispatchAgents(ctx, tx, id, agents); err != nil {
			return err
		}
	}
	if err := batch.commit(tx); err != nil {
		return err
	}
	s.storage.beats.Add(1)
	if rows, _ := presence.RowsAffected(); rows > 0 {
		s.storage.persisted.Add(1)
	}
	s.mu.Lock()
	s.workerSeen[id] = now
	s.mu.Unlock()
	return nil
}

func (s *Server) disconnect(id string, conn *websocket.Conn) {
	s.workerMu.Lock()
	s.mu.Lock()
	var seen int64
	if s.online[id] == conn {
		seen = s.workerSeen[id]
		delete(s.workerSeen, id)
		s.presenceChanged()
		delete(s.online, id)
		delete(s.workerConnections, id)
		delete(s.codexServices, id)
		delete(s.codexRuntimes, id)
		delete(s.workerLocalReports, id)
		delete(s.workerSessionDiffs, id)
	}
	s.mu.Unlock()
	s.workerMu.Unlock()
	if seen > 0 {
		// A replacement can already be online. Never overwrite its newer
		// timestamp or hold either presence lock while waiting for SQLite.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := s.db.ExecContext(ctx, "UPDATE devices SET last_seen=?1 WHERE id=?2 AND revoked=0 AND last_seen<?1", seen, id); err != nil && ctx.Err() == nil {
			log.Printf("persist disconnected Worker presence: %v", err)
		}
	}
}
