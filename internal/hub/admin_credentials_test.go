package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestPhoneLoginManagementAndPasswordChange(t *testing.T) {
	const privateOrigin = "https://hub.example.test"
	const mobileOrigin = "https://phone.example.test"
	const listPath = "/v1/app/login-sessions"
	const unlockPath = "/v1/app/login-management/unlock"
	const passwordPath = "/v1/app/login-management/password"
	const firstPassword = "fixture first crescent 8041"
	const nextPassword = "fixture next 松树 runway 3876"
	path := filepath.Join(t.TempDir(), "hub.db")
	admin := protocol.Token()
	h, err := New(path, privateOrigin, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "index.html"), []byte("Hub"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.ServeWeb(assets); err != nil {
		t.Fatal(err)
	}
	mobile, err := h.EnableMobileWeb(mobileOrigin)
	if err != nil {
		t.Fatal(err)
	}
	private := h.Handler()
	call := func(handler http.Handler, method, route, origin string, cookie *http.Cookie, access string, input any, status int) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if input != nil {
			body, _ = json.Marshal(input)
		}
		req := httptest.NewRequest(method, route, bytes.NewReader(body))
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if access != "" {
			req.Header.Set(loginManagementHeader, access)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s = %d, want %d", method, route, res.Code, status)
		}
		return res
	}
	login := func(handler http.Handler, field, value string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return call(handler, "POST", "/v1/app/login", privateOrigin, nil, "", map[string]string{field: value}, status)
	}
	owner := login(private, "token", admin, 201).Result().Cookies()[0]
	newPhone := func() *http.Cookie {
		t.Helper()
		var grant struct{ Code string }
		res := call(private, "POST", "/v1/app/link-codes?target=mobile-web", privateOrigin, owner, "", nil, 201)
		if err := json.Unmarshal(res.Body.Bytes(), &grant); err != nil {
			t.Fatal(err)
		}
		res = call(mobile, "POST", "/v1/app/pair", mobileOrigin, nil, "", map[string]string{"code": grant.Code, "client": "web"}, 201)
		return res.Result().Cookies()[0]
	}
	phone, other := newPhone(), newPhone()
	phoneSession, err := h.sessionByToken(t.Context(), phone.Value)
	if err != nil {
		t.Fatal(err)
	}
	otherSession, err := h.sessionByToken(t.Context(), other.Value)
	if err != nil {
		t.Fatal(err)
	}
	unlock := func(cookie *http.Cookie, origin, credential string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return call(mobile, "POST", unlockPath, origin, cookie, "", map[string]string{"credential": credential}, status)
	}
	grant := func(cookie *http.Cookie, credential string) string {
		t.Helper()
		var access struct {
			Token     string
			ExpiresAt int64
		}
		res := unlock(cookie, mobileOrigin, credential, 201)
		if err := json.Unmarshal(res.Body.Bytes(), &access); err != nil || !validSecret(access.Token) || access.ExpiresAt == 0 {
			t.Fatal("verification did not issue a scoped grant")
		}
		return access.Token
	}
	change := func(cookie *http.Cookie, origin, current, password string, status int) {
		t.Helper()
		call(mobile, "POST", passwordPath, origin, cookie, "", map[string]string{"current": current, "password": password}, status)
	}

	call(mobile, "GET", listPath, "", nil, "", nil, 401)
	call(mobile, "GET", listPath, privateOrigin, phone, "", nil, 403)
	var entries []loginSession
	listed := call(mobile, "GET", listPath, "", phone, "", nil, 200)
	if err := json.Unmarshal(listed.Body.Bytes(), &entries); err != nil || len(entries) != 3 ||
		entries[0].ID != phoneSession.ID || !entries[0].Current {
		t.Fatalf("expected the phone and two other logins: %v", err)
	}
	for _, secret := range []string{admin, owner.Value, phone.Value, other.Value} {
		if bytes.Contains(listed.Body.Bytes(), []byte(secret)) {
			t.Fatal("the login list exposed a credential")
		}
	}
	call(mobile, "DELETE", listPath+"/"+otherSession.ID, mobileOrigin, phone, "", nil, 403)
	unlock(nil, mobileOrigin, admin, 401)
	unlock(phone, privateOrigin, admin, 403)
	unlock(phone, mobileOrigin, "wrong credential", 403)
	change(phone, privateOrigin, admin, firstPassword, 403)
	change(phone, mobileOrigin, admin, "short", 400)
	change(phone, mobileOrigin, "wrong credential", firstPassword, 403)
	initialGrant := grant(phone, admin)
	call(mobile, "DELETE", listPath+"/"+phoneSession.ID, mobileOrigin, other, initialGrant, nil, 403)
	call(mobile, "DELETE", listPath+"/"+otherSession.ID, privateOrigin, phone, initialGrant, nil, 403)
	call(mobile, "DELETE", listPath+"/"+phoneSession.ID, mobileOrigin, phone, initialGrant, nil, 409)
	if _, err := h.db.Exec("UPDATE app_grants SET expires_at=0 WHERE kind=?", loginManagementGrant); err != nil {
		t.Fatal(err)
	}
	call(mobile, "DELETE", listPath+"/"+otherSession.ID, mobileOrigin, phone, initialGrant, nil, 403)
	initialGrant = grant(phone, admin)

	change(phone, mobileOrigin, admin, firstPassword, 204)
	call(mobile, "DELETE", listPath+"/"+otherSession.ID, mobileOrigin, phone, initialGrant, nil, 403)
	unlock(phone, mobileOrigin, admin, 403)
	login(private, "password", firstPassword, 201)
	one := grant(phone, firstPassword)
	otherAccess := grant(other, firstPassword)
	change(phone, mobileOrigin, firstPassword, nextPassword, 204)
	call(mobile, "DELETE", listPath+"/"+otherSession.ID, mobileOrigin, phone, one, nil, 403)
	call(mobile, "DELETE", listPath+"/"+phoneSession.ID, mobileOrigin, other, otherAccess, nil, 403)
	unlock(phone, mobileOrigin, firstPassword, 403)
	login(private, "password", firstPassword, 401)
	login(private, "password", nextPassword, 201)
	call(mobile, "GET", "/v1/app/me", "", other, "", nil, 200)
	call(mobile, "GET", listPath, "", phone, "", nil, 200)
	newAccess := grant(phone, nextPassword)
	call(mobile, "DELETE", listPath+"/"+otherSession.ID, mobileOrigin, phone, newAccess, nil, 204)
	call(mobile, "GET", "/v1/app/me", "", other, "", nil, 401)
	call(mobile, "GET", listPath, "", other, "", nil, 401)
	call(mobile, "GET", "/v1/app/me", "", phone, "", nil, 200)
	for range credentialMaxFailures {
		unlock(phone, mobileOrigin, "wrong credential", 403)
	}
	if res := unlock(phone, mobileOrigin, nextPassword, 429); res.Header().Get("Retry-After") == "" {
		t.Fatal("expected a retry interval for excessive credential failures")
	}
	var salt, digest []byte
	if err := h.db.QueryRow("SELECT salt,digest FROM hub_admin_password WHERE id=1").Scan(&salt, &digest); err != nil ||
		len(salt) != 16 || !bytes.Equal(digest, hashAdminPassword(nextPassword, salt)) || strings.Contains(string(digest), nextPassword) {
		t.Fatal("password verifier was not stored as expected")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(path, privateOrigin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	login(reopened.Handler(), "password", nextPassword, 201)
	login(reopened.Handler(), "token", admin, 201)
}
