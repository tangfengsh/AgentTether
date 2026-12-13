package codex

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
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

func TestReplyReusesOriginalDesktopAfterWriterRejection(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires a Unix socket fixture")
	}
	for _, tc := range []struct {
		name                   string
		busy, desktopAvailable bool
		wantError              error
		workerSends, deskSends int32
	}{
		{"desktop owns the thread", true, true, nil, 0, 1},
		{"desktop is unreachable", true, false, ErrReplyWriterBusy, 0, 0},
		{"acceptance was not confirmed", false, true, ErrUnconfirmedReply, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home, err := os.MkdirTemp("/tmp", "at-codex-writer-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(home) })
			socket := filepath.Join(home, "control.sock")
			var workerSends, desktopSends atomic.Int32
			const thread = "original-thread"
			handler := func(busy, loseReceipt bool, sends *atomic.Int32) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					ws, err := websocket.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer ws.CloseNow()
					for {
						var request struct {
							ID     int
							Method string
							Params struct{ ThreadID, ClientUserMessageID string }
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
						case "thread/read", "thread/resume":
							result["thread"] = map[string]any{"id": thread, "cwd": root, "status": map[string]string{"type": "idle"}}
							if request.Method == "thread/resume" && busy {
								response = map[string]any{"id": request.ID, "error": map[string]any{"code": -32600, "message": "thread already has an active writer"}}
							}
						case "turn/start":
							if request.Params.ThreadID != thread || request.Params.ClientUserMessageID != protocol.CodexReplyMessagePrefix+"same-id" {
								t.Error("reply changed thread or message ID")
							}
							sends.Add(1)
							if loseReceipt {
								return
							}
							result["turn"] = map[string]string{"id": "desktop-turn"}
						}
						if wsjson.Write(ctx, ws, response) != nil {
							return
						}
					}
				}
			}
			worker := httptest.NewServer(handler(tc.busy, !tc.busy, &workerSends))
			defer worker.Close()
			if tc.desktopAvailable {
				listener, err := net.Listen("unix", socket)
				if err != nil {
					t.Fatal(err)
				}
				desktop := &http.Server{Handler: handler(false, false, &desktopSends)}
				go desktop.Serve(listener)
				defer desktop.Close()
			}
			endpoint := (&LocalAppServer{address: strings.TrimPrefix(worker.URL, "http://")}).Endpoint().WithDesktopSocket(socket)
			prepares := 0
			turn, err := ReplyToDesktopThread(ctx, endpoint, root, false, protocol.SessionReply{ID: "same-id", ThreadID: thread, StartOnly: true},
				func(context.Context) ([]string, string, error) {
					prepares++
					return nil, "Original reply", nil
				})
			if !errors.Is(err, tc.wantError) || (err == nil && turn != "desktop-turn") {
				t.Fatalf("unexpected native reply result: %q %v", turn, err)
			}
			if workerSends.Load() != tc.workerSends || desktopSends.Load() != tc.deskSends || prepares != int(tc.workerSends+tc.deskSends) {
				t.Fatalf("unexpected reply submission: Worker=%d Desktop=%d prepares=%d", workerSends.Load(), desktopSends.Load(), prepares)
			}
		})
	}
}
