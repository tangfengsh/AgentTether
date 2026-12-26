package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
)

func TestMemberLocalSessions(t *testing.T) {
	const origin = "https://local.test"
	h, err := New(filepath.Join(t.TempDir(), "test.db"), origin, protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := h.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	d, other := protocol.Token(), protocol.Token()
	for _, device := range []string{d, other} {
		exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,'darwin',?,?)`, device, "PC", make([]byte, 32), `[{"id":"repo","name":"Repo","codexReplies":true,"sessionActions":["stop"]},{"id":"_agent_sessions","name":"All","observeOnly":true,"codexReplies":true}]`)
	}
	create := func(device, ref, project string) string {
		id := protocol.SessionID(device, "manual", ref)
		exec("INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,?,?,'running',?)", id, device, ref, project, now)
		exec(`INSERT INTO observed_events(session_id,body) VALUES(?, '{"kind":"running","turnId":"turn1","createdAt":10}')`, id)
		exec(`INSERT INTO observed_approvals VALUES(?, 'ask1','turn1',?,'check',?)`, id, protocol.DesktopCommandApprovalTool, now+60000)
		exec(`INSERT INTO desktop_approval_options VALUES(?,'ask1',1)`, id)
		return id
	}
	id := create(d, "allowed", "repo")
	wide := create(d, "observed", protocol.AllAgentSessionsID)
	hidden := create(other, "secret", "repo")
	exec(`INSERT INTO observed_session_sources VALUES(?,'codex','Repo',?)`, wide, now)
	login := func(g grant) string {
		key := protocol.Token()
		m := member{ID: "u-" + protocol.Token(), Name: "User", Grant: g}
		data, _ := json.Marshal(m)
		exec("INSERT INTO share_members(id,policy,revision) VALUES(?,?,?)", m.ID, string(data), protocol.Token())
		exec("INSERT INTO share_logins VALUES(?,?,'ios',?)", memberDigest(key), m.ID, now+600000)
		return key
	}
	do := func(key, method, path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, origin+"/v1/app/workspace/"+path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	g := grant{Devices: []string{d}, Projects: []string{d + "/repo"}, Rights: []string{"others", "replyOthers", "approveOthers", "operateLocal", "approveLocal"}}
	base := "sessions/" + id
	decision := base + "/approvals/ask1/decision"
	none := login(g)
	do(none, "GET", base, "", 403)
	do(none, "POST", decision, "{}", 403)
	g.Rights = []string{"viewLocal", "others", "reply", "approve"}
	view := login(g)
	t.Run("member file previews", func(t *testing.T) {
		const file = "/project/Task.java"
		res, err := h.db.Exec(`INSERT INTO observed_events(session_id,body) VALUES(?, '{"kind":"output","text":"[Task.java:116](/project/Task.java:116)"}')`, id)
		if err != nil {
			t.Fatal(err)
		}
		seq, _ := res.LastInsertId()
		body := fmt.Sprintf(`{"localFile":"/project/Task.java:116","seq":%d}`, seq)
		route := base + "/local-report"
		do(none, "POST", route, body, 403)
		for _, otherID := range []string{wide, hidden} {
			do(view, "POST", "sessions/"+otherID+"/local-report", body, 403)
		}
		do(view, "POST", route, strings.Replace(body, "Task.java", "Other.java", 1), 403)
		do(view, "POST", route, `{"url":"http://localhost:8080/"}`, 403)
		if msg := do(view, "POST", route, body, 503); !strings.Contains(msg, "电脑离线") {
			t.Fatal(msg)
		}
		caps := reportCapabilities{shared: true, fromMessage: true, sessionFiles: true}
		h.mu.Lock()
		h.online[d] = &websocket.Conn{}
		h.workerLocalReports[d] = caps
		h.mu.Unlock()
		defer func() { h.mu.Lock(); delete(h.online, d); delete(h.workerLocalReports, d); h.mu.Unlock() }()
		do(view, "GET", fmt.Sprintf("%s?localFile=%s&seq=%d", route, file, seq), "", 303)
		const mobileOrigin = "https://phone.test"
		h.assets = http.NotFoundHandler()
		mobile, err := h.EnableMobileWeb(mobileOrigin)
		if err != nil {
			t.Fatal(err)
		}
		phoneLogin := func() string {
			key := login(g)
			exec("UPDATE share_logins SET client=? WHERE digest=?", mobileWebClient, memberDigest(key))
			return key
		}
		key := phoneLogin()
		call := func(method, path, token, body string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(method, mobileOrigin+path, strings.NewReader(body))
			r.Header.Set("Origin", mobileOrigin)
			r.AddCookie(&http.Cookie{Name: appCookie, Value: token})
			w := httptest.NewRecorder()
			mobile.ServeHTTP(w, r)
			return w
		}
		var ticket struct{ Path string }
		response := call("POST", "/v1/app/workspace/"+route, key, body)
		if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &ticket) != nil {
			t.Fatal(response.Code, response.Body)
		}
		get := func(token string) *httptest.ResponseRecorder {
			return call("GET", strings.Split(ticket.Path, "#")[0], token, "")
		}
		if w := get(phoneLogin()); w.Code != 404 {
			t.Fatal("ticket transferred", w.Code)
		}
		for _, revoked := range []bool{false, true} {
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- get(key) }()
			deadline := time.Now().Add(3 * time.Second)
			for {
				jobs := h.takeLocalReportReads(d, 1, caps)
				if len(jobs) == 1 {
					job := jobs[0]
					if job.MessageFile != protocol.ProjectOnlyMessageFile || job.FileScope.ProjectID != "repo" {
						t.Fatal("incorrect file scope")
					}
					if revoked {
						exec("DELETE FROM share_logins WHERE digest=?", memberDigest(key))
					}
					target, _ := job.Resource(job.URL)
					h.reports.mu.Lock()
					h.reports.pending[job.ID].result <- localReportResult{status: 200, body: []byte("class Task {}"), finalURL: target}
					h.reports.mu.Unlock()
					break
				}
				select {
				case w := <-done:
					t.Fatalf("preview failed %d %s", w.Code, w.Body)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("no file read")
				}
				time.Sleep(time.Millisecond)
			}
			w := <-done
			if revoked && (w.Code != 403 || strings.Contains(w.Body.String(), "class Task")) || !revoked && (w.Code != 200 || !strings.Contains(w.Body.String(), "class Task")) {
				t.Fatal(w.Code, w.Body)
			}
		}
		if get(key).Code != 404 {
			t.Fatal("logged out ticket reused")
		}
	})

	for _, path := range []string{"sessions", "sessions?view=recent", "sessions?project=id:repo&deviceId=" + d, "sessions?source=manual"} {
		data := do(view, "GET", path, "", 200)
		if !strings.Contains(data, id) || strings.Contains(data, wide) || strings.Contains(data, hidden) || strings.Contains(data, "canReply\":true") {
			t.Fatal(path, data)
		}
	}
	if projects := do(view, "GET", "session-projects", "", 200); !strings.Contains(projects, "id:repo") || strings.Contains(projects, "name:Repo") || strings.Contains(projects, other) {
		t.Fatal(projects)
	}
	for _, suffix := range []string{"", "/timeline", "/events?after=0"} {
		do(view, "GET", base+suffix, "", 200)
		do(view, "GET", "sessions/"+wide+suffix, "", 403)
		do(view, "GET", "sessions/"+hidden+suffix, "", 403)
	}
	do(view, "PUT", base+"/archive", `{"archived":true}`, 204)
	if strings.Contains(do(view, "GET", "sessions", "", 200), id) || !strings.Contains(do(view, "GET", "sessions?archived=1", "", 200), id) {
		t.Fatal("local archive")
	}
	for _, path := range []string{base + "/actions", base + "/replies", decision} {
		do(view, "POST", path, "{}", 403)
	}
	if strings.Contains(do(view, "GET", "approvals", "", 200), id) {
		t.Fatal("view granted approval")
	}
	g.AllProjects = true
	g.Rights = []string{"viewLocal", "approveLocal"}
	reviewer := login(g)
	if !strings.Contains(do(reviewer, "GET", "sessions", "", 200), wide) {
		t.Fatal("device-wide sessions missing")
	}
	if data := do(reviewer, "GET", "sessions?project=name:Repo&deviceId="+d, "", 200); !strings.Contains(data, wide) || strings.Contains(data, id) {
		t.Fatal(data)
	}
	approvals := do(reviewer, "GET", "approvals", "", 200)
	if !strings.Contains(approvals, id) || strings.Contains(approvals, hidden) {
		t.Fatal(approvals)
	}
	do(reviewer, "POST", base+"/replies", "{}", 403)
	do(reviewer, "POST", decision, `{"decision":"accept"}`, 202)
	g.Rights = []string{"viewLocal", "operateLocal"}
	g.Blocked = map[string][]string{d: {"viewLocal"}}
	do(login(g), "GET", base, "", 403)
	g.Rights = append(g.Rights, "approveLocal")
	g.Blocked = map[string][]string{d: {"operateLocal", "approveLocal"}}
	restricted := login(g)
	do(restricted, "GET", base, "", 200)
	do(restricted, "POST", base+"/replies", "{}", 403)
	do(restricted, "POST", decision, "{}", 403)
	g.Rights = []string{"viewLocal", "operateLocal"}
	g.Blocked = nil
	operator := login(g)
	const upload = "/attachments?name=hello.txt"
	do(view, "POST", base+upload, "draft", 403)
	var attachment protocol.Attachment
	raw := do(operator, "POST", base+upload, "draft", 201)
	if err := json.Unmarshal([]byte(raw), &attachment); err != nil || attachment.ID == "" {
		t.Fatal(raw)
	}
	path := base + "/attachments/" + attachment.ID
	do(operator, "GET", path, "", 200)
	do(reviewer, "GET", path, "", 404)
	exec("UPDATE session_attachments SET published=1 WHERE id=?", attachment.ID)
	do(reviewer, "GET", path, "", 200)
	do(none, "GET", path, "", 403)
	do(operator, "POST", decision, "{}", 403)
	do(operator, "POST", base+"/actions", `{"kind":"stop","turnId":"turn1","id":"stop1"}`, 202)
	do(operator, "POST", base+"/replies", `{"id":"reply1","text":"hello"}`, 202)
	do(operator, "GET", base+"/replies/reply1", "", 200)
	check := func(allowed bool) {
		t.Helper()
		ctx := context.Background()
		tx, err := h.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		r, err := takeSessionReply(ctx, tx, d, false, true)
		if err != nil || (r != nil) != allowed {
			t.Fatal("reply", r, err)
		}
		a, err := takeSessionAction(ctx, tx, d)
		if err != nil || (a != nil) != allowed {
			t.Fatal("stop", a, err)
		}
		v, err := takeDesktopDecision(ctx, tx, d)
		if err != nil || (v != nil) != allowed {
			t.Fatal("approve", v, err)
		}
	}
	check(true)
	exec("UPDATE share_members SET revision='changed'")
	check(false)
	g.Rights = append(g.Rights, "approveLocal")
	replacement := login(g)
	do(replacement, "POST", decision, `{"decision":"decline"}`, 202)
	do(replacement, "POST", base+"/replies", `{"id":"reply2","text":"new"}`, 202)
	exec("UPDATE devices SET revoked=1 WHERE id=?", d)
	do(replacement, "GET", base, "", 403)
	check(false)
}
