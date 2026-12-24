package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const desktopApprovalSchema = claudeQuestionSchema + `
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
CREATE INDEX IF NOT EXISTS desktop_decision_delivery ON desktop_decisions(expires_at,session_id)
	WHERE state='queued';
`

func (s *Server) createDesktopDecision(w http.ResponseWriter, r *http.Request) {
	sessionID, approvalID := r.PathValue("id"), r.PathValue("approval")
	var input struct {
		Decision, Answer    string
		Answers             []string
		ClaudeHandoffTurnID string `json:"claudeHandoffTurnId"`
	}
	if !readRequest(w, r, &input) {
		return
	}
	claude := input.Decision == "claude_answer"
	answering := input.Decision == "answer" || claude
	valid := input.Answers == nil && input.ClaudeHandoffTurnID == ""
	switch input.Decision {
	case "accept", "decline":
		valid = valid && input.Answer == ""
	case "answer":
		valid = valid && protocol.ValidQuestionAnswers([]string{input.Answer})
		input.Decision = "answer:" + strings.TrimSpace(input.Answer)
	case "claude_answer":
		valid = input.Answer == "" && protocol.ValidQuestionAnswers(input.Answers) &&
			(input.ClaudeHandoffTurnID == "" || protocol.ValidID(input.ClaudeHandoffTurnID))
	default:
		valid = false
	}
	if !validSessionID(sessionID) || !protocol.ValidID(approvalID) || !valid {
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
	// A revoked member's unsent decision must not block a new decision.
	if _, err := tx.ExecContext(ctx, `DELETE FROM desktop_decisions AS q WHERE q.session_id=? AND q.approval_id=? AND `+revokedDecision(), sessionID, approvalID); err != nil {
		internalError(w, err)
		return
	}
	var res sql.Result
	if answering {
		if !claude {
			var queued bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_replies WHERE id=? AND session_id=? AND state IN ('queued','sending','received') AND expires_at>?)`, codexFollowupPrefix+approvalID, sessionID, now).Scan(&queued); err != nil {
				internalError(w, err)
				return
			}
			if queued {
				fail(w, http.StatusConflict, "上一条回复正在等待接收")
				return
			}
		}
		// A question can never authorize a command. Only an explicit retry of a
		// failed delivery can replace a previously submitted answer.
		tool := protocol.CodexQuestionTool
		if claude {
			target, err := currentClaudeAnswer(ctx, tx, sessionID, approvalID, input.Answers)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				internalError(w, err)
				return
			}
			if err != nil || target.handoffTurnID() != input.ClaudeHandoffTurnID {
				fail(w, http.StatusConflict, "审批已处理、已过期或无法提交该决定")
				return
			}
			raw, err := json.Marshal(target)
			if err != nil {
				internalError(w, err)
				return
			}
			input.Decision = string(raw)
			tool = protocol.ClaudeQuestionTool
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO desktop_decisions(session_id,approval_id,issuer_id,decision,state,expires_at)
            SELECT a.session_id,a.id,?,?,'queued',MIN(a.expires_at,?) FROM observed_approvals a
            JOIN observed_sessions s ON s.id=a.session_id JOIN devices d ON d.id=s.device_id
            WHERE a.session_id=? AND a.id=? AND a.expires_at>? AND d.revoked=0 AND a.tool=?
            AND (? OR (a.turn_id<>'' AND `+codexReplyGranted+`))
            ON CONFLICT(session_id,approval_id) DO UPDATE SET issuer_id=excluded.issuer_id,decision=excluded.decision,state='queued',expires_at=excluded.expires_at
            WHERE desktop_decisions.state='failed' OR (desktop_decisions.state IN ('queued','sending') AND desktop_decisions.expires_at<=?)`,
			issuer, input.Decision, now+(90*time.Second).Milliseconds(), sessionID, approvalID, now, tool, claude, now)
	} else {
		res, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO desktop_decisions(session_id,approval_id,issuer_id,decision,state,expires_at)
		SELECT a.session_id,a.id,?,?,'queued',a.expires_at FROM observed_approvals a
		JOIN desktop_approval_options o ON o.session_id=a.session_id AND o.approval_id=a.id
		JOIN observed_sessions s ON s.id=a.session_id JOIN devices d ON d.id=s.device_id
		WHERE a.session_id=? AND a.id=? AND a.expires_at>? AND d.revoked=0 AND (o.can_approve=1 OR ?='decline')`,
			issuer, input.Decision, sessionID, approvalID, now, input.Decision)
	}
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
	s.overview.approvals.Add(1)
	write(w, http.StatusAccepted, map[string]bool{"queued": true})
}

func revokedDecision() string {
	return `q.state='queued' AND q.issuer_id LIKE 'member:%' AND EXISTS (
		SELECT 1 FROM observed_sessions s WHERE s.id=q.session_id AND NOT ` + activeMemberIssuer("q.issuer_id") + `)`
}

func takeDesktopDecision(ctx context.Context, tx *sql.Tx, device string) (*protocol.DesktopDecision, error) {
	now := time.Now().UnixMilli()
	var decision protocol.DesktopDecision
	var sessionID, tool string
	err := tx.QueryRowContext(ctx, `SELECT q.session_id,q.approval_id,s.native_id,s.project_id,q.decision,q.expires_at,a.tool,a.turn_id
		FROM desktop_decisions q JOIN observed_sessions s ON s.id=q.session_id
		JOIN observed_approvals a ON a.session_id=q.session_id AND a.id=q.approval_id
		LEFT JOIN app_sessions issuer ON issuer.id=q.issuer_id
		WHERE s.device_id=? AND q.state='queued' AND q.expires_at>? AND a.expires_at>?
		AND `+activeLocalIssuer("q.issuer_id", "issuer")+` ORDER BY q.expires_at LIMIT 1`, device, now, now, now).
		Scan(&sessionID, &decision.ApprovalID, &decision.ThreadID, &decision.ProjectID, &decision.Decision, &decision.ExpiresAt, &tool, &decision.TurnID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch tool {
	case protocol.ClaudeQuestionTool:
		if err := prepareClaudeDecision(ctx, tx, sessionID, &decision); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			// Never carry a stale answer into a new turn or a different delivery mode.
			_, err = tx.ExecContext(ctx, "UPDATE desktop_decisions SET state='failed' WHERE session_id=? AND approval_id=?", sessionID, decision.ApprovalID)
			return nil, err
		}
	case protocol.CodexQuestionTool:
		answer, ok := strings.CutPrefix(decision.Decision, "answer:")
		if !ok || !protocol.ValidQuestionAnswers([]string{answer}) || !protocol.ValidID(decision.TurnID) {
			return nil, errors.New("invalid question decision")
		}
		decision.Decision, decision.Answer = "answer", answer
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
	claude := e.Tool == protocol.ClaudeQuestionTool
	if claude && (e.Agent != protocol.AgentClaudeCode || !protocol.ValidID(e.TurnID)) {
		return nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE desktop_decisions SET state=? WHERE session_id=? AND approval_id=? AND state='sending'
		AND CASE WHEN json_valid(decision) THEN ? AND json_extract(decision,'$.turnId')=? AND json_extract(decision,'$.projectId')=? ELSE NOT ? END`,
		state, sessionID, e.ApprovalID, claude, e.TurnID, e.ProjectID, claude)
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
	if e.Tool == protocol.CodexQuestionTool && e.Success {
		e.Kind = "local_approval_resolved"
	}
	// A Claude handoff can produce a native cancelled tool_result before
	// the resumed session confirms the reply. Preserve the independent receipt.
	return appendSessionReplyEvent(ctx, tx, sessionID, e)
}
