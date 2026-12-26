package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"agenttether/internal/protocol"
)

// List only usable Bot identities. Instructions and owner workspace profiles
// never belong in a member catalog.
func (s *Server) memberBots(w http.ResponseWriter, r *http.Request, ws *memberWorkspace) {
	if !ws.member.Grant.has("useBot") || !ws.member.Grant.has("create") {
		denyMember(w, r)
		return
	}
	rows, err := s.reader().QueryContext(r.Context(), "SELECT spec FROM workflow_bots ORDER BY id")
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	result := []workflowBot{}
	for rows.Next() {
		var raw string
		var b workflowBot
		if err := rows.Scan(&raw); err != nil {
			internalError(w, err)
			return
		}
		if json.Unmarshal([]byte(raw), &b) != nil || !ws.member.Grant.on(b.DeviceID).has("useBot") {
			continue
		}
		for _, d := range ws.devices {
			if d.ID == b.DeviceID && len(d.Projects) > 0 && d.DispatchAgents != nil && slices.Contains(*d.DispatchAgents, b.Agent) {
				result = append(result, workflowBot{ID: b.ID, Name: b.Name, DeviceID: b.DeviceID, Agent: b.Agent, Role: b.Role, Model: b.Model, ReasoningEffort: b.ReasoningEffort})
			}
		}
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, 200, result)
}

type memberStage struct {
	BotID      string `json:"botId,omitempty"`
	Role       string `json:"role,omitempty"`
	Assignment string `json:"assignment,omitempty"`
}

var errMemberPlan = errors.New("无权使用此 Bot 或编排配置无效")

func memberPlan(ctx context.Context, tx *sql.Tx, g grant, o sharedOptions) ([]protocol.SharedStage, error) {
	if len(o.Stages) == 0 {
		return nil, nil
	}
	if len(o.Stages) > 16 || len(o.Stages) > 1 && !g.has("orchestrate") {
		return nil, errMemberPlan
	}
	steps := make([]protocol.SharedStage, 0, len(o.Stages))
	for _, step := range o.Stages {
		if len(step.Assignment) > 500 {
			return nil, errMemberPlan
		}
		var b workflowBot
		var revision string
		if step.BotID != "" {
			var spec string
			if !g.has("useBot") || step.Role != "" || !protocol.ValidID(step.BotID) ||
				tx.QueryRowContext(ctx, "SELECT spec FROM workflow_bots WHERE id=? AND device_id=?", step.BotID, o.Device).Scan(&spec) != nil ||
				json.Unmarshal([]byte(spec), &b) != nil || b.ID != step.BotID || b.DeviceID != o.Device || b.Agent != o.Agent {
				return nil, errMemberPlan
			}
			revision = memberDigest(spec)
			if b.Model != "" && checkWorkflowModel(ctx, tx, o.Device, o.Agent, workflowModel{b.Model, b.ReasoningEffort}) != nil {
				return nil, errMemberPlan
			}
		} else {
			if !g.has("orchestrate") || !protocol.ValidWorkflowRole(step.Role) {
				return nil, errMemberPlan
			}
			b.Name, b.Role = step.Role, step.Role
		}
		instructions := botInstructions(b, step.Assignment)
		if len(instructions)+len(o.Prompt)+128 > protocol.MaxPrompt {
			return nil, errMemberPlan
		}
		steps = append(steps, protocol.SharedStage{BotID: b.ID, BotRevision: revision, Name: b.Name, Instructions: strings.TrimSpace(instructions), Model: b.Model, ReasoningEffort: b.ReasoningEffort})
	}
	return steps, nil
}
