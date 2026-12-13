package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"agenttether/internal/protocol"
)

type replyStatusReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const waitingClaudeDetail = "已保存，等待本机 Claude Code 终端退出"

func readReplyStatus(ctx context.Context, db replyStatusReader, session, reply, issuer string) (protocol.SessionReplyStatus, error) {
	var item protocol.SessionReplyStatus
	var waiting, available, allowed bool
	err := db.QueryRowContext(ctx, `SELECT r.id,r.state,r.expires_at,COALESCE(p.detail,''),COALESCE(p.revision,0),
		COALESCE(p.worker_received_at,0),COALESCE(p.agent_received_at,0),COALESCE(p.finished_at,0),
		h.reply_id IS NOT NULL,COALESCE(h.available,0),COALESCE(h.allowed,0)
		FROM session_replies r LEFT JOIN session_reply_progress p ON p.reply_id=r.id
		LEFT JOIN claude_reply_handoffs h ON h.reply_id=r.id
		WHERE r.id=? AND r.session_id=? AND r.issuer_id=?`, reply, session, issuer).
		Scan(&item.ID, &item.State, &item.ExpiresAt, &item.Detail, &item.Revision, &item.WorkerReceivedAt, &item.AgentReceivedAt, &item.FinishedAt,
			&waiting, &available, &allowed)
	if err != nil {
		return item, err
	}
	if item.ExpiresAt <= time.Now().UnixMilli() {
		switch item.State {
		case "queued":
			item.State, item.Detail = "expired", "排队期限已过"
		case "sending", "received":
			item.State, item.Detail = "unknown", "送达待确认，请核对原会话"
		}
	} else if item.State == "queued" || item.State == "sending" || item.State == "received" {
		if protocol.IsCodexReplyWaitDetail(item.Detail) {
			item.State = protocol.ReplyWaitingTerminal
		} else if waiting {
			item.State, item.Detail, item.CanHandoff = protocol.ReplyWaitingTerminal, waitingClaudeDetail, available && !allowed
			if allowed {
				item.Detail = "已同意接续，终端空闲后会发送"
			}
		}
	}
	return item, err
}

func (s *Server) sessionReplyStatus(w http.ResponseWriter, r *http.Request) {
	session, reply := r.PathValue("id"), r.PathValue("reply")
	if !validSessionID(session) || !protocol.ValidID(reply) {
		fail(w, http.StatusNotFound, "找不到发送记录")
		return
	}
	status, err := readReplyStatus(r.Context(), s.db, session, reply, currentApp(r).ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "找不到发送记录")
	case err != nil:
		internalError(w, err)
	default:
		write(w, http.StatusOK, status)
	}
}

func (s *Server) cancelSessionReply(w http.ResponseWriter, r *http.Request) {
	session, reply := r.PathValue("id"), r.PathValue("reply")
	if !validSessionID(session) || !protocol.ValidID(reply) {
		fail(w, http.StatusNotFound, "找不到发送记录")
		return
	}
	ctx := r.Context()
	issuer := currentApp(r).ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	status, err := readReplyStatus(ctx, tx, session, reply, issuer)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "找不到发送记录")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if status.State == "cancelled" {
		write(w, http.StatusOK, status)
		return
	}
	if status.State != "queued" && status.State != protocol.ReplyWaitingTerminal {
		fail(w, http.StatusConflict, "消息状态已变化，无法取消排队")
		return
	}
	now := time.Now().UnixMilli()
	if status.ExpiresAt <= now {
		fail(w, http.StatusConflict, "消息已过期")
		return
	}
	updated, err := tx.ExecContext(ctx, "UPDATE session_replies SET state='cancelled' WHERE id=? AND state='queued'", reply)
	if err != nil {
		internalError(w, err)
		return
	}
	count, err := updated.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if count != 1 {
		fail(w, http.StatusConflict, "消息正在检查送达状态，请稍后再取消")
		return
	}
	const detail = "已取消，消息未送出"
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_reply_progress(reply_id,detail,revision,finished_at) VALUES(?,?,1,?)
		ON CONFLICT(reply_id) DO UPDATE SET detail=excluded.detail,revision=revision+1,finished_at=excluded.finished_at`, reply, detail, now); err != nil {
		internalError(w, err)
		return
	}
	if err := appendSessionReplyEvent(ctx, tx, session, protocol.Event{
		Kind: "reply_result", ControlID: reply, ReplyState: "cancelled", Text: detail, CreatedAt: now,
	}); err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	status.State, status.Detail, status.FinishedAt = "cancelled", detail, now
	status.CanHandoff = false
	status.Revision++
	write(w, http.StatusOK, status)
}

func acceptSessionReplyResult(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	return acceptSessionReplyResultMode(ctx, tx, device, e, false)
}

func acceptSessionReplyResultMode(ctx context.Context, tx *sql.Tx, device string, e protocol.Event, paired bool) error {
	session := protocol.SessionID(device, "manual", e.NativeSessionID)
	var state, turn, progressDetail string
	var workerAt, agentAt, finishedAt int64
	err := tx.QueryRowContext(ctx, `SELECT r.state,COALESCE(p.turn_id,''),COALESCE(p.worker_received_at,0),
		COALESCE(p.agent_received_at,0),COALESCE(p.finished_at,0),COALESCE(p.detail,'')
		FROM session_replies r LEFT JOIN session_reply_progress p ON p.reply_id=r.id
		WHERE r.id=? AND r.session_id=? AND r.project_id=?`, e.ControlID, session, e.ProjectID).
		Scan(&state, &turn, &workerAt, &agentAt, &finishedAt, &progressDetail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	pendingReceipt := state == "sending" || state == "received" || state == "unknown" || (paired && state == "queued")
	next := state
	previousTurn := turn
	previousReceipt := workerAt
	waitingWriter := protocol.IsCodexReplyWaitDetail(progressDetail)
	switch e.Kind {
	case "reply_received":
		if pendingReceipt && (workerAt == 0 || (waitingWriter && e.CreatedAt > workerAt)) {
			next, workerAt = "received", e.CreatedAt
			if paired && state == "unknown" {
				var pending bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_replies WHERE session_id=? AND id<>? AND state IN ('queued','sending','received'))", session, e.ControlID).Scan(&pending); err != nil {
					return err
				}
				if pending {
					next = state
				}
			}
		}
	case "reply_unknown":
		if pendingReceipt {
			next = "unknown"
		}
	case "reply_result":
		if e.ReplyState == protocol.ReplyWaitingTerminal {
			if e.IsCodexWriterWait() && (state == "sending" || state == "received") && agentAt == 0 && finishedAt == 0 &&
				workerAt > 0 && e.CreatedAt >= workerAt {
				return deferCodexReply(ctx, tx, session, e, progressDetail)
			}
			if !e.Success && pendingReceipt && agentAt == 0 && e.Agent == protocol.AgentClaudeCode {
				if paired && state == "unknown" {
					return nil
				}
				return deferClaudeReply(ctx, tx, session, e)
			}
			return nil
		}
		if e.Success {
			if pendingReceipt || state == "failed" {
				next, agentAt, finishedAt = "accepted", e.CreatedAt, 0
			}
			if next == "accepted" && turn == "" && protocol.ValidID(e.TurnID) {
				turn = e.TurnID
			}
		} else if pendingReceipt {
			next, finishedAt = "failed", e.CreatedAt
			if e.ReplyState == "expired" {
				next = "expired"
			}
		}
	case "reply_finished":
		if state == "accepted" {
			next, finishedAt = "interrupted", e.CreatedAt
			if e.Success {
				next = "completed"
			}
		}
	}
	if next == state && turn == previousTurn && workerAt == previousReceipt {
		return nil
	}
	detail := ""
	if next == "failed" || next == "interrupted" || next == "unknown" || next == "expired" {
		detail = e.Text
	} else if next == "received" && waitingWriter {
		detail = progressDetail
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_replies SET state=? WHERE id=?", next, e.ControlID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_reply_progress(reply_id,turn_id,detail,worker_received_at,agent_received_at,finished_at,revision)
		VALUES(?,?,?,?,?,?,1) ON CONFLICT(reply_id) DO UPDATE SET turn_id=excluded.turn_id,detail=excluded.detail,revision=revision+1,
		worker_received_at=excluded.worker_received_at,agent_received_at=excluded.agent_received_at,finished_at=excluded.finished_at`,
		e.ControlID, turn, detail, workerAt, agentAt, finishedAt); err != nil {
		return err
	}
	if state != next && !(waitingWriter && e.Kind == "reply_received") {
		e.ReplyState = next
		if err := appendSessionReplyEvent(ctx, tx, session, e); err != nil {
			return err
		}
	}
	if next == "accepted" && turn != "" {
		// Transcript projection can reach the Hub ahead of the adapter receipt.
		var terminalKind string
		var at int64
		err := tx.QueryRowContext(ctx, `SELECT json_extract(body,'$.kind'),`+observedEventTime+` FROM observed_events
			WHERE session_id=? AND json_extract(body,'$.turnId')=? AND json_extract(body,'$.kind') IN ('turn_completed','interrupted')
			ORDER BY seq DESC LIMIT 1`, session, turn).Scan(&terminalKind, &at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			return finishObservedReply(ctx, tx, device, e.NativeSessionID, e.ProjectID, e.ControlID, turn, terminalKind, at)
		}
	}
	return nil
}

func deferCodexReply(ctx context.Context, tx *sql.Tx, session string, event protocol.Event, previousDetail string) error {
	updated, err := tx.ExecContext(ctx, `UPDATE session_replies SET state='queued' WHERE id=?1 AND session_id=?2
		AND EXISTS(SELECT 1 FROM session_reply_progress WHERE reply_id=?1 AND inbox_required=1)
		AND NOT EXISTS(SELECT 1 FROM session_reply_steers WHERE reply_id=?1)
		AND EXISTS(SELECT 1 FROM observed_sessions s WHERE s.id=?2 AND `+observedAgent+`='codex')`, event.ControlID, session)
	if err != nil {
		return err
	}
	count, err := updated.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	if !protocol.IsCodexReplyWaitDetail(event.Text) {
		event.Text = protocol.ReplyWaitingCodexDetail
	}
	if _, err := tx.ExecContext(ctx, `UPDATE session_reply_progress SET lease_until=?,detail=?,revision=revision+1 WHERE reply_id=?`,
		time.Now().Add(30*time.Second).UnixMilli(), event.Text, event.ControlID); err != nil {
		return err
	}
	if previousDetail == event.Text {
		return nil
	}
	return appendSessionReplyEvent(ctx, tx, session, event)
}

func deferClaudeReply(ctx context.Context, tx *sql.Tx, session string, event protocol.Event) error {
	var wasWaiting, claude bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM claude_reply_handoffs WHERE reply_id=?),
		`+observedAgent+`='claude-code' FROM observed_sessions s WHERE s.id=?`, event.ControlID, session).Scan(&wasWaiting, &claude)
	if err != nil || !claude {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO claude_reply_handoffs(reply_id,available) VALUES(?,?)
		ON CONFLICT(reply_id) DO UPDATE SET available=excluded.available`, event.ControlID, event.CanHandoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_replies SET state='queued' WHERE id=?", event.ControlID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_reply_progress SET lease_until=?,revision=revision+1 WHERE reply_id=?",
		time.Now().Add(12*time.Second).UnixMilli(), event.ControlID); err != nil {
		return err
	}
	if wasWaiting {
		return nil
	}
	event.Text = waitingClaudeDetail
	return appendSessionReplyEvent(ctx, tx, session, event)
}

func (s *Server) handoffClaudeReply(w http.ResponseWriter, r *http.Request) {
	session, id := r.PathValue("id"), r.PathValue("reply")
	if !validSessionID(session) || !protocol.ValidID(id) {
		fail(w, http.StatusNotFound, "找不到发送记录")
		return
	}
	ctx, issuer := r.Context(), currentApp(r).ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	status, err := readReplyStatus(ctx, tx, session, id, issuer)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "找不到发送记录")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	var allowed, granted bool
	err = tx.QueryRowContext(ctx, `SELECT h.allowed,`+sessionReplyGranted+` AND r.project_id=s.project_id
		FROM claude_reply_handoffs h JOIN session_replies r ON r.id=h.reply_id
		JOIN observed_sessions s ON s.id=r.session_id WHERE r.id=?`, id).Scan(&allowed, &granted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!granted || (!allowed && !status.CanHandoff))) {
		fail(w, http.StatusConflict, "这条消息目前无法接续发送")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if !allowed {
		if _, err := tx.ExecContext(ctx, "UPDATE claude_reply_handoffs SET allowed=1 WHERE reply_id=?", id); err != nil {
			internalError(w, err)
			return
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session_reply_progress SET revision=revision+1,
			lease_until=CASE WHEN EXISTS(SELECT 1 FROM session_replies WHERE id=?1 AND state='queued') THEN 0 ELSE lease_until END
			WHERE reply_id=?1`, id); err != nil {
			internalError(w, err)
			return
		}
		status, err = readReplyStatus(ctx, tx, session, id, issuer)
		if err != nil {
			internalError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, status)
}

func finishObservedReply(ctx context.Context, tx *sql.Tx, device, thread, project, id, turn, kind string, at int64) error {
	e := protocol.Event{Kind: "reply_finished", ControlID: id, NativeSessionID: thread, ProjectID: project,
		TurnID: turn, CreatedAt: at, Success: kind == "turn_completed"}
	if !e.Success {
		e.Text = "原会话回合已中断"
	}
	return acceptSessionReplyResult(ctx, tx, device, e)
}

func finishRepliesForObservedTurn(ctx context.Context, tx *sql.Tx, device, session string, e protocol.Event) error {
	rows, err := tx.QueryContext(ctx, `SELECT r.id,r.project_id FROM session_replies r JOIN session_reply_progress p ON p.reply_id=r.id
		WHERE r.session_id=? AND p.turn_id=? AND r.state='accepted'`, session, e.TurnID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type target struct{ id, project string }
	var replies []target
	for rows.Next() {
		var item target
		if err := rows.Scan(&item.id, &item.project); err != nil {
			return err
		}
		replies = append(replies, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, reply := range replies {
		if err := finishObservedReply(ctx, tx, device, e.NativeSessionID, reply.project, reply.id, e.TurnID, e.Kind, e.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}
