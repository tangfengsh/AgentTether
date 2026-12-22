package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"

	"agenttether/internal/protocol"
)

func (b *outbox) stagePairTask(ctx context.Context, owner string, job protocol.Dispatch) (bool, error) {
	data, err := json.Marshal(job)
	if err != nil {
		return false, err
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO hub_pair_tasks(owner,id,job,state,updated_at)
		VALUES(?,?,?,'staged',?)`, owner, job.TaskID, data, time.Now().UnixMilli()); err != nil {
		return false, err
	}
	var saved []byte
	var state string
	if err := tx.QueryRowContext(ctx, "SELECT job,state FROM hub_pair_tasks WHERE owner=? AND id=?", owner, job.TaskID).Scan(&saved, &state); err != nil {
		return false, err
	}
	var previous protocol.Dispatch
	if err := json.Unmarshal(saved, &previous); err != nil {
		return false, err
	}
	if protocol.MemberTask(job.TaskID) && previous.Shared != nil && job.Shared != nil &&
		job.Shared.Turn > previous.Shared.Turn && previous.Shared.Member == job.Shared.Member &&
		job.ProjectID == previous.ProjectID && job.Agent == previous.Agent && job.Prompt == previous.Prompt &&
		state == "completed" {
		if _, err := tx.ExecContext(ctx, `UPDATE hub_pair_tasks SET state='staged',job=?,updated_at=?,detail='' WHERE owner=? AND id=?`, data, time.Now().UnixMilli(), owner, job.TaskID); err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	if !reflect.DeepEqual(job.Shared, previous.Shared) || job.ProjectID != previous.ProjectID || job.Agent != previous.Agent || job.Prompt != previous.Prompt ||
		job.Model != previous.Model || job.ReasoningEffort != previous.ReasoningEffort {
		return false, errors.New("dispatched task ID was reused with different input")
	}
	if (job.Workflow == nil) != (previous.Workflow == nil) ||
		(job.Workflow != nil && *job.Workflow != *previous.Workflow) {
		return false, errors.New("dispatched task ID was reused with a different checkout")
	}
	if job.Workflow != nil && (state == "claimed" || state == "running") {
		// The caller has no active execution for this task. After a local
		// persistence error the previous attempt may have made changes.
		if _, err := tx.ExecContext(ctx, `UPDATE hub_pair_tasks SET state='unknown',updated_at=?,detail='workflow_execution_unknown'
			WHERE owner=? AND id=?`, time.Now().UnixMilli(), owner, job.TaskID); err != nil {
			return false, err
		}
	}
	if job.Workflow != nil && state == "completed" {
		// The previous Hub may have acknowledged the event before the peer
		// received its verified commit. Replay the original event and identity.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outbox(id,body) SELECT event_id,body
   FROM workflow_terminal_events WHERE owner=? AND task_id=?`, owner, job.TaskID); err != nil {
			return false, err
		}
	}
	return state == "staged", tx.Commit()
}

func (b *outbox) recoverPairTasks(ctx context.Context, owner string) error {
	_, err := b.db.ExecContext(ctx, `UPDATE hub_pair_tasks SET state='unknown', updated_at=?,detail='执行机重启，任务状态待核对'
		WHERE owner=? AND state IN ('claimed','running')`, time.Now().UnixMilli(), owner)
	return err
}

func (b *outbox) appendPairTask(ctx context.Context, owner string, e protocol.Event) error {
	event, data, err := prepareEvent(e)
	if err != nil {
		return err
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	switch event.Kind {
	case "claimed", "running", "completed", "failed", "stopped":
		r, err := tx.ExecContext(ctx, `UPDATE hub_pair_tasks SET state=?,updated_at=?,detail=? WHERE owner=? AND id=?
			AND (state<>'staged' OR ?='claimed')`, event.Kind, event.CreatedAt, event.Text, owner, event.TaskID, event.Kind)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("task has no durable assignment")
		}
	}
	if event.Kind == "completed" && event.Workflow != nil {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO workflow_terminal_events(owner,task_id,event_id,body) VALUES(?,?,?,?)",
			owner, event.TaskID, event.ID, string(data)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(id,body) VALUES(?,?)", event.ID, string(data)); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *outbox) pairTaskReceipts(ctx context.Context, owner, active, retry string, events []protocol.Event) ([]protocol.TaskReceipt, error) {
	var ids []string
	for _, id := range []string{active, retry} {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, event := range events {
		if event.TaskID != "" && !slices.Contains(ids, event.TaskID) {
			ids = append(ids, event.TaskID)
		}
	}
	var result []protocol.TaskReceipt
	for _, id := range ids {
		var r protocol.TaskReceipt
		var data []byte
		err := b.db.QueryRowContext(ctx, "SELECT job,state,updated_at,detail FROM hub_pair_tasks WHERE owner=? AND id=?", owner, id).Scan(&data, &r.State, &r.UpdatedAt, &r.Detail)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &r.Dispatch); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, nil
}

func (b *outbox) pairControl(ctx context.Context, owner, task, id string) (bool, error) {
	result, err := b.db.ExecContext(ctx, "INSERT OR IGNORE INTO hub_pair_controls(owner,task,id) VALUES(?,?,?)", owner, task, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}
