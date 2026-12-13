package hub

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
)

func TestCodexSubagentCatalog(t *testing.T) {
	ctx := context.Background()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for _, device := range []string{"worker", "other-worker"} {
		if _, err := h.db.Exec(`INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,'darwin',X'00')`, device, device); err != nil {
			t.Fatal(err)
		}
	}
	seed := func(device, thread string) string {
		t.Helper()
		id := protocol.SessionID(device, "manual", thread)
		if _, err := h.db.Exec(`INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at)
			VALUES(?,?,?,'work','idle',10)`, id, device, thread); err != nil {
			t.Fatal(err)
		}
		return id
	}
	root := seed("worker", "parent")
	child := seed("worker", "child")
	grandchild := seed("worker", "grandchild")
	seed("worker", "independent-fork")
	otherChild := seed("other-worker", "other-child")
	q := sessionQuery{recent: true, beforeAt: math.MaxInt64}
	if items, err := h.readSessions(ctx, q); err != nil || len(items) != 5 {
		t.Fatalf("expected cached rows before the metadata arrived: %+v %v", items, err)
	}
	for id, parent := range map[string]string{child: "parent", grandchild: "child", otherChild: "parent"} {
		body, err := json.Marshal(protocol.Event{Kind: "session_started", Tool: protocol.CodexSubagentTool, ToolTarget: parent})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`INSERT INTO observed_events(session_id,body) VALUES(?,?)`, id, string(body)); err != nil {
			t.Fatal(err)
		}
	}
	if items, err := h.readSessions(ctx, q); err != nil || len(items) != 2 {
		t.Fatalf("only the parent and independent fork belong in the catalog: %+v %v", items, err)
	}
	// The indexed homepage excludes children while direct links still resolve.
	page, err := h.readSessions(ctx, sessionQuery{excludeManaged: true, limit: 11, beforeAt: math.MaxInt64})
	if err != nil || len(page) != 2 {
		t.Fatalf("subagent leaked into recent sessions: %+v %v", page, err)
	}
	direct := httptest.NewRequest(http.MethodGet, "/sessions/"+child, nil)
	direct.SetPathValue("id", child)
	result := httptest.NewRecorder()
	h.sessionSummary(result, direct)
	var summary protocol.Session
	if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &summary) != nil || summary.ID != child {
		t.Fatalf("direct subagent summary: %d %s", result.Code, result.Body)
	}
	request := httptest.NewRequest(http.MethodGet, "/subagents", nil)
	request.SetPathValue("id", root)
	response := httptest.NewRecorder()
	h.sessionSubagents(response, request)
	var got []sessionSubagent
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil || len(got) != 2 {
		t.Fatalf("expected the direct child and grandchild: %d %s", response.Code, response.Body)
	}
	for _, item := range got {
		if item.ID != child && item.ID != grandchild {
			t.Fatalf("a session outside the parent's Worker or tree was included: %+v", item)
		}
	}
}
