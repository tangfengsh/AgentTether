package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

func TestTaskDispatchControlsAndEventStream(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	binary := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, admin, cfg := startTaskWorker(t, ctx, binary)
	taskBody := map[string]string{"id": "run-1", "deviceId": cfg.DeviceID, "projectId": "work", "prompt": "Exercise task controls"}
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", taskBody, http.StatusCreated)
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", taskBody, http.StatusOK)
	base := "/v1/admin/tasks/run-1"
	stream, closeStream := openTaskStream(t, ctx, s, admin, base+"/events")
	defer closeStream()
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "claimed" })
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "running" })
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "output" && e.Text == "initial output" })
	a := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "approval" })
	if !a.CanApprove || !strings.Contains(a.Text, "test protected operation") {
		t.Fatalf("bad approval: %+v", a)
	}
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "accept-1", Kind: "approve", ApprovalID: a.ApprovalID, Decision: "accept"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool {
		return e.Kind == "control_result" && e.ControlID == "accept-1" && e.Success
	})
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Text == "first approval accept" })
	second := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "approval" })
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "reject-stale", Kind: "approve", ApprovalID: a.ApprovalID, Decision: "decline"}, http.StatusConflict)
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "decline-1", Kind: "approve", ApprovalID: second.ApprovalID, Decision: "decline"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Text == "second approval decline" })
	file := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "approval" })
	if !file.CanApprove || !strings.Contains(file.Text, "reviewable change") {
		t.Fatalf("bad file approval: %+v", file)
	}
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "accept-file", Kind: "approve", ApprovalID: file.ApprovalID, Decision: "accept"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Text == "file approval accept" })
	outside := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "approval" })
	if outside.CanApprove {
		t.Fatalf("file approval escapes the workspace: %+v", outside)
	}
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "accept-outside", Kind: "approve", ApprovalID: outside.ApprovalID, Decision: "accept"}, http.StatusConflict)
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "decline-outside", Kind: "approve", ApprovalID: outside.ApprovalID, Decision: "decline"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Text == "outside approval decline" })

	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "steer-1", Kind: "steer", Text: "follow-up text"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool {
		return e.Kind == "control_result" && e.ControlID == "steer-1" && e.Success
	})
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Text == "follow-up text" })
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "stop-1", Kind: "stop"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "control_result" && e.ControlID == "stop-1" && e.Success })
	last := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "stopped" })
	var persisted protocol.Task
	if err := json.Unmarshal(adminCall(t, s, admin, http.MethodGet, base, http.StatusOK), &persisted); err != nil || persisted.Status != "stopped" {
		t.Fatalf("unexpected terminal state: %+v, %v", persisted, err)
	}
	if last.Seq == 0 {
		t.Fatal("stream did not include an event cursor")
	}
	taskBody["id"] = "bad-project"
	taskBody["projectId"] = "unauthorized"
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", taskBody, http.StatusForbidden)
}

func TestRealCodexSmoke(t *testing.T) {
	binary := os.Getenv("AGENTTETHER_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set AGENTTETHER_TEST_CODEX_BINARY for an authenticated native Codex smoke test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	s, admin, cfg, configPath := startConfiguredWorker(t, ctx, binary, func(c *Config) {
		c.Projects = nil
	}, nil, nil)
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", map[string]string{
		"id": "codex-smoke", "deviceId": cfg.DeviceID,
		"prompt": "Reply with exactly AGENTTETHER_CODEX_OK. Do not call tools or modify files.",
	}, http.StatusCreated)
	task := readJSON[protocol.Task](t, s, admin, "/v1/admin/tasks/codex-smoke")
	if task.ProjectID != protocol.DefaultWorkspaceID {
		t.Fatalf("task used workspace %q", task.ProjectID)
	}
	if info, err := os.Stat(filepath.Join(filepath.Dir(configPath), "workspace")); err != nil || !info.IsDir() {
		t.Fatalf("automatic workspace missing: %v", err)
	}
	stream, closeStream := openTaskStream(t, ctx, s, admin, "/v1/admin/tasks/codex-smoke/events")
	defer closeStream()
	var output strings.Builder
	for {
		e := waitEvent(t, stream, func(protocol.Event) bool { return true })
		switch e.Kind {
		case "output":
			output.WriteString(e.Text)
		case "completed":
			if !strings.Contains(output.String(), "AGENTTETHER_CODEX_OK") {
				t.Fatalf("unexpected Codex reply: %s", output.String())
			}
			return
		case "failed", "unknown", "stopped":
			t.Fatalf("Codex task ended as %s: %s", e.Kind, e.Text)
		}
	}
}

func startTaskWorker(t *testing.T, ctx context.Context, binary string) (*httptest.Server, string, Config) {
	s, admin, cfg, _ := startConfiguredWorker(t, ctx, binary, nil, nil, nil)
	return s, admin, cfg
}

func startConfiguredWorker(t *testing.T, ctx context.Context, binary string, configure func(*Config), decorate func(http.Handler) http.Handler, configureHub func(*hub.Server)) (*httptest.Server, string, Config, string) {
	t.Helper()
	keyring.MockInit()
	s := httptest.NewUnstartedServer(nil)
	origin := "https://" + s.Listener.Addr().String()
	admin := protocol.Token()
	h, err := hub.New(filepath.Join(t.TempDir(), "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if configureHub != nil {
		configureHub(h)
	}
	s.Config.Handler = h.Handler()
	if decorate != nil {
		s.Config.Handler = decorate(s.Config.Handler)
	}
	s.StartTLS()
	t.Cleanup(s.Close)
	old := httpClient
	httpClient = s.Client()
	t.Cleanup(func() { httpClient = old })
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := Pair(ctx, path, s.URL, newPairingCode(t, s, admin), "worker", ""); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CodexBinary = binary
	if err := cfg.AddProject("work", "Work", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if configure != nil {
		configure(&cfg)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- Run(runCtx, path) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	projects := len(cfg.availableProjects()) + 1
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Online && len(d.Projects) == projects })
	return s, admin, cfg, path
}

func doTaskRequest(t *testing.T, s *httptest.Server, admin, method, path string, body any, status int) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, s.URL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+admin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s: got %d, want %d: %s", path, resp.StatusCode, status, body)
	}
}

func openTaskStream(t *testing.T, ctx context.Context, s *httptest.Server, admin, path string) (<-chan protocol.Event, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+path, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+admin)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		resp.Body.Close()
		t.Fatalf("stream failed: %d", resp.StatusCode)
	}
	events := make(chan protocol.Event)
	go func() {
		defer close(events)
		defer resp.Body.Close()
		lines := bufio.NewScanner(resp.Body)
		lines.Buffer(make([]byte, 16<<10), 512<<10)
		for lines.Scan() {
			body, ok := strings.CutPrefix(lines.Text(), "data: ")
			if !ok {
				continue
			}
			var e protocol.Event
			if json.Unmarshal([]byte(body), &e) != nil {
				return
			}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return events, cancel
}

func waitEvent(t *testing.T, events <-chan protocol.Event, want func(protocol.Event) bool) protocol.Event {
	t.Helper()
	for event := range events {
		if want(event) {
			return event
		}
		if event.Kind == "failed" || event.Kind == "unknown" || event.Kind == "stopped" {
			t.Fatalf("unexpected task terminal event: %+v", event)
		}
	}
	t.Fatal("event stream closed before the expected event")
	return protocol.Event{}
}

func TestRealCodexSteerAndStop(t *testing.T) {
	binary := os.Getenv("AGENTTETHER_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set AGENTTETHER_TEST_CODEX_BINARY for an authenticated native Codex smoke test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	s, admin, cfg := startTaskWorker(t, ctx, binary)
	const base = "/v1/admin/tasks/codex-controls"
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", map[string]string{
		"id": "codex-controls", "deviceId": cfg.DeviceID, "projectId": "work",
		"prompt": "Write a long educational explanation of how a binary search tree works, including at least 50 distinct examples. Do not use tools or modify files.",
	}, http.StatusCreated)
	stream, closeStream := openTaskStream(t, ctx, s, admin, base+"/events")
	defer closeStream()
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "running" })
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{
		ID: "steer", Kind: "steer", Text: "Use small integers in all examples. Continue with the rest of the instructions.",
	}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "control_result" && e.ControlID == "steer" && e.Success })
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{ID: "stop", Kind: "stop"}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "control_result" && e.ControlID == "stop" && e.Success })
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "stopped" })
}

func TestRealCodexApproval(t *testing.T) {
	if os.Getenv("AGENTTETHER_TEST_CODEX_APPROVAL") != "1" {
		t.Skip("opt in to the prompted approval smoke test")
	}
	binary := os.Getenv("AGENTTETHER_TEST_CODEX_BINARY")
	if binary == "" {
		t.Fatal("set AGENTTETHER_TEST_CODEX_BINARY")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, admin, cfg := startTaskWorker(t, ctx, binary)
	const base = "/v1/admin/tasks/codex-approval"
	const command = "printf AGENTTETHER_APPROVAL_OK"
	doTaskRequest(t, s, admin, http.MethodPost, "/v1/admin/tasks", map[string]string{
		"id": "codex-approval", "deviceId": cfg.DeviceID, "projectId": "work",
		"prompt": "This is a test of the command approval UI. Call the shell execution tool with cmd exactly: " +
			command + ". Set sandbox_permissions to require_escalated in that tool call with justification 'Validate the approval UI for a harmless printf'. " +
			"The goal is to prompt for approval. Only execute if approved; do not use any other command or modify files.",
	}, http.StatusCreated)
	stream, closeStream := openTaskStream(t, ctx, s, admin, base+"/events")
	defer closeStream()
	a := waitEvent(t, stream, func(e protocol.Event) bool {
		if e.Kind == "completed" {
			t.Fatal("Codex completed without requesting command approval")
		}
		return e.Kind == "approval"
	})
	fields := strings.SplitN(a.Text, "\n", 3)
	if !a.CanApprove || len(fields) < 2 || fields[0] != "item/commandExecution/requestApproval" ||
		(fields[1] != command && fields[1] != "/bin/zsh -lc '"+command+"'") {
		t.Fatalf("refusing to approve an unexpected request: %+v", a)
	}
	doTaskRequest(t, s, admin, http.MethodPost, base+"/controls", protocol.Control{
		ID: "approve-printf", Kind: "approve", ApprovalID: a.ApprovalID, Decision: "accept",
	}, http.StatusAccepted)
	waitEvent(t, stream, func(e protocol.Event) bool {
		return e.Kind == "control_result" && e.ControlID == "approve-printf" && e.Success
	})
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "completed" })
}
