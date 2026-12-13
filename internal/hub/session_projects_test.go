package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
)

func TestSessionProjectsAcrossDevices(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.com", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	mac, windows := protocol.Token(), protocol.Token()
	for _, device := range []string{mac, windows} {
		projects, err := encodeProjects([]protocol.Project{
			{ID: protocol.AllAgentSessionsID, Name: "All local sessions", ObserveOnly: true},
			{ID: protocol.DefaultWorkspaceID, Name: "Independent workspace"},
			{ID: "shared-id", Name: "Shared project", Location: "projects / Shared project"},
			{ID: "empty-id", Name: "Empty project"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,?,X'00',?)`, device, device, "darwin", string(projects)); err != nil {
			t.Fatal(err)
		}
	}
	add := func(device, id, project, workspace, agent string, at int64) {
		t.Helper()
		if err := applyObservedEvent(ctx, tx, device, protocol.Event{NativeSessionID: id, ProjectID: project,
			Workspace: workspace, Agent: agent, Kind: "user_message", Text: id, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	add(mac, "configured-title", "shared-id", "", protocol.AgentCodex, 10)
	add(mac, "newer-title", protocol.AllAgentSessionsID, "Shared project", protocol.AgentClaudeCode, 30)
	add(mac, "inside-module", "shared-id", "Child module", protocol.AgentCodex, 22)
	add(mac, "workbuddy-scratch", protocol.AllAgentSessionsID, "2026-11-16-18-10-54", protocol.AgentWorkBuddy, 40)
	add(windows, "windows-title", protocol.AllAgentSessionsID, "Shared project", protocol.AgentCodex, 20)
	add(windows, "other-title", protocol.AllAgentSessionsID, "Only in Windows history", protocol.AgentCodex, 15)
	if _, err := tx.Exec(`INSERT INTO tasks(id,device_id,project_id,prompt,status,created_at,updated_at)
		VALUES('independent-task',?,?,?,'completed',40,50)`, mac, protocol.DefaultWorkspaceID, "Independent task"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	h.sessionProjects(response, httptest.NewRequest("GET", "/v1/app/session-projects", nil))
	var groups []sessionProject
	if err := json.Unmarshal(response.Body.Bytes(), &groups); response.Code != 200 || err != nil {
		t.Fatalf("project HTTP %d: %v, %s", response.Code, err, response.Body)
	}
	if len(groups) != 7 || groups[0].Key != "id:shared-id" || groups[0].DeviceID != mac || groups[0].Count != 2 || groups[0].UpdatedAt != 30 ||
		groups[1].Key != "name:Child module" || groups[2].Key != "id:shared-id" || groups[2].DeviceID != windows || groups[2].Count != 1 ||
		groups[3].Name != "Only in Windows history" || groups[4].Count != 0 || groups[5].Count != 0 ||
		groups[6].Key != "standalone" || groups[6].Count != 2 {
		t.Fatalf("unexpected projects: %+v", groups)
	}
	response = httptest.NewRecorder()
	h.sessionProjects(response, httptest.NewRequest("GET", "/v1/app/session-projects?deviceId="+windows, nil))
	groups = nil
	if err := json.Unmarshal(response.Body.Bytes(), &groups); response.Code != 200 || err != nil || len(groups) != 3 || groups[0].DeviceID != windows {
		t.Fatalf("device filtering failed: %d %+v %v", response.Code, groups, err)
	}
	response = httptest.NewRecorder()
	h.sessions(response, httptest.NewRequest("GET", "/v1/app/sessions?project=id%3Ashared-id", nil))
	if response.Code != 400 {
		t.Fatalf("project filter must require a device, got %d", response.Code)
	}
	read := func(extra string) protocol.Session {
		t.Helper()
		params := url.Values{"deviceId": {mac}, "project": {"id:shared-id"}, "limit": {"1"}}
		response := httptest.NewRecorder()
		h.sessions(response, httptest.NewRequest("GET", "/v1/app/sessions?"+params.Encode()+extra, nil))
		var sessions []protocol.Session
		if err := json.Unmarshal(response.Body.Bytes(), &sessions); response.Code != 200 || err != nil || len(sessions) != 1 {
			t.Fatalf("unexpected project session page: %d %+v %v", response.Code, sessions, err)
		}
		return sessions[0]
	}
	first := read("")
	if first.Reference != "newer-title" || read(fmt.Sprintf("&before=%d.%s", first.UpdatedAt, first.ID)).Reference != "configured-title" ||
		read("&q=configured").Reference != "configured-title" {
		t.Fatalf("project ordering, pagination, or search failed: %+v", first)
	}
}
