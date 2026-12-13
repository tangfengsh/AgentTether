package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"agenttether/internal/protocol"
)

var errFollowupTooLong = errors.New("follow-up leaves no room for context")

// Legacy managed turns are ephemeral. Reuse their authorized workspace and
// carry recorded text into a fresh managed turn with the usual approval policy.
func taskFollowupPrompt(ctx context.Context, tx *sql.Tx, source string, next protocol.Task) (string, error) {
	var original string
	err := tx.QueryRowContext(ctx, `SELECT prompt FROM tasks WHERE id=? AND device_id=? AND project_id=?
 AND `+taskExecutionAgent+`=? AND status='completed'
 AND NOT EXISTS(SELECT 1 FROM workflow_steps WHERE task_id=tasks.id)`, source, next.DeviceID, next.ProjectID, next.Agent).Scan(&original)
	if err != nil {
		return "", err
	}
	header := next.Prompt + "\n\n[Context excerpts from previous task " + source + "]\n"
	const outputHeader = "\n[Previous output]\n"
	budget := protocol.MaxPrompt - len(header) - len(outputHeader)
	if budget < 128 {
		return "", errFollowupTooLong
	}
	// Read the most recent output after the last tool, backwards. A Codex
	// message can span many small delta events, including on older Workers.
	rows, err := tx.QueryContext(ctx, `SELECT json_extract(body,'$.text') FROM task_events WHERE task_id=?1
 AND json_extract(body,'$.kind')='output' AND json_extract(body,'$.text')<>''
 AND seq>COALESCE((SELECT max(seq) FROM task_events WHERE task_id=?1 AND json_extract(body,'$.kind')='tool'),0)
 ORDER BY seq DESC`, source)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var fragments []string
	for size := 0; size < budget && rows.Next(); {
		var chunk string
		if err := rows.Scan(&chunk); err != nil {
			return "", err
		}
		fragments = append(fragments, chunk)
		size += len(chunk)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	slices.Reverse(fragments)
	output := strings.TrimSpace(strings.Join(fragments, ""))
	originalLimit := min(len(original), max(budget-len(output), budget/2))
	if len(original) > originalLimit {
		original = strings.ToValidUTF8(original[:originalLimit-len("…")], "") + "…"
	}
	if limit := budget - len(original); len(output) > limit {
		output = "…" + strings.ToValidUTF8(output[len(output)-(limit-len("…")):], "")
	}
	return header + original + outputHeader + output, nil
}
