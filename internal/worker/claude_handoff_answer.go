package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

// Only the user's answers belong in a new user message. The questions and
// their descriptions came from the tool and remain in the original session.
func claudeHandoffText(answers []string) string {
	var text strings.Builder
	text.WriteString("我对上一轮提问的回答")
	for i, answer := range answers {
		fmt.Fprintf(&text, "\n%d. %s", i+1, answer)
	}
	return text.String()
}

func (w *taskWorker) handoffClaudeAnswer(ctx context.Context, cfg Config, decision protocol.DesktopDecision) error {
	if decision.Decision != "claude_answer" || !decision.ClaudeHandoff || !protocol.ValidID(decision.ApprovalID) ||
		!claudeReplyAllowed(cfg, decision.ProjectID, decision.ThreadID) || !protocol.ValidQuestionAnswers(decision.Answers) {
		return errors.New("未授权停止原回合并发送这条回答")
	}
	text := claudeHandoffText(decision.Answers)
	if len(text) > protocol.MaxPrompt {
		return errors.New("回答过长，请精简后重试")
	}
	if ctx.Err() != nil || decision.ExpiresAt <= time.Now().UnixMilli() {
		return errClaudeQuestionChanged
	}
	if _, busy := w.activeTextReplies.LoadOrStore(decision.ThreadID, struct{}{}); busy {
		return errors.New("原会话正在接收其他回复，请刷新")
	}
	action := protocol.SessionAction{
		ThreadID: decision.ThreadID, ProjectID: decision.ProjectID, TurnID: decision.TurnID,
	}
	err := w.stopClaudeSession(ctx, cfg, action, decision.ApprovalID, len(decision.Answers))
	w.activeTextReplies.Delete(decision.ThreadID)
	if err != nil {
		return err
	}

	// Do not set reply.ClaudeHandoff. If someone reopened the terminal after
	// the verified stop, the new process must never be interrupted here.
	expires := min(decision.ExpiresAt, time.Now().Add(30*time.Second).UnixMilli())
	if deadline, ok := ctx.Deadline(); ok {
		expires = min(expires, deadline.UnixMilli())
	}
	reply := protocol.SessionReply{
		ID:    "question-" + protocol.SessionID(decision.ThreadID, decision.TurnID, decision.ApprovalID),
		Agent: protocol.AgentClaudeCode, ThreadID: decision.ThreadID, ProjectID: decision.ProjectID,
		Text: text, ExpiresAt: expires,
	}
	// Delivery is complete at the native receipt. The resumed turn can run
	// much longer and stays owned by the Worker until it finishes or stops.
	receipt := make(chan error, 1)
	w.executions.Go(func() {
		if err := ctx.Err(); err != nil {
			receipt <- err
			return
		}
		accepted := false
		_, err := w.sendSessionReply(reply, func() error {
			accepted = true
			receipt <- nil
			return nil
		})
		if !accepted {
			if err == nil {
				err = errClaudeReplyUnconfirmed
			}
			receipt <- fmt.Errorf("已停止原回合，%w", err)
		} else if err != nil {
			log.Printf("resumed Claude turn after answer: %v", err)
			w.notify()
		}
	})
	select {
	case err := <-receipt:
		return err
	case <-ctx.Done():
		return errClaudeReplyUnconfirmed
	}
}
