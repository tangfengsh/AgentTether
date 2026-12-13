package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestMobileWebIsolation(t *testing.T) {
	const privateOrigin = "https://hub.example.test"
	const mobileOrigin = "https://phone.example.test"
	const pairPath = "/v1/app/pair"
	const linkPath = "/v1/app/link-codes"
	admin := protocol.Token()
	dir := t.TempDir()
	h, err := New(filepath.Join(dir, "hub.db"), privateOrigin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("Web console"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.ServeWeb(assets); err != nil {
		t.Fatal(err)
	}
	if _, err := h.EnableMobileWeb(privateOrigin + ":8443"); err == nil {
		t.Fatal("same-host origins share a cookie")
	}
	mobile, err := h.EnableMobileWeb(mobileOrigin)
	if err != nil {
		t.Fatal(err)
	}
	private := h.Handler()

	call := func(handler http.Handler, method, path, origin, body string, cookie *http.Cookie, expect int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("User-Agent", "Mozilla/5.0 (Phone; OpenHarmony 6.0) Chrome/132.0.0.0 ArkWeb/6.0.0.0 HuaweiBrowser/16.0 Safari/537.36")
		req.Header.Set("Sec-CH-UA-Model", `"ALN-AL00"`)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != expect {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, expect, res.Body.String())
		}
		return res
	}
	cookieFrom := func(res *httptest.ResponseRecorder) *http.Cookie {
		t.Helper()
		cookies := res.Result().Cookies()
		if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly ||
			cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Domain != "" || cookies[0].MaxAge != browserCookieAge {
			t.Fatal("expected a protected host-only browser cookie")
		}
		return cookies[0]
	}
	grantFrom := func(res *httptest.ResponseRecorder, origin string) string {
		t.Helper()
		var grant struct{ Code, Origin string }
		if err := json.Unmarshal(res.Body.Bytes(), &grant); err != nil || grant.Origin != origin || !validSecret(grant.Code) {
			t.Fatal("unexpected grant response")
		}
		return grant.Code
	}
	pairBody := func(code, client string) string {
		return fmt.Sprintf(`{"code":%q,"client":%q}`, code, client)
	}

	loginBody := fmt.Sprintf(`{"token":%q}`, admin)
	owner := cookieFrom(call(private, "POST", "/v1/app/login", privateOrigin, loginBody, nil, 201))
	landing := call(mobile, "GET", "/", "", "", nil, 200)
	if !strings.Contains(landing.Header().Get("Content-Security-Policy"), "wss://phone.example.test") {
		t.Fatal("public page must permit the corresponding WSS origin")
	}
	for _, entry := range []*httptest.ResponseRecorder{landing, call(private, "GET", "/", "", "", nil, 200)} {
		if !strings.Contains(entry.Header().Get("Accept-CH"), "Sec-CH-UA-Model") {
			t.Fatal("both browser entrances must offer model detection")
		}
		if !strings.Contains(entry.Header().Get("Permissions-Policy"), "microphone=(self)") {
			t.Fatal("both browser entrances must be able to request microphone permission")
		}
	}
	probe := call(mobile, "GET", "/v1/app/me", "", "", nil, 401)
	if probe.Header().Get("X-AgentTether-Mobile-Web") != "1" {
		t.Fatal("public page needs to identify its QR-only sign-in mode")
	}
	call(mobile, "GET", "/v1/app/live", mobileOrigin, "", nil, 401)
	call(mobile, "GET", "/v1/app/devices", "", "", owner, 401)

	localCode := grantFrom(call(private, "POST", linkPath+"?target=lan-web", privateOrigin, "", owner, 201), privateOrigin)
	code := grantFrom(call(private, "POST", linkPath+"?target=mobile-web", privateOrigin, "", owner, 201), mobileOrigin)
	call(mobile, "POST", pairPath, mobileOrigin, pairBody(localCode, "web"), nil, 401)
	call(private, "POST", pairPath, privateOrigin, pairBody(code, "web"), nil, 401)
	call(mobile, "POST", pairPath, mobileOrigin, pairBody(code, "ios"), nil, 401)
	call(mobile, "POST", pairPath, privateOrigin, pairBody(code, "web"), nil, 403)
	phone := cookieFrom(call(mobile, "POST", pairPath, mobileOrigin, pairBody(code, "web"), owner, 201))
	registration, err := h.sessionByToken(context.Background(), phone.Value)
	if err != nil || registration.ExpiresAt != 0 {
		t.Fatal("the remembered browser has a fixed server expiration")
	}
	if _, err := h.db.Exec("UPDATE app_sessions SET expires_at=? WHERE id=?", time.Now().Add(time.Hour).UnixMilli(), registration.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("DELETE FROM app_session_details WHERE session_id=?", registration.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec("DELETE FROM app_session_browser_devices WHERE session_id=?", registration.ID); err != nil {
		t.Fatal(err)
	}
	logins := call(private, "GET", "/v1/app/login-sessions", privateOrigin, "", owner, 200)
	if !strings.Contains(logins.Body.String(), registration.ID) {
		t.Fatal("a legacy registration must remain visible before its next visit")
	}
	call(mobile, "GET", "/v1/app/devices", "", "", phone, 200)
	var createdAt, lastOpenedAt int64
	var label string
	if err := h.db.QueryRow("SELECT created_at,last_opened_at,label FROM app_session_details WHERE session_id=?", registration.ID).Scan(&createdAt, &lastOpenedAt, &label); err != nil ||
		createdAt != 0 || lastOpenedAt == 0 || label != "华为浏览器 · HarmonyOS" {
		t.Fatalf("normal activity should update legacy details without inventing a login time: %d %d %q %v", createdAt, lastOpenedAt, label, err)
	}
	renewed := cookieFrom(call(mobile, "GET", "/v1/app/me", "", "", phone, 200))
	if renewed.Value != phone.Value {
		t.Fatal("renewal changed the browser identity")
	}
	upgraded, err := h.sessionByToken(context.Background(), renewed.Value)
	if err != nil || upgraded.ID != registration.ID || upgraded.ExpiresAt != 0 || !h.appSessionAlive(context.Background(), upgraded.ID) {
		t.Fatal("a valid legacy browser was not migrated in place")
	}
	if _, err := h.db.Exec("UPDATE app_session_details SET last_opened_at=? WHERE session_id=?", time.Now().Add(-time.Minute).UnixMilli(), registration.ID); err != nil {
		t.Fatal(err)
	}
	var refreshed loginSession
	if err := json.Unmarshal(call(mobile, "GET", "/v1/app/login-session", "", "", phone, 200).Body.Bytes(), &refreshed); err != nil ||
		refreshed.ID != registration.ID || !refreshed.Current || refreshed.LastActiveAt < lastOpenedAt || refreshed.Device == nil ||
		refreshed.Device.Model != "ALN-AL00" || refreshed.Device.Browser != "华为浏览器" {
		t.Fatalf("the current login should report recent activity and browser details: %+v %v", refreshed, err)
	}
	t.Run("restore known mobile profile while activity writer is busy", func(t *testing.T) {
		tx, err := h.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		response := call(mobile, "GET", "/v1/app/me", "", "", phone, 200)
		if cookieFrom(response).Value != phone.Value {
			t.Fatal("restoring changed the browser identity")
		}
		if _, pending := h.activity.Load(registration.ID); !pending {
			t.Fatal("profile waited for the blocked activity write")
		}
	})
	call(private, "POST", "/v1/app/login", privateOrigin, loginBody, nil, 201)
	call(mobile, "POST", pairPath, mobileOrigin, pairBody(code, "web"), nil, 401)
	call(private, "GET", "/v1/app/me", "", "", owner, 200)
	call(private, "GET", "/v1/app/me", "", "", phone, 401)
	call(mobile, "GET", "/v1/app/devices", "", "", phone, 200)
	call(mobile, "GET", "/v1/app/live", "", "", phone, 403)
	call(mobile, "POST", "/v1/app/live-ticket", privateOrigin, "", phone, 403)
	call(mobile, "POST", "/v1/app/live-ticket", mobileOrigin, "", phone, 201)

	for _, path := range []string{"/v1/admin/devices", "/v1/admin/app-sessions", "/v1/workers/connect"} {
		call(mobile, "GET", path, mobileOrigin, "", phone, 404)
	}
	call(mobile, "GET", "/v1/app/login-sessions", mobileOrigin, "", nil, 401)
	call(mobile, "GET", "/v1/app/login-sessions", mobileOrigin, "", phone, 200)
	call(mobile, "DELETE", "/v1/app/login-sessions/"+registration.ID, mobileOrigin, "", phone, 403)
	for _, path := range []string{"/v1/app/login", linkPath, "/v1/app/worker-codes", "/v1/workers/enroll"} {
		call(mobile, "POST", path, mobileOrigin, "", phone, 405)
	}
	ping := call(mobile, "GET", "/v1/app/ping", "", "", nil, 200)
	if ping.Header().Get("Cache-Control") != "no-store" || !strings.Contains(ping.Body.String(), `"status":"ok"`) {
		t.Fatal("public ping is not a fresh Hub response")
	}
	latency := call(mobile, "GET", "/v1/app/latency", mobileOrigin, "", nil, http.StatusNoContent)
	if latency.Header().Get("Cache-Control") != "no-store" || latency.Body.Len() != 0 {
		t.Fatal("the latency probe should return a fresh empty response")
	}
	call(mobile, "GET", "/v1/app/latency", "https://unrelated.example.test", "", nil, http.StatusForbidden)
	webPrivate, webPublic, err := GenerateWebPushKeys()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigurePush(PushOptions{WebPublic: webPublic, WebPrivate: webPrivate, WebContact: "mailto:push@example.test"}); err != nil {
		t.Fatal(err)
	}
	profile := call(mobile, "GET", "/v1/app/me", "", "", phone, 200)
	if !strings.Contains(profile.Body.String(), `"pushProviders":["web"]`) {
		t.Fatal("the public phone profile did not advertise Web Push")
	}
	const notifications = "/v1/app/notifications"
	endpoint := "https://fcm.googleapis.com/fcm/send/mobile-fixture"
	body, err := json.Marshal(map[string]string{"provider": "web", "address": endpoint, "key": webPublic, "auth": protocol.Encode(make([]byte, 16))})
	if err != nil {
		t.Fatal(err)
	}
	call(mobile, "POST", notifications, mobileOrigin, string(body), nil, 401)
	call(mobile, "POST", notifications, privateOrigin, string(body), phone, 403)
	call(mobile, "POST", notifications, mobileOrigin, string(body), phone, 204)
	ctx := context.Background()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := enqueuePush(ctx, tx, protocol.Event{Kind: "completed", CreatedAt: time.Now().UnixMilli()}, "t-mobile-fixture"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	delivered := false
	h.push.client.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		delivered = r.URL.String() == endpoint
		return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if found, err := h.deliverPush(ctx); err != nil || !found || !delivered {
		t.Fatalf("persistent phone login did not receive the notification: found=%t sent=%t err=%v", found, delivered, err)
	}
	call(mobile, "DELETE", notifications+"/web", mobileOrigin, "", phone, 204)
	call(mobile, "POST", "/v1/app/logout", mobileOrigin, "", phone, 204)
	call(mobile, "GET", "/v1/app/devices", "", "", phone, 401)
	var devices int
	if err := h.db.QueryRow("SELECT COUNT(*) FROM app_session_browser_devices WHERE session_id=?", registration.ID).Scan(&devices); err != nil || devices != 0 {
		t.Fatalf("signed-out login device data remained: %d, %v", devices, err)
	}
}

func TestPhoneAppPairingFromLoopbackAdmin(t *testing.T) {
	const privateOrigin = "https://localhost:18443"
	const mobileOrigin = "https://phone.example.test:9001"
	const link = "/v1/app/link-codes"
	const pair = "/v1/app/pair"
	admin := protocol.Token()
	dir := t.TempDir()
	h, err := New(filepath.Join(dir, "hub.db"), privateOrigin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("phone"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.ServeWeb(assets); err != nil {
		t.Fatal(err)
	}
	request := func(handler http.Handler, method, path, origin, bearer string, cookie *http.Cookie, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(string(data)))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s returned %d instead of %d", method, path, res.Code, status)
		}
		return res
	}
	private := h.Handler()
	login := request(private, "POST", "/v1/app/login", privateOrigin, "", nil, map[string]string{"token": admin}, 201)
	owner := login.Result().Cookies()[0]
	request(private, "POST", link+"?target=mobile-app", privateOrigin, "", owner, nil, 400)
	request(private, "POST", link+"?target=lan-web", privateOrigin, "", owner, nil, 400)
	public, err := h.EnableMobileWeb(mobileOrigin)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(public)
	defer server.Close()
	read := func(res *httptest.ResponseRecorder, out any) {
		t.Helper()
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var profile struct{ LANPhoneOrigin, MobileWebOrigin string }
	read(request(private, "GET", "/v1/app/me", privateOrigin, "", owner, nil, 200), &profile)
	if profile.LANPhoneOrigin != "" || profile.MobileWebOrigin != mobileOrigin {
		t.Fatal("phone profile advertised an unreachable management address")
	}
	newCode := func() string {
		t.Helper()
		var grant struct{ Code, Origin string }
		read(request(private, "POST", link+"?target=mobile-app", privateOrigin, "", owner, nil, 201), &grant)
		if grant.Origin != mobileOrigin || !validSecret(grant.Code) {
			t.Fatal("App QR did not use the configured public origin")
		}
		return grant.Code
	}
	for _, client := range []string{"android", "ios", "web"} {
		body := map[string]string{"code": newCode(), "client": client}
		if client == "web" {
			// HarmonyOS redeems its App QR in the public WebView.
			browser := request(public, "POST", pair, mobileOrigin, "", nil, body, 201).Result().Cookies()[0]
			request(public, "GET", "/v1/app/devices", "", "", browser, nil, 200)
			request(public, "POST", pair, mobileOrigin, "", nil, body, 401)
			continue
		}
		request(private, "POST", pair, "", "", nil, body, 401)
		request(public, "POST", pair, privateOrigin, "", nil, body, 403)
		var issued struct{ Token, Client string }
		read(request(public, "POST", pair, "", "", nil, body, 201), &issued)
		if issued.Client != client || !validSecret(issued.Token) {
			t.Fatalf("%s did not receive a native session", client)
		}
		request(public, "POST", pair, "", "", nil, body, 401)
		request(public, "GET", "/v1/app/me", "", issued.Token, nil, nil, 200)
		request(public, "GET", "/v1/app/devices", "", issued.Token, nil, nil, 200)
		request(private, "GET", "/v1/app/me", "", issued.Token, nil, nil, 401)
		request(public, "POST", link, "", issued.Token, nil, nil, 405)

		var ticket struct{ Ticket string }
		read(request(public, "POST", "/v1/app/live-ticket", "", issued.Token, nil, nil, 201), &ticket)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		ws, _, err := websocket.Dial(ctx, strings.Replace(server.URL, "https:", "wss:", 1)+"/v1/app/live",
			&websocket.DialOptions{HTTPClient: server.Client()})
		if err == nil {
			err = wsjson.Write(ctx, ws, map[string]any{"sessionId": "t-verify", "ticket": ticket.Ticket})
			if err == nil {
				var frame struct{ Type string }
				err = wsjson.Read(ctx, ws, &frame)
				if err == nil && frame.Type != "ready" {
					err = fmt.Errorf("first live frame was %q", frame.Type)
				}
			}
			_ = ws.CloseNow()
		}
		cancel()
		if err != nil {
			t.Fatalf("%s public live connection: %v", client, err)
		}
		request(public, "POST", "/v1/app/logout", "", issued.Token, nil, nil, 204)
	}
}
