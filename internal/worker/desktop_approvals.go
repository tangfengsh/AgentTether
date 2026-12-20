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

const desktopApprovalLease = 30 * time.Second

type desktopApproval struct {
	id, project, tool, text string
	canApprove              bool
	refreshed               time.Time
}

func (w *taskWorker) observeDesktopApprovals() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	pending := map[string]desktopApproval{}
	var lastError string
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
		}
		cfg, err := Load(w.path)
		if err != nil || cfg.Hub != w.identity.Hub || cfg.DeviceID != w.identity.DeviceID || cfg.ObserveSince == 0 {
			continue
		}
		home, err := codexHome(cfg.CodexHome)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(w.ctx, 2*time.Second)
		waiting, err := codex.DesktopWaitingApprovals(ctx, w.codexEndpoint(home))
		cancel()
		if err != nil {
			continue // The lease lapses if the desktop daemon stops reporting.
		}
		if err := w.syncDesktopApprovals(cfg, home, waiting, pending, time.Now()); err != nil {
			if w.ctx.Err() == nil && lastError != err.Error() {
				log.Printf("sync desktop approvals: %v", err)
				lastError = err.Error()
			}
		} else {
			lastError = ""
		}
	}
}

func (w *taskWorker) syncDesktopApprovals(cfg Config, home string, waiting map[string]string, pending map[string]desktopApproval, now time.Time) error {
	for id, approval := range pending {
		if cwd, ok := waiting[id]; ok && projectForCWD(cfg, cwd) == approval.project {
			continue
		}
		event := protocol.Event{
			Kind: "local_approval_resolved", NativeSessionID: id, ProjectID: approval.project,
			Tool: approval.tool, ApprovalID: approval.id, CreatedAt: now.UnixMilli(),
		}
		if err := w.outbox.append(w.ctx, event); err != nil {
			return err
		}
		delete(pending, id)
		w.notify()
	}
	for id, cwd := range waiting {
		project := projectForCWD(cfg, cwd)
		if project == "" {
			continue
		}
		approval, exists := pending[id]
		if exists && now.Sub(approval.refreshed) < desktopApprovalLease/3 {
			continue
		}
		next := desktopApproval{id: protocol.SessionID(cfg.DeviceID, "desktop-approval", id), project: project,
			tool: protocol.DesktopApprovalTool, text: "Codex 正在等待本机授权，请在原会话中查看请求。"}
		ctx, cancel := context.WithTimeout(w.ctx, 850*time.Millisecond)
		details, err := codex.DesktopCommandRequest(ctx, w.codexEndpoint(home), id, "", "")
		cancel()
		if err == nil {
			next.id, next.tool, next.text, next.canApprove = details.ID, protocol.DesktopCommandApprovalTool, details.Text, details.CanApprove
		}
		if exists && approval.id != next.id {
			if err := w.outbox.append(w.ctx, protocol.Event{Kind: "local_approval_resolved", NativeSessionID: id, ProjectID: approval.project,
				Tool: approval.tool, ApprovalID: approval.id, CreatedAt: now.UnixMilli()}); err != nil {
				return err
			}
		}
		approval = next
		event := protocol.Event{
			Kind: "approval", NativeSessionID: id, ProjectID: project, Tool: approval.tool, CanApprove: approval.canApprove,
			ApprovalID: approval.id, CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(desktopApprovalLease).UnixMilli(),
			Text: approval.text,
		}
		if project == protocol.AllAgentSessionsID {
			event.Workspace = observedWorkspace(cwd)
		}
		if err := w.outbox.append(w.ctx, event); err != nil {
			return err
		}
		approval.refreshed = now
		pending[id] = approval
		w.notify()
	}
	return nil
}

func (w *taskWorker) applyDesktopDecision(decision protocol.DesktopDecision) {
	defer func() { w.decidingDesktop.Store(false); w.notify() }()
	event := protocol.Event{Kind: "desktop_approval_result", NativeSessionID: decision.ThreadID, ProjectID: decision.ProjectID, ApprovalID: decision.ApprovalID}
	if decision.Decision == "answer" {
		event.Tool = protocol.CodexQuestionTool
	} else if decision.Decision == "claude_answer" {
		event.Tool, event.Agent, event.TurnID = protocol.ClaudeQuestionTool, protocol.AgentClaudeCode, decision.TurnID
	}
	if err := w.sendDesktopDecision(decision); err != nil {
		event.Text = err.Error()
	} else if decision.Decision == "claude_answer" {
		event.Success, event.Text = true, "已将回答发给 Claude Code"
		if decision.ClaudeHandoff {
			event.Text = "已在 Claude Code 原会话发送回答"
		}
	} else if decision.Decision == "answer" {
		event.Success = true
		event.Text = "Codex 已接收回答"
	} else {
		event.Success = true
		event.Text = "原会话的审批请求已关闭"
	}
	if err := w.outbox.append(w.ctx, event); err != nil {
		log.Printf("persist desktop approval result: %v", err)
	}
}

func (w *taskWorker) sendDesktopDecision(decision protocol.DesktopDecision) error {
	cfg, err := Load(w.path)
	if err != nil || cfg.DeviceID != w.identity.DeviceID || cfg.Hub != w.identity.Hub || cfg.ObserveSince == 0 ||
		!protocol.ValidID(decision.ThreadID) || !protocol.ValidID(decision.ApprovalID) ||
		(decision.Decision != "accept" && decision.Decision != "decline" && decision.Decision != "answer" && decision.Decision != "claude_answer") {
		return errors.New("本机未授权处理这条审批")
	}
	ctx, cancel := context.WithDeadline(w.ctx, time.UnixMilli(decision.ExpiresAt))
	defer cancel()
	if decision.Decision == "claude_answer" {
		if ctx.Err() != nil || decision.Answer != "" || !protocol.ValidID(decision.TurnID) ||
			!protocol.ValidQuestionAnswers(decision.Answers) || !claudeReplyAllowed(cfg, decision.ProjectID, decision.ThreadID) {
			return errors.New("Claude Code 回答已过期或未获授权")
		}
		if decision.ClaudeHandoff {
			return w.handoffClaudeAnswer(ctx, cfg, decision)
		}
		return w.outbox.sendClaudeAnswer(ctx, cfg, decision)
	}
	if decision.ClaudeHandoff || len(decision.Answers) != 0 {
		return errors.New("无效的审批决定")
	}
	home, err := codexHome(cfg.CodexHome)
	if err != nil {
		return errors.New("本机 Codex 配置不可用")
	}
	endpoint := w.codexEndpoint(home)
	if decision.Decision == "answer" {
		project, ok := cfg.workspace(decision.ProjectID)
		if (!ok && !cfg.ObserveAllAgentSessions) || slices.Contains(project.BlockedCodexThreads, decision.ThreadID) {
			return errors.New("本机未授权这条会话接收远程回复")
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := codex.AnswerDesktopQuestion(ctx, endpoint, decision, func(cwd string) bool {
			return decision.ProjectID != "" && projectForCWD(cfg, cwd) == decision.ProjectID
		}); err != nil {
			// Keep native errors and user input out of the public receipt.
			switch err {
			case codex.ErrQuestionNotLoaded, codex.ErrQuestionNotFound, codex.ErrQuestionRead, codex.ErrQuestionRejected:
				return err
			case codex.ErrReplyTurnEnded:
				return codex.ErrQuestionNotLoaded
			case codex.ErrDesktopUnavailable:
				return codex.ErrQuestionRead
			}
			return errors.New("Codex 未确认回答，请检查原回合或稍后重试")
		}
		return nil
	}
	waiting, err := codex.DesktopWaitingApprovals(ctx, endpoint)
	if err != nil || waiting[decision.ThreadID] == "" || projectForCWD(cfg, waiting[decision.ThreadID]) != decision.ProjectID {
		return errors.New("无法确认原会话仍在授权范围内并等待审批")
	}
	if _, err = codex.DesktopCommandRequest(ctx, endpoint, decision.ThreadID, decision.ApprovalID, decision.Decision); err != nil {
		return errors.New("原会话未确认该决定，请检查当前审批状态")
	}
	return nil
}
