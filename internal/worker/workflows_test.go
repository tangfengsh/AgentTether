package worker

import (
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
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestWorkflowCandidateAndReconnect(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git worktrees are required")
	}
	t.Setenv(supervisedEnv, "0")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	ledger := filepath.Join(t.TempDir(), "workflow-starts")
	t.Setenv("AGENTTETHER_TEST_WORKFLOW_STARTS", ledger)
	binary := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("build Codex fixture: %v %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	var repo string
	link := &workflowNetworkLoss{}
	server, admin, mac, _ := startConfiguredWorker(t, ctx, binary, func(cfg *Config) {
		cfg.CodexHome = t.TempDir()
		repo = cfg.Projects[0].Root
		reviewTestGit(t, repo, "init")
		reviewTestGit(t, repo, "config", "core.autocrlf", "false")
		if err := os.Mkdir(filepath.Join(repo, "module"), 0700); err != nil {
			t.Fatal(err)
		}
		writeReviewFixture(t, repo, "module/value.txt", "1\n")
		reviewTestGit(t, repo, "add", ".")
		reviewTestGit(t, repo, "commit", "-m", "workflow baseline")
	}, func(handler http.Handler) http.Handler { return link.wrap(t, ctx, handler) }, nil)
	windowsRepo := filepath.Join(t.TempDir(), "different-repo-path")
	reviewTestGit(t, repo, "clone", "--no-hardlinks", repo, windowsRepo)
	otherPath := filepath.Join(t.TempDir(), "worker.json")
	if err := Pair(ctx, otherPath, server.URL, newPairingCode(t, server, admin), "second worker", ""); err != nil {
		t.Fatal(err)
	}
	other, err := Load(otherPath)
	if err != nil {
		t.Fatal(err)
	}
	other.CodexBinary, other.CodexHome = binary, t.TempDir()
	if err := other.AddProject("different-project-id", "Work", windowsRepo); err != nil {
		t.Fatal(err)
	}
	if err := Save(otherPath, other); err != nil {
		t.Fatal(err)
	}
	otherCtx, stopOther := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- Run(otherCtx, otherPath) }()
	t.Cleanup(func() {
		stopOther()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	waitDevice(t, ctx, server, admin, func(d protocol.Device) bool {
		return d.ID == other.DeviceID && d.Online && d.WorkflowTasks && len(d.Projects) >= 2
	})

	request := workflowAPI(t, ctx, server)
	cookie := request(http.MethodPost, "/login", map[string]string{"token": admin}, nil, http.StatusCreated, nil)
	if cookie == nil {
		t.Fatal("browser login did not establish a session")
	}
	type assignment struct{ bot, device, project string }
	assignments := []assignment{{"develop", mac.DeviceID, "work"}, {"review", mac.DeviceID, "work"},
		{"regression", other.DeviceID, "different-project-id"}}
	steps := make([]map[string]string, 0, len(assignments))
	for _, step := range assignments {
		request(http.MethodPut, "/workflow-bots/"+step.bot, map[string]string{
			"id": step.bot, "role": step.bot, "deviceId": step.device, "name": step.bot, "agent": "codex",
		}, cookie, http.StatusOK, nil)
		steps = append(steps, map[string]string{"botId": step.bot, "deviceId": step.device, "projectId": step.project})
	}
	input := map[string]any{"id": "workflow-e2e", "spaceId": "default", "prompt": "Increase the fixture value.",
		"baseRef": "HEAD", "module": "module", "steps": steps}
	request(http.MethodPost, "/workflows", input, cookie, http.StatusCreated, nil)
	request(http.MethodPost, "/workflows", input, cookie, http.StatusOK, nil)
	var run struct {
		Status, Base, Candidate string
		Steps                   []struct {
			Role, SessionID, Status, CheckedCommit, Detail, Preview string
		}
	}
	for {
		request(http.MethodGet, "/workflows/workflow-e2e", nil, cookie, http.StatusOK, &run)
		if run.Status == "completed" {
			break
		}
		if run.Status != "queued" && run.Status != "running" {
			t.Fatalf("workflow ended unexpectedly: %+v", run)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("workflow did not finish: %+v", run)
		case <-time.After(120 * time.Millisecond):
		}
	}
	if !link.dispatchLost.Load() || !link.bundleAckLost.Load() || !link.finishedAckLost.Load() ||
		!protocol.ValidWorkflowCommit(run.Candidate) || run.Base == run.Candidate || len(run.Steps) != 3 {
		t.Fatalf("expected one changed commit after all dropped messages: %+v", run)
	}
	for _, step := range run.Steps {
		if step.CheckedCommit != run.Candidate || step.Status != "completed" {
			t.Fatalf("step did not use the candidate: %+v", step)
		}
		if step.Preview != "Verified workflow fixture." {
			t.Fatalf("step summary did not assemble agent output: %+v", step)
		}
	}
	starts, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(starts)), "\n")
	if len(lines) != 3 || strings.Count(string(starts), "develop "+run.Base) != 1 ||
		strings.Count(string(starts), "review "+run.Candidate) != 1 || strings.Count(string(starts), "regression "+run.Candidate) != 1 {
		t.Fatalf("unexpected number or version of executions: %s", starts)
	}
	for _, root := range []string{repo, windowsRepo} {
		original, err := os.ReadFile(filepath.Join(root, "module", "value.txt"))
		if err != nil || strings.TrimSpace(string(original)) != "1" {
			t.Fatalf("working copy changed: %q %v", original, err)
		}
	}
	var sessions []protocol.Session
	request(http.MethodGet, "/sessions?view=recent", nil, cookie, http.StatusOK, &sessions)
	if len(sessions) != 1 || sessions[0].ID != "w-workflow-e2e" {
		t.Fatalf("workflow must appear as one session: %+v", sessions)
	}
	var diff protocol.SessionDiff
	request(http.MethodGet, "/sessions/"+run.Steps[0].SessionID+"/diff", nil, cookie, http.StatusOK, &diff)
	if diff.Base != run.Base || !strings.Contains(diff.Patch, "+2") {
		t.Fatalf("step diff did not use its worktree: %+v", diff)
	}
	var inbox []struct{ ID, Candidate string }
	request(http.MethodGet, "/workflow-acceptances?space=default", nil, cookie, http.StatusOK, &inbox)
	if len(inbox) != 1 || inbox[0].ID != "workflow-e2e" || inbox[0].Candidate != run.Candidate {
		t.Fatalf("completed candidate was missing from acceptance inbox: %+v", inbox)
	}
	request(http.MethodGet, "/workflow-acceptances?space=space-other", nil, cookie, http.StatusOK, &inbox)
	if len(inbox) != 0 {
		t.Fatal("acceptance leaked across spaces")
	}
	const feedback = "module/value.txt: Change the fixture value to 3."
	path := "/workflows/workflow-e2e/acceptance"
	request(http.MethodPost, path, map[string]string{"candidate": run.Base, "decision": "accepted"}, cookie, http.StatusConflict, nil)
	change := map[string]string{"candidate": run.Candidate, "decision": "changes_requested", "note": feedback}
	var decision, replay struct{ Decision, Note, RevisionID string }
	request(http.MethodPost, path, change, cookie, http.StatusOK, &decision)
	request(http.MethodPost, path, change, cookie, http.StatusOK, &replay)
	if decision != replay || decision.Decision != "changes_requested" || decision.Note != feedback || !protocol.ValidID(decision.RevisionID) {
		t.Fatalf("revision was not recorded or retried safely: %+v %+v", decision, replay)
	}
	request(http.MethodPost, path, map[string]string{"candidate": run.Candidate, "decision": "accepted"}, cookie, http.StatusConflict, nil)
	var timeline struct{ Events []protocol.Event }
	request(http.MethodGet, "/sessions/"+run.Steps[0].SessionID+"/timeline", nil, cookie, http.StatusOK, &timeline)
	notes := 0
	for _, event := range timeline.Events {
		if event.Kind == "user_message" && event.Text == feedback {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("expected one note in the original development task, got %d", notes)
	}
	var revision struct {
		Status, Base, Candidate, RevisionOf string
		Steps                               []struct{ CheckedCommit string }
	}
	for {
		request(http.MethodGet, "/workflows/"+decision.RevisionID, nil, cookie, http.StatusOK, &revision)
		if revision.Status == "completed" {
			break
		}
		if revision.Status != "queued" && revision.Status != "running" {
			t.Fatalf("revision ended unexpectedly: %+v", revision)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("revision did not finish: %+v", revision)
		case <-time.After(120 * time.Millisecond):
		}
	}
	if revision.Base != run.Candidate || revision.Candidate == run.Candidate || revision.RevisionOf != "workflow-e2e" || len(revision.Steps) != 3 {
		t.Fatalf("revision did not start from the reviewed commit: %+v", revision)
	}
	for _, step := range revision.Steps {
		if step.CheckedCommit != revision.Candidate {
			t.Fatalf("revision check used a different commit: %+v", revision)
		}
	}
	request(http.MethodGet, "/workflow-acceptances", nil, cookie, http.StatusOK, &inbox)
	if len(inbox) != 1 || inbox[0].ID != decision.RevisionID || inbox[0].Candidate != revision.Candidate {
		t.Fatalf("only the new candidate should await acceptance: %+v", inbox)
	}
	request(http.MethodPost, "/workflows/"+decision.RevisionID+"/acceptance",
		map[string]string{"candidate": revision.Candidate, "decision": "accepted"}, cookie, http.StatusOK, &decision)
	if decision.Decision != "accepted" {
		t.Fatalf("unexpected result after acceptance: %+v", decision)
	}
	request(http.MethodGet, "/workflow-acceptances", nil, cookie, http.StatusOK, &inbox)
	if len(inbox) != 0 {
		t.Fatalf("accepted candidate remained in inbox: %+v", inbox)
	}
	t.Logf("base=%s candidate=%s, each role ran once after losing dispatch, artifact acknowledgement and completion acknowledgement", run.Base, run.Candidate)
}

type workflowNetworkLoss struct {
	dispatchLost, bundleAckLost, finishedAckLost atomic.Bool
}

func (f *workflowNetworkLoss) wrap(t *testing.T, ctx context.Context, next http.Handler) http.Handler {
	backend := httptest.NewServer(next)
	t.Cleanup(backend.Close)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/workers/workflow-tasks/") && !f.bundleAckLost.Load() {
			saved := httptest.NewRecorder()
			next.ServeHTTP(saved, r)
			if saved.Code == http.StatusNoContent && f.bundleAckLost.CompareAndSwap(false, true) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(saved.Code)
			return
		}
		if r.URL.Path != "/v1/workers/connect" {
			next.ServeHTTP(w, r)
			return
		}
		client, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer client.CloseNow()
		hub, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(backend.URL, "http")+r.URL.Path, nil)
		if err != nil {
			return
		}
		defer hub.CloseNow()
		client.SetReadLimit(512 << 10)
		hub.SetReadLimit(512 << 10)
		var challenge protocol.Message
		if wsjson.Read(ctx, hub, &challenge) != nil || wsjson.Write(ctx, client, challenge) != nil {
			return
		}
		for {
			var request, response protocol.Message
			if wsjson.Read(ctx, client, &request) != nil || wsjson.Write(ctx, hub, request) != nil || wsjson.Read(ctx, hub, &response) != nil {
				return
			}
			if response.Dispatch != nil && response.Dispatch.Workflow != nil && f.dispatchLost.CompareAndSwap(false, true) {
				return
			}
			for _, event := range request.Events {
				if event.Kind == "completed" && event.Workflow != nil && f.finishedAckLost.CompareAndSwap(false, true) {
					return
				}
			}
			if wsjson.Write(ctx, client, response) != nil {
				return
			}
		}
	})
}

func workflowAPI(t *testing.T, ctx context.Context, server *httptest.Server) func(string, string, any, *http.Cookie, int, any) *http.Cookie {
	return func(method, path string, body any, cookie *http.Cookie, status int, dst any) *http.Cookie {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, method, server.URL+"/v1/app"+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", server.URL)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			message, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s returned %d, wanted %d: %s", path, resp.StatusCode, status, message)
		}
		if dst != nil {
			if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
				t.Fatal(err)
			}
		}
		for _, cookie := range resp.Cookies() {
			return cookie
		}
		return nil
	}
}
