package protocol

import (
	"strings"
	"unicode"
)

// Only the ticket travels in task history. A Worker fetches instructions with
// its own device identity while this exact task is active.
type BotTicket struct {
	Space    string `json:"space"`
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Revision string `json:"revision,omitempty"`
	Mode     string `json:"mode"`
	Role     string `json:"role,omitempty"`
	Handoff  bool   `json:"handoff,omitempty"`
}

// A phone can temporarily choose another permitted role for a handoff.
// Empty BotRole accepts the proposal. The reserved value cannot be a role ID.
const KeepCurrentAgent = "_current"
const BotHandoffTool = "botHandoff"

type BotChoice struct {
	Role string `json:"role"`
	Name string `json:"name"`
}

type BotAssignment struct {
	BotTicket
	Instructions    string   `json:"instructions,omitempty"`
	Skills          []string `json:"skills,omitempty"`
	Model           string   `json:"model,omitempty"`
	ReasoningEffort string   `json:"reasoningEffort,omitempty"`
	// Roles the current Agent can explicitly request on this machine.
	Roles        []string    `json:"roles,omitempty"`
	Alternatives []BotTicket `json:"alternatives,omitempty"`
}

func BotSkills(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",，、;", r) })
}
