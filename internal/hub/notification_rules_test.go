package hub

import (
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestNotificationRulesPerLoginAndLocalOptIn(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	for _, login := range []string{"phone", "tablet"} {
		if _, err = h.db.ExecContext(ctx, "INSERT INTO app_sessions(id,token_hash,client,expires_at) VALUES(?,randomblob(32),'ios',0)", login); err != nil {
			t.Fatal(err)
		}
		if _, err = h.db.ExecContext(ctx, "INSERT INTO app_push_registrations(session_id,provider,address) VALUES(?,'apns',?)", login, login); err != nil {
			t.Fatal(err)
		}
	}
	manual := "s-" + protocol.Token()
	check := func(login, session, category string, want bool) {
		t.Helper()
		if muted, err := h.spacePushMuted(ctx, login, session, category); err != nil || muted != want {
			t.Fatalf("%s %s %s muted=%v err=%v, want %v", login, session, category, muted, err, want)
		}
	}
	save := func(rules string) {
		t.Helper()
		if _, err := h.db.ExecContext(ctx, `INSERT INTO app_space_views VALUES('phone','default',?) ON CONFLICT(session_id) DO UPDATE SET notifications=excluded.notifications`, rules); err != nil {
			t.Fatal(err)
		}
	}
	check("phone", manual, "completed", true)
	check("phone", manual, "question", false)
	check("phone", "t-task", "completed", false)
	save(`{"event-local":"on","event-failed":"off","event-question":"off"}`)
	check("phone", manual, "completed", false)
	check("tablet", manual, "completed", true)
	check("phone", manual, "failed", true)
	check("phone", manual, "approval", false)
	check("phone", manual, "question", true)
	check("phone", "t-task", "failed", true)
	check("tablet", "t-task", "failed", false)
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = enqueuePush(ctx, tx, protocol.Event{Kind: "completed", CreatedAt: time.Now().UnixMilli()}, manual); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var only string
	if err = h.db.QueryRowContext(ctx, `SELECT group_concat(r.session_id) FROM app_push_queue q JOIN app_push_registrations r ON q.registration_id=r.id`).Scan(&only); err != nil || only != "phone" {
		t.Fatalf("local events enqueued for %q: %v", only, err)
	}
	save(`{"event-local":"on","mute-` + manual + `":"off"}`)
	check("phone", manual, "approval", true)
	check("phone", manual, "completed", true)
	check("phone", "t-task", "approval", false)
	// A mute made after enqueue still applies at delivery time.
	if ok, err := h.deliverPush(ctx); err != nil || !ok {
		t.Fatalf("muted delivery %v: %v", ok, err)
	}
	save(`{"default":"off","event-local":"on","event-completed":"on"}`)
	check("phone", "t-task", "completed", true)
	check("phone", manual, "completed", true)
}
