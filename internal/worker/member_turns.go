package worker

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

// Native IDs never come from a client, checkout file, or the Hub.
type sharedAgentSession struct {
	login        *codex.LocalLogin
	ctx          context.Context
	db           *sql.DB
	owner        string
	job          protocol.Dispatch
	root, thread string
}

func (s *sharedAgentSession) load() (bool, error) {
	var member, project, agent, root string
	err := s.db.QueryRowContext(s.ctx, `SELECT member,project,agent,root,thread FROM shared_agent_sessions WHERE owner=? AND task_id=?`, s.owner, s.job.TaskID).Scan(&member, &project, &agent, &root, &s.thread)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || member != s.job.Shared.Member || project != s.job.ProjectID || agent != s.job.Agent || root != s.root || !protocol.ValidID(s.thread) {
		return false, errors.New("原会话的成员、项目或 Agent 不匹配")
	}
	return true, nil
}
func (s *sharedAgentSession) save(id string) error {
	if !protocol.ValidID(id) || s.thread != "" && s.thread != id {
		return errors.New("原生会话标识不匹配")
	}
	if s.thread == id {
		return nil
	}
	_, err := s.db.ExecContext(s.ctx, `INSERT INTO shared_agent_sessions(owner,task_id,member,project,agent,root,thread) VALUES(?,?,?,?,?,?,?)`, s.owner, s.job.TaskID, s.job.Shared.Member, s.job.ProjectID, s.job.Agent, s.root, id)
	if err == nil {
		s.thread = id
	}
	return err
}

// Keep only the Agent's native history. In particular auth.json, provider
// settings and Skills are short-lived and re-created under the current grant.
func (ws sharedWorkspace) cleanHome() error {
	if actual, err := canonicalRoot(ws.home); err != nil || actual != ws.home {
		return errors.New("临时配置目录异常")
	}
	root := ".codex"
	if ws.job.Agent == protocol.AgentClaudeCode {
		root = ".claude"
	}
	entries, err := os.ReadDir(ws.home)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(ws.home, entry.Name())
		if entry.Name() != root || !entry.IsDir() {
			if err = os.RemoveAll(path); err != nil {
				return err
			}
			continue
		}
		if actual, e := canonicalRoot(path); e != nil || actual != path {
			return errors.New("Agent 配置目录异常")
		}
		children, e := os.ReadDir(path)
		if e != nil {
			return e
		}
		for _, child := range children {
			name := child.Name()
			if child.IsDir() && (root == ".codex" && name == "sessions" || root == ".claude" && name == "projects") {
				continue
			}
			if root == ".codex" && child.Type().IsRegular() && (name == "session_index.jsonl" || strings.HasPrefix(name, "state_") && strings.Contains(name, ".sqlite")) {
				continue
			}
			if e = os.RemoveAll(filepath.Join(path, name)); e != nil {
				return e
			}
		}
	}
	return nil
}

func (ws *sharedWorkspace) reopen(ctx context.Context, session *sharedAgentSession) error {
	p := ws.job.Shared
	if p.Prompt == "" || p.Pull || p.Commit || p.Push || p.PR {
		return errors.New("无效的共享会话续接请求")
	}
	for _, path := range []string{ws.checkout, filepath.Join(ws.checkout, ".git"), ws.hook} {
		if actual, err := canonicalRoot(path); err != nil || actual != path {
			return errors.New("原任务目录缺失或发生变化，已停止追问")
		}
	}
	branch, err := ws.command(ctx, ws.checkout, memberCredentials{}, "symbolic-ref", "--short", "HEAD")
	if err != nil || branch != ws.branch {
		return errors.New("原任务分支已变化，已停止追问")
	}
	found, err := session.load()
	if err != nil {
		return err
	}
	var saved string
	err = session.db.QueryRowContext(ctx, `SELECT cwd,base FROM task_review_contexts WHERE owner=? AND task_id=?`, session.owner, ws.job.TaskID).Scan(&saved, &ws.base)
	if errors.Is(err, sql.ErrNoRows) && !found {
		// Before diff tracking, this branch was created from the clone's HEAD.
		ws.base, err = ws.command(ctx, ws.checkout, memberCredentials{}, "rev-parse", "refs/remotes/origin/HEAD")
		saved = ws.checkout
	}
	if err != nil || saved != ws.checkout || !validReviewCommit(ws.base) {
		return errors.New("无法验证原任务的工作目录")
	}
	if !found {
		if p.Turn != 1 || p.LegacyPrompt == "" {
			return errors.New("原 Agent 会话不可用，已保留原工作目录")
		}
		if err = os.Mkdir(ws.home, 0700); err != nil {
			return errors.New("原会话数据异常，已保留原工作目录")
		}
		ws.job.Prompt = p.LegacyPrompt
	} else {
		if err = ws.cleanHome(); err != nil {
			return err
		}
		ws.job.Prompt = p.Prompt
	}
	if _, err = os.Lstat(filepath.Join(ws.dir, "metadata")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("原任务仍在使用 Git 元数据")
	}
	return os.Rename(filepath.Join(ws.checkout, ".git"), filepath.Join(ws.dir, "metadata"))
}
