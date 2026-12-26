package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/cookiejar"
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
)

// This test goes through an HTTPS Hub and a paired Worker. No external
// account, real project, user shell profile, or AI service is required.
func TestWorkspaceOwnerThroughHub(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("requires a supported Worker host")
	}
	t.Setenv(supervisedEnv, "0")
	t.Setenv("ENV", "")
	t.Setenv("BASH_ENV", "")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<main style="background:#012345;height:84vh">Shared preview</main>`)
	}))
	defer local.Close()
	site := local.URL + "/report/"
	home := t.TempDir()
	browser := os.Getenv("AGENTTETHER_UI_E2E") == "1"
	front := filepath.Join("..", "..", "frontend")
	server, admin, cfg, path := startConfiguredWorker(t, ctx, "", func(c *Config) {
		c.CodexHome = home
		c.ObserveSince = time.Now().Add(-time.Second).UnixMilli()
		c.LocalReports = []string{site}
		c.Projects[0].Terminal = true
	}, nil, func(h *hub.Server) {
		if browser {
			if err := h.ServeWeb(filepath.Join(front, "dist")); err != nil {
				t.Fatal(err)
			}
		}
	})
	root := cfg.Projects[0].Root
	writeReviewFixture(t, root, "docs/scope.txt", "scoped text")
	writeReviewFixture(t, root, ".env", "private")
	rollout := testRollout(t, home, "phone-tools", root)
	writeRollout(t, rollout, time.Now(), "event_msg", map[string]any{"type": "token_count", "rate_limits": map[string]any{
		"primary": map[string]any{"used_percent": 42.5, "window_minutes": 300, "resets_at": time.Now().Add(time.Hour).Unix()},
	}})
	writeRollout(t, rollout, time.Now(), "response_item", assistantMessage("fixture ready"))
	id := protocol.SessionID(cfg.DeviceID, "manual", "phone-tools")
	waitFor(t, ctx, func() bool {
		for _, s := range readJSON[[]protocol.Session](t, server, admin, "/v1/admin/sessions") {
			if s.ID == id && s.Preview == "fixture ready" {
				return true
			}
		}
		return false
	})
	endpoint := "/v1/app/sessions/" + id + "/tools"
	post := func(client *http.Client, route string, input any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+route, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", server.URL)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("tool %v got %d want %d: %.150s (%v)", input, resp.StatusCode, want, data, err)
		}
		return data
	}
	owner := func() *http.Client {
		client := *server.Client()
		client.Jar, _ = cookiejar.New(nil)
		post(&client, "/v1/app/login", map[string]string{"token": admin}, http.StatusCreated)
		return &client
	}
	post(server.Client(), endpoint, map[string]string{"kind": "files"}, 401)
	a, b := owner(), owner()
	tool := func(r protocol.WorkspaceRequest) protocol.WorkspaceResult {
		t.Helper()
		raw := post(a, endpoint, r, 200)
		var out protocol.WorkspaceResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	files := tool(protocol.WorkspaceRequest{Kind: "files", Search: "scope"})
	if len(files.Entries) != 1 || files.Entries[0].Name != "docs/scope.txt" {
		t.Fatalf("files: %+v", files.Entries)
	}
	if body := tool(protocol.WorkspaceRequest{Kind: "file", Path: "docs/scope.txt"}); body.Text != "scoped text" {
		t.Fatal("wrong file contents")
	}
	post(a, endpoint, map[string]string{"kind": "file", "path": ".env"}, 409)
	post(a, endpoint, map[string]string{"kind": "file", "path": "../private"}, 400)
	if q := tool(protocol.WorkspaceRequest{Kind: "quota"}); len(q.Windows) != 1 || q.Windows[0].Used != 42.5 {
		t.Fatalf("unexpected usage: %+v", q)
	}
	term := protocol.WorkspaceRequest{Kind: "terminal-open", Handle: "interactive"}
	tool(term)
	term.Kind = "terminal-poll"
	if !bytes.Contains(post(b, endpoint, term, 409), []byte("terminal_closed")) {
		t.Fatal("shell crossed login boundary")
	}
	cmd := term
	cmd.Kind = "terminal-input"
	cmd.Input = "echo $((17+25))\r"
	cmd.Sequence = 1
	if runtime.GOOS == "windows" {
		cmd.Input = "set /a 17+25\r"
	}
	if sent := tool(cmd); sent.Sequence != 1 {
		t.Fatal("input was not acknowledged")
	}
	if !bytes.Contains(post(a, endpoint, cmd, 409), []byte("workspace_sequence")) {
		t.Fatal("duplicate input delivered")
	}
	waitFor(t, ctx, func() bool { return strings.Contains(tool(term).Text, "42") })
	term.Kind = "terminal-close"
	tool(term)
	if browser {
		// Reuse only this disposable login, project and Worker for the real
		// phone-to-PTY journey. Never enable a shell in the general UI suite.
		command := exec.CommandContext(ctx, "node", "node_modules/@playwright/test/cli.js", "test",
			"mobile-workspace.spec.ts", "--grep", "@workspace-worker")
		command.Dir = front
		spki := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
		command.Env = append(os.Environ(), "AGENTTETHER_UI_ORIGIN="+server.URL, "AGENTTETHER_UI_ADMIN="+admin,
			"AGENTTETHER_UI_TLS_SPKI="+base64.StdEncoding.EncodeToString(spki[:]),
			"AGENTTETHER_UI_WORKSPACE_SESSION="+id, "AGENTTETHER_UI_WORKSPACE_SITE="+site)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("phone workspace browser: %v\n%s", err, output)
		}
		t.Logf("%s", output)
	}
	cfg.Projects[0].Terminal = false
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	term.Kind = "terminal-open"
	if !bytes.Contains(post(a, endpoint, term, 409), []byte("terminal_disabled")) {
		t.Fatal("shell still allowed")
	}
	if sources := tool(protocol.WorkspaceRequest{Kind: "sources"}); len(sources.Sources) != 1 || sources.Sources[0] != site {
		t.Fatal("missing preview source")
	}
	if os.Getenv("AGENTTETHER_CHROME") != "" {
		preview := protocol.WorkspaceRequest{Kind: "preview-open", Handle: "browser", URL: site, Mobile: true}
		shot := tool(preview)
		size, err := jpeg.DecodeConfig(bytes.NewReader(shot.Content))
		if err != nil || size.Width != 390 || size.Height != 844 {
			t.Fatalf("mobile preview %v: %v", size, err)
		}
		preview.Kind = "preview-poll"
		post(b, endpoint, preview, 409)
		preview.Kind = "preview-close"
		tool(preview)
	}
}
