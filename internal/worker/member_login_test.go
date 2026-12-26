package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

// Opt in explicitly. This spends two short Codex turns in a disposable Hub
// and repository. Never use an existing Hub, member or project as a fixture.
func TestNativeMemberCodexLogin(t *testing.T) {
	home := os.Getenv("AGENTTETHER_TEST_MEMBER_CODEX_HOME")
	if !filepath.IsAbs(home) {
		t.Skip("set AGENTTETHER_TEST_MEMBER_CODEX_HOME to test two live ChatGPT turns")
	}
	binary, err := codex.BinaryPath(os.Getenv("AGENTTETHER_TEST_CODEX_BINARY"))
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	t.Setenv("HOME", temp)
	t.Setenv("USERPROFILE", temp)
	t.Setenv("CODEX_HOME", home)
	t.Setenv("OPENAI_API_KEY", "")
	// Refuse to run through the pre-existing API key fallback.
	probe := sharedWorkspace{home: t.TempDir(), job: protocol.Dispatch{Agent: protocol.AgentCodex, Shared: &protocol.SharedTask{ReuseAgent: true}}}
	if _, login, err := sharedAgentAuth(Config{}, probe); err != nil || login == nil {
		t.Fatal("expected local ChatGPT login, not API key authentication")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	s, admin, cfg, api := startBotFixture(t, ctx, binary)
	const role = "Reply with exactly AT_BOT_OK. Do not call tools or modify files."
	api("PUT", "workflow-bots/qa", "", map[string]any{"id": "qa", "role": "review", "name": "QA", "agent": "codex", "deviceId": cfg.DeviceID, "rolePrompt": role}, 200, nil)
	api("PUT", "bot-rules", "", map[string]any{"spaceId": "default", "deviceId": cfg.DeviceID, "agent": "codex", "rules": []map[string]string{{"role": "review", "botId": "qa", "mode": "auto"}}}, 200, nil)
	var invite struct{ Code, Token string }
	api("POST", "sharing", "", map[string]any{"Action": "invite", "Member": map[string]any{"Name": "Local test", "Author": "Local test", "Email": "fixture@example.test", "Grant": map[string]any{"All": true, "AllProjects": true, "Rights": []string{"create", "codex", "useBot", "reuseAgent"}, "Git": "local"}}}, 200, &invite)
	api("POST", "pair", "", map[string]string{"code": invite.Code, "client": "ios"}, 201, &invite)
	for _, tc := range []struct{ name, prompt, want string }{
		{"ordinary", "Reply with exactly AT_PLAIN_OK. Do not use tools or modify files.", "AT_PLAIN_OK"},
		{"bot", "Code review smoke test. Return only the exact marker specified by your assigned role.", "AT_BOT_OK"},
	} {
		if !t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"Action": "create", "Device": cfg.DeviceID, "Project": "work", "Agent": "codex", "Prompt": tc.prompt}
			if tc.name == "bot" {
				body["Bot"] = map[string]string{"mode": "auto", "botId": "qa", "expectedMode": "auto"}
			}
			var task protocol.Task
			api("POST", "shared", invite.Token, body, 201, &task)
			events, closeStream := openTaskStream(t, ctx, s, admin, "/v1/admin/tasks/"+task.ID+"/events")
			defer closeStream()
			var output strings.Builder
			for {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case e, ok := <-events:
					if !ok {
						t.Fatal("unexpected task stream close")
					}
					switch e.Kind {
					case "output":
						output.WriteString(e.Text)
					case "failed", "stopped", "approval":
						t.Fatalf("unexpected member task status %s", e.Kind)
					case "completed":
						if !strings.Contains(output.String(), tc.want) {
							t.Fatal("missing model response marker")
						}
						var summary struct {
							Audit []struct{ Action, Target string }
						}
						api("GET", "sharing", "", nil, 200, &summary)
						for _, item := range summary.Audit {
							if item.Action == "worker.codex-login" && item.Target == task.ID {
								return
							}
						}
						t.Fatal("no Hub authorization for this login")
					}
				}
			}
		}) {
			return
		}
	}
}
