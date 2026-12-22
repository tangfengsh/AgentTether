package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

// Two independent CLI processes and a local model endpoint. No personal
// provider settings or network model keys are needed.
func TestSharedNativeResume(t *testing.T) {
	if os.Getenv("AGENTTETHER_TEST_SHARED_AGENT") != "1" {
		t.Skip("requires the native Codex and Claude Code CLIs")
	}
	for _, agent := range []string{"codex", "claude-code"} {
		t.Run(agent, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			var resumed atomic.Bool
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/messages" && r.URL.Path != "/v1/responses" {
					http.NotFound(w, r)
					return
				}
				raw, _ := io.ReadAll(r.Body)
				body := string(raw)
				if strings.Contains(body, "next-turn-marker") && strings.Contains(body, "first-turn-marker") && strings.Contains(body, "first-response-marker") {
					resumed.Store(true)
				}
				n := calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(kind string, event map[string]any) {
					event["type"] = kind
					data, _ := json.Marshal(event)
					fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, data)
					w.(http.Flusher).Flush()
				}
				if agent == "codex" {
					id := fmt.Sprintf("resp_%d", n)
					send("response.created", map[string]any{"response": map[string]any{"id": id, "status": "in_progress"}})
					message := map[string]any{"id": fmt.Sprintf("msg_%d", n), "role": "assistant", "type": "message", "content": []any{}}
					send("response.output_item.added", map[string]any{"item": message, "output_index": 0})
					send("response.output_text.delta", map[string]any{"delta": "first-response-marker", "item_id": message["id"], "output_index": 0, "content_index": 0})
					message["content"] = []any{map[string]string{"type": "output_text", "text": "first-response-marker"}}
					send("response.output_item.done", map[string]any{"item": message, "output_index": 0})
					send("response.completed", map[string]any{"response": map[string]any{"id": id, "status": "completed", "output": []any{message}}})
					return
				}
				var req struct{ Model string }
				json.Unmarshal(raw, &req)
				send("message_start", map[string]any{"message": map[string]any{"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": req.Model, "content": []any{}, "usage": map[string]int{"input_tokens": 4, "output_tokens": 0}}})
				send("content_block_start", map[string]any{"index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
				send("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "text_delta", "text": "first-response-marker"}})
				send("content_block_stop", map[string]any{"index": 0})
				send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 10}})
				send("message_stop", map[string]any{})
			}))
			defer server.Close()
			dir, _ := canonicalRoot(t.TempDir())
			home := filepath.Join(dir, "home")
			root := filepath.Join(dir, "checkout")
			for _, path := range []string{home, root} {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			box, err := openOutbox(filepath.Join(dir, "worker.json"))
			if err != nil {
				t.Fatal(err)
			}
			defer box.db.Close()
			job := protocol.Dispatch{TaskID: "member-" + protocol.Token(), Agent: agent, ProjectID: "work", Shared: &protocol.SharedTask{Member: "alice"}}
			ws := sharedWorkspace{home: home, job: job}
			for i, prompt := range []string{"first-turn-marker", "next-turn-marker"} {
				session := &sharedAgentSession{ctx: ctx, db: box.db, owner: "fixture", job: job, root: root}
				if found, err := session.load(); err != nil || found != (i == 1) {
					t.Fatalf("turn %d: local binding %v %v", i, found, err)
				}
				env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "USERPROFILE=" + home, "CODEX_HOME=" + filepath.Join(home, ".codex"), "CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"), "ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_API_KEY=fixture-only", "DISABLE_TELEMETRY=1", "DISABLE_NONESSENTIAL_MODEL_CALLS=1"}
				var status, detail string
				emit := func(e protocol.Event) {
					if e.Kind == "completed" || e.Kind == "failed" || e.Kind == "stopped" {
						status, detail = e.Kind, e.Text
					}
				}
				if agent == protocol.AgentCodex {
					binary, err := exec.LookPath("codex")
					if err != nil {
						t.Fatal(err)
					}
					writeReviewFixture(t, home, ".codex/config.toml", fmt.Sprintf("model_provider = %q\nmodel = %q\n[model_providers.local_fixture]\nname = %q\nbase_url = %q\nwire_api = %q\n", "local_fixture", "gpt-5", "local_fixture", server.URL+"/v1", "responses"))
					job.Prompt = prompt
					codex.Run(ctx, codex.Options{Binary: binary, Root: root, Task: job, Env: env, ResumeThread: session.thread, SaveThread: session.save}, nil, emit)
				} else {
					status, detail = runClaudeWithEnv(ctx, claudeBinary(), root, prompt, "", nil, emit, nil, env, session)
				}
				if status != "completed" || session.thread == "" {
					t.Fatalf("turn %d: %s %s, model calls %d", i, status, detail, calls.Load())
				}
				if err := ws.cleanHome(); err != nil {
					t.Fatal(err)
				}
			}
			if !resumed.Load() {
				t.Fatalf("second turn did not include both original messages, model calls %d", calls.Load())
			}
		})
	}
}

func TestSharedPairedTurnReplay(t *testing.T) {
	ctx := t.Context()
	box, err := openOutbox(filepath.Join(t.TempDir(), "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	job := protocol.Dispatch{TaskID: "member-" + protocol.Token(), ProjectID: "repo", Agent: "codex", Prompt: "initial", Shared: &protocol.SharedTask{Member: "alice"}}
	stage := func(want bool) {
		t.Helper()
		ok, err := box.stagePairTask(ctx, "fixture", job)
		if err != nil || ok != want {
			t.Fatalf("stage turn %d: %v %v", job.Shared.Turn, ok, err)
		}
	}
	event := func(kind string) {
		t.Helper()
		if err := box.appendPairTask(ctx, "fixture", protocol.Event{TaskID: job.TaskID, Kind: kind, SharedTurn: job.Shared.Turn}); err != nil {
			t.Fatal(err)
		}
	}
	stage(true)
	event("claimed")
	event("completed")
	stage(false)
	job.Shared.Turn = 1
	job.Shared.Prompt = "continue"
	stage(true)
	event("claimed")
	stage(false)
	event("completed")
	stage(false)
	job.Shared.Turn = 2
	job.Shared.Member = "bob"
	if ok, err := box.stagePairTask(ctx, "fixture", job); ok || err == nil {
		t.Fatal("cross-member replay")
	}
}

func TestSharedLegacyCheckoutResume(t *testing.T) {
	ctx := t.Context()
	root, err := canonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reviewTestGit(t, root, "init")
	writeReviewFixture(t, root, "tracked", "baseline")
	reviewTestGit(t, root, "add", ".")
	reviewTestGit(t, root, "commit", "-m", "base")
	dir, err := canonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := protocol.Dispatch{TaskID: "member-" + protocol.Token(), ProjectID: "repo", Agent: "codex", Prompt: "initial", Shared: &protocol.SharedTask{Member: "alice", Author: "Alice", Email: "alice@example.test"}}
	ws := sharedWorkspace{src: root, dir: dir, job: job, lease: func(context.Context, string) (memberCredentials, error) { return memberCredentials{}, nil }}
	if err := ws.prepare(ctx); err != nil {
		t.Fatal(err)
	}
	writeReviewFixture(t, ws.checkout, "tracked", "uncommitted")
	if _, err := ws.finish(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ws.home); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(filepath.Join(dir, "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	job.Shared.Turn = 1
	job.Shared.Prompt = "next"
	job.Shared.LegacyPrompt = "next with context"
	session := &sharedAgentSession{ctx: ctx, owner: "fixture", job: job, root: root, db: box.db}
	if err := ws.prepareSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(ws.checkout, "tracked"))
	if err != nil || string(data) != "uncommitted" || ws.job.Prompt != job.Shared.LegacyPrompt {
		t.Fatal("lost legacy changes or prompt")
	}
	if err := ws.restoreMetadata(); err != nil {
		t.Fatal(err)
	}
	if err := session.save("test-thread"); err != nil {
		t.Fatal(err)
	}
	writeReviewFixture(t, ws.home, ".codex/auth.json", "temporary")
	writeReviewFixture(t, ws.home, ".agents/skills/test/SKILL.md", "temporary")
	writeReviewFixture(t, ws.home, ".codex/sessions/rollout.jsonl", "preserve")
	if err := ws.cleanHome(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".codex/auth.json", ".agents/skills/test/SKILL.md"} {
		if _, err = os.Stat(filepath.Join(ws.home, name)); !os.IsNotExist(err) {
			t.Fatal("configuration persisted", name)
		}
	}
	if _, err = os.Stat(filepath.Join(ws.home, ".codex/sessions/rollout.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(ws.checkout, ws.checkout+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err = ws.prepareSession(ctx, session); err == nil {
		t.Fatal("unexpected fallback to a new checkout")
	}
	if _, err = os.Stat(ws.checkout); !os.IsNotExist(err) {
		t.Fatal("workspace was re-created")
	}
}
