package worker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestCompressedCodexHistory(t *testing.T) {
	ctx := context.Background()
	home, project := t.TempDir(), t.TempDir()
	cfg := Config{CodexHome: home, ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	path := testRollout(t, home, "compressed-history", project)
	now := time.Now().Add(-time.Hour)
	for range 260 {
		writeRollout(t, path, now, "response_item", assistantMessage("past response"))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	if err := os.WriteFile(path+".zst", encoder.EncodeAll(raw, nil), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(filepath.Join(t.TempDir(), "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	w := taskWorker{ctx: ctx, outbox: box, wake: make(chan struct{}, 1)}
	for _, want := range []int{260, 0} {
		if err := w.scanRollouts(cfg, &rolloutDiscovery{}); err != nil {
			t.Fatal(err)
		}
		var got int
		if err := box.db.QueryRow("SELECT count(*) FROM outbox WHERE json_extract(body,'$.text')='past response'").Scan(&got); err != nil || got != want {
			t.Fatalf("got %d responses, want %d: %v", got, want, err)
		}
		if _, err := box.db.Exec("DELETE FROM outbox"); err != nil {
			t.Fatal(err)
		}
	}
}
