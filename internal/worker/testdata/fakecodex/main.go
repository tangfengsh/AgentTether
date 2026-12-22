package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type message struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
	Result struct{ Decision string }
}

func main() {
	input := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	var outputLock sync.Mutex
	send := func(v any) {
		outputLock.Lock()
		defer outputLock.Unlock()
		if out.Encode(v) != nil {
			os.Exit(1)
		}
	}
	response := func(id json.RawMessage, value any) { send(map[string]any{"id": id, "result": value}) }
	event := func(method string, fields map[string]any) {
		fields["threadId"] = "test-thread"
		send(map[string]any{"method": method, "params": fields})
	}
	turn := func(status string) map[string]string { return map[string]string{"id": "test-turn", "status": status} }
	approval := func(id int, command string) {
		cwd, _ := os.Getwd()
		send(map[string]any{"id": id, "method": "item/commandExecution/requestApproval", "params": map[string]any{
			"threadId": "test-thread", "turnId": "test-turn", "itemId": fmt.Sprint(id), "cwd": cwd, "command": command, "kind": "command",
		}})
	}
	fileApproval := func(id int, path string) {
		itemID := fmt.Sprint(id)
		event("item/started", map[string]any{"turnId": "test-turn", "item": map[string]any{
			"id": itemID, "type": "fileChange", "status": "inProgress",
			"changes": []map[string]string{{"path": path, "diff": "+reviewable change"}},
		}})
		send(map[string]any{"id": id, "method": "item/fileChange/requestApproval", "params": map[string]any{
			"threadId": "test-thread", "turnId": "test-turn", "itemId": itemID,
		}})
	}
	var thread struct {
		Model, ThreadID string
		Ephemeral       bool
	}
	resumed := false
	for input.Scan() {
		var m message
		if json.Unmarshal(input.Bytes(), &m) != nil {
			os.Exit(1)
		}
		switch m.Method {
		case "initialize":
			response(m.ID, map[string]any{})
		case "model/list":
			response(m.ID, map[string]any{"data": []any{map[string]any{"model": "fixture", "displayName": "Fixture", "isDefault": true, "defaultReasoningEffort": "high", "supportedReasoningEfforts": []any{map[string]string{"reasoningEffort": "high"}}}}})
		case "thread/start", "thread/resume":
			_ = json.Unmarshal(m.Params, &thread)
			if m.Method == "thread/resume" {
				resumed = thread.ThreadID == "test-thread"
				history, err := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "fixture"))
				if !resumed || err != nil || string(history) != "original" {
					os.Exit(21)
				}
			}
			response(m.ID, map[string]any{"thread": map[string]string{"id": "test-thread"}})
		case "turn/start":
			var p struct {
				Cwd, Effort    string
				Input          []struct{ Text string }
				ApprovalPolicy string
				SandboxPolicy  struct {
					Type          string
					NetworkAccess bool
				}
			}
			_ = json.Unmarshal(m.Params, &p)
			root, _ := os.Getwd()
			sameRoot := p.Cwd == root || (runtime.GOOS == "windows" && strings.EqualFold(p.Cwd, root))
			if !sameRoot || p.ApprovalPolicy != "on-request" || p.SandboxPolicy.Type != "workspaceWrite" || p.SandboxPolicy.NetworkAccess {
				os.Exit(2)
			}
			if len(p.Input) == 1 && p.Input[0].Text == "Edit shared checkout fixture" {
				dir := filepath.Join(os.Getenv("CODEX_HOME"), "sessions")
				if thread.Ephemeral || os.MkdirAll(dir, 0700) != nil || os.WriteFile(filepath.Join(dir, "fixture"), []byte("original"), 0600) != nil {
					os.Exit(22)
				}
				if filepath.Base(root) != "checkout" || filepath.Base(os.Getenv("CODEX_HOME")) != ".codex" || os.WriteFile("shared.txt", []byte("done"), 0600) != nil || os.WriteFile("retained.txt", []byte("keep"), 0600) != nil {
					os.Exit(17)
				}
				response(m.ID, map[string]any{"turn": turn("inProgress")})
				event("turn/completed", map[string]any{"turn": turn("completed")})
				continue
			}
			if len(p.Input) == 1 && p.Input[0].Text == "Continue shared edits" {
				data, err := os.ReadFile("shared.txt")
				other, e := os.ReadFile("retained.txt")
				if !resumed || err != nil || e != nil || string(other) != "keep" || !strings.HasPrefix(string(data), "done") || os.WriteFile("shared.txt", append(data, '!'), 0600) != nil {
					os.Exit(23)
				}
				response(m.ID, map[string]any{"turn": turn("inProgress")})
				event("turn/completed", map[string]any{"turn": turn("completed")})
				continue
			}
			if len(p.Input) == 1 && p.Input[0].Text == "Check dispatch model" {
				if thread.Model != "fixture" || p.Effort != "high" {
					os.Exit(10)
				}
				response(m.ID, map[string]any{"turn": turn("inProgress")})
				event("turn/completed", map[string]any{"turn": turn("completed")})
				continue
			}
			if fixture := os.Getenv("AGENTTETHER_TEST_WORKFLOW_STARTS"); fixture != "" && len(p.Input) == 1 {
				if _, prompt, found := strings.Cut(p.Input[0].Text, "AgentTether workflow step: "); found {
					role, _, _ := strings.Cut(prompt, ". ")
					checkout, err := exec.Command("git", "rev-parse", "HEAD").Output()
					value := "2\n"
					if strings.Contains(p.Input[0].Text, "baseline only") {
						value = "1\n"
					}
					if strings.Contains(p.Input[0].Text, "Change the fixture value to 3.") {
						value = "3\n"
					}
					if strings.Contains(p.Input[0].Text, "[Assignment] second module") && role == "develop" {
						if os.WriteFile(filepath.Join(root, "second.txt"), []byte("merged"), 0600) != nil {
							os.Exit(8)
						}
					} else if err != nil || !runWorkflowFixture(root, fixture, role, strings.TrimSpace(string(checkout)), value) {
						os.Exit(7)
					}
					event("turn/started", map[string]any{"turn": turn("inProgress")})
					response(m.ID, map[string]any{"turn": turn("inProgress")})
					verdict := "Verified workflow fixture.\nAT_WORKFLOW_PASS"
					if role == "regression" && strings.Contains(p.Input[0].Text, "require both") {
						if _, err := os.Stat(filepath.Join(root, "second.txt")); err != nil || !strings.Contains(p.Input[0].Text, "[Upstream reports") {
							os.Exit(9)
						}
					}
					if role == "review" && strings.Contains(p.Input[0].Text, "tools unavailable") {
						verdict = "Missing tools.\nAT_WORKFLOW_FAIL"
					}
					if role == "review" && strings.Contains(p.Input[0].Text, "defective") {
						verdict = "Missing value.\nAT_WORKFLOW_DEFECT"
					}
					if role == "review" || role == "regression" {
						verdict = strings.Replace(verdict, "\nAT_WORKFLOW_", "\nAT_WORKFLOW_COMMIT "+strings.TrimSpace(string(checkout))+"\nAT_WORKFLOW_", 1)
					}
					event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": verdict})
					event("turn/completed", map[string]any{"turn": turn("completed")})
					continue
				}
			}
			if len(p.Input) == 1 && p.Input[0].Text == "Run in the new project." {
				if _, err := os.Stat(filepath.Join(root, ".linked-project-fixture")); err != nil {
					os.Exit(5)
				}
			}
			if os.Getenv("AGENTTETHER_TEST_RECORD_STARTS") == "1" {
				f, err := os.OpenFile(filepath.Join(root, ".task-starts"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
				if err != nil {
					os.Exit(6)
				}
				_, err = f.WriteString("start\n")
				_ = f.Close()
				if err != nil {
					os.Exit(6)
				}
			}
			event("turn/started", map[string]any{"turn": turn("inProgress")})
			response(m.ID, map[string]any{"turn": turn("inProgress")})
			event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": "initial output"})
			approval(101, "test protected operation")
			if len(p.Input) == 1 && p.Input[0].Text == "offline replay exercise" {
				go func() {
					deadline := time.Now().Add(20 * time.Second)
					for {
						if _, err := os.Stat(filepath.Join(root, ".replay-release")); err == nil {
							break
						}
						if time.Now().After(deadline) {
							os.Exit(4)
						}
						time.Sleep(20 * time.Millisecond)
					}
					event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": "managed output while disconnected"})
					event("turn/completed", map[string]any{"turn": turn("completed")})
				}()
			}
		case "turn/steer":
			var p struct {
				ExpectedTurnID string `json:"expectedTurnId"`
				Input          []struct{ Text string }
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.ExpectedTurnID != "test-turn" || len(p.Input) != 1 {
				os.Exit(3)
			}
			response(m.ID, map[string]string{"turnId": "test-turn"})
			event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": p.Input[0].Text})
		case "turn/interrupt":
			response(m.ID, map[string]any{})
			event("turn/completed", map[string]any{"turn": turn("interrupted")})
		case "":
			switch string(m.ID) {
			case "101":
				event("serverRequest/resolved", map[string]any{"requestId": 101})
				event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": "first approval " + m.Result.Decision})
				approval(102, "second protected operation")
			case "102":
				event("serverRequest/resolved", map[string]any{"requestId": 102})
				event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": "second approval " + m.Result.Decision})
				fileApproval(103, "review.txt")
			case "103":
				event("serverRequest/resolved", map[string]any{"requestId": 103})
				event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": "file approval " + m.Result.Decision})
				fileApproval(104, "../outside.txt")
			case "104":
				event("serverRequest/resolved", map[string]any{"requestId": 104})
				event("item/agentMessage/delta", map[string]any{"turnId": "test-turn", "delta": "outside approval " + m.Result.Decision})
			}
		}
	}
}

func runWorkflowFixture(root, ledger, role, commit, expected string) bool {
	file := filepath.Join(root, "value.txt")
	if role == "develop" {
		if err := os.WriteFile(file, []byte(expected), 0600); err != nil {
			return false
		}
	} else {
		value, err := os.ReadFile(file)
		if err != nil || string(value) != expected {
			return false
		}
	}
	log, err := os.OpenFile(ledger, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return false
	}
	_, err = fmt.Fprintln(log, role, commit)
	closeErr := log.Close()
	return err == nil && closeErr == nil
}
