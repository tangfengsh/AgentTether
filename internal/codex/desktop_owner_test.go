package codex

import (
	"context"
	"encoding/json"
	"errors"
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

func TestQueuedReplyUsesLiveDesktopOwner(t *testing.T) {
	for _, tc := range []struct {
		name      string
		latest    string
		noOwner   bool
		loseAck   bool
		directAck bool
		wrongRoot bool
		want      error
		detail    string
		sends     int32
	}{
		{name: "original owner accepts", sends: 1},
		{name: "owner returns an unwrapped turn", directAck: true, sends: 1},
		{name: "lost receipt", loseAck: true, want: ErrUnconfirmedReply, sends: 1},
		{name: "desktop is no longer available", noOwner: true, want: ErrReplyWriterBusy, detail: protocol.ReplyWaitingCodexOwner},
		{name: "local turn began since the Hub saw idle", latest: "inProgress", want: ErrReplyWriterBusy, detail: protocol.ReplyWaitingCodexTurn},
		{name: "project changed", wrongRoot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			const threadID = "original-thread"
			const model = "test-model"
			var reads, sends atomic.Int32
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
						cwd := root
						if reads.Add(1) == 2 && tc.wrongRoot {
							cwd = filepath.Dir(root)
						}
						result["thread"] = map[string]any{
							"id": threadID, "cwd": cwd, "status": map[string]string{"type": "notLoaded"},
						}
					case "thread/resume":
						response = map[string]any{"id": request.ID, "error": map[string]any{
							"code": -32600, "message": "thread already has an active writer",
						}}
					case "thread/turns/list":
						status := tc.latest
						if status == "" {
							status = "completed"
						}
						result["data"] = []map[string]string{{"status": status}}
					case "model/list":
						result["data"] = []map[string]any{{
							"model": model, "displayName": "Test model", "inputModalities": []string{"text", "image"},
							"supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "high"}},
						}}
					case "turn/start", "turn/steer":
						t.Error("worker tried to write the desktop-owned thread")
					}
					if wsjson.Write(ctx, ws, response) != nil {
						return
					}
				}
			}))
			defer server.Close()

			image := filepath.Join(root, "image.png")
			endpoint := (&LocalAppServer{address: strings.TrimPrefix(server.URL, "http://")}).Endpoint().
				WithDesktopSocket(filepath.Join(root, "missing.sock"))
			endpoint.dialOwner = func() (desktopOwnerPipe, error) {
				client, desktop := net.Pipe()
				go func() {
					defer desktop.Close()
					for {
						var request struct {
							RequestID, Method, SourceClientID, TargetClientID string
							Version                                           int
							Params                                            json.RawMessage
						}
						if readDesktopOwnerFrame(desktop, &request) != nil {
							return
						}
						response := map[string]any{"type": "response", "requestId": request.RequestID, "resultType": "success"}
						switch request.Method {
						case "initialize":
							response["result"] = map[string]string{"clientId": "worker"}
						case "thread-owner-discovery":
							var params struct{ HostID, ConversationID string }
							if json.Unmarshal(request.Params, &params) != nil ||
								request.Version != 1 || request.SourceClientID != "worker" ||
								params.HostID != "local" || params.ConversationID != threadID {
								t.Error("discovery must target the exact local conversation")
							}
							if tc.noOwner {
								response["resultType"] = "error"
							} else {
								response["handledByClientId"] = "desktop"
							}
						case "thread-follower-start-turn":
							sends.Add(1)
							var params struct {
								ConversationID string
								TurnStart      struct {
									Request struct {
										ThreadID, ClientUserMessageID, Model, Effort string
										Input                                        []map[string]any
									}
									Context struct{ InheritThreadSettings bool }
								}
							}
							if err := json.Unmarshal(request.Params, &params); err != nil {
								t.Error(err)
								return
							}
							got := params.TurnStart.Request
							if request.Version != 2 || request.TargetClientID != "desktop" ||
								params.ConversationID != threadID || got.ThreadID != threadID ||
								got.ClientUserMessageID != protocol.CodexReplyMessagePrefix+"saved-reply" ||
								got.Model != model || got.Effort != "high" || !params.TurnStart.Context.InheritThreadSettings ||
								len(got.Input) != 2 || got.Input[0]["text"] != "Continue here" || got.Input[1]["path"] != image {
								t.Error("reply must preserve the original thread, message ID, input and settings")
							}
							if tc.loseAck {
								return
							}
							response["handledByClientId"] = "desktop"
							result := map[string]any{"turn": map[string]string{"id": "desktop-turn"}}
							if tc.directAck {
								response["result"] = result
							} else {
								response["result"] = map[string]any{"result": result}
							}
						default:
							t.Error("unexpected Desktop IPC method")
							return
						}
						if writeDesktopOwnerFrame(desktop, response) != nil {
							return
						}
					}
				}()
				return client, nil
			}

			reply := protocol.SessionReply{ID: "saved-reply", ThreadID: threadID, StartOnly: true, Model: model, ReasoningEffort: "high"}
			turn, err := ReplyToDesktopThread(ctx, endpoint, root, false, reply, func(context.Context) ([]string, string, error) {
				return []string{image}, "Continue here", nil
			})
			if tc.wrongRoot {
				if err == nil || !strings.Contains(err.Error(), "授权") {
					t.Fatalf("changed work directory should reject delivery: %v", err)
				}
			} else if !errors.Is(err, tc.want) || (err == nil && turn != "desktop-turn") {
				t.Fatalf("unexpected reply outcome: %q %v", turn, err)
			}
			if tc.detail != "" && ReplyWaitDetail(err) != tc.detail {
				t.Fatalf("unexpected wait reason: %v", err)
			}
			if sends.Load() != tc.sends {
				t.Fatalf("desktop received %d sends, want %d", sends.Load(), tc.sends)
			}
		})
	}
}
