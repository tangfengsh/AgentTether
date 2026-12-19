package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestStandbyLivePages(t *testing.T) {
	s, primary := newReplicaPair(t)
	if primary.standbyReads() {
		t.Fatal("primary should not double slow reads")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	origin := s.cluster.options.OfficeWeb
	s.assets = http.NotFoundHandler()
	handler, err := s.EnableMobileWeb(origin)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	device := protocol.Token()
	id := protocol.SessionID(device, "manual", "first")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'one','windows',X'00')", device)
	exec("INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,'first','project','idle',1)", id, device)
	add := func(event string) {
		exec("INSERT INTO observed_events(session_id,body) VALUES(?,?)", id, `{"kind":"output","text":"`+event+`","createdAt":2}`)
	}
	add("hello")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	session, token, err := createAppSession(ctx, tx, mobileWebClient, true, http.Header{})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	ticket, _, err := s.createAppGrant(ctx, session.ID, mobileLiveGrant, liveTTL)
	if err != nil {
		t.Fatal(err)
	}
	header := http.Header{"Origin": []string{origin}, "Cookie": []string{appCookie + "=" + token}}
	conn, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https")+"/v1/app/live", &websocket.DialOptions{HTTPClient: server.Client(), HTTPHeader: header, CompressionMode: websocket.CompressionNoContextTakeover})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	send := func(v any) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, v); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{"ticket": ticket, "app": true})
	var ready struct {
		Type      string
		PageReads bool
	}
	if err := wsjson.Read(ctx, conn, &ready); err != nil || ready.Type != "ready" || !ready.PageReads {
		t.Fatalf("ready=%v err=%v", ready, err)
	}
	send(liveSubscription{SessionID: id, Subscription: 7, After: 1})
	for i, q := range []struct{ kind, path, scope, session string }{
		{"recent", "/sessions?space=default&limit=11&excludeManaged=1", "default", ""},
		{"summary", "/sessions/" + id, "", id},
		{"timeline", "/sessions/" + id + "/timeline", "", id},
		{"acceptances", "/workflow-acceptances?space=default", "default", ""},
	} {
		req := httptest.NewRequest("GET", origin+"/v1/app"+q.path, nil)
		req.Header = header.Clone()
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != 200 {
			t.Fatalf("HTTP %s status=%d", q.kind, out.Code)
		}
		page := livePageRequest{ID: int64(i + 1), Kind: q.kind, Space: q.scope, Session: q.session}
		send(liveSubscription{Page: &page})
		var v livePageResponse
		if err := wsjson.Read(ctx, conn, &v); err != nil {
			t.Fatal(err)
		}
		if v.Type != "page" || v.Kind != q.kind || v.ID != page.ID || !bytes.Equal(v.Data, bytes.TrimSpace(out.Body.Bytes())) {
			t.Errorf("%s live response %s differs from HTTP %s", q.kind, v.Data, out.Body.Bytes())
		}
	}
	add("after")
	var events struct {
		Type         string
		Subscription int64
		Events       []protocol.Event
	}
	if err := wsjson.Read(ctx, conn, &events); err != nil || events.Type != "events" || events.Subscription != 7 || len(events.Events) != 1 || events.Events[0].Text != "after" {
		t.Fatalf("subscription changed %+v err=%v", events, err)
	}
	exec("UPDATE app_sessions SET expires_at=1 WHERE id=?", session.ID)
	send(liveSubscription{Page: &livePageRequest{ID: 5, Kind: "timeline", Session: id}})
	read, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop()
	var frame json.RawMessage
	if err := wsjson.Read(read, conn, &frame); err == nil {
		t.Fatalf("unexpected data after session expired: %s", frame)
	}
}

func TestLivePageScope(t *testing.T) {
	for _, p := range []livePageRequest{{Kind: "recent"}, {ID: 1, Kind: "recent", Space: "../../users"}, {ID: 1, Kind: "recent", Session: "t-1"}, {ID: 1, Kind: "GET /v1/app/me"}, {ID: 1, Kind: "summary", Session: "invalid"}, {ID: 1, Kind: "timeline", Session: "t-ok", Space: "default"}, {ID: 1, Kind: "send"}} {
		if p.valid() {
			t.Errorf("invalid request accepted: %v", p)
		}
	}
	q := &pageReader{last: map[string]time.Time{}, requests: make(chan livePageRequest, 4)}
	q.offer(livePageRequest{ID: 1, Kind: "recent"})
	q.offer(livePageRequest{ID: 2, Kind: "recent"})
	if len(q.requests) != 1 {
		t.Fatal("repeated page read was not bounded")
	}
}
