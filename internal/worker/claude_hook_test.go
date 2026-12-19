package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestClaudeQuestionHook(t *testing.T) {
	for _, mode := range []string{"answer", "already answered", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			home, cwd := t.TempDir(), t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", home)
			cfg := Config{Hub: "https://hub.example.test", DeviceID: protocol.Token(), ObserveSince: 1, ObserveAllAgentSessions: true}
			config := filepath.Join(home, "worker.json")
			if err := Save(config, cfg); err != nil {
				t.Fatal(err)
			}
			const session = "cf3c6811-6ca1-402b-90ae-528799bada30"
			const question = "toolu_local"
			file := filepath.Join(home, "projects", "test", session+".jsonl")
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			input := json.RawMessage(`{"questions":[{"question":"Color?","options":[{"label":"Red"},{"label":"Blue"}]}],"metadata":{"source":"fixture"}}`)
			writeAgentFixtureLine(t, file, map[string]any{"sessionId": session, "cwd": cwd, "type": "assistant", "timestamp": time.Now(),
				"message": map[string]any{"role": "assistant", "content": []map[string]any{
					{"type": "tool_use", "name": protocol.ClaudeQuestionTool, "id": question, "input": input},
				}}})
			hook := claudeQuestionHook{Event: "PermissionRequest", Tool: protocol.ClaudeQuestionTool, Input: input,
				Session: session, Transcript: file, CWD: cwd}
			body, _ := json.Marshal(hook)
			var output bytes.Buffer
			done := make(chan error, 1)
			b, err := openOutbox(config)
			if err != nil {
				t.Fatal(err)
			}
			defer b.db.Close()
			go func() { done <- HandleClaudeQuestionHook(ctx, config, bytes.NewReader(body), &output) }()
			thread := agentTranscriptID(protocol.AgentClaudeCode, session)
			handoff := protocol.ClaudeQuestionTarget{ThreadID: thread, ProjectID: protocol.AllAgentSessionsID, ApprovalID: question, TurnID: "ct-123", Handoff: true}
			var direct protocol.ClaudeQuestionTarget
			waitFor(t, ctx, func() bool {
				items, err := b.claudeQuestionTargets(ctx, cfg, []protocol.ClaudeQuestionTarget{handoff})
				if err != nil || len(items) != 1 {
					t.Fatalf("expected one prompt: %+v %v", items, err)
				}
				direct = items[0]
				return !direct.Handoff
			})
			d := protocol.DesktopDecision{Decision: "claude_answer", ThreadID: thread, ProjectID: handoff.ProjectID, ApprovalID: question,
				TurnID: "wrong", Answers: []string{"Custom blue"}, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
			if err := b.sendClaudeAnswer(ctx, cfg, d); !errors.Is(err, errClaudeQuestionChanged) {
				t.Fatalf("wrong turn accepted: %v", err)
			}
			d.TurnID = direct.TurnID
			switch mode {
			case "already answered":
				writeAgentFixtureLine(t, file, map[string]any{"sessionId": session, "cwd": cwd, "type": "user", "timestamp": time.Now(),
					"message": map[string]any{"role": "user", "content": []map[string]any{
						{"type": "tool_result", "tool_use_id": question, "content": "Red"},
					}}})
			case "revoked":
				revoked := cfg
				revoked.ObserveAllAgentSessions = false
				if err := Save(config, revoked); err != nil {
					t.Fatal(err)
				}
			}
			sendErr := b.sendClaudeAnswer(ctx, cfg, d)
			hookErr := <-done
			if mode != "answer" {
				if sendErr == nil || hookErr == nil || output.Len() != 0 {
					t.Fatalf("unexpected result: sender=%v hook=%v output=%s", sendErr, hookErr, &output)
				}
				return
			}
			if sendErr != nil || hookErr != nil {
				t.Fatalf("sender=%v hook=%v", sendErr, hookErr)
			}
			var result struct {
				HookSpecificOutput struct {
					HookEventName string
					Decision      struct {
						Behavior     string
						UpdatedInput struct {
							Questions []protocol.Question
							Answers   map[string]string
							Metadata  map[string]string
						}
					}
				}
			}
			if err := json.Unmarshal(output.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			got := result.HookSpecificOutput.Decision
			if result.HookSpecificOutput.HookEventName != "PermissionRequest" || got.Behavior != "allow" ||
				len(got.UpdatedInput.Questions) != 1 || got.UpdatedInput.Metadata["source"] != "fixture" ||
				got.UpdatedInput.Answers["Color?"] != "Custom blue" {
				t.Fatalf("wrong answer: %s", &output)
			}
			if err := b.sendClaudeAnswer(ctx, cfg, d); !errors.Is(err, errClaudeQuestionChanged) {
				t.Fatal("replayed the same answer")
			}
		})
	}
}

func TestClaudeHookIgnoresCommandApprovals(t *testing.T) {
	var output bytes.Buffer
	raw := `{"hook_event_name":"PermissionRequest","tool_name":"Bash","session_id":"cf3c6811-6ca1-402b-90ae-528799bada30","tool_input":{"command":"echo test"}}`
	if err := HandleClaudeQuestionHook(t.Context(), "", bytes.NewBufferString(raw), &output); err != nil || output.Len() != 0 {
		t.Fatalf("unexpected command handling: %v %s", err, &output)
	}
}
