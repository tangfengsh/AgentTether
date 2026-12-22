package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"time"

	"agenttether/internal/agentprocess"
	"agenttether/internal/protocol"
)

type claudeTaskFrame struct {
	SessionID    string `json:"session_id"`
	Type, Result string
	IsError      bool   `json:"is_error"`
	RequestID    string `json:"request_id"`
	ParentToolID string `json:"parent_tool_use_id"`
	Request      struct {
		Subtype, Title string
		ToolName       string `json:"tool_name"`
		Input          json.RawMessage
	}
	Event struct {
		Type  string
		Delta struct{ Type, Text string }
	}
	Message struct {
		Content []struct {
			Type, Text, Name string
			Input            json.RawMessage
		}
	}
}

type claudeTaskApproval struct {
	requestID  string
	input      json.RawMessage
	expires    time.Time
	canApprove bool
	questions  int
}

func (a claudeTaskApproval) closed(id string, success bool) protocol.Event {
	event := protocol.Event{Kind: "approval_closed", ApprovalID: id}
	if a.questions != 0 {
		event.Tool, event.Success = protocol.ClaudeQuestionTool, success
	}
	return event
}

// Ordinary managed tasks stay ephemeral. Shared sessions persist only in their isolated home.
func runClaudeTaskWithModel(parent context.Context, binary, root, prompt, model string, controls <-chan protocol.Control, emit func(protocol.Event), assistantText func(string)) (string, string) {
	return runClaudeWithEnv(parent, binary, root, prompt, model, controls, emit, assistantText, nil, nil)
}
func runClaudeWithEnv(parent context.Context, binary, root, prompt, model string, controls <-chan protocol.Control, emit func(protocol.Event), assistantText func(string), env []string, session *sharedAgentSession) (string, string) {
	if binary == "" {
		return "failed", "执行电脑上未找到 Claude Code CLI"
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	args := []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
		"--include-partial-messages", "--permission-mode", "manual", "--permission-prompts", "host",
		"--permission-prompt-tool", "stdio"}
	if session == nil {
		args = append(args, "--no-session-persistence")
	} else if session.thread != "" {
		args = append(args, "--resume", session.thread)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = env
	cmd.Dir, cmd.Stderr = root, io.Discard
	input, err := cmd.StdinPipe()
	if err != nil {
		return "failed", "无法打开 Claude Code 输入"
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return "failed", "无法打开 Claude Code 输出"
	}
	defer output.Close()
	agentprocess.Prepare(cmd)
	if err := cmd.Start(); err != nil {
		return "failed", "无法启动本机 Claude Code"
	}
	kill, err := agentprocess.Contain(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return "failed", "无法接管 Claude Code 进程"
	}
	stopOnCancel := context.AfterFunc(ctx, kill)
	defer func() {
		stopOnCancel()
		kill()
		_ = output.Close()
		_ = cmd.Wait()
	}()
	frames := readClaudeTaskFrames(ctx, output)
	enc := json.NewEncoder(input)
	if err := sendClaudeTaskPrompt(enc, prompt); err != nil {
		return "failed", "Claude Code 未接收任务"
	}
	emit(protocol.Event{Kind: "running"})
	if session == nil || session.job.Shared.Turn == 0 {
		emit(protocol.Event{Kind: "user_message", Text: prompt})
	}

	var queued []string
	var streamed, answered bool
	approvals := make(map[string]claudeTaskApproval)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	closeApproval := func(id string, allow bool) error {
		approval := approvals[id]
		delete(approvals, id)
		err := sendClaudeTaskApproval(enc, approval, allow)
		emit(approval.closed(id, err == nil && allow))
		return err
	}
	ack := func(id, detail string, ok bool) {
		emit(protocol.Event{Kind: "control_result", ControlID: id, Text: detail, Success: ok})
	}
	outputText := func(text string) {
		if text != "" {
			emit(protocol.Event{Kind: "output", Text: safeText(text)})
		}
	}
	for {
		select {
		case <-ctx.Done():
			return "failed", "本机 Worker 已停止"
		case frame, ok := <-frames:
			if !ok {
				return "failed", "Claude Code 未返回任务结果，请检查本机登录状态和 CLI 版本"
			}
			if session != nil && frame.SessionID != "" && frame.ParentToolID == "" {
				if err := session.save(frame.SessionID); err != nil {
					return "failed", "Claude Code 会话标识不匹配或无法保存"
				}
			}
			switch frame.Type {
			case "stream_event":
				if frame.ParentToolID != "" {
					continue
				}
				if frame.Event.Type == "message_start" {
					streamed = false
				}
				if frame.Event.Delta.Type == "text_delta" {
					streamed, answered = true, true
					outputText(frame.Event.Delta.Text)
				}
			case "assistant":
				for _, block := range frame.Message.Content {
					switch block.Type {
					case "text":
						if !streamed && frame.ParentToolID == "" {
							outputText(block.Text)
							answered = answered || block.Text != ""
						}
					case "tool_use":
						if block.Name != protocol.ClaudeQuestionTool {
							emit(transcriptTool(block.Name, block.Input))
						}
					}
				}
				streamed = false
			case "control_request":
				if frame.RequestID == "" {
					continue
				}
				approval := claudeTaskApproval{requestID: frame.RequestID, input: frame.Request.Input, expires: time.Now().Add(2 * time.Minute)}
				if frame.Request.Subtype != "can_use_tool" || len(approvals) >= 16 || len(approval.input) == 0 {
					if err := sendClaudeTaskApproval(enc, approval, false); err != nil {
						return "failed", "Claude Code 审批通道已断开"
					}
					continue
				}
				id := "approval-" + protocol.Token()
				if frame.Request.ToolName == protocol.ClaudeQuestionTool {
					questions := claudeQuestions(approval.input)
					if len(questions) == 0 {
						if err := sendClaudeTaskApproval(enc, approval, false); err != nil {
							return "failed", "Claude Code 问答通道已断开"
						}
						continue
					}
					approval.questions = len(questions)
					approval.expires = time.Now().Add(5 * time.Minute)
					approvals[id] = approval
					emit(protocol.Event{Kind: "approval", Tool: protocol.ClaudeQuestionTool, ApprovalID: id,
						Questions: questions, ExpiresAt: approval.expires.UnixMilli()})
					continue
				}
				detail := frame.Request.ToolName + "\n" + frame.Request.Title + "\n" + string(approval.input)
				preview := safeText(detail)
				approval.canApprove = preview == detail
				approvals[id] = approval
				emit(protocol.Event{
					Kind: "approval", ApprovalID: id, CanApprove: approval.canApprove, ExpiresAt: approval.expires.UnixMilli(),
					Text: preview,
				})
			case "control_cancel_request":
				for id, approval := range approvals {
					if approval.requestID == frame.RequestID {
						delete(approvals, id)
						emit(approval.closed(id, false))
					}
				}
			case "result":
				if frame.IsError {
					return "failed", "Claude Code 运行失败，请检查本机的 Agent 状态"
				}
				if !answered {
					outputText(frame.Result)
				}
				if assistantText != nil {
					assistantText(frame.Result)
				}
				if len(queued) == 0 {
					return "completed", ""
				}
				prompt = queued[0]
				queued = queued[1:]
				if err := sendClaudeTaskPrompt(enc, prompt); err != nil {
					return "failed", "Claude Code 未接收追加指令"
				}
				emit(protocol.Event{Kind: "user_message", Text: prompt})
				answered, streamed = false, false
			}
		case control := <-controls:
			switch control.Kind {
			case "stop":
				kill()
				ack(control.ID, "已停止本机 Claude Code 任务", true)
				return "stopped", ""
			case "steer":
				if len(queued) == 16 {
					ack(control.ID, "追加指令队列已满", false)
					continue
				}
				queued = append(queued, control.Text)
				ack(control.ID, "已排队，当前回合结束后发送", true)
			case "approve", "answer":
				approval, ok := approvals[control.ApprovalID]
				if !ok || !time.Now().Before(approval.expires) {
					ack(control.ID, "Claude Code 的请求已失效", false)
					continue
				}
				if control.Kind == "answer" {
					if approval.questions == 0 || approval.questions != len(control.Answers) {
						ack(control.ID, "回答与待处理的问题不匹配", false)
						continue
					}
					updated, err := answeredClaudeInput(approval.input, control.Answers)
					if err != nil {
						ack(control.ID, "无法读取 Claude Code 的问题", false)
						continue
					}
					approval.input = updated
					approvals[control.ApprovalID] = approval
					if err := closeApproval(control.ApprovalID, true); err != nil {
						ack(control.ID, "Claude Code 未接收回答", false)
						return "failed", "Claude Code 问答通道已断开"
					}
					ack(control.ID, "已把回答发给 Claude Code", true)
					continue
				}
				if approval.questions != 0 {
					ack(control.ID, "请提交问题的回答", false)
					continue
				}
				if control.Decision == "accept" && !approval.canApprove {
					ack(control.ID, "无法完整显示 Claude Code 审批内容", false)
					continue
				}
				err := closeApproval(control.ApprovalID, control.Decision == "accept")
				if err != nil {
					ack(control.ID, "Claude Code 未接收审批决定", false)
					return "failed", "Claude Code 审批通道已断开"
				}
				ack(control.ID, "已发送审批决定", true)
			}
		case now := <-ticker.C:
			for id, approval := range approvals {
				if !now.Before(approval.expires) {
					if err := closeApproval(id, false); err != nil {
						return "failed", "Claude Code 审批通道已断开"
					}
				}
			}
		}
	}
}

func readClaudeTaskFrames(ctx context.Context, output io.Reader) <-chan claudeTaskFrame {
	messages := make(chan claudeTaskFrame, 8)
	go func() {
		defer close(messages)
		scanner := bufio.NewScanner(output)
		scanner.Buffer(make([]byte, 64<<10), maxRolloutRecord)
		for scanner.Scan() {
			var frame claudeTaskFrame
			if json.Unmarshal(scanner.Bytes(), &frame) != nil {
				continue
			}
			select {
			case messages <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return messages
}

func sendClaudeTaskPrompt(enc *json.Encoder, text string) error {
	return enc.Encode(map[string]any{
		"type": "user", "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}},
	})
}

func sendClaudeTaskApproval(enc *json.Encoder, approval claudeTaskApproval, allow bool) error {
	result := map[string]any{"behavior": "deny", "message": "Permission declined by AgentTether"}
	if allow {
		result = map[string]any{"behavior": "allow", "updatedInput": approval.input}
	}
	return enc.Encode(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": approval.requestID, "response": result,
	}})
}
