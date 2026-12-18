package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"agenttether/internal/protocol"
)

func workflowCheckout(ctx context.Context, db workflowQuery, task string) (*protocol.WorkflowTask, error) {
	var raw string
	err := db.QueryRowContext(ctx, "SELECT checkout FROM workflow_steps WHERE task_id=?", task).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var checkout protocol.WorkflowTask
	err = json.Unmarshal([]byte(raw), &checkout)
	return &checkout, err
}

func finishWorkflowEvent(ctx context.Context, tx *sql.Tx, event *protocol.Event, paired bool) error {
	if event.Kind != "running" && event.Kind != "completed" {
		return nil
	}
	checkout, err := workflowCheckout(ctx, tx, event.TaskID)
	if err != nil || checkout == nil {
		return err
	}
	if checkout.Seed {
		if event.Kind == "running" {
			return nil
		}
		if event.Workflow == nil || checkout.OriginalBase != "" && event.Workflow.Base != checkout.BaseRef || !protocol.ValidWorkflowCommit(event.Workflow.Base) || event.Workflow.Base != event.Workflow.Commit {
			event.Kind, event.Text, event.Workflow = "failed", "workflow_unverified_commit", nil
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET base=?1,candidate=CASE WHEN EXISTS(SELECT 1 FROM workflow_steps WHERE run_id=?2 AND json_extract(checkout,'$.role')='develop') THEN '' ELSE ?1 END WHERE id=?2`, event.Workflow.Base, checkout.RunID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE workflow_steps SET checked_commit=? WHERE task_id=?", event.Workflow.Commit, event.TaskID)
		return err
	}
	if checkout.Role == protocol.WorkflowDevelop && event.Kind == "running" {
		return nil
	}
	base, commit := checkout.Base, checkout.Commit
	if checkout.Role == protocol.WorkflowDevelop {
		if checkout.Partial {
			err = tx.QueryRowContext(ctx, "SELECT base,commit_id FROM workflow_parts WHERE task_id=? GROUP BY base,commit_id,digest HAVING count(*)=max(parts)", event.TaskID).Scan(&base, &commit)
		} else {
			err = tx.QueryRowContext(ctx, "SELECT base,commit_id FROM workflow_bundles WHERE run_id=?", checkout.RunID).Scan(&base, &commit)
		}
		if err != nil && (paired || !errors.Is(err, sql.ErrNoRows)) {
			return err
		}
	}
	if checkout.Role == protocol.WorkflowDevelop && checkout.Slot != "" && checkout.BaseRef != base || !protocol.ValidWorkflowCommit(base) || !protocol.ValidWorkflowCommit(commit) ||
		event.Workflow == nil || event.Workflow.Base != base || event.Workflow.Commit != commit {
		event.Kind, event.Text, event.Workflow = "failed", "workflow_unverified_commit", nil
		return nil
	}
	if checkout.Role == protocol.WorkflowDevelop && !checkout.Partial {
		if _, err := tx.ExecContext(ctx, "UPDATE workflow_runs SET base=?,candidate=? WHERE id=?", base, commit, checkout.RunID); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE workflow_steps SET checked_commit=? WHERE task_id=?", commit, event.TaskID)
	return err
}

func advanceWorkflow(ctx context.Context, tx *sql.Tx, task string) error {
	if !isWorkflowTaskID(task) {
		return nil
	}
	// A team must only be scheduled after the corresponding event is persisted.
	// Here we only reflect active dispatches, including system Git steps.
	if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET status='running',updated_at=? WHERE id=(
      SELECT run_id FROM workflow_steps s JOIN tasks t ON t.id=s.task_id
      WHERE s.task_id=? AND s.role GLOB 's[0-9]*' AND t.status IN ('running','dispatching','claimed')) AND status='queued'`, time.Now().UnixMilli(), task); err != nil {
		return err
	}
	var run, base, commit, development string
	err := tx.QueryRowContext(ctx, `SELECT g.id,g.base,g.candidate,t.status FROM workflow_steps changed
		JOIN workflow_runs g ON g.id=changed.run_id JOIN workflow_steps dev ON dev.run_id=g.id AND dev.role='develop'
		JOIN tasks t ON t.id=dev.task_id WHERE changed.task_id=?`, task).Scan(&run, &base, &commit, &development)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	switch development {
	case "completed":
		if !protocol.ValidWorkflowCommit(base) || !protocol.ValidWorkflowCommit(commit) {
			return nil
		}
		ids, err := queryIDs(ctx, tx, `SELECT s.task_id FROM workflow_steps s JOIN tasks t ON t.id=s.task_id
			WHERE s.run_id=? AND t.status='pending'`, run)
		if err != nil {
			return err
		}
		for _, id := range ids {
			allowed, err := workflowAssignment(ctx, tx, id)
			if err != nil {
				return err
			}
			if !allowed {
				if _, err := tx.ExecContext(ctx, "UPDATE tasks SET status='failed',updated_at=? WHERE id=?", now, id); err != nil {
					return err
				}
				if err := appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: "failed", Text: "workflow_assignment_unavailable"}); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE workflow_steps SET checkout=json_set(checkout,'$.base',?,'$.commit',?) WHERE task_id=?`,
				base, commit, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE tasks SET status='queued',updated_at=? WHERE id=?", now, id); err != nil {
				return err
			}
			if err := appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: "queued", CreatedAt: now}); err != nil {
				return err
			}
		}
	case "failed", "stopped", "unknown":
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status='skipped',updated_at=? WHERE status='pending'
			AND id IN (SELECT task_id FROM workflow_steps WHERE run_id=?)`, now, run); err != nil {
			return err
		}
	}
	return refreshWorkflowStatus(ctx, tx, run, now)
}

// Recompute from all task rows, including when two Hubs finish siblings
// concurrently. A partial replication page cannot settle a run.
func refreshWorkflowStatus(ctx context.Context, tx *sql.Tx, run string, now int64) error {
	states, err := queryIDs(ctx, tx, `SELECT t.status FROM tasks t JOIN workflow_steps s ON s.task_id=t.id WHERE s.run_id=?`, run)
	if err != nil {
		return err
	}
	var expected int
	if err = tx.QueryRowContext(ctx, "SELECT COALESCE(json_array_length(request,'$.steps'),0) FROM workflow_runs WHERE id=?", run).Scan(&expected); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if expected == 0 || len(states) != expected {
		return nil
	}
	status := "completed"
	switch {
	case slices.Contains(states, "dispatching"), slices.Contains(states, "claimed"), slices.Contains(states, "running"):
		status = "running"
	case slices.Contains(states, "queued"), slices.Contains(states, "pending"):
		status = "queued"
	case slices.Contains(states, "unknown"):
		status = "unknown"
	case slices.Contains(states, "failed"):
		status = "failed"
	case slices.Contains(states, "stopped"):
		status = "stopped"
	}
	if _, err := tx.ExecContext(ctx, "UPDATE workflow_runs SET status=?,updated_at=MAX(updated_at,?) WHERE id=? AND (status<>? OR updated_at<?)", status, now, run, status, now); err != nil {
		return err
	}
	if status != "queued" && status != "running" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM workflow_parts WHERE task_id IN (SELECT task_id FROM workflow_steps WHERE run_id=?)", run); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM workflow_bundles WHERE run_id=?", run)
	}
	return err
}

func workflowAssignment(ctx context.Context, tx *sql.Tx, task string) (bool, error) {
	var device, project, space, agent string
	err := tx.QueryRowContext(ctx, `SELECT t.device_id,t.project_id,g.space_id,x.agent FROM workflow_steps s
		JOIN workflow_runs g ON g.id=s.run_id JOIN tasks t ON t.id=s.task_id JOIN task_execution x ON x.task_id=t.id
		WHERE s.task_id=?`, task).Scan(&device, &project, &space, &agent)
	if err != nil {
		return false, err
	}
	if err := workflowDevice(ctx, tx, device, space, agent); err != nil {
		return false, workflowAssignmentError(err)
	}
	_, err = workflowProject(ctx, tx, device, project)
	return err == nil, workflowAssignmentError(err)
}

func workflowAssignmentError(err error) error {
	if errors.Is(err, errWorkflowWorker) || errors.Is(err, errWorkflowProject) {
		return nil
	}
	return err
}

// Persisted terminal events are replayed before dispatch. A missing live claim can
// mean a lost dispatch frame or a Worker restart, so resend the original input.
func takeSingleDispatch(ctx context.Context, tx *sql.Tx, device string, msg protocol.Message) (*protocol.Dispatch, error) {
	var job protocol.Dispatch
	err := tx.QueryRowContext(ctx, "SELECT id,project_id,prompt,"+taskExecutionAgent+" FROM tasks WHERE device_id=? AND status IN ('dispatching','claimed','running')",
		device).Scan(&job.TaskID, &job.ProjectID, &job.Prompt, &job.Agent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if job.TaskID != "" && job.TaskID != msg.ActiveTaskID {
		checkout, err := workflowCheckout(ctx, tx, job.TaskID)
		if err != nil {
			return nil, err
		}
		if checkout != nil && msg.WorkflowTasks {
			allowed, err := workflowAssignment(ctx, tx, job.TaskID)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, markTaskUnknown(ctx, tx, job.TaskID, "workflow_assignment_unavailable")
			}
			job.Workflow = checkout
			return &job, nil
		}
		if err := interruptActive(ctx, tx, device); err != nil {
			return nil, err
		}
	}
	return takeDispatchMode(ctx, tx, device, !msg.DrainForUpdate, false, msg.WorkflowTasks)
}

func reconcileWorkflowReceipts(ctx context.Context, tx *sql.Tx, device string, receipts []protocol.TaskReceipt) error {
	if len(receipts) > protocol.EventBatch+2 {
		return errors.New("too many workflow task receipts")
	}
	for _, receipt := range receipts {
		if receipt.State != "unknown" || receipt.Dispatch.Workflow == nil {
			continue
		}
		var id string
		err := tx.QueryRowContext(ctx, `SELECT t.id FROM tasks t JOIN workflow_steps w ON w.task_id=t.id
			WHERE t.id=? AND t.device_id=? AND t.status IN ('dispatching','claimed','running')`, receipt.Dispatch.TaskID, device).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := markTaskUnknown(ctx, tx, id, "workflow_execution_unknown"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) workflowBundleUpload(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.signedWorker(w, r, protocol.WorkflowBundleProof)
	if !ok {
		return
	}
	task, base, commit := r.PathValue("task"), r.URL.Query().Get("base"), r.URL.Query().Get("commit")
	if !protocol.ValidID(task) || !protocol.ValidWorkflowCommit(base) || !protocol.ValidWorkflowCommit(commit) || len(base) != len(commit) {
		fail(w, http.StatusBadRequest, "workflow_unverified_commit")
		return
	}
	if !s.takeAttachmentSlot(w) {
		return
	}
	defer func() { <-s.attachmentSlots }()
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxWorkflowBundleSize))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "workflow_bundle_size")
		return
	}
	if err != nil || (len(content) == 0) != (base == commit) {
		fail(w, http.StatusBadRequest, "workflow_bundle_invalid")
		return
	}
	hash := sha256.Sum256(content)
	if digest != protocol.Encode(hash[:]) {
		fail(w, http.StatusBadRequest, "workflow_bundle_invalid")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var run string
	err = tx.QueryRowContext(ctx, `SELECT s.run_id FROM workflow_steps s JOIN tasks t ON t.id=s.task_id JOIN devices d ON d.id=t.device_id
		WHERE s.task_id=? AND t.device_id=? AND json_extract(s.checkout,'$.role') IN ('develop','prepare') AND (t.status IN ('claimed','running','dispatching') OR (? AND t.status='queued')) AND d.revoked=0`, task, device, s.cluster != nil).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		if s.cluster != nil {
			fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		} else {
			fail(w, http.StatusNotFound, "workflow_not_found")
		}
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	allowed, err := workflowAssignment(ctx, tx, task)
	if err != nil {
		internalError(w, err)
		return
	}
	if !allowed {
		fail(w, http.StatusForbidden, "workflow_assignment_unavailable")
		return
	}
	cfg, err := workflowCheckout(ctx, tx, task)
	if err != nil || cfg == nil || cfg.Seed && (cfg.OriginalBase != base || cfg.BaseRef != commit) || !cfg.Seed && cfg.Slot != "" && cfg.BaseRef != base {
		fail(w, 409, "workflow_unverified_commit")
		return
	}
	if cfg.Partial || cfg.Seed {
		if err := saveTeamParts(ctx, tx, task, base, commit, digest, content); err != nil {
			fail(w, 409, "workflow_bundle_invalid")
			return
		}
		if err = tx.Commit(); err != nil {
			internalError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO workflow_bundles(run_id,base,commit_id,digest,content) VALUES(?,?,?,?,COALESCE(?,X''))",
		run, base, commit, digest, content); err != nil {
		internalError(w, err)
		return
	}
	var same bool
	err = tx.QueryRowContext(ctx, "SELECT base=? AND commit_id=? AND digest=? FROM workflow_bundles WHERE run_id=?", base, commit, digest, run).Scan(&same)
	if err != nil {
		internalError(w, err)
		return
	}
	if !same {
		fail(w, http.StatusConflict, "workflow_unverified_commit")
		return
	}
	if s.cluster != nil {
		if err := splitWorkflowBundle(ctx, tx, run); err != nil {
			internalError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) workflowBundleDownload(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.signedWorker(w, r, protocol.WorkflowBundleProof)
	if !ok {
		return
	}
	task := r.PathValue("task")
	if !protocol.ValidID(task) {
		fail(w, http.StatusNotFound, "workflow_not_found")
		return
	}
	if !s.takeAttachmentSlot(w) {
		return
	}
	defer func() { <-s.attachmentSlots }()
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if part := r.URL.Query().Get("part"); part != "" {
		s.sendTeamPart(ctx, tx, w, device, task, part)
		return
	}
	var content []byte
	var digest string
	err = tx.QueryRowContext(ctx, `SELECT b.digest,b.content FROM workflow_steps s JOIN tasks t ON t.id=s.task_id
		JOIN workflow_bundles b ON b.run_id=s.run_id JOIN devices d ON d.id=t.device_id
		WHERE s.task_id=? AND t.device_id=? AND json_extract(s.checkout,'$.role')<>'develop' AND t.status IN ('dispatching','claimed','running') AND d.revoked=0
		AND b.base=json_extract(s.checkout,'$.base') AND b.commit_id=json_extract(s.checkout,'$.commit')`, task, device).Scan(&digest, &content)
	if errors.Is(err, sql.ErrNoRows) {
		if s.cluster != nil {
			fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		} else {
			fail(w, http.StatusNotFound, "workflow_not_found")
		}
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	allowed, err := workflowAssignment(ctx, tx, task)
	if err != nil {
		internalError(w, err)
		return
	}
	if !allowed {
		fail(w, http.StatusForbidden, "workflow_assignment_unavailable")
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-AgentTether-SHA256", digest)
	_, _ = w.Write(content)
}
