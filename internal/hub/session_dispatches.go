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

// Store the origin as one Hub-authored event so it replicates to older peers
// without changing the task row format or the replication checkpoints.
const dispatchOriginKind = "dispatch_origin"
const dispatchOriginEvent = `json_extract(body,'$.kind')='dispatch_origin'`
const dispatchOriginSQL = `SELECT origin.id FROM task_events e
	JOIN observed_sessions origin ON origin.id=json_extract(e.body,'$.toolTarget')
	WHERE e.task_id=k.reference AND json_extract(e.body,'$.kind')='dispatch_origin' LIMIT 1`

type dispatchSource struct {
	SessionID string `json:"originSessionId,omitempty"`
	ThreadID  string `json:"originThreadId,omitempty"`
}

func (d dispatchSource) supplied() bool { return d.SessionID != "" || d.ThreadID != "" }

func (d dispatchSource) valid() bool {
	return (d.SessionID == "" || (strings.HasPrefix(d.SessionID, "s-") && validSessionID(d.SessionID))) &&
		(d.ThreadID == "" || (d.SessionID == "" && protocol.ValidID(d.ThreadID)))
}

var errDispatchOrigin = errors.New("dispatch_origin_unavailable")
var errDispatchOriginConflict = errors.New("dispatch_origin_conflict")

func resolveDispatchSource(ctx context.Context, tx *sql.Tx, source dispatchSource, space string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.id FROM observed_sessions s
		JOIN devices d ON d.id=s.device_id
		LEFT JOIN observed_session_sources a ON a.session_id=s.id
		WHERE (?1<>'' AND s.id=?1 OR ?2<>'' AND s.native_id=?2 AND COALESCE(a.agent,'codex')='codex')
		  AND `+deviceSpaceSQL("s.device_id")+`=?3
		  AND NOT EXISTS(SELECT 1 FROM observed_events e INDEXED BY observed_codex_subagent_session WHERE e.session_id=s.id AND `+codexSubagentMarker+`)
		LIMIT 2`, source.SessionID, source.ThreadID, space)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var id string
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", errDispatchOrigin
	}
	if err := rows.Scan(&id); err != nil {
		return "", err
	}
	if rows.Next() {
		return "", errDispatchOrigin
	}
	return id, rows.Err()
}

func readDispatchOrigin(ctx context.Context, tx *sql.Tx, task string) (string, error) {
	var origin string
	err := tx.QueryRowContext(ctx, `SELECT json_extract(body,'$.toolTarget') FROM task_events
		WHERE task_id=? AND `+dispatchOriginEvent+` LIMIT 1`, task).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return origin, err
}

func recordDispatchOrigin(ctx context.Context, tx *sql.Tx, task, origin, initiatedBy string) error {
	current, err := readDispatchOrigin(ctx, tx, task)
	if err != nil {
		return err
	}
	if current == origin {
		return nil
	}
	if current != "" {
		return errDispatchOriginConflict
	}
	return appendEvent(ctx, tx, protocol.Event{
		ID: "hub-dispatch-origin", TaskID: task, Kind: dispatchOriginKind, ToolTarget: origin, Tool: initiatedBy,
	})
}

func dispatchOriginError(w http.ResponseWriter, err error) {
	if errors.Is(err, errDispatchOrigin) || errors.Is(err, errDispatchOriginConflict) {
		fail(w, http.StatusConflict, err.Error())
	} else {
		internalError(w, err)
	}
}

// An administrator may attach an existing independently verified task to the
// dialogue that submitted it. This route never creates or sends a task.
func (s *Server) attachDispatchOrigin(w http.ResponseWriter, r *http.Request) {
	task := r.PathValue("id")
	var input struct {
		dispatchSource
		InitiatedByAgent bool `json:"initiatedByAgent,omitempty"`
	}
	if !readRequest(w, r, &input) {
		return
	}
	if !protocol.ValidID(task) || isWorkflowTaskID(task) || !input.supplied() || !input.valid() {
		fail(w, http.StatusBadRequest, "invalid dispatch origin")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var space string
	err = tx.QueryRowContext(ctx, `SELECT `+deviceSpaceSQL("t.device_id")+` FROM tasks t WHERE id=?`, task).Scan(&space)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	origin, err := resolveDispatchSource(ctx, tx, input.dispatchSource, space)
	if err != nil {
		dispatchOriginError(w, err)
		return
	}
	initiator := "operator"
	if input.InitiatedByAgent || input.ThreadID != "" {
		initiator = "agent"
	}
	if err := recordDispatchOrigin(ctx, tx, task, origin, initiator); err != nil {
		dispatchOriginError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type sessionDispatch struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Device          string `json:"device"`
	Agent           string `json:"agent"`
	Status          string `json:"status"`
	Initiator       string `json:"initiator"`
	InitiatorAgent  string `json:"initiatorAgent"`
	Result          string `json:"result,omitempty"`
	PendingApproval bool   `json:"pendingApproval,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
}

func (s *Server) sessionDispatches(w http.ResponseWriter, r *http.Request) {
	origin := r.PathValue("id")
	if !strings.HasPrefix(origin, "s-") || !validSessionID(origin) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	rows, err := s.sessionReader().QueryContext(r.Context(), `SELECT t.id,substr(trim(t.prompt),1,90),d.name,COALESCE(execution.agent,'codex'),t.status,
		json_extract(link.body,'$.tool'),COALESCE(source.agent,'codex'),t.created_at,
		t.status='running' AND d.revoked=0 AND EXISTS(SELECT 1 FROM task_approvals a
		  WHERE a.task_id=t.id AND a.state='pending' AND a.expires_at>?2),
		COALESCE((SELECT substr(trim(group_concat(fragment,'' ORDER BY seq)),1,12000) FROM (
			SELECT e.seq,json_extract(e.body,'$.text') AS fragment FROM task_events e
			WHERE e.task_id=t.id AND json_extract(e.body,'$.kind')='output'
			  AND e.seq>COALESCE((SELECT MAX(n.seq) FROM task_events n WHERE n.task_id=t.id
			    AND json_extract(n.body,'$.kind') IN ('running','tool','user_message')),0)
			ORDER BY e.seq DESC LIMIT 160
		)),''), COALESCE((SELECT json_extract(e.body,'$.text') FROM task_events e
		    WHERE e.task_id=t.id AND json_extract(e.body,'$.kind') IN ('failed','stopped','unknown') ORDER BY seq DESC LIMIT 1),'')
		FROM task_events link JOIN tasks t ON t.id=link.task_id JOIN devices d ON d.id=t.device_id
		JOIN observed_sessions origin ON origin.id=json_extract(link.body,'$.toolTarget')
		LEFT JOIN observed_session_sources source ON source.session_id=origin.id
		LEFT JOIN task_execution execution ON execution.task_id=t.id
		WHERE json_extract(link.body,'$.kind')='dispatch_origin' AND json_extract(link.body,'$.toolTarget')=?1
		ORDER BY t.created_at DESC,t.id`, origin, time.Now().UnixMilli())
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	items := []sessionDispatch{}
	for rows.Next() {
		var item sessionDispatch
		var failure string
		if err := rows.Scan(&item.ID, &item.Title, &item.Device, &item.Agent, &item.Status, &item.Initiator, &item.InitiatorAgent,
			&item.CreatedAt, &item.PendingApproval, &item.Result, &failure); err != nil {
			internalError(w, err)
			return
		}
		if failure != "" {
			item.Result = failure
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, items)
}
