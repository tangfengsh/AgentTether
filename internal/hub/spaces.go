package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"agenttether/internal/protocol"
)

const defaultSpace = "default"

const spaceSchema = `
CREATE TABLE IF NOT EXISTS spaces (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS device_spaces (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
	space_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS devices_by_space ON device_spaces(space_id);
CREATE TABLE IF NOT EXISTS app_space_views (
	session_id TEXT PRIMARY KEY REFERENCES app_sessions(id) ON DELETE CASCADE,
	space_id TEXT NOT NULL,
	notifications TEXT NOT NULL DEFAULT '{}'
);
`

type spaceItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type spaceList struct {
	Items          []spaceItem       `json:"items"`
	SelectedID     string            `json:"selectedId"`
	Editable       bool              `json:"editable"`
	CurrentDeleted bool              `json:"currentDeleted,omitempty"`
	Notifications  map[string]string `json:"notifications,omitempty"`
}

func validSpace(id string) bool {
	return id == defaultSpace || (strings.HasPrefix(id, "space-") && protocol.ValidID(id))
}

func requestSpace(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.URL.Query().Get("space")
	if id != "" && !validSpace(id) {
		fail(w, http.StatusBadRequest, "space_invalid")
		return "", false
	}
	return id, true
}

// device is an SQL reference supplied by a query, never an API value.
func deviceSpaceSQL(device string) string {
	return `COALESCE((SELECT CASE WHEN s.deleted=1 THEN 'default' ELSE m.space_id END
		FROM device_spaces m LEFT JOIN spaces s ON s.id=m.space_id WHERE m.device_id=` + device + `),'default')`
}

func activeSpace(ctx context.Context, tx *sql.Tx, id string) error {
	if id == defaultSpace {
		return nil
	}
	var found int
	return tx.QueryRowContext(ctx, "SELECT 1 FROM spaces WHERE id=? AND deleted=0", id).Scan(&found)
}

func (s *Server) spacesEditable() bool { return s.cluster == nil || s.cluster.peerSpaces.Load() }

func (s *Server) spaceMutation(w http.ResponseWriter, r *http.Request) (*sql.Tx, bool) {
	if !s.spacesEditable() {
		fail(w, http.StatusConflict, "space_sync_required")
		return nil, false
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		internalError(w, err)
	}
	return tx, err == nil
}

func spaceResult(w http.ResponseWriter, tx *sql.Tx, err error) bool {
	if err == nil {
		err = tx.Commit()
	}
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "space_or_worker_missing")
	} else if err != nil {
		internalError(w, err)
	}
	return err == nil
}

func (s *Server) listSpaces(w http.ResponseWriter, r *http.Request) {
	current, ok := requestSpace(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rows, err := s.reader().QueryContext(ctx, "SELECT id,name,deleted FROM spaces ORDER BY name COLLATE NOCASE,id")
	if err != nil {
		internalError(w, err)
		return
	}
	items := spaceList{Items: []spaceItem{{ID: defaultSpace}}, SelectedID: defaultSpace, Editable: s.spacesEditable()}
	var removed = map[string]bool{}
	for rows.Next() {
		var item spaceItem
		var deleted bool
		if err := rows.Scan(&item.ID, &item.Name, &deleted); err != nil {
			rows.Close()
			internalError(w, err)
			return
		}
		if item.ID == defaultSpace {
			if !deleted {
				items.Items[0] = item
			}
		} else if deleted {
			removed[item.ID] = true
		} else {
			items.Items = append(items.Items, item)
		}
	}
	err = rows.Err()
	rows.Close()
	if err == nil {
		items.SelectedID, items.Notifications, err = readSpaceView(ctx, s.reader(), currentApp(r).ID)
	}
	if err != nil {
		internalError(w, err)
		return
	}
	items.CurrentDeleted = removed[current]
	if removed[items.SelectedID] {
		items.SelectedID = defaultSpace
	}
	write(w, http.StatusOK, items)
}

func (s *Server) createSpace(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID, Name  string
		DeviceIDs []string
	}
	if !readRequest(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !validSpace(input.ID) || input.ID == defaultSpace || !protocol.ValidName(input.Name) || !validSpaceDevices(input.DeviceIDs) {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	tx, ok := s.spaceMutation(w, r)
	if !ok {
		return
	}
	defer tx.Rollback()
	ctx := r.Context()
	var existing string
	err := tx.QueryRowContext(ctx, "SELECT name FROM spaces WHERE id=?", input.ID).Scan(&existing)
	item := spaceItem{ID: input.ID, Name: input.Name}
	if err == nil {
		if existing != input.Name || activeSpace(ctx, tx, input.ID) != nil {
			fail(w, http.StatusConflict, "space_changed")
			return
		}
		write(w, http.StatusOK, item)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO spaces(id,name) VALUES(?,?)", input.ID, input.Name)
	if err == nil {
		err = moveSpaceDevices(ctx, tx, input.ID, input.DeviceIDs)
	}
	if spaceResult(w, tx, err) {
		s.overview.spaces.Add(1)
		s.presenceChanged()
		write(w, http.StatusCreated, item)
	}
}

func (s *Server) renameSpace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var input struct{ Name string }
	if !readRequest(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !validSpace(id) || !protocol.ValidName(input.Name) {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	tx, ok := s.spaceMutation(w, r)
	if !ok {
		return
	}
	defer tx.Rollback()
	ctx := r.Context()
	err := activeSpace(ctx, tx, id)
	if err == nil {
		// The default space only needs a stored row once it has a custom name.
		_, err = tx.ExecContext(ctx, `INSERT INTO spaces(id,name) VALUES(?,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name WHERE spaces.name<>excluded.name`, id, input.Name)
	}
	if spaceResult(w, tx, err) {
		s.overview.spaces.Add(1)
		s.presenceChanged()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) deleteSpace(w http.ResponseWriter, r *http.Request) {
	id, target := r.PathValue("id"), r.URL.Query().Get("moveTo")
	if target == "" {
		target = defaultSpace
	}
	if !validSpace(id) || !validSpace(target) || id == defaultSpace || id == target {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	tx, ok := s.spaceMutation(w, r)
	if !ok {
		return
	}
	defer tx.Rollback()
	ctx := r.Context()
	err := activeSpace(ctx, tx, target)
	if err == nil {
		_, err = tx.ExecContext(ctx, "UPDATE device_spaces SET space_id=? WHERE space_id=?", target, id)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, "UPDATE spaces SET deleted=1 WHERE id=? AND deleted=0", id)
	}
	if spaceResult(w, tx, err) {
		s.overview.spaces.Add(1)
		s.presenceChanged()
		w.WriteHeader(http.StatusNoContent)
	}
}

func validSpaceDevices(ids []string) bool {
	for _, id := range ids {
		if !protocol.ValidDeviceID(id) {
			return false
		}
	}
	return true
}

func moveSpaceDevices(ctx context.Context, tx *sql.Tx, id string, devices []string) error {
	const move = `INSERT INTO device_spaces(device_id,space_id)
		SELECT id,? FROM devices WHERE id=? AND revoked=0
		ON CONFLICT(device_id) DO UPDATE SET space_id=excluded.space_id`
	for _, device := range devices {
		result, err := tx.ExecContext(ctx, move, id, device)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return sql.ErrNoRows
		}
	}
	return nil
}

func (s *Server) assignSpaceDevices(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var input struct{ DeviceIDs []string }
	if !readRequest(w, r, &input) {
		return
	}
	if !validSpace(id) || !validSpaceDevices(input.DeviceIDs) || len(input.DeviceIDs) == 0 {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	tx, ok := s.spaceMutation(w, r)
	if !ok {
		return
	}
	defer tx.Rollback()
	ctx := r.Context()
	err := activeSpace(ctx, tx, id)
	if err == nil {
		err = moveSpaceDevices(ctx, tx, id, input.DeviceIDs)
	}
	if spaceResult(w, tx, err) {
		s.overview.spaces.Add(1)
		s.presenceChanged()
		w.WriteHeader(http.StatusNoContent)
	}
}

func readSpaceView(ctx context.Context, db *sql.DB, session string) (string, map[string]string, error) {
	var selected, raw string
	err := db.QueryRowContext(ctx, "SELECT space_id,notifications FROM app_space_views WHERE session_id=?", session).Scan(&selected, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultSpace, nil, nil
	}
	var notifications map[string]string
	if err == nil {
		err = json.Unmarshal([]byte(raw), &notifications)
	}
	return selected, notifications, err
}

func (s *Server) saveSpaceView(w http.ResponseWriter, r *http.Request) {
	var input struct{ SpaceID string }
	if !readRequest(w, r, &input) {
		return
	}
	if !validSpace(input.SpaceID) {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	tx, ok := s.spaceMutation(w, r)
	if !ok {
		return
	}
	defer tx.Rollback()
	ctx := r.Context()
	err := activeSpace(ctx, tx, input.SpaceID)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO app_space_views(session_id,space_id) VALUES(?,?)
			ON CONFLICT(session_id) DO UPDATE SET space_id=excluded.space_id
			WHERE app_space_views.space_id<>excluded.space_id`, currentApp(r).ID, input.SpaceID)
	}
	if spaceResult(w, tx, err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) setSpaceNotifications(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var input struct{ Mode string }
	if !readRequest(w, r, &input) {
		return
	}
	if !validSpace(id) || (input.Mode != "on" && input.Mode != "off") {
		fail(w, http.StatusBadRequest, "space_invalid")
		return
	}
	s.saveNotificationRule(w, r, id, input.Mode, true)
}

func (s *Server) setNotificationRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("rule")
	var input struct{ Mode string }
	if !readRequest(w, r, &input) {
		return
	}
	if input.Mode != "on" && input.Mode != "off" {
		fail(w, 400, "invalid notification mode")
		return
	}
	switch id {
	case "event-approval", "event-question", "event-completed", "event-failed", "event-local":
	default:
		session, ok := strings.CutPrefix(id, "mute-")
		if !ok || !validSessionID(session) {
			fail(w, 400, "invalid notification rule")
			return
		}
	}
	s.saveNotificationRule(w, r, id, input.Mode, false)
}

func (s *Server) saveNotificationRule(w http.ResponseWriter, r *http.Request, id, mode string, space bool) {
	tx, ok := s.spaceMutation(w, r)
	if !ok {
		return
	}
	defer tx.Rollback()
	ctx := r.Context()
	var err error
	if space {
		err = activeSpace(ctx, tx, id)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO app_space_views(session_id,space_id,notifications) VALUES(?,'default',json_object(?,?))
			ON CONFLICT(session_id) DO UPDATE SET notifications=json_set(app_space_views.notifications,?,?)`,
			currentApp(r).ID, id, mode, `$."`+id+`"`, mode)
	}
	if spaceResult(w, tx, err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) spacePushMuted(ctx context.Context, login, session, category string) (bool, error) {
	query, id := "SELECT device_id FROM observed_sessions WHERE id=?2", session
	if task, managed := strings.CutPrefix(session, "t-"); managed {
		query, id = "SELECT device_id FROM tasks WHERE id=?2", task
	}
	var muted bool
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT coalesce(json_extract(notifications,'$."'||`+deviceSpaceSQL("("+query+")")+`||'"')='off',0)
		OR coalesce(json_extract(notifications,?3)='off',0)
		OR coalesce(json_extract(notifications,?4)='off',0)
		OR (?5 AND coalesce(json_extract(notifications,'$."event-local"'),'off')<>'on')
		FROM app_space_views WHERE session_id=?1),?5)`, login, id, `$."mute-`+session+`"`, `$."event-`+category+`"`,
		strings.HasPrefix(session, "s-") && (category == "completed" || category == "failed")).Scan(&muted)
	return muted, err
}
