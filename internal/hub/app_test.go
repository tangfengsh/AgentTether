package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestAppPairScopesAndLiveTickets(t *testing.T) {
	server := httptest.NewUnstartedServer(nil)
	origin := "https://" + server.Listener.Addr().String()
	admin := protocol.Token()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	server.Config.Handler = h.Handler()
	server.StartTLS()
	defer server.Close()
	routes := h.Handler()
	call := func(method, path, requestOrigin, token string, cookie *http.Cookie, body string, expect int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/131.0 Safari/537.36 Edg/131.0")
		if requestOrigin != "" {
			req.Header.Set("Origin", requestOrigin)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		routes.ServeHTTP(res, req)
		if res.Code != expect {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, expect, res.Body.String())
		}
		return res
	}
	login := fmt.Sprintf(`{"token":%q}`, admin)
	call("POST", "/v1/app/login", "https://foreign.example", "", nil, login, 403)
	response := call("POST", "/v1/app/login", origin, "", nil, login, 201)
	cookies := response.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("login did not set a protected browser cookie")
	}
	cookie := cookies[0]
	link := "/v1/app/link-codes"
	call("POST", link, "https://foreign.example", "", cookie, "", 403)
	call("POST", link, "", "", cookie, "", 403)
	webCode := call("POST", link, origin, "", cookie, "", 201)
	var grant struct {
		Code   string
		Origin string
	}
	if err := json.Unmarshal(webCode.Body.Bytes(), &grant); err != nil || grant.Origin != origin || !validSecret(grant.Code) {
		t.Fatal("invalid phone grant")
	}
	body := fmt.Sprintf(`{"code":%q,"client":"ios"}`, grant.Code)
	result := call("POST", "/v1/app/pair", "", "", nil, body, 201)
	var issued struct{ Token string }
	if err := json.Unmarshal(result.Body.Bytes(), &issued); err != nil || !validSecret(issued.Token) {
		t.Fatal("invalid issued App token")
	}
	call("POST", "/v1/app/pair", "", "", nil, body, 401)
	call("GET", "/v1/app/devices", "", issued.Token, nil, "", 200)
	call("GET", "/v1/admin/devices", "", issued.Token, nil, "", 401)
	call("GET", "/v1/app/devices", "", admin, nil, "", 401)
	call("POST", link, "", issued.Token, nil, "", 403)

	const logins = "/v1/app/login-sessions"
	const own = "/v1/app/login-session"
	call("GET", logins, "", "", nil, "", 401)
	call("GET", logins, "", issued.Token, nil, "", 200)
	call("GET", logins, "https://foreign.example", "", cookie, "", 403)
	var entries []struct {
		ID, Client, Label string
		Current           bool
		CreatedAt         int64
	}
	if err := json.Unmarshal(call("GET", logins, "", "", cookie, "", 200).Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || !entries[0].Current || entries[0].Client != "web" || entries[0].Label != "Edge · Windows" || entries[0].CreatedAt == 0 ||
		entries[1].Current || entries[1].Client != "ios" || entries[1].Label != "" || entries[1].CreatedAt == 0 {
		t.Fatalf("unexpected login sessions: %+v", entries)
	}
	call("DELETE", logins+"/"+entries[0].ID, origin, "", cookie, "", 409)
	call("GET", own, "", "", nil, "", 401)
	call("POST", own+"/name", "https://foreign.example", "", cookie, `{"name":"bad origin"}`, 403)
	call("POST", own+"/name", "", issued.Token, nil, `{"name":"两\n行"}`, 400)
	call("POST", own+"/name", "", issued.Token, nil, fmt.Sprintf(`{"name":%q}`, strings.Repeat("字", 41)), 400)
	call("POST", own+"/name", "", issued.Token, nil, fmt.Sprintf(`{"id":%q,"name":"另一台"}`, entries[0].ID), 400)
	call("POST", own+"/name", "", issued.Token, nil, `{"name":"  我的手机  "}`, 204)
	var named loginSession
	if err := json.Unmarshal(call("GET", own, "", issued.Token, nil, "", 200).Body.Bytes(), &named); err != nil ||
		named.ID != entries[1].ID || !named.Current || named.Name != "我的手机" || named.LastActiveAt == 0 {
		t.Fatalf("unexpected current phone login: %+v, %v", named, err)
	}
	call("POST", own+"/name", "", issued.Token, nil, `{"name":"  "}`, 204)
	var cleared string
	if err := h.db.QueryRow("SELECT COALESCE((SELECT name FROM app_session_names WHERE session_id=?),'')", named.ID).Scan(&cleared); err != nil || cleared != "" {
		t.Fatalf("name was not cleared: %q, %v", cleared, err)
	}
	call("POST", own+"/name", "", issued.Token, nil, `{"name":"我的手机"}`, 204)

	// The live connection consumes only its 20-second scoped ticket.
	ticketResponse := call("POST", "/v1/app/live-ticket", "", issued.Token, nil, "", 201)
	var ticket struct{ Ticket string }
	if err := json.Unmarshal(ticketResponse.Body.Bytes(), &ticket); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dial := func() *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(origin, "https")+"/v1/app/live",
			&websocket.DialOptions{HTTPClient: server.Client()})
		if err != nil {
			t.Fatal(err)
		}
		if err := wsjson.Write(ctx, conn, map[string]any{"ticket": ticket.Ticket, "sessionId": "t-test", "after": 0}); err != nil {
			conn.CloseNow()
			t.Fatal(err)
		}
		return conn
	}
	conn := dial()
	defer conn.CloseNow()
	var frame map[string]any
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame["type"] != "ready" {
		t.Fatalf("live subscribe did not become ready: %v %v", frame, err)
	}
	reused := dial()
	defer reused.CloseNow()
	if err := wsjson.Read(ctx, reused, &frame); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected one-use live ticket enforcement, got %v", err)
	}
	phoneLogin := logins + "/" + entries[1].ID
	call("DELETE", phoneLogin, "", "", cookie, "", 403)
	call("DELETE", phoneLogin, origin, issued.Token, nil, "", 403)
	call("DELETE", phoneLogin, origin, "", cookie, "", 204)
	if err := wsjson.Read(ctx, conn, &frame); err == nil {
		t.Fatal("revoked live subscription remained open")
	}
	call("GET", "/v1/app/devices", "", issued.Token, nil, "", 401)
	call("GET", "/v1/app/devices", "", "", cookie, "", 200)
	call("DELETE", phoneLogin, origin, "", cookie, "", 404)
	var details int
	if err := h.db.QueryRow("SELECT COUNT(*) FROM app_session_details WHERE session_id=?", entries[1].ID).Scan(&details); err != nil || details != 0 {
		t.Fatalf("revoked login details remained: %d, %v", details, err)
	}
	if err := h.db.QueryRow("SELECT COUNT(*) FROM app_session_names WHERE session_id=?", entries[1].ID).Scan(&details); err != nil || details != 0 {
		t.Fatalf("revoked login name remained: %d, %v", details, err)
	}
}

func TestNotificationQueueDoesNotIncludeApprovalDetail(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.ConfigurePush(PushOptions{Expo: true}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := createAppSession(ctx, tx, "android", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(`INSERT INTO app_push_registrations(session_id,provider,address) VALUES (?, 'expo', 'ExpoPushToken[Fixture_XYZ]')`, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueuePush(ctx, tx, protocol.Event{Kind: "completed", CreatedAt: time.Now().UnixMilli(), Text: "private output"}, "t-verified"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	h.push.client.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var route pushRoute
		if err := json.Unmarshal(body["data"], &route); err != nil || route.SessionID != "t-verified" {
			t.Fatalf("invalid route: %v", body)
		}
		for _, v := range body {
			if bytes.Contains(v, []byte("private output")) {
				t.Fatal("push exposed private output")
			}
		}
		if r.URL.Host != "exp.host" {
			t.Fatalf("unexpected push host: %s", r.URL.Host)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"status":"ok","id":"fixture"}}`))}, nil
	})
	if found, err := h.deliverPush(ctx); err != nil || !found {
		t.Fatalf("unexpected queue delivery: %v %v", found, err)
	}
	if found, err := h.deliverPush(ctx); err != nil || found {
		t.Fatalf("notification was delivered again: %v %v", found, err)
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
