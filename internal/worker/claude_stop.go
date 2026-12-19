package worker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

func (w *taskWorker) observeClaudeStop(cfg Config, activity *claudeActivity, cursor observationCursor, id string) {
	if activity == nil || len(activity.stops) >= 256 {
		return
	}
	session, ok := activity.sessions[id]
	if !ok || activity.ambiguous[id] || !canStopClaudeSession(session, cursor.Claude) {
		return
	}
	if !sameClaudeWorkspace(session.CWD, cursor.CWD) || slices.ContainsFunc(activity.stops, func(stop protocol.ClaudeStopTarget) bool {
		return stop.ThreadID == cursor.NativeID
	}) {
		return
	}
	project := projectForCWD(cfg, cursor.CWD)
	if !cfg.sharesObservation(protocol.Event{Agent: protocol.AgentClaudeCode, ProjectID: project}) {
		return
	}
	turn := claudeStopTurnID(id, session, cursor.Claude.Turn)
	activity.stops = append(activity.stops, protocol.ClaudeStopTarget{ThreadID: cursor.NativeID, ProjectID: project, TurnID: turn})
	question := waitingClaudeQuestion(session, cursor.Claude)
	if question == "" || !claudeReplyAllowed(cfg, project, cursor.NativeID) {
		return
	}
	if _, busy := w.activeTextReplies.Load(cursor.NativeID); busy {
		return
	}
	activity.questions = append(activity.questions, protocol.ClaudeQuestionTarget{
		ThreadID: cursor.NativeID, ProjectID: project, TurnID: turn, ApprovalID: question, Handoff: true,
	})
}

func waitingClaudeQuestion(session claudeLocalSession, state *claudeTranscriptState) string {
	if session.Status == "waiting" && len(state.Questions) == 1 {
		for id, pending := range state.Questions {
			if pending && protocol.ValidID(id) {
				return id
			}
		}
	}
	return ""
}

func canStopClaudeSession(session claudeLocalSession, state *claudeTranscriptState) bool {
	if state == nil || !state.Running || state.Turn == "" || session.PID <= 1 || session.StartedAt <= 0 ||
		(session.Status != "busy" && session.Status != "waiting") {
		return false
	}
	return (session.Kind == "interactive" && state.Entrypoint == "cli" && runtime.GOOS == "darwin") ||
		(session.Kind == "background" && protocol.ValidID(session.ID))
}

func claudeStopTurnID(id string, session claudeLocalSession, turn string) string {
	data := fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d\x00%d", id, turn, session.Kind, session.PID, session.StartedAt)
	digest := sha256.Sum256(data)
	return "ct-" + protocol.Encode(digest[:])
}

func sameClaudeWorkspace(left, right string) bool {
	a, err := canonicalRoot(left)
	if err != nil {
		return false
	}
	b, err := canonicalRoot(right)
	return err == nil && (a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b)))
}

func (w *taskWorker) stopClaudeTurn(ctx context.Context, cfg Config, action protocol.SessionAction) error {
	return w.stopClaudeSession(ctx, cfg, action, "", 0)
}

func (w *taskWorker) stopClaudeSession(ctx context.Context, cfg Config, action protocol.SessionAction, questionID string, answerCount int) error {
	if !cfg.ObserveAllAgentSessions {
		return errors.New("本机未开启 Claude Code 会话接入")
	}
	target, err := claudeReplyTarget(ctx, cfg, protocol.SessionReply{
		Agent: protocol.AgentClaudeCode, ThreadID: action.ThreadID, ProjectID: action.ProjectID,
	})
	if err != nil {
		return err
	}
	defer target.transcript.Close()
	binary := claudeBinary()
	if binary == "" {
		return errors.New("本机未找到 Claude Code CLI")
	}
	sessions, err := listClaudeSessions(ctx, binary, target.cwd)
	if err != nil {
		return err
	}
	var active claudeLocalSession
	found := false
	for _, session := range sessions {
		if session.SessionID != target.id && session.SnakeSessionID != target.id {
			continue
		}
		if found {
			return errors.New("当前有多个进程对应原会话，请刷新后重试")
		}
		active, found = session, true
	}
	if !found || !sameClaudeWorkspace(active.CWD, target.cwd) {
		return errors.New("本机 Claude Code 回合已变化，请刷新")
	}
	checkTurn := func() error {
		state, err := w.currentClaudeTurn(ctx, cfg, target, questionID, answerCount)
		if err != nil {
			return err
		}
		if !canStopClaudeSession(active, state) || claudeStopTurnID(target.id, active, state.Turn) != action.TurnID {
			return errors.New("当前回合已变化或已结束，请刷新")
		}
		if questionID != "" && waitingClaudeQuestion(active, state) != questionID {
			return errClaudeQuestionChanged
		}
		return nil
	}
	if err := checkTurn(); err != nil {
		return err
	}
	if questionID != "" {
		// A hook may have opened an in-place reply channel since the last report.
		var direct bool
		if err := w.outbox.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM claude_question_prompts
			WHERE owner=? AND thread_id=? AND expires_at>?)`, replyOwner(cfg), action.ThreadID, time.Now().UnixMilli()).Scan(&direct); err != nil || direct {
			return errClaudeQuestionChanged
		}
	}
	at := time.Now().UnixMilli()
	if active.Kind == "background" {
		err = stopClaudeBackground(ctx, binary, target.cwd, target.id, active)
	} else {
		err = interruptClaudeForeground(ctx, binary, active)
	}
	if err != nil {
		return err
	}
	if questionID != "" {
		// A local answer or a new prompt can race the signal. Only resume if
		// the original question was still pending when the process exited.
		return checkTurn()
	}
	return w.outbox.append(w.ctx, protocol.Event{
		Kind: "interrupted", Agent: protocol.AgentClaudeCode, NativeSessionID: action.ThreadID,
		ProjectID: action.ProjectID, Workspace: observedWorkspace(target.cwd), CreatedAt: at,
		Text: "已停止当前回合，可以在原会话继续回复",
	})
}

func (w *taskWorker) currentClaudeTurn(ctx context.Context, cfg Config, target claudeSessionTarget, questionID string, answerCount int) (*claudeTranscriptState, error) {
	changed := errors.New("本机 Claude Code 回合已变化，请刷新")
	path := filepath.Clean(target.transcript.Name()) + "\x00" + protocol.AgentClaudeCode + "\x00" + transcriptScope(cfg) + claudeCursorVersion
	cursor, err := w.outbox.cursor(ctx, path)
	if err != nil || cursor.NativeID != agentTranscriptID(protocol.AgentClaudeCode, target.id) || cursor.Offset == 0 {
		return nil, changed
	}
	if err := w.outbox.loadClaudeCursor(ctx, &cursor); err != nil {
		return nil, changed
	}
	info, err := target.transcript.Stat()
	if err != nil || cursor.Offset > info.Size() {
		return nil, changed
	}
	if questionID != "" {
		// Re-read the actual turn, including records not yet observed by the
		// scanner. A persisted question flag alone must never authorize a stop.
		start, _, ok := strings.Cut(cursor.Claude.Turn, ":")
		offset, err := strconv.ParseInt(start, 10, 64)
		if !ok || err != nil || offset < 0 || offset >= cursor.Offset || !cursor.Claude.Questions[questionID] {
			return nil, changed
		}
		cursor.Offset = offset
		cursor.Claude = &claudeTranscriptState{Questions: make(map[string]bool)}
	}
	if _, err := target.transcript.Seek(cursor.Offset, io.SeekStart); err != nil {
		return nil, changed
	}
	reader := bufio.NewReaderSize(target.transcript, 64<<10)
	var questions []protocol.Question
	for cursor.Offset < info.Size() && ctx.Err() == nil {
		line, size, readErr := rolloutLine(reader)
		if readErr != nil {
			return nil, changed
		}
		var record transcriptRecord
		if decodeTranscriptLine(line, target.id, &record) {
			events := transcriptEventsForCursor(protocol.AgentClaudeCode, record, cursor.Claude.Questions)
			for _, event := range events {
				event.CreatedAt = transcriptTime(record, info.ModTime()).UnixMilli()
				if questionID != "" && event.Kind == "approval" && event.ApprovalID == questionID {
					if questions != nil {
						return nil, errClaudeQuestionChanged
					}
					questions = event.Questions
				}
				cursor.Claude.observe(record.Entrypoint, cursor.Offset, event)
			}
		}
		cursor.Offset += size
	}
	// Check the last real message too. "waiting" could now refer to a
	// different tool even when the first one has no recorded result.
	if questionID != "" && (len(questions) != answerCount || matchingClaudeQuestion(target, questions) != questionID) {
		return nil, errClaudeQuestionChanged
	}
	current, err := target.transcript.Stat()
	if err != nil || current.Size() != cursor.Offset || !current.ModTime().Equal(info.ModTime()) || ctx.Err() != nil {
		return nil, changed
	}
	return cursor.Claude, nil
}

func stopClaudeBackground(ctx context.Context, binary, cwd, id string, session claudeLocalSession) error {
	command := exec.CommandContext(ctx, binary, "stop", session.ID)
	command.Dir = cwd
	if err := command.Run(); err != nil {
		return errors.New("Claude Code 后台会话未确认停止")
	}
	sessions, err := listClaudeSessions(ctx, binary, cwd)
	if err != nil {
		return err
	}
	for _, running := range sessions {
		if (running.SessionID == id || running.SnakeSessionID == id) && running.PID > 0 {
			return errors.New("Claude Code 后台会话仍在运行")
		}
	}
	return nil
}
