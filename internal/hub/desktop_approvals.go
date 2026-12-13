package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"agenttether/internal/protocol"
)

const desktopApprovalSchema = `
CREATE TABLE IF NOT EXISTS desktop_approval_options (
	session_id TEXT NOT NULL,
	approval_id TEXT NOT NULL,
	can_approve INTEGER NOT NULL,
	PRIMARY KEY(session_id,approval_id),
	FOREIGN KEY(session_id,approval_id) REFERENCES observed_approvals(session_id,id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS desktop_decisions (
	session_id TEXT NOT NULL,
	approval_id TEXT NOT NULL,
	issuer_id TEXT NOT NULL,
	decision TEXT NOT NULL,
	state TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY(session_id,approval_id)
);
`

func (s *Server) createDesktopDecision(w http.ResponseWriter, r *http.Request) {
	sessionID, approvalID := r.PathValue("id"), r.PathValue("approval")
	var input struct{ Decision string }
	if !readRequest(w, r, &input) {
		return
	}
	if !validSessionID(sessionID) || !protocol.ValidID(approvalID) || (input.Decision != "accept" && input.Decision != "decline") {
		fail(w, http.StatusBadRequest, "无效的审批决定")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	issuer := currentApp(r).ID
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO desktop_decisions(session_id,approval_id,issuer_id,decision,state,expires_at)
		SELECT a.session_id,a.id,?,?,'queued',a.expires_at FROM observed_approvals a
		JOIN desktop_approval_options o ON o.session_id=a.session_id AND o.approval_id=a.id
		JOIN observed_sessions s ON s.id=a.session_id JOIN devices d ON d.id=s.device_id
		WHERE a.session_id=? AND a.id=? AND a.expires_at>? AND d.revoked=0 AND (o.can_approve=1 OR ?='decline')`,
		issuer, input.Decision, sessionID, approvalID, now, input.Decision)
	if err != nil {
		internalError(w, err)
		return
	}
	count, err := res.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if count == 0 {
		var previous string
		err = tx.QueryRowContext(ctx, `SELECT decision FROM desktop_decisions WHERE session_id=? AND approval_id=? AND issuer_id=? AND expires_at>?`,
			sessionID, approvalID, issuer, now).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			internalError(w, err)
			return
		}
		if previous != input.Decision {
			fail(w, http.StatusConflict, "审批已处理、已过期或无法提交该决定")
			return
		}
	}
	if err = tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusAccepted, map[string]bool{"queued": true})
}

func takeDesktopDecision(ctx context.Context, tx *sql.Tx, device string) (*protocol.DesktopDecision, error) {
	now := time.Now().UnixMilli()
	var decision protocol.DesktopDecision
	var sessionID string
	err := tx.QueryRowContext(ctx, `SELECT q.session_id,q.approval_id,s.native_id,s.project_id,q.decision,q.expires_at
		FROM desktop_decisions q JOIN observed_sessions s ON s.id=q.session_id
		JOIN observed_approvals a ON a.session_id=q.session_id AND a.id=q.approval_id
		JOIN app_sessions issuer ON issuer.id=q.issuer_id
		WHERE s.device_id=? AND q.state='queued' AND q.expires_at>? AND a.expires_at>?
		AND (issuer.expires_at=0 OR issuer.expires_at>?) ORDER BY q.expires_at LIMIT 1`, device, now, now, now).
		Scan(&sessionID, &decision.ApprovalID, &decision.ThreadID, &decision.ProjectID, &decision.Decision, &decision.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE desktop_decisions SET state='sending' WHERE session_id=? AND approval_id=?`, sessionID, decision.ApprovalID)
	return &decision, err
}

func acceptDesktopDecision(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	sessionID := protocol.SessionID(device, "manual", e.NativeSessionID)
	state := "failed"
	if e.Success {
		state = "resolved"
	}
	result, err := tx.ExecContext(ctx, `UPDATE desktop_decisions SET state=? WHERE session_id=? AND approval_id=? AND state='sending'`, state, sessionID, e.ApprovalID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	if e.Success {
		if _, err = tx.ExecContext(ctx, `DELETE FROM observed_approvals WHERE session_id=? AND id=?`, sessionID, e.ApprovalID); err != nil {
			return err
		}
	}
	return appendSessionReplyEvent(ctx, tx, sessionID, e)
}
