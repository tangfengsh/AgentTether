package hub

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestPairedToolReplayUsesExistingEventKey(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.com", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	if _, err := openReplica(ctx, h.db, protocol.Token(), protocol.HomeHub); err != nil {
		t.Fatal(err)
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	device := protocol.Token()
	if _, err := tx.Exec(`INSERT INTO devices(id,name,platform,public_key,projects)
		VALUES(?,'Fixture','windows',zeroblob(32),'[{"id":"demo"}]')`, device); err != nil {
		t.Fatal(err)
	}
	event := protocol.Event{ID: "event-one", NativeSessionID: "thread-one", ProjectID: "demo",
		Agent: protocol.AgentCodex, Kind: "tool", Tool: "commandExecution"}
	save := func() {
		t.Helper()
		if err := acceptWorkerEventMode(ctx, tx, device, event, true); err != nil {
			t.Fatal(err)
		}
	}
	save()
	event.Text, event.Tool, event.ToolTarget = "tool output", "readFile", "fixture.txt"
	save()
	event.Text, event.ToolTarget = "duplicate", "wrong"
	save()
	session := protocol.SessionID(device, "manual", event.NativeSessionID)
	var count int
	var body, target string
	err = tx.QueryRow(`SELECT COUNT(*), json_extract(body,'$.text'), json_extract(body,'$.toolTarget')
		FROM observed_events WHERE session_id=?`, session).Scan(&count, &body, &target)
	if err != nil || count != 1 || body != "tool output" || target != "fixture.txt" {
		t.Fatalf("replay changed the wrong event: %d %q %q %v", count, body, target, err)
	}
	rows, err := tx.Query("EXPLAIN QUERY PLAN "+replayPairedToolSQL, event.Text, event.ToolTarget, event.Tool, session, event.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err = rows.Err(); err != nil || !strings.Contains(strings.Join(plan, "\n"), "SEARCH observed_events USING INDEX observed_events_cluster_key") {
		t.Fatalf("expected direct replay lookup: %v %v", plan, err)
	}
}

func TestRecentSessionsPerDeviceAndScopedHistory(t *testing.T) {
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
	projects, err := encodeProjects([]protocol.Project{{ID: protocol.AllAgentSessionsID, Name: "Local sessions", ObserveOnly: true, CodexReplies: true}})
	if err != nil {
		t.Fatal(err)
	}
	mac, windows := protocol.Token(), protocol.Token()
	for id, name := range map[string]string{mac: "Mac mini", windows: "Windows PC"} {
		if _, err := tx.Exec("INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,?,X'00',?)",
			id, name, "darwin", string(projects)); err != nil {
			t.Fatal(err)
		}
	}
	add := func(device, reference, agent, kind, body string, at int64) {
		t.Helper()
		if err := applyObservedEvent(ctx, tx, device, protocol.Event{
			NativeSessionID: reference, ProjectID: protocol.AllAgentSessionsID, Workspace: "shared-project",
			Agent: agent, Kind: kind, CreatedAt: at, Text: body,
		}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	for i := range 252 {
		agent := protocol.AgentCodex
		if i%2 == 0 {
			agent = protocol.AgentWorkBuddy
		}
		add(windows, fmt.Sprintf("win-%03d", i), agent, "user_message", fmt.Sprintf("Question from Windows %03d", i), now+int64(i))
	}
	add(windows, "old-trae", protocol.AgentTrae, "user_message", "An older TRAE session.", now-10)
	add(windows, "win-001", protocol.AgentCodex, "output", "A response to the first question.", now+2)
	add(mac, "old-mac", protocol.AgentClaudeCode, "running", "", now-4)
	add(mac, "new-mac", protocol.AgentCodex, "user_message", "Question from Mac", now-3)
	tool := protocol.Event{ID: "existing-tool", NativeSessionID: "old-mac", ProjectID: protocol.AllAgentSessionsID,
		Agent: protocol.AgentClaudeCode, Kind: "tool", Tool: "commandExecution", CreatedAt: now - 4}
	if err := acceptWorkerEvent(ctx, tx, mac, tool); err != nil {
		t.Fatal(err)
	}
	tool.Text = "commandExecution unknown go test ./..."
	if err := acceptWorkerEvent(ctx, tx, mac, tool); err != nil {
		t.Fatal(err)
	}
	var detail string
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*),MAX(json_extract(body,'$.text')) FROM observed_events
		WHERE json_extract(body,'$.id')=?`, tool.ID).Scan(&count, &detail); err != nil || count != 1 || detail != tool.Text {
		t.Fatalf("tool replay failed: %d %q %v", count, detail, err)
	}
	tool.Tool, tool.ToolTarget = "searchCode", "fixture"
	if err := acceptWorkerEvent(ctx, tx, mac, tool); err != nil {
		t.Fatal(err)
	}
	var name, target string
	if err := tx.QueryRow(`SELECT COUNT(*),MAX(json_extract(body,'$.tool')),MAX(json_extract(body,'$.toolTarget'))
		FROM observed_events WHERE json_extract(body,'$.id')=?`, tool.ID).Scan(&count, &name, &target); err != nil ||
		count != 1 || name != tool.Tool || target != tool.ToolTarget {
		t.Fatalf("tool classification replay failed: %d %q %q %v", count, name, target, err)
	}
	if _, err := tx.Exec(`INSERT INTO tasks(id,device_id,project_id,prompt,status,created_at,updated_at)
		VALUES('test-remote',?,'work','Review the remote task','completed',?,?)`, windows, now, now+253); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	read := func(query string) []protocol.Session {
		t.Helper()
		response := httptest.NewRecorder()
		h.sessions(response, httptest.NewRequest("GET", "/v1/app/sessions"+query, nil))
		var items []protocol.Session
		if err := json.Unmarshal(response.Body.Bytes(), &items); response.Code != 200 || err != nil {
			t.Fatalf("sessions HTTP %d: %v", response.Code, err)
		}
		return items
	}
	for _, space := range []string{"", "&space=default", "&space=space-other"} {
		first := read("?limit=11&excludeManaged=1" + space)
		ref := read("?limit=12&excludeManaged=1" + space)
		if !reflect.DeepEqual(first, ref[:min(11, len(ref))]) {
			t.Fatalf("first conversation page differs for %q", space)
		}
	}
	catalog := httptest.NewRecorder()
	h.sessionAgents(catalog, httptest.NewRequest("GET", "/v1/app/session-agents", nil))
	var agents map[string][]string
	if err := json.Unmarshal(catalog.Body.Bytes(), &agents); err != nil || catalog.Code != 200 ||
		fmt.Sprint(agents[windows]) != "[codex trae workbuddy]" || fmt.Sprint(agents[mac]) != "[claude-code codex]" {
		t.Fatalf("unexpected device agents: %s (%v)", catalog.Body, err)
	}
	if items := read("?agent=trae"); len(items) != 1 || items[0].Reference != "old-trae" || items[0].CanReply {
		t.Fatalf("unexpected TRAE history: %+v", items)
	}
	recent := read("?view=recent")
	if len(recent) != 12 || recent[0].Source != "managed" || recent[0].Title != "Review the remote task" ||
		recent[10].Reference != "new-mac" || recent[11].Reference != "old-mac" || recent[11].Status != "running" {
		t.Fatalf("unexpected recent sessions: %+v", recent)
	}
	for i, item := range recent {
		if (i < 10 && item.DeviceID != windows) || (i > 0 && item.UpdatedAt > recent[i-1].UpdatedAt) {
			t.Fatal("recent sessions must combine a per-device limit with a global chronological order")
		}
	}
	filter := "?deviceId=" + windows + "&agent=codex&limit=2"
	first := read(filter)
	if len(first) != 2 || first[0].Source != "managed" || first[1].Reference != "win-251" {
		t.Fatalf("unexpected filtered sessions: %+v", first)
	}
	more := read(filter + fmt.Sprintf("&before=%d.%s", first[1].UpdatedAt, first[1].ID))
	if len(more) != 2 || more[0].Reference != "win-249" || more[1].Reference != "win-247" {
		t.Fatalf("unexpected filtered page: %+v", more)
	}
	older := read(filter + "&q=Question%20from%20Windows%20001")
	if len(older) != 1 || older[0].Title != "Question from Windows 001" || older[0].Preview != "A response to the first question." {
		t.Fatalf("search should reach older history using the first question as the title: %+v", older)
	}
	request := httptest.NewRequest("GET", "/v1/app/sessions/"+older[0].ID, nil)
	request.SetPathValue("id", older[0].ID)
	response := httptest.NewRecorder()
	h.sessionSummary(response, request)
	var summary protocol.Session
	if err := json.Unmarshal(response.Body.Bytes(), &summary); response.Code != 200 || err != nil || summary != older[0] || !summary.CanReply {
		t.Fatalf("historical session summary HTTP %d: %+v, %v", response.Code, summary, err)
	}
}

func TestSessionsPageAcrossDevicesAndAgents(t *testing.T) {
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
	projects, err := encodeProjects([]protocol.Project{
		{ID: protocol.AllAgentSessionsID, Name: "Agent sessions", ObserveOnly: true, CodexReplies: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range []string{"mac", "windows"} {
		if _, err := tx.Exec("INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,?,X'00',?)",
			device, device, "darwin", string(projects)); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	for i := range 253 {
		device, agent := "mac", protocol.AgentCodex
		if i%2 == 0 {
			device, agent = "windows", protocol.AgentWorkBuddy
		}
		if err := applyObservedEvent(ctx, tx, device, protocol.Event{
			NativeSessionID: fmt.Sprintf("session-%d", i), ProjectID: protocol.AllAgentSessionsID,
			Agent: agent, Kind: "user_message", CreatedAt: now + int64(i/2), Text: "project activity",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	readPage := func(suffix string) []protocol.Session {
		t.Helper()
		res := httptest.NewRecorder()
		h.sessions(res, httptest.NewRequest("GET", "/v1/app/sessions"+suffix, nil))
		var page []protocol.Session
		if err := json.Unmarshal(res.Body.Bytes(), &page); res.Code != 200 || err != nil {
			t.Fatalf("sessions HTTP %d: %v", res.Code, err)
		}
		return page
	}
	recent := readPage("")
	if len(recent) != 250 || recent[0].Agent != protocol.AgentWorkBuddy || recent[0].DeviceID != "windows" || recent[0].CanReply {
		t.Fatalf("first page did not start with the newest Windows Agent session")
	}
	last := recent[len(recent)-1]
	older := readPage(fmt.Sprintf("?before=%d.%s", last.UpdatedAt, last.ID))
	if len(older) != 3 {
		t.Fatalf("expected 3 earlier sessions, got %d", len(older))
	}
	seen := make(map[string]bool)
	all := append(recent, older...)
	for i, item := range all {
		if seen[item.ID] || (i > 0 && item.UpdatedAt > all[i-1].UpdatedAt) {
			t.Fatal("duplicate or unsorted conversation across page boundary")
		}
		seen[item.ID] = true
	}
}

func TestSessionRepliesFollowProjectGrant(t *testing.T) {
	db, err := openStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES('worker','Worker','darwin',X'00')"); err != nil {
		t.Fatal(err)
	}
	project := protocol.Project{ID: "work", Name: "Work", ObserveOnly: true, CodexReplies: true}
	legacy := protocol.Project{ID: "work", Name: "Work", CodexThreads: []string{"original"}}
	blocked := project
	blocked.BlockedCodexThreads = []string{"original"}
	for _, tc := range []struct {
		name, thread, workspace string
		project                 protocol.Project
		revoked, want           bool
	}{
		{"existing thread", "original", "work", project, false, true},
		{"new thread", "new", "work", project, false, true},
		{"different project", "original", "other", project, false, false},
		{"revoked device", "original", "work", project, true, false},
		{"blocked thread", "original", "work", blocked, false, false},
		{"older Worker grant", "original", "work", legacy, false, true},
		{"older Worker without grant", "new", "work", legacy, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projects, err := encodeProjects([]protocol.Project{tc.project})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE devices SET projects=?,revoked=?", string(projects), tc.revoked); err != nil {
				t.Fatal(err)
			}
			var allowed bool
			if err := db.QueryRow(`WITH s(id,device_id,project_id,native_id) AS (VALUES('session','worker',?,?)) SELECT `+
				sessionReplyGranted+" FROM s", tc.workspace, tc.thread).Scan(&allowed); err != nil || allowed != tc.want {
				t.Fatalf("reply grant = %t, want %t, query error = %v", allowed, tc.want, err)
			}
		})
	}
}

func TestWorkerReplayReceiptPersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hub.db")
	origin, admin := "https://hub.example.com", protocol.Token()
	h, err := New(path, origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	device := protocol.DeviceID(pub)
	_, err = h.db.ExecContext(ctx, "INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,?,?,?)",
		device, "Worker", "darwin", pub, `[{"id":"work","name":"Work"}]`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	_, err = h.db.ExecContext(ctx, "INSERT INTO tasks("+taskColumns+") VALUES(?,?,?,?,?,?,?)", "task", device, "work", "test", "dispatching", now, now)
	if err != nil {
		t.Fatal(err)
	}
	batch := []protocol.Event{
		{ID: "receipt-claimed", TaskID: "task", Kind: "claimed", CreatedAt: now},
		{ID: "receipt-manual", NativeSessionID: "manual", ProjectID: "work", Kind: "output", Text: "durably acknowledged", CreatedAt: now},
	}
	apply := func(server *Server) {
		t.Helper()
		tx, err := server.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, e := range batch {
			if err := acceptWorkerEvent(ctx, tx, device, e); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	apply(h)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	h, err = New(path, origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	apply(h) // the Worker lost the response and sends the same batch again
	var status string
	if err := h.db.QueryRow("SELECT status FROM tasks WHERE id='task'").Scan(&status); err != nil || status != "claimed" {
		t.Fatalf("in-flight task not preserved on restart: %s %v", status, err)
	}
	for _, table := range []string{"observed_events", "task_events"} {
		var count int
		if err := h.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("duplicate or lost event in %s: %d %v", table, count, err)
		}
	}
}

func TestClaudeLocalExitDoesNotPolluteSessionList(t *testing.T) {
	ctx := context.Background()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	device := protocol.Token()
	if _, err := tx.Exec("INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,'Mac','darwin',X'00',?)",
		device, `[{"id":"work","name":"Work"}]`); err != nil {
		t.Fatal(err)
	}
	add := func(thread, kind, body string, when int64) {
		t.Helper()
		err := applyObservedEvent(ctx, tx, device, protocol.Event{
			Agent: protocol.AgentClaudeCode, NativeSessionID: thread, ProjectID: "work", Kind: kind, Text: body, CreatedAt: when,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	add("prior-chat", "user_message", "Actual question", now-2)
	add("prior-chat", "output", "Actual answer", now-1)
	for _, thread := range []string{"prior-chat", "exit-only"} {
		add(thread, "running", "", now)
		add(thread, "user_message", "<command-name>/exit</command-name><command-message>exit</command-message>", now)
	}
	add("new-exit-only", "session_ended", "", now)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	h.sessions(response, httptest.NewRequest("GET", "/v1/app/sessions?view=recent", nil))
	var sessions []protocol.Session
	if err := json.Unmarshal(response.Body.Bytes(), &sessions); response.Code != 200 || err != nil {
		t.Fatalf("sessions HTTP %d: %v", response.Code, err)
	}
	if len(sessions) != 1 || sessions[0].Status != "ended" || sessions[0].Title != "Actual question" || sessions[0].Preview != "Actual answer" {
		t.Fatalf("unexpected sessions: %+v", sessions)
	}
}

func TestRecentPageEventIndexes(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.com", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	// Exercise the planner without ANALYZE statistics, as on a new replica.
	rows, err := h.overviewReader().QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+firstPageSQL, "default", 11)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	wanted := map[string]int{"observed_codex_subagent_session": 1, "observed_turn_status": 1, "observed_event_recent_messages": 3}
	workflowLookup := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "SEARCH child USING INDEX workflow_previous") {
			workflowLookup = true
		}
		for index := range wanted {
			if strings.HasPrefix(detail, "SEARCH ") && strings.Contains(detail, "INDEX "+index+" (session_id=?") {
				wanted[index]--
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !workflowLookup {
		t.Error("workflow revisions must use workflow_previous instead of scanning child requests")
	}
	for index, n := range wanted {
		if n > 0 {
			t.Errorf("missing %d indexed searches on %s", n, index)
		}
	}
}
