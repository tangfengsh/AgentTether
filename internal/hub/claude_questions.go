package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

// A transcript proves that Claude asked a question, but only the Worker
// connected to this Hub can say whether it can deliver an answer right now.
const claudeQuestionSchema = `
CREATE TABLE IF NOT EXISTS claude_question_targets (
	device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	session_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	approval_id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	handoff INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY(device_id,session_id,approval_id)
);
`

func storeClaudeQuestionTargets(ctx context.Context, tx *sql.Tx, device string, targets []protocol.ClaudeQuestionTarget) (bool, error) {
	if len(targets) > 256 {
		return false, errors.New("too many Claude question targets")
	}
	pending := make(map[[2]string]protocol.ClaudeQuestionTarget, len(targets))
	for _, target := range targets {
		if !protocol.ValidID(target.ThreadID) || !strings.HasPrefix(target.ThreadID, "agent-") ||
			!protocol.ValidID(target.ApprovalID) || !protocol.ValidID(target.TurnID) || !protocol.ValidObservationScope(target.ProjectID) {
			return false, errors.New("invalid Claude question target")
		}
		key := [2]string{protocol.SessionID(device, "manual", target.ThreadID), target.ApprovalID}
		if _, ok := pending[key]; ok {
			return false, errors.New("duplicate Claude question target")
		}
		pending[key] = target
	}
	// Renew unchanged leases without waking every client on each heartbeat.
	now := time.Now()
	expires := now.Add(18 * time.Second).UnixMilli()
	if len(pending) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT session_id,approval_id,project_id,turn_id,handoff,expires_at
			FROM claude_question_targets WHERE device_id=?`, device)
		if err != nil {
			return false, err
		}
		matches := 0
		for rows.Next() {
			var key [2]string
			var project, turn string
			var handoff bool
			var expires int64
			if err := rows.Scan(&key[0], &key[1], &project, &turn, &handoff, &expires); err != nil {
				rows.Close()
				return false, err
			}
			t, ok := pending[key]
			if !ok || project != t.ProjectID || turn != t.TurnID || handoff != t.Handoff || expires <= now.UnixMilli() {
				matches = -1
				break
			}
			matches++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return false, err
		}
		if matches == len(pending) {
			_, err := tx.ExecContext(ctx, "UPDATE claude_question_targets SET expires_at=? WHERE device_id=? AND expires_at<=?",
				expires, device, now.Add(14*time.Second).UnixMilli())
			return false, err
		}
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM claude_question_targets WHERE device_id=?", device)
	if err != nil {
		return false, err
	}
	previous, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	for key, target := range pending {
		_, err = tx.ExecContext(ctx, `INSERT INTO claude_question_targets(device_id,session_id,project_id,approval_id,turn_id,handoff,expires_at)
			VALUES(?,?,?,?,?,?,?)`, device, key[0], target.ProjectID,
			target.ApprovalID, target.TurnID, target.Handoff, expires)
		if err != nil {
			return false, err
		}
	}
	return previous != 0 || len(targets) != 0, nil
}

const observedQuestions = `COALESCE((SELECT json_extract(e.body,'$.questions') FROM observed_events e
	WHERE e.session_id=a.session_id AND json_extract(e.body,'$.kind')='approval' AND json_extract(e.body,'$.approvalId')=a.id
	AND json_extract(e.body,'$.tool')=a.tool ORDER BY e.seq DESC LIMIT 1),'[]')`

// Use the same eligibility check when listing, queueing, and delivering.
// A handoff stops a specific live turn, so it must have exclusive access to
// the reply channel. A direct answer leaves the current turn running.
const claudeQuestionJoin = ` LEFT JOIN claude_question_targets c
	ON a.tool='` + protocol.ClaudeQuestionTool + `' AND c.device_id=s.device_id AND c.session_id=s.id
	AND c.project_id=s.project_id AND c.approval_id=a.id AND (a.turn_id='' OR a.turn_id=c.turn_id)
	AND c.expires_at>CAST(unixepoch('subsec')*1000 AS INTEGER)
	AND s.status='running' AND ` + observedAgent + `='claude-code' AND ` + sessionReplyGranted + ` AND ` + unblockedReplyThread + `
	AND (c.handoff=0 OR (c.turn_id=` + claudeActiveTurn + ` AND NOT EXISTS (
		SELECT 1 FROM session_replies r WHERE r.session_id=s.id AND r.state IN ('queued','sending','received')
	)))`

// JSON distinguishes Claude answers from existing 'answer:...', 'accept'
// and 'decline' decisions without changing the replicated table.
type claudeAnswer struct {
	ProjectID string   `json:"projectId"`
	TurnID    string   `json:"turnId"`
	Handoff   bool     `json:"handoff"`
	Answers   []string `json:"answers"`
}

func (a claudeAnswer) handoffTurnID() string {
	if a.Handoff {
		return a.TurnID
	}
	return ""
}

func currentClaudeAnswer(ctx context.Context, tx *sql.Tx, session, approval string, answers []string) (claudeAnswer, error) {
	var target claudeAnswer
	var count int
	err := tx.QueryRowContext(ctx, `SELECT c.project_id,c.turn_id,c.handoff,json_array_length(`+observedQuestions+`)
		FROM observed_approvals a JOIN observed_sessions s ON s.id=a.session_id JOIN devices d ON d.id=s.device_id`+claudeQuestionJoin+`
		WHERE a.session_id=? AND a.id=? AND a.expires_at>? AND c.approval_id IS NOT NULL`,
		session, approval, time.Now().UnixMilli()).Scan(&target.ProjectID, &target.TurnID, &target.Handoff, &count)
	if err != nil {
		return target, err
	}
	if !protocol.ValidQuestionAnswers(answers) || len(answers) != count {
		return target, sql.ErrNoRows
	}
	target.Answers = answers
	return target, nil
}

func prepareClaudeDecision(ctx context.Context, tx *sql.Tx, session string, d *protocol.DesktopDecision) error {
	var saved claudeAnswer
	if json.Unmarshal([]byte(d.Decision), &saved) != nil {
		return sql.ErrNoRows
	}
	current, err := currentClaudeAnswer(ctx, tx, session, d.ApprovalID, saved.Answers)
	if err != nil {
		return err
	}
	if saved.ProjectID != current.ProjectID || saved.TurnID != current.TurnID || saved.Handoff != current.Handoff {
		return sql.ErrNoRows
	}
	d.Decision, d.TurnID, d.ClaudeHandoff, d.Answers = "claude_answer", saved.TurnID, saved.Handoff, saved.Answers
	return nil
}
