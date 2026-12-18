package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"agenttether/internal/agentprocess"
	"agenttether/internal/protocol"
)

func (w *taskWorker) refreshClaudeModels() {
	empty := []protocol.CodexModel{}
	w.claudeModels.Store(&empty)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		models := empty
		if binary := claudeBinary(); binary != "" {
			models = claudeWorkflowModels(w.ctx, binary)
		}
		w.claudeModels.Store(&models)
		select {
		case <-w.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Initialize the SDK control channel only. No prompt, session, or project context.
func claudeWorkflowModels(parent context.Context, binary string) []protocol.CodexModel {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "agenttether-models-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, binary, "--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--no-session-persistence")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"models","request":{"subtype":"initialize"}}` + "\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	agentprocess.Prepare(cmd)
	if cmd.Start() != nil {
		return nil
	}
	defer cmd.Wait()
	kill, err := agentprocess.Contain(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		return nil
	}
	defer kill()
	stop := context.AfterFunc(ctx, kill)
	defer stop()
	return parseClaudeModels(out)
}

func parseClaudeModels(out io.Reader) []protocol.CodexModel {
	scanner := bufio.NewScanner(io.LimitReader(out, 4<<20))
	scanner.Buffer(nil, 2<<20)
	models := []protocol.CodexModel{}
	for scanner.Scan() {
		var frame struct {
			Type     string
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					Models []struct{ Value, DisplayName string }
				}
			}
		}
		if json.Unmarshal(scanner.Bytes(), &frame) != nil || frame.Type != "control_response" || frame.Response.ID != "models" {
			continue
		}
		seen := map[string]bool{}
		for _, m := range frame.Response.Response.Models {
			if m.Value == "default" || !protocol.ValidWorkflowModel(m.Value) || seen[m.Value] {
				continue
			}
			seen[m.Value] = true
			if !protocol.ValidName(m.DisplayName) {
				m.DisplayName = m.Value
			}
			if !protocol.ValidName(m.DisplayName) {
				continue
			}
			models = append(models, protocol.CodexModel{ID: m.Value, Name: m.DisplayName})
			if len(models) == 64 {
				break
			}
		}
		break
	}
	return models
}
