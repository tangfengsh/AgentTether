package worker

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestCodexAsyncQuestionInbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	home := t.TempDir()
	s, admin, cfg, _ := startConfiguredWorker(t, ctx, filepath.Join(home, "unused"), func(c *Config) {
		c.CodexHome = home
		c.ObserveSince = time.Now().UnixMilli() - 100
	}, nil, nil)
	path := testRollout(t, home, "manual-session", cfg.Projects[0].Root)
	appendRecord := func(kind string, payload any) { writeRollout(t, path, time.Now(), kind, payload) }
	appendRecord("event_msg", map[string]string{"type": "task_started", "turn_id": "turn"})
	ask := func(call string) {
		appendRecord("response_item", map[string]any{
			"type": "function_call", "call_id": call, "name": "request_user_input_async",
			"arguments": `{"questions":[{"title":"Scope?","options":["A","B"]},{"title":"Migration?"}]}`,
			"internal_chat_message_metadata_passthrough": map[string]string{"turn_id": "turn"},
		})
		appendRecord("response_item", map[string]string{"type": "function_call_output", "call_id": call, "output": `{"accepted":true}`})
	}
	ask("call_1")
	appendRecord("response_item", assistantMessage("Still working"))
	pending := func(n int) []protocol.Approval {
		t.Helper()
		var items []protocol.Approval
		waitFor(t, ctx, func() bool {
			items = readJSON[[]protocol.Approval](t, s, admin, "/v1/admin/approvals")
			return len(items) == n
		})
		return items
	}
	items := pending(2)
	for _, item := range items {
		if !item.RemoteDecision || item.CanApprove || item.Tool != protocol.CodexQuestionTool || len(item.Questions) != 1 || item.SessionID != protocol.SessionID(cfg.DeviceID, "manual", "manual-session") {
			t.Fatalf("bad question: %+v", item)
		}
	}
	if items[0].ID == items[1].ID {
		t.Fatal("missing distinct question IDs")
	}
	answer := func(index int, role string) {
		id, _ := json.Marshal([]any{"request_user_input_async", "call_1", index})
		data, _ := json.Marshal([]map[string]string{{"questionItemId": string(id), "answer": "A"}})
		body := "<send_user_message_question_reply>\n" + string(data) + "\n</send_user_message_question_reply>"
		appendRecord("response_item", map[string]any{
			"type": "message", "role": role, "content": []map[string]string{{"type": "input_text", "text": body}},
		})
	}
	answer(1, "assistant")
	answer(0, "user")
	if left := pending(1)[0]; left.Questions[0].Question != "Migration?" || len(left.Questions[0].Options) != 0 {
		t.Fatalf("wrong pending question: %+v", left)
	}
	answer(1, "user")
	pending(0)
	ask("call_2")
	pending(2)
	appendRecord("event_msg", map[string]string{"type": "turn_aborted", "turn_id": "turn"})
	pending(0)
}
