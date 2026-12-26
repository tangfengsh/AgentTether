package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"agenttether/internal/protocol"
)

type workflowModel struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"reasoningEffort,omitempty"`
}
type workflowProfile struct {
	BotRules     map[string][]botRule     `json:"botRules,omitempty"`
	Space        string                   `json:"spaceId"`
	Device       string                   `json:"deviceId"`
	Project      string                   `json:"projectId"`
	Repository   string                   `json:"repository,omitempty"`
	Models       map[string]workflowModel `json:"models,omitempty"`
	Instructions string                   `json:"instructions,omitempty"`
	Skills       string                   `json:"skills,omitempty"`
	Template     string                   `json:"template,omitempty"`
	Team         map[string][]string      `json:"team,omitempty"`
	Templates    map[string][]string      `json:"templates,omitempty"`
	Serial       map[string]bool          `json:"serial,omitempty"`
	Retries      int                      `json:"retries"`
}

func (s *Server) teamEnabled() bool { return s.cluster == nil || s.cluster.peerTeams.Load() }

func (s *Server) workflowProfile(w http.ResponseWriter, r *http.Request) {
	if !s.teamEnabled() {
		fail(w, 503, "workflow_pair_sync_pending")
		return
	}
	ctx := r.Context()
	var p workflowProfile
	if r.Method == "GET" {
		q := r.URL.Query()
		p = workflowProfile{Space: q.Get("space"), Device: q.Get("deviceId"), Project: q.Get("projectId"), Repository: q.Get("repository"), Retries: 3}
	} else {
		if !readRequest(w, r, &p) {
			return
		}
		// Matching rules are managed and validated only by the bot-rules API.
		p.BotRules = nil
	}
	valid := validSpace(p.Space) && protocol.ValidDeviceID(p.Device) && protocol.ValidID(p.Project) && p.Project != protocol.DefaultWorkspaceID && protocol.ValidWorkflowPath(p.Repository) && len(p.Instructions) <= 1200 && len(p.Skills) <= 500 && len(p.Templates) <= 20 && len(p.Template) <= 100 && p.Retries >= 0 && p.Retries <= 3
	for agent, m := range p.Models {
		valid = valid && protocol.ValidDispatchAgent(agent) && validWorkflowModel(agent, m)
	}
	for role, ids := range p.Team {
		valid = valid && protocol.ValidWorkflowRole(role) && len(ids) <= 16
		for _, id := range ids {
			valid = valid && protocol.ValidID(id)
		}
	}
	for key, roles := range p.Templates {
		valid = valid && protocol.ValidName(key) && len(roles) > 0 && len(roles) <= 8
		seen := map[string]bool{}
		for _, role := range roles {
			valid = valid && protocol.ValidWorkflowRole(role) && !seen[role]
			seen[role] = true
		}
	}
	for key := range p.Serial {
		valid = valid && protocol.ValidWorkflowRole(key)
	}
	if !valid {
		fail(w, 400, "workflow_invalid")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err = workflowProject(ctx, tx, p.Device, p.Project); err != nil {
		workflowError(w, err)
		return
	}
	var allowed bool
	if err = tx.QueryRowContext(ctx, "SELECT "+deviceSpaceSQL("d.id")+"=? FROM devices d WHERE id=?", p.Space, p.Device).Scan(&allowed); err != nil || !allowed {
		fail(w, 409, "workflow_project_unavailable")
		return
	}
	saved, err := readWorkflowProfile(ctx, tx, p.Space, p.Device, p.Project, p.Repository)
	if err == nil && r.Method == "GET" {
		p = saved
	} else if err == nil {
		p.BotRules = saved.BotRules
		err = putWorkflowProfile(ctx, tx, p)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	p.BotRules = nil
	write(w, 200, p)
}

func readWorkflowProfile(ctx context.Context, tx *sql.Tx, space, device, project, repo string) (workflowProfile, error) {
	p := workflowProfile{Space: space, Device: device, Project: project, Repository: repo, Retries: 3}
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT spec FROM workflow_profiles WHERE space_id=? AND device_id=? AND project_id=? AND repository=?", space, device, project, repo).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &p)
	}
	return p, err
}

func putWorkflowProfile(ctx context.Context, tx *sql.Tx, p workflowProfile) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO workflow_profiles(space_id,device_id,project_id,repository,spec) VALUES(?,?,?,?,?)
 ON CONFLICT(space_id,device_id,project_id,repository) DO UPDATE SET spec=excluded.spec`, p.Space, p.Device, p.Project, p.Repository, string(raw))
	return err
}

func validWorkflowModel(agent string, m workflowModel) bool {
	if agent == protocol.AgentClaudeCode {
		return protocol.ValidWorkflowModel(m.Model) && m.Model != "default" && m.Effort == ""
	}
	return protocol.ValidCodexModel(m.Model) && (m.Effort == "" || protocol.ValidCodexReasoningEffort(m.Effort))
}

func saveWorkflowAgent(ctx context.Context, tx *sql.Tx, device string, models *[]protocol.CodexModel) error {
	if models == nil {
		return nil
	}
	if len(*models) > 64 {
		return errors.New("invalid Claude models")
	}
	for _, m := range *models {
		if !protocol.ValidName(m.Name) || !validWorkflowModel(protocol.AgentClaudeCode, workflowModel{Model: m.ID}) || len(m.ReasoningEfforts) > 0 || m.DefaultReasoningEffort != "" {
			return errors.New("invalid Claude model")
		}
	}
	data, _ := json.Marshal(models)
	_, err := tx.ExecContext(ctx, `INSERT INTO workflow_agents(device_id,models,updated_at) VALUES(?,?,?)
 ON CONFLICT(device_id) DO UPDATE SET models=excluded.models,updated_at=excluded.updated_at WHERE models<>excluded.models OR updated_at<excluded.updated_at-30000`, device, string(data), time.Now().UnixMilli())
	return err
}

type workflowCatalog map[string][]protocol.CodexModel

func loadWorkflowCatalog(ctx context.Context, tx workflowQuery, device string) (workflowCatalog, error) {
	var codex, claude string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(m.body,'[]'),a.models FROM workflow_agents a LEFT JOIN worker_codex_models m ON m.device_id=a.device_id AND m.updated_at>?1 WHERE a.device_id=?2 AND a.updated_at>?1`, time.Now().Add(-codexModelFreshness).UnixMilli(), device).Scan(&codex, &claude)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errWorkflowWorker
	}
	if err != nil {
		return nil, err
	}
	catalog := workflowCatalog{}
	for agent, raw := range map[string]string{protocol.AgentCodex: codex, protocol.AgentClaudeCode: claude} {
		var models []protocol.CodexModel
		if err = json.Unmarshal([]byte(raw), &models); err != nil {
			return nil, err
		}
		if len(models) > 0 {
			catalog[agent] = models
		}
	}
	return catalog, nil
}
func (s *Server) workflowModels(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	rows, err := s.reader().QueryContext(r.Context(), `SELECT d.id FROM devices d JOIN device_workflow_tasks a ON a.device_id=d.id WHERE d.revoked=0 AND (?='' OR `+deviceSpaceSQL("d.id")+`=?)`, space, space)
	if err != nil {
		internalError(w, err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			internalError(w, err)
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	if rows.Err() != nil {
		internalError(w, rows.Err())
		return
	}
	result := map[string]workflowCatalog{}
	for _, id := range ids {
		catalog, err := loadWorkflowCatalog(r.Context(), s.reader(), id)
		if err == nil {
			result[id] = catalog
		} else if !errors.Is(err, errWorkflowWorker) {
			internalError(w, err)
			return
		}
	}
	write(w, 200, result)
}

var errWorkflowModel = errors.New("workflow_model_unavailable")

func checkWorkflowModel(ctx context.Context, tx workflowQuery, device, agent string, m workflowModel) error {
	catalog, err := loadWorkflowCatalog(ctx, tx, device)
	if err != nil {
		return err
	}
	for _, model := range catalog[agent] {
		if model.ID == m.Model && validWorkflowModel(agent, m) && (m.Effort == "" || slices.Contains(model.ReasoningEfforts, m.Effort)) {
			return nil
		}
	}
	return errWorkflowModel
}
