package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"agenttether/internal/protocol"
)

var (
	ErrQuestionNotLoaded = errors.New("当前 Codex 服务未连接提问的原回合，回答尚未发送")
	ErrQuestionNotFound  = errors.New("未在原回合找到这道问题，回答尚未发送")
	ErrQuestionRead      = errors.New("读取 Codex 原回合失败，回答尚未发送")
	ErrQuestionRejected  = errors.New("Codex 拒绝了这次回答，请检查原回合状态")
)

type QuestionReply struct {
	QuestionItemID string `json:"questionItemId"`
	Question       string `json:"question"`
	Answer         string `json:"answer"`
}

func QuestionReplies(message string) []QuestionReply {
	body, ok := strings.CutPrefix(strings.TrimSpace(message), "<send_user_message_question_reply>")
	if !ok {
		return nil
	}
	body, ok = strings.CutSuffix(body, "</send_user_message_question_reply>")
	var replies []QuestionReply
	if !ok || json.Unmarshal([]byte(body), &replies) != nil {
		return nil
	}
	return replies
}

func QuestionID(call string, index int) string {
	return protocol.SessionID(call, protocol.CodexQuestionTool, strconv.Itoa(index))
}

func (r QuestionReply) ID() string {
	var parts []json.RawMessage
	var tool, call string
	var index *int
	if strings.TrimSpace(r.Answer) == "" || json.Unmarshal([]byte(r.QuestionItemID), &parts) != nil || len(parts) != 3 ||
		json.Unmarshal(parts[0], &tool) != nil || tool != protocol.CodexQuestionTool ||
		json.Unmarshal(parts[1], &call) != nil || !protocol.ValidID(call) ||
		json.Unmarshal(parts[2], &index) != nil || index == nil || *index < 0 {
		return ""
	}
	return QuestionID(call, *index)
}

// AnswerDesktopQuestion only steers the original active turn. Never resume,
// start or queue another turn when the question has gone away.
func AnswerDesktopQuestion(ctx context.Context, endpoint DesktopEndpoint, decision protocol.DesktopDecision, authorized func(string) bool) error {
	client, err := connectDesktopClient(ctx, endpoint, true)
	if err != nil {
		return err
	}
	defer client.connection.CloseNow()
	err = client.answerQuestion(ctx, decision, authorized)
	// A Windows Worker can have its own app-server while the original turn
	// belongs to the desktop. Only try that socket before any steer was sent.
	if errors.Is(err, ErrQuestionNotLoaded) && endpoint.local != nil && endpoint.socket != "" && ctx.Err() == nil {
		desktop, dialErr := connectDesktopClient(ctx, ControlSocket(endpoint.socket), true)
		if dialErr == nil {
			defer desktop.connection.CloseNow()
			return desktop.answerQuestion(ctx, decision, authorized)
		}
	}
	return err
}

func (client *desktopClient) answerQuestion(ctx context.Context, d protocol.DesktopDecision, authorized func(string) bool) error {
	if !protocol.ValidID(d.TurnID) || !protocol.ValidID(d.ThreadID) || !protocol.ValidID(d.ApprovalID) || !protocol.ValidQuestionAnswers([]string{d.Answer}) {
		return errors.New("问题或回答无效")
	}
	var state struct{ Thread desktopThread }
	if err := client.request(ctx, "thread/read", map[string]any{"threadId": d.ThreadID, "includeTurns": false}, &state); err != nil {
		return ErrQuestionRead
	}
	if state.Thread.ID != d.ThreadID || !authorized(state.Thread.CWD) {
		return errors.New("原会话已结束或不在授权范围内")
	}
	if state.Thread.Status.Type != "active" {
		return ErrQuestionNotLoaded
	}
	turn, err := client.activeTurn(ctx, d.ThreadID)
	if err != nil || turn != d.TurnID {
		return ErrReplyTurnEnded
	}
	params := map[string]any{"threadId": d.ThreadID, "turnId": turn, "limit": 40, "sortDirection": "desc", "deferImages": true,
		"deferOutput": map[string]bool{"commandExecution": true, "mcpToolCall": true}}
	// Newest first so an intervening answer takes precedence over the question.
	// A long running turn can contain thousands of items. The caller bounds
	// the scan by deadline. A repeated opaque cursor must never spin.
	seen := make(map[string]bool)
	for {
		if ctx.Err() != nil {
			return ErrQuestionRead
		}
		var items struct {
			NextCursor string
			Data       []struct {
				TurnID string
				Item   struct {
					Type, ID, Delivery string
					Content            []struct{ Type, Text string }
					Questions          []struct{ Title string }
				}
			}
		}
		if err := client.request(ctx, "thread/items/list", params, &items); err != nil {
			return ErrQuestionRead
		}
		for _, entry := range items.Data {
			if entry.TurnID != turn {
				continue
			}
			item := entry.Item
			if item.Type == "userMessage" {
				for _, block := range item.Content {
					for _, prior := range QuestionReplies(block.Text) {
						if prior.ID() == d.ApprovalID {
							// A retry after a lost receipt must not steer a second time.
							if prior.Answer == d.Answer {
								return nil
							}
							return errors.New("问题已回答")
						}
					}
				}
			}
			if item.Type != "agentMessage" || item.Delivery != "async" || !protocol.ValidID(item.ID) {
				continue
			}
			for i, q := range item.Questions {
				if QuestionID(item.ID, i) != d.ApprovalID || strings.TrimSpace(q.Title) == "" {
					continue
				}
				key, _ := json.Marshal([]any{protocol.CodexQuestionTool, item.ID, i})
				data, _ := json.Marshal([]QuestionReply{{QuestionItemID: string(key), Question: q.Title, Answer: d.Answer}})
				text := "<send_user_message_question_reply>\n" + string(data) + "\n</send_user_message_question_reply>"
				var receipt struct{ TurnID string }
				if err := client.request(ctx, "turn/steer", map[string]any{"threadId": d.ThreadID, "expectedTurnId": turn, "input": input(text)}, &receipt); err != nil {
					var rejected *desktopRejected
					if errors.As(err, &rejected) {
						return ErrQuestionRejected
					}
					return ErrUnconfirmedReply
				}
				if receipt.TurnID != turn {
					return ErrUnconfirmedReply
				}
				return nil
			}
		}
		if items.NextCursor == "" {
			break
		}
		if seen[items.NextCursor] {
			return ErrQuestionRead
		}
		seen[items.NextCursor] = true
		params["cursor"] = items.NextCursor
	}
	return ErrQuestionNotFound
}
