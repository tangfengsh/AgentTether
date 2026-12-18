package codex

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"time"

	"agenttether/internal/agentprocess"
	"agenttether/internal/protocol"
)

// CLIModels also works on dispatch-only Workers without a desktop control socket.
// Never create a thread or read any project contents to discover model IDs.
func CLIModels(parent context.Context, configured string) ([]protocol.CodexModel, bool) {
	binary, err := BinaryPath(configured)
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "app-server", "--listen", "stdio://")
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "AGENTTETHER_MANAGED_CODEX=1", "CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, false
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	agentprocess.Prepare(cmd)
	if cmd.Start() != nil {
		return nil, false
	}
	defer cmd.Wait()
	kill, err := agentprocess.Contain(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, false
	}
	defer kill()
	stop := context.AfterFunc(ctx, kill)
	defer stop()
	in := json.NewDecoder(io.LimitReader(stdout, 4<<20))
	for i, request := range []string{
		`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"agenttether","version":"1"}}}`,
		`{"method":"initialized"}
{"id":2,"method":"model/list","params":{"limit":64,"includeHidden":false}}`,
	} {
		if _, err := io.WriteString(stdin, request+"\n"); err != nil {
			return nil, false
		}
		var frame rpcMessage
		for {
			frame = rpcMessage{}
			if in.Decode(&frame) != nil {
				return nil, false
			}
			if string(frame.ID) == []string{"1", "2"}[i] {
				break
			}
		}
		if len(frame.Result) == 0 {
			return nil, false
		}
		if i == 1 {
			var result modelList
			if json.Unmarshal(frame.Result, &result) == nil {
				return result.available(), true
			}
		}
	}
	return nil, false
}
