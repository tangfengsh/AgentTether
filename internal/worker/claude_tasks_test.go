package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestNativeClaudeTaskWithApprovalAndFollowUp(t *testing.T) {
	if os.Getenv("AGENTTETHER_TEST_CLAUDE_TASK") != "1" {
		t.Skip("opt in to verify the installed Claude CLI against an isolated local model fixture")
	}
	if claudeBinary() == "" {
		t.Fatal("Claude Code CLI is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "fixture-only")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("DISABLE_TELEMETRY", "1")
	t.Setenv("DISABLE_NONESSENTIAL_MODEL_CALLS", "1")
	root := t.TempDir()
	target := filepath.Join(root, "approval-fixture.txt")
	const first = "First prompt for the isolated dispatch."
	const followUp = "Follow up in the existing remote task."
	const customAnswer = "Review only the isolated fixture."
	questions := []protocol.Question{
		{Question: "Choose a fixture mode", Header: "Mode",
			Options: []protocol.QuestionOption{{Label: "Full", Description: "Inspect all fixture details"}, {Label: "Quick", Description: "Inspect the summary"}}},
		{Question: "Choose checks", Header: "Checks", MultiSelect: true,
			Options: []protocol.QuestionOption{{Label: "Validate", Description: "Check the result"}, {Label: "Summarize", Description: "Describe the result"}}},
	}
	var modelCalls atomic.Int32
	var sameContext atomic.Bool
	var receivedAnswers atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		var request struct{ Model string }
		if err != nil || json.Unmarshal(body, &request) != nil {
			http.Error(w, "unparseable fixture request", http.StatusBadRequest)
			return
		}
		call := modelCalls.Add(1)
		block := map[string]any{"type": "text", "text": ""}
		delta := map[string]string{"type": "text_delta", "text": "First response"}
		stop := "end_turn"
		if call == 1 {
			block = map[string]any{"type": "tool_use", "id": "toolu_fixture", "name": "Write", "input": map[string]any{}}
			input, _ := json.Marshal(map[string]string{"file_path": target, "content": "approved isolated edit"})
			delta = map[string]string{"type": "input_json_delta", "partial_json": string(input)}
			stop = "tool_use"
		}
		if call == 2 {
			block = map[string]any{"type": "tool_use", "id": "toolu_question", "name": protocol.ClaudeQuestionTool, "input": map[string]any{}}
			input, _ := json.Marshal(map[string]any{"questions": questions})
			delta = map[string]string{"type": "input_json_delta", "partial_json": string(input)}
			stop = "tool_use"
		}
		if call == 3 {
			receivedAnswers.Store(bytes.Contains(body, []byte(customAnswer)) && bytes.Contains(body, []byte("Validate, Summarize")))
		}
		if bytes.Contains(body, []byte(followUp)) {
			sameContext.Store(bytes.Contains(body, []byte(first)))
			delta["text"] = "Follow-up result"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := []map[string]any{
			{"type": "message_start", "message": map[string]any{
				"id": fmt.Sprintf("msg_fixture_%d", call), "type": "message", "role": "assistant", "model": request.Model,
				"content": []any{}, "usage": map[string]int{"input_tokens": 4, "output_tokens": 0},
			}},
			{"type": "content_block_start", "index": 0, "content_block": block},
			{"type": "content_block_delta", "index": 0, "delta": delta},
			{"type": "content_block_stop", "index": 0},
			{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 10}},
			{"type": "message_stop"},
		}
		for _, event := range events {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
			w.(http.Flusher).Flush()
		}
	}))
	defer model.Close()
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)
	s, admin, cfg, _ := startConfiguredWorker(t, ctx, filepath.Join(root, "missing-codex"), func(cfg *Config) {
		cfg.Projects = nil
		if err := cfg.AddProject("fixture-project", "Native fixture", root); err != nil {
			t.Fatal(err)
		}
		cfg.CodexHome = t.TempDir()
	}, nil, nil)
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool {
		return d.ID == cfg.DeviceID && d.DispatchAgents != nil && slices.Equal(*d.DispatchAgents, []string{protocol.AgentClaudeCode})
	})
	unsupported := map[string]string{"id": "cannot-dispatch-codex", "deviceId": cfg.DeviceID, "projectId": "fixture-project", "agent": "codex", "prompt": first}
	doTaskRequest(t, s, admin, "POST", "/v1/admin/tasks", unsupported, 409)
	job := map[string]string{"id": "claude-task-fixture", "deviceId": cfg.DeviceID, "projectId": "fixture-project", "agent": "claude-code", "prompt": first}
	doTaskRequest(t, s, admin, "POST", "/v1/admin/tasks", job, 201)
	path := "/v1/admin/tasks/claude-task-fixture"
	stream, closeStream := openTaskStream(t, ctx, s, admin, path+"/events")
	defer closeStream()
	approval := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "approval" })
	if !approval.CanApprove {
		t.Fatal("Claude Code approval was not remotely actionable")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Claude Code accessed the write before approval: %v", err)
	}
	doTaskRequest(t, s, admin, "POST", path+"/controls",
		protocol.Control{ID: "follow", Kind: "steer", Text: followUp}, 202)
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "control_result" && e.ControlID == "follow" && e.Success })
	doTaskRequest(t, s, admin, "POST", path+"/controls",
		protocol.Control{ID: "approve", Kind: "approve", ApprovalID: approval.ApprovalID, Decision: "accept"}, 202)
	question := waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "approval" && e.Tool == protocol.ClaudeQuestionTool })
	approvals := readJSON[[]protocol.Approval](t, s, admin, "/v1/admin/approvals")
	if len(approvals) != 1 || !approvals[0].RemoteDecision || len(approvals[0].Questions) != len(questions) ||
		approvals[0].Questions[0].Header != questions[0].Header || !approvals[0].Questions[1].MultiSelect {
		t.Fatalf("Claude Code questions missing from the inbox: %+v", approvals)
	}
	doTaskRequest(t, s, admin, "POST", path+"/controls",
		protocol.Control{ID: "wrong-approve", Kind: "approve", ApprovalID: question.ApprovalID, Decision: "accept"}, 409)
	doTaskRequest(t, s, admin, "POST", path+"/controls",
		protocol.Control{ID: "incomplete", Kind: "answer", ApprovalID: question.ApprovalID, Answers: []string{customAnswer}}, 409)
	answer := protocol.Control{ID: "answers", Kind: "answer", ApprovalID: question.ApprovalID, Answers: []string{customAnswer, "Validate, Summarize"}}
	doTaskRequest(t, s, admin, "POST", path+"/controls", answer, 202)
	doTaskRequest(t, s, admin, "POST", path+"/controls", answer, 202)
	waitEvent(t, stream, func(e protocol.Event) bool {
		return e.Kind == "control_result" && e.ControlID == answer.ID && e.Success
	})
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "output" && e.Text == "Follow-up result" })
	waitEvent(t, stream, func(e protocol.Event) bool { return e.Kind == "completed" })
	if !receivedAnswers.Load() {
		t.Fatal("Claude Code did not send the answers back to the model")
	}
	if body, err := os.ReadFile(target); err != nil || string(body) != "approved isolated edit" || !sameContext.Load() {
		t.Fatalf("Claude Code did not execute the approved write and continue with the same context: %v", err)
	}
	task := readJSON[protocol.Task](t, s, admin, path)
	if task.Agent != protocol.AgentClaudeCode || task.Status != "completed" {
		t.Fatalf("wrong remote task state: %+v", task)
	}
	sessions := readJSON[[]protocol.Session](t, s, admin, "/v1/admin/sessions")
	if len(sessions) != 1 || sessions[0].Agent != protocol.AgentClaudeCode || sessions[0].Workspace != "Native fixture" {
		t.Fatalf("wrong session identity: %+v", sessions)
	}
}
