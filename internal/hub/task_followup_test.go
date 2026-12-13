package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

func TestCompletedTaskFollowup(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "test.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	device := protocol.Token()
	parent := "original-task"
	original := "原问题" + strings.Repeat("说明", 1200)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := h.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO devices(id,name,platform,public_key,projects) VALUES(?,?,?,?,?)", device, "Test", "macOS", make([]byte, 32), `[{"id":"repo","name":"Repo"},{"id":"other","name":"Other"}]`)
	exec("INSERT INTO tasks("+taskColumns+") VALUES(?,?,?,?,?,?,?)", parent, device, "repo", original, "completed", 1, 2)
	for _, event := range []protocol.Event{
		{Kind: "output", Text: "unrelated early command output"},
		{Kind: "tool", Tool: "command"},
		{Kind: "output", Text: strings.Repeat("答复", 1400) + "最后"},
		{Kind: "output", Text: "一句。"},
		{Kind: "completed"},
	} {
		body, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO task_events(task_id,body) VALUES(?,?)", parent, string(body))
	}
	create := func(id, project, ask string, want int) protocol.Task {
		t.Helper()
		body, err := json.Marshal(map[string]string{"id": id, "projectId": project, "deviceId": device, "prompt": ask, "continueFrom": parent})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.createTask(w, httptest.NewRequest(http.MethodPost, "/v1/app/tasks", bytes.NewReader(body)))
		if w.Code != want {
			t.Fatalf("create %s = %d, want %d: %s", id, w.Code, want, w.Body.String())
		}
		var task protocol.Task
		if want < 300 {
			if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
				t.Fatal(err)
			}
		}
		return task
	}
	const ask = "请解释上一轮的结论"
	next := create("followup-1", "repo", ask, http.StatusCreated)
	if next.Status != "queued" || next.Agent != "codex" || next.DeviceID != device || next.ProjectID != "repo" {
		t.Fatal("follow-up queued to unexpected target")
	}
	if !strings.HasPrefix(next.Prompt, ask) || !strings.Contains(next.Prompt, "原问题") || !strings.HasSuffix(next.Prompt, "最后一句。") ||
		strings.Contains(next.Prompt, "unrelated") || strings.ContainsRune(next.Prompt, utf8.RuneError) || len(next.Prompt) > protocol.MaxPrompt {
		t.Fatal("follow-up context lost its boundaries, UTF-8 content or size limit")
	}
	create(next.ID, "repo", ask, http.StatusOK)
	create(next.ID, "repo", "不同的问题", http.StatusConflict)
	create("wrong-project", "other", ask, http.StatusConflict)
	create("oversize", "repo", strings.Repeat("a", protocol.MaxPrompt), http.StatusBadRequest)
	var count int
	if err := h.db.QueryRow("SELECT count(*) FROM task_events WHERE task_id=?", next.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate delivery: %d, %v", count, err)
	}
	var status string
	if err := h.db.QueryRow("SELECT status FROM tasks WHERE id=?", parent).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("source task status = %q, %v", status, err)
	}
	exec("UPDATE tasks SET status='running' WHERE id=?", parent)
	create("active-source", "repo", ask, http.StatusConflict)
}
