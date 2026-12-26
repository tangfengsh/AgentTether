package worker

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

type memberCredentials struct{ Repository, Token string }
type sharedWorkspace struct {
	dir, src, checkout, branch, home, git, hook, remote string
	base                                                string
	job                                                 protocol.Dispatch
	lease                                               func(context.Context, string) (memberCredentials, error)
}

func (w *taskWorker) memberPermission(ctx context.Context, id, action string) (memberCredentials, error) {
	var grant memberCredentials
	req, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := w.media.request(req, w.identity, "member-task", "GET", "/v1/workers/member-tasks/"+id+"?action="+action, nil)
	if err != nil {
		return grant, errors.New("无法核对任务授权")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&grant) != nil {
		return grant, errors.New("任务或 Git 授权失效")
	}
	return grant, nil
}

func gitEnv(p *protocol.SharedTask) []string {
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "GIT_") && !strings.HasPrefix(strings.ToUpper(v), "SSH_ASKPASS=") {
			env = append(env, v)
		}
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "SSH_ASKPASS_REQUIRE=never", "GIT_SSH_COMMAND=ssh -o BatchMode=yes", "GIT_AUTHOR_NAME="+p.Author, "GIT_AUTHOR_EMAIL="+p.Email, "GIT_COMMITTER_NAME="+p.Author, "GIT_COMMITTER_EMAIL="+p.Email)
}

func (ws sharedWorkspace) command(ctx context.Context, dir string, cred memberCredentials, args ...string) (string, error) {
	flags := []string{"-c", "core.hooksPath=" + ws.hook, "-c", "commit.gpgSign=false", "-c", "submodule.recurse=false", "-c", "push.followTags=false", "-c", "http.followRedirects=false"}
	cmd := exec.CommandContext(ctx, ws.git, append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = gitEnv(ws.job.Shared)
	if cred.Token != "" {
		// Only the Git child gets the temporary authorization header. Do not
		// include it in command arguments, repository config, events or receipts.
		auth := base64.StdEncoding.EncodeToString([]byte("oauth2:" + cred.Token))
		cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=https", "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=", "GIT_CONFIG_KEY_1=http.extraHeader", "GIT_CONFIG_VALUE_1=Authorization: Basic "+auth)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("Git " + args[0] + " 失败，请检查仓库、分支及权限")
	}
	return strings.TrimSpace(string(out)), nil
}

func (ws sharedWorkspace) authorize(ctx context.Context, action string) (memberCredentials, error) {
	c, err := ws.lease(ctx, action)
	if err != nil {
		return c, err
	}
	if (action == "pull" || action == "push" || action == "pr") && ws.job.Shared.PersonalGit {
		u, e := url.Parse(ws.remote)
		if e != nil || c.Token == "" || u.Scheme != "https" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || ws.remote != c.Repository {
			return memberCredentials{}, errors.New("请使用与 origin 完全匹配的个人 HTTPS 仓库授权")
		}
	}
	return c, nil
}
func (ws *sharedWorkspace) prepare(ctx context.Context) error {
	return ws.prepareSession(ctx, nil)
}
func (ws *sharedWorkspace) prepareSession(ctx context.Context, session *sharedAgentSession) error {
	p := ws.job.Shared
	if p == nil || !protocol.ValidID(ws.job.TaskID) || !protocol.MemberTask(ws.job.TaskID) || !protocol.ValidGitIdentity(p.Author, p.Email) || !protocol.ValidID(p.Member) || p.Push && !p.Commit || p.PR && !p.Push {
		return errors.New("无效共享任务")
	}
	if _, err := ws.authorize(ctx, "run"); err != nil {
		return err
	}
	var err error
	ws.git, err = exec.LookPath("git")
	if err != nil {
		return err
	}
	ws.checkout = filepath.Join(ws.dir, "checkout")
	ws.home = filepath.Join(ws.dir, "home")
	ws.hook = filepath.Join(ws.dir, "empty-hooks")
	ws.branch = "agenttether/" + p.Member + "/" + ws.job.TaskID
	if p.Turn != 0 {
		if session == nil || p.Turn < 0 {
			return errors.New("无效共享回合")
		}
		return ws.reopen(ctx, session)
	}
	for _, f := range []string{ws.home, ws.hook} {
		if err = os.Mkdir(f, 0700); err != nil {
			return err
		}
	}
	none := memberCredentials{}
	top, err := ws.command(ctx, ws.src, none, "rev-parse", "--show-toplevel")
	root, e := canonicalRoot(filepath.FromSlash(top))
	if err != nil || e != nil || root != ws.src {
		return errors.New("成员任务需要已登记的 Git 仓库根目录")
	}
	if p.Push || p.Pull {
		ws.remote, err = ws.command(ctx, ws.src, none, "remote", "get-url", "origin")
		if u, e := url.Parse(ws.remote); e == nil && (u.Scheme == "https" || u.Scheme == "http") && (u.User != nil || u.RawQuery != "" || u.Fragment != "") {
			return errors.New("请使用不包含凭据或查询参数的 origin")
		}
		if err != nil || ws.remote == "" || strings.HasPrefix(ws.remote, "-") || strings.ContainsAny(ws.remote, "\r\n") {
			return errors.New("缺少有效的 origin")
		}
	}
	source := ws.src
	cred := none
	if p.Pull {
		cred, err = ws.authorize(ctx, "pull")
		if err != nil {
			return err
		}
		source = ws.remote
	}
	if _, err = ws.command(ctx, ws.dir, cred, "clone", "--quiet", "--no-local", "--no-tags", "--single-branch", "--", source, ws.checkout); err != nil {
		return err
	}
	if _, err = ws.command(ctx, ws.checkout, none, "switch", "-c", ws.branch); err != nil {
		return err
	}
	ws.base, err = ws.command(ctx, ws.checkout, none, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// Keep repository metadata, remotes and hooks out of the agent's checkout.
	return os.Rename(filepath.Join(ws.checkout, ".git"), filepath.Join(ws.dir, "metadata"))
}
func (ws sharedWorkspace) restoreMetadata() error {
	if _, e := os.Lstat(filepath.Join(ws.checkout, ".git")); !errors.Is(e, os.ErrNotExist) {
		return errors.New("工作区 Git 元数据发生变化")
	}
	return os.Rename(filepath.Join(ws.dir, "metadata"), filepath.Join(ws.checkout, ".git"))
}
func (ws sharedWorkspace) finish(ctx context.Context) (string, error) {
	if e := ws.restoreMetadata(); e != nil {
		return "", e
	}
	p := ws.job.Shared
	local := func(args ...string) (string, error) {
		return ws.command(ctx, ws.checkout, memberCredentials{}, args...)
	}
	if p.Turn > 0 {
		// A follow-up must not even change the user's staging choices.
		stat, err := local("status", "--short", "--untracked-files=normal")
		if len(stat) > 3000 {
			stat = stat[:3000]
		}
		return "已保留原工作目录和暂存区修改\n" + stat, err
	}
	if _, e := local("add", "--all", "--", "."); e != nil {
		return "", e
	}
	stat, e := local("diff", "--cached", "--stat", "--no-ext-diff")
	if e != nil || stat == "" {
		return "没有代码变更", e
	}
	if len(stat) > 3000 {
		stat = stat[:3000]
	}
	if !p.Commit {
		return "修改保留在 Worker 的 shared-tasks/" + ws.job.TaskID + "/checkout\n" + stat, nil
	}
	if _, e = ws.authorize(ctx, "commit"); e != nil {
		return "", e
	}
	if _, e = local("commit", "-m", "AgentTether "+ws.job.TaskID); e != nil {
		return "", e
	}
	identity, e := local("show", "-s", "--format=%an <%ae>%n%cn <%ce>", "HEAD")
	want := p.Author + " <" + p.Email + ">"
	if e != nil || identity != want+"\n"+want {
		return "", errors.New("Git 提交署名校验失败")
	}
	hash, e := local("rev-parse", "HEAD")
	if e != nil {
		return "", e
	}
	summary := fmt.Sprintf("%s · %s\n%s\n%s", ws.branch, want, hash, stat)
	if p.Push {
		cred, e := ws.authorize(ctx, "push")
		if e != nil {
			return summary, e
		}
		if _, e = ws.command(ctx, ws.checkout, cred, "push", "--", ws.remote, hash+":refs/heads/"+ws.branch); e != nil {
			return summary, e
		}
		if p.PR {
			cred, e = ws.authorize(ctx, "pr")
			if e != nil {
				return summary, e
			}
			link, e := ws.createPR(ctx, cred)
			if e != nil {
				return summary, e
			}
			summary += "\n" + link
		}
	}
	return summary, nil
}

func (ws sharedWorkspace) createPR(ctx context.Context, c memberCredentials) (string, error) {
	path := strings.TrimSuffix(ws.remote, ".git")
	repo, ok := strings.CutPrefix(path, "https://github.com/")
	if !ok {
		repo, ok = strings.CutPrefix(path, "git@github.com:")
	}
	if !ok || strings.Count(repo, "/") != 1 || strings.ContainsAny(repo, " ?#:@") {
		return "", errors.New("自动 PR 仅支持 github.com")
	}
	base, err := ws.command(ctx, ws.checkout, memberCredentials{}, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "gh", "pr", "create", "--repo", "github.com/"+repo, "--head", ws.branch, "--base", strings.TrimPrefix(base, "origin/"), "--draft", "--title", "AgentTether "+ws.job.TaskID, "--body", "Created for "+ws.job.Shared.Member)
	cmd.Dir = ws.dir
	cmd.Env = append(gitEnv(ws.job.Shared), "GH_PROMPT_DISABLED=1")
	if c.Token != "" {
		cmd.Env = append(cmd.Env, "GH_TOKEN="+c.Token, "GITHUB_TOKEN=", "GH_CONFIG_DIR="+ws.home)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("创建草稿 PR 失败，请检查 gh 及授权")
	}
	return strings.TrimSpace(string(out)), nil
}

func taskSkills(config string, cfg Config, ws sharedWorkspace) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	p := ws.job.Shared
	agent := ws.job.Agent
	dir := cfg.SkillDirectory
	var l skillLayout
	var base protocol.SkillManifest
	state := ""
	if dir != "" {
		state = skillStateDir(config, cfg, dir)
		if base, err = readSkillBaseline(filepath.Join(state, "manifest.json")); err != nil {
			return err
		}
		if l, err = readSkillLayout(state, base); err != nil {
			return err
		}
	}
	base.Agents = []string{agent}
	sources := map[string]string{}
	if p.AllSkills || len(p.Skills) > 0 {
		for k, path := range localSkillSources(home, dir, state, l, base) {
			if k[0] == agent && (p.AllSkills || slices.Contains(p.Skills, k[1])) {
				sources[k[1]] = path
			}
		}
		// Codex also discovers individual skills in the local AgentTether
		// view. Do not copy the view wholesale, enumerate unrelated folders,
		// or treat this Worker's Hub-managed installs as local grants.
		if agent == protocol.AgentCodex {
			for _, folder := range []string{"agenttether", "agenttether-shared"} {
				view := filepath.Join(agentSkillCatalog(home, agent), folder)
				entries, _ := os.ReadDir(view)
				for _, entry := range entries {
					name := entry.Name()
					if !protocol.ValidSkillName(name) || sources[name] != "" || !p.AllSkills && !slices.Contains(p.Skills, name) {
						continue
					}
					if slices.ContainsFunc(base.Bindings, func(b protocol.SkillBinding) bool { return b.Agent == agent && b.Name == name }) {
						continue
					}
					path := filepath.Join(view, name)
					if hasSkillManifest(path) && !sameSkillLink(path, l.Links[path]) {
						sources[name] = path
					}
				}
			}
		}
	}
	if p.HubSkills {
		for _, b := range base.Bindings {
			if b.Device == cfg.DeviceID && b.Agent == agent && sources[b.Name] == "" {
				sources[b.Name] = l.location(dir, state, b)
			}
		}
	}
	dest := agentSkillCatalog(ws.home, agent)
	for name, path := range sources {
		files, e := readLocalSkill(path, name)
		if e != nil {
			return e
		}
		for key, f := range files {
			dst := filepath.Join(dest, filepath.FromSlash(key))
			if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
				return e
			}
			mode := os.FileMode(0600)
			if f.info.Executable {
				mode = 0700
			}
			if e = os.WriteFile(dst, f.data, mode); e != nil {
				return e
			}
		}
	}
	for n, body := range p.PersonalSkills {
		if !protocol.ValidSkillName(n) || sources[n] != "" {
			return errors.New("个人 Skill 名称无效或重复")
		}
		target := filepath.Join(dest, n)
		if err = os.MkdirAll(target, 0700); err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(target, "SKILL.md"), []byte(body), 0600); err != nil {
			return err
		}
	}
	return nil
}

func (w *taskWorker) executeShared(ctx context.Context, cfg Config, root string, job protocol.Dispatch, controls <-chan protocol.Control, emit func(protocol.Event)) {
	if job.Shared == nil || !protocol.ValidID(job.TaskID) || !protocol.MemberTask(job.TaskID) {
		emit(protocol.Event{Kind: "failed", Text: "无效共享任务"})
		return
	}
	dir := filepath.Join(filepath.Dir(w.path), "shared-tasks", job.TaskID)
	var ws sharedWorkspace
	ws = sharedWorkspace{dir: dir, src: root, job: job, lease: func(ctx context.Context, op string) (memberCredentials, error) {
		if job.Shared.PersonalGit && (op == "pull" || op == "push" || op == "pr") {
			sum := sha256.Sum256([]byte(ws.remote))
			op += "&repository=" + protocol.Encode(sum[:])
		}
		if job.Shared.Turn > 0 {
			op += "&turn=" + strconv.Itoa(job.Shared.Turn)
		}
		return w.memberPermission(ctx, job.TaskID, op)
	}}
	fail := func(err error) { emit(protocol.Event{Kind: "failed", Text: err.Error()}) }
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		fail(err)
		return
	}
	if job.Shared.Turn == 0 {
		if err := os.Mkdir(dir, 0700); err != nil {
			fail(errors.New("任务目录已存在或无法创建"))
			return
		}
	}
	parent, err := canonicalRoot(filepath.Dir(dir))
	canonical, dirErr := canonicalRoot(dir)
	if err != nil || dirErr != nil || canonical != filepath.Join(parent, job.TaskID) {
		fail(errors.New("原任务目录不可用"))
		return
	}
	ws.dir = canonical
	session := &sharedAgentSession{ctx: ctx, db: w.outbox.db, owner: replyOwner(w.identity), job: job, root: root}
	if err := ws.prepareSession(ctx, session); err != nil {
		fail(err)
		return
	}
	job.Prompt = ws.job.Prompt
	// Failed or stopped jobs also retain a reviewable checkout.
	defer func() {
		if _, e := os.Lstat(filepath.Join(ws.dir, "metadata")); e == nil {
			_ = ws.restoreMetadata()
		}
	}()
	_, err = w.outbox.db.ExecContext(ctx, `INSERT OR IGNORE INTO task_review_contexts(owner,task_id,cwd,base) VALUES(?,?,?,?)`, session.owner, job.TaskID, ws.checkout, ws.base)
	if err != nil {
		fail(errors.New("无法记录共享任务目录"))
		return
	}
	cleaned := false
	defer func() {
		if !cleaned {
			_ = ws.cleanHome()
		}
	}()
	if err := taskSkills(w.path, cfg, ws); err != nil {
		fail(errors.New("无法安全加载授权 Skills"))
		return
	}
	env := []string{"HOME=" + ws.home, "USERPROFILE=" + ws.home, "CODEX_HOME=" + filepath.Join(ws.home, ".codex"), "CLAUDE_CONFIG_DIR=" + filepath.Join(ws.home, ".claude"), "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	for _, key := range []string{"PATH", "TMPDIR", "TEMP", "TMP", "LANG", "SYSTEMROOT", "PATHEXT"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	if _, err := ws.authorize(ctx, "check"); err != nil {
		fail(err)
		return
	}
	if job.Shared.ReuseAgent {
		auth, login, err := sharedAgentAuth(cfg, ws)
		if err != nil {
			fail(errors.New("无法加载授权的 Agent 配置"))
			return
		}
		env = append(env, auth...)
		session.login = login
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-tick.C:
				if _, e := ws.authorize(run, "check"); e != nil {
					cancel()
					return
				}
			}
		}
	}()
	var end protocol.Event
	if job.Bot != nil {
		end = w.executeBot(run, cfg, ws.checkout, ws.home, job, env, session, controls, emit)
	} else {
		// Queued work from older clients can still finish with its original plan.
		stages := job.Shared.Stages
		original := job
		if len(stages) == 0 {
			stages = []protocol.SharedStage{{}}
		}
		for i, stage := range stages {
			job = original
			end = protocol.Event{}
			var title string
			if len(job.Shared.Stages) > 0 {
				if _, err := ws.authorize(run, "check"); err != nil {
					fail(err)
					return
				}
				title = fmt.Sprintf("阶段 %d/%d · %s", i+1, len(stages), stage.Name)

				job.Prompt = original.Prompt + "\n[" + title + "]\n" + stage.Instructions
				if stage.Model != "" {
					job.Model, job.ReasoningEffort = stage.Model, stage.ReasoningEffort
				}
			}
			forward := func(e protocol.Event) {
				switch e.Kind {
				case "completed", "failed", "stopped":
					end = e
				default:
					if title != "" && e.Kind == "user_message" && e.Text == job.Prompt {
						return
					}
					if title != "" && e.Kind == "running" {
						if i == 0 {
							emit(e)
							emit(protocol.Event{Kind: "user_message", Text: original.Prompt})
						}
						emit(protocol.Event{Kind: "output", Text: "\n\n### " + title + "\n\n"})
						return
					}
					emit(e)
					if e.Kind == "running" && job.Agent == protocol.AgentCodex && job.Shared.Turn == 0 {
						emit(protocol.Event{Kind: "user_message", Text: original.Prompt})
					}
				}
			}
			switch job.Agent {
			case protocol.AgentCodex:
				codex.Run(run, codex.Options{Binary: cfg.CodexBinary, Root: ws.checkout, Task: job, Env: env, LocalLogin: session.login, ResumeThread: session.thread, SaveThread: session.save}, controls, forward)
			case protocol.AgentClaudeCode:
				end.Kind, end.Text = runClaudeWithEnv(run, claudeBinary(), ws.checkout, job.Prompt, job.Model, controls, forward, nil, env, session)
			default:
				fail(errors.New("未知 Agent"))
				return
			}
			if end.Kind != "completed" || session.thread == "" {
				break
			}
		}
	}
	if err := ws.cleanHome(); err != nil {
		fail(errors.New("无法清理临时 Agent 配置"))
		return
	}
	cleaned = true
	if end.Kind == "completed" && session.thread == "" {
		fail(errors.New("Agent 未返回可恢复的会话标识，代码仍保留在原目录"))
		return
	}
	if end.Kind == "completed" {
		result, e := ws.finish(run)
		if e != nil {
			fail(fmt.Errorf("%s %w", result, e))
			return
		}
		emit(protocol.Event{Kind: "output", Text: "\n" + result})
	}
	emit(end)
}

// Copy only approved provider settings. Do not transfer OAuth refresh tokens,
// hooks, MCP servers, permissions or transcripts into the shared HOME.
func sharedAgentAuth(cfg Config, ws sharedWorkspace) ([]string, *codex.LocalLogin, error) {
	if ws.job.Shared == nil || !ws.job.Shared.ReuseAgent {
		return nil, nil, nil
	}
	read := func(path string, v any) error {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return errors.New("invalid provider file")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, v)
	}
	if ws.job.Agent == protocol.AgentCodex {
		home, err := codexHome(cfg.CodexHome)
		if err != nil {
			return nil, nil, err
		}
		key := os.Getenv("OPENAI_API_KEY")
		if key == "" {
			var auth struct {
				Key string `json:"OPENAI_API_KEY"`
			}
			if err = read(filepath.Join(home, "auth.json"), &auth); err != nil {
				return nil, nil, err
			}
			key = auth.Key
		}
		root := filepath.Join(ws.home, ".codex")
		if err := os.MkdirAll(root, 0700); err != nil {
			return nil, nil, err
		}
		if dir, err := os.Lstat(root); err != nil || !dir.IsDir() {
			return nil, nil, errors.New("invalid task configuration directory")
		}
		if key == "" {
			// Ask the local CLI after the Hub revalidates this exact task
			// and turn. Each nested Bot and token refresh checks again.
			return nil, &codex.LocalLogin{Home: home, Authorize: func(ctx context.Context) error {
				_, err := ws.authorize(ctx, "codex-login")
				return err
			}}, nil
		}
		body, _ := json.Marshal(map[string]string{"OPENAI_API_KEY": key})
		return nil, nil, os.WriteFile(filepath.Join(root, "auth.json"), body, 0600)
	}
	if ws.job.Agent != protocol.AgentClaudeCode {
		return nil, nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, ".claude")
	}
	var settings struct{ Env map[string]any }
	if err = read(filepath.Join(dir, "settings.json"), &settings); err != nil {
		return nil, nil, err
	}
	var env []string
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL"} {
		v, ok := os.LookupEnv(key)
		if !ok {
			v, _ = settings.Env[key].(string)
		}
		if v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env, nil, nil
}
