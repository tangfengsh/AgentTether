package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

func creatorClause(id, prefix string, args *[]any) string {
	if id == "" {
		return ""
	}
	linked := prefix + "source='managed' AND EXISTS(SELECT 1 FROM share_tasks a WHERE a.task=" + prefix + "reference"
	if id == "owner" {
		return " AND NOT (" + linked + "))"
	}
	*args = append(*args, id)
	return " AND (" + linked + " AND a.member=?))"
}

const creatorNameSQL = `COALESCE(json_extract(m.policy,'$.Name'),json_extract(a.options,'$.Author'),a.member)`

func sessionCreators(ctx context.Context, conn *sql.Conn, items []protocol.Session) error {
	var ids []string
	for _, item := range items {
		if item.Source == "managed" && protocol.MemberTask(item.Reference) {
			ids = append(ids, item.Reference)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	rows, err := conn.QueryContext(ctx, `SELECT a.task,a.member,`+creatorNameSQL+`,COALESCE(json_extract(a.options,'$.Turn'),0) FROM share_tasks a LEFT JOIN share_members m ON m.id=a.member WHERE a.task IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return err
	}
	defer rows.Close()
	type creator struct {
		id, name string
		turn     int
	}
	byTask := map[string]creator{}
	for rows.Next() {
		var task string
		var v creator
		if err := rows.Scan(&task, &v.id, &v.name, &v.turn); err != nil {
			return err
		}
		byTask[task] = v
	}
	for i, item := range items {
		if item.Source == "managed" {
			v := byTask[item.Reference]
			items[i].CreatorID, items[i].CreatorName, items[i].SharedTurn = v.id, v.name, v.turn
		}
	}
	return rows.Err()
}

func (s *Server) memberStats(w http.ResponseWriter, r *http.Request) {
	rows, err := s.reader().QueryContext(r.Context(), `WITH creators AS (SELECT id FROM share_members UNION SELECT member FROM share_tasks)
 SELECT c.id,COALESCE(json_extract(m.policy,'$.Name'),MAX(json_extract(a.options,'$.Author')),c.id),
 COUNT(t.id),COUNT(*) FILTER (WHERE t.status IN ('queued','claimed','dispatching','running')),
 COUNT(*) FILTER (WHERE t.status='completed'),COUNT(*) FILTER (WHERE t.status='failed'),
 COUNT(*) FILTER (WHERE t.status='running' AND EXISTS(SELECT 1 FROM task_approvals p WHERE p.task_id=t.id AND p.state='pending' AND p.expires_at>?))
 FROM creators c LEFT JOIN share_members m ON c.id=m.id LEFT JOIN share_tasks a ON a.member=c.id LEFT JOIN tasks t ON t.id=a.task
 GROUP BY c.id ORDER BY MAX(t.updated_at) DESC,2`, time.Now().UnixMilli())
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	type stat struct {
		ID, Name                                  string
		Total, Active, Completed, Failed, Pending int
	}
	result := []stat{}
	for rows.Next() {
		var v stat
		if err = rows.Scan(&v.ID, &v.Name, &v.Total, &v.Active, &v.Completed, &v.Failed, &v.Pending); err != nil {
			internalError(w, err)
			return
		}
		result = append(result, v)
	}
	if err = rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, 200, result)
}

// The workspace has its own route allowlist. Never forward member requests
// to an unscoped owner handler, even when the URL otherwise looks familiar.
const (
	memberFileGet  = "GET /v1/app/workspace/sessions/{id}/local-report"
	memberFilePost = "POST /v1/app/workspace/sessions/{id}/local-report"
)

var workspaceRoutes = []string{
	memberFileGet, memberFilePost,
	"POST /v1/app/workspace/sessions/{id}/replies", "POST /v1/app/workspace/sessions/{id}/actions",
	"GET /v1/app/workspace/sessions/{id}/models", "GET /v1/app/workspace/sessions/{id}/replies/{reply}",
	"DELETE /v1/app/workspace/sessions/{id}/replies/{reply}", "POST /v1/app/workspace/sessions/{id}/replies/{reply}/handoff",
	"POST /v1/app/workspace/sessions/{id}/approvals/{approval}/decision",
	"GET /v1/app/workspace/sessions/{id}/attachments/{attachment}", "POST /v1/app/workspace/sessions/{id}/attachments",
	"GET /v1/app/workspace/workflow-models", "GET /v1/app/workspace/workflow-bots",
	"POST /v1/app/workspace/bot-match",
	"GET /v1/app/workspace/devices", "GET /v1/app/workspace/approvals",
	"GET /v1/app/workspace/session-agents", "GET /v1/app/workspace/session-projects",
	"GET /v1/app/workspace/sessions", "GET /v1/app/workspace/sessions/{id}",
	"GET /v1/app/workspace/sessions/{id}/events", "GET /v1/app/workspace/sessions/{id}/timeline", "GET /v1/app/workspace/sessions/{id}/diff",
	"GET /v1/app/workspace/spaces", "POST /v1/app/workspace/spaces", "PATCH /v1/app/workspace/spaces/{id}",
	"DELETE /v1/app/workspace/spaces/{id}", "POST /v1/app/workspace/spaces/{id}/devices",
	"PUT /v1/app/workspace/space-view", "PUT /v1/app/workspace/sessions/{id}/archive",
}

type workspaceKey struct{}
type memberWorkspace struct {
	member       member
	local        map[string]bool
	devices      []protocol.Device
	Spaces       []spaceItem
	Selected     string
	DeviceSpaces map[string]string
	Archived     map[string]bool
}

func (ws *memberWorkspace) space(device string) string {
	if id := ws.DeviceSpaces[device]; id != "" {
		return id
	}
	return defaultSpace
}
func (ws *memberWorkspace) inSpace(device, id string) bool { return id == "" || ws.space(device) == id }
func (ws *memberWorkspace) decorate(item *protocol.Session) {
	item.SpaceID = ws.space(item.DeviceID)
	item.CanDelete = false
	item.Deletion = nil
	g := ws.member.Grant.on(item.DeviceID)
	if item.Source == "manual" {
		item.Archived = ws.Archived[item.ID]
		if !g.has("operateLocal") {
			item.CanReply = false
			item.ActiveTurnID = ""
			item.TextReplyOnly = false
			item.ReplyNeedsUpdate = false
		}
		return
	}
	item.Archived = ws.Archived[item.Reference]
	item.CanReply = g.has("reply")
	if item.CreatorID != ws.member.ID {
		item.CanReply = g.has("others") && g.has("replyOthers")
	}
	item.CanFollowUp = item.CanReply && g.has(item.Agent)
}

// Limit the catalog before search, grouping or pagination. Only include
// registered projects allowed for each source on non-revoked Workers.
const memberCatalog = `WITH catalog(id,reference,device_id,project_id,status,updated_at,source,agent,workspace) AS (
 ` + managedSessions + ` JOIN share_tasks a ON a.task=tasks.id
 JOIN (SELECT value FROM json_each(?7)) allowed ON json_extract(allowed.value,'$.device')=tasks.device_id AND json_extract(allowed.value,'$.project')=tasks.project_id
 WHERE (a.member=?8 OR json_extract(allowed.value,'$.others'))
 AND (a.task IN (SELECT key FROM json_each(?9)))=?10
 UNION ALL
 ` + manualSessions + `
 AND s.device_id||'/'||s.project_id IN (SELECT key FROM json_each(?11))
 AND (s.id IN (SELECT key FROM json_each(?9)))=?10
 AND (COALESCE(source.agent,'codex')<>'codex' OR NOT EXISTS (
 SELECT 1 FROM observed_events e INDEXED BY observed_codex_subagent_session WHERE e.session_id=s.id AND ` + codexSubagentMarker + `
 ))
)`

func (ws *memberWorkspace) catalogArgs(space string, archived bool) []any {
	allowed := []map[string]any{}
	for _, d := range ws.devices {
		if !ws.inSpace(d.ID, space) {
			continue
		}
		for _, p := range d.Projects {
			allowed = append(allowed, map[string]any{"device": d.ID, "project": p.ID, "others": ws.member.Grant.on(d.ID).has("others")})
		}
	}
	data, _ := json.Marshal(allowed)
	hidden, _ := json.Marshal(ws.Archived)
	local, _ := json.Marshal(ws.local)
	return []any{string(data), ws.member.ID, string(hidden), archived, string(local)}
}

func (s *Server) workspaceRequest(w http.ResponseWriter, r *http.Request, m member, digest string) {
	ctx := r.Context()
	ws := &memberWorkspace{member: m, Selected: defaultSpace, Spaces: []spaceItem{{ID: defaultSpace}}, DeviceSpaces: map[string]string{}, Archived: map[string]bool{}}
	if r.Method != "GET" && r.Pattern != memberFilePost && !s.sharingPrimary() {
		fail(w, 503, "请切换至主 Hub 进行操作")
		return
	}
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	var raw string
	err := s.reader().QueryRowContext(ctx, `SELECT COALESCE(json_extract(policy,'$.workspace'),'{}') FROM share_members WHERE id=? AND revision=?`, m.ID, m.Revision).Scan(&raw)
	if err != nil || json.Unmarshal([]byte(raw), ws) != nil {
		denyMember(w, r)
		return
	}
	if (strings.HasPrefix(r.Pattern, "GET /v1/app/workspace/sessions/") || r.Pattern == memberFilePost) && strings.HasPrefix(r.PathValue("id"), "t-") {
		id := r.PathValue("id")
		task, ok := strings.CutPrefix(id, "t-")
		if !ok || !protocol.MemberTask(task) || !sharedAccess(ctx, s.reader(), m, task, "") {
			denyMember(w, r)
			return
		}
		switch r.Pattern {
		case memberFileGet, memberFilePost:
			s.openReport(w, r, &memberReport{digest: digest, revision: m.Revision})
		case "GET /v1/app/workspace/sessions/{id}/events":
			after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
			if err != nil || after < 0 {
				fail(w, 400, "invalid event cursor")
				return
			}
			events, err := s.readEvents(ctx, task, after)
			if err != nil {
				internalError(w, err)
				return
			}
			write(w, 200, events)
		case "GET /v1/app/workspace/sessions/{id}/timeline":
			s.sessionTimeline(w, r)
		case "GET /v1/app/workspace/sessions/{id}/diff":
			// A Worker read can take 25 seconds. Recheck the session and
			// current project access after the Worker returns the patch.
			s.readSessionDiff(w, r, func() bool {
				var ok int
				err := s.reader().QueryRowContext(ctx, `SELECT 1 FROM share_logins l JOIN share_members m ON m.id=l.member
      WHERE l.digest=? AND l.member=? AND m.revision=? AND l.expires>?`, digest, m.ID, m.Revision, time.Now().UnixMilli()).Scan(&ok)
				return err == nil && m.active() && sharedAccess(ctx, s.reader(), m, task, "") &&
					(s.sharingPrimary() || s.confirmMember(r, digest, m.Revision))
			})
		case "GET /v1/app/workspace/sessions/{id}":
			item, err := s.readSessionSummary(ctx, id)
			if err != nil {
				internalError(w, err)
				return
			}
			ws.decorate(&item)
			write(w, 200, item)
		default:
			denyMember(w, r)
		}
		return
	}
	switch r.Pattern {
	case "GET /v1/app/workspace/spaces":
		write(w, 200, spaceList{Items: ws.Spaces, SelectedID: ws.Selected, Editable: s.sharingPrimary(), CurrentDeleted: space != "" && !ws.hasSpace(space)})
		return
	}
	ws.local = map[string]bool{}
	devices, err := s.memberDevices(ctx, m, ws)
	if err != nil {
		internalError(w, err)
		return
	}
	ws.devices = []protocol.Device{}
	for _, d := range devices {
		if ws.inSpace(d.ID, space) {
			d.SpaceID = ws.space(d.ID)
			ws.devices = append(ws.devices, d)
		}
	}
	for key := range ws.local {
		device, _, _ := strings.Cut(key, "/")
		if !ws.inSpace(device, space) {
			delete(ws.local, key)
		}
	}
	if strings.Contains(r.Pattern, "/workspace/sessions/{id}") && r.Pattern != "PUT /v1/app/workspace/sessions/{id}/archive" {
		s.localSessionRequest(w, r, ws, digest)
		return
	}
	switch r.Pattern {
	case "GET /v1/app/workspace/approvals":
		s.approvals(w, r.WithContext(context.WithValue(ctx, workspaceKey{}, ws)))
	case "GET /v1/app/workspace/workflow-bots":
		s.memberBots(w, r, ws)
	case "POST /v1/app/workspace/bot-match":
		s.botMatch(w, r, ws)
	case "GET /v1/app/workspace/workflow-models":
		// Member spaces differ from owner spaces. Use the scoped device list
		// and only return models for Agents this member may dispatch.
		result := map[string]workflowCatalog{}
		for _, device := range ws.devices {
			if len(device.Projects) == 0 || device.DispatchAgents == nil || len(*device.DispatchAgents) == 0 {
				continue
			}
			catalog, err := loadWorkflowCatalog(ctx, s.reader(), device.ID)
			if errors.Is(err, errWorkflowWorker) {
				continue
			}
			if err != nil {
				internalError(w, err)
				return
			}
			for agent := range catalog {
				if !slices.Contains(*device.DispatchAgents, agent) {
					delete(catalog, agent)
				}
			}
			result[device.ID] = catalog
		}
		write(w, 200, result)
	case "GET /v1/app/workspace/devices":
		write(w, 200, ws.devices)
	case "GET /v1/app/workspace/sessions":
		q, err := parseSessionQuery(r)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		q.workspace = ws
		items, err := s.readSessions(ctx, q)
		if err != nil {
			internalError(w, err)
			return
		}
		for i := range items {
			ws.decorate(&items[i])
		}
		write(w, 200, items)
	case "GET /v1/app/workspace/session-agents", "GET /v1/app/workspace/session-projects":
		s.workspaceProjects(w, r, ws)
	default:
		s.changeWorkspace(w, r, ws, raw)
	}
}

func (s *Server) workspaceProjects(w http.ResponseWriter, r *http.Request, ws *memberWorkspace) {
	args := append(make([]any, 6), ws.catalogArgs("", false)...)
	rows, err := s.reader().QueryContext(r.Context(), memberCatalog+memberProjectCatalog+` SELECT device_id,project_key,agent,COUNT(*),MAX(updated_at) FROM project_members GROUP BY device_id,project_key,agent`, args...)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	agents := map[string][]string{}
	projects := []sessionProject{}
	for _, d := range ws.devices {
		if filter := r.URL.Query().Get("deviceId"); filter != "" && d.ID != filter {
			continue
		}
		for _, p := range d.Projects {
			projects = append(projects, sessionProject{DeviceID: d.ID, Key: "id:" + p.ID, Name: p.Name})
		}
	}
	for rows.Next() {
		var device, project, agent string
		var count int
		var updated int64
		if err := rows.Scan(&device, &project, &agent, &count, &updated); err != nil {
			internalError(w, err)
			return
		}
		if !slices.Contains(agents[device], agent) {
			agents[device] = append(agents[device], agent)
		}
		if filter := r.URL.Query().Get("deviceId"); filter != "" && device != filter {
			continue
		}
		found := false
		for i, p := range projects {
			if p.DeviceID == device && p.Key == project {
				found = true
				projects[i].Count += count
				projects[i].UpdatedAt = max(p.UpdatedAt, updated)
			}
		}
		if !found {
			name := strings.TrimPrefix(project, "name:")
			if project == "standalone" {
				name = "独立会话"
			}
			projects = append(projects, sessionProject{DeviceID: device, Key: project, Name: name, Count: count, UpdatedAt: updated})
		}
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	if r.Pattern == "GET /v1/app/workspace/session-agents" {
		write(w, 200, agents)
		return
	}
	write(w, 200, projects)
}
func (ws *memberWorkspace) hasSpace(id string) bool {
	return slices.ContainsFunc(ws.Spaces, func(p spaceItem) bool { return p.ID == id })
}

// Store preferences inside the replicated policy envelope without changing
// the authorization revision (which would invalidate running tasks).
func (s *Server) changeWorkspace(w http.ResponseWriter, r *http.Request, ws *memberWorkspace, previous string) {
	ctx := r.Context()
	var input struct {
		ID, Name, SpaceID string
		DeviceIDs         []string
		Archived          bool
	}
	if r.Method != "DELETE" && !readRequest(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	invalid := func() { fail(w, 400, "space_invalid") }
	input.Name = strings.TrimSpace(input.Name)
	switch r.Pattern {
	case "PUT /v1/app/workspace/sessions/{id}/archive":
		task, ok := strings.CutPrefix(id, "t-")
		if strings.HasPrefix(id, "s-") {
			task = id
			_, ok = s.localSessionAccess(ctx, ws, id)
		} else {
			ok = ok && sharedAccess(ctx, s.reader(), ws.member, task, "")
		}
		if !ok {
			denyMember(w, r)
			return
		}
		if input.Archived {
			ws.Archived[task] = true
		} else {
			delete(ws.Archived, task)
		}
	case "PUT /v1/app/workspace/space-view":
		if !ws.hasSpace(input.SpaceID) {
			invalid()
			return
		}
		ws.Selected = input.SpaceID
	case "PATCH /v1/app/workspace/spaces/{id}":
		if !ws.hasSpace(id) || !protocol.ValidName(input.Name) {
			invalid()
			return
		}
		for i, p := range ws.Spaces {
			if p.ID == id {
				ws.Spaces[i].Name = input.Name
			}
		}
	case "DELETE /v1/app/workspace/spaces/{id}":
		target := r.URL.Query().Get("moveTo")
		if id == defaultSpace || id == target || !ws.hasSpace(id) || !ws.hasSpace(target) {
			invalid()
			return
		}
		ws.Spaces = slices.DeleteFunc(ws.Spaces, func(p spaceItem) bool { return p.ID == id })
		for d, prior := range ws.DeviceSpaces {
			if prior == id {
				ws.DeviceSpaces[d] = target
			}
		}
		if ws.Selected == id {
			ws.Selected = target
		}
	case "POST /v1/app/workspace/spaces", "POST /v1/app/workspace/spaces/{id}/devices":
		if id == "" {
			id = input.ID
			if !validSpace(id) || ws.hasSpace(id) || !protocol.ValidName(input.Name) {
				invalid()
				return
			}
			ws.Spaces = append(ws.Spaces, spaceItem{ID: id, Name: input.Name})
		}
		if !ws.hasSpace(id) || !validSpaceDevices(input.DeviceIDs) {
			invalid()
			return
		}
		for _, device := range input.DeviceIDs {
			if !slices.ContainsFunc(ws.devices, func(d protocol.Device) bool { return d.ID == device }) {
				denyMember(w, r)
				return
			}
			ws.DeviceSpaces[device] = id
		}
	default:
		denyMember(w, r)
		return
	}
	data, _ := json.Marshal(ws)
	if len(data) > 128*1024 {
		fail(w, 413, "空间或归档记录过多")
		return
	}
	res, err := s.db.ExecContext(ctx, `UPDATE share_members SET policy=json_set(policy,'$.workspace',json(?)) WHERE id=? AND revision=? AND COALESCE(json_extract(policy,'$.workspace'),'{}')=?`, string(data), ws.member.ID, ws.member.Revision, previous)
	if err != nil {
		internalError(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		fail(w, 409, "设置已更新，请刷新")
		return
	}
	if r.Pattern == "POST /v1/app/workspace/spaces" {
		write(w, 201, spaceItem{ID: id, Name: input.Name})
		return
	}
	w.WriteHeader(204)
}
