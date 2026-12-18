package protocol

import (
	"strings"
	"time"
)

const CodexQuestionTool = "request_user_input_async"
const ClaudeQuestionTool = "AskUserQuestion"
const ObservedQuestionWindow = 30 * time.Minute

type Question struct {
	Question    string           `json:"question"`
	Header      string           `json:"header,omitempty"`
	Options     []QuestionOption `json:"options"`
	MultiSelect bool             `json:"multiSelect"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

func ValidQuestions(items []Question) bool {
	return validQuestions(items, false)
}

// Codex also accepts prompts that only have a free-text answer.
func ValidCodexQuestions(items []Question) bool {
	return validQuestions(items, true)
}

func validQuestions(items []Question, freeText bool) bool {
	if len(items) < 1 || len(items) > 4 {
		return false
	}
	seen := make(map[string]bool, len(items))
	size := 0
	for _, question := range items {
		if strings.TrimSpace(question.Question) == "" || len(question.Question) > 1500 || len(question.Header) > 200 ||
			(!freeText && len(question.Options) == 0) || len(question.Options) > 8 || seen[question.Question] {
			return false
		}
		seen[question.Question] = true
		size += len(question.Question) + len(question.Header)
		labels := make(map[string]bool, len(question.Options))
		for _, option := range question.Options {
			if strings.TrimSpace(option.Label) == "" || len(option.Label) > 300 || len(option.Description) > 1500 || labels[option.Label] {
				return false
			}
			labels[option.Label] = true
			size += len(option.Label) + len(option.Description)
		}
	}
	return size <= MaxOutput
}

func ValidQuestionAnswers(answers []string) bool {
	if len(answers) < 1 || len(answers) > 4 {
		return false
	}
	for _, answer := range answers {
		if strings.TrimSpace(answer) == "" || len(answer) > 4096 {
			return false
		}
	}
	return true
}
