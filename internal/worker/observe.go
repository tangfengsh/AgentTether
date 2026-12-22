package worker

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
	"github.com/klauspost/compress/zstd"
)

const maxRolloutRecord = (protocol.MaxReplyBytes / 3 * 4) + (1 << 20)

type rolloutInput struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
	Path     string `json:"path"`
}

type rolloutRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type         string           `json:"type"`
		ID           string           `json:"id"`
		CWD          string           `json:"cwd"`
		Originator   string           `json:"originator"`
		ThreadSource string           `json:"thread_source"`
		Source       json.RawMessage  `json:"source"`
		ParentThread string           `json:"parent_thread_id"`
		AttachedTo   string           `json:"attached_to_thread_id"`
		AgentName    string           `json:"agent_nickname"`
		AgentRole    string           `json:"agent_role"`
		Inherited    int              `json:"subagent_history_start_ordinal"`
		TurnID       string           `json:"turn_id"`
		Model        string           `json:"model"`
		Effort       string           `json:"effort"`
		Role         string           `json:"role"`
		Phase        string           `json:"phase"`
		Content      []rolloutInput   `json:"content"`
		Message      string           `json:"message"`
		Error        *codex.TurnError `json:"error"`
		Images       []string         `json:"images"`
		Item         struct {
			Type, Status, Result, Path string
			Command                    json.RawMessage
			Parsed                     []struct{ Type, Name, Path, Query string } `json:"parsed_cmd"`
			Kind, Query                string
			Action                     struct{ Type, URL, Pattern, Query string }
			Changes                    []struct{ Path string }
			Server, Tool               string
			AgentPath                  string         `json:"agent_path"`
			ClientID                   string         `json:"client_id"`
			SavedPath                  string         `json:"saved_path"`
			Content                    []rolloutInput `json:"content"`
		} `json:"item"`

		Name      string          `json:"name"`
		CallID    string          `json:"call_id"`
		Arguments json.RawMessage `json:"arguments"`
		Metadata  struct {
			TurnID string `json:"turn_id"`
		} `json:"internal_chat_message_metadata_passthrough"`
	} `json:"payload"`
}

func codexHome(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if home := os.Getenv("CODEX_HOME"); filepath.IsAbs(home) {
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".codex"), nil
}

type rolloutDiscovery struct {
	home  string
	next  time.Time
	since int64
	older []string
	names map[string]string
}

func (w *taskWorker) observe() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	var lastError string
	var discovery rolloutDiscovery
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
		}
		cfg, err := Load(w.path)
		if err != nil || cfg.DeviceID != w.identity.DeviceID || cfg.Hub != w.identity.Hub || cfg.ObserveSince == 0 {
			continue
		}
		if err := w.scanRollouts(cfg, &discovery); err != nil && w.ctx.Err() == nil {
			if lastError != err.Error() {
				log.Print("scan Codex sessions: ", err)
				lastError = err.Error()
			}
		} else {
			lastError = ""
		}
	}
}

func (w *taskWorker) scanRollouts(cfg Config, discovery *rolloutDiscovery) error {
	home, err := codexHome(cfg.CodexHome)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Join(home, "sessions"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	cutoff := cfg.ObserveSince
	if cfg.ObserveAllAgentSessions {
		cutoff = 0
	} else {
		for _, project := range cfg.Projects {
			if project.IncludeExisting {
				cutoff = 0
				break
			}
		}
	}
	policy, _ := json.Marshal(cfg.Projects)
	cursorPolicy := fmt.Appendf(nil, "messages-v3\x00%d\x00%s", cfg.ObserveSince, policy)
	if cfg.ObserveAllAgentSessions {
		cursorPolicy = append(cursorPolicy, "\x00all-agent-sessions"...)
	}
	scope := sha256.Sum256(cursorPolicy)
	cursorScope := protocol.Encode(scope[:])
	days := map[string]bool{}
	now := time.Now()
	for _, current := range []time.Time{now, now.UTC()} {
		days[current.Format("2006/01/02")] = true
		days[current.AddDate(0, 0, -1).Format("2006/01/02")] = true
	}
	paths := map[string]bool{}
	for day := range days {
		dir, err := root.Open(filepath.FromSlash(day))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		entries, err := dir.ReadDir(-1)
		dir.Close()
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if w.ctx.Err() != nil {
				return w.ctx.Err()
			}
			if !isCodexRollout(entry.Name()) || !entry.Type().IsRegular() {
				continue
			}
			paths[filepath.Join(filepath.FromSlash(day), entry.Name())] = true
		}
	}
	if home != discovery.home || cutoff != discovery.since || now.After(discovery.next) {
		older := []string{}
		err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if w.ctx.Err() != nil {
				return w.ctx.Err()
			}
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if entry.IsDir() || !entry.Type().IsRegular() || !isCodexRollout(entry.Name()) {
				return nil
			}
			local := filepath.FromSlash(path)
			if paths[local] {
				return nil
			}
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if info.ModTime().UnixMilli() >= cutoff {
				older = append(older, local)
			}
			return nil
		})
		if err != nil {
			return err
		}
		names, titleErr := readRolloutNames(home)
		if titleErr != nil && discovery.home == home {
			names = discovery.names
		}
		*discovery = rolloutDiscovery{home: home, next: now.Add(5 * time.Second), since: cutoff, older: older, names: names}
	}
	for _, path := range discovery.older {
		paths[path] = true
	}
	var firstError error
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if err := w.readRollout(root, path, cfg, cutoff, cursorScope, discovery.names); err != nil && !errors.Is(err, os.ErrNotExist) {
			if firstError == nil {
				firstError = err
			}
		}
	}
	return firstError
}

func isCodexRollout(name string) bool {
	return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(strings.TrimSuffix(name, ".zst"), ".jsonl")
}

func (w *taskWorker) readRollout(root *os.Root, path string, cfg Config, cutoff int64, scope string, names map[string]string) error {
	file, err := root.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.ModTime().UnixMilli() < cutoff {
		return nil
	}
	// A changed grant must reconsider records that a previous scan skipped.
	key := filepath.Join(root.Name(), path) + "\x00" + scope
	// Codex compresses older transcripts. Offsets and event IDs still refer to
	// uncompressed bytes. A completed archive is immutable for this size and mtime.
	const archiveComplete = -1
	compressed := strings.HasSuffix(path, ".zst")
	if compressed {
		key += fmt.Sprintf(":%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	c, err := w.outbox.cursor(w.ctx, key)
	if err != nil {
		return err
	}
	if compressed && c.Offset == archiveComplete || !compressed && c.Offset == info.Size() && c.CodexMetadata {
		return nil
	}
	var source io.Reader = file
	if compressed {
		decoder, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
		if err != nil {
			return err
		}
		defer decoder.Close()
		source = decoder
	}
	reader := bufio.NewReaderSize(source, 64<<10)
	first, size, err := rolloutLine(reader)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	var meta rolloutRecord
	if json.Unmarshal(first, &meta) != nil || meta.Type != "session_meta" || !protocol.ValidID(meta.Payload.ID) {
		return nil
	}
	// Codex also uses the AgentTether client name on persisted desktop user threads.
	child, parent, name := codexRolloutChild(meta)
	if !child && strings.EqualFold(meta.Payload.Originator, "agenttether") && meta.Payload.ThreadSource != "user" {
		return nil
	}
	if c.NativeID != meta.Payload.ID || c.Offset < size || (!compressed && c.Offset > info.Size()) {
		c = observationCursor{Path: key, NativeID: meta.Payload.ID, CWD: meta.Payload.CWD}
	}
	project := projectForCWD(cfg, c.CWD)
	var events []protocol.Event
	prepare := func(at int64, r rolloutRecord, event protocol.Event) (protocol.Event, bool) {
		if project == "" || r.Timestamp.IsZero() {
			return protocol.Event{}, false
		}
		event.ProjectID = project
		if project == protocol.AllAgentSessionsID {
			event.Workspace = observedWorkspace(c.CWD)
		}
		event.CreatedAt = r.Timestamp.UnixMilli()
		if !cfg.sharesObservation(event) {
			return protocol.Event{}, false
		}
		kind := event.Kind
		if event.Tool == protocol.CodexQuestionTool {
			kind += "\x00" + event.ApprovalID // Multiple questions or answers can share a record.
		}
		if kind == "progress" {
			kind = "output" // Preserve receipt IDs for previously projected assistant messages.
		}
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%s", c.NativeID, at, r.Timestamp.UnixMilli(), kind)))
		event.ID = "e-" + protocol.Encode(digest[:])
		event.NativeSessionID = c.NativeID
		event.SessionTitle = names[c.NativeID]
		return event, true
	}
	makeEvent := func(at int64, r rolloutRecord) (protocol.Event, bool) {
		event, ok := projectRollout(r)
		if !ok {
			return protocol.Event{}, false
		}
		return prepare(at, r, event)
	}
	metadataChanged := !c.CodexMetadata
	if metadataChanged && child {
		if e, ok := makeEvent(0, meta); ok {
			// The distinct receipt ID also classifies a child previously synced
			// as an independent session, without resending its old messages.
			e.ID = "child-" + strings.TrimPrefix(e.ID, "e-")
			e.Tool, e.ToolTarget, e.Text = protocol.CodexSubagentTool, parent, name
			events = append(events, e)
			c.CodexMetadata = true
		}
	} else if metadataChanged {
		c.CodexMetadata = true
	}
	if c.Offset == 0 {
		if e, ok := makeEvent(0, meta); ok {
			if !child {
				events = append(events, e)
			}
		}
		c.Offset = size
		if child && meta.Payload.Inherited > 1 && meta.Payload.Inherited <= 20000 {
			for range meta.Payload.Inherited - 1 {
				_, n, err := rolloutLine(reader)
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return err
				}
				c.Offset += n
			}
		}
	} else if compressed {
		if _, err := io.CopyN(io.Discard, reader, c.Offset-size); err != nil {
			return err
		}
	} else {
		if _, err := file.Seek(c.Offset, io.SeekStart); err != nil {
			return err
		}
		reader.Reset(file)
	}
	oldOffset := c.Offset
	var mediaError error
	for n := 0; ; n++ {
		if n > 0 && n%256 == 0 {
			if !compressed {
				break
			}
			// Checkpoint in batches without decoding the entire prefix again.
			if err := w.outbox.checkpoint(w.ctx, c, events); err != nil {
				return err
			}
			w.notify()
			events = nil
		}
		line, size, err := rolloutLine(reader)
		if errors.Is(err, io.EOF) {
			if compressed && size == 0 {
				c.Offset = archiveComplete
			}
			break
		}
		if err != nil {
			return err
		}
		offset := c.Offset
		c.Offset += size
		if len(line) == 0 {
			continue
		}
		var record rolloutRecord
		if json.Unmarshal(line, &record) != nil {
			continue
		}
		if record.Type == "turn_context" {
			c.CWD = record.Payload.CWD
			project = projectForCWD(cfg, c.CWD)
		}
		for _, question := range codexQuestionEvents(record) {
			if event, ok := prepare(offset, record, question); ok {
				events = append(events, event)
			}
		}
		if event, ok := makeEvent(offset, record); ok {
			if (event.Kind == "user_message" && event.ControlID == "") || event.Kind == "output" {
				event.Attachments, mediaError = w.syncRolloutImages(cfg, filepath.Dir(root.Name()), event, record)
				if mediaError != nil {
					c.Offset = offset
					break
				}
			}
			if (event.Kind == "user_message" || event.Kind == "output") && event.Text == "" &&
				len(event.Attachments) == 0 && event.ControlID == "" {
				continue
			}
			events = append(events, event)
		}
	}
	if metadataChanged && c.CodexMetadata || len(events) != 0 || c.Offset != oldOffset || oldOffset == size {
		if err := w.outbox.checkpoint(w.ctx, c, events); err != nil {
			return err
		}
		if len(events) != 0 {
			w.notify()
		}
	}
	return mediaError
}

func codexRolloutChild(meta rolloutRecord) (child bool, parent, name string) {
	p := meta.Payload
	var source struct{ Subagent json.RawMessage }
	_ = json.Unmarshal(p.Source, &source)
	var subagent struct {
		Spawn struct {
			Parent string `json:"parent_thread_id"`
			Name   string `json:"agent_nickname"`
			Role   string `json:"agent_role"`
		} `json:"thread_spawn"`
	}
	_ = json.Unmarshal(source.Subagent, &subagent)
	for _, id := range []string{p.AttachedTo, p.ParentThread, subagent.Spawn.Parent} {
		if protocol.ValidID(id) && id != p.ID {
			parent = id
			break
		}
	}
	child = parent != "" || strings.EqualFold(p.ThreadSource, "subagent") ||
		(len(source.Subagent) > 0 && string(source.Subagent) != "null") || string(p.Source) == `"subagent"`
	for _, value := range []string{p.AgentName, subagent.Spawn.Name, p.AgentRole, subagent.Spawn.Role} {
		if protocol.ValidName(value) {
			return child, parent, value
		}
	}
	return child, parent, ""
}

// A partial last record is retried at the same file offset. Oversized complete
// records are skipped without retaining their contents in memory.
func rolloutLine(reader *bufio.Reader) (line []byte, size int64, err error) {
	tooLarge := false
	for {
		fragment, err := reader.ReadSlice('\n')
		size += int64(len(fragment))
		if size > maxRolloutRecord {
			tooLarge = true
			line = nil
		}
		if !tooLarge {
			line = append(line, fragment...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, size, err
	}
}

func projectForCWD(cfg Config, cwd string) string {
	match := ""
	if cfg.ObserveAllAgentSessions && cfg.ObserveSince > 0 {
		match = protocol.AllAgentSessionsID
	}
	if !filepath.IsAbs(cwd) {
		return match
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return match
	}
	longest := 0
	for _, project := range cfg.Projects {
		root, err := project.resolveRoot()
		if err != nil || len(root) <= longest {
			continue
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		match = project.ID
		longest = len(root)
	}
	return match
}

func projectRollout(r rolloutRecord) (protocol.Event, bool) {
	p := r.Payload
	event := protocol.Event{}
	if protocol.ValidID(p.TurnID) {
		event.TurnID = p.TurnID
	}
	switch r.Type {
	case "session_meta":
		event.Kind = "session_started"
	case "turn_context":
		if event.TurnID != "" && protocol.ValidCodexModel(p.Model) {
			event.Kind, event.Model = "turn_model", p.Model
			if protocol.ValidCodexReasoningEffort(p.Effort) {
				event.ReasoningEffort = p.Effort
			}
		}
	case "event_msg":
		switch p.Type {
		case "task_started", "turn_started":
			event.Kind = "running"
		case "task_complete", "turn_completed":
			if p.Error != nil {
				event.Kind, event.Tool, event.Text = "interrupted", protocol.CodexTurnErrorTool, p.Error.Detail()
			} else {
				event.Kind = "turn_completed"
			}
		case "turn_aborted":
			event.Kind = "interrupted"
		case "user_message":
			event.Kind = "user_message"
			event.Text = questionText(p.Message)
		case "item_completed":
			operation := p.Item.Kind
			if operation == "" {
				operation = p.Item.Tool
			}
			if activity, ok := codex.SubagentActivityEvent(p.Item.Type, operation, p.Item.Status, p.Item.AgentPath); ok {
				activity.TurnID = event.TurnID
				return activity, true
			}
			switch strings.ToLower(p.Item.Type) {
			case "usermessage", "user_message":
				event.Kind = "user_message"
				var text strings.Builder
				for _, block := range p.Item.Content {
					if block.Type == "text" {
						text.WriteString(block.Text)
					}
				}
				event.Text = questionText(text.String())
				if id, ok := strings.CutPrefix(p.Item.ClientID, protocol.CodexReplyMessagePrefix); ok && protocol.ValidID(id) {
					event.ControlID = id
				}
			case "imagegeneration", "image_generation":
				if strings.EqualFold(p.Item.Status, "completed") {
					event.Kind = "output"
				}
			case "commandexecution", "command_execution":
				event.Tool = "commandExecution"
			case "filechange", "file_change":
				event.Tool = "fileChange"
			case "mcptoolcall", "mcp_tool_call":
				event.Tool = "mcpToolCall"
			case "websearch", "web_search", "extension":
				if p.Item.Kind == "web.search" || !strings.EqualFold(p.Item.Type, "extension") {
					event.Tool = "webSearch"
				}
			case "imageview", "image_view":
				event.Tool = "imageView"
			}
			if event.Tool != "" {
				event.Kind = "tool"
				var detail string
				status := p.Item.Status
				switch event.Tool {
				case "commandExecution":
					if json.Unmarshal(p.Item.Command, &detail) != nil {
						var argv []string
						if json.Unmarshal(p.Item.Command, &argv) == nil {
							detail = strings.Join(argv, " ")
						}
					}
					if len(p.Item.Parsed) == 1 {
						action := p.Item.Parsed[0]
						switch action.Type {
						case "read":
							event.Tool, event.ToolTarget = "readFile", action.Name
							if event.ToolTarget == "" {
								event.ToolTarget = filepath.Base(action.Path)
							}
						case "search":
							event.Tool, event.ToolTarget = "searchCode", action.Query
						case "list_files":
							event.Tool, event.ToolTarget = "listFiles", action.Path
						}
					}
				case "fileChange":
					var paths []string
					for _, change := range p.Item.Changes {
						if change.Path != "" {
							paths = append(paths, change.Path)
						}
					}
					detail = strings.Join(paths, "\n")
					if len(paths) == 1 {
						event.ToolTarget = filepath.Base(paths[0])
					}
				case "mcpToolCall":
					event.ToolTarget = p.Item.Tool
					detail = strings.Trim(strings.Join([]string{p.Item.Server, p.Item.Tool}, "/"), "/")
				case "webSearch":
					detail = p.Item.Query
					if status == "" {
						status = "completed"
					}
					switch p.Item.Action.Type {
					case "openPage":
						event.Tool, detail = "openPage", p.Item.Action.URL
					case "findInPage":
						event.Tool = "searchPage"
						detail = strings.TrimSpace(p.Item.Action.Pattern + " " + p.Item.Action.URL)
					default:
						if detail == "" {
							detail = p.Item.Action.Query
						}
					}
					event.ToolTarget = detail
				case "imageView":
					event.ToolTarget, detail, status = filepath.Base(p.Item.Path), p.Item.Path, "completed"
				}
				event.ToolTarget = shortToolTarget(event.ToolTarget)
				event.Text = toolEventText(event.Tool, status, detail)
			}
		}
	case "response_item":
		if p.Type == "message" && p.Role == "assistant" {
			var text strings.Builder
			for _, block := range p.Content {
				if block.Type == "output_text" || block.Type == "text" {
					text.WriteString(block.Text)
				}
			}
			event.Text = safeText(text.String())
			if event.Text != "" {
				event.Kind = "output"
				if p.Phase == "commentary" {
					event.Kind = "progress"
				}
			}
		}
	}
	return event, event.Kind != ""
}

func readRolloutNames(home string) (map[string]string, error) {
	file, err := os.Open(filepath.Join(home, "session_index.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	names := make(map[string]string)
	reader := bufio.NewReaderSize(file, 64<<10)
	for {
		line, _, err := rolloutLine(reader)
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		var entry struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(line, &entry) != nil || !protocol.ValidID(entry.ID) {
			continue
		}
		name := strings.Join(strings.Fields(safeText(entry.Name)), " ")
		if protocol.ValidName(name) {
			names[entry.ID] = name
		}
	}
}

func shortToolTarget(value string) string {
	runes := []rune(strings.Join(strings.Fields(safeText(value)), " "))
	if len(runes) > 160 {
		return string(runes[:159]) + "…"
	}
	if value == "." {
		return ""
	}
	return string(runes)
}

func toolEventText(kind, status, detail string) string {
	if status == "" {
		status = "unknown"
	}
	return safeText(strings.TrimSpace(kind + " " + status + " " + detail))
}

func safeText(text string) string {
	text = strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
	if len(text) <= protocol.MaxOutput {
		return text
	}
	cut := protocol.MaxOutput - len("…")
	for !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
