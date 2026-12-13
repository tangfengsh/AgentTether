package protocol

const (
	SessionDiffProof = "session-diff"
	MaxDiffPatch     = 192 << 10
	MaxDiffResponse  = 2 << 20
	MaxDiffUntracked = 64
)

type SessionDiffRead struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	TaskID    string `json:"taskId,omitempty"`
	ThreadID  string `json:"threadId,omitempty"`
	Agent     string `json:"agent,omitempty"`
}

type SessionDiff struct {
	Base      string   `json:"base,omitempty"`
	TaskBase  bool     `json:"taskBase,omitempty"`
	Patch     string   `json:"patch"`
	Untracked []string `json:"untracked,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Error     string   `json:"error,omitempty"`
}
