package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const sessionReplySchema = `
CREATE TABLE IF NOT EXISTS session_replies (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES observed_sessions(id),
	project_id TEXT NOT NULL,
	issuer_id TEXT NOT NULL,
	body TEXT NOT NULL,
	state TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS one_pending_session_reply ON session_replies(session_id)
	WHERE state IN ('queued','sending');
CREATE UNIQUE INDEX IF NOT EXISTS one_pending_local_delivery ON session_replies(session_id)
	WHERE state IN ('queued','sending','received');
CREATE INDEX IF NOT EXISTS session_reply_receipts ON session_replies(expires_at DESC,id,session_id)
	WHERE state IN ('sending','received','accepted','unknown');
CREATE TABLE IF NOT EXISTS session_reply_steers (
	reply_id TEXT PRIMARY KEY REFERENCES session_replies(id),
	turn_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS session_reply_progress (
	reply_id TEXT PRIMARY KEY REFERENCES session_replies(id),
	lease_until INTEGER NOT NULL DEFAULT 0,
	inbox_required INTEGER NOT NULL DEFAULT 0,
	revision INTEGER NOT NULL DEFAULT 0,
	turn_id TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	worker_received_at INTEGER NOT NULL DEFAULT 0,
	agent_received_at INTEGER NOT NULL DEFAULT 0,
	finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS claude_reply_handoffs (
	reply_id TEXT PRIMARY KEY REFERENCES session_replies(id) ON DELETE CASCADE,
	available INTEGER NOT NULL,
	allowed INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hub_pair_reply_ready (
	reply_id TEXT PRIMARY KEY REFERENCES session_replies(id) ON DELETE CASCADE
);
`

const unblockedReplyThread = `NOT EXISTS(
	SELECT 1 FROM json_each(d.projects) scope,json_each(scope.value,'$.blockedCodexThreads') t
	WHERE json_extract(scope.value,'$.id') IN (s.project_id,'` + protocol.AllAgentSessionsID + `') AND t.value=s.native_id
)`

const codexReplyGranted = `EXISTS(
	SELECT 1 FROM devices d,json_each(d.projects) p
	WHERE d.id=s.device_id AND d.revoked=0
	AND json_extract(p.value,'$.id') IN (s.project_id,'` + protocol.AllAgentSessionsID + `')
	AND (json_extract(p.value,'$.codexReplies')=1 OR EXISTS(
		SELECT 1 FROM json_each(p.value,'$.codexThreads') t WHERE t.value=s.native_id
	))
	AND ` + unblockedReplyThread + `
 )
 AND NOT EXISTS (SELECT 1 FROM observed_session_sources source WHERE source.session_id=s.id AND source.agent<>'codex')`

const observedAgent = `COALESCE((SELECT agent FROM observed_session_sources WHERE session_id=s.id),'codex')`

const sessionReplyGranted = `(` + codexReplyGranted + ` OR EXISTS (
	SELECT 1 FROM devices d,json_each(d.projects) p,json_each(p.value,'$.textReplyAgents') a
	WHERE d.id=s.device_id AND d.revoked=0 AND json_extract(p.value,'$.id')=s.project_id
	AND a.value=` + observedAgent + `
))`

func (s *Server) createSessionReply(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !strings.HasPrefix(sessionID, "s-") || !validSessionID(sessionID) {
		fail(w, http.StatusNotFound, "本机会话不存在")
		return
	}
	var input struct {
		ID, Text, Model, ReasoningEffort string
		Attachments                      []string
		SteerOnly                        bool
		Durable                          bool
		ExpectedTurnID                   string
	}
	if !readRequest(w, r, &input) {
		return
	}
	input.Text = strings.TrimSpace(input.Text)
	if !protocol.ValidID(input.ID) || (input.Text == "" && len(input.Attachments) == 0) || len(input.Text) > protocol.MaxPrompt ||
		(input.ExpectedTurnID != "" && (!input.SteerOnly || !protocol.ValidID(input.ExpectedTurnID))) ||
		(input.Durable && input.SteerOnly && input.ExpectedTurnID == "") ||
		len(input.Attachments) > protocol.MaxReplyFiles || (input.Model != "" && !protocol.ValidCodexModel(input.Model)) ||
		(input.ReasoningEffort != "" && (input.Model == "" || !protocol.ValidCodexReasoningEffort(input.ReasoningEffort))) {
		fail(w, http.StatusBadRequest, "指令格式无效或内容过长")
		return
	}
	for _, id := range input.Attachments {
		if !strings.HasPrefix(id, "a-") || !validSecret(strings.TrimPrefix(id, "a-")) {
			fail(w, http.StatusBadRequest, "无效的附件")
			return
		}
	}
	ctx := r.Context()
	issuer := currentApp(r).ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	var device, project, status, agent string
	var granted bool
	err = tx.QueryRowContext(ctx, "SELECT s.device_id,s.project_id,CASE WHEN s.status='running' AND "+observedAgent+"='claude-code' AND "+legacyClaudeExit+" THEN 'ended' ELSE s.status END,"+observedAgent+","+sessionReplyGranted+" FROM observed_sessions s WHERE s.id=?", sessionID).
		Scan(&device, &project, &status, &agent, &granted)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "本机会话不存在")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if !granted {
		fail(w, http.StatusForbidden, "当前会话未开放远程回复")
		return
	}
	if agent != protocol.AgentCodex && (input.Model != "" || len(input.Attachments) != 0) {
		fail(w, http.StatusBadRequest, "这条会话支持文字回复")
		return
	}
	var previousSession, previousBody, previousIssuer, previousModel string
	storedModel := protocol.StoredReplyModel(input.Model, input.ReasoningEffort)
	var expiry int64
	var previousTurn sql.NullString
	var previousDurable bool
	err = tx.QueryRowContext(ctx, `SELECT r.session_id,r.body,r.issuer_id,r.expires_at,COALESCE(m.model,''),st.turn_id,COALESCE(p.inbox_required,0)
		FROM session_replies r LEFT JOIN session_reply_models m ON m.reply_id=r.id
		LEFT JOIN session_reply_steers st ON st.reply_id=r.id LEFT JOIN session_reply_progress p ON p.reply_id=r.id WHERE r.id=?`, input.ID).
		Scan(&previousSession, &previousBody, &previousIssuer, &expiry, &previousModel, &previousTurn, &previousDurable)
	if err == nil {
		if previousSession != sessionID || previousBody != input.Text || previousIssuer != issuer || previousModel != storedModel || previousTurn.Valid != input.SteerOnly || previousTurn.String != input.ExpectedTurnID || previousDurable != input.Durable {
			fail(w, http.StatusConflict, "回复 ID 已使用")
			return
		}
		files, err := replyAttachments(ctx, tx, input.ID)
		if err != nil {
			internalError(w, err)
			return
		}
		var ids []string
		for _, file := range files {
			ids = append(ids, file.ID)
		}
		if !slices.Equal(ids, input.Attachments) {
			fail(w, http.StatusConflict, "回复 ID 已使用")
			return
		}
		result, err := readReplyStatus(ctx, tx, sessionID, input.ID, issuer)
		if err != nil {
			internalError(w, err)
			return
		}
		write(w, http.StatusAccepted, result)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	if input.Durable {
		var unsupported bool
		if err := tx.QueryRowContext(ctx, "SELECT "+workerNeedsReplyUpdate+" FROM observed_sessions s WHERE s.id=?", sessionID).Scan(&unsupported); err != nil {
			internalError(w, err)
			return
		}
		if unsupported {
			fail(w, http.StatusConflict, "这台电脑的 Worker 需要更新后才能接收回复")
			return
		}
	}
	if input.SteerOnly && (agent != protocol.AgentCodex || status != "running" || input.Model != "") {
		fail(w, http.StatusConflict, "当前没有可插话的回合")
		return
	}
	if agent != protocol.AgentCodex && status == "running" && !input.Durable {
		fail(w, http.StatusConflict, "请等当前回合结束再回复")
		return
	}
	now := time.Now()
	var deleting bool
	if err := tx.QueryRowContext(ctx, "SELECT "+sessionDeletionInFlight+" FROM observed_sessions s WHERE s.id=?2",
		now.UnixMilli(), sessionID).Scan(&deleting); err != nil {
		internalError(w, err)
		return
	}
	if deleting {
		fail(w, http.StatusConflict, "会话正在等待删除结果")
		return
	}
	if input.Model != "" {
		if status == "running" && !input.Durable {
			fail(w, http.StatusConflict, "当前回合正在运行，结束后可以切换模型")
			return
		}
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT j.value FROM worker_codex_models m,json_each(m.body) j
			WHERE m.device_id=? AND (? OR m.updated_at>?) AND json_extract(j.value,'$.id')=? LIMIT 1`,
			device, input.Durable && !input.SteerOnly, now.Add(-codexModelFreshness).UnixMilli(), input.Model).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusConflict, "这台电脑的 Codex 暂未提供所选模型")
			return
		}
		if err != nil {
			internalError(w, err)
			return
		}
		if input.ReasoningEffort != "" {
			var model protocol.CodexModel
			if err := json.Unmarshal(raw, &model); err != nil {
				internalError(w, err)
				return
			}
			if !slices.Contains(model.ReasoningEfforts, input.ReasoningEffort) {
				fail(w, http.StatusConflict, "所选模型暂不支持这个思考级别")
				return
			}
		}
	}
	if err := expireSessionReplies(ctx, tx, device, now.UnixMilli()); err != nil {
		internalError(w, err)
		return
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_replies WHERE session_id=?1 AND state IN ('queued','sending','received'))
		OR EXISTS(SELECT 1 FROM desktop_decisions WHERE session_id=?1 AND state IN ('queued','sending') AND expires_at>?2
			AND CASE WHEN json_valid(decision) THEN json_extract(decision,'$.handoff') END=1)`, sessionID, now.UnixMilli()).Scan(&pending); err != nil {
		internalError(w, err)
		return
	}
	if pending {
		fail(w, http.StatusConflict, "上一条回复正在等待接收")
		return
	}
	ttl := 30 * time.Second
	if input.Durable && !input.SteerOnly {
		ttl = 24 * time.Hour
	}
	if approval, followup := strings.CutPrefix(input.ID, codexFollowupPrefix); followup {
		ok, err := failedCodexQuestion(ctx, tx, sessionID, approval, now.UnixMilli())
		if err != nil {
			internalError(w, err)
			return
		}
		if !ok || agent != protocol.AgentCodex || status != "running" || !input.Durable || input.SteerOnly || input.Model != "" || len(input.Attachments) != 0 {
			fail(w, http.StatusConflict, "问题已处理、已过期或回答方式有变，请重新核对原会话。")
			return
		}
		ttl = 15 * time.Minute
	}
	expiry = now.Add(ttl).UnixMilli()
	if _, err := tx.ExecContext(ctx, "INSERT INTO session_replies(id,session_id,project_id,issuer_id,body,state,expires_at) VALUES(?,?,?,?,?,'queued',?)",
		input.ID, sessionID, project, issuer, input.Text, expiry); err != nil {
		internalError(w, err)
		return
	}
	files, err := bindReplyAttachments(ctx, tx, input.ID, sessionID, project, issuer, input.Attachments, now)
	if errors.Is(err, errInvalidAttachments) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if input.Model != "" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO session_reply_models(reply_id,model) VALUES(?,?)", input.ID, storedModel); err != nil {
			internalError(w, err)
			return
		}
	}
	if input.SteerOnly {
		if _, err := tx.ExecContext(ctx, "INSERT INTO session_reply_steers(reply_id,turn_id) VALUES(?,?)", input.ID, input.ExpectedTurnID); err != nil {
			internalError(w, err)
			return
		}
	}
	if input.Durable {
		if _, err := tx.ExecContext(ctx, "INSERT INTO session_reply_progress(reply_id,inbox_required) VALUES(?,1)", input.ID); err != nil {
			internalError(w, err)
			return
		}
	}
	if err := appendSessionReplyEvent(ctx, tx, sessionID, protocol.Event{
		Kind: "user_reply", ControlID: input.ID, ReplyState: "queued", Text: input.Text, Attachments: files, CreatedAt: now.UnixMilli(), ExpiresAt: expiry,
	}); err != nil {
		internalError(w, err)
		return
	}
	if s.cluster != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO hub_pair_reply_ready(reply_id) VALUES(?)", input.ID); err != nil {
			internalError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	s.requestWorkerTakeover(device)
	write(w, http.StatusAccepted, protocol.SessionReplyStatus{ID: input.ID, State: "queued", ExpiresAt: expiry})
}

func appendSessionReplyEvent(ctx context.Context, tx *sql.Tx, session string, e protocol.Event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO observed_events(session_id,body) VALUES(?,?)", session, string(data)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE observed_sessions SET updated_at=MAX(updated_at,?) WHERE id=?", e.CreatedAt, session)
	return err
}

func expireSessionReplies(ctx context.Context, tx *sql.Tx, device string, now int64) error {
	const unsupported = `r.state='queued' AND EXISTS(
		SELECT 1 FROM observed_sessions s JOIN device_reply_inbox d ON d.device_id=s.device_id
		JOIN session_reply_progress p ON p.reply_id=r.id
		WHERE s.id=r.session_id AND d.supported=0 AND p.inbox_required=1)`
	revoked := `r.state='queued' AND r.issuer_id LIKE 'member:%' AND EXISTS(
		SELECT 1 FROM observed_sessions s WHERE s.id=r.session_id AND NOT ` + activeMemberIssuer("r.issuer_id") + `)`
	expired := `r.state IN ('queued','sending','received') AND (r.expires_at<=? OR (` + unsupported + `) OR (` + revoked + `)) AND
		EXISTS(SELECT 1 FROM observed_sessions s WHERE s.id=r.session_id AND s.device_id=?)`
	if _, err := tx.ExecContext(ctx, `INSERT INTO observed_events(session_id,body)
		SELECT r.session_id,json_object('kind','reply_result','controlId',r.id,'createdAt',?,'text',
			CASE WHEN `+revoked+` THEN '共享授权已变更，消息未送出' WHEN `+unsupported+` THEN '这台电脑的 Worker 需要更新，消息未送出'
			WHEN r.state='queued' THEN '排队期限已过' ELSE '送达待确认，请核对原会话' END,
			'replyState',CASE r.state WHEN 'queued' THEN 'expired' ELSE 'unknown' END)
		FROM session_replies r WHERE `+expired, now, now, device); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE session_replies AS r SET state=
		CASE state WHEN 'queued' THEN 'expired' ELSE 'unknown' END WHERE `+expired, now, device)
	return err
}

func takeSessionReply(ctx context.Context, tx *sql.Tx, device string, inbox, codexReady bool) (*protocol.SessionReply, error) {
	return takeSessionReplyMode(ctx, tx, device, inbox, codexReady, false, false)
}

func takeSessionReplyMode(ctx context.Context, tx *sql.Tx, device string, inbox, codexReady, paired, replyEfforts bool) (*protocol.SessionReply, error) {
	now := time.Now().UnixMilli()
	if err := expireSessionReplies(ctx, tx, device, now); err != nil {
		return nil, err
	}
	var reply protocol.SessionReply
	var steerTurn sql.NullString
	var required bool
	ready := ""
	if paired {
		ready = " AND EXISTS(SELECT 1 FROM hub_pair_reply_ready WHERE reply_id=r.id)"
	}
	// Drive the join from the small pending index. Without the explicit
	// predicate SQLite can walk every historical reply for the lease OR.
	err := tx.QueryRowContext(ctx, `SELECT r.id,s.native_id,r.project_id,r.body,r.expires_at,COALESCE(m.model,''), `+observedAgent+`, st.turn_id,COALESCE(p.inbox_required,0),COALESCE(h.allowed,0)
		FROM session_replies r INDEXED BY one_pending_session_reply CROSS JOIN observed_sessions s ON s.id=r.session_id
		LEFT JOIN app_sessions a ON a.id=r.issuer_id
		LEFT JOIN session_reply_models m ON m.reply_id=r.id
		LEFT JOIN session_reply_steers st ON st.reply_id=r.id
		LEFT JOIN session_reply_progress p ON p.reply_id=r.id
		LEFT JOIN claude_reply_handoffs h ON h.reply_id=r.id
		WHERE r.state IN ('queued','sending') AND s.device_id=?
		AND ((r.state='queued' AND COALESCE(p.lease_until,0)<=?3) OR (?2 AND r.state='sending' AND p.lease_until>0 AND p.lease_until<=?3)) AND s.project_id=r.project_id AND
		`+activeLocalIssuer("r.issuer_id", "a")+` AND (? OR COALESCE(p.inbox_required,0)=0)
		AND (r.state<>'queued' OR COALESCE(p.inbox_required,0)=0 OR st.reply_id IS NOT NULL
			OR s.status IN ('idle','ended') OR (`+observedAgent+`='claude-code' AND `+legacyClaudeExit+`))
		AND NOT EXISTS(SELECT 1 FROM session_deletions j
			WHERE j.session_id=s.id AND (j.state='sending' OR (j.state='queued' AND j.expires_at>?3)))
		AND (? OR `+observedAgent+`<>'codex')
		AND (? OR instr(COALESCE(m.model,''),char(10))=0)
		AND `+sessionReplyGranted+ready+
		` ORDER BY r.expires_at,r.id LIMIT 1`, device, inbox, now, now, inbox, codexReady, replyEfforts).
		Scan(&reply.ID, &reply.ThreadID, &reply.ProjectID, &reply.Text, &reply.ExpiresAt, &reply.Model, &reply.Agent, &steerTurn, &required, &reply.ClaudeHandoff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reply.Model, reply.ReasoningEffort = protocol.SplitReplyModel(reply.Model)
	reply.SteerOnly, reply.ExpectedTurnID = steerTurn.Valid, steerTurn.String
	reply.StartOnly = required && !reply.SteerOnly
	reply.Attachments, err = replyAttachments(ctx, tx, reply.ID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_replies SET state='sending' WHERE id=?", reply.ID); err != nil {
		return nil, err
	}
	if inbox {
		reply.Inbox = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_reply_progress(reply_id,lease_until,revision) VALUES(?,?,1)
			ON CONFLICT(reply_id) DO UPDATE SET lease_until=excluded.lease_until,revision=revision+1`, reply.ID, now+int64(3*time.Second/time.Millisecond)); err != nil {
			return nil, err
		}
	}
	return &reply, nil
}
