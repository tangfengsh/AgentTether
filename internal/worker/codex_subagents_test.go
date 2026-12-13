package worker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestBackfillCodexSubagentWithoutReplayingMessages(t *testing.T) {
	ctx := context.Background()
	rootPath := t.TempDir()
	workspace := t.TempDir()
	const name = "rollout-child.jsonl"
	path := filepath.Join(rootPath, name)
	now := time.Now()
	writeRollout(t, path, now, "session_meta", map[string]any{
		"id": "child", "cwd": workspace, "originator": "agenttether", "thread_source": "subagent", "parent_thread_id": "parent",
		"agent_nickname": "Review helper",
	})
	writeRollout(t, path, now.Add(time.Millisecond), "response_item", assistantMessage("An already synced child message."))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	box, err := openOutbox(filepath.Join(t.TempDir(), "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	const scope = "existing-policy"
	key := path + "\x00" + scope
	if err := box.checkpoint(ctx, observationCursor{Path: key, NativeID: "child", CWD: workspace, Offset: info.Size()}, nil); err != nil {
		t.Fatal(err)
	}
	worker := &taskWorker{ctx: ctx, outbox: box}
	cfg := Config{ObserveSince: 1, ObserveAllAgentSessions: true}
	for range 2 {
		if err := worker.readRollout(root, name, cfg, 0, scope, nil); err != nil {
			t.Fatal(err)
		}
	}
	events, _, _, err := box.batch(ctx)
	if err != nil || len(events) != 1 || events[0].Tool != protocol.CodexSubagentTool ||
		events[0].ToolTarget != "parent" || events[0].NativeSessionID != "child" || events[0].Text != "Review helper" {
		t.Fatalf("expected only the relationship for the cached child, got %+v, %v", events, err)
	}
}
