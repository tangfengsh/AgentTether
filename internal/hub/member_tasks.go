package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const memberRelay = "/v1/hub-pair/check-member"

// Confirm a replicated authorization against the primary before serving it.
// The token itself never travels on the replication channel.
func (s *Server) confirmMember(r *http.Request, digest, revision string) bool {
	c := s.cluster
	if c == nil || c.options.Node != protocol.OfficeHub || !c.peerMembers.Load() {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", c.options.HomeWorker+memberRelay, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+c.options.Key)
	req.Header.Set("X-Member-Digest", digest)
	req.Header.Set("X-Member-Revision", revision)
	res, err := c.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == 204
}
func (s *Server) relayMember(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw, err := protocol.Decode(token)
	hash := sha256.Sum256(raw)
	if !s.sharingPrimary() || s.cluster == nil || !ok || err != nil || subtle.ConstantTimeCompare(hash[:], s.cluster.secret[:]) != 1 || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	var one int
	if s.reader().QueryRowContext(r.Context(), "SELECT 1 FROM share_logins l JOIN share_members m ON m.id=l.member WHERE l.digest=? AND m.revision=? AND l.expires>?", r.Header.Get("X-Member-Digest"), r.Header.Get("X-Member-Revision"), time.Now().UnixMilli()).Scan(&one) != nil {
		denyMember(w, r)
		return
	}
	w.WriteHeader(204)
}

type sharedOptions struct {
	Bot    *botPick
	Stages []memberStage
	workflowModel
	RequestID                                  string
	Turn                                       int
	ContinueFrom                               string
	Token, Repository                          string
	Action, ID, Device, Project, Agent, Prompt string
	Commit, Push, Pull, PR, PersonalGit        bool
	Control                                    protocol.Control
	Skills                                     map[string]string
}

// A removed or observation-only project no longer authorizes access, even
// when a grant includes every registered project. Requires aliases d and t.
const memberProjectSQL = ` EXISTS (SELECT 1 FROM json_each(d.projects) p
 WHERE json_extract(p.value,'$.id')=t.project_id AND COALESCE(json_extract(p.value,'$.observeOnly'),0)=0)`

type memberKey struct{}
type assignment struct {
	Owner   member
	Options sharedOptions
}

func (s *Server) memberDevices(ctx context.Context, m member, ws *memberWorkspace) ([]protocol.Device, error) {
	ds, err := s.devices(ctx)
	if err != nil {
		return nil, err
	}
	devices := []protocol.Device{}
	for _, d := range ds {
		if d.Revoked || !m.Grant.device(d.ID) {
			continue
		}
		s.mu.Lock()
		online := s.online[d.ID] != nil || s.workerOnlineOnPeer(d.ID)
		s.mu.Unlock()
		v := protocol.Device{ID: d.ID, Name: d.Name, Platform: d.Platform, Online: online, Projects: []protocol.Project{}}
		g := m.Grant.on(d.ID)
		v.BotDispatch = d.BotDispatch && g.has("create") && g.has("useBot")
		available := []string{protocol.AgentCodex}
		if d.DispatchAgents != nil {
			available = *d.DispatchAgents
		}
		agents := []string{}
		for _, agent := range available {
			if g.has("create") && g.has(agent) {
				agents = append(agents, agent)
			}
		}
		v.DispatchAgents = &agents
		for _, p := range d.Projects {
			if ws != nil && g.has("viewLocal") && m.Grant.project(d.ID, p.ID) &&
				(p.ID != protocol.AllAgentSessionsID || m.Grant.AllProjects) {
				ws.local[d.ID+"/"+p.ID] = true
			}
			if !p.ObserveOnly && p.ID != protocol.DefaultWorkspaceID && m.Grant.project(d.ID, p.ID) {
				v.Projects = append(v.Projects, protocol.Project{ID: p.ID, Name: p.Name})
			}
		}
		devices = append(devices, v)
	}
	return devices, nil
}
func (s *Server) memberHome(w http.ResponseWriter, r *http.Request, m member) {
	ctx := r.Context()
	devices, err := s.memberDevices(ctx, m, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	rows, err := s.reader().QueryContext(ctx, `SELECT t.id,t.device_id,t.project_id,t.status,t.created_at,t.updated_at,substr(t.prompt,1,100),a.member
 FROM tasks t JOIN share_tasks a ON a.task=t.id JOIN devices d ON d.id=t.device_id WHERE d.revoked=0 AND `+memberProjectSQL+` AND (a.member=? OR ?) ORDER BY t.updated_at DESC`, m.ID, m.Grant.has("others"))
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	type card struct {
		protocol.Task
		Creator string
	}
	items := []card{}
	for rows.Next() {
		var a card
		if err = rows.Scan(&a.ID, &a.DeviceID, &a.ProjectID, &a.Status, &a.CreatedAt, &a.UpdatedAt, &a.Prompt, &a.Creator); err != nil {
			internalError(w, err)
			return
		}
		if m.Grant.project(a.DeviceID, a.ProjectID) && (a.Creator == m.ID || m.Grant.on(a.DeviceID).has("others")) {
			items = append(items, a)
			if len(items) >= 100 {
				break
			}
		}
	}
	if err = rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	rows.Close()
	personal := map[string]string{}
	if m.Grant.has("privateSkills") {
		var data string
		if s.reader().QueryRowContext(ctx, "SELECT skills FROM share_skills WHERE member=?", m.ID).Scan(&data) == nil {
			json.Unmarshal([]byte(data), &personal)
		}
	}
	write(w, 200, map[string]any{"devices": devices, "tasks": items, "member": m, "skills": personal})
}
func sharedAccess(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, m member, id, action string) bool {
	var device, project, creator string
	if db.QueryRowContext(ctx, `SELECT t.device_id,t.project_id,a.member FROM share_tasks a JOIN tasks t ON t.id=a.task JOIN devices d ON d.id=t.device_id WHERE t.id=? AND d.revoked=0 AND `+memberProjectSQL, id).Scan(&device, &project, &creator) != nil || !m.Grant.project(device, project) {
		return false
	}
	m.Grant = m.Grant.on(device)
	if creator != m.ID {
		if !m.Grant.has("others") {
			return false
		}
		if action != "" {
			return m.Grant.has(action + "Others")
		}
	}
	return action == "" || m.Grant.has(action)
}
func (s *Server) memberDetail(w http.ResponseWriter, r *http.Request, m member) {
	id := r.PathValue("id")
	if !sharedAccess(r.Context(), s.reader(), m, id, "") {
		denyMember(w, r)
		return
	}
	events, err := s.readStoredEvents(r.Context(), `SELECT seq,body FROM (SELECT seq,body FROM task_events WHERE task_id=? AND seq>? ORDER BY seq DESC LIMIT 500) ORDER BY seq`, id, 0)
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, 200, events)
}
func (s *Server) memberAction(w http.ResponseWriter, r *http.Request, m member) {
	var o sharedOptions
	if !readRequest(w, r, &o) {
		return
	}
	ctx := r.Context()
	if (len(o.Stages) > 0 || o.Bot != nil) && (o.Action != "create" || o.ContinueFrom != "" || len(o.Stages) > 0 && o.Bot != nil) {
		denyMember(w, r)
		return
	}
	if o.Action == "resume" || (o.Action == "create" && o.ContinueFrom != "") {
		s.resumeMemberTask(w, r, m, o)
		return
	}
	if o.Action == "create" {
		g := m.Grant.on(o.Device)
		if !g.has("create") || !g.has(o.Agent) || !g.project(o.Device, o.Project) || o.Project == protocol.DefaultWorkspaceID || o.Project == "" ||
			o.Commit && !g.has("commit") || o.Pull && !g.has("pull") || o.Push && (!o.Commit || !g.has("push")) || o.PR && (!o.Push || !g.has("pr")) ||
			o.PersonalGit && g.Git == "local" || !o.PersonalGit && g.Git == "personal" {
			denyMember(w, r)
			return
		}
		id := "member-" + protocol.Token()
		data, _ := json.Marshal(map[string]string{"id": id, "deviceId": o.Device, "projectId": o.Project, "agent": o.Agent, "prompt": o.Prompt, "model": o.Model, "reasoningEffort": o.Effort})
		req := r.WithContext(context.WithValue(ctx, memberKey{}, assignment{m, o}))
		req.Body = io.NopCloser(bytes.NewReader(data))
		s.createTask(w, req)
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var n int
	if tx.QueryRowContext(ctx, "SELECT 1 FROM share_members WHERE id=? AND revision=?", m.ID, m.Revision).Scan(&n) != nil {
		denyMember(w, r)
		return
	}
	target := o.ID
	switch o.Action {
	case "credentials":
		if m.Grant.Git == "local" || len(o.Token) > 512 || strings.ContainsAny(o.Token, "\r\n ") || len(o.Repository) > 512 || (o.Token != "" && !strings.HasPrefix(o.Repository, "https://")) {
			denyMember(w, r)
			return
		}
		target = m.ID
	case "skills":
		if !m.Grant.has("privateSkills") {
			denyMember(w, r)
			return
		}
		for name, body := range o.Skills {
			if !protocol.ValidSkillName(name) || len(body) > 8192 || strings.TrimSpace(body) == "" {
				fail(w, 400, "无效个人 Skill")
				return
			}
		}
		data, _ := json.Marshal(o.Skills)
		if len(data) > 16384 {
			fail(w, 400, "个人 Skills 总计不得超过 16 KiB")
			return
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO share_skills VALUES(?,?) ON CONFLICT(member) DO UPDATE SET skills=excluded.skills", m.ID, string(data))
		target = m.ID
	case "control":
		right := "reply"
		if o.Control.Kind == "approve" || o.Control.Kind == "answer" {
			right = "approve"
		}
		if !validControl(o.Control) || !sharedAccess(ctx, tx, m, o.ID, right) {
			denyMember(w, r)
			return
		}
		if o.Control.BotRole != "" {
			var device string
			if tx.QueryRowContext(ctx, "SELECT device_id FROM tasks WHERE id=?", o.ID).Scan(&device) != nil || !canChangeBot(m, device) {
				denyMember(w, r)
				return
			}
		}
		err = storeControl(ctx, tx, o.ID, o.Control)
		if err != nil {
			fail(w, 409, "任务或审批状态已更新")
			return
		}
		o.Action = o.Control.Kind
	default:
		denyMember(w, r)
		return
	}
	if err == nil {
		err = audit(ctx, tx, m.ID, o.Action, target)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if o.Action == "credentials" {
		if o.Token == "" {
			s.memberTokens.Delete(m.ID)
		} else {
			credential := memberToken{o.Repository, o.Token, m.Revision, time.Now().Add(8 * time.Hour)}
			s.memberTokens.Store(m.ID, credential)
			time.AfterFunc(8*time.Hour, func() { s.memberTokens.CompareAndDelete(m.ID, credential) })
		}
	}
	w.WriteHeader(204)
}
func canChangeBot(m member, device string) bool {
	g := m.Grant.on(device)
	return g.has("create") && g.has("useBot") && g.has("orchestrate")
}

func storeAssignment(ctx context.Context, tx *sql.Tx, id string, a assignment) error {
	return writeAssignment(ctx, tx, id, a, nil)
}
func writeAssignment(ctx context.Context, tx *sql.Tx, id string, a assignment, turn *protocol.SharedTask) error {
	m := a.Owner
	o := a.Options
	m.Grant = m.Grant.on(o.Device)
	var x int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM share_members WHERE id=? AND revision=?", m.ID, m.Revision).Scan(&x); err != nil {
		return err
	}
	opt := protocol.SharedTask{Member: m.ID, Author: m.Author, Email: m.Email, Skills: m.Grant.Skills, AllSkills: m.Grant.AllSkills, HubSkills: m.Grant.has("hubSkills"), ReuseAgent: m.Grant.has("reuseAgent"), Pull: o.Pull, Commit: o.Commit, Push: o.Push, PR: o.PR, PersonalGit: o.PersonalGit}
	if turn == nil && len(o.Stages) > 0 {
		stages, err := memberPlan(ctx, tx, m.Grant, o)
		if err != nil {
			return err
		}
		opt.Stages = stages
	}
	if m.Grant.has("privateSkills") {
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT skills FROM share_skills WHERE member=?", m.ID).Scan(&raw); err == nil {
			if err = json.Unmarshal([]byte(raw), &opt.PersonalSkills); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if turn != nil {
		opt.Turn, opt.Prompt, opt.RequestID, opt.LegacyPrompt = turn.Turn, turn.Prompt, turn.RequestID, turn.LegacyPrompt
		if turn.Member != m.ID {
			opt.Member = turn.Member
			opt.Responder = m.ID
			opt.ResponderRevision = m.Revision
		}
		raw, _ := json.Marshal(opt)
		if _, err := tx.ExecContext(ctx, `UPDATE share_tasks SET revision=CASE WHEN member=? THEN ? ELSE revision END,options=? WHERE task=?`, m.ID, m.Revision, string(raw), id); err != nil {
			return err
		}
		return audit(ctx, tx, m.ID, "resume", id)
	}
	raw, _ := json.Marshal(opt)
	if _, err := tx.ExecContext(ctx, "INSERT INTO share_tasks VALUES(?,?,?,?)", id, m.ID, m.Revision, string(raw)); err != nil {
		return err
	}
	ops := []string{"create", o.Agent}
	if o.Bot != nil && o.Bot.BotID != "" {
		ops = append(ops, "bot:"+o.Bot.BotID)
	}
	if len(opt.Stages) > 1 {
		ops = append(ops, "orchestrate")
	}
	for _, stage := range opt.Stages {
		if stage.BotID != "" {
			ops = append(ops, "bot:"+stage.BotID)
		}
	}
	if opt.Commit {
		ops = append(ops, "commit")
	}
	if opt.Push {
		ops = append(ops, "push")
	}
	if opt.PR {
		ops = append(ops, "pr")
	}
	return audit(ctx, tx, m.ID, strings.Join(ops, " "), id)
}
func (g grant) permitsBot(t *protocol.BotTicket, device, project, agent string) bool {
	if t == nil {
		return true
	}
	g = g.on(device)
	return g.project(device, project) && g.has(agent) && g.has("create") && g.has("useBot") && (!t.Handoff || g.has("orchestrate"))
}
func loadAssignment(ctx context.Context, tx *sql.Tx, job *protocol.Dispatch) bool {
	var raw, policy string
	err := tx.QueryRowContext(ctx, `SELECT t.options,m.policy FROM share_tasks t JOIN share_members m ON m.id=t.member AND m.revision=t.revision WHERE task=?`, job.TaskID).Scan(&raw, &policy)
	var m member
	if err != nil || json.Unmarshal([]byte(policy), &m) != nil || !m.active() || json.Unmarshal([]byte(raw), &job.Shared) != nil || job.Shared == nil || job.Shared.Member != m.ID {
		return false
	}
	if !loadBotTicket(ctx, tx, job) {
		return false
	}
	var device, project, agent string
	if job.Bot != nil {
		if tx.QueryRowContext(ctx, "SELECT device_id,project_id,"+taskExecutionAgent+" FROM tasks WHERE id=?", job.TaskID).Scan(&device, &project, &agent) != nil {
			return false
		}
		if !m.Grant.permitsBot(job.Bot, device, project, agent) {
			return false
		}
	}
	// Recheck saved Bot definitions on dispatch and each lease. A removed or
	// reassigned Bot must not continue running from a stale queued snapshot.
	for _, stage := range job.Shared.Stages {
		if stage.BotID == "" {
			continue
		}
		var spec string
		if tx.QueryRowContext(ctx, `SELECT b.spec FROM workflow_bots b JOIN tasks t ON b.device_id=t.device_id WHERE t.id=? AND b.id=?`, job.TaskID, stage.BotID).Scan(&spec) != nil || memberDigest(spec) != stage.BotRevision {
			return false
		}
	}
	if job.Shared.Responder == "" {
		return true
	}
	var actor member
	return tx.QueryRowContext(ctx, "SELECT policy FROM share_members WHERE id=? AND revision=?", job.Shared.Responder, job.Shared.ResponderRevision).Scan(&policy) == nil && json.Unmarshal([]byte(policy), &actor) == nil && actor.active() && actor.Grant.permitsBot(job.Bot, device, project, agent) && sharedAccess(ctx, tx, actor, job.TaskID, "reply")
}

// The Worker never sends credentials here. Check the effective grant of
// whoever initiated this turn, even if the original task belongs to another
// member. loadAssignment has already checked the pinned grant revisions.
func mayUseCodexLogin(ctx context.Context, tx *sql.Tx, task, device string, p *protocol.SharedTask) bool {
	if !p.ReuseAgent {
		return false
	}
	actor := p.Member
	if p.Responder != "" {
		actor = p.Responder
	}
	var policy, project string
	var m member
	if tx.QueryRowContext(ctx, "SELECT policy,project_id FROM tasks JOIN share_members m ON m.id=? WHERE tasks.id=? AND tasks.device_id=? AND "+taskExecutionAgent+"='codex'", actor, task, device).Scan(&policy, &project) != nil || json.Unmarshal([]byte(policy), &m) != nil {
		return false
	}
	g := m.Grant.on(device)
	return g.has("reuseAgent") && g.has("codex") && g.project(device, project)
}

// Optional per-user Git tokens are short lived, scoped to one HTTPS remote and
// never placed in task bodies, the DB, audit rows, or the peer journal.
type memberToken struct {
	repository, secret, revision string
	expires                      time.Time
}

func (s *Server) memberLease(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.signedWorker(w, r, "member-task")
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !s.sharingPrimary() || r.Header.Get("Origin") != "" {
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
	var revision string
	job := protocol.Dispatch{TaskID: id}
	if tx.QueryRowContext(ctx, `SELECT a.revision FROM share_tasks a JOIN tasks t ON a.task=t.id JOIN devices d ON d.id=t.device_id WHERE t.id=? AND t.device_id=? AND d.revoked=0 AND `+memberProjectSQL+` AND t.status IN ('dispatching','claimed','running') AND NOT EXISTS(SELECT 1 FROM task_controls WHERE task_id=t.id AND kind='stop')`, id, device).Scan(&revision) != nil || !loadAssignment(ctx, tx, &job) {
		denyMember(w, r)
		return
	}
	action := r.URL.Query().Get("action")
	p := job.Shared
	if p.Turn > 0 && r.URL.Query().Get("turn") != strconv.Itoa(p.Turn) {
		denyMember(w, r)
		return
	}
	if !(action == "run" || action == "check" || action == "codex-login" && mayUseCodexLogin(ctx, tx, id, device, p) ||
		action == "push" && p.Push || action == "commit" && p.Commit || action == "pull" && p.Pull || action == "pr" && p.PR) {
		denyMember(w, r)
		return
	}
	var token memberToken
	if p.PersonalGit && (action == "push" || action == "pull" || action == "pr") {
		val, _ := s.memberTokens.Load(p.Member)
		token, _ = val.(memberToken)
		if token.secret == "" || r.URL.Query().Get("repository") != memberDigest(token.repository) || token.revision != revision || time.Now().After(token.expires) {
			fail(w, 403, "请重新授权个人 Git")
			return
		}
	}
	if action != "check" {
		actor := p.Member
		if action == "codex-login" && p.Responder != "" {
			actor = p.Responder
		}
		if err = audit(ctx, tx, actor, "worker."+action, id); err == nil {
			err = tx.Commit()
		}
		if err != nil {
			internalError(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	write(w, 200, map[string]string{"repository": token.repository, "token": token.secret})
}
