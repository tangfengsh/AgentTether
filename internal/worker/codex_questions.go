package worker

import (
	"encoding/json"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

// The immediate function_call_output acknowledges delivery, not a user's
// answer. Only a structured reply can close an individual question.
func codexQuestionEvents(r rolloutRecord) []protocol.Event {
	if r.Type != "response_item" {
		return nil
	}
	p := r.Payload
	var events []protocol.Event
	switch {
	case p.Type == "function_call" && p.Name == protocol.CodexQuestionTool && protocol.ValidID(p.CallID):
		var args string
		var request struct {
			Questions []struct {
				Title   string
				Options []string
			}
		}
		if json.Unmarshal(p.Arguments, &args) != nil || json.Unmarshal([]byte(args), &request) != nil {
			return nil
		}
		for i, q := range request.Questions {
			question := protocol.Question{Question: safeText(q.Title), Options: make([]protocol.QuestionOption, 0, len(q.Options))}
			for _, opt := range q.Options {
				question.Options = append(question.Options, protocol.QuestionOption{Label: safeText(opt)})
			}
			questions := []protocol.Question{question}
			if !protocol.ValidCodexQuestions(questions) {
				continue
			}
			e := protocol.Event{
				Kind: "approval", Agent: protocol.AgentCodex, Tool: protocol.CodexQuestionTool,
				ApprovalID: codex.QuestionID(p.CallID, i), Text: question.Question, Questions: questions,
				ExpiresAt: r.Timestamp.Add(protocol.ObservedQuestionWindow).UnixMilli(),
			}
			if protocol.ValidID(p.Metadata.TurnID) {
				e.TurnID = p.Metadata.TurnID
			}
			events = append(events, e)
		}
	case p.Type == "message" && p.Role == "user":
		for _, block := range p.Content {
			if block.Type != "input_text" {
				continue
			}
			for _, reply := range codex.QuestionReplies(block.Text) {
				if id := reply.ID(); id != "" {
					events = append(events, protocol.Event{Kind: "local_approval_resolved", Agent: protocol.AgentCodex,
						Tool: protocol.CodexQuestionTool, ApprovalID: id, Success: true})
				}
			}
		}
	}
	return events
}
