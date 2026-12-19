package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestAnswerObservedCodexQuestion(t *testing.T) {
	const origin = "https://hub.example.test"
	admin := protocol.Token()
	s, err := New(filepath.Join(t.TempDir(), "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	device := protocol.Token()
	session := protocol.SessionID(device, "manual", "native")
	if _, err = s.db.Exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,'Mac','darwin',?,'[{"id":"demo","name":"Demo","codexReplies":true}]')`, device, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	emit := func(e protocol.Event) {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		// Match observed Worker events. A bare token can start with '-' or '_'.
		e.ID = "e-" + protocol.Token()
		e.Agent, e.NativeSessionID, e.ProjectID, e.TurnID = protocol.AgentCodex, "native", "demo", "turn"
		e.CreatedAt = time.Now().UnixMilli()
		if err = acceptWorkerEvent(ctx, tx, device, e); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	emit(protocol.Event{Kind: "approval", Tool: protocol.CodexQuestionTool, ApprovalID: "q", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), Questions: []protocol.Question{{Question: "test?", Options: []protocol.QuestionOption{}}}})
	emit(protocol.Event{Kind: "approval", Tool: protocol.DesktopCommandApprovalTool, CanApprove: true, ApprovalID: "cmd", ExpiresAt: time.Now().Add(20 * time.Second).UnixMilli()})
	handler := s.Handler()
	var cookie *http.Cookie
	post := func(path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("status=%d expected=%d %s", w.Code, want, w.Body)
		}
		if cookie == nil {
			cookie = w.Result().Cookies()[0]
		}
	}
	data, _ := json.Marshal(map[string]string{"token": admin})
	post("/v1/app/login", string(data), 201)
	route := "/v1/app/sessions/" + session + "/approvals/"
	q := route + "q/decision"
	post(q, `{"decision":"accept"}`, 409)
	post(q, `{"decision":"answer","answer":" "}`, 400)
	post(route+"cmd/decision", `{"decision":"answer","answer":"accept"}`, 409)
	const body = `{"decision":"answer","answer":"green"}`
	if _, err = s.db.Exec(`UPDATE devices SET projects=json_set(projects,'$[0].blockedCodexThreads',json_array('native'))`); err != nil {
		t.Fatal(err)
	}
	post(q, body, 409)
	if _, err = s.db.Exec(`UPDATE devices SET projects=json_remove(projects,'$[0].blockedCodexThreads')`); err != nil {
		t.Fatal(err)
	}
	post(q, body, 202)
	post(q, body, 202)
	post(q, `{"decision":"answer","answer":"blue"}`, 409)
	take := func() *protocol.DesktopDecision {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		d, err := takeDesktopDecision(ctx, tx, device)
		if err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := take(); d == nil || d.TurnID != "turn" || d.ThreadID != "native" || d.Decision != "answer" || d.Answer != "green" || d.ApprovalID != "q" {
		t.Fatalf("wrong answer: %+v", d)
	}
	if take() != nil {
		t.Fatal("duplicate delivery")
	}
	emit(protocol.Event{Kind: "desktop_approval_result", Tool: protocol.CodexQuestionTool, ApprovalID: "q"})
	post(q, body, 202)
	if take() == nil {
		t.Fatal("failed answer should allow explicit retry")
	}
	emit(protocol.Event{Kind: "desktop_approval_result", Tool: protocol.CodexQuestionTool, ApprovalID: "q", Success: true})
	post(q, `{"decision":"answer","answer":"blue"}`, 409)
	var remaining string
	if err = s.db.QueryRow("SELECT id FROM observed_approvals WHERE session_id=?", session).Scan(&remaining); err != nil || remaining != "cmd" {
		t.Fatal(remaining, err)
	}
}
