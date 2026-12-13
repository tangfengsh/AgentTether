package worker

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

func (w *taskWorker) executeSessionAction(action protocol.SessionAction) {
	defer func() {
		w.actingOnSession.Store(false)
		w.notify()
	}()
	event := protocol.Event{
		Kind: "session_action_result", NativeSessionID: action.ThreadID, TurnID: action.TurnID,
		ProjectID: action.ProjectID, ControlID: action.ID, Text: "已请求停止当前回合", Agent: action.Agent,
	}
	if err := w.applySessionAction(action); err != nil {
		event.Text = err.Error()
	} else {
		event.Success = true
		if action.Agent == protocol.AgentClaudeCode {
			event.Text = "当前回合已停止"
		}
	}
	if err := w.outbox.append(w.ctx, event); err != nil {
		log.Print("persist session action result: ", err)
	}
}

func (w *taskWorker) applySessionAction(action protocol.SessionAction) error {
	if !protocol.ValidID(action.ID) || !protocol.ValidID(action.ThreadID) || !protocol.ValidObservationScope(action.ProjectID) ||
		!protocol.ValidID(action.TurnID) || action.ExpiresAt <= time.Now().UnixMilli() {
		return errors.New("会话操作无效或已超时")
	}
	cfg, err := Load(w.path)
	if err != nil || cfg.Hub != w.identity.Hub || cfg.DeviceID != w.identity.DeviceID || cfg.ObserveSince == 0 {
		return errors.New("本机 Worker 配置或会话监控暂不可用")
	}
	project, ok := cfg.workspace(action.ProjectID)
	if (!ok && !cfg.ObserveAllAgentSessions) || slices.Contains(project.BlockedCodexThreads, action.ThreadID) {
		return errors.New("本机未授权远程操作这条会话")
	}
	ctx, cancel := context.WithDeadline(w.ctx, time.UnixMilli(action.ExpiresAt))
	defer cancel()
	switch {
	case action.Kind == protocol.StopTurn && action.Agent == protocol.AgentClaudeCode:
		return w.stopClaudeTurn(ctx, cfg, action)
	case action.Kind == protocol.StopTurn && action.Agent == protocol.AgentCodex:
		var root string
		if !cfg.ObserveAllAgentSessions {
			root, err = project.resolveRoot()
			if err != nil {
				return errors.New("本机授权目录暂不可用")
			}
		}
		home, err := codexHome(cfg.CodexHome)
		if err != nil {
			return errors.New("本机 Codex 配置暂不可用")
		}
		return codex.InterruptDesktopThread(ctx, w.codexEndpoint(home), root, cfg.ObserveAllAgentSessions, action.ThreadID, action.TurnID)
	default:
		return errors.New("本机 Agent 暂不支持此会话操作")
	}
}
