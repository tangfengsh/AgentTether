package protocol

const (
	MaxPrompt  = 8000
	MaxOutput  = 12000
	EventBatch = 6
)

// DefaultWorkspaceID is the Worker-owned workspace for new tasks.
const DefaultWorkspaceID = "_default_workspace"

func ValidDispatchWorkspace(id string) bool {
	return id == DefaultWorkspaceID || ValidID(id)
}

func ValidDispatchAgent(agent string) bool {
	return agent == AgentCodex || agent == AgentClaudeCode
}

type Task struct {
	ID              string `json:"id"`
	DeviceID        string `json:"deviceId"`
	ProjectID       string `json:"projectId"`
	Agent           string `json:"agent"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	Prompt          string `json:"prompt"`
	Status          string `json:"status"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

type Control struct {
	BotRole    string   `json:"botRole,omitempty"`
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Text       string   `json:"text,omitempty"`
	ApprovalID string   `json:"approvalId,omitempty"`
	Decision   string   `json:"decision,omitempty"`
	Answers    []string `json:"answers,omitempty"`
}

type Dispatch struct {
	Bot             *BotTicket    `json:"bot,omitempty"`
	Shared          *SharedTask   `json:"shared,omitempty"`
	TaskID          string        `json:"taskId"`
	ProjectID       string        `json:"projectId,omitempty"`
	Agent           string        `json:"agent,omitempty"`
	Model           string        `json:"model,omitempty"`
	ReasoningEffort string        `json:"reasoningEffort,omitempty"`
	Prompt          string        `json:"prompt,omitempty"`
	CreatedAt       int64         `json:"createdAt,omitempty"`
	Control         *Control      `json:"control,omitempty"`
	Workflow        *WorkflowTask `json:"workflow,omitempty"`
}

type Event struct {
	BotChoices      []BotChoice `json:"botChoices,omitempty"`
	Bot             *BotTicket  `json:"bot,omitempty"`
	SharedTurn      int         `json:"sharedTurn,omitempty"`
	ID              string      `json:"id,omitempty"`
	NativeSessionID string      `json:"nativeSessionId,omitempty"`
	SessionTitle    string      `json:"sessionTitle,omitempty"`
	Agent           string      `json:"agent,omitempty"`
	Workspace       string      `json:"workspace,omitempty"`
	ProjectID       string      `json:"projectId,omitempty"`
	TurnID          string      `json:"turnId,omitempty"`
	Model           string      `json:"model,omitempty"`
	ReasoningEffort string      `json:"reasoningEffort,omitempty"`
	Tool            string      `json:"tool,omitempty"`
	ToolTarget      string      `json:"toolTarget,omitempty"`

	Seq                int64           `json:"seq,omitempty"`
	TaskID             string          `json:"taskId,omitempty"`
	Kind               string          `json:"kind"`
	Text               string          `json:"text,omitempty"`
	ApprovalID         string          `json:"approvalId,omitempty"`
	CanApprove         bool            `json:"canApprove,omitempty"`
	CanHandoff         bool            `json:"canHandoff,omitempty"`
	ExpiresAt          int64           `json:"expiresAt,omitempty"`
	ControlID          string          `json:"controlId,omitempty"`
	ReplyState         string          `json:"replyState,omitempty"`
	Success            bool            `json:"success,omitempty"`
	CreatedAt          int64           `json:"createdAt,omitempty"`
	Attachments        []Attachment    `json:"attachments,omitempty"`
	Questions          []Question      `json:"questions,omitempty"`
	Workflow           *WorkflowResult `json:"workflow,omitempty"`
	WorkflowRevisionID string          `json:"workflowRevisionId,omitempty"`
}

// Thread metadata shares the existing event fields so observing a newer
// Worker does not require a different event format on an older Hub.
const (
	CodexSubagentTool = "codexSubagent"
	CodexThreadTool   = "codexThread"
	// CodexTurnErrorTool marks an interrupted turn caused by a terminal Codex error.
	CodexTurnErrorTool = "codexTurnError"
)
