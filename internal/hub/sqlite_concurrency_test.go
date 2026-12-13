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
