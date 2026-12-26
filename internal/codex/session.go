package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"agenttether/internal/agentprocess"
	"agenttether/internal/protocol"
)

type Options struct {
	LocalLogin *LocalLogin
	BotChannel string
	// Only shared workspaces provide a durable thread store.
	ResumeThread     string
	SaveThread       func(string) error
	Env              []string
	Binary           string
	Root             string
	Task             protocol.Dispatch
	AssistantText    func(string)
	AssistantMessage func(string)
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

type pendingCall struct {
	method  string
	control string
}

type approval struct {
	id         json.RawMessage
	canApprove bool
	expires    time.Time
}

type approvalResolution struct {
	approvalID string
	controlID  string
	expires    time.Time
}

type session struct {
	login            *sessionLogin
	botChannel       string
	resumeThread     string
	saveThread       func(string) error
	write            func(any) error
	emit             func(protocol.Event)
	root             string
	prompt           string
	model            string
	effort           string
	assistantText    func(string)
	assistantMessage func(string)
	nextID           int
	pending          map[string]pendingCall
	approvals        map[string]approval
	resolutions      map[string]approvalResolution
	fileChanges      map[string]string
	threadID         string
	turnID           string
	started          bool
	startedAt        time.Time
	stopAt           time.Time
	stopID           string
}

func Run(ctx context.Context, options Options, controls <-chan protocol.Control, emit func(protocol.Event)) {
	kind, message := run(ctx, options, controls, emit)
	emit(protocol.Event{Kind: kind, Text: message})
}

func BinaryPath(configured string) (string, error) {
	if configured != "" {
		if !filepath.IsAbs(configured) || (runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(configured), ".exe")) {
			return "", errors.New("configure an absolute path to the native Codex executable")
		}
		return exec.LookPath(configured)
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name = "codex.exe"
	}
	if found, err := exec.LookPath(name); err == nil && filepath.IsAbs(found) && (runtime.GOOS != "windows" || nativeWindowsCodex(found)) {
		return found, nil
	}
	if runtime.GOOS == "windows" {
		if path := installedWindowsCodex(); path != "" {
			return path, nil
		}
	}
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		for _, dir := range []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"} {
			if path, err := exec.LookPath(filepath.Join(dir, "codex")); err == nil {
				return path, nil
			}
		}
	}
	return "", errors.New("native Codex executable was not found; configure it on this Worker")
}

func run(ctx context.Context, options Options, controls <-chan protocol.Control, emit func(protocol.Event)) (string, string) {
	bin, err := BinaryPath(options.Binary)
	if err != nil {
		return "failed", err.Error()
	}
	if options.LocalLogin != nil && (options.Task.Shared == nil || !options.Task.Shared.ReuseAgent || !protocol.MemberTask(options.Task.TaskID) ||
		options.Task.Agent != protocol.AgentCodex || options.Env == nil) {
		return "failed", errLoginPermission.Error()
	}
	cmd := exec.Command(bin, "app-server", "--listen", "stdio://")
	cmd.Dir = options.Root
	env := options.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(env, "AGENTTETHER_MANAGED_CODEX=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "failed", "could not open Codex input"
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return "failed", "could not open Codex output"
	}
	cmd.Stderr = io.Discard
	agentprocess.Prepare(cmd)
	if err := cmd.Start(); err != nil {
		return "failed", "could not start local Codex App Server"
	}
	kill, err := agentprocess.Contain(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return "failed", "could not contain the Codex process tree"
	}
	// Canceling the Worker also unblocks a pipe write to an unresponsive runtime.
	done := make(chan struct{})
	cancelWatch := make(chan struct{})
	go func() {
		defer close(cancelWatch)
		select {
		case <-ctx.Done():
			kill()
			_ = stdin.Close()
		case <-done:
		}
	}()
	defer func() {
		close(done)
		<-cancelWatch
		kill()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Wait()
	}()
	readCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()
	messages := scanMessages(readCtx, stdout)
	encoder := json.NewEncoder(stdin)
	encoder.SetEscapeHTML(false)
	s := session{write: func(value any) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- encoder.Encode(value) }()
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}, emit: emit, root: options.Root, prompt: options.Task.Prompt, model: options.Task.Model, effort: options.Task.ReasoningEffort,
		resumeThread: options.ResumeThread, saveThread: options.SaveThread, assistantText: options.AssistantText, assistantMessage: options.AssistantMessage, botChannel: options.BotChannel,
		pending: map[string]pendingCall{}, approvals: map[string]approval{}, resolutions: map[string]approvalResolution{}, fileChanges: map[string]string{}, startedAt: time.Now()}
	if workflow := options.Task.Workflow; workflow != nil {
		s.model, s.effort = workflow.Model, workflow.ReasoningEffort
	}
	init := map[string]any{"clientInfo": map[string]string{"name": "agenttether", "version": "0.1.0"}}
	if options.LocalLogin != nil {
		s.login = &sessionLogin{source: options.LocalLogin, ctx: ctx, binary: bin}
		init["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	if err := s.call("initialize", init, ""); err != nil {
		return "failed", "could not initialize Codex"
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "failed", "Worker connection closed"
		case msg, ok := <-messages:
			if !ok {
				return "failed", "Codex App Server closed before a terminal event"
			}
			kind, why, err := s.handle(msg)
			if err != nil {
				return "failed", "Codex protocol error: " + err.Error()
			}
			if kind != "" {
				return kind, why
			}
		case c := <-controls:
			kind, err := s.control(c)
			if err != nil {
				return "failed", "could not send control to Codex"
			}
			if kind != "" {
				return kind, "stopped before the turn started"
			}
		case now := <-ticker.C:
			if !s.started && now.Sub(s.startedAt) > 30*time.Second {
				return "failed", "Codex startup exceeded 30 seconds"
			}
			if !s.stopAt.IsZero() && now.Sub(s.stopAt) > 8*time.Second {
				s.ack(s.stopID, true, "Codex did not confirm interruption; Worker terminated its process tree")
				return "stopped", "Codex process tree terminated"
			}
			for id, a := range s.approvals {
				if !now.Before(a.expires) {
					if err := s.resolveApproval(id, "decline", ""); err != nil {
						return "failed", "could not close expired approval"
					}
				}
			}
			for rpcID, resolution := range s.resolutions {
				if !now.Before(resolution.expires) {
					s.finishResolution(rpcID, false)
				}
			}
		}
	}
}

func scanMessages(ctx context.Context, r io.Reader) <-chan rpcMessage {
	result := make(chan rpcMessage)
	go func() {
		defer close(result)
		lines := bufio.NewScanner(r)
		lines.Buffer(make([]byte, 16<<10), 4<<20)
		for lines.Scan() {
			var msg rpcMessage
			if json.Unmarshal(lines.Bytes(), &msg) != nil {
				return
			}
			select {
			case result <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	return result
}

func (s *session) call(method string, params any, control string) error {
	s.nextID++
	id := fmt.Sprint(s.nextID)
	s.pending[id] = pendingCall{method, control}
	return s.write(map[string]any{"id": s.nextID, "method": method, "params": params})
}

func input(text string) []map[string]any {
	return []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}}
}

func (s *session) handle(m rpcMessage) (string, string, error) {
	if s.login != nil && s.login.exposed(m) {
		return "failed", "Codex 返回了受保护的登录信息，已停止任务", nil
	}
	if m.Method != "" {
		if len(m.ID) != 0 && string(m.ID) != "null" {
			return "", "", s.request(m)
		}
		return s.notification(m)
	}
	c, ok := s.pending[string(m.ID)]
	if !ok {
		return "", "", nil
	}
	delete(s.pending, string(m.ID))
	failed := len(m.Error) != 0 && string(m.Error) != "null"
	if c.method == "turn/interrupt" {
		return "", "", nil
	}
	if c.control != "" {
		if failed {
			s.ack(c.control, false, "Codex rejected "+c.method)
		} else {
			s.ack(c.control, true, "Codex accepted "+c.method)
		}
		return "", "", nil
	}
	if failed {
		if c.method == "account/login/start" {
			return "failed", errLoginUnsupported.Error(), nil
		}
		return "failed", "Codex rejected " + c.method, nil
	}
	switch c.method {
	case "initialize":
		if err := s.write(map[string]string{"method": "initialized"}); err != nil {
			return "", "", err
		}
		if s.login != nil {
			return s.startLogin()
		}
		return s.startThread()
	case "account/login/start":
		var result struct{ Type string }
		if json.Unmarshal(m.Result, &result) != nil || result.Type != "chatgptAuthTokens" {
			return "failed", errLoginUnsupported.Error(), nil
		}
		return s.startThread()
	case "thread/start", "thread/resume":
		var payload struct{ Thread struct{ ID string } }
		if err := json.Unmarshal(m.Result, &payload); err != nil || payload.Thread.ID == "" {
			return "", "", errors.New("missing thread ID")
		}
		if s.resumeThread != "" && payload.Thread.ID != s.resumeThread {
			return "", "", errors.New("unexpected Codex resume thread")
		}
		if s.saveThread != nil {
			if err := s.saveThread(payload.Thread.ID); err != nil {
				return "", "", err
			}
		}
		s.threadID = payload.Thread.ID
		roots := []string{s.root}
		if s.botChannel != "" {
			roots = append(roots, s.botChannel)
		}
		params := map[string]any{"threadId": s.threadID, "cwd": s.root, "input": input(s.prompt),
			"approvalPolicy": "on-request", "approvalsReviewer": "user", "sandboxPolicy": map[string]any{
				"type": "workspaceWrite", "writableRoots": roots, "networkAccess": false, "excludeTmpdirEnvVar": true, "excludeSlashTmp": true}}
		if s.effort != "" {
			params["effort"] = s.effort
		}
		return "", "", s.call("turn/start", params, "")
	case "turn/start":
		var payload struct{ Turn struct{ ID string } }
		if err := json.Unmarshal(m.Result, &payload); err != nil || payload.Turn.ID == "" {
			return "", "", errors.New("missing turn ID")
		}
		return "", "", s.startTurn(payload.Turn.ID)
	}
	return "", "", nil
}

func (s *session) startTurn(id string) error {
	if id == "" || (s.turnID != "" && id != s.turnID) {
		return errors.New("unexpected turn ID")
	}
	s.turnID = id
	if !s.started {
		s.started = true
		s.emit(protocol.Event{Kind: "running", Tool: protocol.CodexThreadTool, ToolTarget: s.threadID})
	}
	return nil
}

func (s *session) notification(m rpcMessage) (string, string, error) {
	var p struct {
		ThreadID  string          `json:"threadId"`
		TurnID    string          `json:"turnId"`
		RequestID json.RawMessage `json:"requestId"`
		Delta     string
		Turn      struct {
			ID, Status string
			Error      *TurnError
		}
		Item struct {
			ID, Type, Command, Status, Kind, Tool, AgentPath, Text string
			Changes                                                json.RawMessage
		}
	}
	if json.Unmarshal(m.Params, &p) != nil {
		return "", "", nil
	}
	if p.ThreadID != s.threadID || s.threadID == "" || (p.TurnID != "" && p.TurnID != s.turnID) {
		return "", "", nil
	}
	switch m.Method {
	case "turn/started":
		return "", "", s.startTurn(p.Turn.ID)
	case "turn/completed":
		if p.Turn.ID != s.turnID || !s.started {
			return "", "", nil
		}
		for rpcID := range s.resolutions {
			s.finishResolution(rpcID, false)
		}
		if s.stopID != "" {
			s.ack(s.stopID, p.Turn.Status == "interrupted", "Codex reported turn status: "+p.Turn.Status)
		}
		switch p.Turn.Status {
		case "completed":
			return "completed", "", nil
		case "interrupted":
			return "stopped", "Codex interrupted the turn", nil
		default:
			if detail := p.Turn.Error.Detail(); detail != "" {
				return "failed", detail, nil
			}
			return "failed", "Codex reported a failed turn", nil
		}
	case "item/agentMessage/delta", "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
		if s.started && p.Delta != "" {
			if m.Method == "item/agentMessage/delta" && s.assistantText != nil {
				s.assistantText(p.Delta)
			}
			s.emitText("output", p.Delta)
		}
	case "item/started", "item/completed":
		if !s.started {
			break
		}
		if p.Item.Type == "fileChange" {
			if m.Method == "item/started" && len(s.fileChanges) < 64 && len(p.Item.Changes) <= protocol.MaxOutput/2 {
				s.fileChanges[p.Item.ID] = string(p.Item.Changes)
			}
			if m.Method == "item/completed" {
				delete(s.fileChanges, p.Item.ID)
			}
		}
		if p.Item.Type == "commandExecution" || p.Item.Type == "fileChange" {
			s.emitText("tool", p.Item.Type+" "+p.Item.Status+" "+p.Item.Command)
		}
		if m.Method == "item/completed" {
			if p.Item.Type == "agentMessage" && p.Item.Text != "" {
				if s.assistantMessage != nil {
					s.assistantMessage(p.Item.Text)
				} else if s.assistantText != nil {
					s.assistantText("\n" + p.Item.Text)
				}
			}
			operation := p.Item.Kind
			if operation == "" {
				operation = p.Item.Tool
			}
			if event, ok := SubagentActivityEvent(p.Item.Type, operation, p.Item.Status, p.Item.AgentPath); ok {
				s.emit(event)
			}
		}
	case "serverRequest/resolved":
		s.finishResolution(string(p.RequestID), true)
		for id, a := range s.approvals {
			if string(a.id) == string(p.RequestID) {
				delete(s.approvals, id)
				s.emit(protocol.Event{Kind: "approval_closed", ApprovalID: id})
			}
		}
	}
	return "", "", nil
}

func (s *session) emitText(kind, text string) {
	for len(text) > protocol.MaxOutput {
		n := protocol.MaxOutput
		for n > 0 && text[n]&0xc0 == 0x80 {
			n--
		}
		s.emit(protocol.Event{Kind: kind, Text: text[:n]})
		text = text[n:]
	}
	if text != "" {
		s.emit(protocol.Event{Kind: kind, Text: text})
	}
}

func (s *session) request(m rpcMessage) error {
	if m.Method == "account/chatgptAuthTokens/refresh" && s.login != nil {
		return s.refreshLogin(m)
	}
	var p struct {
		ThreadID, TurnID, ItemID, Kind, Command, Reason, Cwd string
		GrantRoot                                            string
		NetworkApprovalContext                               json.RawMessage
	}
	_ = json.Unmarshal(m.Params, &p)
	if m.Method != "item/commandExecution/requestApproval" && m.Method != "item/fileChange/requestApproval" {
		return s.write(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "AgentTether does not support this request"}})
	}
	if !s.started || p.ThreadID != s.threadID || p.TurnID != s.turnID || !s.stopAt.IsZero() || len(s.approvals) >= 32 {
		return s.respondApproval(m.ID, "decline")
	}
	detail := p.Command
	workdir, err := filepath.EvalSymlinks(p.Cwd)
	within := err == nil && withinRoot(s.root, workdir)
	canApprove := (p.Kind == "" || p.Kind == "command") && within && detail != "" &&
		(len(p.NetworkApprovalContext) == 0 || string(p.NetworkApprovalContext) == "null")
	if m.Method == "item/fileChange/requestApproval" {
		detail = s.fileChanges[p.ItemID]
		canApprove = p.GrantRoot == "" && s.safeFileChanges(detail)
	}
	detail = m.Method + "\n" + detail + "\n" + p.Reason
	// Keep approval display unambiguous. A partially displayed request is denial-only.
	if len(detail) > protocol.MaxOutput || strings.IndexFunc(detail, func(r rune) bool {
		return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r)
	}) >= 0 {
		detail = m.Method + "\nThe approval cannot be displayed safely."
		canApprove = false
	}
	id := "approval-" + protocol.Token()
	expires := time.Now().Add(2 * time.Minute)
	s.approvals[id] = approval{id: m.ID, canApprove: canApprove, expires: expires}
	s.emit(protocol.Event{Kind: "approval", ApprovalID: id, Text: detail, CanApprove: canApprove, ExpiresAt: expires.UnixMilli()})
	return nil
}

func (s *session) safeFileChanges(raw string) bool {
	var changes []struct {
		Path string
		Diff string
	}
	if json.Unmarshal([]byte(raw), &changes) != nil || len(changes) == 0 {
		return false
	}
	for _, change := range changes {
		if change.Path == "" || change.Diff == "" {
			return false
		}
		path := change.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(s.root, path)
		}
		if !withinRoot(s.root, path) {
			return false
		}
		// A new file may not exist, but its nearest existing directory must be inside the workspace.
		for {
			resolved, err := filepath.EvalSymlinks(path)
			if err == nil {
				if !withinRoot(s.root, resolved) {
					return false
				}
				break
			}
			if !errors.Is(err, os.ErrNotExist) || path == s.root {
				return false
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return false
			}
			path = filepath.Dir(path)
		}
	}
	return true
}

func withinRoot(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (s *session) respondApproval(id json.RawMessage, decision string) error {
	return s.write(map[string]any{"id": id, "result": map[string]string{"decision": decision}})
}

func (s *session) resolveApproval(id, decision, control string) error {
	a := s.approvals[id]
	delete(s.approvals, id)
	if err := s.respondApproval(a.id, decision); err != nil {
		return err
	}
	s.resolutions[string(a.id)] = approvalResolution{approvalID: id, controlID: control, expires: time.Now().Add(8 * time.Second)}
	return nil
}

func (s *session) finishResolution(rpcID string, confirmed bool) {
	resolution, ok := s.resolutions[rpcID]
	if !ok {
		return
	}
	delete(s.resolutions, rpcID)
	s.emit(protocol.Event{Kind: "approval_closed", ApprovalID: resolution.approvalID})
	if resolution.controlID != "" {
		text := "Codex did not confirm the approval response"
		if confirmed {
			text = "Codex resolved the approval request"
		}
		s.ack(resolution.controlID, confirmed, text)
	}
}

func (s *session) ack(id string, success bool, text string) {
	s.emit(protocol.Event{Kind: "control_result", ControlID: id, Success: success, Text: text})
}

func (s *session) control(c protocol.Control) (string, error) {
	switch c.Kind {
	case "steer":
		if !s.started || !s.stopAt.IsZero() {
			s.ack(c.ID, false, "no active turn available")
			return "", nil
		}
		return "", s.call("turn/steer", map[string]any{"threadId": s.threadID, "expectedTurnId": s.turnID, "input": input(c.Text)}, c.ID)
	case "approve":
		a, ok := s.approvals[c.ApprovalID]
		if !ok || !time.Now().Before(a.expires) || !s.stopAt.IsZero() || (c.Decision != "decline" && (!a.canApprove || c.Decision != "accept")) {
			s.ack(c.ID, false, "approval is unavailable or decision is not permitted")
			return "", nil
		}
		if err := s.resolveApproval(c.ApprovalID, c.Decision, c.ID); err != nil {
			return "", err
		}
	case "stop":
		if !s.started {
			s.ack(c.ID, true, "Worker is stopping Codex startup")
			return "stopped", nil
		}
		s.stopAt = time.Now()
		s.stopID = c.ID
		for id := range s.approvals {
			if err := s.resolveApproval(id, "cancel", ""); err != nil {
				return "", err
			}
		}
		return "", s.call("turn/interrupt", map[string]string{"threadId": s.threadID, "turnId": s.turnID}, c.ID)
	}
	return "", nil
}

func (s *session) startThread() (string, string, error) {
	params := map[string]any{"cwd": s.root, "sandbox": "workspace-write", "approvalPolicy": "on-request", "approvalsReviewer": "user", "ephemeral": true}
	if s.model != "" {
		params["model"] = s.model
	}
	if s.resumeThread != "" {
		delete(params, "ephemeral")
		params["threadId"] = s.resumeThread
		params["excludeTurns"] = true
		return "", "", s.call("thread/resume", params, "")
	}
	params["ephemeral"] = s.saveThread == nil
	return "", "", s.call("thread/start", params, "")
}
