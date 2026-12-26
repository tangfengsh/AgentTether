package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

// Keep the original task, prompt, checkout and timeline. Turn is a monotonic
// generation for delivery, so a retried client request or an old Worker receipt
// cannot start or complete another turn.
func (s *Server) resumeMemberTask(w http.ResponseWriter, r *http.Request, m member, o sharedOptions) {
	ctx := r.Context()
	id := o.ContinueFrom
	if id == "" {
		id = o.ID
	}
	if !protocol.MemberTask(id) || !protocol.ValidID(id) || strings.TrimSpace(o.Prompt) == "" || len(o.Prompt) > protocol.MaxPrompt || o.Pull || o.Push || o.Commit || o.PR {
		fail(w, 400, "无效的会话追问")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if !sharedAccess(ctx, tx, m, id, "reply") {
		denyMember(w, r)
		return
	}
	var t protocol.Task
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT `+taskColumns+`,`+taskExecutionAgent+`,a.options FROM tasks JOIN share_tasks a ON a.task=tasks.id
 WHERE tasks.id=? AND EXISTS(SELECT 1 FROM share_members WHERE id=? AND revision=?)`, id, m.ID, m.Revision).
		Scan(&t.ID, &t.DeviceID, &t.ProjectID, &t.Prompt, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.Agent, &raw)
	var turn protocol.SharedTask
	if err != nil || json.Unmarshal([]byte(raw), &turn) != nil || !m.Grant.on(t.DeviceID).has(t.Agent) ||
		(o.Device != "" && o.Device != t.DeviceID) || (o.Project != "" && o.Project != t.ProjectID) || (o.Agent != "" && o.Agent != t.Agent) {
		denyMember(w, r)
		return
	}
	if turn.Member != m.ID {
		var original protocol.Dispatch
		original.TaskID = id
		if !loadAssignment(ctx, tx, &original) {
			denyMember(w, r)
			return
		}
	}
	if o.Action == "create" && o.RequestID == "" {
		o.RequestID = "legacy-" + protocol.Token()
	}
	if !protocol.ValidID(o.RequestID) {
		fail(w, 400, "无效的追问标识")
		return
	}
	if turn.RequestID == o.RequestID && turn.Prompt == o.Prompt && (turn.Responder == m.ID || turn.Responder == "" && turn.Member == m.ID) {
		write(w, 200, t)
		return
	}
	if t.Status != "completed" || o.Turn != turn.Turn || turn.RequestID == o.RequestID {
		fail(w, 409, "会话状态已更新，请刷新后再发送")
		return
	}
	// Continue the same Bot in its native session only while both parties
	// remain authorized. The previous turn's local request channel is gone.
	previous := protocol.Dispatch{TaskID: id}
	if !loadBotTicket(ctx, tx, &previous) {
		fail(w, 409, errBotChanged.Error())
		return
	}
	if !m.Grant.permitsBot(previous.Bot, t.DeviceID, t.ProjectID, t.Agent) {
		denyMember(w, r)
		return
	}
	turn.Turn++
	turn.RequestID, turn.Prompt = o.RequestID, o.Prompt
	turn.LegacyPrompt = ""
	if turn.Turn == 1 {
		// Workers predating persisted Agent sessions retained the Git checkout.
		// Only that migration uses text excerpts. Normal turns use native resume.
		next := t
		next.Prompt = o.Prompt
		turn.LegacyPrompt, err = taskFollowupPrompt(ctx, tx, id, next)
		if err != nil && !errors.Is(err, errFollowupTooLong) {
			internalError(w, err)
			return
		}
	}
	// Rebuild the temporary Agent configuration under the current grant.
	// No initial Git operation is implicitly authorized a second time.
	if err = writeAssignment(ctx, tx, id, assignment{m, sharedOptions{Device: t.DeviceID, Agent: t.Agent}}, &turn); err != nil {
		internalError(w, err)
		return
	}
	now := time.Now().UnixMilli()
	result, err := tx.ExecContext(ctx, `UPDATE tasks SET status='queued',updated_at=? WHERE id=? AND status='completed'`, now, id)
	if err != nil {
		internalError(w, err)
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		fail(w, 409, "此会话已有新回合")
		return
	}
	if err = appendEvent(ctx, tx, protocol.Event{ID: "turn-" + protocol.Token(), TaskID: id, Kind: "user_message", Text: o.Prompt, SharedTurn: turn.Turn, CreatedAt: now}); err != nil {
		internalError(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	t.Status, t.UpdatedAt = "queued", now
	s.dataChanged()
	s.requestWorkerTakeover(t.DeviceID)
	write(w, 201, t)
}
