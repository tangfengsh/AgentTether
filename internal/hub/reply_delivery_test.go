package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestDurableSessionReplyRedeliveryAndStatus(t *testing.T) {
	ctx := context.Background()
	const origin = "https://hub.example.com"
	admin := protocol.Token()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	_, err = h.db.Exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES('worker','Worker','windows',X'00',?)`,
		`[{"id":"work","name":"Work","codexReplies":true}]`)
	if err != nil {
		t.Fatal(err)
	}
	transaction := func(run func(*sql.Tx) error) {
		t.Helper()
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := run(tx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	workerEvent := func(id, kind, reply, turn string, success bool) {
		t.Helper()
		transaction(func(tx *sql.Tx) error {
			return acceptWorkerEvent(ctx, tx, "worker", protocol.Event{ID: id, NativeSessionID: "thread", ProjectID: "work",
				Kind: kind, ControlID: reply, TurnID: turn, Success: success, CreatedAt: time.Now().UnixMilli()})
		})
	}
	workerEvent("started", "session_started", "", "", true)
	session := protocol.SessionID("worker", "manual", "thread")
	handler := h.Handler()
	call := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res
	}
	login := func() *http.Cookie {
		return call("POST", "/v1/app/login", `{"token":"`+admin+`"}`, nil, 201).Result().Cookies()[0]
	}
	owner, other := login(), login()
	path := "/v1/app/sessions/" + session + "/replies"
	body := `{"id":"same-id","text":"Continue the original session","durable":true}`
	call("POST", path, body, owner, 202)
	call("POST", path, body, owner, 202)
	call("POST", path, `{"id":"same-id","text":"Changed message","durable":true}`, owner, 409)
	call("POST", path, body, other, 409)
	call("GET", path+"/same-id", "", other, 404)
	call("GET", path+"/same-id", "", nil, 401)

	statusFor := func(id, want string, after int64) protocol.SessionReplyStatus {
		t.Helper()
		var value protocol.SessionReplyStatus
		res := call("GET", path+"/"+id, "", owner, 200)
		if err := json.Unmarshal(res.Body.Bytes(), &value); err != nil || value.State != want || value.Revision <= after {
			t.Fatalf("wanted %s after revision %d, got %+v: %v", want, after, value, err)
		}
		return value
	}
	status := func(want string, after int64) protocol.SessionReplyStatus {
		t.Helper()
		return statusFor("same-id", want, after)
	}
	codexReady := false
	take := func(inbox bool) (reply *protocol.SessionReply) {
		t.Helper()
		transaction(func(tx *sql.Tx) error {
			var err error
			reply, err = takeSessionReply(ctx, tx, "worker", inbox, codexReady)
			return err
		})
		return reply
	}
	queued := status("queued", -1)
	if take(true) != nil {
		t.Fatal("Codex should not receive replies before the local App Server is ready")
	}
	codexReady = true
	if take(false) != nil {
		t.Fatal("an older Worker should leave this message queued")
	}
	first := take(true)
	if first == nil || first.ID != "same-id" || !first.Inbox || !first.StartOnly || take(true) != nil {
		t.Fatalf("invalid initial offer or overlapping offer: %+v", first)
	}
	sending := status("sending", queued.Revision)
	// Lose the complete delivery response. An expired lease reoffers the same ID.
	if _, err := h.db.Exec("UPDATE session_reply_progress SET lease_until=? WHERE reply_id='same-id'", time.Now().Add(-time.Second).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	again := take(true)
	if again == nil || again.ID != first.ID || again.Text != first.Text {
		t.Fatalf("reply was not reoffered verbatim: %+v", again)
	}
	reoffered := status("sending", sending.Revision)
	workerEvent("receipt-id", "reply_received", first.ID, "", true)
	workerEvent("receipt-id", "reply_received", first.ID, "", true)
	received := status("received", reoffered.Revision)
	if received.WorkerReceivedAt == 0 || take(true) != nil {
		t.Fatalf("recorded receipt still eligible for delivery: %+v", received)
	}

	// The transcript may already contain the completed turn by the time the
	// Worker manages to report native acceptance after reconnect.
	workerEvent("unknown-id", "reply_unknown", first.ID, "", false)
	unknown := status("unknown", received.Revision)
	workerEvent("turn-completed-id", "turn_completed", "", "native-turn", true)
	workerEvent("echo-id", "user_message", first.ID, "native-turn", true)
	finished := status("completed", unknown.Revision)
	if finished.WorkerReceivedAt == 0 || finished.AgentReceivedAt == 0 || finished.FinishedAt == 0 {
		t.Fatalf("missing delivery timestamps: %+v", finished)
	}
	call("POST", path, body, owner, 202)
	var userMessages int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM observed_events WHERE session_id=? AND
		json_extract(body,'$.controlId')=? AND json_extract(body,'$.kind') IN ('user_reply','user_message')`, session, first.ID).
		Scan(&userMessages); err != nil || userMessages != 1 {
		t.Fatalf("got %d copies of the original message: %v", userMessages, err)
	}

	const writerReply = "waiting-writer"
	const writerBody = `{"id":"waiting-writer","text":"Continue after the writer is free","durable":true}`
	call("POST", path, writerBody, owner, 202)
	started := take(true)
	if started == nil || started.ID != writerReply {
		t.Fatalf("reply for the occupied Codex thread was not offered: %+v", started)
	}
	workerEvent("writer-first-receipt", "reply_received", writerReply, "", false)
	firstReceipt := statusFor(writerReply, "received", -1)
	busy := protocol.Event{ID: "writer-busy", NativeSessionID: "thread", ProjectID: "work", Agent: protocol.AgentCodex,
		Kind: "reply_result", ControlID: writerReply, ReplyState: protocol.ReplyWaitingTerminal, CreatedAt: firstReceipt.WorkerReceivedAt,
		Text: protocol.ReplyWaitingCodexOwner}
	transaction(func(tx *sql.Tx) error { return acceptWorkerEventMode(ctx, tx, "worker", busy, true) })
	waiting := statusFor(writerReply, protocol.ReplyWaitingTerminal, firstReceipt.Revision)
	if waiting.Detail != protocol.ReplyWaitingCodexOwner || waiting.CanHandoff || waiting.AgentReceivedAt != 0 || take(true) != nil {
		t.Fatalf("occupied thread must stay queued with its existing ID until it can retry: %+v", waiting)
	}
	call("POST", path, writerBody, owner, 202)
	if _, err := h.db.Exec("UPDATE session_reply_progress SET lease_until=0 WHERE reply_id=?", writerReply); err != nil {
		t.Fatal(err)
	}
	resumed := take(true)
	if resumed == nil || resumed.ID != writerReply || resumed.Text != started.Text || !resumed.StartOnly {
		t.Fatalf("the waiting reply was not offered verbatim: %+v", resumed)
	}
	secondReceipt := busy
	secondReceipt.ID, secondReceipt.Kind, secondReceipt.ReplyState = "writer-retry-receipt", "reply_received", ""
	secondReceipt.CreatedAt++
	transaction(func(tx *sql.Tx) error { return acceptWorkerEventMode(ctx, tx, "worker", secondReceipt, true) })
	transaction(func(tx *sql.Tx) error { return acceptWorkerEventMode(ctx, tx, "worker", busy, true) })
	call("DELETE", path+"/"+writerReply, "", owner, 409)
	workerEvent("writer-accepted", "reply_result", writerReply, "writer-turn", true)
	if accepted := statusFor(writerReply, "accepted", waiting.Revision); accepted.AgentReceivedAt == 0 || take(true) != nil {
		t.Fatalf("accepted reply became eligible for replay: %+v", accepted)
	}

	call("POST", path, `{"id":"waiting-upgrade","text":"Recover me","durable":true}`, owner, 202)
	if _, err := h.db.Exec("INSERT INTO device_reply_inbox(device_id,supported) VALUES('worker',0)"); err != nil {
		t.Fatal(err)
	}
	if take(false) != nil {
		t.Fatal("an incompatible Worker must not receive a durable message")
	}
	expired := call("GET", path+"/waiting-upgrade", "", owner, 200)
	if !strings.Contains(expired.Body.String(), `"state":"expired"`) {
		t.Fatalf("expected an undelivered message, got %s", expired.Body.String())
	}
	blocked := call("POST", path, `{"id":"unsupported","text":"Should not queue","durable":true}`, owner, 409)
	if !strings.Contains(blocked.Body.String(), "Worker 需要更新") {
		t.Fatalf("expected upgrade guidance, got %s", blocked.Body.String())
	}

	if _, err := h.db.Exec("UPDATE device_reply_inbox SET supported=1 WHERE device_id='worker'"); err != nil {
		t.Fatal(err)
	}
	queuedAt := time.Now()
	queuedResponse := call("POST", path, `{"id":"cancel-me","text":"Waiting to send","durable":true}`, owner, 202)
	var saved protocol.SessionReplyStatus
	if err := json.Unmarshal(queuedResponse.Body.Bytes(), &saved); err != nil ||
		saved.ExpiresAt < queuedAt.Add(24*time.Hour).UnixMilli() ||
		saved.ExpiresAt > time.Now().Add(24*time.Hour).UnixMilli() {
		t.Fatalf("expected a 24-hour queue, got %+v: %v", saved, err)
	}
	call("DELETE", path+"/cancel-me", "", other, 404)
	for range 2 {
		canceled := call("DELETE", path+"/cancel-me", "", owner, 200)
		if !strings.Contains(canceled.Body.String(), `"state":"cancelled"`) {
			t.Fatalf("expected a cancelled message, got %s", canceled.Body.String())
		}
	}
	if take(true) != nil {
		t.Fatal("cancelled message was deliverable")
	}
	call("POST", path, `{"id":"reconnect-me","text":"Wait for the original chat","durable":true}`, owner, 202)
	workerEvent("busy-turn", "running", "", "another-turn", true)
	if take(true) != nil {
		t.Fatal("an ordinary message was offered while another turn was active")
	}
	workerEvent("done-turn", "turn_completed", "", "another-turn", true)
	if next := take(true); next == nil || next.ID != "reconnect-me" || !next.StartOnly {
		t.Fatalf("the original queued message was not offered when the session became idle: %+v", next)
	}
	call("DELETE", path+"/reconnect-me", "", owner, 409)
	workerEvent("reconnect-result", "reply_result", "reconnect-me", "new-turn", true)

	// Legacy one-way sends may have already reached the native agent.
	call("POST", path, `{"id":"legacy-id","text":"Legacy reply"}`, owner, 202)
	if legacy := take(false); legacy == nil || legacy.ID != "legacy-id" || legacy.Inbox || take(true) != nil {
		t.Fatalf("an in-flight legacy reply became eligible for replay: %+v", legacy)
	}
}
