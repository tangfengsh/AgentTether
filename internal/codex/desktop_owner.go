package codex

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"time"

	"agenttether/internal/protocol"
)

type desktopOwnerPipe interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

type desktopOwnerClient struct {
	pipe desktopOwnerPipe
	id   string
}

type desktopOwnerResponse struct {
	Type              string
	RequestID         string
	HandledByClientID string
	ResultType        string
	Result            json.RawMessage
}

type desktopOwnerTurn struct {
	Turn struct{ ID string }
}

type desktopOwnerWait string

func (e desktopOwnerWait) Error() string { return string(e) }
func (e desktopOwnerWait) Unwrap() error { return ErrReplyWriterBusy }

func ReplyWaitDetail(err error) string {
	var reason desktopOwnerWait
	if errors.As(err, &reason) {
		return reason.Error()
	}
	return protocol.ReplyWaitingCodexDetail
}

// The desktop IPC router can find the live owner even when the app server
// that it uses is connected to the desktop over private stdio.
func replyToDesktopOwner(ctx context.Context, endpoint DesktopEndpoint, root string, allSessions bool, reply protocol.SessionReply, prepare func(context.Context) ([]string, string, error)) (string, error) {
	preflight, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pipe, err := endpoint.dialOwner()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", desktopOwnerWait(protocol.ReplyWaitingCodexPipe)
		}
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexAccess)
	}
	defer pipe.Close()
	stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
	defer stop()
	deadline, _ := preflight.Deadline()
	if err := pipe.SetDeadline(deadline); err != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexAccess)
	}
	owner := desktopOwnerClient{pipe: pipe, id: "initializing-client"}
	target, err := owner.findThread(reply.ThreadID)
	if err != nil {
		return "", err
	}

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
	switch state.Thread.Status.Type {
	case "active":
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexTurn)
	case "idle", "notLoaded":
	default:
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexState)
	}
	images, text, err := prepare(ctx)
	if err != nil {
		return "", err
	}
	params := desktopReplyInput(reply, text, images)
	if err := client.setReplyModel(ctx, reply, images, params); err != nil {
		return "", err
	}
	send, cancelSend := context.WithTimeout(ctx, 20*time.Second)
	defer cancelSend()
	// Check for a locally started turn after preparing attachments and before
	// forwarding a reply that was queued for the next turn.
	var turns struct{ Data []struct{ Status string } }
	if err := client.request(send, "thread/turns/list", map[string]any{
		"threadId": reply.ThreadID, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded",
	}, &turns); err != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexState)
	}
	if len(turns.Data) != 0 && turns.Data[0].Status == "inProgress" {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexTurn)
	}
	deadline, _ = send.Deadline()
	if err := pipe.SetDeadline(deadline); err != nil || send.Err() != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexAccess)
	}
	receipt, err := owner.request("thread-follower-start-turn", 2, target, time.Until(deadline), map[string]any{
		"conversationId": reply.ThreadID,
		"turnStart": map[string]any{
			"request": params,
			"context": map[string]any{"inheritThreadSettings": true, "attachments": []any{}, "commentAttachments": []any{}},
		},
	})
	if err != nil || receipt.ResultType != "success" || (receipt.HandledByClientID != "" && receipt.HandledByClientID != target) {
		// The owner may have accepted the message before the connection failed.
		return "", ErrUnconfirmedReply
	}
	var outcome struct {
		desktopOwnerTurn
		Result desktopOwnerTurn
	}
	if err := json.Unmarshal(receipt.Result, &outcome); err != nil {
		return "", ErrUnconfirmedReply
	}
	turn := outcome.Result.Turn.ID
	if turn == "" {
		turn = outcome.Turn.ID
	}
	if !protocol.ValidID(turn) {
		return "", ErrUnconfirmedReply
	}
	return turn, nil
}

func (c *desktopOwnerClient) findThread(threadID string) (string, error) {
	initialized, err := c.request("initialize", 0, "", 4*time.Second, map[string]string{"clientType": "agenttether"})
	var identity struct{ ClientID string }
	if err != nil || initialized.ResultType != "success" || json.Unmarshal(initialized.Result, &identity) != nil || identity.ClientID == "" {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexHandshake)
	}
	c.id = identity.ClientID
	found, err := c.request("thread-owner-discovery", 1, "", 4*time.Second, map[string]string{
		"hostId": "local", "conversationId": threadID,
	})
	if err != nil {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexHandshake)
	}
	if found.ResultType != "success" || found.HandledByClientID == "" || found.HandledByClientID == c.id {
		return "", desktopOwnerWait(protocol.ReplyWaitingCodexOwner)
	}
	return found.HandledByClientID, nil
}

func (c *desktopOwnerClient) request(method string, version int, target string, timeout time.Duration, params any) (desktopOwnerResponse, error) {
	id := protocol.Token()
	message := map[string]any{
		"type": "request", "requestId": id, "sourceClientId": c.id, "method": method,
		"version": version, "timeoutMs": timeout.Milliseconds(), "params": params,
	}
	if target != "" {
		message["targetClientId"] = target
	}
	if err := writeDesktopOwnerFrame(c.pipe, message); err != nil {
		return desktopOwnerResponse{}, err
	}
	for {
		var response desktopOwnerResponse
		if err := readDesktopOwnerFrame(c.pipe, &response); err != nil {
			return desktopOwnerResponse{}, err
		}
		switch response.Type {
		case "response":
			if response.RequestID == id {
				return response, nil
			}
		case "client-discovery-request":
			if err := writeDesktopOwnerFrame(c.pipe, map[string]any{
				"type": "client-discovery-response", "requestId": response.RequestID,
				"response": map[string]bool{"canHandle": false},
			}); err != nil {
				return desktopOwnerResponse{}, err
			}
		}
	}
}

func writeDesktopOwnerFrame(w io.Writer, message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	frame := binary.LittleEndian.AppendUint32(make([]byte, 0, 4+len(data)), uint32(len(data)))
	frame = append(frame, data...)
	n, err := w.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	return err
}

func readDesktopOwnerFrame(r io.Reader, message any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size == 0 || size > 256<<20 {
		return errors.New("invalid Codex Desktop IPC frame")
	}
	if size > 1<<20 {
		// Large broadcasts can contain full conversation snapshots.
		_, err := io.CopyN(io.Discard, r, int64(size))
		return err
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	return json.Unmarshal(data, message)
}
