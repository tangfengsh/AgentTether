package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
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

func TestDesktopAppToolsReplyToOriginalThread(t *testing.T) {
	const thread, model, prompt = "desktop-thread", "chosen-model", "Reply once in this conversation"
	windowsReply := sendWindowsDesktopReply
	t.Cleanup(func() { sendWindowsDesktopReply = windowsReply })
	for _, tc := range []struct {
		name        string
		modelSchema string
		windowState string
		busy        bool
		want        string
		waitDetail  string
		wantError   error
	}{
		{name: "starts the requested model", modelSchema: `,"model":{"type":"string"}`, want: "new-turn"},
		{name: "preserves model when tool cannot set it"},
		{name: "waits for an active turn", modelSchema: `,"model":{"type":"string"}`, busy: true},
		{name: "uses the native tool when the window is still navigating", modelSchema: `,"model":{"type":"string"}`, windowState: "thread-selection", want: "new-turn"},
		{name: "keeps an unsent reply waiting when the tool cannot set the model", windowState: "thread-selection", waitDetail: protocol.ReplyWaitingCodexState},
		{name: "does not try another route after an unconfirmed desktop send", modelSchema: `,"model":{"type":"string"}`, windowState: "sent", wantError: ErrUnconfirmedReply},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			var sent atomic.Int32
			var windowSends atomic.Int32
			sendWindowsDesktopReply = nil
			if tc.windowState != "" {
				sendWindowsDesktopReply = func(_ context.Context, reply desktopWindowReply) (string, error) {
					if reply.ThreadID != thread || reply.Prompt != prompt || reply.Model != "Chosen model" {
						t.Error("desktop window did not receive the exact thread, prompt and model")
					}
					windowSends.Add(1)
					return tc.windowState, nil
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				for {
					var request struct {
						ID     int
						Method string
					}
					if wsjson.Read(ctx, ws, &request) != nil {
						return
					}
					if request.ID == 0 {
						continue
					}
					result := map[string]any{}
					response := map[string]any{"id": request.ID, "result": result}
					switch request.Method {
					case "thread/read":
						result["thread"] = map[string]any{"id": thread, "name": "Original conversation", "cwd": root, "status": map[string]string{"type": "notLoaded"}}
					case "thread/resume":
						delete(response, "result")
						response["error"] = map[string]any{"code": -32600, "message": "thread already has an active writer"}
					case "model/list":
						result["data"] = []map[string]string{{"model": model, "displayName": "Chosen model"}}
					case "thread/turns/list":
						if tc.windowState == "sent" && windowSends.Load() != 0 {
							delete(response, "result")
							response["error"] = map[string]any{"code": -32603, "message": "history unavailable"}
							break
						}
						status := "completed"
						if tc.busy {
							status = "inProgress"
						}
						result["data"] = []map[string]string{{"id": "old-turn", "status": status}}
						if sent.Load() != 0 {
							result["data"] = json.RawMessage(`[{"id":"new-turn","items":[{"type":"userMessage","content":[{"type":"text","text":"` + prompt + `"}]}]}]`)
						}
					case "initialize":
					default:
						t.Errorf("unexpected App Server request: %s", request.Method)
					}
					if wsjson.Write(ctx, ws, response) != nil {
						return
					}
				}
			}))
			defer server.Close()
			endpoint := (&LocalAppServer{address: strings.TrimPrefix(server.URL, "http://")}).Endpoint().WithDesktopSocket(filepath.Join(root, "missing.sock"))
			endpoint.dialOwner = func() (desktopOwnerPipe, error) { return nil, fs.ErrNotExist }
			endpoint.appTools = func(context.Context) []openDesktopToolPipe {
				return []openDesktopToolPipe{func() (desktopOwnerPipe, error) {
					client, desktop := net.Pipe()
					go func() {
						defer desktop.Close()
						var req struct {
							ID     string
							Method string
							Params struct {
								Namespace, Tool, ThreadID, CallID string
								CallerSource                      string
								Arguments                         map[string]string
							}
						}
						if readDesktopOwnerFrame(desktop, &req) != nil {
							return
						}
						if req.Method == "tools/list" {
							catalog := json.RawMessage(`{"tools":[{"namespace":"codex_app","name":"send_message_to_thread","inputSchema":{"properties":{"threadId":{},"prompt":{}` + tc.modelSchema + `},"required":["threadId","prompt"]}}]}`)
							_ = writeDesktopOwnerFrame(desktop, map[string]any{"id": req.ID, "result": catalog})
							return
						}
						sent.Add(1)
						p := req.Params
						if req.Method != "tools/call" || p.Namespace != "codex_app" || p.Tool != "send_message_to_thread" ||
							p.ThreadID != thread || p.CallID != "mobile-reply" || p.CallerSource != "codex" || p.Arguments["threadId"] != thread ||
							p.Arguments["model"] != model || p.Arguments["prompt"] != prompt {
							t.Error("desktop reply did not preserve the exact conversation, prompt and model")
						}
						// The desktop closes without a receipt. Confirm via the original history.
					}()
					return client, nil
				}}
			}
			reply := protocol.SessionReply{ID: "mobile-reply", ThreadID: thread, Model: model, StartOnly: true}
			turn, err := ReplyToDesktopThread(ctx, endpoint, root, false, reply, func(context.Context) ([]string, string, error) {
				return nil, prompt, nil
			})
			if tc.want != "" {
				if err != nil || turn != tc.want || sent.Load() != 1 {
					t.Fatalf("turn=%q sends=%d error=%v", turn, sent.Load(), err)
				}
			} else {
				wantError := tc.wantError
				if wantError == nil {
					wantError = ErrReplyWriterBusy
				}
				if !errors.Is(err, wantError) || turn != "" || sent.Load() != 0 {
					t.Fatalf("unsent reply returned turn=%q sends=%d error=%v", turn, sent.Load(), err)
				}
			}
			if tc.waitDetail != "" && ReplyWaitDetail(err) != tc.waitDetail {
				t.Fatalf("reply wait detail = %q, want %q", ReplyWaitDetail(err), tc.waitDetail)
			}
			if tc.windowState != "" && windowSends.Load() != 1 {
				t.Fatalf("window attempts = %d, want 1", windowSends.Load())
			}
		})
	}
}
