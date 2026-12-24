package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const sessionActionSchema = `
CREATE TABLE IF NOT EXISTS session_actions (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES observed_sessions(id),
	project_id TEXT NOT NULL,
	issuer_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	state TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS session_action_delivery ON session_actions(state,expires_at);
CREATE TABLE IF NOT EXISTS claude_stop_targets (
	device_id TEXT NOT NULL REFERENCES devices(id),
	session_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	turn_id TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY(device_id,session_id)
);
CREATE INDEX IF NOT EXISTS observed_turn_status ON observed_events(session_id,json_extract(body,'$.createdAt') DESC,seq DESC)
	WHERE json_extract(body,'$.kind') IN ('running','turn_completed','interrupted');
`

const claudeActiveTurn = `COALESCE((SELECT turn_id FROM claude_stop_targets
	WHERE device_id=s.device_id AND session_id=s.id AND project_id=s.project_id
	AND expires_at>CAST(unixepoch('subsec')*1000 AS INTEGER)),'')`

const stopTurnGranted = `((` + codexReplyGranted + ` AND EXISTS(
	SELECT 1 FROM devices d,json_each(d.projects) p,json_each(p.value,'$.sessionActions') action
	WHERE d.id=s.device_id AND json_extract(p.value,'$.id') IN (s.project_id,'` + protocol.AllAgentSessionsID + `')
	AND action.value='` + protocol.StopTurn + `'
)) OR (` + observedAgent + `='claude-code' AND ` + sessionReplyGranted + ` AND ` + claudeActiveTurn + `<>''))`

const observedActiveTurn = `CASE WHEN ` + observedAgent + `='claude-code' THEN ` + claudeActiveTurn + ` ELSE COALESCE((
	SELECT CASE WHEN json_extract(body,'$.kind')='running' THEN COALESCE(json_extract(body,'$.turnId'),'') ELSE '' END
	FROM observed_events INDEXED BY observed_turn_status WHERE session_id=s.id AND json_extract(body,'$.kind') IN ('running','turn_completed','interrupted')
	ORDER BY json_extract(body,'$.createdAt') DESC,seq DESC LIMIT 1
),'') END`

func storeClaudeStopTargets(ctx context.Context, tx *sql.Tx, device string, targets []protocol.ClaudeStopTarget) error {
	if len(targets) > 256 {
		return errors.New("too many Claude stop targets")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM claude_stop_targets WHERE device_id=?", device); err != nil {
		return err
	}
	expires := time.Now().Add(18 * time.Second).UnixMilli()
	for _, target := range targets {
		if !protocol.ValidID(target.ThreadID) || !strings.HasPrefix(target.ThreadID, "agent-") ||
			!protocol.ValidID(target.TurnID) || !protocol.ValidObservationScope(target.ProjectID) {
			return errors.New("invalid Claude stop target")
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO claude_stop_targets(device_id,session_id,project_id,turn_id,expires_at)
			VALUES(?,?,?,?,?)`, device, protocol.SessionID(device, "manual", target.ThreadID), target.ProjectID, target.TurnID, expires)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) createSessionAction(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	if !strings.HasPrefix(session, "s-") || !validSessionID(session) {
		fail(w, http.StatusNotFound, "本机会话不存在")
		return
	}
	var input struct{ ID, Kind, TurnID string }
	if !readRequest(w, r, &input) {
		return
	}
	if !protocol.ValidID(input.ID) || !protocol.ValidID(input.TurnID) || input.Kind != protocol.StopTurn {
		fail(w, http.StatusBadRequest, "会话操作无效")
		return
	}
	ctx := r.Context()
	issuer := currentApp(r).ID
	now := time.Now()
	expires := now.Add(15 * time.Second).UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var project, status, turn string
	var granted bool
	err = tx.QueryRowContext(ctx, `SELECT s.project_id,s.status,`+stopTurnGranted+`,`+observedActiveTurn+
		` FROM observed_sessions s WHERE s.id=?`, session).Scan(&project, &status, &granted, &turn)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "本机会话不存在")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if !granted {
		fail(w, http.StatusForbidden, "当前会话未开放远程停止")
		return
	}
	var previousID string
	err = tx.QueryRowContext(ctx, `SELECT id,expires_at FROM session_actions
		WHERE session_id=? AND issuer_id=? AND turn_id=? AND kind=?
		AND (id=? OR (state IN ('queued','sending','accepted') AND expires_at>?))
		ORDER BY id=? DESC LIMIT 1`, session, issuer, input.TurnID, input.Kind, input.ID, now.UnixMilli(), input.ID).Scan(&previousID, &expires)
	if err == nil {
		write(w, http.StatusAccepted, map[string]any{"id": previousID, "expiresAt": expires})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	if status != "running" || turn != input.TurnID {
		fail(w, http.StatusConflict, "当前回合已变化，请刷新后重试")
		return
	}
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO session_actions(id,session_id,project_id,issuer_id,kind,turn_id,state,expires_at)
		VALUES(?,?,?,?,?,?,'queued',?)`, input.ID, session, project, issuer, input.Kind, input.TurnID, expires)
	if err != nil {
		internalError(w, err)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if count == 0 {
		fail(w, http.StatusConflict, "操作 ID 已使用")
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusAccepted, map[string]any{"id": input.ID, "expiresAt": expires})
}

func takeSessionAction(ctx context.Context, tx *sql.Tx, device string) (*protocol.SessionAction, error) {
	now := time.Now().UnixMilli()
	var action protocol.SessionAction
	err := tx.QueryRowContext(ctx, `SELECT a.id,a.kind,a.turn_id,a.expires_at,s.native_id,s.project_id,`+observedAgent+`
		FROM session_actions a JOIN observed_sessions s ON s.id=a.session_id LEFT JOIN app_sessions issuer ON issuer.id=a.issuer_id
		WHERE s.device_id=? AND a.state='queued' AND a.expires_at>? AND `+activeLocalIssuer("a.issuer_id", "issuer")+`
		  AND s.project_id=a.project_id AND s.status='running' AND a.turn_id=`+observedActiveTurn+` AND `+stopTurnGranted+
		` ORDER BY a.expires_at,a.id LIMIT 1`, device, now, now).
		Scan(&action.ID, &action.Kind, &action.TurnID, &action.ExpiresAt, &action.ThreadID, &action.ProjectID, &action.Agent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_actions SET state='sending' WHERE id=?", action.ID); err != nil {
		return nil, err
	}
	return &action, nil
}

func acceptSessionActionResult(ctx context.Context, tx *sql.Tx, device string, event protocol.Event) error {
	session := protocol.SessionID(device, "manual", event.NativeSessionID)
	state := "failed"
	if event.Success {
		state = "accepted"
	}
	result, err := tx.ExecContext(ctx, `UPDATE session_actions SET state=? WHERE id=? AND session_id=? AND project_id=? AND turn_id=? AND state='sending'`,
		state, event.ControlID, session, event.ProjectID, event.TurnID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	return appendSessionReplyEvent(ctx, tx, session, event)
}
