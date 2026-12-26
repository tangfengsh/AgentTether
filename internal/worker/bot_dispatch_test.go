package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestSharedSkillsLocalCatalogViews(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{"direct", "agenttether/allowed", "agenttether/private", "agenttether-shared/other", "unrelated/hidden"} {
		writeReviewFixture(t, home, filepath.Join(".agents", "skills", name, "SKILL.md"), "test "+name)
	}
	writeReviewFixture(t, home, filepath.Join(".codex", "skills", "legacy", "SKILL.md"), "test legacy")
	writeReviewFixture(t, home, filepath.Join(".claude", "skills", "cc", "SKILL.md"), "test cc")
	for _, c := range []struct {
		name, agent string
		all         bool
		allow, want []string
	}{
		{"denied", "codex", false, nil, nil},
		{"allowlist", "codex", false, []string{"allowed", "direct"}, []string{"allowed", "direct"}},
		{"view-is-not-a-grant", "codex", false, []string{"agenttether"}, nil},
		{"all", "codex", true, nil, []string{"allowed", "direct", "legacy", "other", "private"}},
		{"different-agent", "claude-code", true, nil, []string{"cc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws := sharedWorkspace{home: t.TempDir(), job: protocol.Dispatch{Agent: c.agent, Shared: &protocol.SharedTask{AllSkills: c.all, Skills: c.allow}}}
			if err := taskSkills("", Config{}, ws); err != nil {
				t.Fatal(err)
			}
			var got []string
			for n := range botSkillSet(ws.home, c.agent, true) {
				got = append(got, n)
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Fatalf("skills %q want %q", got, c.want)
			}
		})
	}
}

func TestBotChannelScopedAndClosed(t *testing.T) {
	ch, err := newBotChannel()
	if err != nil {
		t.Fatal(err)
	}
	defer ch.close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, role := range []string{"../role", "", "a b", "/role"} {
		if _, err := RequestBot(ctx, ch.path, role, "test"); err == nil {
			t.Fatal("invalid role", role)
		}
	}
	result := make(chan error, 1)
	go func() { _, err := RequestBot(ctx, ch.path, "review", "test"); result <- err }()
	for {
		req, err := ch.receive()
		if err != nil {
			t.Fatal(err)
		}
		if req.ID != "" {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond * 10)
	}
	if _, err := RequestBot(ctx, ch.path, "review", "parallel"); err == nil || !strings.Contains(err.Error(), "等待") {
		t.Fatal("parallel request admitted")
	}
	ch.close()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "关闭") {
		t.Fatalf("dangling request %v", err)
	}
	if _, err := RequestBot(ctx, ch.path, "review", "test"); err == nil {
		t.Fatal("expired channel accepted")
	}
}

func TestBotDispatchThroughHub(t *testing.T) {
	if !protocol.ValidWorkerOS(runtime.GOOS) {
		t.Skip("native platforms only")
	}
	bin := t.TempDir()
	build := func(name, source string) string {
		t.Helper()
		path := filepath.Join(bin, name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if out, err := exec.Command("go", "build", "-o", path, source).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		return path
	}
	binary := build("codex", "./testdata/fakecodex")
	build("agenttether-worker", "../../cmd/agenttether-worker")
	home := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("AT_TEST_LOCAL_LOGIN", "host")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{"allowed", "private"} {
		writeReviewFixture(t, home, filepath.Join(".agents", "skills", "agenttether", name, "SKILL.md"), "fixture "+name)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	s, admin, cfg, api := startBotFixture(t, ctx, binary)
	for _, b := range []struct{ id, role, prompt, skills, memory string }{
		{"developer", "develop", "developer rubric", "", "saved instructions"},
		{"reviewer", "review", "review rubric", "allowed", ""},
		{"excluded", "regression", "restricted rubric", "private", ""},
		{"tester", "regression", "test rubric", "allowed", ""},
	} {
		api("PUT", "workflow-bots/"+b.id, "", map[string]any{"id": b.id, "role": b.role, "rolePrompt": b.prompt, "name": b.id, "memory": b.memory, "deviceId": cfg.DeviceID, "agent": "codex", "skills": b.skills}, 200, nil)
	}
	bind := func(mode string) {
		t.Helper()
		api("PUT", "bot-rules", "", map[string]any{
			"spaceId": "default", "deviceId": cfg.DeviceID, "agent": "codex", "projectId": "",
			"rules": []map[string]string{{"role": "review", "mode": mode, "botId": "reviewer"}, {"role": "develop", "mode": "auto", "botId": "developer"}, {"role": "regression", "mode": "auto", "botId": "tester"}},
		}, 200, nil)
	}
	bind("ask")
	invite := func(orchestrate, reuse, block bool) string {
		t.Helper()
		rights := []string{"create", "codex", "reply", "approve", "useBot"}
		if orchestrate {
			rights = append(rights, "orchestrate")
		}
		if reuse {
			rights = append(rights, "reuseAgent")
		}
		var blocked map[string][]string
		if block {
			blocked = map[string][]string{cfg.DeviceID: {"reuseAgent"}}
		}
		var grant struct{ Code, Token string }
		api("POST", "sharing", "", map[string]any{"Action": "invite", "Member": map[string]any{"Name": "Jane", "Author": "Jane", "Email": "jane@example.org", "Grant": map[string]any{"All": true, "AllProjects": true, "Skills": []string{"allowed"}, "Rights": rights, "Git": "local", "Blocked": blocked}}}, 200, &grant)
		api("POST", "pair", "", map[string]string{"code": grant.Code, "client": "ios"}, 201, &grant)
		if grant.Token == "" {
			t.Fatal("member token missing")
		}
		return grant.Token
	}
	member, single := invite(true, true, false), invite(false, false, false)
	restricted := invite(true, true, true)
	for _, c := range []struct{ title, token, prompt, mode, bot, decision, kind, want string }{
		{"ordinary login", member, "dispatch-fixture-plain-login", "", "", "", "completed", "ordinary dispatch completed"},
		{"ordinary no grant", single, "dispatch-fixture-plain", "", "", "", "completed", "ordinary dispatch completed"},
		{"ordinary computer denied", restricted, "dispatch-fixture-plain", "", "", "", "completed", "ordinary dispatch completed"},
		{"bot computer denied", restricted, "开发 dispatch-fixture-parent", "auto", "developer", "accept", "completed", "received: reviewed draft in checkout"},
		{"handoff", member, "开发 dispatch-fixture-parent-login", "auto", "developer", "accept", "completed", "received: reviewed draft in checkout"},
		{"temporary role", member, "dispatch-fixture-parent-login", "manual", "developer", "regression", "completed", "received: verified by tester"},
		{"stay here", member, "dispatch-fixture-parent-login", "manual", "developer", protocol.KeepCurrentAgent, "completed", "received: 已选择由当前 Agent 继续处理"},
		{"decline", member, "dispatch-fixture-parent-login", "manual", "developer", "decline", "completed", "request denied: "},
		{"stop", member, "dispatch-fixture-parent-login", "manual", "developer", "stop", "stopped", "已停止任务"},
		{"direct", member, "代码评审 dispatch-fixture-auto-login", "auto", "reviewer", "accept", "completed", "review completed"},
		{"no orchestration", single, "dispatch-fixture-private", "manual", "developer", "", "completed", "no handoff available"},
		{"no skill", member, "dispatch-fixture-private", "manual", "excluded", "", "failed", "缺少已授权的 Skill"},
		{"unmatched", member, "dispatch-fixture-unmatched-login", "auto", "", "", "completed", "continued with local agent"},
		{"owner auto", "", "开发 dispatch-fixture-parent", "auto", "developer", "", "completed", "received: reviewed draft in checkout"},
	} {
		if c.token == "" {
			bind("auto")
		}
		if !t.Run(c.title, func(t *testing.T) {
			var task protocol.Task
			var pick map[string]string
			if c.mode != "" {
				pick = map[string]string{"mode": c.mode, "botId": c.bot}
			}
			if c.token != "" {
				api("POST", "shared", c.token, map[string]any{"Action": "create", "Device": cfg.DeviceID, "Project": "work", "Agent": "codex", "Prompt": c.prompt, "Bot": pick}, 201, &task)
			} else {
				api("POST", "tasks", "", map[string]any{"id": "task-" + protocol.Token(), "deviceId": cfg.DeviceID, "projectId": "work", "agent": "codex", "prompt": c.prompt, "bot": pick}, 201, &task)
			}
			events, closeStream := openTaskStream(t, ctx, s, admin, "/v1/admin/tasks/"+task.ID+"/events")
			defer closeStream()
			var text string
			turn := 0
			asked := false
			for {
				select {
				case e, ok := <-events:
					if !ok {
						t.Fatal("closed before terminal state", text)
					}
					text += e.Text
					if strings.Contains(text, "fixture-access-") || strings.Contains(text, "saved instructions") || strings.Contains(text, "[Role]") || strings.Contains(text, botChannelPrefix) {
						t.Fatalf("leaked internal details %s", text)
					}
					if e.Kind == "approval" {
						if asked || c.decision == "" || e.Tool != "botHandoff" || !e.CanApprove || !strings.Contains(e.Text, "reviewer") {
							t.Fatalf("unexpected approval %+v", e)
						}
						asked = true
						ctrl := protocol.Control{ID: "control-" + protocol.Token(), Kind: "approve", Decision: c.decision, ApprovalID: e.ApprovalID}
						if c.decision == "regression" || c.decision == protocol.KeepCurrentAgent {
							var pending []protocol.Approval
							api("GET", "workspace/approvals", c.token, nil, 200, &pending)
							if len(pending) != 1 || len(pending[0].BotChoices) != 3 || pending[0].BotChoices[1].Role != "regression" {
								t.Fatalf("unexpected choices %+v", pending)
							}
							ctrl.Decision = "accept"
							ctrl.BotRole = "unbound"
							api("POST", "shared", c.token, map[string]any{"Action": "control", "ID": task.ID, "Control": ctrl}, 409, nil)
							ctrl.BotRole = c.decision
						}
						if c.decision == "stop" {
							ctrl.Kind = "stop"
							ctrl.Decision = ""
							ctrl.ApprovalID = ""
						}
						api("POST", "shared", c.token, map[string]any{"Action": "control", "ID": task.ID, "Control": ctrl}, 204, nil)
					}
					if e.Kind == "failed" || e.Kind == "stopped" || e.Kind == "completed" {
						if e.SharedTurn != turn {
							t.Fatalf("turn=%d want %d", e.SharedTurn, turn)
						}
						if e.Kind != c.kind || !strings.Contains(text, c.want) || asked != (c.decision != "") {
							t.Fatalf("got %s, asked=%v: %s", e.Kind, asked, text)
						}
						if c.token != "" {
							if _, err := os.Stat(filepath.Join(cfg.Projects[0].Root, "handoff.txt")); !os.IsNotExist(err) {
								t.Fatal("member wrote to original checkout")
							}
						}
						if c.title == "handoff" && turn == 0 {
							api("POST", "shared", c.token, map[string]any{"Action": "resume", "ID": task.ID, "RequestID": "reply-" + protocol.Token(), "Turn": turn, "Prompt": "dispatch-fixture-parent-resume-login"}, 201, nil)
							turn++
							asked = false
							text = ""
							continue
						}
						return
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err(), text)
				}
			}
		}) {
			return
		}
	}
}

type fixtureAPI func(method, route, token string, body any, status int, out any)

func startBotFixture(t *testing.T, ctx context.Context, binary string) (*httptest.Server, string, Config, fixtureAPI) {
	t.Helper()
	s, admin, cfg, _ := startConfiguredWorker(t, ctx, binary, func(c *Config) {
		root := c.Projects[0].Root
		reviewTestGit(t, root, "init")
		writeReviewFixture(t, root, "source.txt", "original")
		reviewTestGit(t, root, "add", ".")
		reviewTestGit(t, root, "commit", "-m", "base")
	}, nil, nil)
	jar, _ := cookiejar.New(nil)
	owner := &http.Client{Jar: jar, Transport: s.Client().Transport}
	api := func(method, route, token string, body any, status int, out any) {
		t.Helper()
		data, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, method, s.URL+"/v1/app/"+route, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", s.URL)
		client := owner
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			client = s.Client()
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || out != nil && json.Unmarshal(raw, out) != nil {
			t.Fatalf("%s %s: %v", method, route, resp.Status)
		}
	}
	api("POST", "login", "", map[string]any{"token": admin}, 201, nil)
	return s, admin, cfg, api
}
