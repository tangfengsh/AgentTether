package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"agenttether/internal/protocol"
)

// Print a settings fragment without replacing any of the user's Claude hooks.
// The exec-form command passes paths as arguments, including on Windows.
func WriteClaudeHookConfiguration(output io.Writer, config string) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := filepath.Abs(config)
	if err != nil {
		return err
	}
	handler := map[string]any{
		"type": "command", "command": binary, "args": []string{"claude-question", "-config", path},
		"timeout": int(protocol.ObservedQuestionWindow.Seconds()) + 5,
	}
	return json.NewEncoder(output).Encode(map[string]any{"hooks": map[string]any{
		"PermissionRequest": []any{map[string]any{"matcher": "^AskUserQuestion$", "hooks": []any{handler}}},
	}})
}

type claudeQuestionHook struct {
	Event      string          `json:"hook_event_name"`
	Session    string          `json:"session_id"`
	Transcript string          `json:"transcript_path"`
	CWD        string          `json:"cwd"`
	AgentID    string          `json:"agent_id"`
	Tool       string          `json:"tool_name"`
	Input      json.RawMessage `json:"tool_input"`
}

// PermissionRequest runs alongside the local prompt and omits tool_use_id.
// Only bind it to a single matching request at the end of the main transcript.
// Repeat the check before writing to stdout in case the local user answered.
func matchingClaudeQuestion(target claudeSessionTarget, questions []protocol.Question) string {
	info, err := target.transcript.Stat()
	if err != nil {
		return ""
	}
	current, err := os.Stat(target.transcript.Name())
	if err != nil || !os.SameFile(current, info) {
		return ""
	}
	buf := make([]byte, min(info.Size(), 1<<20))
	if _, err = target.transcript.ReadAt(buf, info.Size()-int64(len(buf))); err != nil || !bytes.HasSuffix(buf, []byte("\n")) {
		return ""
	}
	lines := bytes.Split(buf, []byte("\n"))
	for i := len(lines) - 2; i >= 0; i-- {
		var record transcriptRecord
		if !decodeTranscriptLine(lines[i], target.id, &record) {
			continue
		}
		if record.Type == "turn_completed" || record.Type == "stop" {
			return ""
		}
		if record.Type != "user" && record.Type != "assistant" {
			continue
		}
		if record.Type != "assistant" || record.SessionID != target.id || !sameClaudeWorkspace(record.CWD, target.cwd) ||
			time.Since(transcriptTime(record, info.ModTime())) >= protocol.ObservedQuestionWindow {
			return ""
		}
		id := ""
		for _, e := range transcriptEvents(protocol.AgentClaudeCode, record) {
			if e.Kind == "tool" || e.Kind == "turn_completed" {
				return ""
			}
			if e.Kind == "approval" && e.Tool == protocol.ClaudeQuestionTool {
				if id != "" || !reflect.DeepEqual(e.Questions, questions) {
					return ""
				}
				id = e.ApprovalID
			}
		}
		return id
	}
	return ""
}

func HandleClaudeQuestionHook(ctx context.Context, config string, input io.Reader, output io.Writer) error {
	var hook claudeQuestionHook
	if err := json.NewDecoder(io.LimitReader(input, 256<<10)).Decode(&hook); err != nil {
		return err
	}
	if hook.Event != "PermissionRequest" || hook.Tool != protocol.ClaudeQuestionTool || hook.AgentID != "" ||
		!claudeSessionUUID.MatchString(hook.Session) || !filepath.IsAbs(hook.Transcript) {
		return nil
	}
	questions := claudeQuestions(hook.Input)
	cfg, err := Load(config)
	if err != nil || len(questions) == 0 {
		return err
	}
	t := protocol.ClaudeQuestionTarget{ThreadID: agentTranscriptID(protocol.AgentClaudeCode, hook.Session),
		ProjectID: projectForCWD(cfg, hook.CWD), TurnID: "cq-" + protocol.Token()}
	if !claudeReplyAllowed(cfg, t.ProjectID, t.ThreadID) {
		return nil
	}
	// The hook can run before even the first user record has been flushed.
	var target claudeSessionTarget
	for i := 0; i < 20; i++ {
		if target.transcript == nil {
			target, err = claudeReplyTarget(ctx, cfg, protocol.SessionReply{Agent: protocol.AgentClaudeCode, ThreadID: t.ThreadID, ProjectID: t.ProjectID})
			if err == nil {
				defer target.transcript.Close()
				src, err := os.Stat(hook.Transcript)
				file, statErr := target.transcript.Stat()
				if err != nil || statErr != nil || !os.SameFile(src, file) || !sameClaudeWorkspace(hook.CWD, target.cwd) {
					return errClaudeQuestionChanged
				}
			}
		}
		if target.transcript != nil {
			t.ApprovalID = matchingClaudeQuestion(target, questions)
			if t.ApprovalID != "" {
				break
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if t.ApprovalID == "" {
		return errClaudeQuestionChanged
	}
	box, err := openOutbox(config)
	if err != nil {
		return err
	}
	defer box.db.Close()
	return box.waitClaudeAnswer(ctx, cfg, t, hook.Input, func(updated json.RawMessage) error {
		current, err := Load(config)
		if err != nil || replyOwner(current) != replyOwner(cfg) || !claudeReplyAllowed(current, t.ProjectID, t.ThreadID) ||
			projectForCWD(current, hook.CWD) != t.ProjectID || matchingClaudeQuestion(target, questions) != t.ApprovalID {
			return errClaudeQuestionChanged
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return json.NewEncoder(output).Encode(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PermissionRequest", "decision": map[string]any{"behavior": "allow", "updatedInput": updated},
		}})
	})
}
