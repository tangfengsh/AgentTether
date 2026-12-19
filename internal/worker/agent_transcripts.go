package worker

import (
	"bufio"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

type transcriptSource struct {
	agent string
	path  string
}

func agentTranscriptSources() []transcriptSource {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	if !filepath.IsAbs(claude) {
		claude = filepath.Join(home, ".claude")
	}
	workBuddy := os.Getenv("AGENTTETHER_WORKBUDDY_HOME")
	if !filepath.IsAbs(workBuddy) {
		workBuddy = filepath.Join(home, ".workbuddy")
	}
	return []transcriptSource{
		{protocol.AgentClaudeCode, filepath.Join(claude, "projects")},
		{protocol.AgentWorkBuddy, filepath.Join(workBuddy, "projects")},
	}
}

func (w *taskWorker) observeAgentTranscripts() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastError := map[string]string{}
	var nextTraeScan, nextClaudeCheck time.Time
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
		}
		cfg, err := Load(w.path)
		if err != nil || cfg.Hub != w.identity.Hub || cfg.DeviceID != w.identity.DeviceID ||
			cfg.ObserveSince == 0 || !cfg.ObserveAllAgentSessions {
			continue
		}
		if time.Now().After(nextTraeScan) {
			nextTraeScan = time.Now().Add(5 * time.Second)
			err := w.scanTraeTranscripts(cfg)
			if err == nil {
				delete(lastError, protocol.AgentTrae)
			} else if w.ctx.Err() == nil && lastError[protocol.AgentTrae] != err.Error() {
				log.Printf("scan TRAE sessions: %v", err)
				lastError[protocol.AgentTrae] = err.Error()
			}
		}
		for _, source := range agentTranscriptSources() {
			var activity *claudeActivity
			checkClaude := source.agent == protocol.AgentClaudeCode && time.Now().After(nextClaudeCheck)
			if checkClaude {
				nextClaudeCheck = time.Now().Add(5 * time.Second)
				activity = readClaudeActivity(w.ctx, source)
			}
			err := w.scanAgentTranscripts(cfg, source, activity)
			if w.newClaudeQuestion {
				// Refresh remote answer capabilities on the next scan. A phone
				// may already have opened the modal from the notification.
				w.newClaudeQuestion = false
				nextClaudeCheck = time.Time{}
			}
			if checkClaude {
				report := &claudeStopReport{checkedAt: time.Now(), targets: []protocol.ClaudeStopTarget{}}
				if err == nil && activity != nil && len(activity.stops) != 0 {
					report.checkedAt, report.targets = activity.checkedAt, activity.stops
					report.questions = activity.questions
				}
				w.claudeStops.Store(report)
				w.notify()
			}
			if err == nil {
				delete(lastError, source.agent)
			} else if w.ctx.Err() == nil && lastError[source.agent] != err.Error() {
				log.Printf("scan %s sessions: %v", source.agent, err)
				lastError[source.agent] = err.Error()
			}
		}
	}
}

func (w *taskWorker) scanAgentTranscripts(cfg Config, source transcriptSource, activity *claudeActivity) error {
	root, err := os.OpenRoot(source.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	scope := transcriptScope(cfg)
	return fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() && strings.Contains(name, "/") {
			return fs.SkipDir // Subagent transcripts live under the main session.
		}
		if !entry.Type().IsRegular() || filepath.Ext(name) != ".jsonl" || !strings.Contains(name, "/") {
			return nil
		}
		err = w.readAgentTranscript(cfg, source.agent, root, filepath.FromSlash(name), scope, activity)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
}

type transcriptRecord struct {
	Type, Role, Text, Name, CWD, SessionID, Title, CustomTitle, UUID string
	Entrypoint                                                       string
	IsMeta, IsSidechain                                              bool
	Timestamp, CreatedAt, Content, Arguments                         json.RawMessage
	Message                                                          struct {
		ID, Role   string
		Content    json.RawMessage
		StopReason string `json:"stop_reason"`
	}
}

func agentTranscriptID(agent, id string) string {
	digest := sha256.Sum256([]byte(agent + "\x00" + id))
	return "agent-" + protocol.Encode(digest[:])
}

func transcriptScope(cfg Config) string {
	projects, _ := json.Marshal(cfg.Projects)
	scope := sha256.Sum256(projects)
	return "tool-details-v3-" + protocol.Encode(scope[:])
}

const claudeCursorVersion = "\x00stop-v3"

func (w *taskWorker) readAgentTranscript(cfg Config, agent string, root *os.Root, name, scope string, activity *claudeActivity) error {
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	id := strings.TrimSuffix(filepath.Base(name), ".jsonl")
	nativeID := agentTranscriptID(agent, id)
	baseKey := filepath.Join(root.Name(), name) + "\x00" + agent + "\x00" + scope
	key := baseKey
	if agent == protocol.AgentClaudeCode {
		key += claudeCursorVersion
	}
	cursor, err := w.outbox.cursor(w.ctx, key)
	if err != nil {
		return err
	}
	if cursor.NativeID != nativeID || cursor.Offset > info.Size() {
		cursor = observationCursor{Path: key, NativeID: nativeID}
	}
	if cursor.Offset == info.Size() && activity == nil {
		return nil
	}
	var previousOffset, previousQuestionOffset int64
	var pending map[string]bool
	if agent == protocol.AgentClaudeCode {
		if err := w.outbox.loadClaudeCursor(w.ctx, &cursor); err != nil {
			return err
		}
		pending = cursor.Claude.Questions
		if cursor.Offset < info.Size() {
			for _, priorKey := range []string{baseKey, baseKey + "\x00questions-v1", baseKey + "\x00activity-v2"} {
				previous, err := w.outbox.cursor(w.ctx, priorKey)
				if err != nil {
					return err
				}
				if previous.NativeID != nativeID || previous.Offset > info.Size() {
					continue
				}
				previousOffset = max(previousOffset, previous.Offset)
				if priorKey != baseKey {
					previousQuestionOffset = max(previousQuestionOffset, previous.Offset)
				}
			}
		}
	}
	if _, err := file.Seek(cursor.Offset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(file, 64<<10)
	oldOffset := cursor.Offset
	var events []protocol.Event
	for range 256 {
		line, size, err := rolloutLine(reader)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		offset := cursor.Offset
		cursor.Offset += size
		var record transcriptRecord
		if !decodeTranscriptLine(line, id, &record) {
			continue
		}
		if filepath.IsAbs(record.CWD) {
			cursor.CWD = record.CWD
		}
		project := projectForCWD(cfg, cursor.CWD)
		for i, event := range transcriptEventsForCursor(agent, record, pending) {
			event.CreatedAt = transcriptTime(record, info.ModTime()).UnixMilli()
			if cursor.Claude != nil {
				cursor.Claude.observe(record.Entrypoint, offset, event)
			}
			sharedOffset := previousOffset
			if event.Tool == protocol.ClaudeQuestionTool {
				sharedOffset = previousQuestionOffset
			}
			if offset < sharedOffset {
				continue
			}
			event.ProjectID, event.NativeSessionID, event.Agent = project, nativeID, agent
			event.Workspace = observedWorkspace(cursor.CWD)
			if event.Kind == "user_message" && agent == protocol.AgentClaudeCode && strings.HasPrefix(record.UUID, claudeReplyUUIDPrefix) {
				err := w.outbox.db.QueryRowContext(w.ctx, "SELECT reply_id FROM agent_reply_echoes WHERE uuid=?", record.UUID).Scan(&event.ControlID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			if event.Tool == protocol.ClaudeQuestionTool && event.Kind == "approval" {
				event.ExpiresAt = event.CreatedAt + protocol.ObservedQuestionWindow.Milliseconds()
				if event.ExpiresAt > time.Now().UnixMilli() {
					w.newClaudeQuestion = true
				}
			}
			key := fmt.Appendf(nil, "%s\x00%d\x00%d\x00%s", nativeID, offset, i, event.Kind)
			if agent == protocol.AgentClaudeCode && event.Kind == "turn_completed" && record.Message.ID != "" {
				key = fmt.Appendf(nil, "%s\x00%s\x00%s", nativeID, event.Kind, record.Message.ID)
			}
			sum := sha256.Sum256(key)
			event.ID = "e-" + protocol.Encode(sum[:])
			if cfg.sharesObservation(event) {
				events = append(events, event)
			}
		}
	}
	if cursor.Claude != nil && cursor.Offset == info.Size() {
		w.observeClaudeStop(cfg, activity, cursor, id)
		if event, resolved := w.resolvedClaudeTurn(activity, cursor, id, info.ModTime()); resolved {
			current, err := file.Stat()
			if err != nil {
				return err
			}
			if current.Size() == info.Size() && current.ModTime().Equal(info.ModTime()) {
				event.ProjectID, event.NativeSessionID, event.Agent = projectForCWD(cfg, cursor.CWD), nativeID, agent
				event.Workspace = observedWorkspace(cursor.CWD)
				if cfg.sharesObservation(event) {
					resolutionKey := fmt.Appendf(nil, "%s\x00%d\x00%d\x00%s", nativeID, cursor.Offset, event.CreatedAt, event.Kind)
					sum := sha256.Sum256(resolutionKey)
					event.ID = "e-" + protocol.Encode(sum[:])
					events = append(events, event)
					cursor.Claude.Running = false
					cursor.Claude.Turn = ""
					cursor.Claude.StatusAt = event.CreatedAt
					clear(pending)
				}
			}
		}
	}
	if cursor.Offset == oldOffset && len(events) == 0 {
		return nil
	}
	if err := w.outbox.checkpoint(w.ctx, cursor, events); err != nil {
		return err
	}
	if len(events) != 0 {
		w.notify()
	}
	return nil
}

func decodeTranscriptLine(line []byte, id string, record *transcriptRecord) bool {
	return json.Unmarshal(line, record) == nil && !record.IsMeta && !record.IsSidechain &&
		(record.SessionID == "" || record.SessionID == id)
}

func transcriptTime(record transcriptRecord, fallback time.Time) time.Time {
	for _, value := range []json.RawMessage{record.Timestamp, record.CreatedAt} {
		var stamp time.Time
		if json.Unmarshal(value, &stamp) == nil && !stamp.IsZero() {
			return stamp
		}
		if number, err := strconv.ParseInt(strings.Trim(string(value), "\""), 10, 64); err == nil && number > 0 {
			if number < 100_000_000_000 {
				return time.Unix(number, 0)
			}
			return time.UnixMilli(number)
		}
	}
	return fallback
}

func transcriptEvents(agent string, record transcriptRecord) []protocol.Event {
	return transcriptEventsForCursor(agent, record, nil)
}

func transcriptEventsForCursor(agent string, record transcriptRecord, pending map[string]bool) []protocol.Event {
	role := record.Message.Role
	if role == "" {
		role = record.Role
	}
	content := record.Message.Content
	if len(content) == 0 {
		content = record.Content
	}
	switch record.Type {
	case "user", "assistant", "message":
		if role == "" && record.Type != "message" {
			role = record.Type
		}
	case "custom-title", "session_renamed":
		title := transcriptTitle(record.CustomTitle)
		if title == "" {
			title = transcriptTitle(record.Title)
		}
		if title != "" {
			return []protocol.Event{{Kind: "session_title", SessionTitle: title}}
		}
		return nil
	case "function_call":
		return []protocol.Event{{Kind: "running"}, transcriptTool(record.Name, record.Arguments)}
	case "turn_completed", "turn.completed", "stop":
		clear(pending)
		return []protocol.Event{{Kind: "turn_completed"}}
	default:
		return nil
	}
	if role != "assistant" && role != "user" {
		return nil
	}
	type contentBlock struct {
		Type, Text, Name, ID string
		Input                json.RawMessage
		ToolUseID            string `json:"tool_use_id"`
		IsError              bool   `json:"is_error"`
	}
	var blocks []contentBlock
	if len(content) == 0 {
		if record.Text != "" {
			blocks = append(blocks, contentBlock{Type: "text", Text: record.Text})
		}
	} else {
		var text string
		if json.Unmarshal(content, &text) == nil {
			blocks = append(blocks, contentBlock{Type: "text", Text: text})
		} else {
			_ = json.Unmarshal(content, &blocks)
		}
	}
	var events []protocol.Event
	hasThinking := false
	for _, block := range blocks {
		switch block.Type {
		case "thinking", "redacted_thinking":
			hasThinking = true
		case "text", "input_text", "output_text":
			text := strings.TrimSpace(safeText(block.Text))
			if text == "" || strings.HasPrefix(text, "<local-command-") || strings.HasPrefix(text, "<system-reminder>") {
				continue
			}
			if agent == protocol.AgentClaudeCode && role == "user" && strings.HasPrefix(text, "<command-") {
				if strings.HasPrefix(text, "<command-name>/exit</command-name>") {
					clear(pending)
					events = append(events, protocol.Event{Kind: "session_ended"})
				}
				continue
			}
			if role == "user" {
				events = append(events, protocol.Event{Kind: "running"}, protocol.Event{Kind: "user_message", Text: text})
			} else {
				events = append(events, protocol.Event{Kind: "output", Text: text})
			}
		case "tool_use":
			if role == "assistant" {
				if agent == protocol.AgentClaudeCode && block.Name == protocol.ClaudeQuestionTool && protocol.ValidID(block.ID) {
					if questions := claudeQuestions(block.Input); len(questions) != 0 {
						if pending != nil {
							pending[block.ID] = true
						}
						events = append(events, protocol.Event{Kind: "approval", Tool: protocol.ClaudeQuestionTool,
							ApprovalID: block.ID, Questions: questions})
						continue
					}
				}
				events = append(events, transcriptTool(block.Name, block.Input))
			}
		case "tool_result":
			if role == "user" && pending[block.ToolUseID] {
				delete(pending, block.ToolUseID)
				events = append(events, protocol.Event{Kind: "local_approval_resolved", Tool: protocol.ClaudeQuestionTool,
					ApprovalID: block.ToolUseID, Success: !block.IsError})
			}
		}
	}
	switch record.Message.StopReason {
	case "end_turn", "stop_sequence", "max_tokens", "stop":
		if role == "assistant" && (agent != protocol.AgentClaudeCode || !hasThinking || len(events) > 0) {
			clear(pending)
			events = append(events, protocol.Event{Kind: "turn_completed"})
		}
	}
	return events
}

func transcriptTool(name string, input json.RawMessage) protocol.Event {
	kind := "mcpToolCall"
	switch strings.ToLower(name) {
	case "bash", "shell", "powershell", "exec", "exec_command", "run_terminal_cmd", "run_command":
		kind = "commandExecution"
	case "read", "read_file":
		kind = "readFile"
	case "grep", "search", "rg", "search_files", "grep_search":
		kind = "searchCode"
	case "glob", "ls", "list_files", "list_dir":
		kind = "listFiles"
	case "websearch", "web_search":
		kind = "webSearch"
	case "write", "edit", "multiedit", "apply_patch":
		kind = "fileChange"
	}
	var args struct {
		Command, Cmd, Path, Pattern, Query string
		FilePath                           string `json:"file_path"`
		CamelFilePath                      string `json:"filePath"`
	}
	var encoded string
	if json.Unmarshal(input, &encoded) == nil && encoded != "" {
		input = json.RawMessage(encoded)
	}
	_ = json.Unmarshal(input, &args)
	detail := strings.TrimSpace(name)
	for _, value := range []string{args.Command, args.Cmd, args.FilePath, args.CamelFilePath, args.Path, args.Pattern, args.Query} {
		if value = strings.TrimSpace(value); value != "" {
			detail = value
			if kind == "mcpToolCall" && name != "" {
				detail = name + " · " + value
			}
			break
		}
	}
	event := protocol.Event{Kind: "tool", Tool: kind, Text: toolEventText(kind, "", detail)}
	if kind != "commandExecution" {
		event.ToolTarget = shortToolTarget(detail)
	}
	return event
}

func transcriptTitle(text string) string {
	name := strings.Join(strings.Fields(safeText(text)), " ")
	if protocol.ValidName(name) {
		return name
	}
	return ""
}

func observedWorkspace(cwd string) string {
	if !filepath.IsAbs(cwd) {
		return ""
	}
	return transcriptTitle(filepath.Base(cwd))
}
