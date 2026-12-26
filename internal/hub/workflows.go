package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const workflowSchema = `
CREATE TABLE IF NOT EXISTS workflow_parts(
 task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 part INTEGER NOT NULL, parts INTEGER NOT NULL, base TEXT NOT NULL, commit_id TEXT NOT NULL,digest TEXT NOT NULL,content BLOB NOT NULL,
 PRIMARY KEY(task_id,part)
);
CREATE TABLE IF NOT EXISTS workflow_agents (
 device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
 models TEXT NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS workflow_profiles (
 space_id TEXT NOT NULL, device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
 project_id TEXT NOT NULL,repository TEXT NOT NULL,spec TEXT NOT NULL,
 PRIMARY KEY(space_id,device_id,project_id,repository)
);

CREATE TABLE IF NOT EXISTS device_workflow_tasks (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS device_bot_dispatch (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS workflow_bots (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL REFERENCES devices(id),
	role TEXT NOT NULL,
	spec TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workflow_runs (
	id TEXT PRIMARY KEY,
	space_id TEXT NOT NULL,
	request TEXT NOT NULL,
	title TEXT NOT NULL,
	status TEXT NOT NULL,
	base TEXT NOT NULL DEFAULT '',
	candidate TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS workflow_previous ON workflow_runs(json_extract(request,'$.revision.previous'));
CREATE TABLE IF NOT EXISTS workflow_steps (
	run_id TEXT NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
	role TEXT NOT NULL,
	task_id TEXT NOT NULL UNIQUE REFERENCES tasks(id),
	bot_name TEXT NOT NULL,
	checkout TEXT NOT NULL,
	checked_commit TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(run_id,role)
);
CREATE TABLE IF NOT EXISTS workflow_bundles (
	run_id TEXT PRIMARY KEY REFERENCES workflow_runs(id) ON DELETE CASCADE,
	base TEXT NOT NULL,
	commit_id TEXT NOT NULL,
	digest TEXT NOT NULL,
	content BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS workflow_project_locations (
	source_device TEXT NOT NULL,
	source_project TEXT NOT NULL,
	source_repository TEXT NOT NULL,
	device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	project_id TEXT NOT NULL,
	repository TEXT NOT NULL,
	PRIMARY KEY(source_device,source_project,source_repository,device_id)
);
CREATE INDEX IF NOT EXISTS workflow_runs_for_acceptance ON workflow_runs(updated_at DESC,id)
	WHERE status='completed' AND candidate<>'';
CREATE INDEX IF NOT EXISTS workflow_decision_by_task ON task_events(task_id)
	WHERE json_extract(body,'$.id')='` + workflowDecisionEventID + `';
`

var workflowRoles = [...]string{protocol.WorkflowDevelop, protocol.WorkflowReview, protocol.WorkflowRegression}

type workflowBot struct {
	Memory          string `json:"memory,omitempty"`
	ID              string `json:"id"`
	DeviceID        string `json:"deviceId"`
	Role            string `json:"role"`
	Name            string `json:"name"`
	Agent           string `json:"agent"`
	Specialty       string `json:"specialty,omitempty"`
	Skills          string `json:"skills,omitempty"`
	RolePrompt      string `json:"rolePrompt,omitempty"`
	Instructions    string `json:"instructions,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

type workflowSelection struct {
	Role       string `json:"role,omitempty"`
	Stage      int    `json:"stage,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"reasoningEffort,omitempty"`
	Assignment string `json:"assignment,omitempty"`
	Partial    bool   `json:"partial,omitempty"`
	Pre        bool   `json:"pre,omitempty"`
	System     string `json:"system,omitempty"`
	BotID      string `json:"botId"`
	DeviceID   string `json:"deviceId"`
	ProjectID  string `json:"projectId"`
	Repository string `json:"repository,omitempty"`
}

type workflowRequest struct {
	Version      int                     `json:"version,omitempty"`
	Retries      int                     `json:"retries,omitempty"`
	Round        int                     `json:"round,omitempty"`
	Instructions string                  `json:"instructions,omitempty"`
	Skills       string                  `json:"skills,omitempty"`
	Template     string                  `json:"template,omitempty"`
	ID           string                  `json:"id"`
	SpaceID      string                  `json:"spaceId"`
	Prompt       string                  `json:"prompt"`
	Module       string                  `json:"module,omitempty"`
	BaseRef      string                  `json:"baseRef"`
	Steps        []workflowSelection     `json:"steps"`
	Revision     *workflowRevisionSource `json:"revision,omitempty"`
}

type workflowStep struct {
	Stage         int    `json:"stage,omitempty"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"reasoningEffort,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
	Started       int64  `json:"started,omitempty"`
	Updated       int64  `json:"updated,omitempty"`
	Pre           bool   `json:"-"`
	Partial       bool   `json:"-"`
	Role          string `json:"role"`
	TaskID        string `json:"taskId"`
	SessionID     string `json:"sessionId"`
	Bot           string `json:"bot"`
	Agent         string `json:"agent"`
	DeviceID      string `json:"deviceId"`
	Device        string `json:"device"`
	Project       string `json:"project"`
	Repository    string `json:"repository,omitempty"`
	Status        string `json:"status"`
	CheckedCommit string `json:"checkedCommit,omitempty"`
	Detail        string `json:"detail,omitempty"`
	Preview       string `json:"preview,omitempty"`
	Online        bool   `json:"online"`
}

type workflowRun struct {
	Round           int                 `json:"round,omitempty"`
	Next            string              `json:"next,omitempty"`
	Plan            *workflowRequest    `json:"plan,omitempty"`
	Expected        int                 `json:"-"`
	ID              string              `json:"id"`
	SessionID       string              `json:"sessionId"`
	SpaceID         string              `json:"spaceId"`
	Status          string              `json:"status"`
	Prompt          string              `json:"prompt"`
	Module          string              `json:"module,omitempty"`
	BaseRef         string              `json:"baseRef"`
	Base            string              `json:"base,omitempty"`
	Candidate       string              `json:"candidate,omitempty"`
	Steps           []workflowStep      `json:"steps"`
	PeerSyncPending bool                `json:"peerSyncPending,omitempty"`
	RevisionOf      string              `json:"revisionOf,omitempty"`
	Acceptance      *workflowAcceptance `json:"acceptance,omitempty"`
}

type workflowQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var errWorkflowProject = errors.New("workflow_project_unavailable")
var errWorkflowWorker = errors.New("workflow_worker_unavailable")
var errWorkflowBot = errors.New("workflow_bot_changed")

func (s *Server) workflowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/app/workflow-models", s.operator(s.workflowModels))
	mux.HandleFunc("GET /v1/app/workflow-profile", s.operator(s.workflowProfile))
	mux.HandleFunc("PUT /v1/app/workflow-profile", s.operator(s.workflowProfile))
	mux.HandleFunc("GET /v1/app/workflow-bots", s.operator(s.listWorkflowBots))
	mux.HandleFunc("PUT /v1/app/workflow-bots/{id}", s.operator(s.saveWorkflowBot))
	mux.HandleFunc("DELETE /v1/app/workflow-bots/{id}", s.operator(s.removeWorkflowBot))
	mux.HandleFunc("GET /v1/app/bot-rules", s.operator(s.botRules))
	mux.HandleFunc("PUT /v1/app/bot-rules", s.operator(s.botRules))
	mux.HandleFunc("POST /v1/app/bot-match", s.operator(func(w http.ResponseWriter, r *http.Request) { s.botMatch(w, r, nil) }))
	mux.HandleFunc("GET /v1/workers/bot-requests/{id}", s.resolveBotRequest)
	mux.HandleFunc("GET /v1/app/workflow-project-locations", s.operator(s.workflowLocations))
	mux.HandleFunc("POST /v1/app/workflows", s.operator(s.createWorkflow))
	mux.HandleFunc("GET /v1/app/workflows/{id}", s.dashboardRead(s.getWorkflow))
	mux.HandleFunc("GET /v1/app/workflow-acceptances", s.dashboardRead(s.listWorkflowAcceptances))
	mux.HandleFunc("POST /v1/app/workflows/{id}/acceptance", s.operator(s.decideWorkflowAcceptance))
}

func (s *Server) listWorkflowBots(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT b.spec FROM workflow_bots b JOIN devices d ON d.id=b.device_id
		WHERE d.revoked=0 AND (?='' OR `+deviceSpaceSQL("d.id")+`=?) ORDER BY b.id`, space, space)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	bots := []json.RawMessage{}
	for rows.Next() {
		var spec string
		if err := rows.Scan(&spec); err != nil {
			internalError(w, err)
			return
		}
		bots = append(bots, json.RawMessage(spec))
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, bots)
}

func (s *Server) saveWorkflowBot(w http.ResponseWriter, r *http.Request) {
	if !s.workflowsEnabled() {
		fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		return
	}
	var bot workflowBot
	if !readRequest(w, r, &bot) {
		return
	}
	if bot.ID != r.PathValue("id") || !protocol.ValidID(bot.ID) || !protocol.ValidDeviceID(bot.DeviceID) ||
		!protocol.ValidName(bot.Name) || !validBotRole(bot.Role) || !protocol.ValidDispatchAgent(bot.Agent) ||
		len(bot.Memory) > 3000 || !validBotSkills(bot.Skills) ||
		len(bot.Specialty) > 300 || len(bot.Skills) > 500 || len(bot.RolePrompt) > 1600 || len(bot.Instructions) > 2000 || (bot.Model != "" && !validWorkflowModel(bot.Agent, workflowModel{bot.Model, bot.ReasoningEffort})) ||
		(bot.ReasoningEffort != "" && (bot.Model == "" || bot.Agent != protocol.AgentCodex || !protocol.ValidCodexReasoningEffort(bot.ReasoningEffort))) {
		fail(w, http.StatusBadRequest, "workflow_bot_invalid")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if err := workflowDevice(ctx, tx, bot.DeviceID, "", bot.Agent); err != nil {
		workflowError(w, err)
		return
	}
	body, err := json.Marshal(bot)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO workflow_bots(id,device_id,role,spec) VALUES(?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET device_id=excluded.device_id,role=excluded.role,spec=excluded.spec`, bot.ID, bot.DeviceID, bot.Role, string(body))
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, bot)
}

func (s *Server) removeWorkflowBot(w http.ResponseWriter, r *http.Request) {
	if !s.workflowsEnabled() {
		fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		return
	}
	if !protocol.ValidID(r.PathValue("id")) {
		fail(w, http.StatusBadRequest, "workflow_bot_invalid")
		return
	}
	if _, err := s.db.ExecContext(r.Context(), "DELETE FROM workflow_bots WHERE id=?", r.PathValue("id")); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func workflowDevice(ctx context.Context, tx *sql.Tx, device, space, agent string) error {
	var authorized bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM devices d
		JOIN device_workflow_tasks capable ON capable.device_id=d.id
		WHERE d.id=?1 AND d.revoked=0 AND (?2='' OR `+deviceSpaceSQL("d.id")+`=?2))`, device, space).Scan(&authorized)
	if err != nil {
		return err
	}
	if !authorized {
		return errWorkflowWorker
	}
	supported, err := deviceCanDispatch(ctx, tx, device, agent)
	if err == nil && !supported {
		return errWorkflowWorker
	}
	return err
}

func workflowProject(ctx context.Context, db workflowQuery, device, project string) (string, error) {
	var workspace string
	err := db.QueryRowContext(ctx, `SELECT json_extract(p.value,'$.name') FROM devices d,json_each(d.projects) p
		WHERE d.id=? AND d.revoked=0 AND json_extract(p.value,'$.id')=? AND COALESCE(json_extract(p.value,'$.observeOnly'),0)=0`,
		device, project).Scan(&workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errWorkflowProject
	}
	return workspace, err
}

func workflowError(w http.ResponseWriter, err error) {
	if errors.Is(err, errWorkflowModel) || errors.Is(err, errWorkflowProject) || errors.Is(err, errWorkflowWorker) || errors.Is(err, errWorkflowBot) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	internalError(w, err)
}

func (s *Server) workflowLocations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	device, project, repository, space := q.Get("deviceId"), q.Get("projectId"), q.Get("repository"), q.Get("space")
	if !protocol.ValidDeviceID(device) || !protocol.ValidID(project) || project == protocol.DefaultWorkspaceID ||
		!protocol.ValidWorkflowPath(repository) || !validSpace(space) {
		fail(w, http.StatusBadRequest, "workflow_invalid")
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT m.device_id,m.project_id,m.repository FROM workflow_project_locations m
		JOIN devices d ON d.id=m.device_id JOIN devices source ON source.id=m.source_device
		WHERE source_device=?1 AND source_project=?2 AND source_repository=?3
		AND source.revoked=0 AND d.revoked=0 AND `+deviceSpaceSQL("d.id")+`=?4 AND `+deviceSpaceSQL("source.id")+`=?4`,
		device, project, repository, space)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	locations := []workflowSelection{}
	for rows.Next() {
		var location workflowSelection
		if err := rows.Scan(&location.DeviceID, &location.ProjectID, &location.Repository); err != nil {
			internalError(w, err)
			return
		}
		locations = append(locations, location)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, locations)
}

func (s *Server) createWorkflow(w http.ResponseWriter, r *http.Request) {
	if !s.workflowsEnabled() {
		fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		return
	}
	var input workflowRequest
	if !readRequest(w, r, &input) {
		return
	}
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.BaseRef == "" {
		input.BaseRef = "HEAD"
	}
	if !protocol.ValidID(input.ID) || !validSpace(input.SpaceID) || input.Revision != nil || input.Prompt == "" || len(input.Prompt) > 3800 ||
		!prepareTeamPlan(&input) || !protocol.ValidWorkflowRef(input.BaseRef) || !protocol.ValidWorkflowPath(input.Module) {
		fail(w, http.StatusBadRequest, "workflow_invalid")
		return
	}
	for _, step := range input.Steps {
		if !protocol.ValidID(step.BotID) || !protocol.ValidDeviceID(step.DeviceID) || !protocol.ValidID(step.ProjectID) ||
			step.ProjectID == protocol.DefaultWorkspaceID || !protocol.ValidWorkflowPath(step.Repository) {
			fail(w, http.StatusBadRequest, "workflow_invalid")
			return
		}
	}
	body, err := json.Marshal(input)
	if err != nil {
		internalError(w, err)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var saved string
	err = tx.QueryRowContext(ctx, "SELECT request FROM workflow_runs WHERE id=?", input.ID).Scan(&saved)
	if err == nil {
		if saved != string(body) {
			fail(w, http.StatusConflict, "workflow_id_conflict")
			return
		}
		_ = tx.Rollback()
		s.writeWorkflow(w, r, input.ID, http.StatusOK)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	// Only the originating node may materialize a new plan. The other node
	// can serve the same request once the immutable snapshot has arrived.
	if !s.ownsWorkflow(input.ID) {
		fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
		return
	}
	if err := activeSpace(ctx, tx, input.SpaceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusNotFound, "space_not_found")
		} else {
			internalError(w, err)
		}
		return
	}
	now := time.Now().UnixMilli()
	titleRunes := []rune(input.Prompt)
	title := string(titleRunes[:min(90, len(titleRunes))])
	if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_runs(id,space_id,request,title,status,created_at,updated_at)
		VALUES(?,?,?,?,'queued',?,?)`, input.ID, input.SpaceID, string(body), title, now, now); err != nil {
		internalError(w, err)
		return
	}
	if input.Version == 2 && !s.teamEnabled() {
		fail(w, 503, "workflow_pair_sync_pending")
		return
	}
	for i, step := range input.Steps {
		role := step.Role
		if input.Version == 0 {
			role = workflowRoles[i]
		}
		if err := insertWorkflowStep(ctx, tx, input, input.Steps[i], role, i, now); err != nil {
			workflowError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	s.writeWorkflow(w, r, input.ID, http.StatusCreated)
}

func insertWorkflowStep(ctx context.Context, tx *sql.Tx, input workflowRequest, selection workflowSelection, role string, index int, now int64) error {
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT spec FROM workflow_bots WHERE id=? AND role=? AND device_id=?",
		selection.BotID, role, selection.DeviceID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return errWorkflowBot
	}
	if err != nil {
		return err
	}
	var bot workflowBot
	if err := json.Unmarshal([]byte(raw), &bot); err != nil {
		return err
	}
	if err := workflowDevice(ctx, tx, bot.DeviceID, input.SpaceID, bot.Agent); err != nil {
		return err
	}
	workspace, err := workflowProject(ctx, tx, bot.DeviceID, selection.ProjectID)
	if err != nil {
		return err
	}
	checkout := protocol.WorkflowTask{RunID: input.ID, Role: role, Repository: selection.Repository, Module: input.Module,
		Model: bot.Model, ReasoningEffort: bot.ReasoningEffort}
	if role == protocol.WorkflowDevelop {
		checkout.BaseRef = input.BaseRef
	}
	task := protocol.Task{DeviceID: bot.DeviceID, ProjectID: selection.ProjectID, Agent: bot.Agent,
		Prompt: strings.TrimSpace(input.Prompt + "\n\n" + bot.Instructions)}
	if input.Version == 2 {
		if bot.Agent != selection.Agent {
			return errWorkflowBot
		}
		if err := checkWorkflowModel(ctx, tx, bot.DeviceID, bot.Agent, workflowModel{selection.Model, selection.Effort}); err != nil {
			return err
		}
		checkout.Slot = fmt.Sprintf("s%03d", index)
		checkout.Stage, checkout.Pre, checkout.Partial = selection.Stage, selection.Pre, selection.Partial
		checkout.Model, checkout.ReasoningEffort = selection.Model, selection.Effort
		checkout.BaseRef = ""
		task.Prompt = teamPrompt(input, selection, bot)
		if len(task.Prompt) > protocol.MaxPrompt-maxWorkflowFeedback-160 {
			return errWorkflowBot
		}
		switch selection.System {
		case "prepare":
			checkout.Seed = true
			checkout.Role = "prepare"
			checkout.BaseRef = input.BaseRef
			bot.Name = "Git"
			task.Prompt = "核对仓库和基线"
		case "integrate":
			bot.Name = "Git"
			task.Prompt = "整合开发成果"
		}
		if selection.System != "" {
			checkout.Model = ""
			checkout.ReasoningEffort = ""
		}
	}
	if err := insertWorkflowTask(ctx, tx, checkout, task, bot.Name, workspace, now); err != nil {
		return err
	}
	source := input.Steps[0]
	if source.DeviceID == bot.DeviceID {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO workflow_project_locations(source_device,source_project,source_repository,device_id,project_id,repository)
		VALUES(?,?,?,?,?,?) ON CONFLICT(source_device,source_project,source_repository,device_id) DO UPDATE
		SET project_id=excluded.project_id,repository=excluded.repository`,
		source.DeviceID, source.ProjectID, source.Repository, bot.DeviceID, selection.ProjectID, selection.Repository)
	return err
}

func insertWorkflowTask(ctx context.Context, tx *sql.Tx, checkout protocol.WorkflowTask, task protocol.Task, botName, workspace string, now int64) error {
	status := "pending"
	slot := checkout.Role
	if checkout.Slot != "" {
		slot = checkout.Slot
	}
	if checkout.Seed || (checkout.Slot == "" && checkout.Role == protocol.WorkflowDevelop) {
		status = "queued"
	}
	hash := sha256.Sum256([]byte(checkout.RunID + "\x00" + slot))
	id := "wf-" + protocol.Encode(hash[:])
	if _, err := tx.ExecContext(ctx, "INSERT INTO tasks("+taskColumns+") VALUES(?,?,?,?,?,?,?)",
		id, task.DeviceID, task.ProjectID, task.Prompt, status, now, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO task_execution(task_id,agent,workspace) VALUES(?,?,?)", id, task.Agent, workspace); err != nil {
		return err
	}
	raw, err := json.Marshal(checkout)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_steps(run_id,role,task_id,bot_name,checkout) VALUES(?,?,?,?,?)",
		checkout.RunID, slot, id, botName, string(raw)); err != nil {
		return err
	}
	if status == "queued" {
		return appendEvent(ctx, tx, protocol.Event{TaskID: id, Kind: status, CreatedAt: now})
	}
	return nil
}

func (s *Server) getWorkflow(w http.ResponseWriter, r *http.Request) {
	s.writeWorkflow(w, r, r.PathValue("id"), http.StatusOK)
}

func (s *Server) writeWorkflow(w http.ResponseWriter, r *http.Request, id string, status int) {
	if !protocol.ValidID(id) {
		fail(w, http.StatusNotFound, "workflow_not_found")
		return
	}
	run, err := s.readWorkflow(r.Context(), id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "workflow_not_found")
	case err != nil:
		internalError(w, err)
	case s.cluster != nil && len(run.Steps) != run.Expected:
		fail(w, http.StatusServiceUnavailable, "workflow_pair_sync_pending")
	default:
		write(w, status, run)
	}
}

func (s *Server) readWorkflow(ctx context.Context, id string) (workflowRun, error) {
	run := workflowRun{ID: id, SessionID: "w-" + id, Steps: []workflowStep{}}
	tx, err := s.sessionReader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return run, err
	}
	defer tx.Rollback()
	var plan string
	err = tx.QueryRowContext(ctx, `SELECT request,space_id,status,base,candidate,
		json_extract(request,'$.prompt'),COALESCE(json_extract(request,'$.module'),''),json_extract(request,'$.baseRef'),
		COALESCE(json_extract(request,'$.revision.previous'), '')
		FROM workflow_runs WHERE id=?`, id).Scan(&plan, &run.SpaceID, &run.Status, &run.Base, &run.Candidate, &run.Prompt, &run.Module, &run.BaseRef, &run.RevisionOf)
	if err != nil {
		return run, err
	}
	var req workflowRequest
	if err := json.Unmarshal([]byte(plan), &req); err != nil {
		return run, err
	}
	run.Expected = len(req.Steps)
	if req.Version == 2 {
		run.Plan = &req
		run.Round = req.Round + 1
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT id FROM workflow_runs WHERE json_extract(request,'$.revision.previous')=? LIMIT 1),'')`, id).Scan(&run.Next); err != nil {
			return run, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.checkout,t.prompt,t.updated_at,COALESCE((SELECT MIN(json_extract(body,'$.createdAt')) FROM task_events WHERE task_id=t.id AND json_extract(body,'$.kind')='running'),0),t.id,s.bot_name,x.agent,t.device_id,d.name,x.workspace,
		COALESCE(json_extract(s.checkout,'$.repository'),''),t.status,s.checked_commit,
		COALESCE((SELECT json_extract(e.body,'$.text') FROM task_events e
			WHERE e.task_id=t.id AND json_extract(e.body,'$.kind') IN ('failed','stopped','unknown') ORDER BY seq DESC LIMIT 1),''),
		`+workflowOutputSQL+`
		FROM workflow_steps s JOIN tasks t ON t.id=s.task_id JOIN task_execution x ON x.task_id=t.id JOIN devices d ON d.id=t.device_id
		WHERE s.run_id=? ORDER BY CASE s.role WHEN 'develop' THEN 1 WHEN 'review' THEN 2 ELSE 3 END,s.role`, id)
	if err != nil {
		return run, err
	}
	defer rows.Close()
	for rows.Next() {
		var step workflowStep
		var raw string
		if err := rows.Scan(&raw, &step.Prompt, &step.Updated, &step.Started, &step.TaskID, &step.Bot, &step.Agent, &step.DeviceID, &step.Device, &step.Project,
			&step.Repository, &step.Status, &step.CheckedCommit, &step.Detail, &step.Preview); err != nil {
			return run, err
		}
		var cfg protocol.WorkflowTask
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return run, err
		}
		step.Role, step.Pre, step.Partial, step.Stage, step.Model, step.Effort = cfg.Role, cfg.Pre, cfg.Partial, cfg.Stage, cfg.Model, cfg.ReasoningEffort
		if cfg.Merge != "" {
			step.Role = "integrate"
		}
		step.Prompt += cfg.Handoff
		step.SessionID = protocol.ManagedSessionID(step.TaskID)
		step.Preview = workflowEvidence(step.Preview)
		if preview := []rune(step.Preview); len(preview) > 640 {
			step.Preview = string(preview[:640])
		}
		run.Steps = append(run.Steps, step)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return run, err
	}
	if run.Status == "completed" && protocol.ValidWorkflowCommit(run.Candidate) && len(run.Steps) == run.Expected {
		verified := true
		for _, step := range run.Steps {
			verified = verified && step.Status == "completed" && (step.CheckedCommit == run.Candidate || step.Pre && step.CheckedCommit == run.Base || step.Partial && protocol.ValidWorkflowCommit(step.CheckedCommit))
		}
		if verified {
			decision, err := readWorkflowAcceptance(ctx, tx, run.Steps[0].TaskID, run.Candidate)
			if err != nil {
				return run, err
			}
			decision.Writable = decision.Decision == "" && s.ownsWorkflow(id) && s.workflowsEnabled()
			run.Acceptance = &decision
		}
	}
	if err := tx.Commit(); err != nil {
		return run, err
	}
	if c := s.cluster; c != nil {
		run.PeerSyncPending = time.Since(time.UnixMilli(c.lastSync.Load())) > 8*time.Second
	}
	s.mu.Lock()
	for i := range run.Steps {
		id := run.Steps[i].DeviceID
		run.Steps[i].Online = s.online[id] != nil || s.workerOnlineOnPeer(id)
	}
	s.mu.Unlock()
	return run, nil
}
