package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

func CaptureHook(ctx context.Context, config string, input io.Reader) error {
	if os.Getenv("AGENTTETHER_MANAGED_CODEX") == "1" {
		return nil
	}
	cfg, err := Load(config)
	if err != nil || cfg.ObserveSince == 0 {
		return err
	}
	var hook struct {
		Event   string          `json:"hook_event_name"`
		Session string          `json:"session_id"`
		Turn    string          `json:"turn_id"`
		CWD     string          `json:"cwd"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"tool_input"`
	}
	if err := json.NewDecoder(io.LimitReader(input, 256<<10)).Decode(&hook); err != nil {
		return err
	}
	if !protocol.ValidID(hook.Session) {
		return nil
	}
	project := projectForCWD(cfg, hook.CWD)
	if project == "" {
		return nil
	}
	now := time.Now()
	event := protocol.Event{NativeSessionID: hook.Session, ProjectID: project, CreatedAt: now.UnixMilli()}
	if protocol.ValidID(hook.Turn) {
		event.TurnID = hook.Turn
	}
	if protocol.ValidName(hook.Tool) {
		event.Tool = hook.Tool
	}
	switch hook.Event {
	case "PermissionRequest":
		event.Kind = "approval"
		event.ApprovalID = "approval-" + protocol.Token()
		event.ExpiresAt = now.Add(2 * time.Minute).UnixMilli()
		var input struct{ Command, Description string }
		_ = json.Unmarshal(hook.Input, &input)
		event.Text = safeText(strings.TrimSpace(hook.Tool + "\n" + input.Command + "\n" + input.Description))
	case "PostToolUse":
		event.Kind = "local_approval_resolved"
		if event.Tool == "" {
			return nil
		}
	case "Stop", "Interrupt":
		event.Kind = "local_turn_resolved"
	case "SessionEnd":
		event.Kind = "session_ended"
	default:
		return nil
	}
	box, err := openOutbox(config)
	if err != nil {
		return err
	}
	defer box.db.Close()
	return box.append(ctx, event)
}

func HookConfiguration(binary string) (map[string]any, error) {
	if strings.ContainsAny(binary, "\r\n") {
		return nil, errors.New("invalid executable path for a Codex hook")
	}
	command := "'" + strings.ReplaceAll(binary, "'", "'\"'\"'") + "' codex-hook"
	var windowsCommand string
	if runtime.GOOS == "windows" {
		windowsCommand = "& '" + strings.ReplaceAll(binary, "'", "''") + "' codex-hook"
		command = windowsCommand
	}
	hooks := map[string]any{}
	for _, name := range []string{"PermissionRequest", "PostToolUse", "Stop", "Interrupt", "SessionEnd"} {
		handler := map[string]any{"type": "command", "command": command, "timeout": 5}
		if windowsCommand != "" {
			handler["commandWindows"] = windowsCommand
		}
		hooks[name] = []any{map[string]any{"hooks": []any{handler}}}
	}
	return map[string]any{"hooks": hooks}, nil
}

func WriteHookConfiguration(output io.Writer) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := HookConfiguration(binary)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(data)
}
