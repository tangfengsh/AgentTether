package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"agenttether/internal/protocol"
)

func (q botScope) ticket(ctx context.Context, tx *sql.Tx, pick botPick, prompt string, g *grant) (*protocol.BotTicket, error) {
	if g != nil && (!g.has("create") || !g.has("useBot") || !g.has(q.Agent) || !g.project(q.Device, q.Project)) {
		return nil, errMemberPlan
	}
	var capable bool
	if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM device_bot_dispatch WHERE device_id=?)", q.Device).Scan(&capable) != nil || !capable {
		return nil, errors.New("请先升级电脑上的 Worker 再使用 Bot")
	}
	bindings, err := q.bindings(ctx, tx)
	if err != nil {
		return nil, err
	}
	t := &protocol.BotTicket{ID: pick.BotID, Mode: pick.Mode, Space: q.Space, Handoff: (g == nil || g.has("orchestrate")) && len(bindings.roles()) > 0}
	if pick.Mode != "role" && pick.Role != "" || pick.Mode != "auto" && pick.ExpectedMode != "" {
		return nil, errBotChanged
	}
	switch pick.Mode {
	case "role":
		// A native Skill can request a role through the existing authenticated
		// dispatch API without copying Bot IDs into project scripts.
		if !protocol.ValidID(pick.Role) || pick.BotID != "" {
			return nil, errBotChanged
		}
		match := bindings.match("", pick.Role)
		if match.BotID == "" || match.Mode == "stay" {
			return nil, errors.New("当前项目未给该角色指定 Bot，请由当前 Agent 继续处理")
		}
		t.ID, t.Role, t.Mode = match.BotID, match.Role, match.Mode
	case "auto":
		match := bindings.match(prompt, "")
		if match.Mode == "choose" || match.BotID != pick.BotID || pick.ExpectedMode != "" && match.Mode != pick.ExpectedMode {
			return nil, errBotChanged
		}
		t.Mode, t.Role = match.Mode, match.Role
	case "manual":
		if pick.BotID == "" {
			return nil, errBotChanged
		}
	default:
		return nil, errBotChanged
	}
	if t.ID == "" {
		if !t.Handoff {
			return nil, nil
		}
		return t, nil
	}
	bot, revision, err := q.bot(ctx, tx, t.ID)
	if err != nil {
		return nil, err
	}
	t.Name, t.Revision = bot.Name, revision
	if t.Role == "" {
		t.Role = bot.Role
	}
	return t, nil
}

func readBotTicket(ctx context.Context, tx *sql.Tx, id string) (*protocol.BotTicket, error) {
	var raw sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT json_extract(body,'$.bot') FROM task_events WHERE task_id=? AND json_extract(body,'$.kind')='queued' ORDER BY seq LIMIT 1`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || !raw.Valid {
		return nil, err
	}
	var t protocol.BotTicket
	if json.Unmarshal([]byte(raw.String), &t) != nil {
		return nil, errBotChanged
	}
	return &t, nil
}

// Validate the exact role selected at enqueue time. Never silently retarget a
// queued task when someone edits a Bot or replaces the device's project.
func loadBotTicket(ctx context.Context, tx *sql.Tx, job *protocol.Dispatch) bool {
	t, err := readBotTicket(ctx, tx, job.TaskID)
	if err != nil {
		return false
	}
	job.Bot = t
	if t == nil {
		return true
	}
	var space, device string
	if tx.QueryRowContext(ctx, "SELECT "+deviceSpaceSQL("d.id")+",d.id FROM tasks t JOIN devices d ON d.id=t.device_id WHERE t.id=? AND d.revoked=0", job.TaskID).Scan(&space, &device) != nil || space != t.Space {
		return false
	}
	if t.ID == "" {
		return t.Mode == "stay" && t.Handoff
	}
	var raw string
	return tx.QueryRowContext(ctx, "SELECT spec FROM workflow_bots WHERE id=? AND device_id=?", t.ID, device).Scan(&raw) == nil && memberDigest(raw) == t.Revision
}

func botActionMatches(ctx context.Context, tx *sql.Tx, id string, pick *botPick) bool {
	ticket, err := readBotTicket(ctx, tx, id)
	if err != nil {
		return false
	}
	if ticket == nil {
		return pick == nil || pick.Mode == "auto" && pick.BotID == ""
	}
	if pick != nil && pick.Mode == "role" {
		return pick.Role == ticket.Role && pick.BotID == "" && ticket.Mode != "manual" && ticket.ID != ""
	}
	return pick != nil && pick.BotID == ticket.ID && (pick.Mode == "manual" && ticket.Mode == "manual" || pick.Mode == "auto" && ticket.Mode != "manual")
}

// Only the active Worker may retrieve a role. The caller cannot select an
// arbitrary Bot, Agent, user, device, repository, token or working directory.
func (s *Server) resolveBotRequest(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.signedWorker(w, r, "bot-request")
	if !ok {
		return
	}
	id, role := r.PathValue("id"), r.URL.Query().Get("role")
	if r.Header.Get("Origin") != "" || !protocol.ValidID(id) || role != "" && !protocol.ValidID(role) || protocol.MemberTask(id) && !s.sharingPrimary() {
		denyMember(w, r)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	q := botScope{Device: device}
	if tx.QueryRowContext(ctx, "SELECT project_id,"+taskExecutionAgent+" FROM tasks WHERE id=? AND device_id=? AND status IN ('dispatching','claimed','running') AND NOT EXISTS(SELECT 1 FROM task_controls WHERE task_id=tasks.id AND kind='stop')", id, device).Scan(&q.Project, &q.Agent) != nil ||
		!canUseBotProject(ctx, tx, q.Device, q.Project) {
		denyMember(w, r)
		return
	}
	job := protocol.Dispatch{TaskID: id, Agent: q.Agent, ProjectID: q.Project}
	if protocol.MemberTask(id) {
		if !loadAssignment(ctx, tx, &job) || job.Shared.Turn > 0 && r.URL.Query().Get("turn") != strconv.Itoa(job.Shared.Turn) {
			denyMember(w, r)
			return
		}
	} else if !loadBotTicket(ctx, tx, &job) {
		denyMember(w, r)
		return
	}
	if job.Bot == nil || role != "" && !job.Bot.Handoff {
		denyMember(w, r)
		return
	}
	q.Space = job.Bot.Space
	if workflowDevice(ctx, tx, device, q.Space, q.Agent) != nil {
		denyMember(w, r)
		return
	}
	bindings, err := q.bindings(ctx, tx)
	if err != nil {
		internalError(w, err)
		return
	}
	result := protocol.BotAssignment{BotTicket: *job.Bot}
	if job.Bot.Handoff {
		for _, name := range bindings.roles() {
			match := bindings.match("", name)
			if match.Mode != "stay" {
				result.Roles = append(result.Roles, name)
			}
		}
		slices.Sort(result.Roles)
	}
	if role != "" {
		match := bindings.match("", role)
		result.BotTicket = protocol.BotTicket{ID: match.BotID, Mode: match.Mode, Role: role, Space: q.Space, Handoff: true}
	}
	if result.ID != "" {
		bot, revision, err := q.bot(ctx, tx, result.ID)
		if err != nil || result.Revision != "" && revision != result.Revision {
			fail(w, 409, errBotChanged.Error())
			return
		}
		result.Revision, result.Name = revision, bot.Name
		result.Instructions = botInstructions(bot, "")
		result.Model, result.ReasoningEffort = bot.Model, bot.ReasoningEffort
		result.Skills = protocol.BotSkills(bot.Skills)
	}
	if role != "" && result.Mode == "ask" {
		seen := map[string]bool{result.ID: true}
		for _, requested := range result.Roles {
			choice := bindings.match("", requested)
			if seen[choice.BotID] || choice.Mode == "stay" {
				continue
			}
			bot, revision, err := q.bot(ctx, tx, choice.BotID)
			if err != nil {
				continue
			}
			seen[choice.BotID] = true
			result.Alternatives = append(result.Alternatives, protocol.BotTicket{Space: q.Space, Mode: choice.Mode, Role: requested, ID: bot.ID, Name: bot.Name, Revision: revision, Handoff: true})
		}
	}
	if job.Shared != nil && role != "" && result.ID != "" {
		if err = audit(ctx, tx, job.Shared.Member, "handoff:"+role+" "+result.Mode+" bot:"+result.ID, id); err != nil {
			internalError(w, err)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	write(w, 200, result)
}
