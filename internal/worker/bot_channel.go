package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

// Mailboxes are per invocation, outside the repository, and carry no Hub
// credential. Codex can use them with network access disabled. Only a role and
// a description cross from the Agent to the Worker.
const botChannelPrefix = "agenttether-bot-"

type botCall struct {
	ID     string `json:"id"`
	Role   string `json:"role"`
	Prompt string `json:"prompt"`
}
type botReply struct {
	ID    string `json:"id"`
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

func (req botCall) valid() bool {
	return protocol.ValidID(req.ID) && protocol.ValidID(req.Role) && strings.TrimSpace(req.Prompt) != "" && utf8.ValidString(req.Prompt) && len(req.Prompt) <= protocol.MaxPrompt && safeText(req.Prompt) == req.Prompt
}
func readBotFile(dir *os.Root, name string, v any) error {
	info, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 96<<10 {
		return errors.New("invalid Bot message")
	}
	f, err := dir.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 96<<10))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func putBotFile(dir *os.Root, name string, v any) error {
	tmp := ".write-" + protocol.Token()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	err = json.NewEncoder(f).Encode(v)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return dir.Rename(tmp, name)
}

// RequestBot is the local CLI/Skill contract. It waits for this invocation's
// response; cancellation, an expired task, or a concurrent call is explicit.
func RequestBot(ctx context.Context, channel, role, prompt string) (string, error) {
	call := botCall{ID: "call-" + protocol.Token(), Role: role, Prompt: strings.ReplaceAll(prompt, "\r\n", "\n")}
	if !call.valid() || !filepath.IsAbs(channel) || !strings.HasPrefix(filepath.Base(channel), botChannelPrefix) {
		return "", errors.New("无效的 Bot 请求或当前任务未启用交接")
	}
	dir, err := os.OpenRoot(channel)
	if err != nil {
		return "", errors.New("Bot 请求通道已关闭")
	}
	defer dir.Close()
	if err = dir.Mkdir("busy", 0700); err != nil {
		return "", errors.New("已有 Bot 正在接手，请等待其返回")
	}
	defer dir.Remove("busy")
	if err = putBotFile(dir, "request", call); err != nil {
		return "", err
	}
	ticker := time.NewTicker(125 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
			if _, err := os.Stat(channel); err != nil {
				return "", errors.New("Bot 请求通道已关闭")
			}
			var reply botReply
			err = readBotFile(dir, "result-"+call.ID, &reply)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || reply.ID != call.ID {
				return "", errors.New("Bot 返回的任务标识不匹配")
			}
			_ = dir.Remove("result-" + call.ID)
			if reply.Error != "" {
				return "", errors.New(reply.Error)
			}
			return reply.Text, nil
		}
	}
}

type botChannel struct {
	path string
	root *os.Root
}

func newBotChannel() (*botChannel, error) {
	path, err := os.MkdirTemp("", botChannelPrefix)
	if err != nil {
		return nil, err
	}
	real, err := canonicalRoot(path)
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	return &botChannel{path: real, root: root}, nil
}
func (ch *botChannel) close() {
	ch.root.Close()
	os.RemoveAll(ch.path)
}
func (ch *botChannel) receive() (botCall, error) {
	var req botCall
	if err := ch.root.Rename("request", "reading"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return req, nil
		}
		return req, err
	}
	defer ch.root.Remove("reading")
	if err := readBotFile(ch.root, "reading", &req); err != nil || !req.valid() {
		return req, errors.New("无效的 Bot 请求")
	}
	return req, nil
}
