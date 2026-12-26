package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

type workerNetwork struct {
	mu      sync.Mutex
	offline bool
	conn    net.Conn
}

type hijackRecorder struct {
	http.ResponseWriter
	capture func(net.Conn)
}

func (r hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(r.ResponseWriter).Hijack()
	if err == nil {
		r.capture(conn)
	}
	return conn, rw, err
}

func (n *workerNetwork) decorate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workers/connect" {
			next.ServeHTTP(w, r)
			return
		}
		n.mu.Lock()
		offline := n.offline
		n.mu.Unlock()
		if offline {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(hijackRecorder{ResponseWriter: w, capture: func(conn net.Conn) {
			n.mu.Lock()
			defer n.mu.Unlock()
			if n.offline {
				_ = conn.Close()
				return
			}
			n.conn = conn
		}}, r)
	})
}

func (n *workerNetwork) setOffline(value bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.offline = value
	if value && n.conn != nil {
		_ = n.conn.Close()
		n.conn = nil
	}
}

func TestManualAndManagedReplay(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	binary := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("build Codex fixture: %v: %s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
	defer cancel()
	home := t.TempDir()
	network := &workerNetwork{}
	s, admin, cfg, path := startConfiguredWorker(t, ctx, binary, func(c *Config) {
		c.CodexHome = home
		c.ObserveSince = time.Now().UnixMilli() - 100
	}, network.decorate, nil)
	project := cfg.Projects[0].Root
	rollout := testRollout(t, home, "manual-session", project)
	writeRollout(t, rollout, time.Now(), "event_msg", map[string]string{"type": "task_started", "turn_id": "manual-turn"})
	writeRollout(t, rollout, time.Now(), "response_item", assistantMessage("manual online output"))
	outside := testRollout(t, home, "outside-session", t.TempDir())
	writeRollout(t, outside, time.Now(), "response_item", assistantMessage("unauthorized secret"))
	manual := protocol.SessionID(cfg.DeviceID, "manual", "manual-session")
	managed := protocol.ManagedSessionID("replay-task")
	waitTimeline(t, ctx, s, admin, manual, "manual online output")
	hookObservation(t, ctx, path, "PermissionRequest", project)

	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", map[string]string{
		"id": "replay-task", "deviceId": cfg.DeviceID, "projectId": "work", "prompt": "offline replay exercise",
	}, http.StatusCreated)
	var approvals []protocol.Approval
	waitFor(t, ctx, func() bool {
		approvals = readJSON[[]protocol.Approval](t, s, admin, "/v1/admin/approvals")
		return len(approvals) == 2
	})
	for _, a := range approvals {
		switch a.SessionID {
		case manual:
			if a.RemoteDecision || a.CanApprove || !strings.Contains(a.Text, "printf local") {
				t.Fatalf("bad manual approval: %+v", a)
			}
		case managed:
			if !a.RemoteDecision || !a.CanApprove {
				t.Fatalf("bad managed approval: %+v", a)
			}
		default:
			t.Fatalf("unexpected approval: %+v", a)
		}
	}
	sessions := readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions")
	if len(sessions) != 2 {
		t.Fatalf("expected both authorized sessions only: %+v", sessions)
	}
	before := waitTimeline(t, ctx, s, admin, manual, "manual online output").Seq
	network.setOffline(true)
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && !d.Online })
	tail := rolloutJSON(t, time.Now(), "response_item", assistantMessage("manual output while disconnected"))
	appendRollout(t, rollout, tail[:len(tail)/2])
	if err := os.WriteFile(filepath.Join(project, ".replay-release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	waitFor(t, ctx, func() bool { return localEventPresent(t, box, "managed output while disconnected") })
	if localEventPresent(t, box, "manual output while disconnected") {
		t.Fatal("an incomplete JSONL record was published")
	}
	appendRollout(t, rollout, tail[len(tail)/2:])
	waitFor(t, ctx, func() bool { return localEventPresent(t, box, "manual output while disconnected") })
	hookObservation(t, ctx, path, "PostToolUse", project)
	network.setOffline(false)

	manualEvent := waitTimeline(t, ctx, s, admin, manual, "manual output while disconnected")
	if manualEvent.Seq <= before {
		t.Fatal("cursor did not advance")
	}
	waitTimeline(t, ctx, s, admin, managed, "managed output while disconnected")
	waitFor(t, ctx, func() bool {
		state := readJSON[protocol.Task](t, s, admin, "/v1/admin/tasks/replay-task")
		return state.Status == "completed"
	})
	waitFor(t, ctx, func() bool { return len(readJSON[[]protocol.Approval](t, s, admin, "/v1/admin/approvals")) == 0 })
	resumed := readJSON[[]protocol.Event](t, s, admin, fmt.Sprintf("/v1/admin/sessions/%s/events?after=%d", manual, before))
	count := 0
	for _, e := range resumed {
		if e.Seq <= before {
			t.Fatalf("replay ignored cursor: %+v", e)
		}
		if e.Text == "manual output while disconnected" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one replayed record, got %d", count)
	}
}

func TestNativeManualCodexRollout(t *testing.T) {
	binary := os.Getenv("AGENTTETHER_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set AGENTTETHER_TEST_CODEX_BINARY for authenticated native Codex smoke testing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	s, admin, cfg, _ := startConfiguredWorker(t, ctx, binary, func(c *Config) { c.ObserveSince = time.Now().UnixMilli() }, nil, nil)
	cmd := exec.CommandContext(ctx, binary, "exec", "--skip-git-repo-check", "--sandbox", "read-only", "Reply with exactly AGENTTETHER_MANUAL_OBSERVED. Do not call tools or write files.")
	cmd.Dir = cfg.Projects[0].Root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("local Codex failed: %v: %s", err, output)
	}
	var manual string
	waitFor(t, ctx, func() bool {
		for _, session := range readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions") {
			if session.Source == "manual" && session.DeviceID == cfg.DeviceID && session.ProjectID == "work" {
				manual = session.ID
				return true
			}
		}
		return false
	})
	waitTimeline(t, ctx, s, admin, manual, "AGENTTETHER_MANUAL_OBSERVED")
}

func testRollout(t *testing.T, home, id, cwd string) string {
	t.Helper()
	return testRolloutAt(t, home, id, cwd, time.Now())
}

func testRolloutAt(t *testing.T, home, id, cwd string, created time.Time) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", filepath.FromSlash(created.UTC().Format("2006/01/02")))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-"+id+".jsonl")
	writeRollout(t, path, created, "session_meta", map[string]string{"id": id, "cwd": cwd, "originator": "codex_cli_rs"})
	return path
}

func rolloutJSON(t *testing.T, created time.Time, kind string, payload any) []byte {
	t.Helper()
	d, err := json.Marshal(map[string]any{"timestamp": created, "type": kind, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	return append(d, '\n')
}

func writeRollout(t *testing.T, path string, created time.Time, kind string, payload any) {
	t.Helper()
	appendRollout(t, path, rolloutJSON(t, created, kind, payload))
}

func appendRollout(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
}

func assistantMessage(text string) map[string]any {
	return map[string]any{"type": "message", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": text}}}
}

func hookObservation(t *testing.T, ctx context.Context, path, name, cwd string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"hook_event_name": name, "session_id": "manual-session", "turn_id": "manual-turn",
		"cwd": cwd, "tool_name": "Bash", "tool_input": map[string]string{"command": "printf local"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := CaptureHook(ctx, path, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func localEventPresent(t *testing.T, box *outbox, text string) bool {
	t.Helper()
	var existing int
	if err := box.db.QueryRow("SELECT EXISTS(SELECT 1 FROM outbox WHERE json_extract(body,'$.text')=?)", text).Scan(&existing); err != nil {
		if errors.Is(err, context.Canceled) {
			return false
		}
		t.Fatal(err)
	}
	return existing != 0
}

func readJSON[T any](t *testing.T, s *httptest.Server, admin, path string) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(adminCall(t, s, admin, http.MethodGet, path, http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func waitTimeline(t *testing.T, ctx context.Context, s *httptest.Server, admin, id, text string) protocol.Event {
	t.Helper()
	var match protocol.Event
	waitFor(t, ctx, func() bool {
		for _, session := range readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions") {
			if session.ID != id {
				continue
			}
			for _, e := range readJSON[[]protocol.Event](t, s, admin, "/v1/admin/sessions/"+id+"/events") {
				if strings.Contains(e.Text, text) {
					match = e
					return true
				}
			}
		}
		return false
	})
	return match
}

func waitFor(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	for !condition() {
		select {
		case <-ctx.Done():
			t.Fatalf("condition not met: %v", ctx.Err())
		case <-time.After(40 * time.Millisecond):
		}
	}
}

func TestOlderSessionRespectsOptInCutoff(t *testing.T) {
	ctx := context.Background()
	home, project := t.TempDir(), t.TempDir()
	cfg := Config{CodexHome: home, ObserveSince: time.Now().Add(-time.Minute).UnixMilli()}
	if err := cfg.AddProject("work", "Work", project); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "sessions", "2020", "01", "01")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-long-lived.jsonl")
	writeRollout(t, path, time.Now().Add(-48*time.Hour), "session_meta", map[string]string{"id": "long-lived", "cwd": project})
	writeRollout(t, path, time.Now().Add(-time.Hour), "response_item", assistantMessage("before opt-in"))
	writeRollout(t, path, time.Now(), "response_item", assistantMessage("live output from the older session"))
	// Reading a native session must never upload its raw user prompt.
	writeRollout(t, path, time.Now(), "response_item", map[string]any{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": "local prompt"}}})
	box, err := openOutbox(filepath.Join(t.TempDir(), "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	w := taskWorker{ctx: ctx, outbox: box, wake: make(chan struct{}, 1)}
	var discovery rolloutDiscovery
	for range 2 {
		if err := w.scanRollouts(cfg, &discovery); err != nil {
			t.Fatal(err)
		}
	}
	events, _, _, err := box.batch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Text != "live output from the older session" {
		t.Fatalf("unexpected observed events: %+v", events)
	}
}

func TestExistingSessionAppearsAfterObservationGrant(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home, project := t.TempDir(), t.TempDir()
	s, admin, cfg, config := startConfiguredWorker(t, ctx, "", func(c *Config) {
		c.CodexHome = home
		c.ObserveSince = time.Now().UnixMilli()
	}, nil, nil)
	history := time.Now().Add(-72 * time.Hour)
	dir := filepath.Join(home, "sessions", history.Format("2006"), history.Format("01"), history.Format("02"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-existing-session.jsonl")
	writeRollout(t, path, history, "session_meta", map[string]string{
		"id": "existing-session", "cwd": project, "originator": "agenttether", "source": "vscode", "thread_source": "user",
	})
	for id, source := range map[string]string{"managed-session": "", "child-session": "subagent"} {
		other := filepath.Join(dir, "rollout-"+id+".jsonl")
		writeRollout(t, other, history, "session_meta", map[string]string{
			"id": id, "cwd": project, "originator": "agenttether", "thread_source": source,
		})
		writeRollout(t, other, history.Add(time.Second), "event_msg", map[string]string{"type": "task_started"})
	}
	writeRollout(t, path, history.Add(time.Second), "event_msg", map[string]string{"type": "task_started"})
	writeRollout(t, path, history.Add(2*time.Second), "event_msg", map[string]any{
		"type": "item_completed", "item": map[string]string{"type": "CommandExecution", "status": "Completed"},
	})
	writeRollout(t, path, history.Add(3*time.Second), "response_item", assistantMessage("old assistant text stays local"))
	writeRollout(t, path, history.Add(4*time.Second), "event_msg", map[string]string{"type": "task_complete"})
	appendRollout(t, filepath.Join(home, "session_index.jsonl"), []byte("{\"id\":\"existing-session\",\"thread_name\":\"已有的 Codex 会话\"}\n"))

	box, err := openOutbox(config)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	waitFor(t, ctx, func() bool {
		var exists bool
		err := box.db.QueryRow("SELECT EXISTS(SELECT 1 FROM observation_cursor WHERE native_id='existing-session')").Scan(&exists)
		return err == nil && exists
	})
	if sessions := readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions"); len(sessions) != 0 {
		t.Fatalf("unapproved session was shared: %+v", sessions)
	}
	if err := os.Chtimes(path, history, history); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddObservedProject("watch", "Watched project", project, true); err != nil {
		t.Fatal(err)
	}
	if err := Save(config, cfg); err != nil {
		t.Fatal(err)
	}
	id := protocol.SessionID(cfg.DeviceID, "manual", "existing-session")
	waitFor(t, ctx, func() bool {
		sessions := readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions")
		return len(sessions) == 1 && sessions[0].ID == id && sessions[0].ProjectID == "watch" &&
			sessions[0].Title == "已有的 Codex 会话" && sessions[0].Status == "idle" &&
			sessions[0].UpdatedAt == history.Add(4*time.Second).UnixMilli()
	})
	events := readJSON[[]protocol.Event](t, s, admin, "/v1/admin/sessions/"+id+"/events")
	want := []string{"session_started", "running", "tool", "turn_completed"}
	if len(events) != len(want) {
		t.Fatalf("unexpected existing session timeline: %+v", events)
	}
	for i, event := range events {
		if event.Kind != want[i] {
			t.Fatalf("expected %s at step %d, got %+v", want[i], i, event)
		}
	}
	if _, err := cfg.ResolveProject("watch"); err == nil {
		t.Fatal("Worker allowed dispatch into an observation-only project")
	}
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", map[string]string{
		"id": "blocked-watch-task", "deviceId": cfg.DeviceID, "projectId": "watch", "prompt": "verify dispatch authorization",
	}, http.StatusForbidden)
	writeRollout(t, path, time.Now(), "event_msg", map[string]string{"type": "task_started"})
	writeRollout(t, path, time.Now(), "response_item", assistantMessage("new progress in the same session"))
	waitTimeline(t, ctx, s, admin, id, "new progress in the same session")
	waitFor(t, ctx, func() bool {
		sessions := readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions?view=recent")
		return len(sessions) == 1 && sessions[0].ID == id && sessions[0].Status == "running"
	})
}

func TestObservedModelEffort(t *testing.T) {
	var record rolloutRecord
	if err := json.Unmarshal([]byte(`{"type":"turn_context","payload":{"turn_id":"t1","model":"test-model","effort":"xhigh"}}`), &record); err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"xhigh", "", "invalid effort"} {
		record.Payload.Effort = effort
		event, ok := projectRollout(record)
		want := ""
		if effort == "xhigh" {
			want = effort
		}
		if !ok || event.Kind != "turn_model" || event.Model != "test-model" || event.ReasoningEffort != want {
			t.Fatalf("unexpected model event: %+v", event)
		}
	}
}
