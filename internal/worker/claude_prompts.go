package worker

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

func claudeReplyAllowed(cfg Config, projectID, threadID string) bool {
	project, ok := cfg.workspace(projectID)
	return cfg.ObserveSince != 0 && cfg.ObserveAllAgentSessions && (ok || projectID == protocol.AllAgentSessionsID) &&
		strings.HasPrefix(threadID, "agent-") && protocol.ValidID(threadID) && !slices.Contains(project.BlockedCodexThreads, threadID)
}

// A PermissionRequest hook runs in a separate process. Keep its one-use
// rendezvous in the same private database as the transcript cursor. A crash
// must stop advertising the prompt even if the process never cleans up.
const claudePromptLease = 8 * time.Second

func (b *outbox) claudeQuestionTargets(ctx context.Context, cfg Config, handoffs []protocol.ClaudeQuestionTarget) ([]protocol.ClaudeQuestionTarget, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT thread_id,project_id,approval_id,turn_id
		FROM claude_question_prompts WHERE owner=? AND expires_at>? AND delivered=0 LIMIT 256`, replyOwner(cfg), time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := []protocol.ClaudeQuestionTarget{}
	direct := make(map[string]bool)
	for rows.Next() {
		var t protocol.ClaudeQuestionTarget
		if err := rows.Scan(&t.ThreadID, &t.ProjectID, &t.ApprovalID, &t.TurnID); err != nil {
			return nil, err
		}
		direct[t.ThreadID] = true
		targets = append(targets, t)
	}
	// Never offer to interrupt an interactive session that can answer in place.
	for _, t := range handoffs {
		if !direct[t.ThreadID] && len(targets) < 256 {
			targets = append(targets, t)
		}
	}
	return targets, rows.Err()
}

var errClaudeQuestionChanged = errors.New("Claude Code 已不再等待这个问题的回答，请刷新")

func (b *outbox) waitClaudeAnswer(ctx context.Context, cfg Config, target protocol.ClaudeQuestionTarget, input json.RawMessage, deliver func(json.RawMessage) error) error {
	now := time.Now()
	if _, err := b.db.ExecContext(ctx, "DELETE FROM claude_question_prompts WHERE expires_at<=?", now.UnixMilli()); err != nil {
		return err
	}
	_, err := b.db.ExecContext(ctx, `INSERT INTO claude_question_prompts(owner,thread_id,project_id,approval_id,turn_id,expires_at)
		VALUES(?,?,?,?,?,?)`, replyOwner(cfg), target.ThreadID, target.ProjectID, target.ApprovalID, target.TurnID, now.Add(claudePromptLease).UnixMilli())
	if err != nil {
		return err
	}
	defer b.db.Exec("DELETE FROM claude_question_prompts WHERE turn_id=? AND delivered=0", target.TurnID)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	refreshed := now
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now = <-ticker.C:
		}
		if now.Sub(refreshed) >= claudePromptLease/3 {
			if _, err := b.db.ExecContext(ctx, "UPDATE claude_question_prompts SET expires_at=? WHERE turn_id=? AND expires_at>?",
				now.Add(claudePromptLease).UnixMilli(), target.TurnID, now.UnixMilli()); err != nil {
				return err
			}
			refreshed = now
		}
		var raw string
		if err := b.db.QueryRowContext(ctx, "SELECT answers FROM claude_question_prompts WHERE turn_id=? AND expires_at>?",
			target.TurnID, now.UnixMilli()).Scan(&raw); err != nil {
			return err
		}
		if raw == "" {
			continue
		}
		var answers []string
		if err := json.Unmarshal([]byte(raw), &answers); err != nil {
			return err
		}
		updated, err := answeredClaudeInput(input, answers)
		if err != nil {
			return err
		}
		if err := deliver(updated); err != nil {
			return err
		}
		_, err = b.db.ExecContext(ctx, "UPDATE claude_question_prompts SET answers='', delivered=1 WHERE turn_id=?", target.TurnID)
		return err
	}
}

func (b *outbox) sendClaudeAnswer(ctx context.Context, cfg Config, d protocol.DesktopDecision) error {
	payload, err := json.Marshal(d.Answers)
	if err != nil {
		return err
	}
	result, err := b.db.ExecContext(ctx, `UPDATE claude_question_prompts SET answers=?
		WHERE owner=? AND thread_id=? AND project_id=? AND approval_id=? AND turn_id=? AND expires_at>? AND answers='' AND delivered=0`,
		string(payload), replyOwner(cfg), d.ThreadID, d.ProjectID, d.ApprovalID, d.TurnID, time.Now().UnixMilli())
	if err != nil {
		return errors.New("无法提交 Claude Code 回答")
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errClaudeQuestionChanged
	}
	defer b.db.Exec("DELETE FROM claude_question_prompts WHERE turn_id=?", d.TurnID)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return errors.New("未确认 Claude Code 是否收到回答，请检查原会话")
		case <-ticker.C:
			var sent bool
			if err := b.db.QueryRowContext(ctx, "SELECT delivered FROM claude_question_prompts WHERE turn_id=?", d.TurnID).Scan(&sent); err != nil {
				return errClaudeQuestionChanged
			}
			if sent {
				return nil
			}
		}
	}
}
