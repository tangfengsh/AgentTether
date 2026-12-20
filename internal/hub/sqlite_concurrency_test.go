package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestAppReadsWhileSessionPoolIsOccupied(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test Hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range s.sessionReader().Stats().MaxOpenConnections {
		conn, err := s.sessionReader().Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, path := range []string{"/v1/app/ping", "/v1/admin/devices"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		if path == "/v1/app/ping" {
			s.Handler().ServeHTTP(response, request)
		} else {
			s.list(response, request)
		}
		if response.Code != http.StatusOK {
			t.Fatalf("%s was blocked by session queries: HTTP %d", path, response.Code)
		}
	}
}

func TestBrowsingWhileSQLiteWriterIsBusy(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test Hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := protocol.Token()
	if _, err := s.db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'Saved name','windows',X'00')", id); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE devices SET name='Uncommitted name' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	before := s.db.Stats().WaitCount
	heartbeat := make(chan error, 1)
	go func() { heartbeat <- s.recordHeartbeat(t.Context(), id, nil, []byte("[]"), nil) }()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for s.db.Stats().WaitCount == before {
		select {
		case <-deadline.C:
			t.Fatal("heartbeat did not wait for the writer")
		case <-ticker.C:
		}
	}

	type result struct {
		code int
		body string
	}
	response := make(chan result, 1)
	for _, path := range []string{"/v1/app/ping", "/v1/admin/devices"} {
		go func() {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, path, nil).WithContext(t.Context())
			if path == "/v1/app/ping" {
				s.Handler().ServeHTTP(w, r)
			} else {
				s.list(w, r)
			}
			response <- result{w.Code, w.Body.String()}
		}()
		select {
		case outcome := <-response:
			if outcome.code != http.StatusOK || path == "/v1/admin/devices" && !strings.Contains(outcome.body, "Saved name") {
				t.Fatalf("%s HTTP %d: %s", path, outcome.code, outcome.body)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s was blocked by the SQLite writer", path)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-heartbeat; err != nil {
		t.Fatal(err)
	}
}

func TestHomepageDoesNotQueueBehindHistory(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range s.sessionReader().Stats().MaxOpenConnections {
		c, err := s.sessionReader().Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, route := range []struct {
		url     string
		handler http.HandlerFunc
	}{
		{"sessions?limit=11&excludeManaged=1&space=default", s.sessions},
		{"workflow-acceptances?space=default", s.listWorkflowAcceptances},
	} {
		w := httptest.NewRecorder()
		route.handler(w, httptest.NewRequest("GET", "/v1/app/"+route.url, nil).WithContext(ctx))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", route.url, w.Code, w.Body.String())
		}
	}
	if s.timelineReader() == s.sessionReader() || s.timelineReader() == s.overviewReader() {
		t.Error("timeline pool shared with catalog")
	}
}

func TestModelRefreshSuppressesRedundantWrites(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "test.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES('pc','pc','windows',X'00')"); err != nil {
		t.Fatal(err)
	}
	save := func(name string, changed int) {
		if err := saveCodexModels(t.Context(), tx, "pc", []protocol.CodexModel{{ID: "model", Name: name}}); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tx.QueryRow("SELECT changes()").Scan(&n); err != nil || n != changed {
			t.Fatalf("changes=%d want %d err=%v", n, changed, err)
		}
	}
	save("First", 1)
	save("First", 0)
	save("Updated", 1)
	if _, err = tx.Exec("UPDATE worker_codex_models SET updated_at=0"); err != nil {
		t.Fatal(err)
	}
	save("Updated", 1)
}

func TestPassiveCheckpointDoesNotQueueBehindApplicationWriter(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "checkpoint with spaces.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	var durability int
	if err := s.db.QueryRow("PRAGMA synchronous").Scan(&durability); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); s.RunCheckpoints(run) }()
	defer func() { stop(); <-done }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		var pages int
		if err := s.db.QueryRow("PRAGMA wal_autocheckpoint").Scan(&pages); err != nil {
			t.Fatal(err)
		}
		if pages == 8192 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("maintenance did not start")
		}
		time.Sleep(time.Millisecond)
	}
	var after int
	if err := s.db.QueryRow("PRAGMA synchronous").Scan(&after); err != nil || after != durability {
		t.Fatalf("durability %v -> %v, %v", durability, after, err)
	}
	if _, err := s.db.Exec("CREATE TABLE checkpoint_example (n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO checkpoint_example VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := s.checkpoint(check); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.reader().QueryRowContext(check, "SELECT COUNT(*) FROM checkpoint_example").Scan(&n); err != nil || n != 0 {
		t.Fatalf("read uncommitted row count %d: %v", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := s.checkpoint(check); err != nil {
		t.Fatal(err)
	}
	if err := s.reader().QueryRowContext(check, "SELECT COUNT(*) FROM checkpoint_example").Scan(&n); err != nil || n != 1 {
		t.Fatalf("committed row count %d: %v", n, err)
	}
}

func TestSQLiteWriterReconnectRetainsSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub cache #1.db")
	s, err := New(path, "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Drop the idle physical connection as database/sql can do on cancellation.
	s.db.SetMaxIdleConns(0)
	s.db.SetMaxIdleConns(1)
	for _, check := range []struct {
		name string
		want int
	}{{"cache_size", -32768}, {"busy_timeout", 5000}, {"foreign_keys", 1}, {"wal_autocheckpoint", 8192}} {
		var got int
		if err := s.db.QueryRow("PRAGMA " + check.name).Scan(&got); err != nil || got != check.want {
			t.Errorf("reopened writer %s=%d, want %d: %v", check.name, got, check.want, err)
		}
	}
}

func TestSQLiteBatchTimingAcrossReplicaExchange(t *testing.T) {
	office, home := newReplicaPair(t)
	batch := &sqliteBatchTiming{Items: 7}
	tx, finish, err := home.beginSQLiteBatch(t.Context(), "cluster_apply", batch)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if err := batch.commit(tx); err != nil || batch.CommitMS == nil {
		t.Fatalf("missing commit timing: %v", err)
	}
	ms := int64(732)
	batch.CommitMS = &ms
	home.lastSlowSQLiteWrite.Store(&slowSQLiteWrite{At: 5, Operation: "cluster_apply", HeldMS: 940, WaitMS: 8, Batch: batch})
	message, err := home.readReplicaExchange(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if message.SlowSQLiteWrite == nil || message.SlowSQLiteWrite.detail() != " items=7 apply_ms=208 commit_ms=732" {
		t.Fatalf("missing phase timing in authenticated replica message: %+v", message.SlowSQLiteWrite)
	}
	office.logPeerSQLiteWrite(message.SlowSQLiteWrite)
	if office.cluster.peerSQLiteWriteAt.Load() != 5 {
		t.Fatal("peer did not accept slow batch timing")
	}
}

func TestWorkerSyncTimingSeparatesCommitAndValidatesPeerPhase(t *testing.T) {
	batch := &sqliteBatchTiming{}
	batch.enter("receipts")
	batch.since = time.Now().Add(-2 * time.Second)
	batch.enter("events")
	batch.enter("")
	if batch.Slowest != "receipts" || batch.PhaseMS < 2000 {
		t.Fatalf("longest worker phase not retained: %+v", batch)
	}
	commit := int64(450)
	batch.CommitMS = &commit
	sample := &slowSQLiteWrite{Operation: "worker_sync", Batch: batch, HeldMS: batch.PhaseMS + commit}
	if !strings.Contains(sample.detail(), " commit_ms=450 slowest=receipts phase_ms=") {
		t.Fatal(sample.detail())
	}
	batch.PhaseMS++
	if strings.Contains(sample.detail(), "slowest=") {
		t.Fatal("impossible peer phase duration was accepted")
	}
	batch.PhaseMS--
	batch.Slowest = "invalid\nphase"
	if strings.Contains(sample.detail(), "phase") {
		t.Fatal("unrecognized peer phase reached the log")
	}
}
