package hub

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestUnchangedHeartbeatAvoidsDiskCommit(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://test.example.com", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := protocol.Token()
	at := time.Now().Unix() - 195
	now := at
	if _, err := s.db.Exec("INSERT INTO devices(id,name,platform,public_key,last_seen) VALUES(?,'win','windows',X'00',?)", id, at); err != nil {
		t.Fatal(err)
	}
	reader, err := s.reader().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	version := func() int {
		var v int
		if err := reader.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	agents := []string{protocol.AgentCodex}
	beat := func(projects string) {
		t.Helper()
		if err := s.heartbeatAt(t.Context(), id, nil, []byte(projects), &agents, now); err != nil {
			t.Fatal(err)
		}
	}
	beat("[]")
	if _, err := s.db.Exec("UPDATE devices SET last_seen=? WHERE id=?", at, id); err != nil {
		t.Fatal(err)
	}
	before := version()
	commits := 0
	for range 12 {
		now += 15
		beat("[]")
		if v := version(); before != v {
			commits++
			before = v
		}
	}
	t.Logf("SQLite commits from 12 unchanged heartbeats: %d", commits)
	if commits != 3 {
		t.Errorf("expected 3 persisted minute updates, got %d", commits)
	}
	now += 15
	beat("[]")
	w := httptest.NewRecorder()
	s.list(w, httptest.NewRequest("GET", "/v1/admin/devices", nil))
	var devices []protocol.Device
	if err := json.Unmarshal(w.Body.Bytes(), &devices); err != nil || len(devices) != 1 || devices[0].LastSeen != now {
		t.Fatalf("recent heartbeat not visible, err=%v", err)
	}
	var last int64
	var projects string
	saved := func() {
		t.Helper()
		if err := s.db.QueryRow("SELECT last_seen,projects FROM devices WHERE id=?", id).Scan(&last, &projects); err != nil {
			t.Fatal(err)
		}
	}
	saved()
	if last != now-15 {
		t.Fatal("did not coalesce most recent heartbeat")
	}
	changed := `[{"id":"one","name":"One"}]`
	beat(changed)
	saved()
	if projects != changed || last != now {
		t.Fatal("project change not durable")
	}
	if _, err := s.db.Exec("UPDATE devices SET last_seen=? WHERE id=?", at-200, id); err != nil {
		t.Fatal(err)
	}
	beat(changed)
	saved()
	if last != now {
		t.Fatal("long-running connection did not persist presence")
	}
	agents = []string{}
	before = version()
	beat(changed)
	if version() == before {
		t.Fatal("agent changes were coalesced")
	}
	if _, err := s.db.Exec("UPDATE devices SET last_seen=? WHERE id=?", now-15, id); err != nil {
		t.Fatal(err)
	}
	beat(changed)
	s.disconnect(id, nil)
	saved()
	if last != now {
		t.Fatal("disconnect lost recent heartbeat")
	}
}

func TestIdleWorkerPollDoesNotCommit(t *testing.T) {
	_, s := newReplicaPair(t)
	ctx := t.Context()
	id := protocol.Token()
	if _, err := s.db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'win','windows',X'00')", id); err != nil {
		t.Fatal(err)
	}
	reader, err := s.reader().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	version := func() int {
		var v int
		if err := reader.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	msg := protocol.Message{ReplayDone: true, HubPairCapable: true, PollSessionDeletion: true, SessionDeletes: true, PollReply: true, ReplyInbox: true, PollProjectCreation: true, PollSessionAction: true, PollDesktopDecision: true, PollReplyReceipts: true, TeamWorkflows: true, WorkflowTasks: true, ClaudeStops: &[]protocol.ClaudeStopTarget{}, CodexModels: &[]protocol.CodexModel{}, ClaudeModels: &[]protocol.CodexModel{}}
	poll := func() {
		t.Helper()
		if _, err := s.syncTasks(ctx, id, nil, msg); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	v := version()
	commits := 0
	for range 12 {
		poll()
		if now := version(); now != v {
			commits++
			v = now
		}
	}
	t.Logf("commits from 12 unchanged full Worker polls: %d", commits)
	if commits != 0 {
		t.Error("idle Worker poll dirtied SQLite")
	}
}

// A deferred acknowledgement must never change delivery, even if the
// primary restarts before it gets around to deleting its own log rows.
func TestReplicaBoundedAckCleanup(t *testing.T) {
	office, home := newReplicaPair(t)
	ctx := t.Context()
	send := func(src, dst *Server) replicaExchange {
		t.Helper()
		x, err := src.readReplicaExchange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := dst.applyReplicaExchange(ctx, x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	seed := func(s *Server) {
		t.Helper()
		if _, err := s.db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'dev','windows',X'00')", protocol.Token()); err != nil {
			t.Fatal(err)
		}
	}
	retained := func() int {
		t.Helper()
		var count int
		if err := home.db.QueryRow("SELECT count(*) FROM hub_cluster_log").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	for range 3 {
		send(office, home)
		send(home, office)
	}
	home.cluster.pendingSince = time.Now().Add(-time.Minute)
	send(office, home)
	seed(home)
	x := send(home, office)
	if len(x.Changes) != 1 {
		t.Fatalf("want one change, got %d", len(x.Changes))
	}
	ack := send(office, home)
	if retained() != 1 || home.cluster.pendingAck != ack.Through || ack.Through <= 0 {
		t.Fatal("standalone acknowledgement was not batched")
	}
	again := send(home, office)
	if len(again.Changes) != 0 || again.Backlog != 0 {
		t.Fatal("acknowledged change resent")
	}
	for _, n := range []int64{ack.Through - 1, ack.Through + 1} {
		bad := ack
		bad.Through = n
		if home.applyReplicaExchange(ctx, bad) == nil {
			t.Fatal("accepted invalid acknowledgement")
		}
	}
	home.cluster.pendingAck = 0
	home.cluster.pendingSince = time.Time{}
	if page := send(home, office); len(page.Changes) != 1 {
		t.Fatalf("lost uncollected log rows")
	}
	send(office, home)
	seed(home)
	if page := send(home, office); len(page.Changes) != 1 || page.Backlog != 1 || page.Changes[0].Seq != ack.Through+1 {
		t.Fatalf("failed to deliver new row")
	}
	send(office, home)
	if retained() != 2 {
		t.Fatal("small consecutive acknowledgements triggered deletion")
	}
	home.cluster.pendingSince = time.Now().Add(-13 * time.Second)
	send(office, home)
	if retained() != 0 || home.cluster.pendingAck != 0 {
		t.Fatal("aged log not cleaned")
	}
	seed(home)
	send(home, office)
	send(office, home)
	if retained() != 1 {
		t.Fatal("expected a fresh batch")
	}
	seed(office)
	send(office, home)
	if retained() != 0 || home.cluster.pendingAck != 0 {
		t.Fatal("inbound changes did not collect acknowledged rows")
	}
	var n int
	if err := home.db.QueryRow("SELECT count(*) FROM devices").Scan(&n); err != nil || n != 4 {
		t.Fatalf("device rows=%d, err=%v", n, err)
	}
	if home.cluster.deferCleanup(1, 65) || office.cluster.deferCleanup(1, 2) {
		t.Fatal("large batch or standby cleanup was postponed")
	}
}

func TestSQLiteCheckpointCadence(t *testing.T) {
	for _, v := range []struct {
		x       sqliteCheckpoint
		seconds int
	}{
		{sqliteCheckpoint{Frames: 100, Copied: 100}, 25},
		{sqliteCheckpoint{Frames: 1000, Copied: 1000}, 12},
		{sqliteCheckpoint{Frames: 3000, Copied: 3000}, 5},
		{sqliteCheckpoint{Frames: 8, Copied: 6}, 5},
		{sqliteCheckpoint{Busy: 1}, 5},
	} {
		if got := v.x.nextDelay(); got != time.Duration(v.seconds)*time.Second {
			t.Errorf("next=%v %+v", got, v)
		}
	}
	for path, want := range map[string]string{"D:": "D", "e:": "E", `\\server\folder`: "", "/home": "", "C:/db": "", "1:": "", "": ""} {
		if v := driveLetter(path); v != want {
			t.Fatalf("drive letter %q", v)
		}
	}
}

func TestWorkerPollFiltersInactiveRepliesButPreservesReceipts(t *testing.T) {
	_, s := newReplicaPair(t)
	ctx := t.Context()
	device, other := protocol.Token(), protocol.Token()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{device, other} {
		exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'win','windows',X'00')", id)
		exec("INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,?,'project','idle',1)", id, id, id)
	}
	now := time.Now().UnixMilli()
	add := func(id, session, state string, expires int64) {
		t.Helper()
		exec("INSERT INTO session_replies(id,session_id,project_id,issuer_id,body,state,expires_at) VALUES(?,?,'project','app','test',?,?)", id, session, state, expires)
	}
	add("completed", device, "completed", now)
	add("old", device, "unknown", now-25*time.Hour.Milliseconds())
	add("recent", device, "accepted", now)
	add("foreign", other, "sending", now-1)
	check := func(expect workerQueues) {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		got, err := pendingWorkerQueues(ctx, tx, device)
		if err != nil || got != expect {
			t.Fatalf("pending queues = %+v (%v), want %+v", got, err, expect)
		}
	}
	check(workerQueues{})
	poll := func() protocol.Message {
		t.Helper()
		msg, err := s.syncTasks(ctx, device, nil, protocol.Message{
			HubPairCapable: true, ReplayDone: true, PollReply: true, PollReplyReceipts: true, ReplyInbox: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	if m := poll(); m.Reply != nil || len(m.RestoreReplyIDs) != 1 || m.RestoreReplyIDs[0] != "recent" {
		t.Fatalf("unexpected restore after empty poll: %+v", m.RestoreReplyIDs)
	}
	for _, state := range []string{"queued", "sending", "received"} {
		add(state, device, state, now-1)
		check(workerQueues{replies: true})
		if m := poll(); m.Reply != nil {
			t.Fatal("offered an expired reply")
		}
		check(workerQueues{})
		var got string
		if err := s.db.QueryRow("SELECT state FROM session_replies WHERE id=?", state).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (state == "queued" && got != "expired") || (state != "queued" && got != "unknown") {
			t.Fatalf("%s expired as %s", state, got)
		}
	}
	var foreign string
	if err := s.db.QueryRow("SELECT state FROM session_replies WHERE id='foreign'").Scan(&foreign); err != nil || foreign != "sending" {
		t.Fatalf("other device reply changed: %q (%v)", foreign, err)
	}
	exec("INSERT INTO session_actions(id,session_id,project_id,issuer_id,kind,turn_id,state,expires_at) VALUES('a',?,'project','app','stop','turn','queued',?)", device, now)
	exec("INSERT INTO desktop_decisions(session_id,approval_id,issuer_id,decision,state,expires_at) VALUES(?,'approval','app','approve','queued',?)", device, now)
	exec("INSERT INTO session_deletions(id,session_id,issuer_id,session_updated_at,state,expires_at) VALUES('d',?,'app',1,'sending',?)", device, now)
	exec("INSERT INTO project_creations(id,device_id,issuer_id,project_id,name,expires_at) VALUES('p',?,'app','demo','name',?)", device, now)
	check(workerQueues{actions: true, decisions: true, deletions: true, projects: true})
}

func TestCheckpointPressureCounters(t *testing.T) {
	first := &checkpointPressure{total: 100, idle: 40, AvailableMB: 100, MemoryPct: 90, Faults: 222, WorkingMB: 17}
	first.cpuSince(nil)
	if first.CPUPct != -1 {
		t.Fatal("missing baseline reported as known usage")
	}
	prev := &sqliteCheckpoint{Pressure: first}
	sample := &checkpointPressure{total: 200, idle: 65}
	sample.cpuSince(prev)
	if sample.CPUPct != 75 {
		t.Fatalf("CPU = %d%%", sample.CPUPct)
	}
	for _, bad := range []*checkpointPressure{{total: 90, idle: 42}, {total: 105, idle: 49}, {total: 200, idle: 30}} {
		bad.cpuSince(prev)
		if bad.CPUPct != -1 {
			t.Fatal("accepted inconsistent counters")
		}
	}
	var old sqliteCheckpoint
	if old.Pressure.detail() != "" || (&checkpointPressure{MemoryPct: 101}).detail() != "" || (&checkpointPressure{CPUPct: 101}).detail() != "" {
		t.Fatal("logged missing or invalid counters")
	}
	data, err := json.Marshal(prev)
	if err != nil {
		t.Fatal(err)
	}
	var got sqliteCheckpoint
	if err := json.Unmarshal(data, &got); err != nil || got.Pressure == nil || got.Pressure.total != 0 || got.Pressure.idle != 0 || got.Pressure.detail() != first.detail() {
		t.Fatalf("unexpected paired checkpoint %s: %v", data, err)
	}
}
