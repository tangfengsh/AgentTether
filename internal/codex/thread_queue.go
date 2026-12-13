package codex

import (
	"context"
	"errors"

	"agenttether/internal/protocol"
)

// The Codex queue is durable across App Server processes using the same home.
// Its live owner consumes queued input without transferring the writer lock.
func enqueueDesktopReply(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error)) (bool, error) {
	client, err := connectDesktopClient(ctx, endpoint, true)
	if err != nil {
		return false, nil
	}
	defer client.connection.CloseNow()
	var state struct{ Thread desktopThread }
	if err := client.request(ctx, "thread/read", map[string]any{"threadId": reply.ThreadID, "includeTurns": false}, &state); err != nil {
		return false, nil
	}
	if !allowedDesktopThread(state.Thread, reply.ThreadID, root, allSessions) {
		return false, errors.New("会话已离开授权的工作目录")
	}
	if state.Thread.CanAcceptDirectInput != nil && !*state.Thread.CanAcceptDirectInput {
		return false, errors.New("原会话当前为只读，暂时无法继续回复")
	}
	// Probe compatibility before staging or handing any user content to Codex.
	if err := client.request(ctx, "thread/queue/list", map[string]any{"threadId": reply.ThreadID, "limit": 1}, nil); err != nil {
		return false, nil
	}
	images, text, err := prepare(ctx)
	if err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, nil
	}
	var result struct {
		QueuedSubmission struct{ ID, ClientUserMessageID string }
	}
	params := desktopReplyInput(reply, text, images)
	if err := client.request(ctx, "thread/queue/add", params, &result); err != nil {
		var rejected *desktopRejected
		if errors.As(err, &rejected) && rejected.code == -32601 {
			return false, nil
		}
		return false, ErrUnconfirmedReply
	}
	if result.QueuedSubmission.ClientUserMessageID != protocol.CodexReplyMessagePrefix+reply.ID ||
		!protocol.ValidID(result.QueuedSubmission.ID) {
		return false, ErrUnconfirmedReply
	}
	return true, nil
}
