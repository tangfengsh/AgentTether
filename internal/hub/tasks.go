package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
)

const taskSchema = `
CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL REFERENCES devices(id),
	project_id TEXT NOT NULL,
	prompt TEXT NOT NULL,
	status TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS tasks_dispatch ON tasks(device_id,status,created_at);
CREATE UNIQUE INDEX IF NOT EXISTS tasks_single_active ON tasks(device_id)
	WHERE status IN ('dispatching','claimed','running');
CREATE TABLE IF NOT EXISTS task_events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL REFERENCES tasks(id),
	body TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS task_queued_event ON task_events(task_id) WHERE json_extract(body,'$.kind')='queued';
CREATE INDEX IF NOT EXISTS task_events_cursor ON task_events(task_id,seq);
CREATE INDEX IF NOT EXISTS task_dispatch_origin_task ON task_events(task_id) WHERE json_extract(body,'$.kind')='dispatch_origin';
CREATE INDEX IF NOT EXISTS task_dispatch_origin_session ON task_events(json_extract(body,'$.toolTarget')) WHERE json_extract(body,'$.kind')='dispatch_origin';
CREATE TABLE IF NOT EXISTS task_controls (
	task_id TEXT NOT NULL REFERENCES tasks(id),
	id TEXT NOT NULL,
	kind TEXT NOT NULL,
	body TEXT NOT NULL,
	state TEXT NOT NULL,
	PRIMARY KEY(task_id,id)
);
CREATE TABLE IF NOT EXISTS task_approvals (
	task_id TEXT NOT NULL REFERENCES tasks(id),
	id TEXT NOT NULL,
	can_approve INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	state TEXT NOT NULL,
	PRIMARY KEY(task_id,id)
);
`

const taskColumns = "id,device_id,project_id,prompt,status,created_at,updated_at"

// The original queued event travels with the task across Hubs and also
// preserves the selected model for idempotent retries after completion.
const queuedEvent = ` FROM task_events WHERE task_id=tasks.id AND json_extract(body,'$.kind')='queued'`
const taskModelColumns = `,COALESCE((SELECT json_extract(body,'$.model')` + queuedEvent + ` LIMIT 1),''),
 COALESCE((SELECT json_extract(body,'$.reasoningEffort')` + queuedEvent + ` LIMIT 1),'')`
const taskReadColumns = taskColumns + "," + taskExecutionAgent + taskModelColumns

func scanTask(row interface{ Scan(...any) error }) (protocol.Task, error) {
	var t protocol.Task
	err := row.Scan(&t.ID, &t.DeviceID, &t.ProjectID, &t.Prompt, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.Agent, &t.Model, &t.ReasoningEffort)
	return t, err
}

func readRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var input struct {
		dispatchSource
		workflowModel
		Bot          *botPick `json:"bot,omitempty"`
		ID           string   `json:"id"`
		DeviceID     string   `json:"deviceId"`
		SpaceID      string   `json:"spaceId"`
		ProjectID    string   `json:"projectId"`
		Agent        string   `json:"agent"`
		Prompt       string   `json:"prompt"`
		ContinueFrom string   `json:"continueFrom,omitempty"`
	}
	if !readRequest(w, r, &input) {
		return
	}
	if input.SpaceID != "" && !validSpace(input.SpaceID) {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	if input.ProjectID == "" {
		input.ProjectID = protocol.DefaultWorkspaceID
	}
	if input.Agent == "" {
		input.Agent = protocol.AgentCodex
	}
	if (input.Model != "" || input.Effort != "") && !validWorkflowModel(input.Agent, input.workflowModel) {
		fail(w, http.StatusBadRequest, errWorkflowModel.Error())
		return
	}
	if !input.valid() || (input.ContinueFrom != "" && (!protocol.ValidID(input.ContinueFrom) || input.ContinueFrom == input.ID)) || !protocol.ValidID(input.ID) || isWorkflowTaskID(input.ID) || !protocol.ValidDeviceID(input.DeviceID) || !protocol.ValidDispatchWorkspace(input.ProjectID) ||
		!protocol.ValidDispatchAgent(input.Agent) || strings.TrimSpace(input.Prompt) == "" || len(input.Prompt) > protocol.MaxPrompt {
		fail(w, http.StatusBadRequest, "invalid task ID, device, project or prompt")
		return
	}
	ctx := r.Context()
	a, shared := ctx.Value(memberKey{}).(assignment)
	if shared {
		input.Bot = a.Options.Bot
	}
	if input.Bot != nil && !s.botsEnabled() {
		fail(w, 503, "workflow_pair_sync_pending")
		return
	}
	if input.Bot != nil && input.ContinueFrom != "" {
		fail(w, 400, "invalid bot request")
		return
	}
	if protocol.MemberTask(input.ID) != shared {
		fail(w, 400, "reserved task ID")
		return
	}
	if input.ThreadID != "" && ctx.Value(appSessionKey{}) != nil {
		fail(w, http.StatusBadRequest, "native dispatch origin requires the admin endpoint")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	existing, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskReadColumns+" FROM tasks WHERE id=?", input.ID))
	if err == nil {
		samePrompt := existing.Prompt == input.Prompt
		if input.ContinueFrom != "" {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_events WHERE task_id=?
    AND json_extract(body,'$.kind')='queued' AND json_extract(body,'$.tool')='taskFollowup'
    AND json_extract(body,'$.toolTarget')=? AND json_extract(body,'$.text')=?)`, input.ID, input.ContinueFrom, input.Prompt).Scan(&samePrompt); err != nil {
				internalError(w, err)
				return
			}
		}
		if existing.DeviceID != input.DeviceID || existing.ProjectID != input.ProjectID || existing.Agent != input.Agent ||
			existing.Model != input.Model || existing.ReasoningEffort != input.Effort || !samePrompt || !botActionMatches(ctx, tx, input.ID, input.Bot) {
			fail(w, http.StatusConflict, "task ID is already in use")
			return
		}
		if input.supplied() {
			var space string
			if err := tx.QueryRowContext(ctx, `SELECT `+deviceSpaceSQL("d.id")+` FROM devices d WHERE d.id=?`, existing.DeviceID).Scan(&space); err != nil {
				internalError(w, err)
				return
			}
			origin, err := resolveDispatchSource(ctx, tx, input.dispatchSource, space)
			if err != nil {
				dispatchOriginError(w, err)
				return
			}
			saved, err := readDispatchOrigin(ctx, tx, existing.ID)
			if err != nil {
				internalError(w, err)
				return
			}
			if origin != saved {
				dispatchOriginError(w, errDispatchOriginConflict)
				return
			}
		}
		write(w, http.StatusOK, existing)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	if s.cluster != nil {
		deleted, err := sessionDeleted(ctx, tx, protocol.ManagedSessionID(input.ID))
		if err != nil {
			internalError(w, err)
			return
		}
		if deleted {
			fail(w, http.StatusConflict, "task already deleted")
			return
		}
	}
	var projectsJSON, space string
	err = tx.QueryRowContext(ctx, `SELECT projects,`+deviceSpaceSQL("d.id")+` FROM devices d WHERE d.id=? AND d.revoked=0`, input.DeviceID).Scan(&projectsJSON, &space)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "active device not found")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if input.SpaceID != "" && input.SpaceID != space {
		fail(w, http.StatusConflict, "space_worker_moved")
		return
	}
	origin := ""
	if input.supplied() {
		origin, err = resolveDispatchSource(ctx, tx, input.dispatchSource, space)
		if err != nil {
			dispatchOriginError(w, err)
			return
		}
	}
	var projects []protocol.Project
	if err := json.Unmarshal([]byte(projectsJSON), &projects); err != nil {
		internalError(w, err)
		return
	}
	var workspace string
	for _, p := range projects {
		if p.ID == input.ProjectID && !p.ObserveOnly {
			workspace = p.Name
			break
		}
	}
	if workspace == "" {
		if input.ProjectID == protocol.DefaultWorkspaceID {
			fail(w, http.StatusForbidden, "这台电脑的默认工作区暂不可用")
			return
		}
		fail(w, http.StatusForbidden, "这台电脑上的工作目录当前不可派活")
		return
	}
	allowed, err := deviceCanDispatch(ctx, tx, input.DeviceID, input.Agent)
	if err != nil {
		internalError(w, err)
		return
	}
	if !allowed {
		fail(w, http.StatusConflict, "这台电脑暂时无法启动所选 Agent")
		return
	}
	if input.Model != "" {
		err := checkWorkflowModel(ctx, tx, input.DeviceID, input.Agent, input.workflowModel)
		if errors.Is(err, errWorkflowWorker) || errors.Is(err, errWorkflowModel) {
			fail(w, http.StatusConflict, errWorkflowModel.Error())
			return
		}
		if err != nil {
			internalError(w, err)
			return
		}
	}
	now := time.Now().UnixMilli()
	t := protocol.Task{ID: input.ID, DeviceID: input.DeviceID, ProjectID: input.ProjectID, Agent: input.Agent,
		Model: input.Model, ReasoningEffort: input.Effort, Prompt: input.Prompt, Status: "queued", CreatedAt: now, UpdatedAt: now}
	queued := protocol.Event{ID: "queued", TaskID: t.ID, Kind: "queued", CreatedAt: now, Model: t.Model, ReasoningEffort: t.ReasoningEffort}
	if input.Bot != nil {
		var granted *grant
		if shared {
			g := a.Owner.Grant.on(input.DeviceID)
			granted = &g
		}
		q := botScope{Space: space, Device: t.DeviceID, Agent: t.Agent, Project: t.ProjectID}
		queued.Bot, err = q.ticket(ctx, tx, *input.Bot, input.Prompt, granted)
		if errors.Is(err, errMemberPlan) {
			denyMember(w, r)
			return
		}
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
	}
	if input.ContinueFrom != "" {
		if shared || protocol.MemberTask(input.ContinueFrom) {
			denyMember(w, r)
			return
		}
		prompt, err := taskFollowupPrompt(ctx, tx, input.ContinueFrom, t)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			fail(w, http.StatusConflict, "task_followup_source_unavailable")
			return
		case errors.Is(err, errFollowupTooLong):
			fail(w, http.StatusBadRequest, "task_followup_too_long")
			return
		case err != nil:
			internalError(w, err)
			return
		}
		queued.Tool, queued.ToolTarget, queued.Text = "taskFollowup", input.ContinueFrom, input.Prompt
		t.Prompt = prompt
	}
	if shared {
		if err := storeAssignment(ctx, tx, input.ID, a); err != nil {
			if errors.Is(err, errMemberPlan) {
				fail(w, 403, err.Error())
				return
			}
			internalError(w, err)
			return
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO tasks("+taskColumns+") VALUES(?,?,?,?,?,?,?)", t.ID, t.DeviceID, t.ProjectID, t.Prompt, t.Status, now, now); err != nil {
		internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO task_execution(task_id,agent,workspace) VALUES(?,?,?)", t.ID, t.Agent, workspace); err != nil {
		internalError(w, err)
		return
	}
	if err := appendEvent(ctx, tx, queued); err != nil {
		internalError(w, err)
		return
	}
	if origin != "" {
		initiator := "operator"
		if input.ThreadID != "" {
			initiator = "agent"
		}
		if err := recordDispatchOrigin(ctx, tx, t.ID, origin, initiator); err != nil {
			dispatchOriginError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	s.requestWorkerTakeover(t.DeviceID)
	write(w, http.StatusCreated, t)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	task, err := scanTask(s.db.QueryRowContext(r.Context(), "SELECT "+taskReadColumns+" FROM tasks WHERE id=?", r.PathValue("id")))
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, task)
}

func appendEvent(ctx context.Context, tx *sql.Tx, e protocol.Event) error {
	e.Seq = 0
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UnixMilli()
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO task_events(task_id,body) VALUES(?,?)", e.TaskID, string(data)); err != nil {
		return err
	}
	return enqueuePush(ctx, tx, e, protocol.ManagedSessionID(e.TaskID))
}

func (s *Server) readEvents(ctx context.Context, id string, after int64) ([]protocol.Event, error) {
	return s.readStoredEvents(ctx, "SELECT seq,body FROM task_events WHERE task_id=? AND seq>? AND NOT ("+dispatchOriginEvent+") ORDER BY seq LIMIT 100", id, after)
}

func (s *Server) readStoredEvents(ctx context.Context, query, id string, after int64) ([]protocol.Event, error) {
	rows, err := s.reader().QueryContext(ctx, query, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []protocol.Event{}
	for rows.Next() {
		var seq int64
		var body string
		if err := rows.Scan(&seq, &body); err != nil {
			return nil, err
		}
		var e protocol.Event
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			return nil, err
		}
		e.Seq = seq
		events = append(events, e)
	}
	return events, rows.Err()
}

func (s *Server) taskEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx := r.Context()
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM tasks WHERE id=?", id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "task not found")
		return
	} else if err != nil {
		internalError(w, err)
		return
	}
	s.streamEvents(w, r, func(ctx context.Context, after int64) ([]protocol.Event, error) { return s.readEvents(ctx, id, after) })
}

func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request, read func(context.Context, int64) ([]protocol.Event, error)) {
	ctx := r.Context()
	raw := r.URL.Query().Get("after")
	if raw == "" {
		raw = r.Header.Get("Last-Event-ID")
	}
	var after int64
	if raw != "" {
		var err error
		after, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || after < 0 {
			fail(w, http.StatusBadRequest, "invalid event cursor")
			return
		}
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		events, err := read(ctx, after)
		if err != nil {
			internalError(w, err)
			return
		}
		write(w, http.StatusOK, events)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	if err := controller.Flush(); err != nil {
		return
	}
	poll := time.NewTicker(150 * time.Millisecond)
	defer poll.Stop()
	ping := time.NewTicker(4 * time.Second)
	defer ping.Stop()
	for {
		events, err := read(ctx, after)
		if err != nil {
			return
		}
		if len(events) != 0 {
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			for _, e := range events {
				body, err := json.Marshal(e)
				if err != nil {
					return
				}
				if _, err = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Seq, body); err != nil {
					return
				}
				after = e.Seq
			}
			if err := controller.Flush(); err != nil {
				return
			}
			if len(events) == 100 {
				continue
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		case <-ping.C:
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	}
}

var errControlConflict = errors.New("control conflicts with task or approval state")

func (s *Server) controlTask(w http.ResponseWriter, r *http.Request) {
	var c protocol.Control
	if !readRequest(w, r, &c) {
		return
	}
	if !validControl(c) {
		fail(w, http.StatusBadRequest, "invalid task control")
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if err := storeControl(ctx, tx, id, c); err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			fail(w, http.StatusNotFound, "task not found")
		case errors.Is(err, errControlConflict):
			fail(w, http.StatusConflict, err.Error())
		default:
			internalError(w, err)
		}
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	if s.cluster != nil {
		var device string
		if err := s.db.QueryRowContext(ctx, "SELECT device_id FROM tasks WHERE id=?", id).Scan(&device); err == nil {
			s.requestWorkerTakeover(device)
		}
	}
	write(w, http.StatusAccepted, map[string]string{"id": c.ID})
}

func validControl(c protocol.Control) bool {
	if c.BotRole != "" && (c.Kind != "approve" || c.Decision != "accept" || (!protocol.ValidID(c.BotRole) && c.BotRole != protocol.KeepCurrentAgent)) {
		return false
	}
	if !protocol.ValidID(c.ID) || (c.Kind != "answer" && len(c.Answers) != 0) {
		return false
	}
	switch c.Kind {
	case "stop":
		return c.Text == "" && c.ApprovalID == "" && c.Decision == ""
	case "steer":
		return strings.TrimSpace(c.Text) != "" && len(c.Text) <= protocol.MaxPrompt && c.ApprovalID == "" && c.Decision == ""
	case "approve":
		return c.Text == "" && protocol.ValidID(c.ApprovalID) && (c.Decision == "accept" || c.Decision == "decline")
	case "answer":
		return c.Text == "" && c.Decision == "" && protocol.ValidID(c.ApprovalID) && protocol.ValidQuestionAnswers(c.Answers)
	default:
		return false
	}
}

func storeControl(ctx context.Context, tx *sql.Tx, id string, c protocol.Control) error {
	var status string
	if err := tx.QueryRowContext(ctx, "SELECT status FROM tasks WHERE id=?", id).Scan(&status); err != nil {
		return err
	}
	body, err := json.Marshal(c)
	if err != nil {
		return err
	}
	var existing string
	err = tx.QueryRowContext(ctx, "SELECT body FROM task_controls WHERE task_id=? AND id=?", id, c.ID).Scan(&existing)
	if err == nil {
		if existing == string(body) {
			return nil
		}
		return errControlConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if c.Kind == "stop" && status == "queued" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_controls(task_id,id,kind,body,state) VALUES(?,?,?,?,'done')", id, c.ID, c.Kind, string(body)); err != nil {
			return err
		}
		if err := setTaskStatus(ctx, tx, id, "stopped"); err != nil {
			return err
		}
		return appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: "stopped", ControlID: c.ID, Success: true})
	}
	if (c.Kind == "stop" && status != "dispatching" && status != "claimed" && status != "running") || (c.Kind != "stop" && status != "running") {
		return errControlConflict
	}
	var stops int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM task_controls WHERE task_id=? AND kind='stop'", id).Scan(&stops); err != nil {
		return err
	}
	if stops > 0 {
		return errControlConflict
	}
	if c.Kind == "approve" || c.Kind == "answer" {
		if c.BotRole != "" {
			var choice int
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM task_events e, json_each(e.body,'$.botChoices') b
				WHERE e.task_id=? AND json_extract(e.body,'$.approvalId')=? AND json_extract(e.body,'$.kind')='approval'
				AND json_extract(e.body,'$.tool')=? AND json_extract(b.value,'$.role')=? LIMIT 1`, id, c.ApprovalID, protocol.BotHandoffTool, c.BotRole).Scan(&choice); err != nil {
				return errControlConflict
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE task_approvals SET state='decided'
			WHERE task_id=? AND id=? AND state='pending' AND expires_at>? AND (can_approve=1 OR ? IN ('decline','answer'))
			AND COALESCE((SELECT json_array_length(body,'$.questions') FROM task_events e WHERE e.task_id=task_approvals.task_id
				AND json_extract(body,'$.kind')='approval' AND json_extract(body,'$.approvalId')=task_approvals.id LIMIT 1),0)=?`,
			id, c.ApprovalID, time.Now().UnixMilli(), controlDecision(c), len(c.Answers))
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return errControlConflict
		}
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO task_controls(task_id,id,kind,body,state) VALUES(?,?,?,?,'queued')", id, c.ID, c.Kind, string(body))
	return err
}

func controlDecision(c protocol.Control) string {
	if c.Kind == "answer" {
		return c.Kind
	}
	return c.Decision
}

func setTaskStatus(ctx context.Context, tx *sql.Tx, id, status string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE tasks SET status=?,updated_at=? WHERE id=?", status, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	return advanceWorkflow(ctx, tx, id)
}

// Check for pending rows in the same transaction as delivery, after applying
// incoming events. Only negative answers skip work. The take functions still
// check grants, leases and capabilities. Include received replies for expiry.
type workerQueues struct {
	replies, deletions, decisions, projects, actions bool
}

func pendingWorkerQueues(ctx context.Context, tx *sql.Tx, device string) (workerQueues, error) {
	var q workerQueues
	err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM session_replies r INDEXED BY one_pending_local_delivery
			CROSS JOIN observed_sessions s ON s.id=r.session_id
			WHERE r.state IN ('queued','sending','received') AND s.device_id=?1),
		EXISTS(SELECT 1 FROM session_deletions WHERE state IN ('queued','sending')),
		EXISTS(SELECT 1 FROM desktop_decisions WHERE state='queued'),
		EXISTS(SELECT 1 FROM project_creations WHERE device_id=?1 AND state='pending'),
		EXISTS(SELECT 1 FROM session_actions WHERE state='queued')`, device).
		Scan(&q.replies, &q.deletions, &q.decisions, &q.projects, &q.actions)
	return q, err
}

func (s *Server) syncTasks(ctx context.Context, device string, conn *websocket.Conn, msg protocol.Message) (result protocol.Message, syncErr error) {
	var questionTargets bool
	defer func() {
		if syncErr != nil {
			return
		}
		if len(msg.Events) > 0 || result.Dispatch != nil || result.SessionDeletion != nil {
			s.overview.sessions.Add(1)
		}
		if questionTargets {
			s.overview.approvals.Add(1)
		}
		for _, e := range msg.Events {
			switch e.Kind {
			case "approval", "approval_closed", "completed", "failed", "stopped", "interrupted", "turn_completed", "local_approval_resolved", "desktop_approval_result":
				s.overview.approvals.Add(1)
			}
			if e.Workflow != nil || isWorkflowTaskID(e.TaskID) {
				s.overview.acceptances.Add(1)
			}
		}
	}()
	response := protocol.Message{Type: "task_sync_ack"}
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	s.mu.Lock()
	if s.online[device] != conn || len(msg.Events) > protocol.EventBatch || (msg.ActiveTaskID != "" && !protocol.ValidID(msg.ActiveTaskID)) {
		s.mu.Unlock()
		return response, errors.New("invalid task sync")
	}
	if msg.CodexService != "" {
		if !msg.CodexService.Valid() {
			s.mu.Unlock()
			return response, errors.New("invalid Codex service state")
		}
		s.codexServices[device] = msg.CodexService
	}
	if msg.CodexRuntime != nil && msg.CodexRuntime.Valid() {
		s.codexRuntimes[device] = *msg.CodexRuntime
	} else {
		delete(s.codexRuntimes, device)
	}
	if !msg.DrainForUpdate {
		response.ReadProjectFolders = s.syncProjectFolders(device, msg)
		if reports := s.workerLocalReports[device]; reports.shared {
			response.ReadLocalReports = s.takeLocalReportReads(device, msg.LocalReportSlots, reports)
		}
		if msg.PollSessionDiff && s.workerSessionDiffs[device] {
			response.ReadSessionDiff = s.takeSessionDiff(device)
		}
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	batch := &sqliteBatchTiming{Items: len(msg.Events)}
	tx, finish, err := s.beginSQLiteBatch(ctx, "worker_sync", batch)
	if err != nil {
		return response, err
	}
	defer finish()
	batch.enter("capabilities")
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_reply_inbox(device_id,supported) VALUES(?,?)
		ON CONFLICT(device_id) DO UPDATE SET supported=excluded.supported WHERE supported<>excluded.supported`,
		device, msg.ReplyInbox); err != nil {
		return response, err
	}
	capability := "DELETE FROM device_session_deletes WHERE device_id=?"
	if msg.SessionDeletes {
		capability = "INSERT OR IGNORE INTO device_session_deletes(device_id) VALUES(?)"
	}
	if _, err := tx.ExecContext(ctx, capability, device); err != nil {
		return response, err
	}
	if msg.RefreshProjects {
		projects, err := encodeProjects(msg.Projects)
		if err != nil {
			return response, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE devices SET projects=?1 WHERE id=?2 AND revoked=0 AND projects<>?1", string(projects), device); err != nil {
			return response, err
		}
	}
	// A Worker can connect before the first Hub pair exchange. Its Claude
	// model report (even an empty list) supplies the workflow_agents row
	// that also makes Codex models visible. Don't acknowledge a dropped row.
	response.DeferClaudeModels = msg.TeamWorkflows && !s.teamEnabled()
	if msg.TeamWorkflows && !response.DeferClaudeModels {
		if err := saveWorkflowAgent(ctx, tx, device, msg.ClaudeModels); err != nil {
			return response, err
		}
	}
	if msg.CodexModels != nil {
		if err := saveCodexModels(ctx, tx, device, *msg.CodexModels); err != nil {
			return response, err
		}
	}
	msg.WorkflowTasks = msg.WorkflowTasks && s.workflowsEnabled() && (s.cluster == nil || msg.HubPairCapable)
	paired := s.cluster != nil && msg.HubPairCapable
	batch.enter("receipts")
	if paired {
		var authorized bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE id=? AND revoked=0)", device).Scan(&authorized); err != nil {
			return response, err
		}
		if !authorized {
			return response, errors.New("worker authorization revoked")
		}
		if err := prepareTaskReceipts(ctx, tx, device, msg.TaskReceipts); err != nil {
			return response, err
		}
		for _, r := range msg.TaskReceipts {
			job := r.Dispatch
			if !r.BundleAvailable || r.State != "completed" || job.Workflow == nil || job.Workflow.Role != protocol.WorkflowDevelop && !job.Workflow.Seed {
				continue
			}
			var missing bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND device_id=? AND status IN ('queued','dispatching','claimed','running')
     AND NOT EXISTS(SELECT 1 FROM workflow_bundles WHERE run_id=?) AND NOT EXISTS(SELECT count(*) FROM workflow_parts WHERE task_id=? HAVING count(*)=max(parts)))`, job.TaskID, device, job.Workflow.RunID, job.TaskID).Scan(&missing); err != nil {
				return response, err
			}
			if missing {
				return protocol.Message{Type: "task_sync_ack", RestoreWorkflowBundle: job.TaskID}, batch.commit(tx)
			}
		}
	}
	batch.enter("events")
	for _, e := range msg.Events {
		if err := acceptWorkerEventMode(ctx, tx, device, e, paired); err != nil {
			return response, err
		}
	}
	batch.enter("reconcile")
	if paired {
		if err := reconcileTaskReceipts(ctx, tx, device, msg.TaskReceipts); err != nil {
			return response, err
		}
	}
	if msg.WorkflowTasks {
		if err := reconcileWorkflowReceipts(ctx, tx, device, msg.TaskReceipts); err != nil {
			return response, err
		}
	}
	if msg.TeamWorkflows && (len(msg.Events) > 0 || len(msg.TaskReceipts) > 0) {
		if err := s.scheduleDeviceTeams(ctx, tx, device); err != nil {
			return response, err
		}
	}
	if msg.ClaudeStops != nil {
		if err := storeClaudeStopTargets(ctx, tx, device, *msg.ClaudeStops); err != nil {
			return response, err
		}
	}
	if msg.ClaudeQuestions != nil {
		questionTargets, err = storeClaudeQuestionTargets(ctx, tx, device, *msg.ClaudeQuestions)
		if err != nil {
			return response, err
		}
	}
	if !msg.ReplayDone {
		return response, batch.commit(tx)
	}
	batch.enter("dispatch")
	if paired {
		response.Dispatch, err = takePairDispatch(ctx, tx, device, msg)
	} else {
		response.Dispatch, err = takeSingleDispatch(ctx, tx, device, msg)
	}
	if err != nil {
		return response, err
	}
	if msg.DrainForUpdate {
		return response, batch.commit(tx)
	}
	batch.enter("poll")
	if paired && msg.PollReplyReceipts {
		response.RestoreReplyIDs, err = queryIDs(ctx, tx, `SELECT r.id FROM session_replies r INDEXED BY session_reply_receipts
			CROSS JOIN observed_sessions s ON s.id=r.session_id
			WHERE s.device_id=? AND r.state IN ('sending','received','accepted','unknown') AND r.expires_at>?
			ORDER BY r.expires_at DESC,r.id LIMIT 20`, device, time.Now().Add(-24*time.Hour).UnixMilli())
		if err != nil {
			return response, err
		}
	}
	if !(msg.SessionDeletes && msg.PollSessionDeletion || msg.PollDesktopDecision || msg.PollProjectCreation || msg.PollSessionAction || msg.PollReply) {
		return response, batch.commit(tx)
	}
	pending, err := pendingWorkerQueues(ctx, tx, device)
	if err != nil {
		return response, err
	}
	if msg.SessionDeletes && msg.PollSessionDeletion && pending.deletions {
		response.SessionDeletion, err = takeSessionDeletion(ctx, tx, device)
		if err != nil || response.SessionDeletion != nil {
			if err != nil {
				return response, err
			}
			return response, batch.commit(tx)
		}
	}
	if msg.PollDesktopDecision && pending.decisions {
		response.DesktopDecision, err = takeDesktopDecision(ctx, tx, device)
		if err != nil {
			return response, err
		}
	}
	if msg.PollProjectCreation && pending.projects {
		response.ProjectCreation, err = s.takeProjectCreation(ctx, tx, device)
		if err != nil {
			return response, err
		}
	}
	if msg.PollSessionAction && pending.actions {
		response.SessionAction, err = takeSessionAction(ctx, tx, device)
		if err != nil {
			return response, err
		}
	}
	if msg.PollReply && pending.replies {
		batch.enter("reply")
		codexReady := msg.CodexService == "" || msg.CodexService.Ready()
		response.Reply, err = takeSessionReplyMode(ctx, tx, device, msg.ReplyInbox, codexReady, paired, msg.ReplyEfforts)
		if err != nil {
			return response, err
		}
	}
	return response, batch.commit(tx)
}

func applyWorkerEvent(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	return applyWorkerEventMode(ctx, tx, device, e, false)
}

func applyWorkerEventMode(ctx context.Context, tx *sql.Tx, device string, e protocol.Event, paired bool) error {
	if !protocol.ValidID(e.TaskID) || e.ID == "hub-dispatch-origin" || e.ID == workflowDecisionEventID || len(e.Text) > protocol.MaxOutput {
		return errors.New("invalid task event")
	}
	var status string
	if err := tx.QueryRowContext(ctx, "SELECT status FROM tasks WHERE id=? AND device_id=?", e.TaskID, device).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if protocol.MemberTask(e.TaskID) {
		var turn int
		err := tx.QueryRowContext(ctx, "SELECT COALESCE(json_extract(options,'$.Turn'),0) FROM share_tasks WHERE task=?", e.TaskID).Scan(&turn)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if e.SharedTurn < turn {
			return nil
		}
	}
	if paired && isWorkflowTaskID(e.TaskID) {
		var complete bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*)=json_array_length(g.request,'$.steps') FROM workflow_steps w JOIN workflow_runs g ON g.id=w.run_id WHERE w.run_id=(SELECT run_id FROM workflow_steps WHERE task_id=?)`, e.TaskID).Scan(&complete); err != nil {
			return err
		}
		if !complete {
			return errors.New("workflow plan is still synchronizing")
		}
	}
	if !paired && !taskInProgress(status) {
		return nil
	}
	if paired && taskProgress(status) >= 4 && e.Kind != "control_result" {
		switch e.Kind {
		case "claimed", "running", "completed", "failed", "stopped", "output", "tool", "user_message", "approval", "approval_closed":
			return appendEvent(ctx, tx, e)
		default:
			return errors.New("unknown task event")
		}
	}
	if err := finishWorkflowEvent(ctx, tx, &e, paired); err != nil {
		return err
	}
	var next string
	switch e.Kind {
	case "claimed":
		if !paired && status != "dispatching" {
			return errors.New("unexpected claim")
		}
		next = "claimed"
	case "running":
		if !paired && status != "claimed" {
			return errors.New("unexpected start")
		}
		next = "running"
	case "completed", "failed", "stopped":
		next = e.Kind
		if _, err := tx.ExecContext(ctx, "UPDATE task_approvals SET state='closed' WHERE task_id=? AND state='pending'", e.TaskID); err != nil {
			return err
		}
		if err := cancelControls(ctx, tx, e.TaskID); err != nil {
			return err
		}
	case "output", "tool", "user_message":
		if !paired && status != "running" {
			return errors.New("unexpected progress")
		}
	case "approval":
		if (!paired && status != "running") || !protocol.ValidID(e.ApprovalID) || e.ExpiresAt <= 0 {
			return errors.New("invalid approval")
		}
		query := "INSERT INTO task_approvals(task_id,id,can_approve,expires_at,state) VALUES(?,?,?,?,'pending')"
		if paired {
			query += " ON CONFLICT(task_id,id) DO NOTHING"
		}
		if _, err := tx.ExecContext(ctx, query,
			e.TaskID, e.ApprovalID, e.CanApprove, e.ExpiresAt); err != nil {
			return err
		}
	case "approval_closed":
		if !protocol.ValidID(e.ApprovalID) {
			return errors.New("invalid approval ID")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE task_approvals SET state='closed' WHERE task_id=? AND id=?", e.TaskID, e.ApprovalID); err != nil {
			return err
		}
	case "control_result":
		if !protocol.ValidID(e.ControlID) {
			return errors.New("invalid control ID")
		}
		res, err := tx.ExecContext(ctx, "UPDATE task_controls SET state='done' WHERE task_id=? AND id=? AND (state='sent' OR (? AND state='queued'))", e.TaskID, e.ControlID, paired)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 && !paired {
			return errors.New("unknown control result")
		}
	default:
		return errors.New("unknown task event")
	}
	if next != "" && (!paired || taskProgress(next) > taskProgress(status)) {
		if paired && taskInProgress(next) {
			if err := moveAsidePairTasks(ctx, tx, device, e.TaskID); err != nil {
				return err
			}
		}
		if err := setTaskStatus(ctx, tx, e.TaskID, next); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, "UPDATE tasks SET updated_at=MAX(updated_at,?) WHERE id=?", e.CreatedAt, e.TaskID); err != nil {
		return err
	}
	return appendEvent(ctx, tx, e)
}

func takeDispatchMode(ctx context.Context, tx *sql.Tx, device string, allowNew, paired bool, worker protocol.Message) (*protocol.Dispatch, error) {
	var id string
	err := tx.QueryRowContext(ctx, "SELECT id FROM tasks WHERE device_id=? AND status IN ('dispatching','claimed','running')", device).Scan(&id)
	if err == nil {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT body FROM task_controls WHERE task_id=? AND state='queued'
			AND NOT EXISTS (SELECT 1 FROM task_controls AS stop WHERE stop.task_id=task_controls.task_id
				AND stop.kind='stop' AND stop.state IN ('sent','done'))
			ORDER BY CASE kind WHEN 'stop' THEN 0 ELSE 1 END,rowid LIMIT 1`, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var c protocol.Control
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE task_controls SET state='sent' WHERE task_id=? AND id=?", id, c.ID); err != nil {
			return nil, err
		}
		return &protocol.Dispatch{TaskID: id, Control: &c}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if !allowNew {
		return nil, nil
	}
	var msg protocol.Dispatch
	workflows := worker.WorkflowTasks
	ready := ""
	if paired {
		// A replica may have received the task before its model selection.
		ready = " AND EXISTS(SELECT 1 FROM task_execution WHERE task_id=tasks.id) AND EXISTS(SELECT 1" + queuedEvent + ")"
	}
	if !worker.SharedStages {
		ready += " AND NOT EXISTS(SELECT 1 FROM share_tasks a WHERE a.task=tasks.id AND json_array_length(a.options,'$.Stages')>0)"
	}
	if !worker.SharedTurns {
		ready += " AND NOT EXISTS(SELECT 1 FROM share_tasks a WHERE a.task=tasks.id AND json_extract(a.options,'$.Turn')>0)"
	}
	if paired && !worker.SharedTasks {
		ready += " AND NOT (length(id)=50 AND substr(id,1,7)='member-')"
	}
	if paired || !workflows {
		// Also exclude reserved IDs while a workflow_steps row is in transit.
		ready += " AND (length(tasks.id)<>46 OR substr(tasks.id,1,3)<>'wf-'"
		if workflows {
			ready += " OR " + pairedWorkflowReady
		}
		ready += ")"
	}
	if !workflows {
		ready += " AND NOT EXISTS(SELECT 1 FROM workflow_steps WHERE task_id=tasks.id)"
	}
	err = tx.QueryRowContext(ctx, "SELECT id,project_id,prompt,"+taskExecutionAgent+taskModelColumns+" FROM tasks WHERE device_id=? AND status='queued'"+ready+" ORDER BY created_at,id LIMIT 1", device).
		Scan(&msg.TaskID, &msg.ProjectID, &msg.Prompt, &msg.Agent, &msg.Model, &msg.ReasoningEffort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if workflows {
		msg.Workflow, err = workflowCheckout(ctx, tx, msg.TaskID)
		if err != nil {
			return nil, err
		}
	}
	var allowed bool
	detail := "执行电脑当前无法启动所选 Agent"
	model := workflowModel{msg.Model, msg.ReasoningEffort}
	if msg.Workflow != nil {
		allowed, err = workflowAssignment(ctx, tx, msg.TaskID)
		detail = "workflow_assignment_unavailable"
		if msg.Workflow.Slot != "" {
			model = workflowModel{msg.Workflow.Model, msg.Workflow.ReasoningEffort}
		}
	} else if msg.Model != "" && !worker.TaskModels {
		// Older Workers ignore the optional model fields. Never run with another model.
		allowed, detail = false, errWorkflowWorker.Error()
	} else {
		allowed, err = deviceCanDispatch(ctx, tx, device, msg.Agent)
	}
	if protocol.MemberTask(msg.TaskID) && (!worker.SharedTasks || !loadAssignment(ctx, tx, &msg)) {
		allowed = false
		detail = "Worker 版本不支持共享或授权已变更"
	}
	if !protocol.MemberTask(msg.TaskID) && !loadBotTicket(ctx, tx, &msg) || msg.Bot != nil && !worker.BotDispatch {
		allowed = false
		detail = "Bot 配置已变化或 Worker 版本不支持 Bot"
	}
	if err == nil && allowed && model.Model != "" {
		err = checkWorkflowModel(ctx, tx, device, msg.Agent, model)
		if errors.Is(err, errWorkflowWorker) {
			return nil, nil // Wait for the reconnected Worker's inventory.
		}
		if errors.Is(err, errWorkflowModel) {
			allowed, err, detail = false, nil, errWorkflowModel.Error()
		}
	}
	if err != nil {
		return nil, err
	}
	if !allowed {
		if err := setTaskStatus(ctx, tx, msg.TaskID, "failed"); err != nil {
			return nil, err
		}
		if err = appendEvent(ctx, tx, protocol.Event{TaskID: msg.TaskID, Kind: "failed", Text: detail}); err != nil {
			return nil, err
		}
		if msg.Workflow != nil && msg.Workflow.Slot != "" {
			if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status='skipped',updated_at=? WHERE status='pending' AND id IN (SELECT task_id FROM workflow_steps WHERE run_id=?)`, time.Now().UnixMilli(), msg.Workflow.RunID); err != nil {
				return nil, err
			}
			return nil, refreshWorkflowStatus(ctx, tx, msg.Workflow.RunID, time.Now().UnixMilli())
		}
		return nil, nil
	}
	if err := setTaskStatus(ctx, tx, msg.TaskID, "dispatching"); err != nil {
		return nil, err
	}
	return &msg, nil
}

func queryIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func interruptActive(ctx context.Context, tx *sql.Tx, device string) error {
	ids, err := queryIDs(ctx, tx, "SELECT id FROM tasks WHERE (?='' OR device_id=?) AND status IN ('dispatching','claimed','running')", device, device)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := markTaskUnknown(ctx, tx, id, "Worker connection ended before a terminal result was confirmed"); err != nil {
			return err
		}
	}
	return nil
}

func markTaskUnknown(ctx context.Context, tx *sql.Tx, id, detail string) error {
	if err := setTaskStatus(ctx, tx, id, "unknown"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE task_approvals SET state='closed' WHERE task_id=?", id); err != nil {
		return err
	}
	if err := cancelControls(ctx, tx, id); err != nil {
		return err
	}
	return appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: "unknown", Text: detail})
}

func cancelControls(ctx context.Context, tx *sql.Tx, id string) error {
	controls, err := queryIDs(ctx, tx, "SELECT id FROM task_controls WHERE task_id=? AND state IN ('queued','sent')", id)
	if err != nil || len(controls) == 0 {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE task_controls SET state='canceled' WHERE task_id=? AND state IN ('queued','sent')", id); err != nil {
		return err
	}
	for _, control := range controls {
		if err := appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: "control_result", ControlID: control, Text: "Task ended before the control was confirmed"}); err != nil {
			return err
		}
	}
	return nil
}

func cancelRevokedQueue(ctx context.Context, tx *sql.Tx, device string) error {
	ids, err := queryIDs(ctx, tx, "SELECT id FROM tasks WHERE device_id=? AND status='queued'", device)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := setTaskStatus(ctx, tx, id, "stopped"); err != nil {
			return err
		}
		if err := appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: "stopped", Text: "Device was revoked before the task started"}); err != nil {
			return err
		}
	}
	return nil
}
