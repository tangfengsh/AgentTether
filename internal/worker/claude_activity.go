package worker

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"agenttether/internal/protocol"
)

type claudeActivity struct {
	checkedAt time.Time
	sessions  map[string]claudeLocalSession
	ambiguous map[string]bool
	stops     []protocol.ClaudeStopTarget
	questions []protocol.ClaudeQuestionTarget
}

type claudeStopReport struct {
	checkedAt time.Time
	targets   []protocol.ClaudeStopTarget
	questions []protocol.ClaudeQuestionTarget
}

func readClaudeActivity(ctx context.Context, source transcriptSource) *claudeActivity {
	binary := claudeBinary()
	if binary == "" {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	activity := &claudeActivity{checkedAt: time.Now(), sessions: make(map[string]claudeLocalSession), ambiguous: make(map[string]bool)}
	sessions, err := listClaudeSessions(probe, binary, filepath.Dir(source.path))
	if err != nil {
		return nil
	}
	for _, session := range sessions {
		recognized := false
		seen := make(map[string]bool, 3)
		for _, id := range []string{session.SessionID, session.SnakeSessionID, session.ID} {
			if !claudeSessionUUID.MatchString(id) || seen[id] {
				continue
			}
			seen[id] = true
			recognized = true
			// Prefer an active entry if the same session is listed twice.
			previous, exists := activity.sessions[id]
			if exists {
				activity.ambiguous[id] = true
			}
			if !exists || previous.Status == "idle" {
				activity.sessions[id] = session
			}
		}
		if !recognized {
			return nil
		}
	}
	return activity
}

type claudeTranscriptState struct {
	Questions  map[string]bool `json:"questions,omitempty"`
	Running    bool            `json:"running,omitempty"`
	StatusAt   int64           `json:"statusAt,omitempty"`
	Turn       string          `json:"turn,omitempty"`
	Entrypoint string          `json:"entrypoint,omitempty"`
}

func (state *claudeTranscriptState) observe(entrypoint string, offset int64, event protocol.Event) {
	if event.CreatedAt < state.StatusAt {
		return
	}
	switch event.Kind {
	case "running":
		// A new prompt supersedes any unanswered question from an interrupted turn.
		clear(state.Questions)
		state.Running = true
		state.Turn = fmt.Sprintf("%d:%d", offset, event.CreatedAt)
		state.Entrypoint = entrypoint
	case "approval":
		state.Running = true
	case "turn_completed", "interrupted", "session_ended":
		state.Running = false
		state.Turn = ""
	default:
		return
	}
	state.StatusAt = event.CreatedAt
}

func (w *taskWorker) resolvedClaudeTurn(activity *claudeActivity, cursor observationCursor, id string, modified time.Time) (protocol.Event, bool) {
	if activity == nil || !cursor.Claude.Running || !claudeSessionUUID.MatchString(id) ||
		cursor.Claude.Entrypoint != "cli" ||
		modified.After(activity.checkedAt.Add(-5*time.Second)) ||
		cursor.Claude.StatusAt >= activity.checkedAt.UnixMilli() {
		return protocol.Event{}, false
	}
	if _, active := w.activeTextReplies.Load(cursor.NativeID); active {
		return protocol.Event{}, false
	}
	session, active := activity.sessions[id]
	if active && session.Status != "idle" {
		return protocol.Event{}, false
	}
	event := protocol.Event{
		Kind: "interrupted", Text: "Claude Code 原会话已退出，这一回合中断",
		CreatedAt: max(modified.UnixMilli(), cursor.Claude.StatusAt) + 1,
	}
	if active {
		event.Kind, event.Text = "local_turn_resolved", "Claude Code 原会话已回到空闲"
	}
	return event, true
}
