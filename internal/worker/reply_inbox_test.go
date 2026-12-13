package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestReplyInboxRequiresAcknowledgmentAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "worker.json")
	owner := "hub-device"
	reply := protocol.SessionReply{ID: "same-reply-id", ThreadID: "thread", ProjectID: "work",
		Text: "Original message", Inbox: true, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	open := func() *outbox {
		t.Helper()
		box, err := openOutbox(path)
		if err != nil {
			t.Fatal(err)
		}
		return box
	}
	receive := func(box *outbox, reply protocol.SessionReply) {
		t.Helper()
		if err := box.receiveReply(ctx, owner, reply); err != nil {
			t.Fatal(err)
		}
	}
	start := func(box *outbox) *protocol.SessionReply {
		t.Helper()
		started, err := box.startReply(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		return started
	}
	box := open()
	receive(box, reply)
	duplicate := reply
	duplicate.Text = "Changed message using the same ID"
	receive(box, duplicate)
	events, through, _, err := box.batch(ctx)
	if err != nil || len(events) != 1 || events[0].Kind != "reply_received" || events[0].ControlID != reply.ID {
		t.Fatalf("receipt was not staged atomically: %+v %v", events, err)
	}
	if start(box) != nil {
		t.Fatal("an unacknowledged inbox entry could run")
	}
	if err := box.db.Close(); err != nil {
		t.Fatal(err)
	}

	// Simulate a restart after the Hub stored the receipt but its ACK was lost.
	box = open()
	if err := box.recoverReplies(ctx, owner); err != nil {
		t.Fatal(err)
	}
	receive(box, duplicate)
	replayed, replayThrough, _, err := box.batch(ctx)
	if err != nil || len(replayed) != 1 || replayed[0].ID != events[0].ID || replayThrough != through || start(box) != nil {
		t.Fatalf("reply or receipt changed after restart: %+v %v", replayed, err)
	}
	if err := box.acknowledge(ctx, replayThrough); err != nil {
		t.Fatal(err)
	}
	if err := box.db.Close(); err != nil {
		t.Fatal(err)
	}

	box = open()
	if got := start(box); got == nil || got.ID != reply.ID || got.Text != reply.Text {
		t.Fatalf("wrong reply after durable ACK: %+v", got)
	}
	if start(box) != nil {
		t.Fatal("an already started reply was run again")
	}
	if err := box.db.Close(); err != nil {
		t.Fatal(err)
	}

	// The runtime may have accepted the message before the Worker crashed.
	box = open()
	defer box.db.Close()
	if err := box.recoverReplies(ctx, owner); err != nil {
		t.Fatal(err)
	}
	receive(box, duplicate)
	restored, through, _, err := box.batch(ctx)
	if err != nil || len(restored) != 1 || restored[0].Kind != "reply_unknown" || restored[0].ControlID != reply.ID {
		t.Fatalf("ambiguous delivery should survive as a single status event: %+v %v", restored, err)
	}
	if err := box.acknowledge(ctx, through); err != nil {
		t.Fatal(err)
	}
	if start(box) != nil {
		t.Fatal("an uncertain native execution was repeated")
	}
}

func TestDeferredClaudeReplyCanBeDeliveredAgainWithTheSameID(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "worker.json")
	const owner = "hub-device"
	reply := protocol.SessionReply{ID: "waiting-reply", ThreadID: "agent-thread", ProjectID: "work", Agent: protocol.AgentClaudeCode,
		Text: "Original reply", Inbox: true, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	open := func() *outbox {
		t.Helper()
		box, err := openOutbox(path)
		if err != nil {
			t.Fatal(err)
		}
		return box
	}
	flush := func(box *outbox, kind, stage string) {
		t.Helper()
		events, through, _, err := box.batch(ctx)
		if err != nil || len(events) != 1 || events[0].Kind != kind || events[0].ReplyState != stage {
			t.Fatalf("unexpected pending receipt: %+v %v", events, err)
		}
		if err := box.acknowledge(ctx, through); err != nil {
			t.Fatal(err)
		}
	}
	box := open()
	if err := box.receiveReply(ctx, owner, reply); err != nil {
		t.Fatal(err)
	}
	flush(box, "reply_received", "")
	if got, err := box.startReply(ctx, owner); err != nil || got == nil {
		t.Fatalf("could not start the first attempt: %+v %v", got, err)
	}
	result := replyEvent(reply, "reply_result")
	result.ReplyState = protocol.ReplyWaitingTerminal
	if err := box.settleReply(ctx, owner, result); err != nil {
		t.Fatal(err)
	}
	if err := box.db.Close(); err != nil {
		t.Fatal(err)
	}

	box = open()
	defer box.db.Close()
	if err := box.recoverReplies(ctx, owner); err != nil {
		t.Fatal(err)
	}
	reply.ClaudeHandoff = true
	if err := box.receiveReply(ctx, owner, reply); err != nil {
		t.Fatal(err)
	}
	if got, err := box.startReply(ctx, owner); err != nil || got != nil {
		t.Fatalf("retry ran before the deferral was acknowledged: %+v %v", got, err)
	}
	flush(box, "reply_result", protocol.ReplyWaitingTerminal)
	if err := box.receiveReply(ctx, owner, reply); err != nil {
		t.Fatal(err)
	}
	flush(box, "reply_received", "")
	if got, err := box.startReply(ctx, owner); err != nil || got == nil || !got.ClaudeHandoff || got.ID != reply.ID || got.Text != reply.Text {
		t.Fatalf("unexpected retry payload: %+v %v", got, err)
	}
}
