package hub

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestWorkflowBundleCrossesReplicaPages(t *testing.T) {
	ctx := t.Context()
	options := ClusterOptions{Node: protocol.OfficeHub, Key: protocol.Token(), WorkerIdentity: "https://office.test", HomeWorker: "https://home.test", HomeWeb: "https://home.test", OfficeWeb: "https://office.test"}
	makeHub := func(node, origin string) *Server {
		t.Helper()
		s, err := New(filepath.Join(t.TempDir(), "hub.db"), origin, protocol.Token())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		options.Node = node
		if err := s.ConfigureCluster(ctx, options); err != nil {
			t.Fatal(err)
		}
		return s
	}
	office := makeHub(protocol.OfficeHub, options.OfficeWeb)
	home := makeHub(protocol.HomeHub, options.HomeWeb)
	exchange := func(a, b *Server) bool {
		t.Helper()
		page, err := a.readReplicaExchange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(page)
		if err != nil || len(wire) > replicaLimit {
			t.Fatalf("replication frame %d, %v", len(wire), err)
		}
		if err := b.applyReplicaExchange(ctx, page); err != nil {
			t.Fatal(err)
		}
		if err := b.applyReplicaExchange(ctx, page); err != nil {
			t.Fatalf("duplicate page: %v", err)
		}
		return len(page.Changes) > 0
	}
	exchange(office, home)
	exchange(home, office)
	const run = "workflow-office-bundle"
	// The largest allowed bundle expands past the transport limit as one hex row.
	data := bytes.Repeat([]byte{0x17, 0xcc, 0x92, 0xee}, protocol.MaxWorkflowBundleSize/4)
	digest := sha256.Sum256(data)
	if _, err := office.db.ExecContext(ctx, `INSERT INTO workflow_runs(id,space_id,request,title,status,created_at,updated_at) VALUES(?, 'default','{}','test','running',1,1)`, run); err != nil {
		t.Fatal(err)
	}
	if _, err := office.db.ExecContext(ctx, "INSERT INTO workflow_bundles VALUES(?,?,?,?,?)", run, strings.Repeat("a", 40), strings.Repeat("b", 40), protocol.Encode(digest[:]), data); err != nil {
		t.Fatal(err)
	}
	tx, err := office.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := splitWorkflowBundle(ctx, tx, run); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	pages := 0
	for exchange(office, home) {
		pages++
		var parts, ready int
		if err := home.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM workflow_bundle_chunks),(SELECT count(*) FROM workflow_bundles)`).Scan(&parts, &ready); err != nil {
			t.Fatal(err)
		}
		if parts < protocol.MaxWorkflowBundleSize/workflowChunkBytes && ready != 0 {
			t.Fatal("partial artifact became readable")
		}
		exchange(home, office)
	}
	var restored []byte
	if err := home.db.QueryRowContext(ctx, "SELECT content FROM workflow_bundles WHERE run_id=?", run).Scan(&restored); err != nil || !bytes.Equal(data, restored) || pages < 2 {
		t.Fatalf("failed to restore %d bytes over %d pages: %v", len(restored), pages, err)
	}
}
