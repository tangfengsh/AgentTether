package hub

import (
	"agenttether/internal/protocol"
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestShareMemberBoundaryAndMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	secret := protocol.Token()
	const origin = "https://local.test"
	h, err := New(path, origin, secret)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, auth string, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, origin+"/v1/app/"+path, bytes.NewReader(b))
		req.Header.Set("Origin", origin)
		if strings.HasPrefix(auth, "cookie:") {
			req.AddCookie(&http.Cookie{Name: appCookie, Value: strings.TrimPrefix(auth, "cookie:")})
		} else if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		res := httptest.NewRecorder()
		h.Handler().ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s expected %d got %d: %s", method, path, status, res.Code, res.Body)
		}
		return res
	}
	login := do("POST", "login", "", map[string]string{"token": secret}, 201)
	owner := "cookie:" + login.Result().Cookies()[0].Value
	d, extra := protocol.Token(), protocol.Token()
	for _, id := range []string{d, extra} {
		_, err = h.db.Exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,'darwin',?,?)`, id, "Test", make([]byte, 32), `[{"id":"repo","name":"Repo","location":"private-path"},{"id":"hidden","name":"hidden"}]`)
		if err != nil {
			t.Fatal(err)
		}
	}
	// Simulate the original store and a pending owner pairing before migration.
	pair := do("POST", "link-codes", owner, nil, 201)
	var old struct{ Code string }
	json.Unmarshal(pair.Body.Bytes(), &old)
	if _, err = h.db.Exec("DROP TABLE share_members;DROP TABLE share_logins; DROP TABLE share_audit;DROP TABLE share_tasks;DROP TABLE share_skills"); err != nil {
		t.Fatal(err)
	}
	h.Close()
	h, err = New(path, origin, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	do("GET", "me", owner, nil, 200)
	preview := func(code string, status int) map[string]string {
		t.Helper()
		res := do("POST", "pair/recipient", "", map[string]string{"code": code}, status)
		var result map[string]string
		if res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &result) != nil {
			t.Fatal("invalid pairing preview")
		}
		return result
	}
	if got := preview(old.Code, 200); got["role"] != "owner" {
		t.Fatal("wrong recipient for an existing owner link")
	}
	do("POST", "pair", "", map[string]string{"client": "ios", "code": old.Code}, 201)
	preview(old.Code, 401)
	m := member{Name: "Jane", Author: "Jane Doe", Email: "jane@example.com", Grant: grant{Devices: []string{d}, Projects: []string{d + "/repo"}, Rights: []string{"create", "codex", "reply", "privateSkills"}, Git: "local"}}
	invite := func(m member) string {
		t.Helper()
		v := do("POST", "sharing", owner, map[string]any{"Action": "invite", "Member": m}, 200)
		var grant struct{ Code string }
		if json.Unmarshal(v.Body.Bytes(), &grant) != nil || !validSecret(grant.Code) {
			t.Fatal("missing invite")
		}
		in := map[string]string{"client": "ios", "code": grant.Code}
		var auth struct{ Token string }
		if json.Unmarshal(do("POST", "pair", "", in, 201).Body.Bytes(), &auth) != nil || !validSecret(auth.Token) {
			t.Fatal("missing session")
		}
		do("POST", "pair", "", in, 401)
		return auth.Token
	}
	a, b := invite(m), invite(m)
	t.Run("two devices for one member", func(t *testing.T) {
		var profile struct{ Member member }
		if err := json.Unmarshal(do("GET", "me", a, nil, 200).Body.Bytes(), &profile); err != nil {
			t.Fatal(err)
		}
		recipient := member{ID: profile.Member.ID, Revision: profile.Member.Revision}
		link := func() string {
			t.Helper()
			var result struct{ Code string }
			in := map[string]any{"Action": "reinvite", "Member": recipient}
			if json.Unmarshal(do("POST", "sharing", owner, in, 200).Body.Bytes(), &result) != nil || !validSecret(result.Code) {
				t.Fatal("missing member link")
			}
			return result.Code
		}
		first, second := link(), link()
		preview(first, 401)
		if got := preview(second, 200); got["role"] != "member" || got["name"] != m.Name || len(got) != 2 {
			t.Fatal("member preview must only show role and name")
		}
		var auth struct{ Token string }
		code := map[string]string{"client": "android", "code": second}
		if json.Unmarshal(do("POST", "pair", "", code, 201).Body.Bytes(), &auth) != nil || !validSecret(auth.Token) {
			t.Fatal("missing second device login")
		}
		preview(second, 401)
		do("GET", "login-sessions", auth.Token, nil, 403)
		result := do("GET", "login-sessions", owner, nil, 200)
		var items []loginSession
		if json.Unmarshal(result.Body.Bytes(), &items) != nil || strings.Contains(result.Body.String(), memberDigest(auth.Token)) {
			t.Fatal("invalid login session list")
		}
		var id string
		for _, item := range items {
			if item.Client == "android" && item.MemberName == m.Name && item.MemberEmail == m.Email && item.CreatedAt > 0 {
				id = item.ID
			}
		}
		if id == "" {
			t.Fatal("member device was not attributed")
		}
		do("DELETE", "login-sessions/"+id, a, nil, 403)
		do("DELETE", "login-sessions/"+id, owner, nil, 204)
		do("GET", "me", auth.Token, nil, 401)
		do("GET", "me", a, nil, 200)
		do("GET", "me", b, nil, 200)
		recipient.Revision = protocol.Token()
		do("POST", "sharing", owner, map[string]any{"Action": "reinvite", "Member": recipient}, 409)
	})
	personal := m
	personal.Grant.Git = "personal"
	personal.Grant.Rights = []string{"codex", "create", "pull"}
	personalLogin := invite(personal)
	checkPersonal := func() {
		t.Helper()
		const repo = "https://example.test/org/repo.git"
		credential := protocol.Token()
		do("POST", "shared", personalLogin, sharedOptions{Action: "credentials", Token: credential, Repository: repo}, 204)
		create := sharedOptions{Action: "create", Device: d, Project: "repo", Agent: "codex", Prompt: "fetch", Pull: true}
		do("POST", "shared", personalLogin, create, 403)
		create.PersonalGit = true
		var job protocol.Task
		if err := json.Unmarshal(do("POST", "shared", personalLogin, create, 201).Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.db.Exec("UPDATE devices SET public_key=?", []byte(pub)); err != nil {
			t.Fatal(err)
		}
		if _, err = h.db.Exec("UPDATE tasks SET status='running' WHERE id=?", job.ID); err != nil {
			t.Fatal(err)
		}
		lease := func(device, repository string, want int) {
			t.Helper()
			path := "/v1/workers/member-tasks/" + job.ID + "?action=pull&repository=" + memberDigest(repository)
			req := httptest.NewRequest("GET", origin+path, nil)
			stamp := strconv.FormatInt(time.Now().Unix(), 10)
			req.Header.Set("X-AgentTether-Device", device)
			req.Header.Set("X-AgentTether-Time", stamp)
			req.Header.Set("X-AgentTether-Signature", protocol.Encode(ed25519.Sign(key, protocol.WorkerRequestProof("member-task", origin, device, "GET", path, stamp, ""))))
			res := httptest.NewRecorder()
			h.Handler().ServeHTTP(res, req)
			if res.Code != want || strings.Contains(res.Body.String(), credential) != (want == 200) {
				t.Fatalf("credential scope: got %d, want %d", res.Code, want)
			}
		}
		lease(extra, repo, 403)
		lease(d, repo+"-other", 403)
		lease(d, repo, 200)
		if strings.Contains(do("GET", "sharing", owner, nil, 200).Body.String(), credential) {
			t.Fatal("credential in audit")
		}
		var options string
		if err = h.db.QueryRow("SELECT options FROM share_tasks WHERE task=?", job.ID).Scan(&options); err != nil || strings.Contains(options, credential) {
			t.Fatal("credential persisted in assignment")
		}
		do("POST", "shared", personalLogin, sharedOptions{Action: "credentials"}, 204)
		lease(d, repo, 403)
	}
	var info struct{ Members []member }
	json.Unmarshal(do("GET", "sharing", owner, nil, 200).Body.Bytes(), &info)
	m = info.Members[0]
	if m.Revision == "" || m.Deadline != 0 {
		t.Fatal("bad revision")
	}
	do("GET", "me", a, nil, 200)
	if err = h.ConfigurePush(PushOptions{Expo: true}); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{a, b} {
		do("POST", "notifications", token, registration{Provider: "expo", Address: "ExpoPushToken[" + token + "]"}, 204)
	}
	for _, p := range []string{"devices", "sharing", "login-sessions", "skills", "spaces", "sessions", "approvals"} {
		do("GET", p, a, nil, 403)
	}
	for _, p := range []string{"worker-codes", "tasks", "skills", "live-ticket", "link-codes", "sharing"} {
		do("POST", p, a, nil, 403)
	}
	view := do("GET", "shared", a, nil, 200).Body.String()
	if strings.Contains(view, extra) || strings.Contains(view, "private-path") || strings.Contains(view, "hidden") || !strings.Contains(view, "Repo") {
		t.Fatal(view)
	}
	o := sharedOptions{Action: "create", Device: d, Project: "hidden", Agent: "codex", Prompt: "test"}
	do("POST", "shared", a, o, 403)
	o.Project = "repo"
	o.Push = true
	do("POST", "shared", a, o, 403)
	o.Push = false
	t.Run("member Bot and orchestration grants", func(t *testing.T) {
		for id, device := range map[string]string{"bot-a": d, "bot-hidden": extra} {
			if _, err := h.db.Exec("INSERT OR IGNORE INTO device_workflow_tasks(device_id) VALUES(?)", device); err != nil {
				t.Fatal(err)
			}
			bot := workflowBot{ID: id, DeviceID: device, Name: id, Role: "develop", Agent: "codex", Instructions: "private template"}
			do("PUT", "workflow-bots/"+id, owner, bot, 200)
		}
		makeLogin := func(rights ...string) string {
			m := member{Name: "Plan", Author: "Plan", Email: "plan@example.org", Grant: grant{Devices: []string{d}, Projects: []string{d + "/repo"}, Rights: append([]string{"create", "codex"}, rights...), Git: "local"}}
			return invite(m)
		}
		botOnly := makeLogin("useBot")
		planOnly := makeLogin("orchestrate")
		both := makeLogin("useBot", "orchestrate")
		restricted := m
		restricted.ID, restricted.Revision = "", ""
		restricted.Grant.Rights = []string{"create", "codex", "useBot", "orchestrate"}
		restricted.Grant.Blocked = map[string][]string{d: {"useBot", "orchestrate"}}
		blocked := invite(restricted)
		if s := do("GET", "workspace/workflow-bots", blocked, nil, 200).Body.String(); strings.Contains(s, "bot-a") {
			t.Fatal(s)
		}
		do("GET", "workspace/workflow-bots", a, nil, 403)
		do("GET", "workflow-bots", both, nil, 403)
		do("POST", "workflows", both, nil, 403)
		catalog := do("GET", "workspace/workflow-bots", botOnly, nil, 200).Body.String()
		if !strings.Contains(catalog, "bot-a") || strings.Contains(catalog, "bot-hidden") || strings.Contains(catalog, "private template") {
			t.Fatal(catalog)
		}
		checkBotAssignments(t, h, origin, owner, d, extra, a, blocked, planOnly, botOnly, both, do)
		request := o
		request.Stages = []memberStage{{BotID: "bot-hidden"}}
		do("POST", "shared", both, request, 403)
		request.Stages = []memberStage{{BotID: "bot-a"}}
		do("POST", "shared", a, request, 403)
		do("POST", "shared", planOnly, request, 403)
		do("POST", "shared", blocked, request, 403)
		var staged protocol.Task
		if json.Unmarshal(do("POST", "shared", botOnly, request, 201).Body.Bytes(), &staged) != nil {
			t.Fatal("missing Bot task")
		}
		checkAssignment := func(want bool) {
			tx, err := h.db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if loadAssignment(t.Context(), tx, &protocol.Dispatch{TaskID: staged.ID}) != want {
				t.Fatal("stale Bot grant")
			}
		}
		checkAssignment(true)
		request.Stages = append(request.Stages, memberStage{Role: "review"})
		do("POST", "shared", botOnly, request, 403)
		do("POST", "shared", both, request, 201)
		request.Stages[0] = memberStage{Role: "develop"}
		do("POST", "shared", blocked, request, 403)
		do("POST", "shared", planOnly, request, 201)
		do("PUT", "workflow-bots/bot-a", owner, workflowBot{ID: "bot-a", Name: "Updated", DeviceID: d, Role: "develop", Agent: "codex"}, 200)
		checkAssignment(false)
	})
	do("POST", "shared", a, sharedOptions{Action: "skills", Skills: map[string]string{"private": "# skill"}}, 204)
	var job protocol.Task
	if json.Unmarshal(do("POST", "shared", a, o, 201).Body.Bytes(), &job) != nil || !protocol.MemberTask(job.ID) {
		t.Fatal("member task")
	}
	do("GET", "shared/"+job.ID, b, nil, 403)
	session := "workspace/sessions/t-" + job.ID
	do("POST", session+"/local-report", b, map[string]any{"localFile": "./x.java", "seq": 1}, 403)
	do("GET", session+"/local-report?localFile=./x.java&seq=1", b, nil, 403)
	do("POST", session+"/local-report", a, map[string]any{"localFile": "./x.java", "seq": 1}, 403)
	do("GET", "sharing/stats", a, nil, 403)
	do("GET", "sharing/stats", owner, nil, 200)
	for _, suffix := range []string{"", "/timeline", "/diff", "/events?after=0"} {
		do("GET", session+suffix, b, nil, 403)
	}
	do("GET", session+"/timeline", a, nil, 200)
	if !strings.Contains(do("GET", session+"/events?after=0", a, nil, 200).Body.String(), "queued") {
		t.Fatal("missing member event")
	}
	do("GET", session+"/events?after=-1", a, nil, 400)
	do("GET", session, a, nil, 200)
	do("GET", "workspace/sessions/t-ordinary", a, nil, 403)
	do("GET", "workspace/approvals", a, nil, 200)
	do("GET", "workspace/session-agents", a, nil, 200)
	for _, path := range []string{"workspace/sessions?excludeManaged=1&limit=11", "workspace/sessions?q=test", "workspace/sessions?project=id:repo&deviceId=" + d} {
		page := do("GET", path, a, nil, 200).Body.String()
		if !strings.Contains(page, job.ID) || !strings.Contains(page, "creatorName") || strings.Contains(page, "private-path") {
			t.Fatal(page)
		}
		if strings.Contains(do("GET", path, b, nil, 200).Body.String(), job.ID) {
			t.Fatal("member history leaked")
		}
	}
	var mine protocol.Session
	json.Unmarshal(do("GET", session, a, nil, 200).Body.Bytes(), &mine)
	if mine.CreatorID == "" || !mine.CanFollowUp || mine.CanDelete {
		t.Fatalf("member detail: %+v", mine)
	}
	do("GET", "session-projects?creator="+mine.CreatorID, owner, nil, 200)
	do("GET", "workspace/session-projects", a, nil, 200)
	do("POST", "workspace/spaces", a, map[string]any{"id": "space-personal", "name": "Mine", "deviceIds": []string{d}}, 201)
	if strings.Contains(do("GET", "workspace/spaces", b, nil, 200).Body.String(), "Mine") || strings.Contains(do("GET", "spaces", owner, nil, 200).Body.String(), "Mine") {
		t.Fatal("private space leaked")
	}
	for _, space := range []string{"default", "space-personal"} {
		if strings.Contains(do("GET", "workspace/sessions?space="+space, a, nil, 200).Body.String(), job.ID) != (space == "space-personal") {
			t.Fatal(space)
		}
	}
	do("PUT", session+"/archive", a, map[string]bool{"archived": true}, 204)
	if strings.Contains(do("GET", "workspace/sessions", a, nil, 200).Body.String(), job.ID) || !strings.Contains(do("GET", "workspace/sessions?archived=1", a, nil, 200).Body.String(), job.ID) {
		t.Fatal("archive failed")
	}
	for _, path := range []string{"sessions?excludeManaged=1&limit=11", "sessions?creator=" + mine.CreatorID} {
		if !strings.Contains(do("GET", path, owner, nil, 200).Body.String(), job.ID) {
			t.Fatal("owner missing member task", path)
		}
	}
	if strings.Contains(do("GET", "sessions?creator=owner", owner, nil, 200).Body.String(), job.ID) {
		t.Fatal("owner-only filter leaked member task")
	}
	do("PUT", session+"/archive", a, map[string]bool{"archived": false}, 204)
	follow := o
	follow.ContinueFrom = job.ID
	do("POST", "shared", b, follow, 403)
	// A viewer cannot reply or approve by virtue of read permission alone.
	viewer := m
	viewer.Name = "Viewer"
	viewer.Grant.Rights = []string{"others", "create", "reply", "approve", "codex"}
	observer := invite(viewer)
	// Local history stays owner-only even on a granted project with "others".
	local := protocol.SessionID(d, "manual", "local-history")
	if _, err := h.db.Exec("INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,'local-history','repo','idle',?)", local, d, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(do("GET", "sessions?creator=owner", owner, nil, 200).Body.String(), local) {
		t.Fatal("owner missing local session")
	}
	for _, token := range []string{a, observer} {
		if strings.Contains(do("GET", "workspace/sessions", token, nil, 200).Body.String(), local) {
			t.Fatal("local session leaked to member")
		}
		for _, suffix := range []string{"", "/timeline", "/events?after=0"} {
			do("GET", "workspace/sessions/"+local+suffix, token, nil, 403)
		}
	}
	var observed protocol.Session
	json.Unmarshal(do("GET", session, observer, nil, 200).Body.Bytes(), &observed)
	if observed.CanFollowUp || observed.CanReply || observed.CreatorID != mine.CreatorID {
		t.Fatal("read grant turned into control", observed)
	}
	do("POST", "shared", observer, follow, 403)
	do("GET", session+"/timeline", observer, nil, 200)
	viewer.Grant.Blocked = map[string][]string{d: {"others"}}
	excluded := invite(viewer)
	do("GET", session, excluded, nil, 403)
	if strings.Contains(do("GET", "workspace/sessions", excluded, nil, 200).Body.String(), job.ID) {
		t.Fatal("per-device grant ignored")
	}
	viewer.Grant.Blocked = nil
	viewer.Grant.Rights = append(viewer.Grant.Rights, "approveOthers", "replyOthers")
	reviewer := invite(viewer)
	if _, err = h.db.Exec("UPDATE tasks SET status='running' WHERE id=?", job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Exec("INSERT INTO task_approvals VALUES(?,'approve-other',1,?,'pending')", job.ID, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.Exec(`INSERT INTO task_events(task_id,body) VALUES(?, '{"kind":"approval","approvalId":"approve-other","text":"Review"}')`, job.ID); err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]bool{b: false, observer: false, excluded: false, reviewer: true} {
		approvals := do("GET", "workspace/approvals", token, nil, 200).Body.String()
		if strings.Contains(approvals, "approve-other") != want {
			t.Fatal("approval grant mismatch", approvals)
		}
	}
	if !strings.Contains(do("GET", "sharing/stats", owner, nil, 200).Body.String(), `"Pending":1`) {
		t.Fatal("missing owner approval count")
	}
	if _, err = h.db.Exec("UPDATE tasks SET status='queued' WHERE id=?", job.ID); err != nil {
		t.Fatal(err)
	}
	do("GET", "shared/"+job.ID, a, nil, 200)
	if _, err = h.db.Exec("UPDATE devices SET projects='[]' WHERE id=?", d); err != nil {
		t.Fatal(err)
	}
	do("GET", "shared/"+job.ID, a, nil, 403)
	if strings.Contains(do("GET", "shared", a, nil, 200).Body.String(), job.ID) {
		t.Fatal("removed project leaked task")
	}
	if _, err = h.db.Exec(`UPDATE devices SET projects='[{"id":"repo","name":"Repo"}]' WHERE id=?`, d); err != nil {
		t.Fatal(err)
	}
	do("POST", "shared", b, sharedOptions{Action: "control", ID: job.ID, Control: protocol.Control{Kind: "stop", ID: "ctl"}}, 403)
	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	msg, err := takeDispatchMode(t.Context(), tx, d, true, false, protocol.Message{SharedTasks: true})
	tx.Rollback()
	if err != nil || msg == nil || msg.Shared == nil || msg.Shared.Author != m.Author || msg.Shared.PersonalSkills["private"] != "# skill" {
		t.Fatalf("dispatch %v %v", msg, err)
	}
	tx, err = h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = enqueuePush(t.Context(), tx, protocol.Event{TaskID: job.ID, Kind: "completed", CreatedAt: time.Now().UnixMilli()}, protocol.ManagedSessionID(job.ID)); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	var digest string
	if err = h.db.QueryRow("SELECT COUNT(*),p.digest FROM share_queue q JOIN share_push p ON p.id=q.registration").Scan(&count, &digest); err != nil || count != 1 || digest != memberDigest(a) {
		t.Fatalf("notification crossed member boundary: %d %v", count, err)
	}
	t.Run("paginate after applying member permissions", func(t *testing.T) {
		tx, err := h.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for i := 0; i < 110; i++ {
			task := "member-" + protocol.Token()
			if _, err = tx.Exec("INSERT INTO tasks VALUES(?,?,?,?,'completed',1,?)", task, d, "repo", "Archive search "+strconv.Itoa(i), i+1); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec("INSERT INTO share_tasks VALUES(?,?,?,'{}')", task, mine.CreatorID, m.Revision); err != nil {
				t.Fatal(err)
			}
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		var first []protocol.Session
		path := "workspace/sessions?limit=100&q=Archive"
		if err = json.Unmarshal(do("GET", path, a, nil, 200).Body.Bytes(), &first); err != nil || len(first) != 100 {
			t.Fatalf("first %v %v", len(first), err)
		}
		last := first[len(first)-1]
		var second []protocol.Session
		path += "&before=" + strconv.FormatInt(last.UpdatedAt, 10) + "." + last.ID
		if err = json.Unmarshal(do("GET", path, a, nil, 200).Body.Bytes(), &second); err != nil || len(second) != 10 || second[0].UpdatedAt >= last.UpdatedAt {
			t.Fatalf("second %v %v", len(second), err)
		}
		if strings.Contains(do("GET", path, b, nil, 200).Body.String(), "Archive search") {
			t.Fatal("cross-member cursor leaked")
		}
	})
	t.Run("resume with the same ID and ignore stale receipts", func(t *testing.T) {
		if _, err := h.db.Exec("UPDATE tasks SET status='completed' WHERE id=?", job.ID); err != nil {
			t.Fatal(err)
		}
		turn := sharedOptions{Action: "resume", ID: job.ID, RequestID: "reply-one", Prompt: "continue"}
		do("POST", "shared", b, turn, 403)
		do("POST", "shared", observer, turn, 403)
		do("POST", "shared", a, turn, 201)
		do("POST", "shared", a, turn, 200)
		tx, err := h.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		ctx := t.Context()
		if err = reconcileTaskReceipts(ctx, tx, d, []protocol.TaskReceipt{{Dispatch: *msg, State: "completed"}}); err != nil {
			t.Fatal(err)
		}
		if err = applyWorkerEventMode(ctx, tx, d, protocol.Event{TaskID: job.ID, Kind: "completed"}, true); err != nil {
			t.Fatal(err)
		}
		old, err := takeDispatchMode(ctx, tx, d, true, false, protocol.Message{SharedTasks: true})
		if err != nil || old != nil {
			t.Fatal("dispatched to legacy worker", err)
		}
		resumed, err := takeDispatchMode(ctx, tx, d, true, true, protocol.Message{SharedTasks: true, SharedTurns: true})
		if err != nil || resumed == nil || resumed.TaskID != job.ID || resumed.Shared == nil || resumed.Shared.Turn != 1 || resumed.Shared.Prompt != turn.Prompt || resumed.Prompt != job.Prompt {
			t.Fatalf("resume dispatch: %+v %v", resumed, err)
		}
		if status, err := mergeReplicaTask(ctx, tx, job.ID, d, "completed", false); err != nil || status != "" {
			t.Fatal("stale replica completed resumed turn")
		}
	})
	m.Disabled = true
	do("POST", "sharing", owner, map[string]any{"Action": "edit", "Member": m}, 200)
	do("GET", "me", a, nil, 401)
	if err = h.db.QueryRow("SELECT COUNT(*) FROM share_queue").Scan(&count); err != nil || count != 0 {
		t.Fatalf("revoked queued notification: %v %d", err, count)
	}
	var status string
	if err = h.db.QueryRow("SELECT status FROM tasks WHERE id=?", job.ID).Scan(&status); err != nil || status != "stopped" {
		t.Fatalf("queued task remained active %s %v", status, err)
	}
	do("GET", "me", b, nil, 200)
	t.Run("member dispatch models follow device and agent grants", func(t *testing.T) {
		for _, device := range []string{d, extra} {
			for _, query := range []string{
				`INSERT INTO device_dispatch_agents VALUES(?, '["codex","claude-code"]')`,
				`INSERT INTO workflow_agents VALUES(?, '[{"id":"sonnet","name":"Sonnet"}]', unixepoch('subsec')*1000)`,
				`INSERT INTO worker_codex_models VALUES(?, '[{"id":"test-model","name":"Test","reasoningEfforts":["high"]}]', unixepoch('subsec')*1000)`,
			} {
				if _, err := h.db.Exec(query, device); err != nil {
					t.Fatal(err)
				}
			}
		}
		do("GET", "workflow-models", b, nil, 403)
		for _, path := range []string{"workspace/devices", "workspace/workflow-models"} {
			data := do("GET", path, b, nil, 200).Body.String()
			if !strings.Contains(data, d) || !strings.Contains(data, "codex") || strings.Contains(data, extra) || strings.Contains(data, "claude-code") {
				t.Fatal(path, data)
			}
		}
		request := sharedOptions{Action: "create", Device: d, Project: "repo", Agent: "codex", Prompt: "model test"}
		request.Model = "missing"
		do("POST", "shared", b, request, 409)
		request.Model, request.Effort = "test-model", "high"
		var task protocol.Task
		if err := json.Unmarshal(do("POST", "shared", b, request, 201).Body.Bytes(), &task); err != nil || task.Model != request.Model || task.ReasoningEffort != request.Effort {
			t.Fatalf("model selection: %+v %v", task, err)
		}
	})
	checkPersonal()
	tx, _ = h.db.Begin()
	defer tx.Rollback()
	if loadAssignment(t.Context(), tx, &protocol.Dispatch{TaskID: job.ID}) {
		t.Fatal("revoked task dispatched")
	}
}

func TestShareReplicaNegotiation(t *testing.T) {
	office, home := newReplicaPair(t)
	sync := func(src, dst *Server) {
		t.Helper()
		x, err := src.readReplicaExchange(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err = dst.applyReplicaExchange(t.Context(), x); err != nil {
			t.Fatal(err)
		}
	}
	if home.sharingPrimary() {
		t.Fatal("old peer must not enable sharing")
	}
	sync(office, home)
	sync(home, office)
	if !home.sharingPrimary() || office.sharingPrimary() {
		t.Fatal("sharing authority")
	}
	if _, err := home.db.Exec(`INSERT INTO share_members(id,policy,revision) VALUES('alice','{"ID":"alice"}','1')`); err != nil {
		t.Fatal(err)
	}
	token := protocol.Token()
	if _, err := home.db.Exec("INSERT INTO share_logins VALUES(?,?,?,?)", memberDigest(token), "alice", "ios", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	sync(home, office)
	peer := httptest.NewTLSServer(home.WorkerHandler())
	defer peer.Close()
	office.cluster.options.HomeWorker = peer.URL
	office.cluster.client = peer.Client()
	checkAccess := func(status int) {
		t.Helper()
		req := httptest.NewRequest("GET", office.origin+"/v1/app/me", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		office.Handler().ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("standby access got %d want %d: %s", res.Code, status, res.Body)
		}
	}
	checkAccess(200)
	spaceRequest := func(h *Server, method string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, h.origin+"/v1/app/workspace/spaces", strings.NewReader(`{"id":"space-test","name":"Member space"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		h.Handler().ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("space: %v %s", res.Code, res.Body)
		}
		return res.Body.String()
	}
	spaceRequest(home, "POST", 201)
	sync(home, office)
	if view := spaceRequest(office, "GET", 200); !strings.Contains(view, "Member space") || !strings.Contains(view, `"editable":false`) {
		t.Fatal(view)
	}
	spaceRequest(office, "POST", 503)
	check := func(ctx context.Context) error {
		var rev string
		return office.db.QueryRowContext(ctx, "SELECT revision FROM share_members WHERE id='alice'").Scan(&rev)
	}
	if err := check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := home.db.Exec("DELETE FROM share_members"); err != nil {
		t.Fatal(err)
	}
	// Standby still has the old login but the primary has already revoked it.
	checkAccess(503)
	spaceRequest(office, "GET", 503)
	sync(home, office)
	checkAccess(401)
	if err := check(t.Context()); err != sql.ErrNoRows {
		t.Fatalf("replicated removal: %v", err)
	}
}

func TestShareDeviceLimits(t *testing.T) {
	g := grant{All: true, AllProjects: true, AllSkills: true, Git: "choice", Rights: []string{"commit", "pull", "push", "pr", "privateSkills", "approve", "reuseAgent"}, Blocked: map[string][]string{"a": {"localGit", "push", "approve", "localSkills", "reuseAgent"}}}
	a := g.on("a")
	if a.Git != "personal" || a.has("push") || a.has("approve") || a.has("reuseAgent") || a.AllSkills || !a.has("commit") {
		t.Fatal(a)
	}
	b := g.on("b")
	if b.Git != "choice" || !b.has("push") || !b.has("approve") || !b.AllSkills || !b.has("reuseAgent") {
		t.Fatal(b)
	}
	g.Git = "local"
	a = g.on("a")
	if a.has("pull") || a.has("push") || a.has("pr") || !a.has("commit") {
		t.Fatal(a)
	}
}
