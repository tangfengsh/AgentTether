package hub

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestConversationDispatches(t *testing.T) {
	const origin = "https://hub.example.test"
	admin := protocol.Token()
	s, err := New(filepath.Join(t.TempDir(), "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	sourceDevice, targetDevice := protocol.Token(), protocol.Token()
	for id, name := range map[string]string{sourceDevice: "Origin Mac", targetDevice: "Windows Worker"} {
		exec("INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,?,?,?)", id, name,
			"windows", make([]byte, 32), `[{"id":"demo","name":"Demo"}]`)
	}
	thread := "01a200ea-60bf-7160-babc-a6116e0b8e0c"
	source := protocol.SessionID(sourceDevice, protocol.AgentCodex, thread)
	other := protocol.SessionID(sourceDevice, protocol.AgentCodex, "other-thread")
	for id, ref := range map[string]string{source: thread, other: "other-thread"} {
		exec("INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,?,'demo','idle',1)", id, sourceDevice, ref)
	}
	handler := s.Handler()
	request := func(method, path string, body any, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		} else {
			req.Header.Set("Authorization", "Bearer "+admin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s status=%d, want=%d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	login := request(http.MethodPost, "/v1/app/login", map[string]string{"token": admin}, nil, http.StatusCreated)
	cookie := login.Result().Cookies()[0]
	input := func(id string) map[string]string {
		return map[string]string{"id": id, "deviceId": targetDevice, "projectId": "demo", "prompt": "Test the app"}
	}
	native := input("linked")
	native["originThreadId"] = thread
	request(http.MethodPost, "/v1/admin/tasks", native, nil, http.StatusCreated)
	request(http.MethodPost, "/v1/admin/tasks", native, nil, http.StatusOK)
	request(http.MethodPost, "/v1/app/tasks", native, cookie, http.StatusBadRequest)
	browser := input("browser-dispatch")
	browser["originSessionId"] = source
	request(http.MethodPost, "/v1/app/tasks", browser, cookie, http.StatusCreated)

	request(http.MethodPost, "/v1/admin/tasks", input("existing"), nil, http.StatusCreated)
	request(http.MethodPost, "/v1/admin/tasks", input("standalone"), nil, http.StatusCreated)
	link := "/v1/admin/tasks/existing/origin"
	request(http.MethodPut, link, map[string]any{"originSessionId": source, "initiatedByAgent": true}, nil, http.StatusNoContent)
	request(http.MethodPut, link, map[string]any{"originSessionId": source, "initiatedByAgent": true}, nil, http.StatusNoContent)
	request(http.MethodPut, link, map[string]string{"originSessionId": other}, nil, http.StatusConflict)

	recent, err := s.readSessions(t.Context(), sessionQuery{recent: true, beforeAt: math.MaxInt64})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(recent, func(row protocol.Session) bool { return row.ID == "t-standalone" }) ||
		slices.ContainsFunc(recent, func(row protocol.Session) bool { return row.Source == "managed" && row.ID != "t-standalone" }) {
		t.Fatalf("unexpected recent catalog: %+v", recent)
	}
	for query, wantID := range map[string]string{
		"excludeManaged=1&limit=1":                                       min(source, other),
		"excludeManaged=1&deviceId=" + targetDevice + "&project=id:demo": "",
		"source=managed&limit=1":                                         "t-standalone",
	} {
		response := request(http.MethodGet, "/v1/app/sessions?"+query, nil, cookie, http.StatusOK)
		var sessions []protocol.Session
		if err := json.Unmarshal(response.Body.Bytes(), &sessions); err != nil {
			t.Fatal(err)
		}
		if wantID == "" && len(sessions) == 0 || len(sessions) == 1 && sessions[0].ID == wantID {
			continue
		}
		t.Fatalf("catalog %s: got %+v, want %q", query, sessions, wantID)
	}
	projects := request(http.MethodGet, "/v1/app/session-projects?excludeManaged=1&deviceId="+targetDevice, nil, cookie, http.StatusOK)
	var targetProjects []sessionProject
	if err := json.Unmarshal(projects.Body.Bytes(), &targetProjects); err != nil || len(targetProjects) != 1 || targetProjects[0].Count != 0 {
		t.Fatalf("project counts included standalone dispatches: %+v, %v", targetProjects, err)
	}
	summary := request(http.MethodGet, "/v1/app/sessions/t-linked", nil, cookie, http.StatusOK)
	var linked protocol.Session
	if err := json.Unmarshal(summary.Body.Bytes(), &linked); err != nil || linked.OriginSessionID != source {
		t.Fatalf("linked task lost its back link: %+v, %v", linked, err)
	}

	exec("UPDATE tasks SET status='running' WHERE id='linked'")
	exec("INSERT INTO task_approvals(task_id,id,can_approve,expires_at,state) VALUES('linked','accept',1,?,'pending')", time.Now().Add(time.Hour).UnixMilli())
	exec("INSERT INTO task_events(task_id,body) VALUES('linked',?)", `{"kind":"approval","approvalId":"accept","text":"Confirm"}`)
	exec("INSERT INTO task_events(task_id,body) VALUES('existing',?)", `{"kind":"output","text":"Image test passed."}`)
	exec("UPDATE tasks SET status='completed' WHERE id='existing'")
	approval := request(http.MethodGet, "/v1/app/approvals", nil, cookie, http.StatusOK)
	var approvals []protocol.Approval
	if err := json.Unmarshal(approval.Body.Bytes(), &approvals); err != nil || len(approvals) != 1 || approvals[0].TaskID != "linked" {
		t.Fatalf("linked task approval no longer appears in the inbox: %+v, %v", approvals, err)
	}
	res := request(http.MethodGet, "/v1/app/sessions/"+source+"/dispatches", nil, cookie, http.StatusOK)
	var items []sessionDispatch
	if err := json.Unmarshal(res.Body.Bytes(), &items); err != nil || len(items) != 3 {
		t.Fatalf("linked dispatches = %+v, %v", items, err)
	}
	byID := map[string]sessionDispatch{}
	for _, item := range items {
		byID[item.ID] = item
	}
	if result := byID["existing"]; result.Title != "Test the app" || result.Device != "Windows Worker" || result.Initiator != "agent" ||
		result.InitiatorAgent != "codex" || result.Status != "completed" || result.Result != "Image test passed." {
		t.Fatalf("completed result: %+v", result)
	}
	if !byID["linked"].PendingApproval || byID["browser-dispatch"].PendingApproval ||
		byID["browser-dispatch"].Initiator != "operator" || byID["browser-dispatch"].Status != "queued" {
		t.Fatalf("incorrect distinction between queue and approval: %+v", items)
	}
	page, err := s.readTimelinePage(t.Context(), "t-existing", nil)
	if err != nil || slices.ContainsFunc(page.Events, func(e protocol.Event) bool { return e.Kind == dispatchOriginKind }) {
		t.Fatalf("private event leaked into timeline: %+v, %v", page, err)
	}
}
