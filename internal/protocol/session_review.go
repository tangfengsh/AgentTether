package protocol

const (
	SessionDiffProof = "session-diff"
	MaxDiffPatch     = 192 << 10
	MaxDiffResponse  = 2 << 20
	MaxDiffUntracked = 64
)

type SessionDiffRead struct {
	Tool      *WorkspaceRequest `json:"tool,omitempty"`
	Login     string            `json:"login,omitempty"`
	ID        string            `json:"id"`
	ProjectID string            `json:"projectId"`
	TaskID    string            `json:"taskId,omitempty"`
	ThreadID  string            `json:"threadId,omitempty"`
	Agent     string            `json:"agent,omitempty"`
}

type SessionDiff struct {
	Result    *WorkspaceResult `json:"result,omitempty"`
	Base      string           `json:"base,omitempty"`
	TaskBase  bool             `json:"taskBase,omitempty"`
	Patch     string           `json:"patch"`
	Untracked []string         `json:"untracked,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Error     string           `json:"error,omitempty"`
}
