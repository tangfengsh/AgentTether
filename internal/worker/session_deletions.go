package worker

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

var errUnconfirmedDeletion = errors.New("本机删除结果待确认，请查看执行电脑上的原会话")

func (w *taskWorker) executeSessionDeletion(job protocol.SessionDeletion) {
	defer func() {
		w.deletingSession.Store(false)
		w.notify()
	}()
	if err := w.applySessionDeletionJob(job); err != nil {
		log.Print("persist session deletion result: ", err)
	}
}

func (w *taskWorker) applySessionDeletionJob(job protocol.SessionDeletion) error {
	if !protocol.ValidID(job.ID) || !protocol.ValidID(job.ThreadID) || !protocol.ValidObservationScope(job.ProjectID) {
		return errors.New("invalid session deletion")
	}
	owner := replyOwner(w.identity)
	res, err := w.outbox.db.ExecContext(w.ctx, `INSERT OR IGNORE INTO session_deletion_inbox(owner,id,thread_id) VALUES(?,?,?)`,
		owner, job.ID, job.ThreadID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	event := protocol.Event{
		Kind: protocol.SessionDeletionResult, NativeSessionID: job.ThreadID, Agent: job.Agent,
		ProjectID: job.ProjectID, ControlID: job.ID,
	}
	if n == 0 {
		var recorded sql.NullString
		err := w.outbox.db.QueryRowContext(w.ctx, `SELECT result FROM session_deletion_inbox
			WHERE owner=? AND id=? AND thread_id=?`, owner, job.ID, job.ThreadID).Scan(&recorded)
		if err != nil {
			return err
		}
		if recorded.Valid {
			_, err := w.outbox.db.ExecContext(w.ctx, "INSERT OR IGNORE INTO outbox(id,body) VALUES(json_extract(?1,'$.id'),?1)",
				recorded.String)
			return err
		}
		// A previous Worker may have stopped between the native deletion and its receipt.
		event.ReplyState, event.Text = "unknown", errUnconfirmedDeletion.Error()
	} else if err := w.deleteLocalSession(job); err != nil {
		event.Text = err.Error()
		if errors.Is(err, errUnconfirmedDeletion) || errors.Is(err, codex.ErrUnconfirmedDeletion) {
			event.ReplyState = "unknown"
		}
	} else {
		event.Success = true
	}

	event, body, err := prepareEvent(event)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), 4*time.Second)
	defer cancel()
	tx, err := w.outbox.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE session_deletion_inbox SET result=? WHERE owner=? AND id=?", string(body), owner, job.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(id,body) VALUES(?,?)", event.ID, string(body)); err != nil {
		return err
	}
	return tx.Commit()
}

func (w *taskWorker) deleteLocalSession(job protocol.SessionDeletion) error {
	if job.ExpiresAt <= time.Now().UnixMilli() {
		return errors.New("删除未执行，会话有新活动或请求已超时")
	}
	cfg, err := w.loadConfig()
	if err != nil {
		return errors.New("无法读取本机 Worker 配置")
	}
	if !cfg.sharesObservation(protocol.Event{Kind: "session_started", Agent: job.Agent, ProjectID: job.ProjectID, CreatedAt: job.ExpiresAt}) {
		return errors.New("本机已停止共享这条会话")
	}
	if _, active := w.activeTextReplies.Load(job.ThreadID); active {
		return errors.New("原会话正在处理远程回复")
	}
	ctx, cancel := context.WithDeadline(w.ctx, time.UnixMilli(job.ExpiresAt))
	defer cancel()
	switch job.Agent {
	case protocol.AgentCodex:
		project, _ := cfg.workspace(job.ProjectID)
		if slices.Contains(project.BlockedCodexThreads, job.ThreadID) {
			return errors.New("本机已排除这条 Codex 会话")
		}
		var root string
		if job.ProjectID != protocol.AllAgentSessionsID {
			root, err = project.resolveRoot()
			if err != nil {
				return errors.New("本机共享目录暂不可用")
			}
		}
		home, err := codexHome(cfg.CodexHome)
		if err != nil {
			return errors.New("本机 Codex 配置暂不可用")
		}
		all := job.ProjectID == protocol.AllAgentSessionsID
		err = codex.DeleteDesktopThread(ctx, w.codexEndpoint(home), root, all, job.ThreadID)
		if !errors.Is(err, codex.ErrDesktopUnavailable) {
			return err
		}
		if err := requireClosedAgent(ctx, "Codex", "codex", "codex-cli"); err != nil {
			return err
		}
		return codex.DeleteClosedCLIThread(ctx, cfg.CodexBinary, home, root, all, job.ThreadID)
	case protocol.AgentClaudeCode, protocol.AgentWorkBuddy:
		return deleteAgentTranscript(ctx, cfg, job)
	case protocol.AgentTrae:
		return deleteTraeSession(ctx, cfg, job)
	default:
		return errors.New("当前 Worker 未适配此 Agent 的会话删除")
	}
}
