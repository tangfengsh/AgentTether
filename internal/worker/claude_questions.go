package worker

import (
	"encoding/json"
	"errors"

	"agenttether/internal/protocol"
)

func claudeQuestions(input json.RawMessage) []protocol.Question {
	var parsed struct{ Questions []protocol.Question }
	if json.Unmarshal(input, &parsed) != nil || !protocol.ValidQuestions(parsed.Questions) {
		return nil
	}
	for i := range parsed.Questions {
		q := &parsed.Questions[i]
		q.Question, q.Header = safeText(q.Question), safeText(q.Header)
		for j := range q.Options {
			option := &q.Options[j]
			option.Label, option.Description = safeText(option.Label), safeText(option.Description)
		}
	}
	if !protocol.ValidQuestions(parsed.Questions) {
		return nil
	}
	return parsed.Questions
}

func answeredClaudeInput(input json.RawMessage, answers []string) (json.RawMessage, error) {
	var updated map[string]json.RawMessage
	if err := json.Unmarshal(input, &updated); err != nil {
		return nil, err
	}
	var questions []protocol.Question
	if err := json.Unmarshal(updated["questions"], &questions); err != nil {
		return nil, err
	}
	if !protocol.ValidQuestions(questions) || !protocol.ValidQuestionAnswers(answers) || len(questions) != len(answers) {
		return nil, errors.New("Claude Code 问答与待处理的问题不匹配")
	}
	values := make(map[string]string, len(questions))
	for i, q := range questions {
		values[q.Question] = answers[i]
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	updated["answers"] = raw
	return json.Marshal(updated)
}
