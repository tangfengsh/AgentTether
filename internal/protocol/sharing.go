package protocol

import (
	"net/mail"
	"strings"
)

const SharedReviewScope = "shared-checkout"

type SharedStage struct {
	BotID, BotRevision, Name, Instructions, Model, ReasoningEffort string
}

type SharedTask struct {
	Stages                              []SharedStage `json:",omitempty"`
	Turn                                int           `json:",omitempty"`
	Prompt                              string        `json:",omitempty"`
	RequestID                           string        `json:",omitempty"`
	Responder                           string        `json:",omitempty"`
	ResponderRevision                   string        `json:",omitempty"`
	LegacyPrompt                        string        `json:",omitempty"`
	Member, Author, Email               string
	Skills                              []string
	AllSkills, HubSkills, ReuseAgent    bool
	PersonalSkills                      map[string]string
	Commit, Push, PersonalGit, Pull, PR bool
}

func ValidGitIdentity(name, email string) bool {
	if !ValidName(name) || strings.ContainsAny(name, "<>") || len(email) > 254 {
		return false
	}
	a, e := mail.ParseAddress(email)
	return e == nil && a.Address == email && !strings.ContainsAny(email, "<>\r\n")
}
func MemberTask(id string) bool { return len(id) == 50 && strings.HasPrefix(id, "member-") }
