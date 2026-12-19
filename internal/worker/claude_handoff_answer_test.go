package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestClaudeHandoffRequiresOneWaitingQuestion(t *testing.T) {
	const id = "a4dc331b-7fc9-49ff-aad4-2b24cfb0353d"
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	cwd := t.TempDir()
	cursor := observationCursor{NativeID: agentTranscriptID(protocol.AgentClaudeCode, id), CWD: cwd,
		Claude: &claudeTranscriptState{Running: true, Turn: "50:123", Questions: map[string]bool{"toolu_check": true}}}
	session := claudeLocalSession{SessionID: id, ID: "fixture", Kind: "background", CWD: cwd, Status: "waiting", PID: 200, StartedAt: 123}
	w := &taskWorker{}
	report := func() []protocol.ClaudeQuestionTarget {
		activity := &claudeActivity{sessions: map[string]claudeLocalSession{id: session}}
		w.observeClaudeStop(cfg, activity, cursor, id)
		return activity.questions
	}
	expected := protocol.ClaudeQuestionTarget{
		ThreadID: cursor.NativeID, ProjectID: protocol.AllAgentSessionsID, ApprovalID: "toolu_check",
		TurnID: claudeStopTurnID(id, session, cursor.Claude.Turn), Handoff: true,
	}
	if targets := report(); len(targets) != 1 || targets[0] != expected {
		t.Fatalf("wrong handoff target: %+v", targets)
	}
	session.Status = "busy"
	if len(report()) != 0 {
		t.Fatal("a busy terminal offered a handoff")
	}
	session.Status = "waiting"
	w.activeTextReplies.Store(cursor.NativeID, struct{}{})
	if len(report()) != 0 {
		t.Fatal("a Worker-owned reply offered a handoff")
	}
	w.activeTextReplies.Delete(cursor.NativeID)
	cursor.Claude.Questions["toolu_other"] = true
	if len(report()) != 0 {
		t.Fatal("an ambiguous pending question offered a handoff")
	}
	delete(cursor.Claude.Questions, "toolu_other")
	cursor.Claude.observe("cli", 80, protocol.Event{Kind: "running", CreatedAt: 444})
	if len(report()) != 0 {
		t.Fatal("an old question was applied to a new turn")
	}
}

func TestClaudeHandoffRechecksLocalQuestion(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	box, err := openOutbox(filepath.Join(dir, "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	w := &taskWorker{ctx: ctx, outbox: box}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const id, question = "ab03f4c3-41de-48a1-bf1a-39133c70b661", "toolu_fixture"
	name := id + ".jsonl"
	path := filepath.Join(dir, name)
	at := time.Now().Add(-time.Minute)
	writeAgentFixtureLine(t, path, map[string]any{"type": "user", "timestamp": at, "cwd": dir, "entrypoint": "cli",
		"message": map[string]any{"role": "user", "content": "Check this fixture."}})
	questions := []protocol.Question{
		{Question: "Which mode?", Options: []protocol.QuestionOption{{Label: "First"}, {Label: "Second"}}},
	}
	writeAgentFixtureLine(t, path, map[string]any{"type": "assistant", "sessionId": id, "cwd": dir, "timestamp": at.Add(time.Second),
		"message": map[string]any{"role": "assistant", "stop_reason": "tool_use", "content": []map[string]any{
			{"type": "tool_use", "name": protocol.ClaudeQuestionTool, "id": question, "input": map[string]any{"questions": questions}},
		}}})
	if err := w.readAgentTranscript(cfg, protocol.AgentClaudeCode, root, name, transcriptScope(cfg), nil); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	target := claudeSessionTarget{id: id, cwd: dir, transcript: file}
	if _, err := w.currentClaudeTurn(ctx, cfg, target, question, 2); err == nil {
		t.Fatal("the pending question had only one answer")
	}
	original, err := w.currentClaudeTurn(ctx, cfg, target, question, 1)
	if err != nil || !original.Questions[question] {
		t.Fatalf("the pending question was not recognized: %+v %v", original, err)
	}
	// The regular transcript scanner has not yet seen this local answer.
	writeAgentFixtureLine(t, path, map[string]any{"type": "user", "timestamp": at.Add(2 * time.Second),
		"message": map[string]any{"role": "user", "content": []map[string]any{
			{"type": "tool_result", "tool_use_id": question, "content": "First"},
		}}})
	if current, err := w.currentClaudeTurn(ctx, cfg, target, question, 1); err == nil {
		t.Fatalf("the local answer did not supersede the stale cursor: %+v %v", current, err)
	}
}

func TestClaudeHandoffValidatesConsentAndLengthBeforeStop(t *testing.T) {
	cfg := Config{ObserveSince: time.Now().UnixMilli(), ObserveAllAgentSessions: true}
	decision := protocol.DesktopDecision{Decision: "claude_answer", ApprovalID: "toolu_check",
		Answers: []string{"First"}, ThreadID: "agent-fixture", ProjectID: protocol.AllAgentSessionsID,
		TurnID: "ct-fixture", ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	w := &taskWorker{}
	if err := w.handoffClaudeAnswer(context.Background(), cfg, decision); err == nil || !strings.Contains(err.Error(), "未授权") {
		t.Fatalf("missing consent did not prevent the stop: %v", err)
	}
	decision.ClaudeHandoff = true
	decision.Answers = []string{strings.Repeat("a", 4000), strings.Repeat("b", 4000)}
	if err := w.handoffClaudeAnswer(context.Background(), cfg, decision); err == nil || !strings.Contains(err.Error(), "回答过长") {
		t.Fatalf("the continuation would exceed the prompt limit: %v", err)
	}
}
