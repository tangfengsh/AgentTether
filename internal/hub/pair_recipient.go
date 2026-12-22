package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"agenttether/internal/protocol"
)

// Resolve the recipient without consuming the code. The URL carries no personal
// details and pairing still checks the original grant in its own transaction.
func (s *Server) pairRecipient(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.appOrigin(r) {
		fail(w, http.StatusForbidden, "unexpected request origin")
		return
	}
	var input struct{ Code string }
	if !readRequest(w, r, &input) {
		return
	}
	if !validSecret(input.Code) {
		fail(w, 401, "invalid or expired link code")
		return
	}
	now := time.Now().UnixMilli()
	hash := sha256.Sum256([]byte(input.Code))
	ctx := r.Context()
	if s.sharingPrimary() {
		var raw string
		err := s.reader().QueryRowContext(ctx, "SELECT policy FROM share_members WHERE invitation=? AND deadline>?", protocol.Encode(hash[:]), now).Scan(&raw)
		if err == nil {
			var m member
			if json.Unmarshal([]byte(raw), &m) != nil || !m.active() {
				fail(w, 401, "invalid or expired link code")
				return
			}
			write(w, 200, map[string]string{"role": "member", "name": m.Name})
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			internalError(w, err)
			return
		}
	}
	kind, alternate := "link", "link"
	if isMobileWeb(r) {
		kind, alternate = mobileAppLinkGrant, mobileLinkGrant
	}
	var valid bool
	err := s.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM app_grants g JOIN app_sessions a ON a.id=g.session_id
		WHERE g.hash=? AND g.kind IN (?,?) AND g.expires_at>? AND (a.expires_at=0 OR a.expires_at>?))`, hash[:], kind, alternate, now, now).Scan(&valid)
	if err != nil {
		internalError(w, err)
		return
	}
	if !valid {
		fail(w, 401, "invalid or expired link code")
		return
	}
	write(w, 200, map[string]string{"role": "owner"})
}

// Give the owner a stable session reference without exposing the authentication
// digest or adding member credentials to the owner session tables.
func memberLoginID(digest string) string {
	return "member-" + memberDigest("login:"+digest)
}

func (s *Server) memberLoginSessions(ctx context.Context) ([]loginSession, error) {
	now := time.Now().UnixMilli()
	rows, err := s.db.QueryContext(ctx, `SELECT l.digest,l.client,l.expires,m.policy
		FROM share_logins l JOIN share_members m ON m.id=l.member
		WHERE l.expires>? ORDER BY l.expires DESC,l.digest`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []loginSession
	for rows.Next() {
		var digest, raw string
		var item loginSession
		var m member
		if err := rows.Scan(&digest, &item.Client, &item.ExpiresAt, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		if !m.active() {
			continue
		}
		item.ID = memberLoginID(digest)
		item.MemberName = m.Name
		item.MemberEmail = m.Email
		item.CreatedAt = item.ExpiresAt - nativeSessionTTL.Milliseconds()
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Server) revokeMemberLogin(w http.ResponseWriter, r *http.Request, id string) {
	if !s.sharingPrimary() {
		fail(w, 503, "请在主 Hub 断开成员登录")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT digest,member FROM share_logins WHERE expires>?", time.Now().UnixMilli())
	if err != nil {
		internalError(w, err)
		return
	}
	var digest, memberID string
	for rows.Next() {
		var candidate string
		if err = rows.Scan(&candidate, &memberID); err != nil {
			break
		}
		if memberLoginID(candidate) == id {
			digest = candidate
			break
		}
	}
	rows.Close()
	if err == nil {
		err = rows.Err()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if digest == "" {
		fail(w, 404, "app session not found")
		return
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM share_logins WHERE digest=?", digest)
	actor, _ := ctx.Value(appSessionKey{}).(appSession)
	if err == nil {
		err = audit(ctx, tx, actor.ID, "disconnect", memberID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(204)
}
