package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Subscriptions are local to the Hub that received the member login. Never
// place them in the owner notification tables, including during an upgrade.
const memberPushSchema = `
CREATE TABLE IF NOT EXISTS share_push (
 id INTEGER PRIMARY KEY, digest TEXT NOT NULL REFERENCES share_logins(digest) ON DELETE CASCADE,
 provider TEXT NOT NULL, address TEXT NOT NULL, p256dh TEXT NOT NULL, auth TEXT NOT NULL,
 UNIQUE(digest,provider), UNIQUE(provider,address));
CREATE TABLE IF NOT EXISTS share_queue (
 id INTEGER PRIMARY KEY, registration INTEGER NOT NULL REFERENCES share_push(id) ON DELETE CASCADE,
 payload TEXT NOT NULL, due INTEGER NOT NULL, expires INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS share_due ON share_queue(due);
`

func (s *Server) memberPush(w http.ResponseWriter, r *http.Request, digest, client string) {
	if !s.sharingPrimary() {
		fail(w, 503, "请切换至主 Hub")
		return
	}
	ctx := r.Context()
	var err error
	if r.Method == http.MethodDelete {
		_, err = s.db.ExecContext(ctx, "DELETE FROM share_push WHERE digest=? AND provider=?", digest, r.PathValue("provider"))
	} else {
		var v registration
		if !readRequest(w, r, &v) {
			return
		}
		if !s.push.enabled(v.Provider) || !validRegistration(v, client) {
			fail(w, 400, "invalid notification registration")
			return
		}
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			internalError(w, e)
			return
		}
		defer tx.Rollback()
		// A member cannot displace another account's subscription.
		var taken bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM app_push_registrations WHERE provider=? AND address=?) OR EXISTS(SELECT 1 FROM share_push WHERE provider=? AND address=? AND digest<>?)`, v.Provider, v.Address, v.Provider, v.Address, digest).Scan(&taken)
		if err == nil && taken {
			fail(w, 409, "请先取消原账号的通知订阅")
			return
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO share_push(digest,provider,address,p256dh,auth) VALUES(?,?,?,?,?) ON CONFLICT(digest,provider) DO UPDATE SET address=excluded.address,p256dh=excluded.p256dh,auth=excluded.auth`, digest, v.Provider, v.Address, v.Key, v.Auth)
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) deliverMemberPush(ctx context.Context) (bool, error) {
	if !s.sharingPrimary() {
		return false, nil
	}
	now := time.Now().UnixMilli()
	var id, reg int64
	var tries int
	var digest, payload, policy string
	var v registration
	err := s.db.QueryRowContext(ctx, `SELECT q.id,p.id,q.attempts,p.digest,q.payload,m.policy,p.provider,p.address,p.p256dh,p.auth
 FROM share_queue q JOIN share_push p ON p.id=q.registration JOIN share_logins l ON p.digest=l.digest JOIN share_members m ON m.id=l.member
 WHERE q.due<=? AND l.expires>? AND q.expires>? ORDER BY q.id LIMIT 1`, now, now, now).Scan(&id, &reg, &tries, &digest, &payload, &policy, &v.Provider, &v.Address, &v.Key, &v.Auth)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var m member
	var msg pushMessage
	if err = json.Unmarshal([]byte(payload), &msg); err != nil {
		return false, err
	}
	task := strings.TrimPrefix(msg.Data.SessionID, "t-")
	result := pushDrop
	if json.Unmarshal([]byte(policy), &m) == nil && m.active() && s.push.enabled(v.Provider) && sharedAccess(ctx, s.reader(), m, task, "") {
		allowed := true
		if a := msg.Data.ApprovalID; a != "" {
			err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_approvals WHERE task_id=? AND id=? AND state='pending' AND expires_at>?)`, task, a, now).Scan(&allowed)
			if err != nil {
				return false, err
			}
			allowed = allowed && sharedAccess(ctx, s.reader(), m, task, "approve")
		}
		if allowed {
			if v.Provider == "expo" {
				msg.Data.HubScope = memberDigest("scope:" + digest)
			}
			result = s.push.send(ctx, v, msg)
		}
	}
	switch {
	case result == pushUnregistered:
		_, err = s.db.ExecContext(ctx, "DELETE FROM share_push WHERE id=?", reg)
	case result == pushRetry && tries < 4:
		_, err = s.db.ExecContext(ctx, "UPDATE share_queue SET attempts=attempts+1,due=? WHERE id=?", now+(5000<<tries), id)
	default:
		_, err = s.db.ExecContext(ctx, "DELETE FROM share_queue WHERE id=?", id)
	}
	return true, err
}
