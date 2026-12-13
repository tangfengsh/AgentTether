package worker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

type textReplyAdapter struct {
	binary func() string
	send   func(*taskWorker, Config, protocol.SessionReply, func() error) error
}

var textReplyAdapters = map[string]textReplyAdapter{
	protocol.AgentClaudeCode: {binary: claudeBinary, send: (*taskWorker).resumeClaudeSession},
}

func availableTextReplyAgents() []string {
	var agents []string
	for id, adapter := range textReplyAdapters {
		if adapter.binary() != "" {
			agents = append(agents, id)
		}
	}
	return agents
}

func claudeBinary() string {
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path
	}
	home, _ := os.UserHomeDir()
	if path, err := exec.LookPath(filepath.Join(home, ".local", "bin", name)); err == nil && filepath.IsAbs(path) {
		return path
	}
	return ""
}

var claudeSessionUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

// The fixed prefix keeps historical transcript scans from doing an echo lookup for ordinary messages.
const claudeReplyUUIDPrefix = "a39ec101-"

var errClaudeReplyUnconfirmed = errors.New("Claude Code 送达待确认，请先核对原会话")

func claudeReplyUUID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s%x-4%03x-8%03x-%x", claudeReplyUUIDPrefix, sum[:2], uint16(sum[2])<<4|uint16(sum[3]&15),
		uint16(sum[4])<<4|uint16(sum[5]&15), sum[6:12])
}

type claudeSessionTarget struct {
	id, cwd    string
	transcript *os.File
}

func claudeReplyTarget(ctx context.Context, cfg Config, reply protocol.SessionReply) (claudeSessionTarget, error) {
	var target claudeSessionTarget
	var rootPath string
	for _, source := range agentTranscriptSources() {
		if source.agent == protocol.AgentClaudeCode {
			rootPath = source.path
			break
		}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return target, errors.New("找不到本机 Claude Code 会话目录")
	}
	defer root.Close()

	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.Contains(name, "/") {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !strings.Contains(name, "/") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		candidate := strings.TrimSuffix(filepath.Base(name), ".jsonl")
		if !claudeSessionUUID.MatchString(candidate) || agentTranscriptID(reply.Agent, candidate) != reply.ThreadID {
			return nil
		}
		file, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer func() {
			if target.transcript != file {
				_ = file.Close()
			}
		}()
		reader := bufio.NewReaderSize(file, 64<<10)
		for range 256 {
			line, _, err := rolloutLine(reader)
			if err != nil {
				break
			}
			var record transcriptRecord
			if json.Unmarshal(line, &record) != nil || record.IsSidechain || record.SessionID != candidate || !filepath.IsAbs(record.CWD) {
				continue
			}
			dir, err := canonicalRoot(record.CWD)
			if err != nil || projectForCWD(cfg, dir) != reply.ProjectID {
				return errors.New("这条会话的原工作目录已离开授权范围")
			}
			target = claudeSessionTarget{id: candidate, cwd: dir, transcript: file}
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return target, err
	}
	if target.transcript == nil {
		return target, errors.New("找不到可恢复的 Claude Code 原会话")
	}
	return target, nil
}

func (w *taskWorker) resumeClaudeSession(cfg Config, reply protocol.SessionReply, received func() error) error {
	until := time.UnixMilli(reply.ExpiresAt)
	ctx, cancel := context.WithDeadline(w.ctx, until)
	defer cancel()
	target, err := claudeReplyTarget(ctx, cfg, reply)
	if err != nil {
		return err
	}
	defer target.transcript.Close()
	id, cwd := target.id, target.cwd
	binary := claudeBinary()
	if binary == "" {
		return errors.New("本机未找到 Claude Code CLI")
	}

	if err := prepareClaudeReply(ctx, binary, target, reply); err != nil {
		return err
	}

	uuid := claudeReplyUUID(reply.ID)
	if _, err := w.outbox.db.ExecContext(ctx, "INSERT INTO agent_reply_echoes(uuid,reply_id) VALUES(?,?)", uuid, reply.ID); err != nil {
		return errors.New("无法登记这条回复，请重新打开会话核对")
	}
	input, err := json.Marshal(map[string]any{
		"type": "user", "uuid": uuid, "session_id": id, "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": reply.Text}}},
	})
	if err != nil {
		return err
	}
	offset, err := target.transcript.Seek(0, io.SeekEnd)
	if err != nil {
		return errors.New("无法核对 Claude Code 原会话的接收记录")
	}
	if ctx.Err() != nil {
		return errors.New("这次回复已超时")
	}
	run, stop := context.WithTimeout(w.ctx, 20*time.Minute)
	defer stop()

	cmd := exec.CommandContext(run, binary, "--resume", id, "--print", "--verbose", "--input-format", "stream-json",
		"--output-format", "stream-json", "--replay-user-messages", "--permission-mode", "manual", "--permission-prompts", "none")
	cmd.Dir = cwd
	cmd.Stdin = bytes.NewReader(append(input, '\n'))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return errors.New("Claude Code 无法启动")
	}
	stopReading := context.AfterFunc(run, func() { _ = stdout.Close() })
	defer stopReading()
	type exitStatus struct{ replayed, succeeded bool }
	exited := make(chan exitStatus, 1)
	replay := make(chan struct{}, 1)
	go func() {
		var status exitStatus
		scan := bufio.NewScanner(stdout)
		scan.Buffer(make([]byte, 64<<10), maxRolloutRecord)
		for scan.Scan() {
			var record struct {
				Type, UUID string
				SessionID  string `json:"session_id"`
				IsError    bool   `json:"is_error"`
			}
			if json.Unmarshal(scan.Bytes(), &record) != nil || record.SessionID != id {
				continue
			}
			if !status.replayed && record.Type == "user" && record.UUID == uuid {
				status.replayed = true
				replay <- struct{}{}
			}
			if record.Type == "result" {
				status.succeeded = !record.IsError
			}
		}
		if scan.Err() != nil {
			stop()
		}
		if err := cmd.Wait(); err != nil {
			status.succeeded = false
		}
		exited <- status
	}()

	// Claude can record the user input before emitting the stream JSON echo.
	// Confirm delivery by either signal and keep the run deadline independent.
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	receiptDeadline, transcriptCheck := timer.C, ticker.C
	reader := bufio.NewReaderSize(target.transcript, 64<<10)
	accepted, readErrorLogged := false, false
	var receiptErr error
	localReceipt := func() bool {
		found, err := readClaudeReplyReceipt(target.transcript, reader, &offset, id, uuid)
		if err != nil && !readErrorLogged {
			log.Printf("read Claude reply receipt: %v", err)
			readErrorLogged = true
		}
		return found
	}
	confirm := func() {
		if accepted {
			return
		}
		accepted = true
		timer.Stop()
		ticker.Stop()
		receiptDeadline, transcriptCheck = nil, nil
		receiptErr = received()
		if receiptErr != nil {
			log.Printf("persist Claude reply receipt: %v", receiptErr)
		}
	}
	for {
		select {
		case <-replay:
			confirm()
		case <-transcriptCheck:
			if localReceipt() {
				confirm()
			}
		case <-receiptDeadline:
			if localReceipt() {
				confirm()
			} else {
				stop()
			}
		case status := <-exited:
			if !accepted && (status.replayed || localReceipt()) {
				confirm()
			}
			if !accepted {
				return errClaudeReplyUnconfirmed
			}
			if receiptErr != nil {
				receiptErr = received()
			}
			if !status.succeeded {
				event := protocol.Event{Kind: "local_turn_resolved", NativeSessionID: reply.ThreadID,
					ProjectID: reply.ProjectID, Agent: reply.Agent, ControlID: reply.ID}
				if err := w.outbox.append(w.ctx, event); err != nil {
					log.Printf("persist ended Claude turn: %v", err)
				} else {
					w.notify()
				}
				return errors.New("Claude Code 已接收回复，但本轮运行未正常结束")
			}
			return receiptErr
		}
	}
}

type claudeLocalSession struct {
	ID, SessionID, Status, Kind, CWD string
	SnakeSessionID                   string `json:"session_id"`
	PID                              int
	StartedAt                        int64
}

func listClaudeSessions(ctx context.Context, binary, cwd string) ([]claudeLocalSession, error) {
	list := exec.CommandContext(ctx, binary, "agents", "--json")
	list.Dir = cwd
	active, err := list.Output()
	if err != nil {
		return nil, errors.New("无法确认 Claude Code 原会话是否仍在运行")
	}
	var sessions []claudeLocalSession
	if err := json.Unmarshal(active, &sessions); err != nil || sessions == nil {
		return nil, errors.New("无法读取本机 Claude Code 会话状态")
	}
	return sessions, nil
}

type claudeTerminalOpen struct {
	canHandoff bool
}

func (session claudeLocalSession) matches(id string) bool {
	return session.ID == id || session.SessionID == id || session.SnakeSessionID == id
}

func claudeSessionActive(ctx context.Context, binary, cwd, id string) (bool, error) {
	sessions, err := listClaudeSessions(ctx, binary, cwd)
	if err != nil {
		return false, err
	}
	for _, session := range sessions {
		if session.matches(id) {
			return true, nil
		}
	}
	return false, nil
}

func (claudeTerminalOpen) Error() string {
	return "Claude Code 原会话仍在本机运行，等会话关闭后可继续"
}

func prepareClaudeReply(ctx context.Context, binary string, target claudeSessionTarget, reply protocol.SessionReply) error {
	file, err := target.transcript.Stat()
	if err != nil {
		return errors.New("无法核实 Claude Code 原会话")
	}
	sessions, err := listClaudeSessions(ctx, binary, target.cwd)
	if err != nil {
		return err
	}
	var active *claudeLocalSession
	for _, session := range sessions {
		if !session.matches(target.id) {
			continue
		}
		if active != nil {
			return claudeTerminalOpen{}
		}
		active = &session
	}
	if active == nil {
		return nil
	}
	canHandoff := active.PID > 1 && active.StartedAt > 0 && sameClaudeWorkspace(active.CWD, target.cwd) &&
		((active.Kind == "interactive" && runtime.GOOS == "darwin") || (active.Kind == "background" && protocol.ValidID(active.ID)))
	open := claudeTerminalOpen{canHandoff: canHandoff}
	if !reply.ClaudeHandoff || !canHandoff || active.Status != "idle" {
		return open
	}
	// A fresh prompt can arrive in the original terminal before the handoff.
	current, err := target.transcript.Stat()
	if err != nil || current.Size() != file.Size() || !current.ModTime().Equal(file.ModTime()) || ctx.Err() != nil {
		return open
	}
	if active.Kind == "background" {
		err = stopClaudeBackground(ctx, binary, target.cwd, target.id, *active)
	} else {
		err = interruptClaudeForeground(ctx, binary, *active)
	}
	if err != nil {
		return open
	}
	return nil
}

func readClaudeReplyReceipt(file *os.File, reader *bufio.Reader, offset *int64, sessionID, uuid string) (bool, error) {
	if _, err := file.Seek(*offset, io.SeekStart); err != nil {
		return false, err
	}
	reader.Reset(file)
	for {
		line, size, err := rolloutLine(reader)
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		*offset += size
		var record transcriptRecord
		if json.Unmarshal(line, &record) == nil && record.Type == "user" && !record.IsMeta && !record.IsSidechain &&
			record.SessionID == sessionID && record.UUID == uuid {
			return true, nil
		}
	}
}
