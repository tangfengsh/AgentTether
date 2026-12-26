package hub

import (
	"agenttether/internal/protocol"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

// Member secrets never enter app_sessions or app_grants. A legacy Hub must
// never mistake a member for an unrestricted operator, even during rollout.
const sharingSchema = `
CREATE TABLE IF NOT EXISTS share_members(
 id TEXT PRIMARY KEY, policy TEXT NOT NULL, revision TEXT NOT NULL,
 invitation TEXT NOT NULL DEFAULT '', deadline INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS share_logins(
 digest TEXT PRIMARY KEY, member TEXT NOT NULL, client TEXT NOT NULL, expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS share_user ON share_logins(member);
CREATE TABLE IF NOT EXISTS share_tasks(
 task TEXT PRIMARY KEY, member TEXT NOT NULL, revision TEXT NOT NULL, options TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS share_creator ON share_tasks(member);
CREATE TABLE IF NOT EXISTS share_skills(
 member TEXT PRIMARY KEY, skills TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS share_audit(
 id TEXT PRIMARY KEY, actor TEXT NOT NULL, action TEXT NOT NULL, target TEXT NOT NULL, stamp INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS share_history ON share_audit(stamp);
` + memberPushSchema

type grant struct {
	All         bool
	Devices     []string
	Projects    []string // device/project; empty only means all when AllProjects is set
	AllProjects bool
	Rights      []string
	Git         string
	Skills      []string
	AllSkills   bool
	Blocked     map[string][]string `json:",omitempty"`
}
type member struct {
	ID, Name, Author, Email string
	Disabled                bool
	Until                   int64
	Grant                   grant
	Revision                string
	Deadline                int64
}

func (m member) active() bool {
	return !m.Disabled && (m.Until == 0 || m.Until > time.Now().UnixMilli())
}
func (g grant) device(id string) bool { return g.All || slices.Contains(g.Devices, id) }
func (g grant) project(d, p string) bool {
	return g.device(d) && (g.AllProjects || slices.Contains(g.Projects, d+"/"+p))
}
func (g grant) has(right string) bool { return slices.Contains(g.Rights, right) }

// Device restrictions can narrow the member's grant, never add rights.
func (g grant) on(device string) grant {
	blocked := g.Blocked[device]
	if len(blocked) == 0 {
		return g
	}
	g.Rights = slices.DeleteFunc(slices.Clone(g.Rights), func(r string) bool { return slices.Contains(blocked, r) })
	if slices.Contains(blocked, "localSkills") {
		g.Skills = nil
		g.AllSkills = false
	}
	if slices.Contains(blocked, "localGit") && g.Git != "personal" {
		if g.Git == "choice" {
			g.Git = "personal"
		} else {
			g.Rights = slices.DeleteFunc(g.Rights, func(r string) bool { return r == "pull" || r == "push" || r == "pr" })
		}
	}
	return g
}
func (s *Server) sharingPrimary() bool {
	return s.cluster == nil || (s.cluster.options.Node == protocol.HomeHub && s.cluster.peerMembers.Load())
}
func (s *Server) sharingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/app/sharing/stats", s.operator(s.memberStats))
	for _, route := range workspaceRoutes {
		mux.HandleFunc(route, s.operator(denyMember))
	}
	mux.HandleFunc("GET /v1/app/sharing", s.operator(s.members))
	mux.HandleFunc("POST /v1/app/sharing", s.operator(s.manageMember))
	mux.HandleFunc("GET /v1/app/shared", s.operator(denyMember))
	mux.HandleFunc("POST /v1/app/shared", s.operator(denyMember))
	mux.HandleFunc("GET /v1/app/shared/{id}", s.operator(denyMember))
}
func denyMember(w http.ResponseWriter, r *http.Request) { fail(w, 403, "未获授权") }
func memberDigest(token string) string {
	v := sha256.Sum256([]byte(token))
	return protocol.Encode(v[:])
}
func audit(ctx context.Context, tx *sql.Tx, actor, action, target string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO share_audit VALUES(?,?,?,?,?)", protocol.Token(), actor, action, target, time.Now().UnixMilli())
	return err
}
func (s *Server) members(w http.ResponseWriter, r *http.Request) {
	if !s.sharingPrimary() {
		fail(w, 503, "请升级主备 Hub 并在主节点管理成员")
		return
	}
	db := s.reader()
	rows, err := db.QueryContext(r.Context(), "SELECT policy,revision,deadline FROM share_members ORDER BY rowid")
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	list := []member{}
	for rows.Next() {
		var m member
		var raw, rev string
		var deadline int64
		if err = rows.Scan(&raw, &rev, &deadline); err != nil {
			internalError(w, err)
			return
		}
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			internalError(w, err)
			return
		}
		m.Revision = rev
		m.Deadline = deadline
		list = append(list, m)
	}
	if err = rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	devices, err := s.devices(r.Context())
	if err != nil {
		internalError(w, err)
		return
	}
	type activity struct {
		Actor, Action, Target string
		Stamp                 int64
	}
	events := []activity{}
	logs, err := db.QueryContext(r.Context(), "SELECT actor,action,target,stamp FROM share_audit ORDER BY stamp DESC LIMIT 100")
	if err != nil {
		internalError(w, err)
		return
	}
	defer logs.Close()
	for logs.Next() {
		var a activity
		if err = logs.Scan(&a.Actor, &a.Action, &a.Target, &a.Stamp); err != nil {
			internalError(w, err)
			return
		}
		events = append(events, a)
	}
	if err = logs.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, 200, map[string]any{"members": list, "devices": devices, "audit": events})
}
func (s *Server) manageMember(w http.ResponseWriter, r *http.Request) {
	if !s.sharingPrimary() {
		fail(w, 503, "请升级主备 Hub 并在主节点管理成员")
		return
	}
	var req struct {
		Action string
		Member member
	}
	if !readRequest(w, r, &req) {
		return
	}
	m := req.Member
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	code := ""
	revision := protocol.Token()
	if req.Action == "invite" || req.Action == "reinvite" {
		code = protocol.Token()
	}
	deadline := time.Now().Add(10 * time.Minute).UnixMilli()
	switch req.Action {
	case "invite", "edit":
		if !protocol.ValidName(m.Name) || !protocol.ValidGitIdentity(m.Author, m.Email) || !slices.Contains([]string{"local", "personal", "choice"}, m.Grant.Git) || m.Until < 0 {
			fail(w, 400, "请检查姓名、提交邮箱和 Git 授权")
			return
		}
		if m.Grant.Skills == nil {
			m.Grant.Skills = []string{}
		}
		if m.Grant.Rights == nil {
			m.Grant.Rights = []string{}
		}
		if m.Grant.Devices == nil {
			m.Grant.Devices = []string{}
		}
		if m.Grant.Projects == nil {
			m.Grant.Projects = []string{}
		}
		for _, n := range m.Grant.Skills {
			if !protocol.ValidSkillName(n) {
				fail(w, 400, "无效 Skill 名称")
				return
			}
		}
		if req.Action == "invite" {
			m.ID = "u-" + protocol.Token()
		}
		expected := m.Revision
		m.Revision = ""
		m.Deadline = 0
		raw, _ := json.Marshal(m)
		var res sql.Result
		if req.Action == "invite" {
			res, err = tx.ExecContext(ctx, "INSERT INTO share_members VALUES(?,?,?,?,?)", m.ID, string(raw), revision, memberDigest(code), deadline)
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE share_members SET policy=json_set(?, '$.workspace',json_extract(policy,'$.workspace')),revision=?,invitation='',deadline=0 WHERE id=? AND revision=?`, string(raw), revision, m.ID, expected)
		}
		if err == nil {
			if n, _ := res.RowsAffected(); n != 1 {
				fail(w, 409, "授权已变更，请刷新")
				return
			}
		}
	case "remove", "reinvite":
		var res sql.Result
		if req.Action == "remove" {
			res, err = tx.ExecContext(ctx, "DELETE FROM share_members WHERE id=? AND revision=?", m.ID, m.Revision)
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE share_members SET invitation=?,deadline=? WHERE id=? AND revision=?
 AND NOT json_extract(policy,'$.Disabled') AND (json_extract(policy,'$.Until')=0 OR json_extract(policy,'$.Until')>?)`,
				memberDigest(code), deadline, m.ID, m.Revision, time.Now().UnixMilli())
		}
		if err == nil {
			if n, _ := res.RowsAffected(); n != 1 {
				fail(w, 409, "授权已变更，请刷新")
				return
			}
		}
	default:
		fail(w, 400, "无效操作")
		return
	}
	if err == nil && (req.Action == "remove" || req.Action == "edit") {
		// Invalidate outstanding requests as part of the grant change.
		var ids []string
		ids, err = queryIDs(ctx, tx, `SELECT t.id FROM tasks t JOIN share_tasks s ON s.task=t.id WHERE (s.member=?1 OR json_extract(s.options,'$.Responder')=?1) AND t.status IN ('queued','dispatching','claimed','running') AND NOT EXISTS (SELECT 1 FROM task_controls c WHERE c.task_id=t.id AND c.kind='stop')`, m.ID)
		for _, id := range ids {
			if err != nil {
				break
			}
			err = storeControl(ctx, tx, id, protocol.Control{ID: "stop-" + protocol.Token(), Kind: "stop"})
		}
	}
	if err == nil && (req.Action == "remove" || req.Action == "edit" && m.Disabled) {
		_, err = tx.ExecContext(ctx, "DELETE FROM share_logins WHERE member=?", m.ID)
	}
	if err == nil && req.Action == "remove" {
		_, err = tx.ExecContext(ctx, "DELETE FROM share_skills WHERE member=?", m.ID)
	}
	if err == nil {
		err = audit(ctx, tx, currentApp(r).ID, req.Action, m.ID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if req.Action == "edit" || req.Action == "remove" {
		s.memberTokens.Delete(m.ID)
	}
	origin := s.origin
	if s.mobileWebOrigin != "" {
		origin = s.mobileWebOrigin
	}
	w.Header().Set("Cache-Control", "no-store")
	write(w, 200, map[string]any{"id": m.ID, "origin": origin, "code": code, "expiresAt": deadline})
}

func (s *Server) pairMember(w http.ResponseWriter, r *http.Request, hash [32]byte, client string) {
	ctx := r.Context()
	if !s.sharingPrimary() {
		fail(w, 401, "invalid or expired link code")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, `UPDATE share_members SET invitation='',deadline=0 WHERE invitation=? AND deadline>? RETURNING policy`, protocol.Encode(hash[:]), time.Now().UnixMilli()).Scan(&raw)
	var m member
	if err != nil || json.Unmarshal([]byte(raw), &m) != nil || !m.active() {
		fail(w, 401, "invalid or expired link code")
		return
	}
	token := protocol.Token()
	expires := time.Now().Add(nativeSessionTTL).UnixMilli()
	app := appSession{Client: client, ExpiresAt: expires}
	if app.browser() {
		if c, e := r.Cookie(appCookie); e == nil && validSecret(c.Value) {
			var exists bool
			h := sha256.Sum256([]byte(c.Value))
			if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM app_sessions WHERE token_hash=?) OR EXISTS(SELECT 1 FROM share_logins WHERE digest=? AND expires>?)", h[:], memberDigest(c.Value), time.Now().UnixMilli()).Scan(&exists); e != nil || exists {
				fail(w, 409, "已有登录，请使用独立浏览器配置或先退出当前账号")
				return
			}
		}
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO share_logins VALUES(?,?,?,?)", memberDigest(token), m.ID, client, expires)
	if err == nil {
		err = audit(ctx, tx, m.ID, "join", client)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if app.browser() {
		setAppCookie(w, token, int(nativeSessionTTL.Seconds()))
		token = ""
	}
	w.Header().Set("Cache-Control", "no-store")
	write(w, 201, map[string]any{"client": client, "token": token, "expiresAt": expires})
}
func (s *Server) memberLogin(r *http.Request, digest string, bearer bool) (member, appSession, bool) {
	ctx := r.Context()
	var raw, rev string
	var a appSession
	err := s.reader().QueryRowContext(ctx, `SELECT m.policy,m.revision,l.client,l.expires FROM share_logins l JOIN share_members m ON l.member=m.id WHERE l.digest=? AND l.expires>?`, digest, time.Now().UnixMilli()).Scan(&raw, &rev, &a.Client, &a.ExpiresAt)
	var m member
	if err != nil || json.Unmarshal([]byte(raw), &m) != nil || !m.active() || a.browser() == bearer || a.browser() && (a.Client == mobileWebClient) != isMobileWeb(r) {
		return member{}, appSession{}, false
	}
	m.Revision = rev
	return m, a, true
}
func (s *Server) memberRequest(w http.ResponseWriter, r *http.Request, token string, bearer bool) {
	ctx := r.Context()
	digest := memberDigest(token)
	m, a, ok := s.memberLogin(r, digest, bearer)
	if !ok {
		fail(w, 401, "sign in required")
		return
	}
	rev := m.Revision
	w.Header().Set("Cache-Control", "no-store")
	if !s.sharingPrimary() && !s.confirmMember(r, digest, rev) {
		fail(w, 503, "主 Hub 暂时无法确认授权")
		return
	}
	if slices.Contains(workspaceRoutes, r.Pattern) {
		s.workspaceRequest(w, r, m, digest)
		return
	}
	switch r.Pattern {
	case "GET /v1/app/me":
		write(w, 200, map[string]any{"client": a.Client, "expiresAt": a.ExpiresAt, "member": m, "memberWorkspace": true, "managedFollowups": true, "replyScope": memberDigest("scope:" + digest), "hubPair": s.clusterProfile(), "pushProviders": s.push.providers(), "webPushKey": s.push.webPublic})
	case "POST /v1/app/notifications", "DELETE /v1/app/notifications/{provider}":
		s.memberPush(w, r, digest, a.Client)
	case "POST /v1/app/logout":
		if _, err := s.db.ExecContext(ctx, "DELETE FROM share_logins WHERE digest=?", digest); err != nil {
			internalError(w, err)
			return
		}
		if a.browser() {
			setAppCookie(w, "", -1)
		}
		w.WriteHeader(204)
	case "GET /v1/app/shared":
		s.memberHome(w, r, m)
	case "GET /v1/app/shared/{id}":
		s.memberDetail(w, r, m)
	case "POST /v1/app/shared":
		if !s.sharingPrimary() {
			fail(w, 503, "请切换至主 Hub 进行操作")
			return
		}
		s.memberAction(w, r, m)
	default:
		denyMember(w, r)
	}
}
