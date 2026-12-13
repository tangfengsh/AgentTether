package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func writeAgentFixtureLine(t *testing.T, path string, record any) {
	t.Helper()
	line, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	appendRollout(t, path, append(line, '\n'))
}

func writeClaudeQuestionFixture(t *testing.T, path, cwd, id string, at time.Time, questions []protocol.Question) {
	t.Helper()
	writeAgentFixtureLine(t, path, map[string]any{"type": "assistant", "timestamp": at, "cwd": cwd,
		"message": map[string]any{"role": "assistant", "stop_reason": "tool_use", "content": []any{
			map[string]any{"type": "tool_use", "name": protocol.ClaudeQuestionTool, "id": id, "input": map[string]any{"questions": questions}},
		}}})
}

func TestClaudeQuestionsBackfillAndCloseAcrossScans(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	box, err := openOutbox(filepath.Join(dir, "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	w := &taskWorker{ctx: ctx, outbox: box}
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const file = "question-fixture.jsonl"
	const toolID = "toolu_question_fixture"
	path := filepath.Join(dir, file)
	at := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	writeAgentFixtureLine(t, path, map[string]any{"type": "user", "timestamp": at, "cwd": dir,
		"message": map[string]any{"role": "user", "content": "Already synchronized"}})
	writeClaudeQuestionFixture(t, path, dir, toolID, at.Add(time.Millisecond), []protocol.Question{
		{Question: "How should the change be tested?", Header: "Tests", Options: []protocol.QuestionOption{
			{Label: "Integration", Description: "Run the fixture end to end"}, {Label: "Unit"},
		}},
	})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	previous := observationCursor{Path: path + "\x00" + protocol.AgentClaudeCode + "\x00fixture",
		NativeID: agentTranscriptID(protocol.AgentClaudeCode, "question-fixture"), Offset: info.Size(), CWD: dir}
	if err := box.checkpoint(ctx, previous, nil); err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		if err := w.readAgentTranscript(cfg, protocol.AgentClaudeCode, root, file, "fixture", nil); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	events, through, _, err := box.batch(ctx)
	if err != nil || len(events) != 1 || events[0].Kind != "approval" || events[0].ApprovalID != toolID ||
		len(events[0].Questions) != 1 || events[0].Questions[0].Options[0].Description != "Run the fixture end to end" ||
		events[0].ExpiresAt != at.Add(time.Millisecond+protocol.ObservedQuestionWindow).UnixMilli() {
		t.Fatalf("expected only the backfilled question: %+v %v", events, err)
	}
	if err := box.acknowledge(ctx, through); err != nil {
		t.Fatal(err)
	}
	writeAgentFixtureLine(t, path, map[string]any{"type": "user", "timestamp": at.Add(time.Second),
		"message": map[string]any{"role": "user", "content": []map[string]any{
			{"type": "tool_result", "tool_use_id": toolID, "is_error": true, "content": "Original terminal result"},
		}}})
	scan()
	scan()
	events, _, _, err = box.batch(ctx)
	if err != nil || len(events) != 1 || events[0].Kind != "local_approval_resolved" || events[0].ApprovalID != toolID ||
		events[0].Success || events[0].Text != "" || events[0].NativeSessionID != previous.NativeID {
		t.Fatalf("expected a single matching closure after the cursor resumed: %+v %v", events, err)
	}
}

func TestClaudeTranscriptDetectsEndedLocalTurn(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	box, err := openOutbox(filepath.Join(dir, "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	w := &taskWorker{ctx: ctx, outbox: box}
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	const nativeSession = "811fd5ac-232a-4321-9340-25f6915b4201"
	filename := nativeSession + ".jsonl"
	path := filepath.Join(dir, filename)
	ref := agentTranscriptID(protocol.AgentClaudeCode, nativeSession)
	at := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	writePrompt := func(at time.Time) {
		t.Helper()
		writeAgentFixtureLine(t, path, map[string]any{"type": "user", "entrypoint": "cli", "timestamp": at,
			"cwd": dir, "message": map[string]any{"role": "user", "content": "Review the fixture."}})
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	writePrompt(at)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	previous := observationCursor{Path: path + "\x00" + protocol.AgentClaudeCode + "\x00fixture\x00questions-v1",
		NativeID: ref, Offset: info.Size(), CWD: dir}
	if err := box.checkpoint(ctx, previous, nil); err != nil {
		t.Fatal(err)
	}
	scan := func(activity *claudeActivity) []protocol.Event {
		t.Helper()
		if err := w.readAgentTranscript(cfg, protocol.AgentClaudeCode, root, filename, "fixture", activity); err != nil {
			t.Fatal(err)
		}
		events, through, _, err := box.batch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := box.acknowledge(ctx, through); err != nil {
			t.Fatal(err)
		}
		return events
	}
	checked := at.Add(30 * time.Second)
	busy := &claudeActivity{checkedAt: checked, sessions: map[string]claudeLocalSession{nativeSession: {Status: "busy"}}}
	if events := scan(busy); len(events) != 0 {
		t.Fatalf("an active turn or synchronized history was replayed: %+v", events)
	}
	if events := scan(nil); len(events) != 0 {
		t.Fatalf("an unavailable native status ended a turn: %+v", events)
	}
	exited := &claudeActivity{checkedAt: checked}
	w.activeTextReplies.Store(ref, struct{}{})
	if events := scan(exited); len(events) != 0 {
		t.Fatalf("a Worker-owned reply was interrupted: %+v", events)
	}
	w.activeTextReplies.Delete(ref)
	events := scan(exited)
	if len(events) != 1 || events[0].NativeSessionID != ref || events[0].Kind != "interrupted" ||
		events[0].CreatedAt != at.UnixMilli()+1 {
		t.Fatalf("expected one interruption in the original session: %+v", events)
	}
	if events := scan(exited); len(events) != 0 {
		t.Fatalf("the interruption was replayed: %+v", events)
	}
	writePrompt(checked.Add(time.Second))
	if events := scan(exited); len(events) != 2 || events[0].Kind != "running" || events[1].Kind != "user_message" {
		t.Fatalf("a prior status snapshot overrode a newer turn: %+v", events)
	}
	idle := &claudeActivity{checkedAt: checked.Add(10 * time.Second), sessions: map[string]claudeLocalSession{nativeSession: {Status: "idle"}}}
	if events := scan(idle); len(events) != 1 || events[0].Kind != "local_turn_resolved" {
		t.Fatalf("the open terminal returned to idle without closing its turn: %+v", events)
	}
}

func TestWorkBuddyTranscriptsWithNoAuthorizedWorkspaces(t *testing.T) {
	dir := t.TempDir()
	box, err := openOutbox(filepath.Join(dir, "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	ctx := context.Background()
	w := &taskWorker{ctx: ctx, outbox: box}
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	project := filepath.Join(dir, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "example.jsonl")
	previous := time.Now().Add(-time.Hour).UnixMilli()
	writeAgentFixtureLine(t, path, map[string]any{"type": "message", "role": "user", "timestamp": previous, "cwd": dir,
		"content": "Check the report."})
	writeAgentFixtureLine(t, path, map[string]any{"type": "reasoning", "timestamp": previous, "text": "private reasoning"})
	writeAgentFixtureLine(t, path, map[string]any{"type": "function_call", "timestamp": previous, "name": "Read",
		"arguments": "unshared tool parameters"})
	source := transcriptSource{protocol.AgentWorkBuddy, dir}
	if err := w.scanAgentTranscripts(cfg, source, nil); err != nil {
		t.Fatal(err)
	}
	events, through, _, err := box.batch(ctx)
	if err != nil || len(events) != 4 {
		t.Fatalf("unexpected event count %d: %v", len(events), err)
	}
	for _, event := range events {
		if event.Agent != protocol.AgentWorkBuddy || event.ProjectID != protocol.AllAgentSessionsID || event.CreatedAt != previous ||
			strings.Contains(event.Text, "private") || strings.Contains(event.Text, "parameters") {
			t.Fatalf("unexpected transcript projection: %+v", event)
		}
	}
	if err := box.acknowledge(ctx, through); err != nil {
		t.Fatal(err)
	}
	writeAgentFixtureLine(t, path, map[string]any{"type": "message", "role": "assistant", "timestamp": time.Now(),
		"content": "The report is ready."})
	if err := w.scanAgentTranscripts(cfg, source, nil); err != nil {
		t.Fatal(err)
	}
	next, _, _, err := box.batch(ctx)
	if err != nil || len(next) != 1 || next[0].Text != "The report is ready." || next[0].NativeSessionID != events[0].NativeSessionID {
		t.Fatalf("appended transcript did not appear once in the same session: %+v %v", next, err)
	}
}

func TestTraeReadOnlyTranscript(t *testing.T) {
	dir := t.TempDir()
	box, err := openOutbox(filepath.Join(dir, "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	path := filepath.Join(dir, "state.vscdb")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO ItemTable VALUES ('memento/icube-ai-agent-storage', ?)`,
		`{"list":[{"sessionId":"left-pad","createdAt":1700000000000,"messages":[{"role":"user","content":"Check the code."},{"role":"assistant","content":"","agentTaskContent":{"proposal":"I found the problem.","guideline":{"planItems":[{"thought":"private reasoning"}]}}}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	w := &taskWorker{ctx: ctx, outbox: box}
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	for range 2 {
		if err := w.readTraeDB(cfg, path); err != nil {
			t.Fatal(err)
		}
	}
	events, _, _, err := box.batch(ctx)
	if err != nil || len(events) != 2 {
		t.Fatalf("unexpected TRAE events: %+v (%v)", events, err)
	}
	if events[0].Agent != protocol.AgentTrae || events[0].ProjectID != protocol.AllAgentSessionsID ||
		events[0].Kind != "user_message" || events[0].CreatedAt != 1700000000000 ||
		events[1].Text != "I found the problem." || events[1].Kind != "output" ||
		events[0].NativeSessionID != events[1].NativeSessionID {
		t.Fatalf("unexpected TRAE messages: %+v", events)
	}
}

func TestTranscriptToolDetails(t *testing.T) {
	events := transcriptEvents(protocol.AgentClaudeCode, transcriptRecord{
		Type:    "assistant",
		Content: json.RawMessage(`[{"type":"tool_use","name":"Bash","input":{"command":"go test ./...","other":"internal fields"}},{"type":"tool_use","name":"Edit","input":{"file_path":"/work/main.go","new_string":"large edit"}}]`),
	})
	if len(events) != 2 || events[0].Text != "commandExecution unknown go test ./..." ||
		events[1].Text != "fileChange unknown /work/main.go" {
		t.Fatalf("unexpected tool activity: %+v", events)
	}
}

func TestClaudeCompletionExcludesThinkingBlocks(t *testing.T) {
	for _, tt := range []struct {
		name, content string
		want          int
	}{
		{"thinking", `[{"type":"thinking","thinking":"private"}]`, 0},
		{"redacted thinking", `[{"type":"redacted_thinking"}]`, 0},
		{"visible answer", `[{"type":"text","text":"Finished."}]`, 2},
		{"empty response", `[]`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var record transcriptRecord
			record.Type = "assistant"
			record.Message.StopReason = "end_turn"
			record.Message.Content = json.RawMessage(tt.content)
			events := transcriptEvents(protocol.AgentClaudeCode, record)
			if len(events) != tt.want || (tt.want > 0 && events[len(events)-1].Kind != "turn_completed") {
				t.Fatalf("unexpected events: %+v", events)
			}
		})
	}
}

func TestClaudeExitDoesNotStartATurn(t *testing.T) {
	var record transcriptRecord
	if err := json.Unmarshal([]byte(`{"type":"user","message":{"content":"<command-name>/exit</command-name><command-message>exit</command-message>"}}`), &record); err != nil {
		t.Fatal(err)
	}
	events := transcriptEvents(protocol.AgentClaudeCode, record)
	if len(events) != 1 || events[0].Kind != "session_ended" {
		t.Fatalf("exit produced %+v", events)
	}
}
