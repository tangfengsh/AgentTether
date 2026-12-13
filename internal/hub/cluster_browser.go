package hub

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"agenttether/internal/protocol"
)

type browserHandoff struct {
	ID      string `json:"id"`
	Session string `json:"session"`
	Token   string `json:"token"`
	Expires int64  `json:"expires"`
}

func (s *Server) pairBrowserCipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.cluster.browserKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *Server) peerWeb(origin string) string {
	c := s.cluster
	if c == nil {
		return ""
	}
	switch origin {
	case c.options.HomeWeb:
		return c.options.OfficeWeb
	case c.options.OfficeWeb:
		return c.options.HomeWeb
	}
	return ""
}

func (s *Server) allowHubProbe(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Origin")
	origin := r.Header.Get("Origin")
	if origin != "" && origin != s.appOrigin(r) {
		if origin != s.peerWeb(s.appOrigin(r)) {
			fail(w, http.StatusForbidden, "unexpected Hub pair origin")
			return false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
	return true
}

func (s *Server) pairStatus(w http.ResponseWriter, r *http.Request) {
	if s.cluster == nil {
		http.NotFound(w, r)
		return
	}
	if !s.allowHubProbe(w, r) {
		return
	}
	if err := s.checkAppDatabase(r.Context()); err != nil {
		fail(w, http.StatusServiceUnavailable, "Hub is unavailable")
		return
	}
	// The app can still have a live socket while all catalog readers are stuck.
	check, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	var exists bool
	if err := s.overviewReader().QueryRowContext(check, "SELECT EXISTS(SELECT 1 FROM observed_sessions LIMIT 1)").Scan(&exists); err != nil {
		fail(w, http.StatusServiceUnavailable, "Hub overview is unavailable")
		return
	}
	write(w, http.StatusOK, struct {
		*protocol.HubProfile
		LastSyncAt int64  `json:"lastSyncAt,omitempty"`
		Version    string `json:"version"`
	}{s.clusterProfile(), s.cluster.lastSync.Load(), protocol.ReleaseVersion})
}

// Transfer the same mobile registration between two origins without exposing
// any cookie, Worker secret, or administrator credential to the page.
func (s *Server) createBrowserHandoff(w http.ResponseWriter, r *http.Request) {
	target := s.peerWeb(s.appOrigin(r))
	session := currentApp(r)
	if target == "" || !isMobileWeb(r) || session.Client != mobileWebClient {
		fail(w, http.StatusForbidden, "请从已配对的公网手机网页连接备用 Hub")
		return
	}
	cookie, err := r.Cookie(appCookie)
	if err != nil || !validSecret(cookie.Value) {
		fail(w, http.StatusUnauthorized, "sign in required")
		return
	}
	s.writeBrowserHandoff(w, target, session.ID, cookie.Value)
}

// The local desktop pairing uses the management page as its entry point. Give
// its WebView an operator session for the public pair, separate from its private
// management session and compatible with either Hub's browser handoff endpoint.
func (s *Server) createDesktopHandoff(w http.ResponseWriter, r *http.Request) {
	target := s.mobileWebOrigin
	if target == "" || s.peerWeb(target) == "" {
		fail(w, http.StatusConflict, "Hub 浏览器配对还未配置完成")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	session, token, err := createAppSession(ctx, tx, mobileWebClient, true, r.Header)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	s.writeBrowserHandoff(w, target, session.ID, token)
}

func (s *Server) writeBrowserHandoff(w http.ResponseWriter, target, sessionID, token string) {
	aead, err := s.pairBrowserCipher()
	if err != nil {
		internalError(w, err)
		return
	}
	grant := browserHandoff{ID: protocol.Token(), Session: sessionID, Token: token, Expires: time.Now().Add(2 * time.Minute).UnixMilli()}
	b, err := json.Marshal(grant)
	if err != nil {
		internalError(w, err)
		return
	}
	code := protocol.Encode(aead.Seal(nil, nil, b, []byte(target)))
	w.Header().Set("Cache-Control", "no-store")
	write(w, http.StatusCreated, map[string]any{"origin": target, "code": code, "expiresAt": grant.Expires})
}

func (s *Server) useBrowserHandoff(w http.ResponseWriter, r *http.Request) {
	origin := s.appOrigin(r)
	if !isMobileWeb(r) || s.peerWeb(origin) == "" || r.Header.Get("Origin") != origin {
		fail(w, http.StatusForbidden, "invalid Hub pair browser origin")
		return
	}
	var input struct{ Code string }
	if !readRequest(w, r, &input) || len(input.Code) > 2048 {
		fail(w, http.StatusBadRequest, "invalid Hub pair link")
		return
	}
	aead, err := s.pairBrowserCipher()
	if err != nil {
		internalError(w, err)
		return
	}
	data, decodeErr := protocol.Decode(input.Code)
	clear, openErr := aead.Open(nil, nil, data, []byte(origin))
	var grant browserHandoff
	now := time.Now().UnixMilli()
	if decodeErr != nil || openErr != nil || json.Unmarshal(clear, &grant) != nil || !validSecret(grant.ID) || !validSecret(grant.Token) || grant.Expires <= now {
		fail(w, http.StatusUnauthorized, "备用 Hub 连接码无效或已过期")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	hash := sha256.Sum256([]byte(grant.Token))
	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM app_sessions WHERE token_hash=? AND id=? AND client=? AND (expires_at=0 OR expires_at>?)`,
		hash[:], grant.Session, mobileWebClient, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusConflict, "备用 Hub 正在同步登录，请稍后重试")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM hub_pair_browser_handoffs WHERE expires_at<=?", now); err != nil {
		internalError(w, err)
		return
	}
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_pair_browser_handoffs(id,expires_at) VALUES(?,?)", grant.ID, grant.Expires)
	if err != nil {
		internalError(w, err)
		return
	}
	n, err := result.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if n != 1 {
		fail(w, http.StatusUnauthorized, "备用 Hub 连接码已使用")
		return
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_pair_browser_ready(session_id) VALUES(?)", id); err != nil {
		internalError(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	setAppCookie(w, grant.Token, browserCookieAge)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
