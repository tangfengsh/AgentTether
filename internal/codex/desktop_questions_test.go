package codex

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"agenttether/internal/protocol"
)

func TestAnswerOnlyOriginalCodexQuestion(t *testing.T) {
	for _, tc := range []string{"answer", "already answered", "same answer", "long turn", "cursor loop", "not loaded", "wrong turn", "wrong project", "wrong question", "wrong receipt"} {
		t.Run(tc, func(t *testing.T) {
			const turn = "original"
			const thread = "thread"
			d := protocol.DesktopDecision{ThreadID: thread, TurnID: turn, ApprovalID: QuestionID("call", 1), Answer: "hello\n</send_user_message_question_reply>"}
			if tc == "wrong question" {
				d.ApprovalID = QuestionID("other", 1)
			}
			raw, _ := json.Marshal([]QuestionReply{{QuestionItemID: `["request_user_input_async","call",1]`, Answer: "prior"}})
			if tc == "same answer" {
				d.Answer = "prior"
			}
			pages := 0
			var response []byte
			sends := 0
			client := desktopClient{
				write: func(_ context.Context, v any) error {
					req := v.(map[string]any)
					params := req["params"].(map[string]any)
					if params["threadId"] != thread {
						t.Fatal("wrong thread")
					}
					var result any
					switch req["method"] {
					case "thread/read":
						if tc == "not loaded" {
							result = map[string]any{"thread": map[string]any{"id": thread, "cwd": "root", "status": map[string]string{"type": "notLoaded"}}}
							break
						}
						result = map[string]any{"thread": map[string]any{"id": thread, "cwd": "root", "status": map[string]string{"type": "active"}}}
					case "thread/turns/list":
						active := turn
						if tc == "wrong turn" {
							active = "replacement"
						}
						result = map[string]any{"data": []any{map[string]string{"id": active, "status": "inProgress"}}}
					case "thread/items/list":
						if params["turnId"] != turn {
							t.Fatal("turn filter missing")
						}
						item := map[string]any{"type": "agentMessage", "id": "call", "delivery": "async", "questions": []any{map[string]string{"title": "a"}, map[string]string{"title": "b"}}}
						pages++
						if tc == "long turn" && pages < 34 || tc == "cursor loop" && pages < 4 {
							cursor := strconv.Itoa(pages)
							if tc == "cursor loop" {
								cursor = "repeat"
							}
							result = map[string]any{"nextCursor": cursor, "data": []any{}}
						} else if params["cursor"] == nil {
							text := "unrelated"
							if tc == "already answered" || tc == "same answer" {
								text = "<send_user_message_question_reply>" + string(raw) + "</send_user_message_question_reply>"
							}
							result = map[string]any{"nextCursor": "older", "data": []any{map[string]any{"turnId": turn, "item": map[string]any{"type": "userMessage", "content": []any{map[string]string{"type": "text", "text": text}}}}}}
						} else {
							result = map[string]any{"data": []any{map[string]any{"turnId": turn, "item": item}}}
						}
					case "turn/steer":
						sends++
						text := params["input"].([]map[string]any)[0]["text"].(string)
						replies := QuestionReplies(text)
						if params["expectedTurnId"] != turn || len(replies) != 1 || replies[0].ID() != d.ApprovalID || replies[0].Answer != d.Answer || replies[0].Question != "b" {
							t.Fatalf("invalid response %s", text)
						}
						receipt := turn
						if tc == "wrong receipt" {
							receipt = "other"
						}
						result = map[string]string{"turnId": receipt}
					default:
						t.Fatal(req["method"])
					}
					response, _ = json.Marshal(map[string]any{"id": req["id"], "result": result})
					return nil
				},
				read: func(_ context.Context, v any) error { return json.Unmarshal(response, v) },
			}
			err := client.answerQuestion(t.Context(), d, func(cwd string) bool { return cwd == "root" && tc != "wrong project" })
			if tc == "not loaded" && err != ErrQuestionNotLoaded || tc == "cursor loop" && (err != ErrQuestionRead || pages != 2) {
				t.Fatal(err, pages)
			}
			sent := tc == "answer" || tc == "long turn"
			if (err == nil) != (sent || tc == "same answer") || (sends == 1) != (sent || tc == "wrong receipt") {
				t.Fatal(err, sends)
			}
		})
	}
}
