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
