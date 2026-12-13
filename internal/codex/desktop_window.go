package codex

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

type desktopWindowReply struct {
	ThreadID, Title, Workspace, Model, Prompt string
	ModelNames                                []string
	Anchors                                   []string
	ProbeOnly                                 bool
}

func replyThroughDesktopWindow(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error)) (string, error) {
	preflight, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client, err := openDesktopClient(preflight, endpoint)
	if err != nil {
		return "", ErrReplyWriterBusy
	}
	defer client.connection.CloseNow()
	var state struct{ Thread desktopThread }
	if client.request(preflight, "thread/read", map[string]any{"threadId": reply.ThreadID, "includeTurns": false}, &state) != nil {
		return "", ErrReplyWriterBusy
	}
	thread := state.Thread
	if !allowedDesktopThread(thread, reply.ThreadID, root, allSessions) ||
		(thread.CanAcceptDirectInput != nil && !*thread.CanAcceptDirectInput) {
		return "", errors.New("原会话未授权接收远程回复")
	}
	if strings.TrimSpace(thread.Name) == "" {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexOwner)
	}
	models, err := client.models(preflight)
	if err != nil {
		return "", ErrReplyWriterBusy
	}
	position := slices.IndexFunc(models, func(m protocol.CodexModel) bool { return m.ID == reply.Model })
	if position < 0 {
		return "", errors.New("本机 Codex 已无法使用所选模型")
	}
	model := models[position]
	if reply.ReasoningEffort != "" && reply.ReasoningEffort != model.DefaultReasoningEffort {
		return "", ErrReplyWriterBusy
	}
	before, err := readAppToolTurns(preflight, client, reply.ThreadID, "full")
	if err != nil {
		return "", ErrReplyWriterBusy
	}
	if thread.Status.Type == "active" || len(before) != 0 && before[0].Status == "inProgress" {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexTurn)
	}
	images, text, err := prepare(ctx)
	if err != nil {
		return "", err
	}
	if len(images) != 0 || strings.TrimSpace(text) == "" {
		return "", ErrReplyWriterBusy
	}
	windowReply := desktopWindowReply{ThreadID: reply.ThreadID, Title: thread.Name,
		Workspace: filepath.Base(thread.CWD), Model: model.Name, Prompt: text, Anchors: desktopTranscriptAnchors(before)}
	for _, option := range models {
		windowReply.ModelNames = append(windowReply.ModelNames, option.Name)
	}
	send, stop := context.WithTimeout(ctx, 15*time.Second)
	status, err := sendWindowsDesktopReply(send, windowReply)
	stop()
	if err == nil {
		switch status {
		case "busy":
			return "", desktopOwnerWait(protocol.ReplyWaitingCodexTurn)
		case "draft":
			return "", errors.New("桌面 Codex 的原会话输入框里还有未发送的草稿")
		case "window":
			return "", desktopOwnerWait(protocol.ReplyWaitingCodexOwner)
		case "thread-link":
			return "", errors.New("Windows 没有打开这条 Codex 原会话的链接")
		case "thread-selection":
			// The script returns this only before writing into the composer.
			// The same reply can use the native thread tool or wait in the inbox.
			return "", desktopOwnerWait(protocol.ReplyWaitingCodexState)
		case "model":
			return "", errors.New("Codex 桌面窗口未能确认所选模型")
		case "input":
			return "", errors.New("Codex 桌面的原会话输入框暂时不可操作")
		}
	}
	return confirmDesktopToolTurn(ctx, client, reply.ThreadID, before, text)
}

// A recent line from the exact native thread can corroborate an accessible
// conversation whose desktop sidebar does not publish selection state.
func desktopTranscriptAnchors(turns []appToolTurn) []string {
	var anchors []string
	for _, turn := range turns {
		for index := len(turn.Items) - 1; index >= 0; index-- {
			item := turn.Items[index]
			switch item.Type {
			case "userMessage", "user_message", "agentMessage", "agent_message":
			default:
				continue
			}
			text := item.Text
			for _, part := range item.Content {
				if part.Type == "text" {
					text += part.Text
				}
			}
			for line := range strings.SplitSeq(text, "\n") {
				line = strings.Join(strings.Fields(line), " ")
				runes := []rune(line)
				if len(runes) < 22 || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "|") {
					continue
				}
				if len(runes) > 42 {
					line = string(runes[:42])
				}
				anchors = append(anchors, line)
				if len(anchors) == 6 {
					return anchors
				}
				break
			}
		}
	}
	return anchors
}
