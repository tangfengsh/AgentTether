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
	OriginalBase    string `json:"originalBase,omitempty"`
	BaseTask        string `json:"baseTask,omitempty"`
	Slot            string `json:"slot,omitempty"`
	Stage           int    `json:"stage,omitempty"`
	Pre             bool   `json:"pre,omitempty"`
	Seed            bool   `json:"seed,omitempty"`
	Partial         bool   `json:"partial,omitempty"`
	Merge           string `json:"merge,omitempty"`
	Handoff         string `json:"handoff,omitempty"`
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
	switch role {
	case WorkflowDevelop, WorkflowReview, WorkflowRegression, "ba", "architect", "pm", "devops", "custom":
		return true
	}
	return false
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
	if !ValidID(t.RunID) || (!ValidWorkflowRole(t.Role) && !(t.Seed && t.Role == "prepare" && t.Slot == "s000")) || !ValidWorkflowPath(t.Repository) || !ValidWorkflowPath(t.Module) ||
		(t.Model != "" && !ValidWorkflowModel(t.Model)) ||
		(t.ReasoningEffort != "" && (t.Model == "" || !ValidCodexReasoningEffort(t.ReasoningEffort))) {
		return false
	}
	if t.OriginalBase != "" && (!ValidWorkflowCommit(t.OriginalBase) || (!t.Seed && !ValidID(t.BaseTask))) {
		return false
	}
	if t.Slot != "" {
		if !ValidID(t.Slot) || t.Stage < 1 || t.Stage > 32 || len(t.Handoff) > 6000 {
			return false
		}
		for _, hash := range strings.Fields(t.Merge) {
			id, hash, ok := strings.Cut(hash, "@")
			if !ok || !ValidID(id) || !ValidWorkflowCommit(hash) {
				return false
			}
		}
		if t.Seed && (t.Role != "prepare" || t.Slot != "s000") || t.Merge != "" && (t.Role != WorkflowDevelop || t.Partial) {
			return false
		}
		if t.Seed {
			return ValidWorkflowRef(t.BaseRef) && t.Base == "" && t.Commit == ""
		}
	}
	if t.Role == WorkflowDevelop {
		return ValidWorkflowRef(t.BaseRef) && t.Base == "" && t.Commit == ""
	}
	return t.BaseRef == "" && ValidWorkflowCommit(t.Base) && ValidWorkflowCommit(t.Commit) && len(t.Base) == len(t.Commit)
}

// Claude Code can return provider-qualified model IDs with a context-size suffix.
func ValidWorkflowModel(id string) bool {
	return ValidCodexModel(strings.TrimSuffix(strings.TrimSuffix(id, "[1m]"), "[200k]")) && len(id) <= 128 && strings.Count(id, "[") <= 1
}
