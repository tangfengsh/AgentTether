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

func TestWorkflowCandidateAndReconnect(t *testing.T) { runWorkflowTest(t, false) }
func TestWorkflowTeam(t *testing.T)                  { runWorkflowTest(t, true) }

func runWorkflowTest(t *testing.T, team bool) {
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
	if team {
		testTeam(t, ctx, server, cookie, mac.DeviceID, other.DeviceID)
		return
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
		Steps                               []struct{ CheckedCommit, Role, Prompt string }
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
		if step.Role == protocol.WorkflowReview || step.Role == protocol.WorkflowRegression {
			if !strings.Contains(step.Prompt, feedback) || !strings.Contains(step.Prompt, "Historical feedback") || strings.Contains(step.Prompt, run.Candidate) {
				t.Fatalf("revision check must distinguish feedback from the new target: %s", step.Prompt)
			}
		}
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

func testTeam(t *testing.T, ctx context.Context, server *httptest.Server, cookie *http.Cookie, first, second string) {
	request := workflowAPI(t, ctx, server)
	for {
		var models map[string]map[string][]protocol.CodexModel
		request("GET", "/workflow-models?space=default", nil, cookie, 200, &models)
		if len(models[first]["codex"]) > 0 && len(models[second]["codex"]) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	profile := map[string]any{"spaceId": "default", "deviceId": first, "projectId": "work", "models": map[string]any{"codex": map[string]string{"model": "fixture"}}, "team": map[string][]string{"regression": {"qa1", "qa2"}}, "retries": 2}
	request("PUT", "/workflow-profile", profile, cookie, 200, nil)
	var saved struct {
		Team    map[string][]string
		Retries int
	}
	request("GET", "/workflow-profile?space=default&deviceId="+first+"&projectId=work", nil, cookie, 200, &saved)
	if saved.Retries != 2 || len(saved.Team["regression"]) != 2 {
		t.Fatalf("profile: %+v", saved)
	}
	var steps []map[string]any
	for _, item := range []struct {
		id, role, device, assignment string
		stage                        int
	}{
		{"dev1", "develop", first, "first module", 1}, {"dev2", "develop", second, "second module", 1},
		{"review", "review", first, "review both", 2}, {"qa1", "regression", first, "qa", 3}, {"qa2", "regression", second, "other qa", 3},
	} {
		project := "work"
		if item.device == second {
			project = "different-project-id"
		}
		request("PUT", "/workflow-bots/"+item.id, map[string]string{"id": item.id, "name": item.id, "role": item.role, "agent": "codex", "deviceId": item.device}, cookie, 200, nil)
		steps = append(steps, map[string]any{"botId": item.id, "role": item.role, "stage": item.stage, "agent": "codex", "deviceId": item.device, "projectId": project, "assignment": item.assignment, "model": "fixture", "reasoningEffort": "high"})
	}
	input := map[string]any{"version": 2, "id": "workflow-team", "spaceId": "default", "module": "module", "prompt": "require both", "steps": steps}
	steps[0]["model"] = "bad"
	request("POST", "/workflows", input, cookie, 409, nil)
	steps[0]["model"] = "fixture"
	request("POST", "/workflows", input, cookie, 201, nil)
	request("POST", "/workflows", input, cookie, 200, nil)
	type run struct {
		Status, Base, Candidate, Next string
		Round                         int
		Steps                         []struct{ Status, Role, Detail, CheckedCommit, Model, ReasoningEffort string }
		Acceptance                    *struct{ Writable bool }
	}
	wait := func(id, status string) run {
		start := time.Now()
		for {
			var r run
			request("GET", "/workflows/"+id, nil, cookie, 200, &r)
			if r.Status == status {
				return r
			}
			if (r.Status != "queued" && r.Status != "running") || time.Since(start) > 16*time.Second {
				t.Fatalf("unexpected workflow %s: %+v", id, r)
			}
			time.Sleep(120 * time.Millisecond)
		}
	}
	r := wait("workflow-team", "completed")
	if len(r.Steps) != 7 || r.Acceptance == nil || r.Base == r.Candidate || r.Steps[3].Role != "integrate" {
		t.Fatalf("invalid plan %+v", r)
	}
	for _, step := range r.Steps[4:] {
		if step.CheckedCommit != r.Candidate || step.Model != "fixture" || step.ReasoningEffort != "high" {
			t.Fatalf("wrong candidate/model %+v", step)
		}
	}
	// The other developer has never imported the integrated candidate.
	// On revision the source must provide that commit before development.
	input["steps"] = []map[string]any{steps[0], steps[1], steps[2], steps[3]}
	input["id"], input["prompt"], input["retries"] = "workflow-defect", "defective", 1
	request("POST", "/workflows", input, cookie, 201, nil)
	bad := wait("workflow-defect", "failed")
	if bad.Next == "" || bad.Steps[5].Status != "skipped" {
		t.Fatalf("expected linked retry %+v", bad)
	}
	last := wait(bad.Next, "failed")
	if last.Next != "" || last.Round != 2 || last.Base != bad.Candidate {
		t.Fatalf("retry limit %+v", last)
	}
	input["id"], input["prompt"] = "workflow-conflict", "conflicting edits"
	steps[1]["assignment"] = "Change the fixture value to 3."
	request("POST", "/workflows", input, cookie, 201, nil)
	conflict := wait("workflow-conflict", "failed")
	if conflict.Next != "" || conflict.Steps[3].Detail != "workflow_merge_conflict" || conflict.Steps[4].Status != "skipped" {
		t.Fatalf("conflict: %+v", conflict)
	}
	input["id"], input["prompt"], input["steps"] = "workflow-unverified", "tools unavailable", []map[string]any{steps[0], steps[2], steps[3]}
	request("POST", "/workflows", input, cookie, 201, nil)
	blocked := wait("workflow-unverified", "failed")
	if blocked.Next != "" || blocked.Steps[2].Detail != "workflow_check_failed" {
		t.Fatalf("unverified: %+v", blocked)
	}
	steps[3]["stage"], steps[4]["stage"] = 1, 2
	input["id"], input["prompt"], input["steps"] = "workflow-qa", "baseline only", steps[3:]
	request("POST", "/workflows", input, cookie, 201, nil)
	qa := wait("workflow-qa", "completed")
	if qa.Base != qa.Candidate || qa.Acceptance == nil || !qa.Acceptance.Writable {
		t.Fatalf("QA only: %+v", qa)
	}
	request("POST", "/workflows/workflow-qa/acceptance", map[string]string{"candidate": qa.Candidate, "decision": "accepted"}, cookie, 200, nil)
}

func TestWorkflowCheckEvidence(t *testing.T) {
	ws := workflowWorkspace{base: strings.Repeat("a", 40), commit: strings.Repeat("b", 40)}
	for _, role := range []string{protocol.WorkflowReview, protocol.WorkflowRegression} {
		spec := protocol.WorkflowTask{Role: role, Slot: "02"}
		instructions := workflowInstructions(spec, ws)
		for _, want := range []string{"git rev-parse HEAD", "Initial commit: " + ws.commit, "AT_WORKFLOW_COMMIT", "Do not switch revisions"} {
			if !strings.Contains(instructions, want) {
				t.Errorf("%s missing %s", role, want)
			}
		}
		for _, test := range []struct{ hash, verdict, failure string }{
			{ws.commit, "PASS", ""},
			{ws.commit, "DEFECT", "workflow_defect"},
			{ws.base, "PASS", "workflow_unverified_commit"},
			{ws.base, "DEFECT", "workflow_unverified_commit"},
			{ws.commit[:8], "PASS", "workflow_unverified_commit"},
			{"", "PASS", "workflow_unverified_commit"},
			{"", "FAIL", "workflow_check_failed"},
		} {
			report := "Old context " + ws.base + "\r\n"
			if test.hash != "" {
				report += "AT_WORKFLOW_COMMIT " + test.hash + "\r\n"
			}
			result, err := workflowVerdict(spec, ws, report+"AT_WORKFLOW_"+test.verdict+"\r\n")
			if test.failure == "" {
				if err != nil || result.Commit != ws.commit {
					t.Errorf("%s valid check: %+v %v", role, result, err)
				}
			} else if err == nil || err.Error() != test.failure || result.Commit != "" {
				t.Errorf("%s %+v: %+v %v", role, test, result, err)
			}
		}
	}
}
