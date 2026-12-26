package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const sessionSchema = `
CREATE TABLE IF NOT EXISTS worker_event_receipts (
	device_id TEXT NOT NULL REFERENCES devices(id),
	event_id TEXT NOT NULL,
	PRIMARY KEY(device_id,event_id)
);
CREATE TABLE IF NOT EXISTS observed_sessions (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL REFERENCES devices(id),
	native_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	status TEXT NOT NULL,
	status_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS observed_session_titles (
	session_id TEXT PRIMARY KEY REFERENCES observed_sessions(id),
	title TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS observed_session_recent ON observed_sessions(updated_at DESC,id);
CREATE TABLE IF NOT EXISTS observed_session_sources (
	session_id TEXT PRIMARY KEY REFERENCES observed_sessions(id),
	agent TEXT NOT NULL,
	workspace TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS observed_events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL REFERENCES observed_sessions(id),
	body TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS observed_event_cursor ON observed_events(session_id,seq);
CREATE INDEX IF NOT EXISTS observed_codex_subagents ON observed_events(json_extract(body,'$.toolTarget'),session_id)
	WHERE json_extract(body,'$.kind')='session_started' AND json_extract(body,'$.tool')='` + protocol.CodexSubagentTool + `';
CREATE INDEX IF NOT EXISTS observed_codex_subagent_session ON observed_events(session_id)
	WHERE json_extract(body,'$.kind')='session_started' AND json_extract(body,'$.tool')='` + protocol.CodexSubagentTool + `';
CREATE INDEX IF NOT EXISTS observed_event_timeline ON observed_events(
	session_id,` + observedEventTime + ` DESC,seq DESC
);
CREATE INDEX IF NOT EXISTS observed_event_models ON observed_events(
    session_id,` + observedEventTime + ` DESC,seq DESC
) WHERE json_extract(body,'$.kind')='turn_model';
CREATE INDEX IF NOT EXISTS observed_event_recent_messages ON observed_events(
	session_id,COALESCE(json_extract(body,'$.createdAt'),0) DESC,seq DESC
) WHERE json_extract(body,'$.kind') IN ('output','progress','user_message','user_reply');
CREATE TABLE IF NOT EXISTS observed_approvals (
	session_id TEXT NOT NULL REFERENCES observed_sessions(id),
	id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	tool TEXT NOT NULL,
	text TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY(session_id,id)
);
`

const workerNeedsReplyUpdate = `EXISTS(SELECT 1 FROM device_reply_inbox
	WHERE device_id=s.device_id AND supported=0)`

const legacyClaudeCommand = `(trim(json_extract(e.body,'$.text')) GLOB '<command-*'
	OR trim(json_extract(e.body,'$.text')) GLOB '<local-command-*')`

const legacyClaudeExit = `EXISTS(SELECT 1 FROM observed_events e INDEXED BY observed_event_timeline WHERE e.session_id=s.id
	AND json_extract(e.body,'$.kind')='user_message'
	AND trim(json_extract(e.body,'$.text')) GLOB '<command-name>/exit</command-name>*'
	AND ` + observedEventTime + `>=s.status_at)`

const workflowSessions = `SELECT 'w-'||g.id,g.id,t.device_id,t.project_id,g.status,g.updated_at,'workflow',x.agent,x.workspace
		FROM workflow_runs g JOIN workflow_steps step ON step.run_id=g.id AND step.role IN ('develop','s000')
		JOIN tasks t ON t.id=step.task_id JOIN task_execution x ON x.task_id=t.id`

// + removes the column's TEXT affinity without converting the ID. Otherwise
// SQLite scans and decodes every child request for each candidate workflow.
const latestWorkflow = ` NOT EXISTS(SELECT 1 FROM workflow_runs child WHERE json_extract(child.request,'$.revision.previous')=+g.id AND json_extract(child.request,'$.version')=2)`
const manualSessions = `SELECT s.id,s.native_id,s.device_id,s.project_id,
			CASE WHEN source.agent='claude-code' AND s.status='running' AND ` + legacyClaudeExit + ` THEN 'ended' ELSE s.status END,
			s.updated_at,'manual',
			COALESCE(source.agent,'codex'),COALESCE(source.workspace,'')
		FROM observed_sessions s LEFT JOIN observed_session_sources source ON source.session_id=s.id
		WHERE (source.agent IS NOT 'claude-code' OR NOT (` + legacyClaudeExit + ` AND NOT EXISTS (
			SELECT 1 FROM observed_events e INDEXED BY observed_event_recent_messages WHERE e.session_id=s.id
			AND json_extract(e.body,'$.kind') IN ('output','progress','user_message','user_reply')
			AND json_extract(e.body,'$.kind')<>'progress'
			AND trim(json_extract(e.body,'$.text'))<>'' AND NOT ` + legacyClaudeCommand + `
		)))`

// Limit the indexed manual stream before merging workflow rows. Filtering
// subagents, hidden commands and the space must precede both limits.
// Without the partial marker index, SQLite may check every event of each
// ordinary session just to rule out a subagent, especially before ANALYZE.
var firstPageSQL = `WITH recent(id,reference,device_id,project_id,status,updated_at,source,agent,workspace) AS (
 ` + manualSessions + `
 AND (?1='' OR ` + deviceSpaceSQL("s.device_id") + `=?1)
 AND (COALESCE(source.agent,'codex')<>'codex' OR NOT EXISTS (
  SELECT 1 FROM observed_events e INDEXED BY observed_codex_subagent_session WHERE e.session_id=s.id AND ` + codexSubagentMarker + `
 ))
 ORDER BY s.updated_at DESC,s.id LIMIT ?2
), page AS (
 SELECT * FROM recent UNION ALL ` + workflowSessions + ` WHERE ` + latestWorkflow + ` AND (?1='' OR g.space_id=?1)
 UNION ALL ` + managedSessions + ` WHERE tasks.id IN (SELECT task FROM share_tasks)
 AND (?1='' OR ` + deviceSpaceSQL("tasks.device_id") + `=?1)
 ORDER BY updated_at DESC,id LIMIT ?2
)` + sessionSummarySQL + " ORDER BY k.updated_at DESC,k.id"

const managedSessions = `SELECT 't-'||id,id,device_id,project_id,status,updated_at,'managed',` + taskExecutionAgent + `,` + taskExecutionWorkspace + `
		FROM tasks`

const sessionCatalog = `
	WITH all_sessions(id,reference,device_id,project_id,status,updated_at,source,agent,workspace) AS (
		` + managedSessions + `
		UNION ALL
		` + workflowSessions + " WHERE " + latestWorkflow + `
		UNION ALL
		` + manualSessions + `
	), catalog AS (
		SELECT c.* FROM all_sessions c WHERE NOT (c.source='managed' AND EXISTS (
			SELECT 1 FROM workflow_steps step WHERE step.task_id=c.reference
			UNION ALL
			SELECT 1 FROM task_events e JOIN observed_sessions origin ON origin.id=json_extract(e.body,'$.toolTarget')
			WHERE e.task_id=c.reference AND json_extract(e.body,'$.kind')='dispatch_origin'
		)) AND (c.source<>'manual' OR c.agent<>'codex' OR NOT EXISTS (
			SELECT 1 FROM observed_events e INDEXED BY observed_codex_subagent_session WHERE e.session_id=c.id AND ` + codexSubagentMarker + `
		))
	)`

// Keep the full message-kind predicate on the title lookup so SQLite can
// also use the partial message index for its narrower user-only filter.
var sessionSummarySQL = `
	SELECT k.id,k.reference,k.device_id,k.project_id,k.status,k.updated_at,k.source,k.agent,k.workspace,
		CASE WHEN k.source='workflow' THEN g.title WHEN k.source='managed' THEN substr(t.prompt,1,90)
			ELSE COALESCE(NULLIF(TRIM(title.title),''),(
				SELECT substr(json_extract(e.body,'$.text'),1,90) FROM observed_events e INDEXED BY observed_event_recent_messages
				WHERE e.session_id=k.id AND json_extract(e.body,'$.kind') IN ('output','progress','user_message','user_reply')
					AND json_extract(e.body,'$.kind') IN ('user_message','user_reply')
					AND trim(json_extract(e.body,'$.text'))<>''
					AND (k.agent<>'claude-code' OR NOT ` + legacyClaudeCommand + `)
				ORDER BY COALESCE(json_extract(e.body,'$.createdAt'),0),e.seq LIMIT 1
			),'') END AS title,
		CASE WHEN k.source='workflow' THEN substr(json_extract(g.request,'$.prompt'),1,280)
		WHEN k.source='managed' THEN COALESCE((
			SELECT substr(json_extract(e.body,'$.text'),1,280) FROM task_events e
			WHERE e.task_id=t.id AND json_extract(e.body,'$.kind')='output' AND length(trim(json_extract(e.body,'$.text')))>=18
			ORDER BY e.seq DESC LIMIT 1
		),substr(t.prompt,1,280)) ELSE COALESCE((
			SELECT substr(json_extract(e.body,'$.text'),1,280) FROM observed_events e INDEXED BY observed_event_recent_messages
			WHERE e.session_id=k.id AND json_extract(e.body,'$.kind') IN ('output','progress','user_message','user_reply')
				AND (k.agent<>'claude-code' OR NOT ` + legacyClaudeCommand + `)
			ORDER BY COALESCE(json_extract(e.body,'$.createdAt'),0) DESC,e.seq DESC LIMIT 1
		),'') END AS preview,
		CASE WHEN k.source='manual' THEN ` + sessionReplyGranted + ` ELSE 0 END AS can_reply,
		CASE WHEN s.status='running' AND ` + stopTurnGranted + ` THEN ` + observedActiveTurn + ` ELSE '' END AS active_turn,
		CASE WHEN k.source='manual' THEN ` + workerNeedsReplyUpdate + ` ELSE 0 END,
		CASE WHEN k.source='workflow' THEN 0
			WHEN k.source='managed' THEN k.status IN ('completed','failed','stopped')
				AND NOT EXISTS(SELECT 1 FROM workflow_steps step WHERE step.task_id=k.reference)
			ELSE ` + sessionDeletionGranted + ` AND k.agent IN ('codex','claude-code','workbuddy','trae') END,
		COALESCE(j.id,''),COALESCE(j.state,''),COALESCE(j.detail,''),COALESCE(j.expires_at,0),COALESCE(g.space_id,` + deviceSpaceSQL("k.device_id") + `) AS space_id,
		COALESCE((SELECT run_id FROM workflow_steps WHERE k.source='managed' AND task_id=k.reference),''),
		CASE WHEN k.source='managed' THEN COALESCE((` + dispatchOriginSQL + `),'') ELSE '' END
	FROM page k LEFT JOIN tasks t ON k.source='managed' AND t.id=k.reference
	LEFT JOIN workflow_runs g ON k.source='workflow' AND g.id=k.reference
	LEFT JOIN observed_sessions s ON k.source='manual' AND s.id=k.id
	LEFT JOIN observed_session_titles title ON title.session_id=s.id
	LEFT JOIN session_deletions j ON j.id=(SELECT id FROM session_deletions WHERE session_id=k.id ORDER BY rowid DESC LIMIT 1)`

type sessionQuery struct {
	creator                                string
	workspace                              *memberWorkspace
	archived                               bool
	device, agent, source, search, project string
	space                                  string
	beforeAt                               int64
	beforeID                               string
	limit                                  int
	recent                                 bool
	excludeManaged                         bool
}

func parseSessionQuery(r *http.Request) (sessionQuery, error) {
	values := r.URL.Query()
	q := sessionQuery{
		creator: values.Get("creator"), archived: values.Get("archived") == "1", device: values.Get("deviceId"), agent: values.Get("agent"), source: values.Get("source"),
		space:  values.Get("space"),
		search: strings.TrimSpace(values.Get("q")), project: values.Get("project"), beforeAt: math.MaxInt64, limit: 250,
		recent: values.Get("view") == "recent", excludeManaged: values.Get("excludeManaged") == "1",
	}
	if (q.device != "" && !protocol.ValidDeviceID(q.device)) ||
		(q.source != "" && q.source != "manual" && q.source != "managed" && q.source != "workflow") || len(q.search) > 512 {
		return q, errors.New("invalid session filter")
	}
	if q.agent != "" && !protocol.ValidAgent(q.agent) {
		return q, errors.New("invalid agent filter")
	}
	if q.space != "" && !validSpace(q.space) {
		return q, errors.New("space_invalid")
	}
	if q.project != "" && (q.device == "" || !validSessionProject(q.project)) {
		return q, errors.New("invalid session project filter")
	}
	if cursor := values.Get("before"); cursor != "" {
		rawAt, id, found := strings.Cut(cursor, ".")
		at, err := strconv.ParseInt(rawAt, 10, 64)
		if !found || err != nil || at < 0 || !validSessionID(id) {
			return q, errors.New("invalid session cursor")
		}
		q.beforeAt, q.beforeID = at, id
	}
	if raw := values.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 250 {
			return q, errors.New("invalid session page size")
		}
		q.limit = limit
	}
	return q, nil
}

func (q sessionQuery) firstPage() bool {
	return q.creator == "" && q.workspace == nil && q.excludeManaged && q.limit == 11 && q.beforeID == "" && q.beforeAt == math.MaxInt64 && q.device == "" && q.project == "" && q.agent == "" && q.source == "" && q.search == "" && !q.recent
}

// A detail refresh only needs one source and one primary key. Keep the
// same visibility and permission checks as the all_sessions branch.
func summaryQuery(id string) (string, string) {
	const page = "WITH page(id,reference,device_id,project_id,status,updated_at,source,agent,workspace) AS ("
	source := manualSessions + " AND s.id=?1"
	if task, ok := strings.CutPrefix(id, "t-"); ok {
		source, id = managedSessions+" WHERE id=?1", task
	} else if run, ok := strings.CutPrefix(id, "w-"); ok {
		source, id = workflowSessions+" WHERE g.id=?1", run
	}
	return page + source + ")" + sessionSummarySQL, id
}

func historyQuery(q sessionQuery) (string, []any) {
	query, from := sessionCatalog, "catalog"
	args := []any{q.device, q.agent, q.source, q.beforeAt, q.beforeID, q.space}
	if q.workspace != nil {
		query = memberCatalog
		args = append(args, q.workspace.catalogArgs(q.space, q.archived)...)
		args[5] = ""
	}
	if q.project != "" {
		if q.workspace != nil {
			query += memberProjectCatalog
		} else {
			query += sessionProjectCatalog
		}
		from = "project_members"
	}
	query += `, scoped AS (SELECT * FROM ` + from + ` c WHERE (?1='' OR device_id=?1)
		AND (?2='' OR agent=?2) AND (?3='' OR source=?3) AND (updated_at<?4 OR (updated_at=?4 AND id>?5))
		AND (?6='' OR COALESCE((SELECT space_id FROM workflow_runs WHERE c.source='workflow' AND id=c.reference),` + deviceSpaceSQL("c.device_id") + `)=?6)`
	if q.workspace == nil {
		if q.excludeManaged {
			query += " AND (c.source<>'managed' OR EXISTS(SELECT 1 FROM share_tasks a WHERE a.task=c.reference))"
		}
		query += creatorClause(q.creator, "c.", &args)
	}
	if q.project != "" {
		query += " AND project_key=?"
		args = append(args, q.project)
	}
	query += ")"
	switch {
	case q.recent:
		query += `, page AS (
			SELECT * FROM (
				SELECT scoped.*, ROW_NUMBER() OVER (
					PARTITION BY device_id ORDER BY updated_at DESC,id
				) AS device_rank FROM scoped
			) WHERE device_rank<=10
		)` + sessionSummarySQL + " ORDER BY k.updated_at DESC,k.id"
	case q.search != "":
		query += `, page AS (SELECT * FROM scoped), summaries AS (` + sessionSummarySQL + `)
			SELECT summaries.* FROM summaries LEFT JOIN devices d ON summaries.device_id=d.id
			CROSS JOIN (SELECT lower(?) AS value) term
			WHERE instr(lower(summaries.title),term.value)>0 OR instr(lower(summaries.preview),term.value)>0
				OR instr(lower(d.name),term.value)>0 OR instr(lower(summaries.workspace),term.value)>0
				OR instr(lower(replace(summaries.agent,'-',' ')),term.value)>0
				OR instr(lower(summaries.reference),term.value)>0
				OR (summaries.source='manual' AND EXISTS(
					SELECT 1 FROM observed_events e INDEXED BY observed_event_recent_messages
					WHERE e.session_id=summaries.id AND json_extract(e.body,'$.kind') IN ('output','progress','user_message','user_reply')
					AND (summaries.agent<>'claude-code' OR NOT ` + legacyClaudeCommand + `)
					AND instr(lower(json_extract(e.body,'$.text')),term.value)>0))
				OR (summaries.source='managed' AND EXISTS(
					SELECT 1 FROM task_events e WHERE e.task_id=summaries.reference
					AND json_extract(e.body,'$.kind') IN ('output','progress','user_message','user_reply')
					AND instr(lower(json_extract(e.body,'$.text')),term.value)>0))
			ORDER BY summaries.updated_at DESC,summaries.id LIMIT ?`
		args = append(args, q.search, q.limit)
	default:
		query += ", page AS (SELECT * FROM scoped ORDER BY updated_at DESC,id LIMIT ?)" +
			sessionSummarySQL + " ORDER BY k.updated_at DESC,k.id"
		args = append(args, q.limit)
	}
	return query, args
}

func (s *Server) readSessions(ctx context.Context, q sessionQuery) ([]protocol.Session, error) {
	if q.firstPage() {
		return s.querySessions(ctx, s.overviewReader(), "recent", firstPageSQL, q.space, q.limit)
	}
	name := "history"
	if q.search != "" {
		name = "search"
	}
	query, args := historyQuery(q)
	return s.querySessions(ctx, s.sessionReader(), name, query, args...)
}

func (s *Server) querySessions(ctx context.Context, db *sql.DB, name, query string, args ...any) ([]protocol.Session, error) {
	sessions, err := s.scanSessions(ctx, db, name, query, args...)
	if err != nil {
		return nil, err
	}
	// Release the reader before waiting for live Worker state. Keep that
	// wait out of the SQLite query timing as well.
	s.mu.Lock()
	for i := range sessions {
		session := &sessions[i]
		session.Online = s.online[session.DeviceID] != nil
		if session.Online && session.Source == "manual" && session.Agent == protocol.AgentCodex {
			session.CodexService = s.codexServices[session.DeviceID]
		}
	}
	s.mu.Unlock()
	return sessions, nil
}

func (s *Server) scanSessions(ctx context.Context, db *sql.DB, name, query string, args ...any) ([]protocol.Session, error) {
	conn, finish, err := s.readConn(ctx, db, name)
	if err != nil {
		return nil, err
	}
	defer finish()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := []protocol.Session{}
	now := time.Now().UnixMilli()
	for rows.Next() {
		var item protocol.Session
		var deletion protocol.SessionDeletionStatus
		var expires int64
		if err := rows.Scan(&item.ID, &item.Reference, &item.DeviceID, &item.ProjectID, &item.Status, &item.UpdatedAt,
			&item.Source, &item.Agent, &item.Workspace, &item.Title, &item.Preview, &item.CanReply, &item.ActiveTurnID, &item.ReplyNeedsUpdate, &item.CanDelete,
			&deletion.ID, &deletion.State, &deletion.Detail, &expires, &item.SpaceID, &item.WorkflowID, &item.OriginSessionID); err != nil {
			return nil, err
		}
		if deletion.ID != "" {
			status := deletionStatus(deletion, expires, now)
			item.Deletion = &status
		}
		item.TextReplyOnly = item.CanReply && item.Agent != protocol.AgentCodex
		sessions = append(sessions, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := sessionCreators(ctx, conn, sessions); err != nil {
		return nil, err
	}
	return sessions, nil
}

func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	q, err := parseSessionQuery(r)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	read := s.readSessions
	if q.firstPage() {
		read = s.recentPage
	}
	items, err := read(r.Context(), q)
	if err != nil {
		internalError(w, err)
		return
	}
	if q.firstPage() && len(items) > 0 {
		writeSessionPage(w, r, items)
		return
	}
	write(w, http.StatusOK, items)
}

func (s *Server) sessionAgents(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	rows, err := s.sessionReader().QueryContext(r.Context(), sessionCatalog+`
		SELECT DISTINCT device_id,agent FROM catalog c
		WHERE (?1='' OR `+deviceSpaceSQL("c.device_id")+`=?1) ORDER BY device_id,agent`, space)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	agents := map[string][]string{}
	for rows.Next() {
		var device, agent string
		if err := rows.Scan(&device, &agent); err != nil {
			internalError(w, err)
			return
		}
		agents[device] = append(agents[device], agent)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, agents)
}

func (s *Server) sessionSummary(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	item, err := s.readSessionSummary(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, item)
}

func (s *Server) readSessionSummary(ctx context.Context, id string) (protocol.Session, error) {
	query, key := summaryQuery(id)
	items, err := s.querySessions(ctx, s.timelineReader(), "summary", query, key)
	if err != nil {
		return protocol.Session{}, err
	}
	if len(items) == 0 {
		return protocol.Session{}, sql.ErrNoRows
	}
	return items[0], nil
}

func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if taskID, ok := strings.CutPrefix(id, "t-"); ok && protocol.ValidID(taskID) {
		r.SetPathValue("id", taskID)
		s.taskEvents(w, r)
		return
	}
	var exists int
	err := s.db.QueryRowContext(r.Context(), "SELECT 1 FROM observed_sessions WHERE id=?", id).Scan(&exists)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "session not found")
	case err != nil:
		internalError(w, err)
	default:
		s.streamEvents(w, r, func(ctx context.Context, after int64) ([]protocol.Event, error) {
			return s.readStoredEvents(ctx, "SELECT seq,body FROM observed_events WHERE session_id=? AND seq>? ORDER BY seq LIMIT 100", id, after)
		})
	}
}

func (s *Server) approvals(w http.ResponseWriter, r *http.Request) {
	space, ok := requestSpace(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if ctx.Value(workspaceKey{}) != nil {
		space = ""
	}
	now := time.Now().UnixMilli()
	rows, err := s.reader().QueryContext(ctx, `SELECT t.id,t.device_id,t.project_id,a.id,a.can_approve,a.expires_at,json_extract(e.body,'$.text'),
		COALESCE(json_extract(e.body,'$.questions'),'[]'),COALESCE(json_extract(e.body,'$.botChoices'),'[]')
		FROM task_approvals a JOIN tasks t ON t.id=a.task_id JOIN devices d ON d.id=t.device_id
		JOIN task_events e ON e.task_id=t.id AND json_extract(e.body,'$.kind')='approval' AND json_extract(e.body,'$.approvalId')=a.id
		WHERE a.state='pending' AND a.expires_at>?1 AND t.status='running' AND d.revoked=0
		AND (?2='' OR `+deviceSpaceSQL("d.id")+`=?2)`, now, space)
	if err != nil {
		internalError(w, err)
		return
	}
	items := []protocol.Approval{}
	for rows.Next() {
		item := protocol.Approval{Source: "managed", RemoteDecision: true}
		var detail sql.NullString
		var questions, choices string
		if err := rows.Scan(&item.TaskID, &item.DeviceID, &item.ProjectID, &item.ID, &item.CanApprove, &item.ExpiresAt, &detail, &questions, &choices); err != nil {
			rows.Close()
			internalError(w, err)
			return
		}
		if err := json.Unmarshal([]byte(questions), &item.Questions); err != nil {
			rows.Close()
			internalError(w, err)
			return
		}
		if err := json.Unmarshal([]byte(choices), &item.BotChoices); err != nil {
			rows.Close()
			internalError(w, err)
			return
		}
		item.Text = detail.String
		item.SessionID = protocol.ManagedSessionID(item.TaskID)
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		internalError(w, err)
		return
	}
	if ws, ok := ctx.Value(workspaceKey{}).(*memberWorkspace); ok {
		visible := []protocol.Approval{}
		for _, item := range items {
			if ws.inSpace(item.DeviceID, r.URL.Query().Get("space")) && sharedAccess(ctx, s.reader(), ws.member, item.TaskID, "approve") {
				if !canChangeBot(ws.member, item.DeviceID) {
					item.BotChoices = nil
				}
				visible = append(visible, item)
			}
		}
		items = visible
		if len(ws.local) == 0 {
			write(w, 200, items)
			return
		}
	}
	rows, err = s.reader().QueryContext(ctx, `SELECT a.session_id,s.device_id,s.project_id,a.id,a.text,a.expires_at,a.tool,a.tool IN (?,?),COALESCE(o.can_approve,0),o.approval_id IS NOT NULL, COALESCE(CASE WHEN `+revokedDecision()+` THEN '' WHEN q.state IN ('queued','sending') AND q.expires_at<=? THEN 'failed' ELSE q.state END,''),
		CASE WHEN a.tool IN (?,?) THEN `+observedQuestions+` ELSE '[]' END,
		CASE WHEN a.tool=?5 AND a.turn_id<>'' THEN `+codexReplyGranted+` ELSE c.approval_id IS NOT NULL END,
		CASE WHEN c.handoff=1 THEN c.turn_id ELSE '' END
		FROM observed_approvals a LEFT JOIN desktop_approval_options o ON o.session_id=a.session_id AND o.approval_id=a.id
		LEFT JOIN desktop_decisions q ON q.session_id=a.session_id AND q.approval_id=a.id
		JOIN observed_sessions s ON s.id=a.session_id JOIN devices d ON d.id=s.device_id`+claudeQuestionJoin+`
		WHERE a.expires_at>? AND d.revoked=0
		AND NOT EXISTS (SELECT 1 FROM session_replies r WHERE r.id='`+codexFollowupPrefix+`'||a.id AND r.session_id=a.session_id AND r.state IN ('queued','sending','received') AND r.expires_at>?3)
		AND (a.tool<>? OR NOT EXISTS (
			SELECT 1 FROM observed_approvals other WHERE other.session_id=a.session_id AND other.tool<>a.tool AND other.tool<>?5 AND other.expires_at>?
		)) AND (?9='' OR `+deviceSpaceSQL("d.id")+`=?9)`, protocol.DesktopApprovalTool, protocol.DesktopCommandApprovalTool, now, protocol.ClaudeQuestionTool, protocol.CodexQuestionTool, now, protocol.DesktopApprovalTool, now, space)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		item := protocol.Approval{Source: "manual"}
		var answerable bool
		var questions string
		if err := rows.Scan(&item.SessionID, &item.DeviceID, &item.ProjectID, &item.ID, &item.Text, &item.ExpiresAt, &item.Tool, &item.LiveStatus, &item.CanApprove, &item.RemoteDecision, &item.DecisionState, &questions, &answerable, &item.ClaudeHandoffTurnID); err != nil {
			internalError(w, err)
			return
		}
		if ws, ok := ctx.Value(workspaceKey{}).(*memberWorkspace); ok && (!ws.local[item.DeviceID+"/"+item.ProjectID] || !ws.member.Grant.on(item.DeviceID).has("approveLocal")) {
			continue
		}
		if err := json.Unmarshal([]byte(questions), &item.Questions); err != nil {
			internalError(w, err)
			return
		}
		switch item.Tool {
		case protocol.ClaudeQuestionTool:
			item.RemoteDecision = answerable && protocol.ValidQuestions(item.Questions)
			if !item.RemoteDecision {
				item.ClaudeHandoffTurnID = ""
			}
		case protocol.CodexQuestionTool:
			item.RemoteDecision = answerable && len(item.Questions) == 1
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ExpiresAt < items[j].ExpiresAt })
	write(w, http.StatusOK, items)
}

func acceptWorkerEvent(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	return acceptWorkerEventMode(ctx, tx, device, e, false)
}

const replayToolSQL = `UPDATE observed_events SET body=json_set(body,
	'$.text', CASE WHEN COALESCE(json_extract(body,'$.text'),'')='' THEN ?1 ELSE json_extract(body,'$.text') END,
	'$.tool', CASE WHEN ?2<>'' THEN ?3 ELSE COALESCE(json_extract(body,'$.tool'),'') END,
	'$.toolTarget', ?2)
	WHERE session_id=?4 AND json_extract(body,'$.id')=?5 AND json_extract(body,'$.kind')='tool'
	AND (COALESCE(json_extract(body,'$.text'),'')='' OR
		(?2<>'' AND COALESCE(json_extract(body,'$.toolTarget'),'')=''))`

// A paired Hub already has the unique key assigned by eventReplicaKey.
// Without it each replay decodes the whole session on the only writer.
const replayPairedToolSQL = replayToolSQL + " AND hub_cluster_key='event:'||?4||':'||?5"

func acceptWorkerEventMode(ctx context.Context, tx *sql.Tx, device string, e protocol.Event, paired bool) error {
	if !protocol.ValidID(e.ID) || len(e.Text) > protocol.MaxOutput || len(e.ToolTarget) > 640 {
		return errors.New("invalid worker event")
	}
	if len(e.Questions) != 0 {
		claude := e.Tool == protocol.ClaudeQuestionTool && protocol.ValidQuestions(e.Questions)
		codex := e.Tool == protocol.CodexQuestionTool && e.Agent == protocol.AgentCodex && e.TaskID == "" && protocol.ValidCodexQuestions(e.Questions)
		if e.Kind != "approval" || e.CanApprove || !(claude || codex) {
			return errors.New("invalid question request")
		}
	}
	pairReply := paired && protocol.ValidID(e.NativeSessionID) && protocol.ReplyDeliveryEvent(e.Kind)
	if pairReply {
		var exists bool
		id := protocol.SessionID(device, "manual", e.NativeSessionID)
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_replies WHERE id=? AND session_id=?)", e.ControlID, id).Scan(&exists); err != nil || !exists {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO worker_event_receipts(device_id,event_id) VALUES(?,?)", device, e.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	// The receipt row and task state may have arrived on different pages.
	// Replay a verified completion until this node has its terminal state.
	if n == 0 && paired && isWorkflowTaskID(e.TaskID) && e.Kind == "completed" && e.Workflow != nil {
		var pending bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND device_id=? AND status NOT IN ('completed','failed','stopped','skipped'))", e.TaskID, device).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return applyWorkerEventMode(ctx, tx, device, e, true)
		}
	}
	if n == 0 && !pairReply {
		if e.Kind == "tool" && e.Text != "" && protocol.ValidID(e.NativeSessionID) {
			id := protocol.SessionID(device, "manual", e.NativeSessionID)
			query := replayToolSQL
			if paired {
				query = replayPairedToolSQL
			}
			_, err = tx.ExecContext(ctx, query, e.Text, e.ToolTarget, e.Tool, id, e.ID)
		}
		return err
	}
	if e.Kind == protocol.ProjectCreatedEvent {
		return acceptProjectCreation(ctx, tx, device, e)
	}
	if e.Kind == protocol.SessionDeletionResult {
		return acceptSessionDeletionResult(ctx, tx, device, e)
	}
	now := time.Now()
	if e.CreatedAt <= 0 || e.CreatedAt > now.Add(time.Minute).UnixMilli() {
		e.CreatedAt = now.UnixMilli()
	}
	if e.NativeSessionID != "" {
		if e.Kind == "desktop_approval_result" {
			return acceptDesktopDecision(ctx, tx, device, e)
		}
		if e.Kind == "session_action_result" {
			return acceptSessionActionResult(ctx, tx, device, e)
		}
		if protocol.ReplyDeliveryEvent(e.Kind) {
			return acceptSessionReplyResultMode(ctx, tx, device, e, paired)
		}
		if e.Kind == "approval" {
			e.ExpiresAt = min(e.ExpiresAt, e.CreatedAt+observedApprovalWindow(e.Tool).Milliseconds())
		}
		return applyObservedEvent(ctx, tx, device, e)
	}
	return applyWorkerEventMode(ctx, tx, device, e, paired)
}

func observedApprovalWindow(tool string) time.Duration {
	if tool == protocol.ClaudeQuestionTool || tool == protocol.CodexQuestionTool {
		return protocol.ObservedQuestionWindow
	}
	return 2 * time.Minute
}

func applyObservedEvent(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	if !protocol.ValidID(e.NativeSessionID) || !protocol.ValidObservationScope(e.ProjectID) || e.TaskID != "" ||
		(e.TurnID != "" && !protocol.ValidID(e.TurnID)) || len(e.Tool) > 128 || (e.CanApprove && (e.Kind != "approval" || e.Tool != protocol.DesktopCommandApprovalTool)) ||
		(e.SessionTitle != "" && !protocol.ValidName(e.SessionTitle)) ||
		(e.Workspace != "" && !protocol.ValidName(e.Workspace)) {
		return errors.New("invalid manual session event")
	}
	if e.Agent != "" && !protocol.ValidAgent(e.Agent) {
		return errors.New("unknown observed agent")
	}
	if e.Kind == "turn_model" && (e.TurnID == "" || !protocol.ValidCodexModel(e.Model) ||
		(e.ReasoningEffort != "" && !protocol.ValidCodexReasoningEffort(e.ReasoningEffort))) {
		return errors.New("invalid observed model")
	}
	var authorized int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM devices d,json_each(d.projects) p
		WHERE d.id=? AND d.revoked=0 AND json_extract(p.value,'$.id')=?)`, device, e.ProjectID).Scan(&authorized); err != nil {
		return err
	}
	if authorized == 0 {
		return nil
	}
	id := protocol.SessionID(device, "manual", e.NativeSessionID)
	deleted, err := sessionDeleted(ctx, tx, id)
	if err != nil || deleted {
		return err
	}
	if e.Agent == protocol.AgentClaudeCode && e.Kind == "session_ended" {
		var existing bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM observed_sessions WHERE id=?)", id).Scan(&existing); err != nil || !existing {
			return err
		}
	}
	if e.Kind == "user_message" && protocol.ValidID(e.ControlID) {
		var echoed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_replies WHERE id=? AND session_id=?)", e.ControlID, id).Scan(&echoed); err != nil {
			return err
		}
		if echoed {
			receipt := e
			receipt.Kind, receipt.Text, receipt.Success = "reply_result", "原会话已接收", true
			receipt.Attachments = nil
			if e.Agent == "" || e.Agent == protocol.AgentCodex {
				receipt.Text = "Codex 已接收"
			}
			return acceptSessionReplyResult(ctx, tx, device, receipt)
		}
	}
	if len(e.Attachments) != 0 {
		if e.Kind != "user_message" && e.Kind != "output" {
			return errors.New("unexpected observed attachments")
		}
		if err := publishObservedAttachments(ctx, tx, id, &e); err != nil {
			return err
		}
	}
	status := ""
	switch e.Kind {
	case "session_started":
		if e.Tool != protocol.CodexSubagentTool {
			status = "idle"
		}
	case "running":
		status = "running"
	case "output", "tool", "progress", "local_approval_resolved", "user_message", "session_title", "turn_model":
	case "turn_completed", "interrupted", "local_turn_resolved":
		status = "idle"
	case "session_ended":
		status = "ended"
	case "approval":
		status = "running"
		if !protocol.ValidID(e.ApprovalID) || e.ExpiresAt <= 0 || e.ExpiresAt > e.CreatedAt+(observedApprovalWindow(e.Tool)+time.Minute).Milliseconds() ||
			(e.Tool == protocol.ClaudeQuestionTool && (e.Agent != protocol.AgentClaudeCode || !protocol.ValidQuestions(e.Questions))) ||
			(e.Tool == protocol.CodexQuestionTool && (e.Agent != protocol.AgentCodex || !protocol.ValidCodexQuestions(e.Questions))) {
			return errors.New("invalid manual approval")
		}
		if e.Tool == protocol.DesktopCommandApprovalTool {
			var resolved bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM desktop_decisions
				WHERE session_id=? AND approval_id=? AND state='resolved')`, id, e.ApprovalID).Scan(&resolved); err != nil || resolved {
				return err
			}
		}
		if e.Tool == protocol.DesktopApprovalTool || e.Tool == protocol.DesktopCommandApprovalTool {
			if e.ExpiresAt <= time.Now().UnixMilli() {
				return nil
			}
			res, err := tx.ExecContext(ctx, `UPDATE observed_approvals SET expires_at=MAX(expires_at,?)
				WHERE session_id=? AND id=? AND tool=?`, e.ExpiresAt, id, e.ApprovalID, e.Tool)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n > 0 {
				if e.Tool == protocol.DesktopCommandApprovalTool {
					_, err = tx.ExecContext(ctx, `UPDATE desktop_approval_options SET can_approve=? WHERE session_id=? AND approval_id=?`, e.CanApprove, id, e.ApprovalID)
				}
				return err
			}
		}
	default:
		return errors.New("unknown manual session event")
	}
	// A delayed hook can arrive after the rollout for the same turn. Its event
	// remains visible, but it cannot move the session backwards or reopen its inbox.
	var latestStatus string
	var latestAt int64
	err = tx.QueryRowContext(ctx, "SELECT status,status_at FROM observed_sessions WHERE id=?", id).Scan(&latestStatus, &latestAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var statusAt int64
	if status != "" {
		statusAt = e.CreatedAt
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,status_at,updated_at)
		VALUES(?,?,?,?,COALESCE(NULLIF(?,''),'idle'),?,?)
		ON CONFLICT(id) DO UPDATE SET
		  project_id=CASE WHEN excluded.updated_at>=observed_sessions.updated_at THEN excluded.project_id ELSE observed_sessions.project_id END,
		  status=CASE WHEN excluded.status_at>0 AND excluded.status_at>=observed_sessions.status_at THEN excluded.status ELSE observed_sessions.status END,
		  status_at=MAX(observed_sessions.status_at,excluded.status_at),
		  updated_at=MAX(observed_sessions.updated_at,excluded.updated_at)`, id, device, e.NativeSessionID, e.ProjectID, status, statusAt, e.CreatedAt); err != nil {
		return err
	}
	if e.SessionTitle != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO observed_session_titles(session_id,title,updated_at) VALUES(?,?,?)
			ON CONFLICT(session_id) DO UPDATE SET title=excluded.title,updated_at=excluded.updated_at
			WHERE excluded.updated_at>=observed_session_titles.updated_at`, id, e.SessionTitle, e.CreatedAt); err != nil {
			return err
		}
	}
	if e.Agent != "" || e.Workspace != "" {
		agent := e.Agent
		if agent == "" {
			agent = protocol.AgentCodex
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO observed_session_sources(session_id,agent,workspace,updated_at) VALUES(?,?,?,?)
			ON CONFLICT(session_id) DO UPDATE SET workspace=excluded.workspace,updated_at=excluded.updated_at
			WHERE excluded.updated_at>=observed_session_sources.updated_at`, id, agent, e.Workspace, e.CreatedAt); err != nil {
			return err
		}
	}

	switch e.Kind {
	case "approval":
		if !(latestAt >= e.CreatedAt && (latestStatus == "idle" || latestStatus == "ended")) && e.ExpiresAt > time.Now().UnixMilli() {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO observed_approvals(session_id,id,turn_id,tool,text,expires_at) VALUES(?,?,?,?,?,?)",
				id, e.ApprovalID, e.TurnID, e.Tool, e.Text, e.ExpiresAt); err != nil {
				return err
			}
			if e.Tool == protocol.DesktopCommandApprovalTool {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO desktop_approval_options(session_id,approval_id,can_approve) VALUES(?,?,?)`,
					id, e.ApprovalID, e.CanApprove); err != nil {
					return err
				}
			}
			if err := enqueuePush(ctx, tx, e, id); err != nil {
				return err
			}
		}
	case "turn_completed", "interrupted", "session_ended", "local_approval_resolved", "local_turn_resolved":
		if e.Kind == "local_approval_resolved" && e.Tool == protocol.CodexQuestionTool && e.ApprovalID != "" {
			if err := cancelCodexFollowup(ctx, tx, id, e.ApprovalID); err != nil {
				return err
			}
		}
		deleted, err := tx.ExecContext(ctx, `DELETE FROM observed_approvals WHERE session_id=?
			AND expires_at<=CASE WHEN tool IN (?,?) THEN ? ELSE ? END
			AND (?='session_ended' OR ?='' OR turn_id=?)
			AND (?<>'local_approval_resolved' OR ?='' OR tool=?)
			AND (?<>'local_approval_resolved' OR ?='' OR id=?)`, id, protocol.ClaudeQuestionTool, protocol.CodexQuestionTool,
			e.CreatedAt+protocol.ObservedQuestionWindow.Milliseconds(), e.CreatedAt+int64(2*time.Minute/time.Millisecond), e.Kind, e.TurnID, e.TurnID,
			e.Kind, e.Tool, e.Tool, e.Kind, e.ApprovalID, e.ApprovalID)
		if err != nil {
			return err
		}
		if (e.Kind == "local_approval_resolved" || (e.Kind == "local_turn_resolved" && e.Agent != protocol.AgentClaudeCode)) &&
			e.Tool != protocol.ClaudeQuestionTool {
			count, err := deleted.RowsAffected()
			if err != nil || count == 0 {
				return err
			}
		}
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO observed_events(session_id,body) VALUES(?,?)", id, string(data)); err != nil {
		return err
	}
	if e.TurnID != "" && (e.Kind == "turn_completed" || e.Kind == "interrupted") {
		// Avoid broadcasting a historical import or a user-initiated stop.
		if e.CreatedAt >= time.Now().Add(-2*time.Minute).UnixMilli() && (e.Kind == "turn_completed" || e.Tool == protocol.CodexTurnErrorTool) {
			notice := e
			notice.Kind = "completed"
			if e.Kind == "interrupted" {
				notice.Kind = "failed"
			}
			if err := enqueuePush(ctx, tx, notice, id); err != nil {
				return err
			}
		}
		return finishRepliesForObservedTurn(ctx, tx, device, id, e)
	}
	return nil
}
