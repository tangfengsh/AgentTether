package protocol

import (
	"strings"
	"unicode"
)

func ValidSkillFolder(name string) bool {
	return name != "" && len(name) <= 64 && !strings.ContainsAny(name, `./\:*?"<>|`) && strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

type SkillStatus struct {
	DirectorySetup bool         `json:",omitempty"`
	Suggested      string       `json:",omitempty"`
	Review         *SkillReview `json:",omitempty"`
	SetupError     string       `json:",omitempty"`
	Directory      string
	BaseDir        string `json:",omitempty"`
	Paused         bool
	Revision       int64
	Error          string
	Conflicts      int
	Ack            string
	Center         bool           `json:",omitempty"`
	Agents         []string       `json:",omitempty"`
	Installs       []SkillInstall `json:",omitempty"`
	Local          []LocalSkill   `json:",omitempty"`
}

type SkillInstall struct {
	Checkout   string `json:",omitempty"`
	LocalAgent string `json:",omitempty"`
	Name       string
	Agent      string
	Source     string // hub, same, local, alias, blocked
	Version    int
	Checksum   string `json:",omitempty"`
	Error      string `json:",omitempty"`
}

type LocalSkill struct {
	Name     string
	Agent    string // codex, claude-code, directory or a saved conflict
	Checksum string `json:",omitempty"`
	Files    int
	Error    string `json:",omitempty"`
}
type SkillCommand struct {
	ReviewID string        `json:",omitempty"`
	Choices  []SkillChoice `json:",omitempty"`
	Agents   []string      `json:",omitempty"`
	ID       string
	Action   string
	Folder   string
	Previous string `json:",omitempty"`
	Name     string `json:",omitempty"`
	Agent    string `json:",omitempty"`
	Base     int64  `json:",omitempty"`
	Checksum string `json:",omitempty"`
}

// A short-lived, read-only snapshot of an explicitly requested folder.
// Only names and fingerprints cross the wire before the operator confirms.
type SkillReview struct {
	ID, Directory, Previous string
	Base, Expires           int64
	Exists                  bool
	Items                   []SkillReviewItem
}

type SkillReviewItem struct {
	Name     string
	Files    int
	Checksum string `json:",omitempty"`
	Error    string `json:",omitempty"`
}

type SkillChoice struct {
	Name   string
	Action string // upload (new), replace (explicit), download, reuse
}
