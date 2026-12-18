package hub

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
)

func TestDispatchModelSelection(t *testing.T) {
	ctx := t.Context()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	device := protocol.Token()
	if _, err = h.db.Exec(`INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,'Mac','darwin',X'00','[{"id":"repo","name":"Repo"}]')`, device); err != nil {
		t.Fatal(err)
	}
	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := saveDispatchAgents(ctx, tx, device, &[]string{"codex", "claude-code"}); err != nil {
		t.Fatal(err)
	}
	if err := saveCodexModels(ctx, tx, device, []protocol.CodexModel{{ID: "fixture", Name: "Test", ReasoningEfforts: []string{"low", "high"}}}); err != nil {
		t.Fatal(err)
	}
	if err := saveWorkflowAgent(ctx, tx, device, &[]protocol.CodexModel{{ID: "sonnet[1m]", Name: "Sonnet"}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	create := func(id, agent, model, effort string, want int) {
		t.Helper()
		data, _ := json.Marshal(map[string]string{"id": id, "deviceId": device, "projectId": "repo", "agent": agent, "prompt": "verify", "model": model, "reasoningEffort": effort})
		w := httptest.NewRecorder()
		h.createTask(w, httptest.NewRequest("POST", "/v1/app/tasks", bytes.NewReader(data)))
		if w.Code != want {
			t.Fatalf("create %s: %d, want %d: %s", id, w.Code, want, w.Body.String())
		}
		var task protocol.Task
		if want < 300 && (json.Unmarshal(w.Body.Bytes(), &task) != nil || task.Model != model || task.ReasoningEffort != effort) {
			t.Fatalf("incorrect task: %s", w.Body.String())
		}
	}
	create("bad", "codex", "", "high", 400)
	create("bad", "claude-code", "sonnet[1m]", "high", 400)
	create("bad", "codex", "fixture", "ultra", 409)
	create("bad", "claude-code", "fixture", "", 409)
	create("code", "codex", "fixture", "high", 201)
	create("code", "codex", "fixture", "high", 200)
	create("code", "codex", "fixture", "low", 409)
	create("code", "codex", "", "", 409)
	tx, err = h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	msg := protocol.Message{TaskModels: true}
	job, err := takePairDispatch(ctx, tx, device, msg)
	if err != nil || job == nil || job.Model != "fixture" || job.ReasoningEffort != "high" {
		t.Fatalf("paired dispatch: %+v %v", job, err)
	}
	replay, err := takePairDispatch(ctx, tx, device, msg)
	if err != nil || replay == nil || *job != *replay {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	if err := setTaskStatus(ctx, tx, "code", "completed"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	create("claude", "claude-code", "sonnet[1m]", "", 201)
	tx, err = h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	job, err = takeSingleDispatch(ctx, tx, device, msg)
	if err != nil || job == nil || job.Model != "sonnet[1m]" || job.ReasoningEffort != "" {
		t.Fatalf("Claude dispatch: %+v %v", job, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	tx, err = h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if job, err = takeSingleDispatch(ctx, tx, device, protocol.Message{}); err != nil || job != nil {
		t.Fatalf("legacy worker received explicit model: %+v %v", job, err)
	}
}

func TestDispatchModelReceiptBeforeHistory(t *testing.T) {
	ctx := t.Context()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	device := protocol.Token()
	if _, err = h.db.Exec(`INSERT INTO devices(id,name,platform,public_key) VALUES(?,'Mac','darwin',X'00')`, device); err != nil {
		t.Fatal(err)
	}
	tx, err := h.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	job := protocol.Dispatch{TaskID: "portable", Agent: "codex", ProjectID: "repo", Prompt: "Check", Model: "fixture", ReasoningEffort: "high", CreatedAt: 1}
	receipts := []protocol.TaskReceipt{{Dispatch: job, State: "running", UpdatedAt: 2}}
	if err = prepareTaskReceipts(ctx, tx, device, receipts); err != nil {
		t.Fatal(err)
	}
	if err = reconcileTaskReceipts(ctx, tx, device, receipts); err != nil {
		t.Fatal(err)
	}
	replay, err := takePairDispatch(ctx, tx, device, protocol.Message{TaskModels: true})
	if err != nil || replay == nil || *replay != job {
		t.Fatalf("recovered dispatch: %+v %v", replay, err)
	}
	receipts[0].Dispatch.ReasoningEffort = "low"
	if err = prepareTaskReceipts(ctx, tx, device, receipts); err == nil {
		t.Fatal("accepted a mismatched reasoning effort")
	}
	if _, err = tx.Exec(`DELETE FROM task_events WHERE task_id=? AND json_extract(body,'$.kind')='queued'`, job.TaskID); err != nil {
		t.Fatal(err)
	}
	if replay, err = takePairDispatch(ctx, tx, device, protocol.Message{TaskModels: true}); err != nil || replay != nil {
		t.Fatalf("incomplete assignment was replayed: %+v %v", replay, err)
	}
}
