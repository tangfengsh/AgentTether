package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const sessionDeletionSchema = `
CREATE TABLE IF NOT EXISTS device_session_deletes (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS session_deletions (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	issuer_id TEXT NOT NULL,
	session_updated_at INTEGER NOT NULL,
	state TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	lease_until INTEGER NOT NULL DEFAULT 0,
	detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS session_deletion_delivery ON session_deletions(state,lease_until);
CREATE INDEX IF NOT EXISTS session_deletion_by_session ON session_deletions(session_id,state);
`

const sessionDeletionGranted = `EXISTS(
	SELECT 1 FROM devices d JOIN device_session_deletes support ON support.device_id=d.id,json_each(d.projects) p
	WHERE d.id=s.device_id AND d.revoked=0 AND json_extract(p.value,'$.id')=s.project_id
	AND NOT EXISTS(SELECT 1 FROM json_each(d.projects) scope,json_each(scope.value,'$.blockedCodexThreads') t
		WHERE json_extract(scope.value,'$.id') IN (s.project_id,'` + protocol.AllAgentSessionsID + `') AND t.value=s.native_id)
)`

// Codex keeps the current turn in the App Server. Other adapters check the
// running process locally because their logs can end without a completion record.
const sessionDeletionIdle = `((s.status IN ('idle','ended') OR ` + observedAgent + ` IN ('claude-code','workbuddy','trae'))
	AND NOT EXISTS(SELECT 1 FROM observed_approvals a WHERE a.session_id=s.id AND a.expires_at>?1)
	AND NOT EXISTS(SELECT 1 FROM session_replies r
		WHERE r.session_id=s.id AND r.state IN ('queued','sending','received') AND r.expires_at>?1)
)`

const sessionDeletionInFlight = `EXISTS(SELECT 1 FROM session_deletions j
	WHERE j.session_id=s.id AND j.state IN ('queued','sending') AND (j.expires_at>?1 OR j.state='sending'))`

func readSessionDeletion(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id, requestID string, now int64) (protocol.SessionDeletionStatus, error) {
	var j protocol.SessionDeletionStatus
	var expires int64
	err := db.QueryRowContext(ctx, `SELECT id,state,detail,expires_at FROM session_deletions
		WHERE session_id=? AND (?='' OR id=?) ORDER BY rowid DESC LIMIT 1`, id, requestID, requestID).
		Scan(&j.ID, &j.State, &j.Detail, &expires)
	return deletionStatus(j, expires, now), err
}

func deletionStatus(j protocol.SessionDeletionStatus, expires, now int64) protocol.SessionDeletionStatus {
	if expires <= now {
		switch j.State {
		case "queued":
			j.State, j.Detail = "failed", "设备未接收删除请求，可以重新确认"
		case "sending":
			j.State, j.Detail = "unknown", "正在等待执行电脑重新连接并确认结果"
		}
	}
	return j
}

func (s *Server) sessionDeletion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		fail(w, http.StatusNotFound, "没有删除记录")
		return
	}
	job, err := readSessionDeletion(r.Context(), s.db, id, "", time.Now().UnixMilli())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "没有删除记录")
	case err != nil:
		internalError(w, err)
	default:
		write(w, http.StatusOK, job)
	}
}

func (s *Server) createSessionDeletion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var input struct {
		ID        string
		UpdatedAt int64
	}
	if !readRequest(w, r, &input) {
		return
	}
	if !validSessionID(id) || !protocol.ValidID(input.ID) || input.UpdatedAt <= 0 {
		fail(w, http.StatusBadRequest, "删除请求无效")
		return
	}
	ctx := r.Context()
	now := time.Now()
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	tx, finish, err := s.beginSQLiteWrite(ctx, "session_delete")
	if err != nil {
		internalError(w, err)
		return
	}
	defer finish()
	previous, err := readSessionDeletion(ctx, tx, id, input.ID, now.UnixMilli())
	if errors.Is(err, sql.ErrNoRows) {
		previous, err = readSessionDeletion(ctx, tx, id, "", now.UnixMilli())
	}
	if err == nil && (previous.ID == input.ID || previous.State != "failed") {
		write(w, http.StatusAccepted, previous)
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}

	job := protocol.SessionDeletionStatus{ID: input.ID, State: "queued"}
	var updatedAt int64
	var idle bool
	task, managed := strings.CutPrefix(id, "t-")
	if managed {
		checkout, checkoutErr := workflowCheckout(ctx, tx, task)
		if checkoutErr != nil {
			internalError(w, checkoutErr)
			return
		}
		if checkout != nil {
			fail(w, http.StatusConflict, "workflow_step_delete")
			return
		}
		err = tx.QueryRowContext(ctx, `SELECT updated_at,status IN ('completed','failed','stopped') FROM tasks WHERE id=?`, task).
			Scan(&updatedAt, &idle)
		job.State = "deleted"
	} else {
		var device, agent string
		var allowed bool
		err = tx.QueryRowContext(ctx, `SELECT s.device_id,`+observedAgent+`,s.updated_at,`+sessionDeletionGranted+`,`+sessionDeletionIdle+
			` FROM observed_sessions s WHERE s.id=?2`, now.UnixMilli(), id).Scan(&device, &agent, &updatedAt, &allowed, &idle)
		if err == nil && (!allowed || !slices.Contains([]string{protocol.AgentCodex, protocol.AgentClaudeCode, protocol.AgentWorkBuddy, protocol.AgentTrae}, agent)) {
			fail(w, http.StatusConflict, "当前 Worker 或 Agent 不支持删除这条会话")
			return
		}
		s.mu.Lock()
		online := s.online[device] != nil
		s.mu.Unlock()
		if err == nil && !online {
			fail(w, http.StatusConflict, "执行电脑离线，在线后可删除")
			return
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "会话不存在")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if updatedAt != input.UpdatedAt || !idle {
		fail(w, http.StatusConflict, "会话有新活动或正在执行，请刷新后重新确认")
		return
	}

	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO session_deletions(session_id,id,issuer_id,session_updated_at,state,expires_at)
		VALUES(?,?,?,?,?,?)`, id, job.ID, currentApp(r).ID, updatedAt, job.State, now.Add(2*time.Minute).UnixMilli())
	if err != nil {
		internalError(w, err)
		return
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		fail(w, http.StatusConflict, "删除请求 ID 已使用")
		return
	}
	if managed {
		if err := purgeSession(ctx, tx, id, task); err != nil {
			internalError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusAccepted, job)
}

func takeSessionDeletion(ctx context.Context, tx *sql.Tx, device string) (*protocol.SessionDeletion, error) {
	now := time.Now().UnixMilli()
	var job protocol.SessionDeletion
	var eligible bool
	err := tx.QueryRowContext(ctx, `SELECT j.id,s.native_id,s.project_id,`+observedAgent+`,j.expires_at,
		(j.session_updated_at=s.updated_at AND `+sessionDeletionGranted+` AND `+sessionDeletionIdle+` AND EXISTS(
			SELECT 1 FROM app_sessions a WHERE a.id=j.issuer_id AND (a.expires_at=0 OR a.expires_at>?1)))
		FROM session_deletions j JOIN observed_sessions s ON s.id=j.session_id
		WHERE s.device_id=?2 AND ((j.state='queued' AND j.expires_at>?1) OR (j.state='sending' AND j.lease_until<=?1))
		ORDER BY j.lease_until,j.expires_at,j.id LIMIT 1`, now, device).
		Scan(&job.ID, &job.ThreadID, &job.ProjectID, &job.Agent, &job.ExpiresAt, &eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !eligible {
		// An earlier offer may already have executed. Ask only for the prior result.
		job.ExpiresAt = 0
	}
	_, err = tx.ExecContext(ctx, "UPDATE session_deletions SET state='sending',lease_until=? WHERE id=?",
		now+int64(5*time.Second/time.Millisecond), job.ID)
	return &job, err
}

func acceptSessionDeletionResult(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	id := protocol.SessionID(device, "manual", e.NativeSessionID)
	state := "failed"
	if e.Success {
		state = "deleted"
	} else if e.ReplyState == "unknown" {
		state = "unknown"
	}
	result, err := tx.ExecContext(ctx, `UPDATE session_deletions SET state=?,detail=?,issuer_id=''
		WHERE id=? AND session_id=? AND state='sending' AND EXISTS(SELECT 1 FROM observed_sessions s
		WHERE s.id=session_deletions.session_id AND s.device_id=? AND `+observedAgent+`=?)`,
		state, e.Text, e.ControlID, id, device, e.Agent)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 || !e.Success {
		return err
	}
	return purgeSession(ctx, tx, id, "")
}

func sessionDeleted(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var deleted bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_deletions WHERE session_id=? AND state='deleted')", id).Scan(&deleted)
	return deleted, err
}

func purgeSession(ctx context.Context, tx *sql.Tx, id, task string) error {
	queries := []string{
		"DELETE FROM session_attachments WHERE session_id=?",
		"DELETE FROM app_push_queue WHERE json_extract(payload,'$.data.sessionId')=?",
	}
	for _, query := range queries {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	key := id
	if task != "" {
		key = task
		queries = []string{
			"DELETE FROM task_approvals WHERE task_id=?",
			"DELETE FROM task_controls WHERE task_id=?",
			"DELETE FROM task_events WHERE task_id=?",
			"DELETE FROM tasks WHERE id=?",
		}
	} else {
		queries = []string{
			"DELETE FROM session_reply_progress WHERE reply_id IN (SELECT id FROM session_replies WHERE session_id=?)",
			"DELETE FROM session_reply_steers WHERE reply_id IN (SELECT id FROM session_replies WHERE session_id=?)",
			"DELETE FROM session_reply_models WHERE reply_id IN (SELECT id FROM session_replies WHERE session_id=?)",
			"DELETE FROM session_replies WHERE session_id=?",
			"DELETE FROM session_actions WHERE session_id=?",
			"DELETE FROM desktop_decisions WHERE session_id=?",
			"DELETE FROM observed_approvals WHERE session_id=?",
			"DELETE FROM observed_session_titles WHERE session_id=?",
			"DELETE FROM observed_session_sources WHERE session_id=?",
			"DELETE FROM observed_events WHERE session_id=?",
			"DELETE FROM observed_sessions WHERE id=?",
		}
	}
	for _, query := range queries {
		if _, err := tx.ExecContext(ctx, query, key); err != nil {
			return err
		}
	}
	return nil
}
