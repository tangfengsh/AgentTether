package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestClaudeHubReplyResumesOriginalSession(t *testing.T) {
	if os.Getenv("AGENTTETHER_TEST_CLAUDE_REPLY") != "1" {
		t.Skip("opt in to test with the installed Claude CLI and an isolated local model fixture")
	}
	binary := claudeBinary()
	if binary == "" {
		t.Fatal("Claude CLI is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("ANTHROPIC_API_KEY", "fixture-only")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("DISABLE_TELEMETRY", "1")
	t.Setenv("DISABLE_NONESSENTIAL_MODEL_CALLS", "1")
	const text = "Continue the original Claude session."
	releaseAnswer := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		var body struct{ Model string }
		payload, err := io.ReadAll(r.Body)
		if err == nil {
			err = json.Unmarshal(payload, &body)
		}
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if bytes.Contains(payload, []byte(text)) {
			select {
			case <-releaseAnswer:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		out := []string{
			fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_%s","type":"message","role":"assistant","model":%q,"content":[],"usage":{"input_tokens":2,"output_tokens":0}}}`, protocol.Token(), body.Model),
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Fixture answer."}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":4}}`,
			`{"type":"message_stop"}`,
		}
		for _, raw := range out {
			var event struct{ Type string }
			if err := json.Unmarshal([]byte(raw), &event); err != nil {
				t.Error(err)
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, raw)
		}
	}))
	defer model.Close()
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)
	var cwd string
	server, admin, config, _ := startConfiguredWorker(t, ctx, "", func(cfg *Config) {
		cfg.ObserveAllAgentSessions, cfg.ObserveSince = true, time.Now().UnixMilli()
		cwd = cfg.Projects[0].Root
	}, nil, nil)
	const session = "d118470a-100e-439e-9eab-819b9dc2f3ab"
	start := exec.CommandContext(ctx, binary, "--print", "--session-id", session, "--permission-mode", "manual", "Original fixture session")
	start.Dir = cwd
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("seed local Claude session: %v %s", err, out)
	}
	ref := agentTranscriptID(protocol.AgentClaudeCode, session)
	id := protocol.SessionID(config.DeviceID, "manual", ref)
	waitFor(t, ctx, func() bool {
		for _, s := range readJSON[[]protocol.Session](t, server, admin, "/v1/admin/sessions") {
			if s.ID == id {
				return s.CanReply && s.TextReplyOnly && s.Status == "idle"
			}
		}
		return false
	})
	post := func(path string, body string, cookie *http.Cookie, expected int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", server.URL)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != expected {
			t.Fatalf("%s: got HTTP %d, want %d", path, res.StatusCode, expected)
		}
		return res
	}
	login, _ := json.Marshal(map[string]string{"token": admin})
	cookie := post("/v1/app/login", string(login), nil, 201).Cookies()[0]
	resumeBody, _ := json.Marshal(map[string]string{"id": "claude-hub-reply", "text": text})
	post("/v1/app/sessions/"+id+"/replies", string(resumeBody), cookie, 202)
	submittedAt := time.Now()
	readProgress := func() (bool, int) {
		var sent, answers int
		var receipt bool
		events := readJSON[[]protocol.Event](t, server, admin, "/v1/admin/sessions/"+id+"/events")
		for _, event := range events {
			if (event.Kind == "user_message" || event.Kind == "user_reply") && event.Text == text {
				sent++
			}
			if event.Kind == "output" && bytes.Contains([]byte(event.Text), []byte("Fixture answer.")) {
				answers++
			}
			if event.Kind == "reply_result" {
				if !event.Success {
					t.Fatalf("reply failed: %s", event.Text)
				}
				receipt = true
			}
		}
		if sent > 1 {
			t.Fatalf("duplicated reply in the original timeline: %d", sent)
		}
		return receipt && sent == 1, answers
	}
	confirm, cancelConfirmation := context.WithTimeout(ctx, 8*time.Second)
	defer cancelConfirmation()
	waitFor(t, confirm, func() bool {
		received, answers := readProgress()
		return received && answers == 1
	})
	// Keep the model waiting past the original 30-second delivery deadline.
	timer := time.NewTimer(time.Until(submittedAt.Add(31 * time.Second)))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(releaseAnswer)
	waitFor(t, ctx, func() bool {
		received, answers := readProgress()
		return received && answers == 2
	})
	data, err := filepath.Glob(filepath.Join(home, "projects", "*", session+".jsonl"))
	if err != nil || len(data) != 1 {
		t.Fatalf("original transcript missing: %v %v", data, err)
	}
	transcript, err := os.ReadFile(data[0])
	if err != nil || !bytes.Contains(transcript, []byte(text)) {
		t.Fatalf("reply did not persist in original transcript: %v", err)
	}
	var updatedAt int64
	waitFor(t, ctx, func() bool {
		for _, s := range readJSON[[]protocol.Session](t, server, admin, "/v1/admin/sessions") {
			if s.ID == id && s.Status == "idle" && s.CanDelete {
				updatedAt = s.UpdatedAt
				return true
			}
		}
		return false
	})
	path := "/v1/app/sessions/" + id + "/deletion"
	post(path, fmt.Sprintf(`{"id":"delete-claude-fixture","updatedAt":%d}`, updatedAt), cookie, 202)
	waitFor(t, ctx, func() bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var status protocol.SessionDeletionStatus
		if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
			t.Fatal(err)
		}
		if status.State == "failed" || status.State == "unknown" {
			t.Fatalf("isolated Claude Code deletion: %+v", status)
		}
		return status.State == "deleted"
	})
	if _, err := os.Stat(data[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Claude Code transcript remained after deletion: %v", err)
	}
}
