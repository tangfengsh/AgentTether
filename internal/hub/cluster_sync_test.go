package hub

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestHubPairPreservesExistingHistoryAndExchangesChanges(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	officeOrigin := "https://office.example.test"
	office, err := New(filepath.Join(dir, "office.db"), officeOrigin, protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer office.Close()
	homeTLS := httptest.NewUnstartedServer(nil)
	homeTLS.StartTLS()
	defer homeTLS.Close()
	home, err := New(filepath.Join(dir, "home.db"), "https://home.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()

	device := protocol.Token()
	const session = "fixture-session"
	const space = "space-existing"
	seed := []struct {
		q    string
		args []any
	}{
		{"INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)", []any{device, "Fixture", "macOS", bytes.Repeat([]byte{1}, 32)}},
		{"INSERT INTO spaces(id,name) VALUES(?,?)", []any{space, "Office"}},
		{"INSERT INTO device_spaces(device_id,space_id) VALUES(?,?)", []any{device, space}},
		{"INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,?,?,?,?)", []any{session, device, "source", "demo", "idle", 1}},
		{"INSERT INTO observed_events(session_id,body) VALUES(?,?)", []any{session, `{"id":"old-event","nativeSessionId":"source","kind":"output","text":"original history","createdAt":1}`}},
		{"INSERT INTO session_attachments(id,session_id,project_id,name,media_type,body,created_at,published) VALUES(?,?,?,?,?,?,?,1)", []any{"old-file", session, "demo", "file.txt", "application/octet-stream", []byte("old attachment"), 1}},
	}
	for _, s := range seed {
		if _, err = office.db.ExecContext(ctx, s.q, s.args...); err != nil {
			t.Fatal(err)
		}
	}

	options := ClusterOptions{Key: protocol.Token(), WorkerIdentity: officeOrigin, HomeWorker: homeTLS.URL,
		HomeWeb: "https://phone.home.example.test", OfficeWeb: "https://phone.office.example.test"}
	options.Node = protocol.HomeHub
	if err = home.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	homeTLS.Config.Handler = home.WorkerHandler()
	options.Node = protocol.OfficeHub
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: homeTLS.Certificate().Raw})
	if err = office.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	// Legacy peers do not advertise space support. Exchange the old tables
	// first, including during initial import from a single Hub with spaces.
	for _, hubs := range [][2]*Server{{office, home}, {home, office}} {
		outgoing, err := hubs[0].readReplicaExchange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, change := range outgoing.Changes {
			switch change.Table {
			case "spaces", "device_spaces", "app_space_views":
				t.Fatalf("legacy exchange contained %s", change.Table)
			}
		}
		outgoing.Spaces = false
		if err := hubs[1].applyReplicaExchange(ctx, outgoing); err != nil {
			t.Fatal(err)
		}
	}
	if office.spacesEditable() || home.spacesEditable() {
		t.Fatal("enabled space editing before negotiation")
	}
	page, err := home.readTimelinePage(ctx, session, nil)
	if err != nil || len(page.Events) != 1 || page.Events[0].Text != "original history" {
		t.Fatalf("legacy exchange lost the timeline: %+v %v", page, err)
	}

	exchange := func() {
		t.Helper()
		for range 3 {
			if _, err := office.exchangeCluster(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	exchange()
	workers, err := home.devicesInSpace(ctx, space)
	if err != nil || len(workers) != 1 || workers[0].ID != device || !office.spacesEditable() || !home.spacesEditable() {
		t.Fatalf("existing space did not replicate: %d workers, %v", len(workers), err)
	}
	var attachment []byte
	if err = home.db.QueryRowContext(ctx, "SELECT body FROM session_attachments WHERE id='old-file'").Scan(&attachment); err != nil || string(attachment) != "old attachment" {
		t.Fatalf("imported attachment: %q %v", attachment, err)
	}
	if _, err = home.db.ExecContext(ctx, "INSERT INTO observed_events(session_id,body) VALUES(?,?)",
		session, `{"id":"new-event","nativeSessionId":"source","kind":"output","text":"from home","createdAt":2}`); err != nil {
		t.Fatal(err)
	}
	exchange()
	page, err = office.readTimelinePage(ctx, session, nil)
	if err != nil || len(page.Events) != 2 || page.Events[1].Text != "from home" {
		t.Fatalf("reverse replication: %+v %v", page, err)
	}
	if _, err = office.db.ExecContext(ctx, "DELETE FROM session_attachments WHERE id='old-file'"); err != nil {
		t.Fatal(err)
	}
	exchange()
	var count int
	if err = home.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_attachments").Scan(&count); err != nil || count != 0 {
		t.Fatalf("delete replication: %d %v", count, err)
	}

	req := httptest.NewRequest(http.MethodPost, replicaRoute, bytes.NewReader(nil))
	rec := httptest.NewRecorder()
	home.WorkerHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous replication = %d", rec.Code)
	}
}

func TestHubPairSharesPublicAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	const officeOrigin = "https://office-private.example.test"
	office, err := New(filepath.Join(dir, "office.db"), officeOrigin, protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer office.Close()
	home, err := New(filepath.Join(dir, "home.db"), "https://home-private.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()
	homeTLS := httptest.NewUnstartedServer(nil)
	defer homeTLS.Close()
	origin := "https://" + homeTLS.Listener.Addr().String()
	options := ClusterOptions{Node: protocol.HomeHub, Key: protocol.Token(), WorkerIdentity: officeOrigin,
		HomeWorker: origin, HomeWeb: origin, OfficeWeb: "https://office.example.test"}
	if err := home.ConfigureWorkerNetwork(protocol.WorkerEndpoints{Tunnel: origin}, nil); err != nil {
		t.Fatal(err)
	}
	if err := home.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("Mobile Web"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := home.ServeWeb(assets); err != nil {
		t.Fatal(err)
	}
	public, err := home.EnableMobileWeb(origin)
	if err != nil {
		t.Fatal(err)
	}
	homeTLS.Config.Handler = public
	homeTLS.StartTLS()

	for _, probe := range []struct {
		method, path string
		status       int
		mobile       bool
	}{
		{http.MethodGet, "/", http.StatusOK, true},
		{http.MethodGet, "/v1/admin/devices", http.StatusNotFound, true},
		{http.MethodGet, "/v1/workers/identity", http.StatusOK, false},
		{http.MethodGet, "/v1/workers/connect", http.StatusForbidden, false},
		{http.MethodPost, replicaRoute, http.StatusUnauthorized, false},
		{http.MethodPost, skillAdminRelay, http.StatusNotFound, false},
	} {
		req := httptest.NewRequest(probe.method, origin+probe.path, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer "+options.Key)
		res := httptest.NewRecorder()
		public.ServeHTTP(res, req)
		if res.Code != probe.status || (res.Header().Get("X-AgentTether-Mobile-Web") == "1") != probe.mobile {
			t.Fatalf("%s %s = %d, mobile header %q", probe.method, probe.path, res.Code, res.Header().Get("X-AgentTether-Mobile-Web"))
		}
	}

	options.Node = protocol.OfficeHub
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: homeTLS.Certificate().Raw})
	if err := office.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	id := protocol.DeviceID(pub)
	if _, err := office.db.ExecContext(ctx, "INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,'darwin',?)", id, "Fixture worker", pub); err != nil {
		t.Fatal(err)
	}
	if _, err := office.exchangeCluster(ctx); err != nil {
		t.Fatal(err)
	}
	// The standby publishes through the primary's shared Web + Worker URL.
	// Test the full public mux, including the pair-only forwarding route.
	skillAdminRequest(t, office, skillRequest{Action: "create", Name: "public-test", Text: "shared"}, http.StatusOK)
	skillAdminRequest(t, office, skillRequest{Action: "create", Name: "stale", Text: "ignored"}, http.StatusConflict)
	if _, err := office.exchangeCluster(ctx); err != nil {
		t.Fatal(err)
	}
	for _, node := range []*Server{home, office} {
		tx, err := node.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		m, err := readSkillManifest(ctx, tx)
		tx.Rollback()
		if err != nil || m.Revision != 1 || len(m.Files) != 1 || m.Files["public-test/SKILL.md"].Digest != protocol.SkillDigest([]byte("shared")) {
			t.Fatalf("public Skill relay did not replicate the published revision: %+v, %v", m, err)
		}
	}
	conn, _, err := websocket.Dial(ctx, "wss://"+homeTLS.Listener.Addr().String()+"/v1/workers/connect", &websocket.DialOptions{HTTPClient: homeTLS.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var challenge, ready protocol.Message
	if err = wsjson.Read(ctx, conn, &challenge); err != nil || challenge.Type != "challenge" {
		t.Fatalf("Worker challenge = %+v, %v", challenge, err)
	}
	signature := protocol.Encode(ed25519.Sign(key, protocol.Proof("connect", officeOrigin, id, challenge.Nonce)))
	if err = wsjson.Write(ctx, conn, protocol.Message{Type: "authenticate", Version: protocol.Version, DeviceID: id,
		Signature: signature, HubPairCapable: true}); err != nil {
		t.Fatal(err)
	}
	if err = wsjson.Read(ctx, conn, &ready); err != nil || ready.Type != "ready" || ready.HubPair == nil || ready.HubPair.HomeWorker != origin {
		t.Fatalf("Worker ready = %+v, %v", ready, err)
	}
}

func TestPairTaskReconcilesReceiptBeforeHistoryArrives(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	device := protocol.Token()
	if _, err = h.db.ExecContext(ctx, "INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)", device, "Fixture", "macOS", bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	receipt := protocol.TaskReceipt{Dispatch: protocol.Dispatch{TaskID: "task-keep", ProjectID: "demo", Agent: protocol.AgentCodex, Prompt: "run once"}, State: "completed", UpdatedAt: time.Now().UnixMilli(), Detail: "done"}
	receipts := []protocol.TaskReceipt{receipt}
	if err = prepareTaskReceipts(ctx, tx, device, receipts); err != nil {
		t.Fatal(err)
	}
	if err = reconcileTaskReceipts(ctx, tx, device, receipts); err != nil {
		t.Fatal(err)
	}
	if err = reconcileTaskReceipts(ctx, tx, device, receipts); err != nil {
		t.Fatal(err)
	}
	job, err := takePairDispatch(ctx, tx, device, protocol.Message{})
	if err != nil || job != nil {
		t.Fatalf("terminal receipt was redispatched: %+v %v", job, err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	events, err := h.readEvents(context.Background(), receipt.Dispatch.TaskID, 0)
	if err != nil || len(events) != 1 || events[0].Kind != "completed" {
		b, _ := json.Marshal(events)
		t.Fatalf("receipt events: %s %v", b, err)
	}
}

func newReplicaPair(t *testing.T) (*Server, *Server) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	options := ClusterOptions{Key: protocol.Token(), WorkerIdentity: "https://office.example.test",
		HomeWorker: "https://worker.home.example.test", HomeWeb: "https://phone.home.example.test", OfficeWeb: "https://phone.office.example.test"}
	node := func(role, origin string) *Server {
		t.Helper()
		h, err := New(filepath.Join(dir, role+".db"), origin, protocol.Token())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		config := options
		config.Node = role
		if err := h.ConfigureCluster(ctx, config); err != nil {
			t.Fatal(err)
		}
		return h
	}
	return node(protocol.OfficeHub, options.WorkerIdentity), node(protocol.HomeHub, "https://home.example.test")
}

func TestReplicaHeartbeatWhileWriterBusy(t *testing.T) {
	office, home := newReplicaPair(t)
	x := replicaExchange{Pair: office.cluster.pair.ID, Node: protocol.OfficeHub, Workers: []string{protocol.Token()}}
	tx, err := home.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE hub_cluster_state SET clock=clock+1"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := home.applyReplicaExchange(ctx, x); err != nil || !home.workerOnlineOnPeer(x.Workers[0]) {
		t.Fatalf("heartbeat blocked by writer: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	x.Through = 1 << 50
	if err := home.applyReplicaExchange(t.Context(), x); err == nil {
		t.Fatal("heartbeat accepted a checkpoint beyond issued changes")
	}
}

func TestReplicaWindowSlowCommitAndTimeout(t *testing.T) {
	var window replicaWindow
	window.backoff(256, 74000)
	for range 5 {
		window.backoff(window.limit(), 3000)
	}
	if window.limit() != 8 {
		t.Fatalf("slow successful commits reduced the window to %d", window.limit())
	}
	window.backoff(8, 0)
	window.backoff(4, 5000)
	if window.limit() != 4 {
		t.Fatalf("transport backoff lost, got %d", window.limit())
	}
	for range 3 {
		window.success(4, time.Second)
	}
	if window.limit() != 8 {
		t.Fatalf("window did not recover, got %d", window.limit())
	}
}

func TestReplicaPageBackoffAndRecovery(t *testing.T) {
	office, home := newReplicaPair(t)
	ctx := t.Context()
	device := protocol.Token()
	if _, err := office.db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'Fixture','windows',X'00')", device); err != nil {
		t.Fatal(err)
	}
	if _, err := office.db.Exec(`WITH RECURSIVE numbers(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM numbers WHERE i<520)
		INSERT INTO worker_event_receipts(device_id,event_id) SELECT ?,i FROM numbers`, device); err != nil {
		t.Fatal(err)
	}
	c := office.cluster
	c.client.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	if _, err := office.exchangeCluster(ctx); err == nil || c.outbound.limit() != 128 {
		t.Fatalf("expected timeout backoff, got limit %d, err %v", c.outbound.limit(), err)
	}
	handler := home.WorkerHandler()
	dropResponse := true
	c.client.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if dropResponse && w.Code == http.StatusOK {
			// Simulate a proxy timing out after the primary committed. The
			// shorter retry must accept the full original acknowledgement.
			dropResponse = false
			w = httptest.NewRecorder()
			w.WriteHeader(http.StatusGatewayTimeout)
		}
		return w.Result(), nil
	})
	if _, err := office.exchangeCluster(ctx); err == nil || c.outbound.limit() != 64 {
		t.Fatalf("expected 504 backoff, got limit %d, err %v", c.outbound.limit(), err)
	}
	home.lastSlowSQLiteWrite.Store(&slowSQLiteWrite{At: 1, Operation: "cluster_apply", HeldMS: 4000})
	// The same sample recurs on subsequent replies. Only one reduction
	// should occur, then three fast pages earn a larger window.
	for _, want := range []int{16, 16, 16, 32} {
		if _, err := office.exchangeCluster(ctx); err != nil {
			t.Fatal(err)
		}
		if c.outbound.limit() != want {
			t.Fatalf("page limit=%d, want %d", c.outbound.limit(), want)
		}
	}
	for range 20 {
		busy, err := office.exchangeCluster(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !busy {
			break
		}
	}
	var n int
	if err := home.db.QueryRow("SELECT count(*) FROM worker_event_receipts WHERE device_id=?", device).Scan(&n); err != nil || n != 520 {
		t.Fatalf("missing replicated rows: count=%d err=%v", n, err)
	}
	if page, err := office.readReplicaExchange(ctx); err != nil || page.Backlog != 0 {
		t.Fatalf("unacknowledged changes: %d err=%v", page.Backlog, err)
	}
}

func TestHubPairMergesConcurrentQueues(t *testing.T) {
	ctx := t.Context()
	office, home := newReplicaPair(t)
	apply := func(target, source *Server) {
		t.Helper()
		batch, err := source.readReplicaExchange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := target.applyReplicaExchange(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	execute := func(target *Server, query string, args ...any) {
		t.Helper()
		if _, err := target.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	device := protocol.Token()
	execute(office, "INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)", device, "Fixture", "macOS", bytes.Repeat([]byte{1}, 32))
	execute(office, "INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES('session',?,'native','work','idle',1)", device)
	apply(home, office)
	apply(office, home)
	for _, entry := range []struct {
		node       *Server
		id, task   string
		replyState string
	}{{office, "office", "running", "queued"}, {home, "home", "claimed", "received"}} {
		execute(entry.node, `INSERT INTO tasks(id,device_id,project_id,prompt,status,created_at,updated_at) VALUES(?,?,'work','test',?,1,1)`, entry.id, device, entry.task)
		execute(entry.node, `INSERT INTO session_replies(id,session_id,project_id,issuer_id,body,state,expires_at) VALUES(?,'session','work','app','test',?,10)`, entry.id, entry.replyState)
	}
	execute(office, "UPDATE devices SET revoked=1 WHERE id=?", device)
	execute(home, "UPDATE devices SET name='Updated independently' WHERE id=?", device)
	apply(home, office)
	apply(office, home)
	for _, h := range []*Server{office, home} {
		var running, received, other string
		var revoked bool
		if err := h.db.QueryRowContext(ctx, "SELECT id FROM tasks WHERE status='running'").Scan(&running); err != nil {
			t.Fatal(err)
		}
		if err := h.db.QueryRowContext(ctx, "SELECT r.id, (SELECT state FROM session_replies WHERE id='office') FROM session_replies r WHERE r.state='received'").Scan(&received, &other); err != nil {
			t.Fatal(err)
		}
		if err := h.db.QueryRowContext(ctx, "SELECT revoked FROM devices WHERE id=?", device).Scan(&revoked); err != nil || !revoked {
			t.Fatalf("revocation was not preserved: %v %v", revoked, err)
		}
		if running != "office" || received != "home" || other != "unknown" {
			t.Fatalf("conflicting queues did not reconcile: %s %s %s", running, received, other)
		}
	}
}
