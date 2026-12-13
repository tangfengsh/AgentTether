package worker

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestDesktopCommandApprovalThroughHub(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires a local Unix App Server socket")
	}
	for _, decision := range []string{"accept", "decline"} {
		t.Run(decision, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			home, err := os.MkdirTemp("/tmp", "at-approval-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(home)
			sock := desktopSocket(home)
			if err := os.Mkdir(filepath.Dir(sock), 0700); err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			const threadID = "approval-thread"
			var root string
			var closed atomic.Bool
			received := make(chan string, 1)
			host := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				for {
					var request struct {
						ID     int
						Method string
						Result struct{ Decision string }
					}
					if wsjson.Read(ctx, ws, &request) != nil {
						return
					}
					if request.ID == 0 {
						continue
					}
					state := map[string]any{"type": "active"}
					if !closed.Load() {
						state["activeFlags"] = []string{"waitingOnApproval"}
					}
					thread := map[string]any{"id": threadID, "cwd": root, "status": state}
					switch request.Method {
					case "thread/loaded/list":
						err = wsjson.Write(ctx, ws, map[string]any{"id": request.ID, "result": map[string]any{"data": []string{threadID}}})
					case "thread/list":
						err = wsjson.Write(ctx, ws, map[string]any{"id": request.ID, "result": map[string]any{"data": []any{thread}}})
					case "thread/read", "thread/resume":
						err = wsjson.Write(ctx, ws, map[string]any{"id": request.ID, "result": map[string]any{"thread": thread}})
						if err == nil && request.Method == "thread/resume" && !closed.Load() {
							err = wsjson.Write(ctx, ws, map[string]any{"id": 99, "method": "item/commandExecution/requestApproval",
								"params": map[string]any{"threadId": threadID, "turnId": "turn-1", "itemId": "item-1", "command": "printf safe-fixture", "cwd": root}})
						}
					case "":
						if request.ID != 99 || (request.Result.Decision != "accept" && request.Result.Decision != "decline") {
							return
						}
						if closed.CompareAndSwap(false, true) {
							received <- request.Result.Decision
						}
						err = wsjson.Write(ctx, ws, map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": threadID, "requestId": 99}})
					default:
						err = wsjson.Write(ctx, ws, map[string]any{"id": request.ID, "result": map[string]any{}})
					}
					if err != nil {
						return
					}
				}
			})}
			defer host.Close()
			go host.Serve(ln)
			h, admin, _, _ := startConfiguredWorker(t, ctx, "", func(cfg *Config) {
				root = cfg.Projects[0].Root
				cfg.CodexHome = home
				cfg.ObserveSince = time.Now().UnixMilli()
			}, nil, nil)
			var item protocol.Approval
			waitFor(t, ctx, func() bool {
				items := readJSON[[]protocol.Approval](t, h, admin, "/v1/admin/approvals")
				if len(items) != 1 || !items[0].RemoteDecision {
					return false
				}
				item = items[0]
				return true
			})
			if !item.CanApprove || !strings.Contains(item.Text, "printf safe-fixture") || !strings.Contains(item.Text, root) {
				t.Fatalf("remote approval lacks command or scope: %+v", item)
			}
			var cookie *http.Cookie
			post := func(route string, body any, expected int) {
				t.Helper()
				data, _ := json.Marshal(body)
				req, _ := http.NewRequestWithContext(ctx, "POST", h.URL+route, strings.NewReader(string(data)))
				req.Header.Set("Origin", h.URL)
				if cookie != nil {
					req.AddCookie(cookie)
				}
				res, err := h.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				if res.StatusCode != expected {
					t.Fatalf("%s: HTTP %d, expected %d", route, res.StatusCode, expected)
				}
				if cookie == nil {
					cookie = res.Cookies()[0]
				}
			}
			post("/v1/app/login", map[string]string{"token": admin}, 201)
			post("/v1/app/sessions/"+item.SessionID+"/approvals/"+item.ID+"/decision", map[string]string{"decision": decision}, 202)
			select {
			case got := <-received:
				if got != decision {
					t.Fatalf("received %q, want %q", got, decision)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			waitFor(t, ctx, func() bool {
				events := readJSON[[]protocol.Event](t, h, admin, "/v1/admin/sessions/"+item.SessionID+"/events")
				for _, e := range events {
					if e.Kind == "desktop_approval_result" && e.ApprovalID == item.ID && e.Success {
						return true
					}
				}
				return false
			})
			if got := readJSON[[]protocol.Approval](t, h, admin, "/v1/admin/approvals"); len(got) != 0 {
				t.Fatalf("approval still open: %+v", got)
			}
		})
	}
}
