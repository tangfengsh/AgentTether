package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
	"unicode"
)

const Version = 2 // WebSocket wire protocol version.

// ReleaseVersion identifies the Hub and Worker binaries built from this release.
var ReleaseVersion = "0.3.44"

var releasePattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.+-]+)?$`)

func ValidReleaseVersion(version string) bool {
	return len(version) <= 64 && releasePattern.MatchString(version)
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }

func ValidName(name string) bool {
	return strings.TrimSpace(name) == name && len(name) > 0 && len(name) <= 100 &&
		strings.IndexFunc(name, unicode.IsControl) == -1
}

func Token() string {
	var entropy [32]byte
	_, _ = rand.Read(entropy[:])
	return Encode(entropy[:])
}

func Encode(data []byte) string          { return base64.RawURLEncoding.EncodeToString(data) }
func Decode(data string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(data) }

func Proof(scope, audience, id, nonce string) []byte {
	return []byte("AgentTether/v1/" + scope + "\n" + audience + "\n" + id + "\n" + nonce)
}

func DeviceID(key ed25519.PublicKey) string {
	digest := sha256.Sum256(key)
	return Encode(digest[:])
}

func ValidDeviceID(id string) bool {
	digest, err := Decode(id)
	return err == nil && len(digest) == sha256.Size && Encode(digest) == id
}

type Enrollment struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
}

// ValidWorkerOS covers enrollment. Service installation and signed updates
// have separate platform requirements.
func ValidWorkerOS(platform string) bool {
	return platform == "darwin" || platform == "windows" || platform == "linux"
}

type Device struct {
	ID             string                   `json:"id"`
	SpaceID        string                   `json:"spaceId,omitempty"`
	Name           string                   `json:"name"`
	Platform       string                   `json:"platform"`
	Online         bool                     `json:"online"`
	Standby        bool                     `json:"standby,omitempty"`
	PeerOnline     bool                     `json:"peerOnline,omitempty"`
	Connection     string                   `json:"connection,omitempty"`
	Revoked        bool                     `json:"revoked"`
	WorkerVersion  string                   `json:"workerVersion,omitempty"`
	WorkerArch     string                   `json:"workerArch,omitempty"`
	WorkflowTasks  bool                     `json:"workflowTasks,omitempty"`
	BotDispatch    bool                     `json:"botDispatch,omitempty"`
	CodexRuntime   *CodexRuntime            `json:"codexRuntime,omitempty"`
	WorkerReleases []PublishedWorkerVersion `json:"workerReleases,omitempty"`
	LastSeen       int64                    `json:"lastSeen,omitempty"`
	Projects       []Project                `json:"projects"`
	DispatchAgents *[]string                `json:"dispatchAgents,omitempty"`
}

type Project struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	CanCreateProjects   bool                `json:"canCreateProjects,omitempty"`
	CanUseAsSource      bool                `json:"canUseAsSource,omitempty"`
	CanBrowseFolders    bool                `json:"canBrowseFolders,omitempty"`
	FolderRoots         []ProjectFolderRoot `json:"folderRoots,omitempty"`
	ObserveOnly         bool                `json:"observeOnly,omitempty"`
	Recent              bool                `json:"recent,omitempty"`
	Location            string              `json:"location,omitempty"`
	TextReplyAgents     []string            `json:"textReplyAgents,omitempty"`
	SessionActions      []string            `json:"sessionActions,omitempty"`
	CodexReplies        bool                `json:"codexReplies,omitempty"`
	CodexThreads        []string            `json:"codexThreads,omitempty"` // Grants advertised by older Workers.
	BlockedCodexThreads []string            `json:"blockedCodexThreads,omitempty"`
}

type Message struct {
	Type                  string              `json:"type"`
	Version               int                 `json:"version,omitempty"`
	WorkerVersion         string              `json:"workerVersion,omitempty"`
	Nonce                 string              `json:"nonce,omitempty"`
	DeviceID              string              `json:"deviceId,omitempty"`
	Signature             string              `json:"signature,omitempty"`
	Projects              []Project           `json:"projects,omitempty"`
	DispatchAgents        *[]string           `json:"dispatchAgents,omitempty"`
	Events                []Event             `json:"events,omitempty"`
	Dispatch              *Dispatch           `json:"dispatch,omitempty"`
	ActiveTaskID          string              `json:"activeTaskId,omitempty"`
	ReplayDone            bool                `json:"replayDone,omitempty"`
	RefreshProjects       bool                `json:"refreshProjects,omitempty"`
	PollDesktopDecision   bool                `json:"pollDesktopDecision,omitempty"`
	DesktopDecision       *DesktopDecision    `json:"desktopDecision,omitempty"`
	PollSessionAction     bool                `json:"pollSessionAction,omitempty"`
	SessionAction         *SessionAction      `json:"sessionAction,omitempty"`
	ClaudeStops           *[]ClaudeStopTarget `json:"claudeStops,omitempty"`
	SessionDeletes        bool                `json:"sessionDeletes,omitempty"`
	PollSessionDeletion   bool                `json:"pollSessionDeletion,omitempty"`
	SessionDeletion       *SessionDeletion    `json:"sessionDeletion,omitempty"`
	PollProjectCreation   bool                `json:"pollProjectCreation,omitempty"`
	ProjectCreation       *ProjectCreation    `json:"projectCreation,omitempty"`
	PollProjectFolders    bool                `json:"pollProjectFolders,omitempty"`
	ReadProjectFolders    *ProjectFolderRead  `json:"readProjectFolders,omitempty"`
	ProjectFolders        *ProjectFolderPage  `json:"projectFolders,omitempty"`
	LocalReports          bool                `json:"localReports,omitempty"`
	MessageReports        bool                `json:"messageReports,omitempty"`
	LANReports            bool                `json:"lanReports,omitempty"`
	MemberCheckoutFiles   bool                `json:"memberCheckoutFiles,omitempty"`
	SessionFiles          bool                `json:"sessionFiles,omitempty"`
	LocalReportSlots      int                 `json:"localReportSlots,omitempty"`
	ReadLocalReports      []LocalReportRead   `json:"readLocalReports,omitempty"`
	SessionDiffs          bool                `json:"sessionDiffs,omitempty"`
	PollSessionDiff       bool                `json:"pollSessionDiff,omitempty"`
	ReadSessionDiff       *SessionDiffRead    `json:"readSessionDiff,omitempty"`
	PollReply             bool                `json:"pollReply,omitempty"`
	ReplyInbox            bool                `json:"replyInbox,omitempty"`
	ReplyWriterWait       bool                `json:"replyWriterWait,omitempty"`
	WorkerUpdates         bool                `json:"workerUpdates,omitempty"`
	WorkerEndpoints       *WorkerEndpoints    `json:"workerEndpoints,omitempty"`
	HubPair               *HubPair            `json:"hubPair,omitempty"`
	HubNode               string              `json:"hubNode,omitempty"`
	HubPairCapable        bool                `json:"hubPairCapable,omitempty"`
	WorkflowTasks         bool                `json:"workflowTasks,omitempty"`
	RestoreWorkflowBundle string              `json:"restoreWorkflowBundle,omitempty"`
	TaskReceipts          []TaskReceipt       `json:"taskReceipts,omitempty"`
	PollReplyReceipts     bool                `json:"pollReplyReceipts,omitempty"`
	RestoreReplyIDs       []string            `json:"restoreReplyIds,omitempty"`
	DrainForUpdate        bool                `json:"drainForUpdate,omitempty"`
	Reply                 *SessionReply       `json:"reply,omitempty"`
	SharedStages          bool                `json:"sharedStages,omitempty"`
	BotDispatch           bool                `json:"botDispatch,omitempty"`
	SharedTurns           bool                `json:"sharedTurns,omitempty"`
	SharedTasks           bool                `json:"sharedTasks,omitempty"`
	TaskModels            bool                `json:"taskModels,omitempty"`
	TeamWorkflows         bool                `json:"teamWorkflows,omitempty"`
	DeferClaudeModels     bool                `json:"deferClaudeModels,omitempty"`
	ClaudeModels          *[]CodexModel       `json:"claudeModels,omitempty"`
	CodexModels           *[]CodexModel       `json:"codexModels,omitempty"`
	ReplyEfforts          bool                `json:"replyEfforts,omitempty"`
	CodexService          CodexService        `json:"codexService,omitempty"`
	CodexRuntime          *CodexRuntime       `json:"codexRuntime,omitempty"`

	// A non-nil empty list withdraws the previous question targets.
	ClaudeQuestions *[]ClaudeQuestionTarget `json:"claudeQuestions,omitempty"`
}
