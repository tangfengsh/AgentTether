package worker

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

func (w *taskWorker) executeSessionReply(reply protocol.SessionReply, waitForWriter bool) {
	release := sync.OnceFunc(func() {
		w.replying.Store(false)
		w.notify()
	})
	defer release()
	received, accepted := false, false
	receiptText := "原会话已接收"
	isCodex := reply.Agent == protocol.AgentCodex || reply.Agent == ""
	if isCodex {
		receiptText = "Codex 已接收"
	}
	persistResult := func(e protocol.Event) error {
		if reply.Inbox {
			return w.outbox.settleReply(w.ctx, replyOwner(w.identity), e)
		}
		return w.outbox.append(w.ctx, e)
	}
	writeReceipt := func(turn string) error {
		accepted = true
		e := replyEvent(reply, "reply_result")
		e.TurnID, e.Success, e.Text = turn, true, receiptText
		err := persistResult(e)
		if err == nil {
			received = true
			release()
		}
		return err
	}
	// The queue can outlive an outage. Bound the separate native handoff.
	reply.ExpiresAt = min(reply.ExpiresAt, time.Now().Add(30*time.Second).UnixMilli())
	turn, err := w.sendSessionReply(reply, func() error { return writeReceipt("") })
	if err == nil && !received {
		err = writeReceipt(turn)
	}
	if accepted && !received {
		log.Print("persist native acceptance: ", err)
		return
	}
	if reply.Inbox && received && !isCodex {
		e := replyEvent(reply, "reply_finished")
		e.Success = err == nil
		if err != nil {
			e.Text = err.Error()
		}
		if err := w.outbox.recordReplyFinished(w.ctx, replyOwner(w.identity), e); err != nil {
			log.Print("persist session reply completion: ", err)
		}
		w.notify()
		return
	}
	if err == nil {
		return
	}
	if waitForWriter && reply.Inbox && reply.StartOnly && !received && errors.Is(err, codex.ErrReplyWriterBusy) {
		e := replyEvent(reply, "reply_result")
		e.Agent, e.ReplyState, e.Text = protocol.AgentCodex, protocol.ReplyWaitingTerminal, codex.ReplyWaitDetail(err)
		if err := persistResult(e); err != nil {
			log.Print("persist deferred Codex reply: ", err)
		}
		return
	}
	var terminalOpen claudeTerminalOpen
	if reply.Inbox && !received && errors.As(err, &terminalOpen) {
		e := replyEvent(reply, "reply_result")
		e.CanHandoff, e.ReplyState, e.Text = terminalOpen.canHandoff, protocol.ReplyWaitingTerminal, err.Error()
		if err := persistResult(e); err != nil {
			log.Print("persist deferred Claude reply: ", err)
		}
		return
	}
	e := replyEvent(reply, "reply_result")
	e.Text = err.Error()
	if errors.Is(err, codex.ErrReplyTurnEnded) {
		e.ReplyState = "expired"
	}
	if received {
		e.Kind = "progress"
		if err := w.outbox.append(w.ctx, e); err != nil {
			log.Print("persist session reply progress: ", err)
		}
		w.notify()
		return
	}
	if reply.Inbox && (errors.Is(err, codex.ErrUnconfirmedReply) || errors.Is(err, errClaudeReplyUnconfirmed)) {
		e.Kind = "reply_unknown"
	}
	if err := persistResult(e); err != nil {
		log.Print("persist session reply receipt: ", err)
	}
}

func (w *taskWorker) sendSessionReply(reply protocol.SessionReply, received func() error) (string, error) {
	if !protocol.ValidID(reply.ID) || !protocol.ValidID(reply.ThreadID) || !protocol.ValidObservationScope(reply.ProjectID) ||
		(strings.TrimSpace(reply.Text) == "" && len(reply.Attachments) == 0) || len(reply.Text) > protocol.MaxPrompt ||
		(reply.ReasoningEffort != "" && (reply.Model == "" || reply.SteerOnly || !protocol.ValidCodexReasoningEffort(reply.ReasoningEffort))) ||
		(reply.Model != "" && !protocol.ValidCodexModel(reply.Model)) || reply.ExpiresAt <= time.Now().UnixMilli() {
		return "", errors.New("回复无效或发送已超时")
	}
	total := 0
	for _, a := range reply.Attachments {
		if !protocol.ValidID(a.ID) || a.Size < 1 || a.Size > protocol.MaxAttachmentBytes {
			return "", errors.New("回复附件无效")
		}
		total += a.Size
	}
	if len(reply.Attachments) > protocol.MaxReplyFiles || total > protocol.MaxReplyBytes {
		return "", errors.New("回复附件超出大小限制")
	}
	cfg, err := Load(w.path)
	if err != nil || cfg.Hub != w.identity.Hub || cfg.DeviceID != w.identity.DeviceID || cfg.ObserveSince == 0 {
		return "", errors.New("本机 Worker 配置或会话监控暂不可用")
	}
	project, ok := cfg.workspace(reply.ProjectID)
	if (!ok && !cfg.ObserveAllAgentSessions) || slices.Contains(project.BlockedCodexThreads, reply.ThreadID) {
		return "", errors.New("本机未授权这条会话接收远程回复")
	}
	if reply.Agent != "" && reply.Agent != protocol.AgentCodex {
		adapter, exists := textReplyAdapters[reply.Agent]
		if !exists || !cfg.ObserveAllAgentSessions || reply.Model != "" || len(reply.Attachments) != 0 {
			return "", errors.New("本机未开放这类会话的回复")
		}
		if _, running := w.activeTextReplies.LoadOrStore(reply.ThreadID, struct{}{}); running {
			return "", errors.New("请等当前回合结束再回复")
		}
		defer w.activeTextReplies.Delete(reply.ThreadID)
		return "", adapter.send(w, cfg, reply, received)
	}
	var root string
	if !cfg.ObserveAllAgentSessions {
		root, err = project.resolveRoot()
		if err != nil {
			return "", errors.New("本机授权目录暂不可用")
		}
	}
	home, err := codexHome(cfg.CodexHome)
	if err != nil {
		return "", errors.New("本机 Codex 配置暂不可用")
	}
	ctx, cancel := context.WithDeadline(w.ctx, time.UnixMilli(reply.ExpiresAt))
	defer cancel()
	prepare := func(ctx context.Context) ([]string, string, error) {
		images, text, err := w.stageReplyFiles(ctx, reply)
		if err != nil {
			log.Print("stage Codex reply attachments: ", err)
			return nil, "", errors.New("本机暂未收到完整附件，请检查后重试")
		}
		return images, text, nil
	}
	turn, err := codex.ReplyToDesktopThread(ctx, w.codexEndpoint(home), root, cfg.ObserveAllAgentSessions, reply, prepare)
	if errors.Is(err, codex.ErrDesktopUnavailable) {
		w.reportCodexService(protocol.CodexServiceUnavailable)
	}
	return turn, err
}
