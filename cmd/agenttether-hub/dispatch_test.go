package main

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
)

func TestDispatchRole(t *testing.T) {
	token := protocol.Token()
	t.Setenv("AGENTTETHER_ADMIN_TOKEN", token)
	t.Setenv("CODEX_THREAD_ID", "source-thread")
	requests := make(chan map[string]any, 3)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.URL.Path != "/v1/admin/tasks" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token || json.NewDecoder(r.Body).Decode(&body) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- body
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	submit := func(role, body string) error {
		t.Helper()
		f, err := os.CreateTemp(dir, "input")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		previous := os.Stdin
		os.Stdin = f
		defer func() { os.Stdin = previous }()
		return dispatch([]string{"-hub", server.URL, "-ca-file", ca, "-role", role})
	}
	const input = `{"id":"incoming","deviceId":"other-worker","projectId":"shop","prompt":"check changes"}`
	if err := submit("pr-review", input); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 {
		t.Fatal("missing dispatch")
	}
	body := <-requests
	bot, ok := body["bot"].(map[string]any)
	if !ok || len(bot) != 2 || bot["mode"] != "role" || bot["role"] != "pr-review" || body["originThreadId"] != "source-thread" || body["deviceId"] != "other-worker" || body["projectId"] != "shop" || body["prompt"] != "check changes" {
		t.Fatalf("unexpected dispatch %#v", body)
	}
	if submit("invalid role", input) == nil || submit("review", `{"bot":{"mode":"manual","botId":"custom"}}`) == nil || len(requests) != 0 {
		t.Fatal("ambiguous or invalid role sent to Hub")
	}
}
