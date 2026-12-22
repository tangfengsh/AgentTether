package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"agenttether/internal/protocol"
)

func replicaTombstone(table string) bool {
	return table == "app_sessions" || table == "tasks" || table == "observed_sessions"
}

func mergeReplicaRow(ctx context.Context, tx *sql.Tx, table replicaTable, values []any, newer bool) (bool, error) {
	field := func(name string) string {
		value, _ := values[table.columnIndex(name)].(string)
		return value
	}
	switch table.name {
	case "workflow_runs":
		if !newer {
			_, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET base=coalesce(nullif(base,''),?),candidate=coalesce(nullif(candidate,''),?),updated_at=max(updated_at,?) WHERE id=?`,
				field("base"), field("candidate"), values[table.columnIndex("updated_at")], field("id"))
			return false, err
		}
	case "workflow_steps":
		var checkout, checked string
		err := tx.QueryRowContext(ctx, "SELECT checkout,checked_commit FROM workflow_steps WHERE task_id=?", field("task_id")).Scan(&checkout, &checked)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		var saved, incoming protocol.WorkflowTask
		if err = json.Unmarshal([]byte(checkout), &saved); err != nil {
			return false, err
		}
		if err = json.Unmarshal([]byte(field("checkout")), &incoming); err != nil {
			return false, err
		}
		if saved.Commit != "" || saved.Slot != "" && saved.BaseRef != "" {
			values[table.columnIndex("checkout")] = checkout
		}
		if checked != "" {
			values[table.columnIndex("checked_commit")] = checked
		}
		return newer || (saved.BaseRef == "" && incoming.BaseRef != "") || (saved.Commit == "" && incoming.Commit != "") || (checked == "" && field("checked_commit") != ""), nil
	case "devices":
		if !newer {
			_, err := tx.ExecContext(ctx, "UPDATE devices SET revoked=1 WHERE id=? AND ?=1", field("id"), values[table.columnIndex("revoked")])
			return false, err
		}
	case "spaces":
		if !newer {
			_, err := tx.ExecContext(ctx, "UPDATE spaces SET deleted=1 WHERE id=? AND ?=1", field("id"), values[table.columnIndex("deleted")])
			return false, err
		}
	case "tasks", "observed_sessions", "session_attachments", "desktop_decisions":
		var session string
		switch table.name {
		case "tasks":
			session = protocol.ManagedSessionID(field("id"))
		case "observed_sessions":
			session = field("id")
		default:
			session = field("session_id")
		}
		deleted, err := sessionDeleted(ctx, tx, session)
		if err != nil || deleted {
			return false, err
		}
		if table.name == "tasks" {
			index := table.columnIndex("status")
			status, err := mergeReplicaTask(ctx, tx, field("id"), field("device_id"), field("status"), newer)
			values[index] = status
			return status != "", err
		}
	case "session_replies":
		index := table.columnIndex("state")
		state, err := mergeReplicaReply(ctx, tx, field("id"), field("session_id"), field("state"), newer)
		values[index] = state
		return state != "", err
	case "session_deletions":
		if field("state") == "deleted" {
			id := field("session_id")
			task, managed := strings.CutPrefix(id, "t-")
			if !managed {
				task = ""
			}
			return true, purgeSession(ctx, tx, id, task)
		}
		var deleted bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_deletions WHERE id=? AND state='deleted')", field("id")).Scan(&deleted)
		return newer && !deleted, err
	}
	return newer, nil
}

func mergeReplicaTask(ctx context.Context, tx *sql.Tx, id, device, incoming string, newer bool) (string, error) {
	var local string
	err := tx.QueryRowContext(ctx, "SELECT status FROM tasks WHERE id=?", id).Scan(&local)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	inProgress := taskInProgress(incoming)
	// Shared tasks keep their ID when the primary starts the next turn.
	// A completed receipt from an earlier turn must not win on status rank.
	if protocol.MemberTask(id) && local != "" && !newer {
		return "", nil
	}
	if !protocol.MemberTask(id) && local != "" && taskProgress(local) > taskProgress(incoming) {
		return "", nil
	}
	if !newer && (taskProgress(incoming) < 4 || taskProgress(incoming) <= taskProgress(local)) {
		return "", nil
	}
	if !inProgress {
		return incoming, nil
	}
	var active, state string
	err = tx.QueryRowContext(ctx, "SELECT id,status FROM tasks WHERE device_id=? AND id<>? AND status IN ('dispatching','claimed','running')", device, id).
		Scan(&active, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return incoming, nil
	}
	if err != nil {
		return "", err
	}
	if taskProgress(incoming) < taskProgress(state) || (incoming == state && id > active) {
		// Recover this assignment from the Worker if it had already started.
		if incoming == "dispatching" {
			return "queued", nil
		}
		return "unknown", nil
	}
	return incoming, moveAsidePairTasks(ctx, tx, device, id)
}

func replyEvidence(state string) int {
	switch state {
	case "completed", "interrupted":
		return 3
	case "accepted":
		return 2
	case "cancelled", "expired", "failed":
		return 1
	default:
		return 0
	}
}

func pendingReplyPriority(state string) int {
	switch state {
	case "received":
		return 3
	case "sending":
		return 2
	case "queued":
		return 1
	default:
		return 0
	}
}

func mergeReplicaReply(ctx context.Context, tx *sql.Tx, id, session, incoming string, newer bool) (string, error) {
	var local string
	err := tx.QueryRowContext(ctx, "SELECT state FROM session_replies WHERE id=?", id).Scan(&local)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	incomingEvidence, localEvidence := replyEvidence(incoming), replyEvidence(local)
	if incomingEvidence < localEvidence || (!newer && incomingEvidence <= localEvidence) {
		return "", nil
	}
	priority := pendingReplyPriority(incoming)
	if priority == 0 {
		return incoming, nil
	}
	var other, state string
	err = tx.QueryRowContext(ctx, "SELECT id,state FROM session_replies WHERE session_id=? AND id<>? AND state IN ('queued','sending','received')", session, id).
		Scan(&other, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return incoming, nil
	}
	if err != nil {
		return "", err
	}
	if priority < pendingReplyPriority(state) || (incoming == state && id > other) {
		return "unknown", nil
	}
	_, err = tx.ExecContext(ctx, "UPDATE session_replies SET state='unknown' WHERE id=?", other)
	return incoming, err
}
