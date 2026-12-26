package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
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
	var result modelList
	err = withLocalCLI(ctx, binary, "", func(call cliCall) error {
		return call("model/list", map[string]any{"limit": 64, "includeHidden": false}, &result)
	})
	if err != nil {
		return nil, false
	}
	return result.available(), true
}

// This connection only queries the installed Codex. It never starts a thread
// or inherits the checkout's project configuration.
type cliCall func(method string, params, result any) error

var errLocalCLI = errors.New("无法读取电脑上的 Codex 状态，请检查 Codex 版本和登录状态")

func withLocalCLI(ctx context.Context, binary, home string, query func(cliCall) error) error {
	cmd := exec.CommandContext(ctx, binary, "app-server", "--listen", "stdio://")
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "AGENTTETHER_MANAGED_CODEX=1", "CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED=1")
	if home != "" {
		cmd.Env = append(cmd.Env, "CODEX_HOME="+home)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errLocalCLI
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errLocalCLI
	}
	agentprocess.Prepare(cmd)
	if cmd.Start() != nil {
		return errLocalCLI
	}
	defer cmd.Wait()
	kill, err := agentprocess.Contain(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		return errLocalCLI
	}
	defer kill()
	stop := context.AfterFunc(ctx, kill)
	defer stop()
	in := json.NewDecoder(io.LimitReader(stdout, 4<<20))
	out := json.NewEncoder(stdin)
	id := 0
	call := func(method string, params, result any) error {
		id++
		if out.Encode(map[string]any{"method": method, "params": params, "id": id}) != nil {
			return errLocalCLI
		}
		for {
			var frame rpcMessage
			if in.Decode(&frame) != nil {
				return errLocalCLI
			}
			if frame.Method != "" || string(frame.ID) != strconv.Itoa(id) {
				continue
			}
			if len(frame.Result) == 0 || string(frame.Result) == "null" || (result != nil && json.Unmarshal(frame.Result, result) != nil) {
				return errLocalCLI
			}
			return nil
		}
	}
	init := map[string]any{"clientInfo": map[string]string{"name": "agenttether", "version": "1"}}
	if home != "" {
		init["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	if call("initialize", init, nil) != nil || out.Encode(map[string]string{"method": "initialized"}) != nil {
		return errLocalCLI
	}
	return query(call)
}
