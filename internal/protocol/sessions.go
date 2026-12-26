package protocol

import (
	"crypto/sha256"
	"regexp"
	"strings"
)

// AllAgentSessionsID represents a device's session scope.
const AllAgentSessionsID = "_agent_sessions"

const DesktopApprovalTool = "desktopApproval"
const DesktopCommandApprovalTool = "desktopCommandApproval"

type DesktopDecision struct {
	Answers       []string `json:"answers,omitempty"`
	ClaudeHandoff bool     `json:"claudeHandoff,omitempty"`
	TurnID        string   `json:"turnId,omitempty"`
	Answer        string   `json:"answer,omitempty"`
	ApprovalID    string   `json:"approvalId"`
	ThreadID      string   `json:"threadId"`
	ProjectID     string   `json:"projectId"`
	Decision      string   `json:"decision"`
	ExpiresAt     int64    `json:"expiresAt"`
}

const (
	AgentCodex      = "codex"
	AgentClaudeCode = "claude-code"
	AgentWorkBuddy  = "workbuddy"
	AgentTrae       = "trae"
)

const SessionDeletionResult = "session_delete_result"

type SessionDeletion struct {
	ID        string `json:"id"`
	ThreadID  string `json:"threadId"`
	ProjectID string `json:"projectId"`
	Agent     string `json:"agent"`
	ExpiresAt int64  `json:"expiresAt"`
}

type SessionDeletionStatus struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

var agentID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func ValidAgent(id string) bool { return len(id) <= 48 && agentID.MatchString(id) }

func ValidObservationScope(id string) bool {
	return id == AllAgentSessionsID || ValidID(id)
}

func SessionID(device, source, reference string) string {
	sum := sha256.Sum256([]byte(device + "\x00" + source + "\x00" + reference))
	return "s-" + Encode(sum[:])
}

type Session struct {
	SharedTurn       int                    `json:"sharedTurn,omitempty"`
	CreatorID        string                 `json:"creatorId,omitempty"`
	CreatorName      string                 `json:"creatorName,omitempty"`
	Archived         bool                   `json:"archived,omitempty"`
	CanFollowUp      bool                   `json:"canFollowUp,omitempty"`
	ID               string                 `json:"id"`
	DeviceID         string                 `json:"deviceId"`
	SpaceID          string                 `json:"spaceId,omitempty"`
	ProjectID        string                 `json:"projectId"`
	OriginSessionID  string                 `json:"originSessionId,omitempty"`
	WorkflowID       string                 `json:"workflowId,omitempty"`
	Source           string                 `json:"source"`
	Agent            string                 `json:"agent"`
	Workspace        string                 `json:"workspace,omitempty"`
	Reference        string                 `json:"reference"`
	Title            string                 `json:"title,omitempty"`
	Preview          string                 `json:"preview,omitempty"`
	Status           string                 `json:"status"`
	UpdatedAt        int64                  `json:"updatedAt"`
	Online           bool                   `json:"online"`
	CanReply         bool                   `json:"canReply,omitempty"`
	CodexService     CodexService           `json:"codexService,omitempty"`
	ReplyNeedsUpdate bool                   `json:"replyNeedsUpdate,omitempty"`
	ActiveTurnID     string                 `json:"activeTurnId,omitempty"`
	TextReplyOnly    bool                   `json:"textReplyOnly,omitempty"`
	CanDelete        bool                   `json:"canDelete,omitempty"`
	Deletion         *SessionDeletionStatus `json:"deletion,omitempty"`
}

type CodexService string

const (
	CodexServiceChecking    CodexService = "checking"
	CodexServiceDesktop     CodexService = "desktop"
	CodexServiceWorker      CodexService = "worker"
	CodexServiceUnavailable CodexService = "unavailable"
)

func (s CodexService) Ready() bool {
	return s == CodexServiceDesktop || s == CodexServiceWorker
}

func (s CodexService) Valid() bool {
	return s.Ready() || s == CodexServiceChecking || s == CodexServiceUnavailable
}

const StopTurn = "stop"
const ReplyWaitingTerminal = "waiting_terminal"
const (
	ReplyWaitingCodexDetail    = "已保存，等待本机 Codex 释放原会话后继续发送"
	ReplyWaitingCodexPipe      = "已保存，桌面 Codex 尚未开放本地连接"
	ReplyWaitingCodexAccess    = "已保存，Worker 无法访问桌面 Codex"
	ReplyWaitingCodexHandshake = "已保存，等待桌面 Codex 响应"
	ReplyWaitingCodexOwner     = "已保存，桌面 Codex 尚未接入原会话"
	ReplyWaitingCodexState     = "已保存，等待确认原会话状态"
	ReplyWaitingCodexTurn      = "已保存，等原会话的当前回合结束"
)

func IsCodexReplyWaitDetail(detail string) bool {
	switch detail {
	case ReplyWaitingCodexDetail, ReplyWaitingCodexPipe, ReplyWaitingCodexAccess, ReplyWaitingCodexHandshake,
		ReplyWaitingCodexOwner, ReplyWaitingCodexState, ReplyWaitingCodexTurn:
		return true
	default:
		return false
	}
}

func (e Event) IsCodexWriterWait() bool {
	return e.Kind == "reply_result" && e.Agent == AgentCodex && e.ReplyState == ReplyWaitingTerminal && !e.Success && !e.CanHandoff
}

type ClaudeStopTarget struct {
	ThreadID  string `json:"threadId"`
	ProjectID string `json:"projectId"`
	TurnID    string `json:"turnId"`
}

// ClaudeQuestionTarget is valid only while this specific prompt is waiting.
// Handoff requires explicit consent to stop the identified turn and resume it.
type ClaudeQuestionTarget struct {
	ThreadID   string `json:"threadId"`
	ProjectID  string `json:"projectId"`
	ApprovalID string `json:"approvalId"`
	TurnID     string `json:"turnId"`
	Handoff    bool   `json:"handoff,omitempty"`
}

type SessionAction struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Agent     string `json:"agent"`
	ThreadID  string `json:"threadId"`
	ProjectID string `json:"projectId"`
	TurnID    string `json:"turnId"`
	ExpiresAt int64  `json:"expiresAt"`
}

type SessionReply struct {
	ExpectedTurnID  string       `json:"expectedTurnId,omitempty"`
	SteerOnly       bool         `json:"steerOnly,omitempty"`
	StartOnly       bool         `json:"startOnly,omitempty"`
	Inbox           bool         `json:"inbox,omitempty"`
	ClaudeHandoff   bool         `json:"claudeHandoff,omitempty"`
	Agent           string       `json:"agent,omitempty"`
	ID              string       `json:"id"`
	ThreadID        string       `json:"threadId"`
	ProjectID       string       `json:"projectId"`
	Text            string       `json:"text"`
	ExpiresAt       int64        `json:"expiresAt"`
	Model           string       `json:"model,omitempty"`
	ReasoningEffort string       `json:"reasoningEffort,omitempty"`
	Attachments     []Attachment `json:"attachments,omitempty"`
}

type SessionReplyStatus struct {
	ID               string `json:"id"`
	State            string `json:"state"`
	Revision         int64  `json:"revision"`
	Detail           string `json:"detail,omitempty"`
	CanHandoff       bool   `json:"canHandoff,omitempty"`
	ExpiresAt        int64  `json:"expiresAt"`
	WorkerReceivedAt int64  `json:"workerReceivedAt,omitempty"`
	AgentReceivedAt  int64  `json:"agentReceivedAt,omitempty"`
	FinishedAt       int64  `json:"finishedAt,omitempty"`
}

func ReplyDeliveryEvent(kind string) bool {
	switch kind {
	case "reply_received", "reply_result", "reply_finished", "reply_unknown":
		return true
	default:
		return false
	}
}

type CodexModel struct {
	Default                bool     `json:"default,omitempty"`
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	Images                 bool     `json:"images"`
	ReasoningEfforts       []string `json:"reasoningEfforts,omitempty"`
	DefaultReasoningEffort string   `json:"defaultReasoningEffort,omitempty"`
}

var codexModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$`)
var codexReasoningEffort = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)

func ValidCodexModel(id string) bool { return codexModelID.MatchString(id) }

func ValidCodexReasoningEffort(value string) bool { return codexReasoningEffort.MatchString(value) }

const MaxCodexReasoningEfforts = 16

// Keep one setting in session_reply_models for both generations of paired
// Hubs. A legacy Worker rejects the separator as an invalid model ID.
func StoredReplyModel(model, effort string) string {
	if effort == "" {
		return model
	}
	return model + "\n" + effort
}

func SplitReplyModel(stored string) (model, effort string) {
	model, effort, _ = strings.Cut(stored, "\n")
	return model, effort
}

const CodexReplyMessagePrefix = "agenttether:"

type Approval struct {
	BotChoices     []BotChoice `json:"botChoices,omitempty"`
	Tool           string      `json:"tool,omitempty"`
	SessionID      string      `json:"sessionId"`
	DeviceID       string      `json:"deviceId"`
	ProjectID      string      `json:"projectId"`
	TaskID         string      `json:"taskId,omitempty"`
	Source         string      `json:"source"`
	ID             string      `json:"id"`
	Text           string      `json:"text,omitempty"`
	CanApprove     bool        `json:"canApprove"`
	RemoteDecision bool        `json:"remoteDecision"`
	ExpiresAt      int64       `json:"expiresAt"`
	LiveStatus     bool        `json:"liveStatus,omitempty"`
	DecisionState  string      `json:"decisionState,omitempty"`
	Questions      []Question  `json:"questions,omitempty"`

	ClaudeHandoffTurnID string `json:"claudeHandoffTurnId,omitempty"`
}

func ManagedSessionID(taskID string) string { return "t-" + taskID }
