package protocol

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	WorkflowDevelop       = "develop"
	WorkflowReview        = "review"
	WorkflowRegression    = "regression"
	WorkflowBundleProof   = "workflow-bundle"
	MaxWorkflowBundleSize = 24 << 20
)

// WorkflowTask is the immutable checkout and agent configuration for one task.
type WorkflowTask struct {
	RunID           string `json:"runId"`
	Role            string `json:"role"`
	Repository      string `json:"repository,omitempty"`
	Module          string `json:"module,omitempty"`
	BaseRef         string `json:"baseRef,omitempty"`
	Base            string `json:"base,omitempty"`
	Commit          string `json:"commit,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

type WorkflowResult struct {
	Base   string `json:"base"`
	Commit string `json:"commit"`
}

func ValidWorkflowRole(role string) bool {
	return role == WorkflowDevelop || role == WorkflowReview || role == WorkflowRegression
}

var workflowCommit = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var workflowRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./-]{0,127}$`)

func ValidWorkflowCommit(commit string) bool { return workflowCommit.MatchString(commit) }

func ValidWorkflowRef(ref string) bool {
	return workflowRef.MatchString(ref) && !strings.Contains(ref, "..") && !strings.Contains(ref, "//") && !strings.HasSuffix(ref, "/")
}

// Use the same relative path syntax on macOS and Windows. The Worker checks
// the resolved directory again, including symlinks and the Git repository root.
func ValidWorkflowPath(path string) bool {
	if path == "" {
		return true
	}
	if len(path) > 512 || strings.ContainsAny(path, "\\:\"*?<>|") || strings.IndexFunc(path, unicode.IsControl) != -1 {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func (t WorkflowTask) Valid() bool {
	if !ValidID(t.RunID) || !ValidWorkflowRole(t.Role) || !ValidWorkflowPath(t.Repository) || !ValidWorkflowPath(t.Module) ||
		(t.Model != "" && !ValidCodexModel(t.Model)) ||
		(t.ReasoningEffort != "" && (t.Model == "" || !ValidCodexReasoningEffort(t.ReasoningEffort))) {
		return false
	}
	if t.Role == WorkflowDevelop {
		return ValidWorkflowRef(t.BaseRef) && t.Base == "" && t.Commit == ""
	}
	return t.BaseRef == "" && ValidWorkflowCommit(t.Base) && ValidWorkflowCommit(t.Commit) && len(t.Base) == len(t.Commit)
}
