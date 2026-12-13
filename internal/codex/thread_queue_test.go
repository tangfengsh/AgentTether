package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestReplyQueuesOnNativeServerWhenDesktopWriterIsBusy(t *testing.T) {
	for _, tc := range []struct {
		name        string
		unsupported bool
		lostReceipt bool
		model       string
		want        error
		adds        int32
	}{
		{name: "queued for the original server", adds: 1},
		{name: "lost acknowledgement", lostReceipt: true, want: ErrUnconfirmedReply, adds: 1},
		{name: "older Codex", unsupported: true, want: ErrReplyWriterBusy},
		{name: "selected model must be preserved", model: "chosen-model", want: ErrReplyWriterBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			const thread = "original-thread"
			const messageID = protocol.CodexReplyMessagePrefix + "saved-reply"
			var adds, prepares atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				experimental := false
				for {
					var req struct {
						ID     int
						Method string
						Params json.RawMessage
					}
					if err := wsjson.Read(ctx, ws, &req); err != nil {
						return
					}
					if req.ID == 0 {
						continue
					}
					result := map[string]any{}
					response := map[string]any{"id": req.ID, "result": result}
					switch req.Method {
					case "initialize":
						var params struct {
							Capabilities struct{ ExperimentalAPI bool }
						}
						_ = json.Unmarshal(req.Params, &params)
						experimental = params.Capabilities.ExperimentalAPI
					case "thread/read":
						result["thread"] = map[string]any{"id": thread, "cwd": root, "status": map[string]string{"type": "notLoaded"}}
					case "thread/resume":
						response["error"] = map[string]any{"code": -32600, "message": "thread already has an active writer"}
					case "thread/queue/list":
						if tc.unsupported {
							response["error"] = map[string]any{"code": -32601, "message": "Method not found"}
						}
					case "thread/queue/add":
						adds.Add(1)
						var params struct {
							ThreadID            string
							ClientUserMessageID string
							Input               []struct{ Type, Text, Path string }
						}
						if json.Unmarshal(req.Params, &params) != nil || !experimental || params.ThreadID != thread ||
							params.ClientUserMessageID != messageID || len(params.Input) != 2 ||
							params.Input[0].Text != "Continue the original thread" ||
							params.Input[1].Type != "localImage" || params.Input[1].Path != filepath.Join(root, "image.png") {
							t.Error("queued input changed its original thread, message ID or attachments")
						}
						if tc.lostReceipt {
							return
						}
						result["queuedSubmission"] = map[string]string{"id": "native-queue-item", "clientUserMessageId": messageID}
					case "turn/start", "turn/steer":
						t.Error("the second server tried to start a turn after losing the writer")
					}
					if err := wsjson.Write(ctx, ws, response); err != nil {
						return
					}
				}
			}))
			defer server.Close()
			endpoint := (&LocalAppServer{address: strings.TrimPrefix(server.URL, "http://")}).Endpoint()
			endpoint.dialOwner = func() (desktopOwnerPipe, error) { return nil, fs.ErrNotExist }
			turn, err := ReplyToDesktopThread(ctx, endpoint, root, false,
				protocol.SessionReply{ID: "saved-reply", ThreadID: thread, StartOnly: true, Model: tc.model},
				func(context.Context) ([]string, string, error) {
					prepares.Add(1)
					return []string{filepath.Join(root, "image.png")}, "Continue the original thread", nil
				})
			if !errors.Is(err, tc.want) || turn != "" || adds.Load() != tc.adds || prepares.Load() != tc.adds {
				t.Fatalf("turn=%q error=%v enqueues=%d prepares=%d", turn, err, adds.Load(), prepares.Load())
			}
		})
	}
}
