package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"agenttether/internal/protocol"
)

func replyOwner(cfg Config) string { return cfg.Hub + "\x00" + cfg.DeviceID }

func replyEvent(reply protocol.SessionReply, kind string) protocol.Event {
	return protocol.Event{Kind: kind, NativeSessionID: reply.ThreadID, ProjectID: reply.ProjectID, ControlID: reply.ID, Agent: reply.Agent}
}

func (b *outbox) receiveReply(ctx context.Context, owner string, reply protocol.SessionReply) error {
	return b.receiveReplyMode(ctx, owner, reply, false)
}

func (b *outbox) receiveReplyMode(ctx context.Context, owner string, reply protocol.SessionReply, paired bool) error {
	if !protocol.ValidID(reply.ID) || !protocol.ValidID(reply.ThreadID) || !protocol.ValidObservationScope(reply.ProjectID) {
		return errors.New("invalid reply assignment")
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	ack, body, err := prepareEvent(replyEvent(reply, "reply_received"))
	if err != nil {
		return err
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if paired {
		identity := reply
		identity.ExpiresAt, identity.ClaudeHandoff = 0, false
		canonical, err := json.Marshal(identity)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(canonical)
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO hub_pair_reply_inputs(owner,id,digest) VALUES(?,?,?)", owner, reply.ID, digest[:]); err != nil {
			return err
		}
		var saved []byte
		if err := tx.QueryRowContext(ctx, "SELECT digest FROM hub_pair_reply_inputs WHERE owner=? AND id=?", owner, reply.ID).Scan(&saved); err != nil {
			return err
		}
		if !bytes.Equal(saved, digest[:]) {
			return errors.New("reply ID was reused with different input")
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO reply_inbox(owner,id,body,state,receipt_id,received_at)
		VALUES(?,?,?,'staged',?,?)`, owner, reply.ID, string(payload), ack.ID, ack.CreatedAt)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		if !paired {
			return nil
		}
		if err := requeuePairReply(ctx, tx, owner, reply.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if paired {
		// A newly staged attempt replaces its acknowledged deferral. Replaying
		// that old receipt could requeue the reply while the next attempt runs.
		const previousWait = `owner=? AND id=? AND kind='reply_result'
			AND json_extract(event,'$.agent')='codex' AND json_extract(event,'$.replyState')=?`
		if _, err := tx.ExecContext(ctx, `DELETE FROM outbox WHERE id IN
			(SELECT json_extract(event,'$.id') FROM hub_pair_reply_events WHERE `+previousWait+`)`,
			owner, reply.ID, protocol.ReplyWaitingTerminal); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM hub_pair_reply_events WHERE `+previousWait,
			owner, reply.ID, protocol.ReplyWaitingTerminal); err != nil {
			return err
		}
		if err := savePairReplyEvent(ctx, tx, owner, ack, body); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(id,body) VALUES(?,?)", ack.ID, string(body)); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *outbox) startReply(ctx context.Context, owner string) (*protocol.SessionReply, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var body string
	err = tx.QueryRowContext(ctx, `SELECT body FROM reply_inbox WHERE owner=? AND state='ready' ORDER BY received_at,id LIMIT 1`, owner).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var reply protocol.SessionReply
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		return nil, err
	}
	// Commit the execution decision before invoking the native runtime. If the
	// process crashes after this point, the original session must be reconciled.
	res, err := tx.ExecContext(ctx, "UPDATE reply_inbox SET state='started' WHERE owner=? AND id=? AND state='ready'", owner, reply.ID)
	if err != nil {
		return nil, err
	}
	count, err := res.RowsAffected()
	if err != nil || count != 1 {
		return nil, err
	}
	return &reply, tx.Commit()
}

func (b *outbox) settleReply(ctx context.Context, owner string, e protocol.Event) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := settleInboxReply(ctx, tx, owner, e); err != nil {
		return err
	}
	return tx.Commit()
}

func settleInboxReply(ctx context.Context, tx *sql.Tx, owner string, e protocol.Event) error {
	e, body, err := prepareEvent(e)
	if err != nil {
		return err
	}
	state := "settled"
	if e.Kind == "reply_result" && e.ReplyState == protocol.ReplyWaitingTerminal {
		state = "deferred"
	}
	res, err := tx.ExecContext(ctx, "UPDATE reply_inbox SET state=?,body='',receipt_id=? WHERE owner=? AND id=? AND state='started'",
		state, e.ID, owner, e.ControlID)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	if err := savePairReplyEvent(ctx, tx, owner, e, body); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO outbox(id,body) VALUES(?,?)", e.ID, string(body))
	return err
}

func savePairReplyEvent(ctx context.Context, tx *sql.Tx, owner string, e protocol.Event, body []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO hub_pair_reply_events(owner,id,kind,event)
		SELECT ?,?,?,? WHERE EXISTS(SELECT 1 FROM hub_pair_reply_inputs WHERE owner=? AND id=?)
		ON CONFLICT(owner,id,kind) DO UPDATE SET event=excluded.event`, owner, e.ControlID, e.Kind, string(body), owner, e.ControlID)
	return err
}

func requeuePairReply(ctx context.Context, tx *sql.Tx, owner, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outbox(id,body)
		SELECT json_extract(event,'$.id'),event FROM hub_pair_reply_events WHERE owner=? AND id=?
		ORDER BY CASE kind WHEN 'reply_received' THEN 0 WHEN 'reply_finished' THEN 2 ELSE 1 END`, owner, id)
	return err
}

func (b *outbox) restorePairReplies(ctx context.Context, owner string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if !protocol.ValidID(id) {
			return errors.New("invalid reply receipt ID")
		}
		if err := requeuePairReply(ctx, tx, owner, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *outbox) recordReplyFinished(ctx context.Context, owner string, e protocol.Event) error {
	e, body, err := prepareEvent(e)
	if err != nil {
		return err
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := savePairReplyEvent(ctx, tx, owner, e, body); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(id,body) VALUES(?,?)", e.ID, string(body)); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *outbox) recoverReplies(ctx context.Context, owner string) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT body FROM reply_inbox WHERE owner=? AND state='started'", owner)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ambiguous []protocol.SessionReply
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return err
		}
		var reply protocol.SessionReply
		if err := json.Unmarshal([]byte(body), &reply); err != nil {
			return err
		}
		ambiguous = append(ambiguous, reply)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, reply := range ambiguous {
		e := replyEvent(reply, "reply_unknown")
		e.Text = "执行机重启，送达待核对，请查看原会话"
		if err := settleInboxReply(ctx, tx, owner, e); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (w *taskWorker) startInboxReply(ctx context.Context, waitForWriter bool) error {
	if !w.replying.CompareAndSwap(false, true) {
		return nil
	}
	reply, err := w.outbox.startReply(ctx, replyOwner(w.identity))
	if err != nil || reply == nil {
		w.replying.Store(false)
		return err
	}
	if reply.ExpiresAt <= time.Now().UnixMilli() {
		e := replyEvent(*reply, "reply_result")
		e.Text, e.ReplyState = "执行机已保存，排队期限已过", "expired"
		err := w.outbox.settleReply(ctx, replyOwner(w.identity), e)
		w.replying.Store(false)
		w.notify()
		return err
	}
	w.executions.Go(func() { w.executeSessionReply(*reply, waitForWriter) })
	return nil
}
