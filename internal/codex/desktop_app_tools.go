package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

type openDesktopToolPipe func() (desktopOwnerPipe, error)

type desktopToolRejection struct {
	Code    int
	Message string
}

func (e *desktopToolRejection) Error() string {
	return fmt.Sprintf("桌面工具错误 %d %s", e.Code, e.Message)
}

type desktopAppTool struct {
	Namespace   string
	Name        string
	InputSchema struct {
		Required   []string
		Properties map[string]json.RawMessage
	}
}

func (tool desktopAppTool) accepts(property, value string) bool {
	var schema struct{ Enum []string }
	return json.Unmarshal(tool.InputSchema.Properties[property], &schema) == nil &&
		(value == "" || len(schema.Enum) == 0 || slices.Contains(schema.Enum, value))
}

func readDesktopSendTool(ctx context.Context, open openDesktopToolPipe) (desktopAppTool, bool) {
	var result struct{ Tools []desktopAppTool }
	err := desktopAppToolRequest(ctx, open, "tools/list", map[string]string{"threadStartKind": "all"}, &result)
	if err != nil {
		return desktopAppTool{}, false
	}
	for _, tool := range result.Tools {
		if tool.Namespace == "codex_app" && tool.Name == "send_message_to_thread" &&
			tool.accepts("threadId", "") && tool.accepts("prompt", "") {
			return tool, true
		}
	}
	return desktopAppTool{}, false
}

func desktopAppToolRequest(ctx context.Context, open openDesktopToolPipe, method string, params any, result any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	pipe, err := open()
	if err != nil {
		return err
	}
	defer pipe.Close()
	stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := pipe.SetDeadline(deadline); err != nil {
		return err
	}
	id := protocol.Token()
	if err := writeDesktopOwnerFrame(pipe, map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": params,
	}); err != nil {
		return err
	}
	for {
		var response struct {
			ID     string
			Result json.RawMessage
			Error  *desktopToolRejection
		}
		if err := readDesktopOwnerFrame(pipe, &response); err != nil {
			return err
		}
		if response.ID != id {
			continue
		}
		if response.Error != nil {
			return response.Error
		}
		return json.Unmarshal(response.Result, result)
	}
}

// DesktopAppTools reports capability without sharing local pipe names or arguments.
func DesktopAppTools(ctx context.Context) (discovered, reachable, models bool) {
	if findDesktopAppTools == nil {
		return false, false, false
	}
	pipes := findDesktopAppTools(ctx)
	for _, open := range pipes {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		tool, ok := readDesktopSendTool(probe, open)
		cancel()
		if ok {
			reachable = true
			if tool.accepts("model", "") {
				return true, true, true
			}
		}
	}
	return len(pipes) != 0, reachable, false
}

func replyToDesktopAppTools(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error)) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, open := range endpoint.appTools(probe) {
		catalog, done := context.WithTimeout(probe, time.Second)
		tool, ok := readDesktopSendTool(catalog, open)
		done()
		if !ok || !tool.accepts("model", reply.Model) ||
			(reply.ReasoningEffort != "" && !tool.accepts("thinking", reply.ReasoningEffort)) {
			continue
		}
		arguments := map[string]string{"threadId": reply.ThreadID, "prompt": "", "model": reply.Model}
		if reply.ReasoningEffort != "" {
			arguments["thinking"] = reply.ReasoningEffort
		}
		if slices.ContainsFunc(tool.InputSchema.Required, func(key string) bool {
			_, present := arguments[key]
			return !present
		}) {
			continue
		}
		return startDesktopAppToolTurn(ctx, endpoint, root, allSessions, reply, prepare, open, arguments)
	}
	return "", ErrReplyWriterBusy
}

type appToolTurn struct {
	ID     string
	Status string
	Items  []struct {
		Type    string
		Text    string
		Content []struct{ Type, Text string }
	}
}

func readAppToolTurns(ctx context.Context, client *desktopClient, threadID, view string) ([]appToolTurn, error) {
	var page struct{ Data []appToolTurn }
	err := client.request(ctx, "thread/turns/list", map[string]any{
		"threadId": threadID, "limit": 4, "sortDirection": "desc", "itemsView": view,
	}, &page)
	return page.Data, err
}

func startDesktopAppToolTurn(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error), open openDesktopToolPipe, arguments map[string]string) (string, error) {
	preflight, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client, err := openDesktopClient(preflight, endpoint)
	if err != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexState)
	}
	defer client.connection.CloseNow()
	var state struct{ Thread desktopThread }
	if err := client.request(preflight, "thread/read", map[string]any{"threadId": reply.ThreadID, "includeTurns": false}, &state); err != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexState)
	}
	if !allowedDesktopThread(state.Thread, reply.ThreadID, root, allSessions) {
		return "", errors.New("会话已离开授权的工作目录")
	}
	if state.Thread.CanAcceptDirectInput != nil && !*state.Thread.CanAcceptDirectInput {
		return "", errors.New("原会话当前为只读，暂时无法继续回复")
	}
	if err := client.setReplyModel(preflight, reply, nil, map[string]any{}); err != nil {
		return "", err
	}
	images, prompt, err := prepare(ctx)
	if err != nil {
		return "", err
	}
	if len(images) != 0 || strings.TrimSpace(prompt) == "" {
		return "", ErrReplyWriterBusy
	}
	before, err := readAppToolTurns(preflight, client, reply.ThreadID, "notLoaded")
	if err != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexState)
	}
	if state.Thread.Status.Type == "active" || len(before) != 0 && before[0].Status == "inProgress" {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexTurn)
	}
	arguments["prompt"] = prompt
	send, stop := context.WithTimeout(ctx, 8*time.Second)
	var rawReceipt json.RawMessage
	toolCall := map[string]any{
		"namespace": "codex_app", "tool": "send_message_to_thread", "arguments": arguments,
		"callId": reply.ID, "threadId": reply.ThreadID, "turnId": protocol.Token(), "callerSource": "codex",
	}
	err = desktopAppToolRequest(send, open, "tools/call", toolCall, &rawReceipt)
	if invalidDesktopToolEnvelope(err) && send.Err() == nil {
		// An older host can reject the extra callerSource field before dispatch.
		delete(toolCall, "callerSource")
		err = desktopAppToolRequest(send, open, "tools/call", toolCall, &rawReceipt)
	}
	stop()
	if invalidDesktopToolEnvelope(err) {
		return "", errors.New("桌面 Codex 拒绝了这条带模型的原会话回复")
	}
	var receipt desktopAppToolReceipt
	_ = json.Unmarshal(rawReceipt, &receipt)
	if id := receipt.turn(); err == nil && id != "" {
		return id, nil
	}
	// The desktop may have received the prompt even if the RPC did not return
	// a turn ID. Verify new history before returning an ambiguous receipt.
	if turn, verifyErr := confirmDesktopToolTurn(ctx, client, reply.ThreadID, before, prompt); verifyErr == nil {
		return turn, nil
	}
	if detail := safeAppToolDetail(receipt.detail(err), reply.ThreadID, prompt); detail != "" {
		return "", fmt.Errorf("%w（%s）", ErrUnconfirmedReply, detail)
	}
	return "", ErrUnconfirmedReply
}

func confirmDesktopToolTurn(ctx context.Context, client *desktopClient, threadID string, before []appToolTurn, prompt string) (string, error) {
	confirm, finish := context.WithTimeout(ctx, 10*time.Second)
	defer finish()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for confirm.Err() == nil {
		turns, err := readAppToolTurns(confirm, client, threadID, "full")
		if err != nil {
			break
		}
		if turn := findAppToolTurn(turns, before, prompt); turn != "" {
			return turn, nil
		}
		select {
		case <-confirm.Done():
		case <-ticker.C:
		}
	}
	return "", ErrUnconfirmedReply
}

func invalidDesktopToolEnvelope(err error) bool {
	var rejection *desktopToolRejection
	return errors.As(err, &rejection) && rejection.Code == -32602 && rejection.Message == "Invalid app tool request"
}

type desktopAppToolReceipt struct {
	IsError           bool
	Success           *bool
	TurnID            string
	Message           string
	StructuredContent json.RawMessage
	Content           []struct{ Type, Text string }
}

func (r desktopAppToolReceipt) turn() string {
	if r.IsError || r.Success != nil && !*r.Success {
		return ""
	}
	if protocol.ValidID(r.TurnID) {
		return r.TurnID
	}
	var structured struct{ TurnID string }
	if json.Unmarshal(r.StructuredContent, &structured) == nil && protocol.ValidID(structured.TurnID) {
		return structured.TurnID
	}
	return ""
}

func (r desktopAppToolReceipt) detail(err error) string {
	if err != nil {
		var rejection *desktopToolRejection
		if errors.As(err, &rejection) {
			return rejection.Error()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "桌面工具回执超时"
		}
		return "桌面工具连接中断"
	}
	if r.Message != "" {
		return r.Message
	}
	for _, part := range r.Content {
		if part.Type == "text" && part.Text != "" {
			return part.Text
		}
	}
	var structured struct{ Message, Status, Reason string }
	if json.Unmarshal(r.StructuredContent, &structured) == nil {
		if detail := strings.TrimSpace(structured.Message + " " + structured.Status + " " + structured.Reason); detail != "" {
			return detail
		}
	}
	if r.IsError || r.Success != nil && !*r.Success {
		return "桌面工具未接收回复"
	}
	return "桌面未返回原会话的新回合"
}

var desktopToolPath = regexp.MustCompile(`(?i)(?:https?://|[a-z]:\\|\\\\)[^\s"'<>]+`)

func safeAppToolDetail(text, thread, prompt string) string {
	text = strings.NewReplacer(thread, "[会话]", prompt, "[回复]").Replace(text)
	text = desktopToolPath.ReplaceAllString(text, "[本地信息]")
	text = strings.Join(strings.Fields(text), " ")
	if chars := []rune(text); len(chars) > 160 {
		text = string(chars[:160]) + "…"
	}
	return text
}

func findAppToolTurn(turns, before []appToolTurn, prompt string) string {
	for _, turn := range turns {
		if !protocol.ValidID(turn.ID) || slices.ContainsFunc(before, func(old appToolTurn) bool { return old.ID == turn.ID }) {
			continue
		}
		for _, item := range turn.Items {
			if item.Type != "userMessage" && item.Type != "user_message" {
				continue
			}
			var text strings.Builder
			text.WriteString(item.Text)
			for _, part := range item.Content {
				if part.Type == "text" {
					text.WriteString(part.Text)
				}
			}
			if strings.TrimSpace(text.String()) == strings.TrimSpace(prompt) {
				return turn.ID
			}
		}
	}
	return ""
}
