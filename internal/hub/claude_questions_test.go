package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestAnswerObservedClaudeQuestion(t *testing.T) {
	const origin = "https://hub.example.test"
	const thread, project, question = "agent-claude", protocol.AllAgentSessionsID, "toolu_q"
	admin, device := protocol.Token(), protocol.Token()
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
	exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,'Mac','darwin',?,
		'[{"id":"_agent_sessions","name":"All","observeOnly":true,"textReplyAgents":["claude-code"]}]')`, device, make([]byte, 32))
	session := protocol.SessionID(device, "manual", thread)
	base := "/v1/app/sessions/" + session
	path := base + "/approvals/" + question + "/decision"
	handler := s.Handler()
	var cookie *http.Cookie
	request := func(method, route, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, route, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s %s got %d, want %d: %s", method, route, body, w.Code, want, w.Body)
		}
		return w
	}
	cookie = request("POST", "/v1/app/login", `{"token":"`+admin+`"}`, 201).Result().Cookies()[0]
	post := func(body string, want int) {
		t.Helper()
		request("POST", path, body, want)
	}
	check := func(answerable bool, handoff, state string) {
		t.Helper()
		var approvals []protocol.Approval
		body := request("GET", "/v1/app/approvals", "", 200).Body.Bytes()
		if err := json.Unmarshal(body, &approvals); err != nil || len(approvals) != 1 {
			t.Fatalf("wanted one question, got %s, %v", body, err)
		}
		a := approvals[0]
		if a.ID != question || a.CanApprove || a.RemoteDecision != answerable || a.ClaudeHandoffTurnID != handoff ||
			a.DecisionState != state || len(a.Questions) != 2 {
			t.Fatalf("unexpected question: %+v", a)
		}
	}
	sync := func(msg protocol.Message) *protocol.DesktopDecision {
		t.Helper()
		msg.ReplayDone, msg.ReplyInbox = true, true
		for i := range msg.Events {
			e := &msg.Events[i]
			e.ID, e.CreatedAt = "e-"+protocol.Token(), time.Now().UnixMilli()
			e.NativeSessionID, e.ProjectID, e.ApprovalID = thread, project, question
			e.Agent, e.Tool = protocol.AgentClaudeCode, protocol.ClaudeQuestionTool
		}
		reply, err := s.syncTasks(t.Context(), device, nil, msg)
		if err != nil {
			t.Fatal(err)
		}
		return reply.DesktopDecision
	}
	sync(protocol.Message{Events: []protocol.Event{{
		Kind: "approval", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), Questions: []protocol.Question{
			{Question: "Mode?", Options: []protocol.QuestionOption{{Label: "Quick"}, {Label: "Full"}}},
			{Question: "Checks?", MultiSelect: true, Options: []protocol.QuestionOption{{Label: "A"}, {Label: "B"}}},
		},
	}}})
	const direct = `{"decision":"claude_answer","answers":["Quick","A, B"]}`
	const handoff = `{"decision":"claude_answer","answers":["Quick","A, B"],"claudeHandoffTurnId":"turn"}`
	target := protocol.ClaudeQuestionTarget{ThreadID: thread, ProjectID: project, ApprovalID: question, TurnID: "turn"}
	report := func(items ...protocol.ClaudeQuestionTarget) {
		t.Helper()
		sync(protocol.Message{ClaudeQuestions: &items})
	}
	take := func() *protocol.DesktopDecision {
		t.Helper()
		return sync(protocol.Message{PollDesktopDecision: true, ClaudeQuestions: &[]protocol.ClaudeQuestionTarget{target}})
	}
	check(false, "", "") // Legacy Worker: transcript only.
	post(direct, 409)
	for _, field := range []string{"thread", "project", "question"} {
		other := target
		switch field {
		case "thread":
			other.ThreadID = "agent-other"
		case "project":
			other.ProjectID = "elsewhere"
		case "question":
			other.ApprovalID = "toolu_other"
		}
		report(other)
		check(false, "", "")
		post(direct, 409)
	}
	report(target)
	generation := s.overview.approvals.Load()
	report(target)
	if s.overview.approvals.Load() != generation {
		t.Fatal("unchanged lease triggered another approval refresh")
	}
	exec(`UPDATE devices SET projects=json_set(projects,'$[0].blockedCodexThreads',json_array('agent-claude'))`)
	check(false, "", "")
	post(direct, 409)
	exec(`UPDATE devices SET projects=json_remove(projects,'$[0].blockedCodexThreads')`)
	check(true, "", "")
	report()
	check(false, "", "")
	report(target)
	exec("UPDATE claude_question_targets SET expires_at=1")
	check(false, "", "")
	post(direct, 409)
	report(target)
	post(`{"decision":"accept"}`, 409)
	post(`{"decision":"decline"}`, 409)
	post(`{"decision":"answer","answer":"Quick"}`, 409)
	post(`{"decision":"claude_answer","answers":["Quick"," "]}`, 400)
	post(`{"decision":"claude_answer","answers":["Quick"]}`, 409)
	post(`{"decision":"claude_answer","answers":["Quick","A"],"answer":"no"}`, 400)
	post(handoff, 409)
	post(direct, 202)
	post(direct, 202)
	post(strings.Replace(direct, "Quick", "Full", 1), 409)
	exec(`UPDATE devices SET projects=json_remove(projects,'$[0].textReplyAgents')`)
	check(false, "", "queued")
	post(direct, 409)
	if take() != nil {
		t.Fatal("delivered answer after permission was revoked")
	}
	exec(`UPDATE devices SET projects=json_set(projects,'$[0].textReplyAgents',json_array('claude-code'))`)
	check(true, "", "failed")
	post(direct, 202)
	if d := take(); d == nil || d.Decision != "claude_answer" || d.TurnID != target.TurnID || d.ClaudeHandoff ||
		d.ThreadID != thread || d.ApprovalID != question || d.ProjectID != project || !slices.Equal(d.Answers, []string{"Quick", "A, B"}) {
		t.Fatalf("wrong direct answer: %+v", d)
	}
	if take() != nil {
		t.Fatal("duplicate delivery")
	}
	receipt := protocol.Event{Kind: "desktop_approval_result", TurnID: "old-turn", Success: true}
	sync(protocol.Message{Events: []protocol.Event{receipt}})
	check(true, "", "sending")
	receipt.TurnID, receipt.Success = target.TurnID, false
	sync(protocol.Message{Events: []protocol.Event{receipt}})
	check(true, "", "failed")
	post(direct, 202)
	target.Handoff = true
	report(target)
	check(false, "", "queued")
	stop := protocol.ClaudeStopTarget{ThreadID: thread, ProjectID: project, TurnID: "different"}
	sync(protocol.Message{ClaudeStops: &[]protocol.ClaudeStopTarget{stop}})
	check(false, "", "queued")
	stop.TurnID = target.TurnID
	sync(protocol.Message{ClaudeStops: &[]protocol.ClaudeStopTarget{stop}})
	if take() != nil {
		t.Fatal("direct answer silently escalated to a handoff")
	}
	check(true, "turn", "failed")
	post(handoff, 202)
	target.TurnID, stop.TurnID = "new-turn", "new-turn"
	sync(protocol.Message{ClaudeQuestions: &[]protocol.ClaudeQuestionTarget{target}, ClaudeStops: &[]protocol.ClaudeStopTarget{stop}})
	if take() != nil {
		t.Fatal("handoff used a different turn from the one confirmed")
	}
	check(true, "new-turn", "failed")
	target.TurnID, stop.TurnID = "turn", "turn"
	sync(protocol.Message{ClaudeQuestions: &[]protocol.ClaudeQuestionTarget{target}, ClaudeStops: &[]protocol.ClaudeStopTarget{stop}})
	post(direct, 409)
	post(strings.Replace(handoff, "turn", "stale", 1), 409)
	const reply = `{"id":"reply","text":"Later","durable":true}`
	request("POST", base+"/replies", reply, 202)
	for _, state := range []string{"queued", "sending", "received"} {
		exec("UPDATE session_replies SET state=?", state)
		check(false, "", "failed")
		post(handoff, 409)
	}
	exec("UPDATE session_replies SET state='cancelled'")
	post(handoff, 202)
	request("POST", base+"/replies", strings.Replace(reply, "reply", "other", 1), 409)
	if d := take(); d == nil || d.Decision != "claude_answer" || d.TurnID != target.TurnID ||
		!d.ClaudeHandoff || !slices.Equal(d.Answers, []string{"Quick", "A, B"}) {
		t.Fatalf("wrong handoff answer: %+v", d)
	}
	// A cancelled native prompt may disappear before the resumed Claude
	// session accepts the answer. The receipt must still reach history once.
	receipt.Success = true
	sync(protocol.Message{Events: []protocol.Event{{Kind: "local_approval_resolved"}, receipt, receipt}})
	post(handoff, 409)
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM observed_events WHERE session_id=? AND json_extract(body,'$.kind')='desktop_approval_result'
		AND json_extract(body,'$.success')=1 AND json_extract(body,'$.tool')=?`, session, protocol.ClaudeQuestionTool).Scan(&n); err != nil || n != 1 {
		t.Fatalf("success receipts: %d, %v", n, err)
	}
}
