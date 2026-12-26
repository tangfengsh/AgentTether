package hub

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"agenttether/internal/protocol"
)

func taskInProgress(state string) bool {
	return state == "dispatching" || state == "claimed" || state == "running"
}

func taskProgress(state string) int {
	switch state {
	case "dispatching", "staged":
		return 1
	case "claimed":
		return 2
	case "running":
		return 3
	case "unknown":
		return 4
	case "completed", "failed", "stopped", "skipped":
		return 5
	default:
		return 0
	}
}

func prepareTaskReceipts(ctx context.Context, tx *sql.Tx, device string, receipts []protocol.TaskReceipt) error {
	if len(receipts) > protocol.EventBatch+2 {
		return errors.New("too many paired task receipts")
	}
	for _, r := range receipts {
		job := r.Dispatch
		validState := r.State == "staged" || taskProgress(r.State) >= 2
		if (job.Model != "" || job.ReasoningEffort != "") && (job.Workflow != nil || !validWorkflowModel(job.Agent, workflowModel{job.Model, job.ReasoningEffort})) {
			return errors.New("invalid paired task model")
		}
		if !validState || !protocol.ValidID(job.TaskID) || !protocol.ValidDispatchWorkspace(job.ProjectID) || !protocol.ValidDispatchAgent(job.Agent) ||
			job.Control != nil || len(job.Prompt) == 0 || len(job.Prompt) > protocol.MaxPrompt || len(r.Detail) > protocol.MaxOutput || r.UpdatedAt <= 0 {
			return errors.New("invalid paired task receipt")
		}
		if job.Workflow != nil || isWorkflowTaskID(job.TaskID) {
			checkout, err := workflowCheckout(ctx, tx, job.TaskID)
			if err != nil {
				return err
			}
			if checkout == nil || job.Workflow == nil || *checkout != *job.Workflow || !checkout.Valid() {
				return errors.New("workflow assignment awaiting synchronization")
			}
		}
		existing, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskReadColumns+" FROM tasks WHERE id=?", job.TaskID))
		if errors.Is(err, sql.ErrNoRows) {
			var deleted bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_deletions WHERE session_id=? AND state='deleted')", protocol.ManagedSessionID(job.TaskID)).Scan(&deleted); err != nil {
				return err
			}
			if deleted {
				continue
			}
			now := time.Now().UnixMilli()
			created := job.CreatedAt
			if created <= 0 || created > now {
				created = now
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,device_id,project_id,prompt,status,created_at,updated_at)
				VALUES(?,?,?,?,'queued',?,?)`, job.TaskID, device, job.ProjectID, job.Prompt, created, created); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO task_execution(task_id,agent,workspace) VALUES(?,?,'')", job.TaskID, job.Agent); err != nil {
				return err
			}
			// A staged or active receipt can reach the peer before task history.
			if job.Model != "" || job.Bot != nil || taskProgress(r.State) < 4 {
				if err := appendEvent(ctx, tx, protocol.Event{ID: "queued", TaskID: job.TaskID, Kind: "queued", CreatedAt: created, Model: job.Model, ReasoningEffort: job.ReasoningEffort, Bot: job.Bot}); err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		} else if existing.Model != job.Model || existing.ReasoningEffort != job.ReasoningEffort ||
			existing.DeviceID != device || existing.ProjectID != job.ProjectID || existing.Agent != job.Agent || existing.Prompt != job.Prompt {
			return errors.New("paired task receipt does not match its assignment")
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_pair_dispatches(task_id) VALUES(?)", job.TaskID); err != nil {
			return err
		}
	}
	return nil
}

func moveAsidePairTasks(ctx context.Context, tx *sql.Tx, device, id string) error {
	// The Worker reports at most one active execution. A stale active marker
	// can be retried through the durable inbox once the real execution is free.
	_, err := tx.ExecContext(ctx, `UPDATE tasks SET status=CASE WHEN (length(id)=46 AND substr(id,1,3)='wf-') OR EXISTS(SELECT 1 FROM hub_pair_dispatches WHERE task_id=tasks.id)
		THEN 'queued' ELSE 'unknown' END
		WHERE device_id=? AND id<>? AND status IN ('dispatching','claimed','running')`, device, id)
	return err
}

func reconcileTaskReceipts(ctx context.Context, tx *sql.Tx, device string, receipts []protocol.TaskReceipt) error {
	for _, r := range receipts {
		id := r.Dispatch.TaskID
		if protocol.MemberTask(id) && r.Dispatch.Shared != nil {
			var current int
			err := tx.QueryRowContext(ctx, "SELECT COALESCE(json_extract(options,'$.Turn'),0) FROM share_tasks WHERE task=?", id).Scan(&current)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if current > r.Dispatch.Shared.Turn {
				continue
			}
		}
		var previous string
		err := tx.QueryRowContext(ctx, "SELECT status FROM tasks WHERE id=? AND device_id=?", id, device).Scan(&previous)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		// Workflow success requires the original verified completion event.
		// A bare delivery receipt can never advance review or regression.
		if r.Dispatch.Workflow != nil && r.State == "completed" {
			continue
		}
		if r.State == "staged" || taskProgress(r.State) <= taskProgress(previous) {
			continue
		}
		if taskInProgress(r.State) {
			if err := moveAsidePairTasks(ctx, tx, device, id); err != nil {
				return err
			}
		}
		if err := setTaskStatus(ctx, tx, id, r.State); err != nil {
			return err
		}
		if taskProgress(r.State) >= 4 {
			if _, err := tx.ExecContext(ctx, "UPDATE task_approvals SET state='closed' WHERE task_id=? AND state='pending'", id); err != nil {
				return err
			}
			if err := cancelControls(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: r.State, Text: r.Detail, CreatedAt: min(r.UpdatedAt, time.Now().UnixMilli())}); err != nil {
			return err
		}
	}
	return nil
}

func takePairDispatch(ctx context.Context, tx *sql.Tx, device string, msg protocol.Message) (*protocol.Dispatch, error) {
	if msg.ActiveTaskID != "" {
		var active bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND device_id=? AND status IN ('dispatching','claimed','running'))`, msg.ActiveTaskID, device).Scan(&active)
		if err != nil || !active {
			return nil, err
		}
		return takeDispatchMode(ctx, tx, device, false, true, msg)
	}
	if msg.DrainForUpdate {
		return nil, nil
	}
	var job protocol.Dispatch
	err := tx.QueryRowContext(ctx, `SELECT id,project_id,prompt,`+taskExecutionAgent+taskModelColumns+`,created_at FROM tasks
		WHERE device_id=? AND status IN ('dispatching','claimed','running')
		AND ((length(id)=46 AND substr(id,1,3)='wf-') OR EXISTS(SELECT 1 FROM hub_pair_dispatches WHERE task_id=tasks.id))
		ORDER BY updated_at,id LIMIT 1`, device).Scan(&job.TaskID, &job.ProjectID, &job.Prompt, &job.Agent, &job.Model, &job.ReasoningEffort, &job.CreatedAt)
	if err == nil {
		// Do not replay an incomplete assignment while its queued event is in transit.
		if !isWorkflowTaskID(job.TaskID) {
			var queued bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+queuedEvent+") FROM tasks WHERE id=?", job.TaskID).Scan(&queued); err != nil || !queued {
				return nil, err
			}
		}
		if protocol.MemberTask(job.TaskID) {
			if !msg.SharedTasks {
				return nil, nil
			}
			if !loadAssignment(ctx, tx, &job) {
				return nil, markTaskUnknown(ctx, tx, job.TaskID, "成员授权已变更，停止重放")
			}
			if len(job.Shared.Stages) > 0 && !msg.SharedStages || job.Shared.Turn > 0 && !msg.SharedTurns {
				return nil, nil
			}
		}
		if !protocol.MemberTask(job.TaskID) && !loadBotTicket(ctx, tx, &job) || job.Bot != nil && !msg.BotDispatch {
			return nil, markTaskUnknown(ctx, tx, job.TaskID, "Bot 配置已变化或 Worker 不支持交接")
		}
		if job.Model != "" && !msg.TaskModels {
			return nil, nil
		}
		if isWorkflowTaskID(job.TaskID) {
			var ready bool
			if err := tx.QueryRowContext(ctx, "SELECT "+pairedWorkflowReady+" FROM tasks WHERE id=?", job.TaskID).Scan(&ready); err != nil {
				return nil, err
			}
			if !msg.WorkflowTasks || !ready {
				return nil, nil
			}
			job.Workflow, err = workflowCheckout(ctx, tx, job.TaskID)
			if err != nil {
				return nil, err
			}
			allowed, err := workflowAssignment(ctx, tx, job.TaskID)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, markTaskUnknown(ctx, tx, job.TaskID, "workflow_assignment_unavailable")
			}
		}
		return &job, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := interruptActive(ctx, tx, device); err != nil {
		return nil, err
	}
	next, err := takeDispatchMode(ctx, tx, device, true, true, msg)
	if err != nil || next == nil || next.Control != nil {
		return next, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_pair_dispatches(task_id) VALUES(?)", next.TaskID); err != nil {
		return nil, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT created_at FROM tasks WHERE id=?", next.TaskID).Scan(&next.CreatedAt); err != nil {
		return nil, err
	}
	return next, nil
}
