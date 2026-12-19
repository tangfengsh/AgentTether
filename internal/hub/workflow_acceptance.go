package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const (
	workflowDecisionEventID = "hub-workflow-decision"
	workflowAccepted        = "accepted"
	workflowChanges         = "changes_requested"
	maxWorkflowFeedback     = 1950
)

type workflowRevisionSource struct {
	Previous string `json:"previous"`
	Original string `json:"original"`
}

type workflowAcceptanceItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Candidate string `json:"candidate"`
}

type workflowAcceptance struct {
	Candidate  string `json:"candidate"`
	Decision   string `json:"decision,omitempty"`
	Note       string `json:"note,omitempty"`
	RevisionID string `json:"revisionId,omitempty"`
	Writable   bool   `json:"writable"`
}

func workflowOwner(id string) string {
	if strings.HasPrefix(id, "workflow-office-") {
		return protocol.OfficeHub
	}
	return protocol.HomeHub
}

func (s *Server) ownsWorkflow(id string) bool {
	return s.cluster == nil || s.cluster.options.Node == workflowOwner(id)
}

// Each verified step must be present, even when the run header has already
// arrived on a different replica page.
const workflowAcceptable = `
 FROM workflow_runs g JOIN workflow_steps dev ON dev.run_id=g.id AND dev.role IN ('develop','s000')
 WHERE g.status='completed' AND g.candidate<>''
 AND (SELECT count(*) FROM workflow_steps step JOIN tasks t ON t.id=step.task_id
 WHERE step.run_id=g.id AND t.status='completed' AND (step.checked_commit=g.candidate OR (json_extract(step.checkout,'$.pre')=1 AND step.checked_commit=g.base) OR (json_extract(step.checkout,'$.partial')=1 AND step.checked_commit<>'')))=json_array_length(g.request,'$.steps')`

const workflowDecisionMatch = `json_extract(e.body,'$.id')='` + workflowDecisionEventID + `'
 AND json_extract(e.body,'$.toolTarget')=g.candidate`

func (s *Server) listWorkflowAcceptances(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	items, err := s.readWorkflowAcceptances(r.Context(), space)
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, items)
}

func (s *Server) readWorkflowAcceptances(ctx context.Context, space string) ([]workflowAcceptanceItem, error) {
	conn, finish, err := s.readConn(ctx, s.reader(), "acceptances")
	if err != nil {
		return nil, err
	}
	defer finish()
	rows, err := conn.QueryContext(ctx, `SELECT g.id,g.title,g.candidate`+workflowAcceptable+`
 AND (?='' OR g.space_id=?)
 AND NOT EXISTS(SELECT 1 FROM task_events e WHERE e.task_id=dev.task_id AND `+workflowDecisionMatch+`)
 ORDER BY g.updated_at DESC,g.id`, space, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []workflowAcceptanceItem{}
	for rows.Next() {
		var item workflowAcceptanceItem
		if err := rows.Scan(&item.ID, &item.Title, &item.Candidate); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func readWorkflowAcceptance(ctx context.Context, db workflowQuery, task, candidate string) (workflowAcceptance, error) {
	result := workflowAcceptance{Candidate: candidate}
	var revision string
	err := db.QueryRowContext(ctx, `SELECT COALESCE(json_extract(body,'$.text'),''),COALESCE(json_extract(body,'$.workflowRevisionId'),'')
 FROM task_events WHERE task_id=? AND json_extract(body,'$.id')='`+workflowDecisionEventID+`'
 AND json_extract(body,'$.toolTarget')=?`, task, candidate).Scan(&result.Note, &revision)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return result, nil
	case err != nil:
		return result, err
	case revision != "":
		result.Decision, result.RevisionID = workflowChanges, revision
	default:
		result.Decision = workflowAccepted
	}
	return result, nil
}

func (s *Server) decideWorkflowAcceptance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !protocol.ValidID(id) {
		fail(w, http.StatusNotFound, "workflow_not_found")
		return
	}
	var input struct{ Candidate, Decision, Note string }
	if !readRequest(w, r, &input) {
		return
	}
	input.Note = strings.TrimSpace(input.Note)
	if !protocol.ValidWorkflowCommit(input.Candidate) ||
		(input.Decision != workflowAccepted && input.Decision != workflowChanges) ||
		(input.Decision == workflowChanges) != (input.Note != "") || len(input.Note) > maxWorkflowFeedback {
		fail(w, http.StatusBadRequest, "workflow_acceptance_invalid")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var task, plan, space, title string
	err = tx.QueryRowContext(ctx, `SELECT dev.task_id,g.request,g.space_id,g.title`+workflowAcceptable+`
 AND g.id=? AND g.candidate=?`, id, input.Candidate).Scan(&task, &plan, &space, &title)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusConflict, "workflow_acceptance_stale")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	result, err := readWorkflowAcceptance(ctx, tx, task, input.Candidate)
	if err != nil {
		internalError(w, err)
		return
	}
	if result.Decision != "" {
		if result.Decision != input.Decision || result.Note != input.Note {
			fail(w, http.StatusConflict, "workflow_acceptance_stale")
			return
		}
		write(w, http.StatusOK, result)
		return
	}
	// A single writer for the run prevents conflicting decisions during a
	// partition. The decision event and any revision are committed together.
	if !s.ownsWorkflow(id) {
		fail(w, http.StatusConflict, "workflow_acceptance_owner")
		return
	}
	if !s.workflowsEnabled() {
		fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		return
	}
	result.Decision, result.Note = input.Decision, input.Note
	now := time.Now().UnixMilli()
	event := protocol.Event{ID: workflowDecisionEventID, TaskID: task, Kind: "workflow_accepted",
		ToolTarget: result.Candidate, CreatedAt: now}
	var device string
	if result.Decision == workflowChanges {
		result.RevisionID, device, err = createWorkflowRevision(ctx, tx, id, plan, space, title, result, now)
		if errors.Is(err, errWorkflowWorker) || errors.Is(err, errWorkflowProject) {
			workflowError(w, err)
			return
		}
		if err != nil {
			internalError(w, err)
			return
		}
		event.Kind, event.Text, event.WorkflowRevisionID = "user_message", result.Note, result.RevisionID
	}
	if err := appendEvent(ctx, tx, event); err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	if device != "" {
		s.requestWorkerTakeover(device)
	}
	write(w, http.StatusOK, result)
}

func createWorkflowRevision(ctx context.Context, tx *sql.Tx, source, raw, space, title string, decision workflowAcceptance, now int64) (string, string, error) {
	var plan workflowRequest
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		return "", "", err
	}
	original := source
	if plan.Revision != nil {
		original = plan.Revision.Original
	}
	hash := sha256.Sum256([]byte(source + "\x00" + decision.Candidate))
	plan.ID = "workflow-" + workflowOwner(source) + "-rev-" + protocol.Encode(hash[:])
	if plan.Version == 2 {
		plan.Round++
	}
	plan.SpaceID, plan.BaseRef = space, decision.Candidate
	plan.Revision = &workflowRevisionSource{Previous: source, Original: original}
	body, err := json.Marshal(plan)
	if err != nil {
		return "", "", err
	}
	type revisionStep struct {
		task     protocol.Task
		checkout protocol.WorkflowTask
		bot      string
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.device_id,t.project_id,x.agent,s.bot_name,s.checkout,first_task.prompt
 FROM workflow_steps s JOIN tasks t ON t.id=s.task_id JOIN task_execution x ON x.task_id=t.id
 JOIN workflow_steps first_step ON first_step.run_id=? AND first_step.role=s.role
 JOIN tasks first_task ON first_task.id=first_step.task_id WHERE s.run_id=?`, original, source)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	var steps []revisionStep
	for rows.Next() {
		var step revisionStep
		var checkout []byte
		if err := rows.Scan(&step.task.DeviceID, &step.task.ProjectID, &step.task.Agent, &step.bot, &checkout, &step.task.Prompt); err != nil {
			return "", "", err
		}
		if err := json.Unmarshal(checkout, &step.checkout); err != nil {
			return "", "", err
		}
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	rows.Close()
	if len(steps) != len(plan.Steps) {
		return "", "", errWorkflowProject
	}
	if err := activeSpace(ctx, tx, space); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", errWorkflowProject
		}
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_runs(id,space_id,request,title,status,created_at,updated_at)
 VALUES(?,?,?,?,'queued',?,?)`, plan.ID, space, body, title, now, now); err != nil {
		return "", "", err
	}
	var originalBase string
	if plan.Version == 2 {
		if err := tx.QueryRowContext(ctx, "SELECT base FROM workflow_runs WHERE id=?", original).Scan(&originalBase); err != nil {
			return "", "", err
		}
		if originalBase == plan.BaseRef {
			originalBase = ""
		}
	}
	var developer string
	for _, step := range steps {
		if err := workflowDevice(ctx, tx, step.task.DeviceID, space, step.task.Agent); err != nil {
			return "", "", err
		}
		workspace, err := workflowProject(ctx, tx, step.task.DeviceID, step.task.ProjectID)
		if err != nil {
			return "", "", err
		}
		step.checkout.RunID = plan.ID
		step.checkout.OriginalBase = originalBase
		step.checkout.BaseTask = ""
		step.checkout.BaseRef, step.checkout.Base, step.checkout.Commit = "", "", ""
		step.checkout.Handoff, step.checkout.Merge = "", ""
		if step.checkout.Seed || step.checkout.Slot == "" && step.checkout.Role == protocol.WorkflowDevelop {
			step.checkout.BaseRef = plan.BaseRef
			developer = step.task.DeviceID
		}
		heading := "Requested changes to candidate " + decision.Candidate + ":"
		if step.checkout.Role == protocol.WorkflowReview || step.checkout.Role == protocol.WorkflowRegression {
			heading = "[Historical feedback only. Recheck the new candidate identified by the Worker’s Initial commit.]"
		}
		step.task.Prompt = heading + "\n" + decision.Note +
			"\n\n[Original task]\n" + step.task.Prompt
		if err := insertWorkflowTask(ctx, tx, step.checkout, step.task, step.bot, workspace, now); err != nil {
			return "", "", err
		}
	}
	return plan.ID, developer, nil
}
