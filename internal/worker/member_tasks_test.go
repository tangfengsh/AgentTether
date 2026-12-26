package worker

import (
	"agenttether/internal/protocol"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSharedCheckoutAndIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reviewTestGit(t, root, "init")
	writeReviewFixture(t, root, "index.txt", "baseline")
	reviewTestGit(t, root, "add", ".")
	reviewTestGit(t, root, "commit", "-m", "base")
	writeReviewFixture(t, root, "index.txt", "private")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GIT_AUTHOR_NAME", "Other")
	t.Setenv("GIT_COMMITTER_NAME", "Other")
	for _, skill := range []string{"one", "private"} {
		writeReviewFixture(t, home, filepath.Join(".agents", "skills", skill, "SKILL.md"), "# test")
	}
	opts := &protocol.SharedTask{Member: "u-abc", Author: "Alice A", Email: "alice@example.org", Skills: []string{"one"}, PersonalSkills: map[string]string{"mine": "# Mine"}, Commit: true}
	ws := sharedWorkspace{src: root, dir: t.TempDir(), job: protocol.Dispatch{TaskID: "member-" + protocol.Token(), Shared: opts, Agent: protocol.AgentCodex}, lease: func(ctx context.Context, s string) (memberCredentials, error) { return memberCredentials{}, nil }}
	if err := ws.prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(ws.checkout, "index.txt")); err != nil || string(data) != "baseline" {
		t.Fatal("not an isolated copy")
	}
	if err := taskSkills("", Config{}, ws); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "mine", "private"} {
		_, e := os.Stat(filepath.Join(ws.home, ".agents", "skills", name, "SKILL.md"))
		if (e == nil) != (name != "private") {
			t.Fatalf("wrong skill %s: %v", name, e)
		}
	}
	writeReviewFixture(t, ws.checkout, "index.txt", "new")
	result, err := ws.finish(t.Context())
	if err != nil || !strings.Contains(result, "Alice A <alice@example.org>") {
		t.Fatalf("commit: %v %s", err, result)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "index.txt")); string(data) != "private" {
		t.Fatal("overwrote main checkout")
	}
	opts.PersonalGit = true
	if _, err = ws.authorize(t.Context(), "push"); err == nil {
		t.Fatal("personal credential silently fell back to local")
	}
}
func TestSharedMemberDispatch(t *testing.T) {
	if !protocol.ValidWorkerOS(runtime.GOOS) {
		t.Skip("native platforms only")
	}
	binary := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s, admin, cfg, path := startConfiguredWorker(t, ctx, binary, func(c *Config) {
		root := c.Projects[0].Root
		reviewTestGit(t, root, "init")
		writeReviewFixture(t, root, "base.txt", "original")
		reviewTestGit(t, root, "add", ".")
		reviewTestGit(t, root, "commit", "-m", "initial")
	}, nil, nil)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Transport: s.Client().Transport}
	post := func(route, token string, body any, status int, val any) {
		t.Helper()
		data, _ := json.Marshal(body)
		r, err := http.NewRequestWithContext(ctx, "POST", s.URL+"/v1/app/"+route, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", s.URL)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s: %s", route, res.Status)
		}
		if val != nil {
			if err = json.NewDecoder(res.Body).Decode(val); err != nil {
				t.Fatal(err)
			}
		}
	}
	post("login", "", map[string]string{"token": admin}, 201, nil)
	bot, _ := json.Marshal(map[string]string{"deviceId": cfg.DeviceID, "id": "developer", "name": "Developer", "role": "develop", "agent": "codex", "instructions": "Check the member fixture."})
	save, err := http.NewRequestWithContext(ctx, http.MethodPut, s.URL+"/v1/app/workflow-bots/developer", bytes.NewReader(bot))
	if err != nil {
		t.Fatal(err)
	}
	save.Header.Set("Content-Type", "application/json")
	save.Header.Set("Origin", s.URL)
	saved, err := client.Do(save)
	if err != nil {
		t.Fatal(err)
	}
	saved.Body.Close()
	if saved.StatusCode != 200 {
		t.Fatal(saved.Status)
	}
	var grant struct{ Code, Token string }
	post("sharing", "", map[string]any{"Action": "invite", "Member": map[string]any{"Name": "Jane", "Author": "Jane A", "Email": "jane@example.org", "Grant": map[string]any{"All": true, "AllProjects": true, "Rights": []string{"create", "codex", "commit", "reply", "useBot", "orchestrate"}, "Git": "local"}}}, 200, &grant)
	client.Jar = nil
	post("pair", "", map[string]string{"code": grant.Code, "client": "ios"}, 201, &grant)
	var task protocol.Task
	post("shared", grant.Token, map[string]any{"Action": "create", "Device": cfg.DeviceID, "Project": "work", "Commit": false, "Agent": "codex", "Prompt": "Edit shared checkout fixture", "Stages": []map[string]string{{"botId": "developer"}, {"role": "review"}}}, 201, &task)
	events, closeStream := openTaskStream(t, ctx, s, admin, "/v1/admin/tasks/"+task.ID+"/events")
	defer closeStream()
	var turn int
	var head string
	var fileSeq int64
	verified := false
	for {
		select {
		case e, ok := <-events:
			if !ok || e.Kind == "failed" || e.Kind == "stopped" {
				t.Fatalf("execution failed %+v", e)
			}
			if e.Text == "reviewed shared checkout" {
				verified = true
			}
			if strings.Contains(e.Text, "[base](./base.txt)") {
				fileSeq = e.Seq
			}
			if e.Kind == "completed" {
				if e.SharedTurn != turn {
					t.Fatalf("got turn %d want %d", e.SharedTurn, turn)
				}
				dir := filepath.Join(filepath.Dir(path), "shared-tasks", task.ID, "checkout")
				if turn == 0 {
					head = reviewTestGit(t, dir, "rev-parse", "HEAD")
					writeReviewFixture(t, dir, "untracked.txt", "keep")
				}
				if reviewTestGit(t, dir, "rev-parse", "HEAD") != head || reviewTestGit(t, dir, "show", ":shared.txt") != "done" || !strings.Contains(reviewTestGit(t, dir, "status", "--short"), "?? untracked.txt") {
					t.Fatal("changed HEAD, index, or untracked file")
				}
				if b, err := os.ReadFile(filepath.Join(dir, "shared.txt")); err != nil || string(b) != "done"+strings.Repeat("!", turn) {
					t.Fatal("missing change", err)
				}
				if _, err := os.Stat(filepath.Join(cfg.Projects[0].Root, "shared.txt")); !os.IsNotExist(err) {
					t.Fatal("original workspace changed")
				}
				writeReviewFixture(t, cfg.Projects[0].Root, "base.txt", "private edit")
				if turn == 0 {
					if !verified {
						t.Fatal("review stage did not run")
					}
					if fileSeq == 0 {
						t.Fatal("missing preview message")
					}
					var ticket struct{ Path string }
					post("workspace/sessions/t-"+task.ID+"/local-report", grant.Token, map[string]any{"localFile": "./base.txt", "seq": fileSeq}, 201, &ticket)
					req, err := http.NewRequestWithContext(ctx, "GET", s.URL+ticket.Path, nil)
					if err != nil {
						t.Fatal(err)
					}
					req.Header.Set("Authorization", "Bearer "+grant.Token)
					res, err := client.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					body, err := io.ReadAll(res.Body)
					res.Body.Close()
					if err != nil || res.StatusCode != 200 || string(body) != "original" {
						t.Fatalf("shared preview %d %s %v", res.StatusCode, body, err)
					}
				}
				read, err := http.NewRequestWithContext(ctx, "GET", s.URL+"/v1/app/workspace/sessions/t-"+task.ID+"/diff", nil)
				if err != nil {
					t.Fatal(err)
				}
				read.Header.Set("Authorization", "Bearer "+grant.Token)
				result, err := client.Do(read)
				if err != nil {
					t.Fatal(err)
				}
				defer result.Body.Close()
				var diff protocol.SessionDiff
				if err = json.NewDecoder(result.Body).Decode(&diff); err != nil || result.StatusCode != 200 || !strings.Contains(diff.Patch, "shared.txt") || strings.Contains(diff.Patch, "private edit") {
					t.Fatalf("member diff %s: %+v %v", result.Status, diff, err)
				}
				if turn == 2 {
					return
				}
				var next protocol.Task
				body := map[string]any{"Action": "resume", "ID": task.ID, "RequestID": "reply-" + protocol.Token(), "Turn": turn, "Prompt": "Continue shared edits"}
				post("shared", grant.Token, body, 201, &next)
				if next.ID != task.ID || next.CreatedAt != task.CreatedAt {
					t.Fatal("follow-up created another task", next)
				}
				post("shared", grant.Token, body, 200, nil)
				body["RequestID"] = "reply-" + protocol.Token()
				post("shared", grant.Token, body, 409, nil)
				turn++
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestSharedGitPushAndRevocation(t *testing.T) {
	root, err := canonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	reviewTestGit(t, root, "init", "-b", "main")
	writeReviewFixture(t, root, "project", "v1")
	reviewTestGit(t, root, "add", ".")
	reviewTestGit(t, root, "commit", "-m", "baseline")
	base := reviewTestGit(t, root, "rev-parse", "HEAD")
	remote := filepath.Join(t.TempDir(), "site.git")
	reviewTestGit(t, root, "clone", "--bare", root, remote)
	reviewTestGit(t, root, "remote", "add", "origin", remote)
	for _, revoke := range []bool{false, true} {
		job := protocol.Dispatch{TaskID: "member-" + protocol.Token(), Shared: &protocol.SharedTask{Author: "Team Member", Member: "u-user", Email: "member@example.org", Pull: true, Commit: true, Push: true}}
		var actions []string
		ws := sharedWorkspace{src: root, dir: t.TempDir(), job: job, lease: func(ctx context.Context, action string) (memberCredentials, error) {
			actions = append(actions, action)
			if revoke && action == "push" {
				return memberCredentials{}, context.Canceled
			}
			return memberCredentials{}, nil
		}}
		if err := ws.prepare(t.Context()); err != nil {
			t.Fatal(err)
		}
		writeReviewFixture(t, ws.checkout, "project", "v2")
		_, err := ws.finish(t.Context())
		if revoke != (err != nil) || strings.Join(actions, ",") != "run,pull,commit,push" {
			t.Fatal(err, actions)
		}
		ref := "refs/heads/" + ws.branch
		got := reviewTestGit(t, remote, "for-each-ref", "--format=%(refname)", ref)
		if revoke && got != "" || !revoke && got != ref {
			t.Fatalf("unexpected branch: %q", got)
		}
		if !revoke {
			ident := reviewTestGit(t, remote, "show", "-s", "--format=%an <%ae> / %cn <%ce>", ref)
			if ident != "Team Member <member@example.org> / Team Member <member@example.org>" {
				t.Fatal(ident)
			}
		}
		if reviewTestGit(t, remote, "rev-parse", "main") != base {
			t.Fatal("changed remote main")
		}
	}
}

func TestSharedProviderAllowlist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("ANTHROPIC_API_KEY", "claudeTest")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_MODEL", "")
	writeReviewFixture(t, home, "auth.json", `{"OPENAI_API_KEY":"codexTest","tokens":{"refresh_token":"neverCopy"}}`)
	writeReviewFixture(t, home, "settings.json", `{"env":{"NOT_ALLOWED":"shouldNotCopy"},"hooks":{"example":"command"}}`)
	ws := sharedWorkspace{home: t.TempDir(), job: protocol.Dispatch{Agent: protocol.AgentCodex, Shared: &protocol.SharedTask{ReuseAgent: true}}}
	env, login, err := sharedAgentAuth(Config{CodexHome: home}, ws)
	if err != nil || len(env) != 0 || login != nil {
		t.Fatal(err, "unexpected Codex provider")
	}
	data, err := os.ReadFile(filepath.Join(ws.home, ".codex", "auth.json"))
	if err != nil || string(data) != `{"OPENAI_API_KEY":"codexTest"}` {
		t.Fatal(err, "unexpected Codex settings")
	}
	ws.job.Agent = protocol.AgentClaudeCode
	env, login, err = sharedAgentAuth(Config{}, ws)
	if err != nil || login != nil || strings.Join(env, ",") != "ANTHROPIC_API_KEY=claudeTest" {
		t.Fatal(err, "unexpected Claude settings")
	}
}
