package hub

import (
	"context"
	"database/sql"
	"time"

	"agenttether/internal/protocol"
)

// An explicitly requested follow-up is an ordinary queued message, never an
// approval or a steer. Its deterministic ID deduplicates taps across clients.
const codexFollowupPrefix = "qnext-"

func failedCodexQuestion(ctx context.Context, tx *sql.Tx, session, approval string, now int64) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM observed_approvals a JOIN desktop_decisions d
 ON d.session_id=a.session_id AND d.approval_id=a.id
 WHERE a.session_id=? AND a.id=? AND a.tool=? AND a.turn_id<>'' AND a.expires_at>? AND d.state='failed'
 AND (SELECT json_extract(body,'$.text') FROM
    (SELECT seq,body FROM observed_events WHERE session_id=? ORDER BY seq DESC LIMIT 128)
    WHERE json_extract(body,'$.kind')='desktop_approval_result' AND json_extract(body,'$.approvalId')=a.id
    ORDER BY seq DESC LIMIT 1)=?)`,
		session, approval, protocol.CodexQuestionTool, now, session, "当前 Codex 服务未连接提问的原回合，回答尚未发送").Scan(&ok)
	return ok, err
}

// The native user may have answered while the Worker was still busy.
func cancelCodexFollowup(ctx context.Context, tx *sql.Tx, session, approval string) error {
	id := codexFollowupPrefix + approval
	result, err := tx.ExecContext(ctx, `UPDATE session_replies SET state='cancelled' WHERE id=? AND session_id=? AND state='queued'`, id, session)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	now := time.Now().UnixMilli()
	const detail = "原问题已处理，已取消下一回合的回复"
	if _, err := tx.ExecContext(ctx, `UPDATE session_reply_progress SET detail=?,revision=revision+1,finished_at=? WHERE reply_id=?`, detail, now, id); err != nil {
		return err
	}
	return appendSessionReplyEvent(ctx, tx, session, protocol.Event{Kind: "reply_result", ControlID: id, ReplyState: "cancelled", Text: detail, CreatedAt: now})
}
