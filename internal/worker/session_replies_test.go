package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const fixtureModel = "fixture-codex"
const fixtureFastModel = "fixture-fast-codex"

type desktopTestRequest struct {
	ID     int
	Method string
	Params struct {
		ThreadID            string
		ExpectedTurnID      string
		TurnID              string
		ClientUserMessageID string
		Model               string
		Effort              string
		Input               []struct{ Type, Text, Path string }
	}
}

func desktopFixture(t *testing.T, ctx context.Context, threadID string, root *string, waiting, writerBusy *atomic.Bool) (string, *atomic.Bool, <-chan desktopTestRequest) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "at-codex-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })

	dir := filepath.Join(home, "app-server-control")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "app-server-control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan desktopTestRequest, 8)
	var loaded atomic.Bool
	var active atomic.Bool
	daemon := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var req desktopTestRequest
			if wsjson.Read(ctx, conn, &req) != nil {
				return
			}
			if req.ID == 0 {
				continue
			}
			result := map[string]any{}
			switch req.Method {
			case "model/list":
				result["data"] = []map[string]any{
					{"model": fixtureModel, "displayName": "Codex Test Model", "inputModalities": []string{"text", "image"},
						"defaultReasoningEffort": "medium", "supportedReasoningEfforts": []map[string]string{
							{"reasoningEffort": "medium"}, {"reasoningEffort": "high"}, {"reasoningEffort": "xhigh"},
						}},
					{"model": fixtureFastModel, "displayName": "Codex Fast Model", "inputModalities": []string{"text"},
						"defaultReasoningEffort": "low", "supportedReasoningEfforts": []map[string]string{{"reasoningEffort": "low"}}},
				}
			case "thread/loaded/list":
				result["data"] = []string{threadID}
			case "thread/list":
				status := map[string]any{"type": "active"}
				if waiting != nil && waiting.Load() {
					status["activeFlags"] = []string{"waitingOnApproval"}
				}
				result["data"] = []any{map[string]any{"id": threadID, "cwd": *root, "status": status}}
			case "thread/read", "thread/resume":
				if req.Method == "thread/resume" {
					if writerBusy != nil && writerBusy.Load() {
						if wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "error": map[string]any{
							"code": -32600, "message": "thread already has an active writer",
						}}) != nil {
							return
						}
						continue
					}
					loaded.Store(true)
				}
				status := "idle"
				if !loaded.Load() {
					status = "notLoaded"
				} else if active.Load() {
					status = "active"
				}
				result["thread"] = map[string]any{"id": threadID, "cwd": *root, "status": map[string]string{"type": status}}
			case "thread/turns/list":
				result["data"] = []any{map[string]string{"id": "active-turn", "status": "inProgress"}}
			case "turn/start", "turn/steer", "turn/interrupt", "thread/delete":
				received <- req
				if req.Method == "turn/start" {
					result["turn"] = map[string]string{"id": "active-turn"}
				}
				if req.Method == "turn/interrupt" {
					active.Store(false)
				}
			}
			if wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": result}) != nil {
				return
			}
		}
	})}
	go daemon.Serve(listener)
	t.Cleanup(func() { daemon.Close() })
	return home, &active, received
}

func fixturePNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 24, 12))
	for x := range 24 {
		for y := range 12 {
			picture.Set(x, y, color.RGBA{R: 18, G: 104, B: 81, A: 255})
		}
	}
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, picture); err != nil {
		t.Fatal(err)
	}
	return imageData.Bytes()
}

func TestReplyInExistingCodexThread(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires the macOS Worker and its local Unix App Server transport")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
	defer cancel()
	const threadID = "original-thread"
	const blockedThread = "blocked-thread"
	var root string
	home, active, received := desktopFixture(t, ctx, threadID, &root, nil, nil)
	var network workerNetwork
	h, admin, cfg, _ := startConfiguredWorker(t, ctx, "", func(c *Config) {
		root = c.Projects[0].Root
		c.Projects[0].IncludeExisting = true
		c.Projects[0].ObserveOnly = true
		c.CodexHome = home
		c.ObserveSince = time.Now().Add(-time.Minute).UnixMilli()
		if err := c.AllowCodexReply("work", blockedThread, false); err != nil {
			t.Fatal(err)
		}
	}, network.decorate, nil)
	rollout := testRollout(t, home, threadID, root)
	testRollout(t, home, blockedThread, root)
	picture := fixturePNG(t)
	userQuestion := "Can you check this screenshot?"
	history := time.Now().Add(-2 * time.Minute)
	writeRollout(t, rollout, history, "event_msg", map[string]any{"type": "item_completed", "item": map[string]any{
		"type": "UserMessage", "content": []map[string]string{
			{"type": "text", "text": "# Files mentioned by the user:\n\nsecret absolute path\n\n## My request:\n" + userQuestion},
			{"type": "image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(picture)},
		},
	}})

	id := protocol.SessionID(cfg.DeviceID, "manual", threadID)
	locked := protocol.SessionID(cfg.DeviceID, "manual", blockedThread)
	waitFor(t, ctx, func() bool {
		sessions := readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions")
		return len(sessions) == 2 && sessions[0].CanReply != sessions[1].CanReply &&
			((sessions[0].ID == id && sessions[0].CanReply) || (sessions[1].ID == id && sessions[1].CanReply))
	})
	testRollout(t, home, "new-thread", root)
	waitFor(t, ctx, func() bool {
		for _, session := range readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions") {
			if session.Reference == "new-thread" {
				return session.CanReply
			}
		}
		return false
	})
	var cookie *http.Cookie
	request := func(method, path string, data []byte, status int) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, h.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", h.URL)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != status {
			t.Fatalf("%s %s returned %d, expected %d: %s", method, path, res.StatusCode, status, body)
		}
		if values := res.Cookies(); cookie == nil && len(values) > 0 {
			cookie = values[0]
		}
		return res.Header, body
	}
	post := func(path string, body any, status int) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request(http.MethodPost, path, data, status)
	}
	post("/v1/app/login", map[string]string{"token": admin}, 201)
	post("/v1/app/sessions/"+locked+"/replies", map[string]string{"id": "blocked", "text": "canary"}, 403)
	sessionPath := "/v1/app/sessions/" + id
	path := sessionPath + "/replies"
	var observed protocol.Attachment
	waitFor(t, ctx, func() bool {
		for _, e := range readJSON[[]protocol.Event](t, h, admin, "/v1/admin/sessions/"+id+"/events") {
			if e.Kind == "user_message" && e.Text == userQuestion && len(e.Attachments) == 1 {
				observed = e.Attachments[0]
				return true
			}
		}
		return false
	})
	headers, body := request(http.MethodGet, sessionPath+"/attachments/"+observed.ID, nil, 200)
	if !bytes.Equal(body, picture) || headers.Get("Content-Type") != "image/png" || !strings.HasPrefix(headers.Get("Content-Disposition"), "inline") {
		t.Fatal("historical user image did not survive observation")
	}
	request(http.MethodGet, "/v1/app/sessions/"+locked+"/attachments/"+observed.ID, nil, 404)
	waitFor(t, ctx, func() bool {
		_, data := request(http.MethodGet, sessionPath+"/models", nil, 200)
		var models []protocol.CodexModel
		return json.Unmarshal(data, &models) == nil && len(models) == 2 && models[0].ID == fixtureModel &&
			models[0].DefaultReasoningEffort == "medium" && slices.Equal(models[0].ReasoningEfforts, []string{"medium", "high", "xhigh"})
	})

	upload := func(name string, body []byte) protocol.Attachment {
		t.Helper()
		_, data := request(http.MethodPost, sessionPath+"/attachments?name="+name, body, 201)
		var a protocol.Attachment
		if err := json.Unmarshal(data, &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	imageFile := upload("reply.png", picture)
	document := []byte("<html>Accept document bytes, download as attachment.</html>")
	documentFile := upload("notes.html", document)
	headers, body = request(http.MethodGet, sessionPath+"/attachments/"+documentFile.ID, nil, 200)
	if !bytes.Equal(body, document) || headers.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(headers.Get("Content-Disposition"), "attachment") {
		t.Fatal("document was not served as an opaque download")
	}

	replyBody := map[string]any{"id": "reply-media", "text": "Review the image and file.", "model": fixtureModel,
		"reasoningEffort": "ultra", "attachments": []string{imageFile.ID, documentFile.ID}}
	post(path, replyBody, 409)
	replyBody["reasoningEffort"] = "high"
	post(path, replyBody, 202)
	post(path, replyBody, 202)
	replyBody["reasoningEffort"] = "xhigh"
	post(path, replyBody, 409)
	select {
	case got := <-received:
		if got.Method != "turn/start" || got.Params.ThreadID != threadID || got.Params.Model != fixtureModel || got.Params.Effort != "high" ||
			got.Params.ClientUserMessageID != protocol.CodexReplyMessagePrefix+"reply-media" || len(got.Params.Input) != 2 {
			t.Fatalf("rich input did not reach the original thread: %+v", got)
		}
		text, image := got.Params.Input[0], got.Params.Input[1]
		data, err := os.ReadFile(image.Path)
		if image.Type != "localImage" || err != nil || !bytes.Equal(data, picture) {
			t.Fatalf("staged Codex image did not match: %v", err)
		}
		localDoc := filepath.Join(filepath.Dir(image.Path), documentFile.ID+"-"+documentFile.Name)
		gotDoc, err := os.ReadFile(localDoc)
		if err != nil || !bytes.Equal(gotDoc, document) || !strings.Contains(text.Text, localDoc) {
			t.Fatalf("staged Codex file did not match: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	writeRollout(t, rollout, time.Now(), "event_msg", map[string]any{"type": "item_completed", "item": map[string]any{
		"type": "UserMessage", "client_id": protocol.CodexReplyMessagePrefix + "reply-media",
		"content": []map[string]string{{"type": "text", "text": "echo which should be suppressed"}},
	}})
	waitTimeline(t, ctx, h, admin, id, "Codex 已接收")
	writeRollout(t, rollout, time.Now(), "response_item", assistantMessage("after the echo"))
	waitTimeline(t, ctx, h, admin, id, "after the echo")
	for _, e := range readJSON[[]protocol.Event](t, h, admin, "/v1/admin/sessions/"+id+"/events") {
		if e.Text == "echo which should be suppressed" {
			t.Fatal("remote reply appeared again as a Desktop message")
		}
	}
	send := func(key, text, method, expectedTurn string) {
		t.Helper()
		body := map[string]string{"id": key, "text": text}
		post(path, body, 202)
		post(path, body, 202)
		select {
		case got := <-received:
			if got.Method != method || got.Params.ThreadID != threadID || got.Params.ExpectedTurnID != expectedTurn ||
				len(got.Params.Input) != 1 || got.Params.Input[0].Text != text {
				t.Fatalf("input did not reach the original thread: %+v", got)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		waitFor(t, ctx, func() bool {
			events := readJSON[[]protocol.Event](t, h, admin, "/v1/admin/sessions/"+id+"/events")
			for _, e := range events {
				if e.Kind == "reply_result" && e.ControlID == key && e.Success {
					return true
				}
			}
			return false
		})
	}
	network.setOffline(true)
	waitDevice(t, ctx, h, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && !d.Online })
	post(path, map[string]any{"id": "offline-cancel", "text": "Do not deliver", "durable": true}, 202)
	request(http.MethodDelete, path+"/offline-cancel", nil, 200)
	pending := map[string]any{"id": "offline-reconnect", "text": "Continue the original thread after reconnect.", "durable": true}
	post(path, pending, 202)
	post(path, pending, 202)
	_, queued := request(http.MethodGet, path+"/offline-reconnect", nil, 200)
	if !bytes.Contains(queued, []byte(`"state":"queued"`)) {
		t.Fatalf("offline reply was not queued: %s", queued)
	}
	network.setOffline(false)
	select {
	case got := <-received:
		if got.Method != "turn/start" || got.Params.ThreadID != threadID ||
			got.Params.ClientUserMessageID != protocol.CodexReplyMessagePrefix+"offline-reconnect" ||
			len(got.Params.Input) != 1 || got.Params.Input[0].Text != pending["text"] {
			t.Fatalf("wrong reply after reconnect: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor(t, ctx, func() bool {
		_, received := request(http.MethodGet, path+"/offline-reconnect", nil, 200)
		return bytes.Contains(received, []byte(`"state":"accepted"`))
	})
	select {
	case rpc := <-received:
		t.Fatalf("unexpected duplicate or cancelled reply: %+v", rpc)
	default:
	}

	active.Store(true)
	writeRollout(t, rollout, time.Now(), "event_msg", map[string]string{"type": "task_started", "turn_id": "active-turn"})
	waitFor(t, ctx, func() bool {
		for _, session := range readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions") {
			if session.ID == id && session.ActiveTurnID == "active-turn" {
				return true
			}
		}
		return false
	})
	send("reply-active", "Add this while the original turn runs.", "turn/steer", "active-turn")
	actions := sessionPath + "/actions"
	post(actions, map[string]string{"id": "stale-stop", "kind": "stop", "turnId": "previous-turn"}, 409)
	post("/v1/app/sessions/"+locked+"/actions", map[string]string{"id": "blocked-stop", "kind": "stop", "turnId": "active-turn"}, 403)
	post(actions, map[string]string{"id": "exact-stop", "kind": "stop", "turnId": "active-turn"}, 202)
	post(actions, map[string]string{"id": "exact-stop", "kind": "stop", "turnId": "active-turn"}, 202)
	select {
	case got := <-received:
		if got.Method != "turn/interrupt" || got.Params.ThreadID != threadID || got.Params.TurnID != "active-turn" {
			t.Fatalf("stop did not target the original active turn: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitTimeline(t, ctx, h, admin, id, "已请求停止当前回合")
	post(path, map[string]any{"id": "late-steer", "text": "Must not start a new turn.", "steerOnly": true, "expectedTurnId": "active-turn"}, 202)
	waitTimeline(t, ctx, h, admin, id, "插话对应的回合已结束，可确认后作为下一轮回复发送")
	select {
	case got := <-received:
		t.Fatalf("unexpected additional desktop request: %+v", got)
	default:
	}
	if tasks := readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions"); len(tasks) != 3 {
		t.Fatal("a reply created a separate session")
	}
}

func TestCodexReplyWaitsForWriterAcrossReconnect(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires the isolated Codex Unix socket fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	const thread = "occupied-thread"
	const replyID = "queued-reply"
	var root string
	var busy atomic.Bool
	busy.Store(true)
	home, _, native := desktopFixture(t, ctx, thread, &root, nil, &busy)
	var network workerNetwork
	h, admin, cfg, _ := startConfiguredWorker(t, ctx, "", func(c *Config) {
		root = c.Projects[0].Root
		c.Projects[0].IncludeExisting = true
		c.CodexHome = home
		c.ObserveSince = time.Now().Add(-time.Minute).UnixMilli()
	}, network.decorate, nil)
	testRollout(t, home, thread, root)
	session := protocol.SessionID(cfg.DeviceID, "manual", thread)
	waitFor(t, ctx, func() bool {
		for _, row := range readJSON[[]protocol.Session](t, h, admin, "/v1/admin/sessions") {
			if row.ID == session && row.CanReply {
				return true
			}
		}
		return false
	})
	var cookie *http.Cookie
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, h.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", h.URL)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s: HTTP %d %s: %v", path, res.StatusCode, data, err)
		}
		if cookie == nil {
			cookie = res.Cookies()[0]
		}
		return data
	}
	request("POST", "/v1/app/login", `{"token":"`+admin+`"}`, 201)
	path := "/v1/app/sessions/" + session + "/replies"
	request("POST", path, `{"id":"`+replyID+`","text":"Continue once","durable":true}`, 202)
	status := func() protocol.SessionReplyStatus {
		var reply protocol.SessionReplyStatus
		if err := json.Unmarshal(request("GET", path+"/"+replyID, "", 200), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	waitFor(t, ctx, func() bool { return status().State == protocol.ReplyWaitingTerminal })
	network.setOffline(true)
	busy.Store(false)
	if queued := status(); queued.Detail != protocol.ReplyWaitingCodexDetail || queued.AgentReceivedAt != 0 || queued.CanHandoff {
		t.Fatalf("unexpected waiting reply after disconnect: %+v", queued)
	}
	network.setOffline(false)
	select {
	case reply := <-native:
		if reply.Method != "turn/start" || reply.Params.ClientUserMessageID != protocol.CodexReplyMessagePrefix+replyID || reply.Params.ThreadID != thread {
			t.Fatalf("reply did not resume once with its original ID and thread: %+v", reply)
		}
	case <-ctx.Done():
		t.Fatal("reply did not resume after the writer was released")
	}
	waitFor(t, ctx, func() bool { return status().State == "accepted" })
	select {
	case extra := <-native:
		t.Fatalf("reply was submitted again: %+v", extra)
	case <-time.After(500 * time.Millisecond):
	}
}

func TestDesktopApprovalAppearsAndClearsWithoutHook(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires the macOS Worker and its local Unix App Server transport")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
	defer cancel()
	const threadID = "desktop-approval-thread"
	var root string
	var waiting atomic.Bool
	home, _, _ := desktopFixture(t, ctx, threadID, &root, &waiting, nil)
	server, admin, cfg, _ := startConfiguredWorker(t, ctx, "", func(cfg *Config) {
		root = cfg.Projects[0].Root
		cfg.CodexHome = home
		cfg.ObserveSince = time.Now().UnixMilli()
	}, nil, nil)

	readApprovals := func() []protocol.Approval {
		return readJSON[[]protocol.Approval](t, server, admin, "/v1/admin/approvals")
	}
	waiting.Store(true)
	var items []protocol.Approval
	waitFor(t, ctx, func() bool {
		items = readApprovals()
		return len(items) == 1
	})
	id := protocol.SessionID(cfg.DeviceID, "manual", threadID)
	if items[0].SessionID != id || items[0].Source != "manual" || items[0].RemoteDecision ||
		items[0].CanApprove || !items[0].LiveStatus {
		t.Fatalf("unexpected approval: %+v", items[0])
	}
	waiting.Store(false)
	waitFor(t, ctx, func() bool { return len(readApprovals()) == 0 })
	events := readJSON[[]protocol.Event](t, server, admin, "/v1/admin/sessions/"+id+"/events")
	if len(events) != 2 || events[0].Kind != "approval" || events[1].Kind != "local_approval_resolved" ||
		events[0].ApprovalID != events[1].ApprovalID {
		t.Fatalf("unexpected timeline: %+v", events)
	}
}
