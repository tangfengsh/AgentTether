package worker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func toolFixture(t *testing.T) (*taskWorker, protocol.SessionDiffRead, string) {
	t.Helper()
	cfg := Config{Hub: "https://hub.example.test", DeviceID: protocol.Token()}
	if err := cfg.AddProject("project", "Project", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { box.db.Close() })
	w := &taskWorker{ctx: t.Context(), identity: cfg, path: path, outbox: box}
	t.Cleanup(w.executions.Wait)
	return w, protocol.SessionDiffRead{Login: protocol.Token(), ProjectID: "project", TaskID: "task"}, cfg.Projects[0].Root
}

func TestWorkspaceToolsScope(t *testing.T) {
	w, read, cwd := toolFixture(t)
	writeReviewFixture(t, cwd, "src/panel.ts", "export const label = 12")
	writeReviewFixture(t, cwd, ".env", "blocked")
	writeReviewFixture(t, cwd, ".hidden/key", "blocked")
	writeReviewFixture(t, cwd, "key.pem", "blocked")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(".hidden", filepath.Join(cwd, "alias")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(cwd, "outside")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"../worker.json", ".hidden/key", "key.pem", ".env", "alias/key", "outside/file", "C:\\not-a-file", "/etc/passwd", "src/../key.pem"} {
		read.Tool = &protocol.WorkspaceRequest{Kind: "file", Path: name}
		if result, problem := w.workspaceRequest(t.Context(), cwd, read); result != nil || problem == "" {
			t.Fatalf("read %q: %+v", name, result)
		}
	}
	read.Tool = &protocol.WorkspaceRequest{Kind: "files", Search: "panel"}
	result, problem := w.workspaceRequest(t.Context(), cwd, read)
	if problem != "" || len(result.Entries) != 1 || result.Entries[0].Name != "src/panel.ts" {
		t.Fatalf("search: %+v %s", result, problem)
	}
	read.Tool = &protocol.WorkspaceRequest{Kind: "file", Path: "src/panel.ts"}
	result, problem = w.workspaceRequest(t.Context(), cwd, read)
	if problem != "" || result.Text != "export const label = 12" {
		t.Fatalf("file: %+v %s", result, problem)
	}
	if _, p := w.workspaceRequest(t.Context(), t.TempDir(), read); p != toolDenied {
		t.Fatal("escaped root")
	}
	read.ProjectID = protocol.AllAgentSessionsID
	if _, p := w.workspaceRequest(t.Context(), cwd, read); p != toolDenied {
		t.Fatal("observed-only scope accepted")
	}
}

func TestQuotaSnapshot(t *testing.T) {
	data := []byte(`{"timestamp":"2026-01-01T00:00:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":45.5,"window_minutes":300,"resets_at":1770000123},"secondary":{"used_percent":125,"window_minutes":10080}}}}
{"timestamp":"2026-01-02T00:00:00Z","type":"response_item","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":90,"window_minutes":300}}}}`)
	r := parseQuota(data)
	if len(r.Windows) != 1 || r.Windows[0].Used != 45.5 || r.Windows[0].Reset != 1770000123000 {
		t.Fatalf("%+v", r)
	}
}

func TestWorkspaceTerminal(t *testing.T) {
	w, read, cwd := toolFixture(t)
	input := &protocol.WorkspaceRequest{Kind: "terminal-open", Handle: "term-one"}
	read.Tool = input
	run := func() (*protocol.WorkspaceResult, string) { return w.workspaceRequest(t.Context(), cwd, read) }
	if _, p := run(); p != "terminal_disabled" {
		t.Fatalf("unexpected permission %q", p)
	}
	cfg := w.identity
	cfg.Projects[0].Terminal = true
	if err := Save(w.path, cfg); err != nil {
		t.Fatal(err)
	}
	if _, p := run(); p != "" {
		t.Fatal(p)
	}
	login := read.Login
	read.Login = protocol.Token()
	input.Kind = "terminal-poll"
	if _, p := run(); p != "terminal_closed" {
		t.Fatal("cross-login terminal access")
	}
	read.Login = login
	input.Kind = "terminal-input"
	input.Input = "echo $((17+25))\r"
	input.Sequence = 1
	if runtime.GOOS == "windows" {
		input.Input = "set /a 17+25\r"
	}
	if _, p := run(); p != "" {
		t.Fatal(p)
	}
	if _, p := run(); p != "workspace_sequence" {
		t.Fatal("duplicate input accepted")
	}
	input.Kind = "terminal-poll"
	input.Input = ""
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, p := run()
		if p != "" {
			t.Fatal(p)
		}
		if strings.Contains(out.Text, "42") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing terminal output: %q", out.Text)
		}
		time.Sleep(40 * time.Millisecond)
	}
	input.Kind = "terminal-close"
	if _, p := run(); p != "" {
		t.Fatal(p)
	}
	if w.tools.busy() {
		t.Fatal("terminal not released")
	}
}

func TestWorkspaceBrowser(t *testing.T) {
	if os.Getenv("AGENTTETHER_CHROME") == "" {
		t.Skip("set AGENTTETHER_CHROME to run Chromium")
	}
	w, read, cwd := toolFixture(t)
	var illegal, js atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Cookie") != "" {
			illegal.Add(1)
		}
		switch r.URL.Path {
		case "/demo/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<style>button{width:300px;height:200px}</style><button onclick="document.body.style.background='lime'">hello</button><script src="/demo/app.js"></script><img src="/outside">`)
		case "/demo/app.js":
			js.Add(1)
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `fetch('/demo/post',{method:'POST'}).catch(()=>{})`)
		default:
			illegal.Add(1)
		}
	}))
	defer host.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r := &protocol.WorkspaceRequest{Kind: "preview-open", Handle: "demo", URL: host.URL + "/demo/", Mobile: true}
	read.Tool = r
	if _, p := w.workspaceRequest(ctx, cwd, read); p != toolDenied {
		t.Fatal("unshared source accepted")
	}
	cfg := w.identity
	cfg.LocalReports = []string{r.URL}
	if err := Save(w.path, cfg); err != nil {
		t.Fatal(err)
	}
	shot, p := w.workspaceRequest(ctx, cwd, read)
	if p != "" || len(shot.Content) < 1000 || js.Load() != 1 {
		t.Fatalf("preview: %q, js: %d", p, js.Load())
	}
	r.Kind = "preview-click"
	r.X = 70
	r.Y = 40
	r.Sequence = 1
	clicked, p := w.workspaceRequest(ctx, cwd, read)
	if p != "" || string(shot.Content) == string(clicked.Content) || illegal.Load() != 0 {
		t.Fatalf("click: %q outside %d", p, illegal.Load())
	}
	r.Kind = "preview-poll"
	r.Mobile = false
	desktop, p := w.workspaceRequest(ctx, cwd, read)
	if p != "" || string(desktop.Content) == string(clicked.Content) {
		t.Fatalf("resize failed %q", p)
	}
	r.Kind = "preview-reload"
	r.Sequence = 2
	if refreshed, problem := w.workspaceRequest(ctx, cwd, read); problem != "" || refreshed.Sequence != 2 || js.Load() < 2 || illegal.Load() != 0 {
		t.Fatalf("preview reload: %q, scripts %d, outside %d", problem, js.Load(), illegal.Load())
	}
	cfg.LocalReports = nil
	if err := Save(w.path, cfg); err != nil {
		t.Fatal(err)
	}
	if result, _ := w.workspaceRequest(ctx, cwd, read); result != nil && len(result.Content) > 0 {
		t.Fatal("revoked preview still visible")
	}
}
