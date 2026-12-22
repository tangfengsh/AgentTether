package hub

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const loginSessionsQuery = `SELECT a.id,a.client,a.expires_at,COALESCE(d.created_at,0),
	COALESCE(d.last_opened_at,0),COALESCE(d.label,''),COALESCE(n.name,''),COALESCE(b.device,'{}')
	FROM app_sessions a LEFT JOIN app_session_details d ON d.session_id=a.id
	LEFT JOIN app_session_names n ON n.session_id=a.id
	LEFT JOIN app_session_browser_devices b ON b.session_id=a.id`

type loginSession struct {
	MemberName   string         `json:"memberName,omitempty"`
	MemberEmail  string         `json:"memberEmail,omitempty"`
	ID           string         `json:"id"`
	Client       string         `json:"client"`
	ExpiresAt    int64          `json:"expiresAt"`
	CreatedAt    int64          `json:"createdAt,omitempty"`
	LastActiveAt int64          `json:"lastActiveAt,omitempty"`
	LastOpenedAt int64          `json:"lastOpenedAt,omitempty"` // Kept for browsers running the previous bundle.
	Label        string         `json:"label,omitempty"`
	Name         string         `json:"name,omitempty"`
	Current      bool           `json:"current,omitempty"`
	Device       *browserDevice `json:"device,omitempty"`
}

func readLoginSession(row interface{ Scan(...any) error }, currentID string) (loginSession, error) {
	var item loginSession
	var raw string
	if err := row.Scan(&item.ID, &item.Client, &item.ExpiresAt, &item.CreatedAt, &item.LastActiveAt, &item.Label, &item.Name, &raw); err != nil {
		return item, err
	}
	if raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &item.Device); err != nil {
			return item, err
		}
	}
	item.LastOpenedAt = item.LastActiveAt
	item.Current = item.ID == currentID
	return item, nil
}

func (s *Server) listAppSessions(w http.ResponseWriter, r *http.Request) {
	current, _ := r.Context().Value(appSessionKey{}).(appSession)
	rows, err := s.db.QueryContext(r.Context(), loginSessionsQuery+`
		WHERE a.expires_at=0 OR a.expires_at>?
		ORDER BY a.id=? DESC,COALESCE(d.last_opened_at,0) DESC,COALESCE(d.created_at,0) DESC,a.id`,
		time.Now().UnixMilli(), current.ID)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	items := []loginSession{}
	for rows.Next() {
		item, err := readLoginSession(rows, current.ID)
		if err != nil {
			internalError(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	if s.sharingPrimary() {
		members, err := s.memberLoginSessions(r.Context())
		if err != nil {
			internalError(w, err)
			return
		}
		items = append(items, members...)
	}
	write(w, http.StatusOK, items)
}

func (s *Server) ownLoginSession(w http.ResponseWriter, r *http.Request) {
	id := currentApp(r).ID
	item, err := readLoginSession(s.db.QueryRowContext(r.Context(), loginSessionsQuery+`
		WHERE a.id=? AND (a.expires_at=0 OR a.expires_at>?)`, id, time.Now().UnixMilli()), id)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusUnauthorized, "sign in required")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, item)
}

func (s *Server) nameLoginSession(w http.ResponseWriter, r *http.Request) {
	var input struct{ Name *string }
	if !readRequest(w, r, &input) {
		return
	}
	if input.Name == nil {
		fail(w, http.StatusBadRequest, "请提供设备名称")
		return
	}
	name := strings.TrimSpace(*input.Name)
	if utf8.RuneCountInString(name) > 40 || strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}) {
		fail(w, http.StatusBadRequest, "设备名称最多 40 个字符，请填写单行文字")
		return
	}
	ctx, id := r.Context(), currentApp(r).ID
	if name == "" {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM app_session_names WHERE session_id=?", id); err != nil {
			internalError(w, err)
			return
		}
	} else {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO app_session_names(session_id,name)
			SELECT id,? FROM app_sessions WHERE id=? AND (expires_at=0 OR expires_at>?)
			ON CONFLICT(session_id) DO UPDATE SET name=excluded.name`, name, id, time.Now().UnixMilli()); err != nil {
			internalError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
