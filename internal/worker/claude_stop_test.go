package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestNativeClaudeManualStopAndResume(t *testing.T) {
	testNativeClaudeTerminalReply(t, "stop")
}

func TestNativeClaudeIdleReplyHandoff(t *testing.T) {
	testNativeClaudeTerminalReply(t, "handoff")
}

func TestNativeClaudeQuestionHandoff(t *testing.T) {
	testNativeClaudeTerminalReply(t, "question")
}

func TestNativeClaudeQuestionHook(t *testing.T) {
	testNativeClaudeTerminalReply(t, "hook")
}

func testNativeClaudeTerminalReply(t *testing.T, mode string) {
	t.Helper()
	if runtime.GOOS != "darwin" || os.Getenv("AGENTTETHER_TEST_CLAUDE_STOP") != "1" {
		t.Skip("opt in to verify a native macOS terminal with an isolated model")
	}
	binary := claudeBinary()
	if binary == "" {
		t.Fatal("Claude Code is unavailable")
	}
	worker := filepath.Join(t.TempDir(), "worker with spaces")
	if mode == "hook" {
		if out, err := exec.Command("go", "build", "-o", worker, "../../cmd/agenttether-worker").CombinedOutput(); err != nil {
			t.Fatalf("build hook: %v %s", err, out)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	home, err := canonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, err := canonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "isolated-fixture")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("DISABLE_TELEMETRY", "1")
	t.Setenv("DISABLE_NONESSENTIAL_MODEL_CALLS", "1")
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("TERM", "xterm-256color")
	settings, _ := json.Marshal(map[string]any{
		"hasCompletedOnboarding": true, "theme": "dark",
		"projects": map[string]any{work: map[string]bool{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}},
	})
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}

	const original = "Keep this isolated context marker: cedar-471."
	const followUp = "Recall the first isolated context marker."
	const questionID = "toolu_fixture_question"
	questions := []protocol.Question{
		{Question: "Which fixture detail?", Header: "Detail", Options: []protocol.QuestionOption{
			{Label: "Color", Description: "Show a color"}, {Label: "Name", Description: "Show a name"},
		}},
		{Question: "Which checks?", Header: "Checks", MultiSelect: true, Options: []protocol.QuestionOption{
			{Label: "Read", Description: "Read it"}, {Label: "Review", Description: "Review it"},
		}},
	}
	answers := []string{followUp, "Read, Review"}
	finishTurn := make(chan struct{})
	var contextRetained atomic.Bool
	var followUps atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(r.Body)
		var message struct{ Model string }
		if err != nil || json.Unmarshal(raw, &message) != nil {
			http.Error(w, "bad fixture request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(event string, value map[string]any) {
			value["type"] = event
			data, _ := json.Marshal(value)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
			w.(http.Flusher).Flush()
		}
		emit("message_start", map[string]any{"message": map[string]any{
			"id": "msg_" + protocol.Token(), "role": "assistant", "type": "message", "model": message.Model,
			"content": []any{}, "usage": map[string]int{"input_tokens": 3, "output_tokens": 0},
		}})
		following := bytes.Contains(raw, []byte(followUp))
		if !following && (mode == "question" || mode == "hook") {
			input, _ := json.Marshal(map[string]any{"questions": questions})
			emit("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{
				"type": "tool_use", "name": protocol.ClaudeQuestionTool, "id": questionID, "input": map[string]any{},
			}})
			emit("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "input_json_delta", "partial_json": string(input)}})
			emit("content_block_stop", map[string]any{"index": 0})
			emit("message_delta", map[string]any{"delta": map[string]string{"stop_reason": "tool_use"}, "usage": map[string]int{"output_tokens": 5}})
			emit("message_stop", map[string]any{})
			return
		}
		if !following && mode == "stop" {
			select {
			case <-ctx.Done():
			case <-r.Context().Done():
			}
			return
		}
		answer := "Waiting in the original terminal."
		if following {
			followUps.Add(1)
			contextRetained.Store(bytes.Contains(raw, []byte(original)))
			if mode == "question" || mode == "hook" {
				if !bytes.Contains(raw, []byte(questionID)) || !bytes.Contains(raw, []byte(answers[1])) {
					t.Error("missing original question or second answer")
				}
				if mode == "hook" {
					var req struct {
						Messages []struct {
							Content []struct {
								Type      string
								ToolUseID string `json:"tool_use_id"`
								Content   json.RawMessage
							}
						}
					}
					_ = json.Unmarshal(raw, &req)
					found := false
					for _, msg := range req.Messages {
						for _, block := range msg.Content {
							if block.Type == "tool_result" && block.ToolUseID == questionID &&
								bytes.Contains(block.Content, []byte(followUp)) && bytes.Contains(block.Content, []byte(answers[1])) {
								found = true
							}
						}
					}
					if !found {
						t.Error("missing native tool result with both answers")
					}
				}
				select {
				case <-finishTurn:
				case <-ctx.Done():
					return
				}
			}
			answer = "Original context retained."
		}
		emit("content_block_start", map[string]any{"index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
		emit("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "text_delta", "text": answer}})
		emit("content_block_stop", map[string]any{"index": 0})
		emit("message_delta", map[string]any{"delta": map[string]string{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 5}})
		emit("message_stop", map[string]any{})
	}))
	defer func() { cancel(); model.Close() }()
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)
	h, admin, cfg, configPath := startConfiguredWorker(t, ctx, filepath.Join(work, "missing-codex"), func(cfg *Config) {
		cfg.ObserveAllAgentSessions, cfg.ObserveSince = true, time.Now().UnixMilli()
		cfg.CodexHome = t.TempDir()
	}, nil, nil)
	if mode == "hook" {
		fragment, err := exec.CommandContext(ctx, worker, "claude-hooks", "-config", configPath).Output()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "settings.json"), fragment, 0600); err != nil {
			t.Fatal(err)
		}
	}

	const native = "d118470a-9881-439e-9eab-819b9dc2f3ab"
	terminal := exec.CommandContext(ctx, "/usr/bin/script", "-q", "/dev/null", binary, "--session-id", native, "--permission-mode", "manual", original)
	terminal.Dir = work
	in, err := terminal.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	terminal.Stdout, terminal.Stderr = io.Discard, io.Discard
	if err := terminal.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- terminal.Wait() }()

	id := protocol.SessionID(cfg.DeviceID, "manual", agentTranscriptID(protocol.AgentClaudeCode, native))
	var running protocol.Session
	waitFor(t, ctx, func() bool {
		for _, item := range readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions") {
			if item.ID == id && ((mode == "handoff" && item.Status == "idle") || (mode != "handoff" && item.Status == "running" && item.ActiveTurnID != "")) {
				running = item
				return true
			}
		}
		return false
	})
	post := func(path string, input any, cookie *http.Cookie, status int) []*http.Cookie {
		t.Helper()
		raw, _ := json.Marshal(input)
		req, err := http.NewRequestWithContext(ctx, "POST", h.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", h.URL)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		response, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			detail, _ := io.ReadAll(response.Body)
			t.Fatalf("%s: got %d, want %d: %s", path, response.StatusCode, status, detail)
		}
		return response.Cookies()
	}
	cookie := post("/v1/app/login", map[string]string{"token": admin}, nil, 201)[0]
	path := "/v1/app/sessions/" + id
	const replyID = "continue-original"
	send := func() {
		post(path+"/replies", map[string]any{"id": replyID, "text": followUp, "durable": true}, cookie, 202)
	}
	switch mode {
	case "question", "hook":
		handoffTurn := running.ActiveTurnID
		if mode == "hook" {
			handoffTurn = ""
		}
		waitFor(t, ctx, func() bool {
			for _, approval := range readJSON[[]protocol.Approval](t, h, admin, "/v1/admin/approvals") {
				if approval.SessionID == id && approval.ID == questionID && approval.RemoteDecision &&
					approval.ClaudeHandoffTurnID == handoffTurn {
					return true
				}
			}
			return false
		})
		decision := path + "/approvals/" + questionID + "/decision"
		input := map[string]any{"decision": "claude_answer", "answers": answers, "claudeHandoffTurnId": "wrong-turn"}
		post(decision, input, cookie, http.StatusConflict)
		select {
		case <-exited:
			t.Fatal("a stale question answer stopped the original terminal")
		default:
		}
		if mode == "hook" {
			delete(input, "claudeHandoffTurnId")
		} else {
			input["claudeHandoffTurnId"] = running.ActiveTurnID
		}
		post(decision, input, cookie, http.StatusAccepted)
	case "handoff":
		send()
		waitTimeline(t, ctx, h, admin, id, "已保存，等待本机 Claude Code 终端退出")
		select {
		case <-exited:
			t.Fatal("the idle terminal exited before handoff was authorized")
		default:
		}
		if followUps.Load() != 0 {
			t.Fatal("a deferred reply was sent")
		}
		post(path+"/replies/"+replyID+"/handoff", nil, cookie, 200)
		post(path+"/replies/"+replyID+"/handoff", nil, cookie, 200)
	case "stop":
		post(path+"/actions", map[string]string{"id": "wrong-turn", "kind": "stop", "turnId": "different-turn"}, cookie, 409)
		post(path+"/actions", map[string]string{"id": "stop-this-turn", "kind": "stop", "turnId": running.ActiveTurnID}, cookie, 202)
		waitTimeline(t, ctx, h, admin, id, "当前回合已停止")
	}
	if mode == "hook" || mode == "question" {
		// Confirm delivery before letting the model finish this turn.
		waitFor(t, ctx, func() bool {
			for _, e := range readJSON[[]protocol.Event](t, h, admin, "/v1/admin/sessions/"+id+"/events") {
				if e.ApprovalID == questionID && e.Success && e.Kind == "desktop_approval_result" {
					return true
				}
			}
			return false
		})
		close(finishTurn)
	}
	if mode == "hook" {
		waitTimeline(t, ctx, h, admin, id, "Original context retained.")
		select {
		case <-exited:
			t.Fatal("answering through a hook terminated the local session")
		default:
		}
		if !contextRetained.Load() || followUps.Load() != 1 {
			t.Fatal("the hook did not deliver exactly one answer to the same session")
		}
		// Tear down the isolated CLI after proving that the hook left it open.
		sessions, err := listClaudeSessions(ctx, binary, work)
		if err != nil || len(sessions) != 1 || !sessions[0].matches(native) || !sameClaudeWorkspace(sessions[0].CWD, work) {
			t.Fatalf("expected the original fixture terminal: %v", err)
		}
		if err := interruptClaudeForeground(ctx, binary, sessions[0]); err != nil {
			t.Fatal(err)
		}
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			t.Fatal("fixture terminal did not close")
		}
		return
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("terminal exit: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Claude Code did not exit")
	}
	if mode == "stop" {
		send()
	}
	waitTimeline(t, ctx, h, admin, id, "Original context retained.")
	if !contextRetained.Load() || followUps.Load() != 1 {
		t.Fatalf("expected one continuation carrying the original conversation, got %d", followUps.Load())
	}
	received := 0
	for _, event := range readJSON[[]protocol.Event](t, h, admin, "/v1/admin/sessions/"+id+"/events") {
		if mode == "question" && event.Kind == "user_message" && strings.Contains(event.Text, followUp) {
			if event.Text != claudeHandoffText(answers) {
				t.Fatalf("wrong answer text: %q", event.Text)
			}
			received++
		} else if mode != "question" && event.Kind == "user_reply" && event.ControlID == replyID {
			received++
		}
	}
	if received != 1 {
		t.Fatalf("expected one user message in the original session, got %d", received)
	}
	sessions := readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions")
	for _, session := range sessions {
		if session.ID == id && session.Source == "manual" && strings.HasPrefix(session.Reference, "agent-") {
			return
		}
	}
	t.Fatal("the original session was not found")
}
