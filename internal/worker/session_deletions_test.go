package worker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

func TestDeleteWorkBuddySessionAfterReconnect(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("requires a supported Worker host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv(supervisedEnv, "0")
	network := &replyNetworkFixture{
		deleteOffers:  make(chan protocol.SessionDeletion, 8),
		deleteResults: make(chan protocol.Event, 8),
	}
	s, admin, cfg, _ := startConfiguredWorker(t, ctx, "", func(cfg *Config) {
		cfg.CodexHome = t.TempDir()
		cfg.ObserveSince = time.Now().UnixMilli()
		cfg.ObserveAllAgentSessions = true
	}, func(next http.Handler) http.Handler { return network.wrap(t, ctx, next) }, nil)

	dir := filepath.Join(home, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "delete-me.jsonl")
	keep := filepath.Join(dir, "keep-me.jsonl")
	seed := func(path, contents string) {
		writeAgentFixtureLine(t, path, map[string]any{
			"type": "message", "role": "user", "timestamp": time.Now(), "cwd": dir, "content": contents,
		})
		writeAgentFixtureLine(t, path, map[string]any{"type": "turn_completed", "timestamp": time.Now()})
	}
	seed(target, "delete this test conversation")
	seed(keep, "keep this test conversation")
	id := protocol.SessionID(cfg.DeviceID, "manual", agentTranscriptID(protocol.AgentWorkBuddy, "delete-me"))
	var session protocol.Session
	waitFor(t, ctx, func() bool {
		for _, item := range readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions") {
			if item.ID == id && item.CanDelete && item.Status == "idle" {
				session = item
				return true
			}
		}
		return false
	})
	client := *s.Client()
	var err error
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, data any, want int) []byte {
		t.Helper()
		body, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, method, s.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", s.URL)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		payload, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s: want %d, got %d: %s (%v)", method, path, want, resp.StatusCode, payload, err)
		}
		return payload
	}
	path := "/v1/app/sessions/" + id
	request("POST", path+"/deletion", map[string]any{"id": "delete-1", "updatedAt": session.UpdatedAt}, 401)
	request("POST", "/v1/app/login", map[string]string{"token": admin}, 201)
	request("POST", path+"/deletion", map[string]any{"id": "old-delete", "updatedAt": session.UpdatedAt - 1}, 409)
	confirmation := map[string]any{"id": "delete-1", "updatedAt": session.UpdatedAt}
	request("POST", path+"/deletion", confirmation, 202)

	nextOffer := func() protocol.SessionDeletion {
		t.Helper()
		select {
		case job := <-network.deleteOffers:
			return job
		case <-ctx.Done():
			t.Fatal("missing deletion offer")
			return protocol.SessionDeletion{}
		}
	}
	first := nextOffer()
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("lost offer must leave the native session intact: %v", err)
	}
	if state := request("GET", path+"/deletion", nil, 200); !bytes.Contains(state, []byte(`"state":"sending"`)) {
		t.Fatalf("Hub did not preserve the pending request: %s", state)
	}
	request("GET", path+"/timeline", nil, 200)
	if job := nextOffer(); job.ID != first.ID || job.ThreadID != first.ThreadID {
		t.Fatalf("unexpected replay: %+v", job)
	}
	nextResult := func() protocol.Event {
		t.Helper()
		select {
		case result := <-network.deleteResults:
			return result
		case <-ctx.Done():
			t.Fatal("missing deletion receipt")
			return protocol.Event{}
		}
	}
	firstResult := nextResult()
	if !firstResult.Success || firstResult.ControlID != "delete-1" {
		t.Fatalf("native deletion did not succeed: %+v", firstResult)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("WorkBuddy transcript still exists: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unrelated WorkBuddy conversation was affected: %v", err)
	}
	if result := nextResult(); result.ID != firstResult.ID || !result.Success {
		t.Fatalf("lost receipt was not replayed from local storage: %+v", result)
	}
	waitFor(t, ctx, func() bool {
		return bytes.Contains(request("GET", path+"/deletion", nil, 200), []byte(`"state":"deleted"`))
	})
	request("POST", path+"/deletion", confirmation, 202)
	request("GET", path+"/timeline", nil, 404)
	// An old observer can still hold a copy of the already deleted rollout.
	fence := filepath.Join(dir, "zz-new-session.jsonl")
	seed(target, "late replay for deleted session")
	seed(fence, "new unrelated session after the replay")
	waitFor(t, ctx, func() bool {
		for _, item := range readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions") {
			if item.Reference == agentTranscriptID(protocol.AgentWorkBuddy, "zz-new-session") {
				return true
			}
		}
		return false
	})
	request("GET", path+"/timeline", nil, 404)
}

func TestTraeDeletionKeepsOtherRowsAndFields(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, storageType := range []string{"text", "blob"} {
		path := filepath.Join(dir, storageType+".vscdb")
		paths = append(paths, path)
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("CREATE TABLE ItemTable(key TEXT PRIMARY KEY,value)"); err != nil {
			t.Fatal(err)
		}
		var data any = `{"list":[{"sessionId":"drop","messages":[]},{"sessionId":"keep","customValue":"keep"}],"version":42}`
		if storageType == "blob" {
			data = []byte(data.(string))
		}
		if _, err := db.Exec("INSERT INTO ItemTable VALUES(?,?),('extension','keep')", traeTranscriptKey, data); err != nil {
			t.Fatal(err)
		}
	}
	err := deleteTraeDBSession(context.Background(), paths, agentTranscriptID(protocol.AgentTrae, "drop"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		db, err := openTraeDB(path, "ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var data, storageType, other string
		if err := db.QueryRow("SELECT value,typeof(value) FROM ItemTable WHERE key=?", traeTranscriptKey).Scan(&data, &storageType); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT value FROM ItemTable WHERE key='extension'").Scan(&other); err != nil {
			t.Fatal(err)
		}
		if data != `{"list":[{"sessionId":"keep","customValue":"keep"}],"version":42}` || filepath.Base(path) != storageType+".vscdb" || other != "keep" {
			t.Fatalf("unrelated TRAE data changed: %s %s %s", data, storageType, other)
		}
	}
}

func TestCodexDeletionVerifiesNativeStatus(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses an isolated macOS Codex socket fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const id = "deletion-fixture-thread"
	home, active, received := desktopFixture(t, ctx, id, &root, nil, nil)
	if _, err := codex.ReplyToDesktopThread(ctx, codex.ControlSocket(desktopSocket(home)), root, false,
		protocol.SessionReply{ThreadID: id, Text: "fixture"}, func(context.Context) ([]string, string, error) {
			return nil, "fixture", nil
		}); err != nil {
		t.Fatal(err)
	}
	<-received
	active.Store(true)
	if err := codex.DeleteDesktopThread(ctx, codex.ControlSocket(desktopSocket(home)), root, false, id); err == nil {
		t.Fatal("running Codex thread must be protected")
	}
	active.Store(false)
	if err := codex.DeleteDesktopThread(ctx, codex.ControlSocket(desktopSocket(home)), root, false, id); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-received:
		if req.Method != "thread/delete" || req.Params.ThreadID != id {
			t.Fatalf("unexpected native delete: %+v", req)
		}
	case <-ctx.Done():
		t.Fatal("native delete was not delivered")
	}
}
