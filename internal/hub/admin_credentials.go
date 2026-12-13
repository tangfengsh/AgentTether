package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	loginManagementGrant  = "login-management"
	loginManagementHeader = "X-AgentTether-Login-Management"
	loginManagementTTL    = 10 * time.Minute
	credentialWindow      = 5 * time.Minute
	credentialMaxFailures = 8
)

type credentialFailures struct {
	count int
	until time.Time
}

type adminCredentialAuth struct {
	lock     sync.Mutex
	failures map[string]credentialFailures
}

func (s *Server) beginAdminVerification(w http.ResponseWriter) bool {
	// Serialize password changes and grant issuance, and bound concurrent Argon2 work.
	if s.credentialAuth.lock.TryLock() {
		return true
	}
	w.Header().Set("Retry-After", "1")
	fail(w, http.StatusTooManyRequests, "Hub 正在验证其他登录，请稍后再试")
	return false
}

func (s *Server) matchesAdminToken(credential string) bool {
	credential = strings.TrimSpace(credential)
	if !validSecret(credential) {
		return false
	}
	digest := sha256.Sum256([]byte(credential))
	return subtle.ConstantTimeCompare(digest[:], s.adminKey[:]) == 1
}

func hashAdminPassword(password string, salt []byte) []byte {
	// This work factor is part of the stored verifier format.
	return argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
}

func validNewAdminPassword(password string) bool {
	length := utf8.RuneCountInString(password)
	return length >= 15 && length <= 128 && strings.TrimSpace(password) != "" && !strings.ContainsFunc(password, unicode.IsControl)
}

func credentialScope(r *http.Request) string {
	if current, ok := r.Context().Value(appSessionKey{}).(appSession); ok {
		return current.ID
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	return "login:" + ip
}

// verifyAdminCredential runs while the caller holds the verification lock.
func (s *Server) verifyAdminCredential(w http.ResponseWriter, r *http.Request, credential string, allowRecovery bool, failureStatus int) bool {
	auth := &s.credentialAuth
	scope := credentialScope(r)
	if allowRecovery && s.matchesAdminToken(credential) {
		delete(auth.failures, scope)
		return true
	}
	now := time.Now()
	for key, item := range auth.failures {
		if !item.until.After(now) {
			delete(auth.failures, key)
		}
	}
	failed := auth.failures[scope]
	if failed.count >= credentialMaxFailures {
		w.Header().Set("Retry-After", strconv.Itoa(int(failed.until.Sub(now).Seconds())+1))
		fail(w, http.StatusTooManyRequests, "验证尝试过多，请稍后再试")
		return false
	}
	var salt, digest []byte
	err := s.db.QueryRowContext(r.Context(), "SELECT salt,digest FROM hub_admin_password WHERE id=1").Scan(&salt, &digest)
	var matched bool
	switch {
	case errors.Is(err, sql.ErrNoRows):
		matched = s.matchesAdminToken(credential)
	case err != nil:
		internalError(w, err)
		return false
	case len(credential) <= 512:
		matched = subtle.ConstantTimeCompare(hashAdminPassword(credential, salt), digest) == 1
	}
	if matched {
		delete(auth.failures, scope)
		return true
	}
	if auth.failures == nil {
		auth.failures = make(map[string]credentialFailures)
	}
	if failed.count == 0 {
		failed.until = now.Add(credentialWindow)
	}
	failed.count++
	auth.failures[scope] = failed
	fail(w, failureStatus, "Hub 管理员凭据错误")
	return false
}

func (s *Server) unlockLoginManagement(w http.ResponseWriter, r *http.Request) {
	var input struct{ Credential string }
	if !readRequest(w, r, &input) || !s.beginAdminVerification(w) {
		return
	}
	defer s.credentialAuth.lock.Unlock()
	if !s.verifyAdminCredential(w, r, input.Credential, false, http.StatusForbidden) {
		return
	}
	token, expiresAt, err := s.createAppGrant(r.Context(), currentApp(r).ID, loginManagementGrant, loginManagementTTL)
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusCreated, map[string]any{"token": token, "expiresAt": expiresAt})
}

func (s *Server) loginManagement(next http.HandlerFunc) http.HandlerFunc {
	return s.operator(func(w http.ResponseWriter, r *http.Request) {
		session := currentApp(r)
		if session.Client == "web" {
			next(w, r)
			return
		}
		token := r.Header.Get(loginManagementHeader)
		if !validSecret(token) {
			fail(w, http.StatusForbidden, "请验证 Hub 管理员身份")
			return
		}
		hash := sha256.Sum256([]byte(token))
		now := time.Now().UnixMilli()
		var exists int
		err := s.db.QueryRowContext(r.Context(), `SELECT 1 FROM app_grants g JOIN app_sessions a ON a.id=g.session_id
			WHERE g.kind=? AND g.hash=? AND a.id=? AND g.expires_at>? AND (a.expires_at=0 OR a.expires_at>?)`,
			loginManagementGrant, hash[:], session.ID, now, now).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusForbidden, "管理验证已失效，请重新验证")
			return
		}
		if err != nil {
			internalError(w, err)
			return
		}
		next(w, r)
	})
}

func (s *Server) changeAdminPassword(w http.ResponseWriter, r *http.Request) {
	var input struct{ Current, Password string }
	if !readRequest(w, r, &input) {
		return
	}
	if !validNewAdminPassword(input.Password) {
		fail(w, http.StatusBadRequest, "新密码须包含 15 到 128 个字符")
		return
	}
	if s.matchesAdminToken(input.Password) || input.Password == input.Current {
		fail(w, http.StatusBadRequest, "请设置一个不同的新密码")
		return
	}
	if !s.beginAdminVerification(w) {
		return
	}
	defer s.credentialAuth.lock.Unlock()
	if !s.verifyAdminCredential(w, r, input.Current, currentApp(r).Client == "web", http.StatusForbidden) {
		return
	}
	var salt [16]byte
	rand.Read(salt[:])
	digest := hashAdminPassword(input.Password, salt[:])
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO hub_admin_password(id,salt,digest) VALUES(1,?,?)
		ON CONFLICT(id) DO UPDATE SET salt=excluded.salt,digest=excluded.digest`, salt[:], digest); err != nil {
		internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM app_grants WHERE kind=?", loginManagementGrant); err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
