package protocol

import (
	"strings"
	"unicode"
)

func ValidSkillFolder(name string) bool {
	return name != "" && len(name) <= 64 && !strings.ContainsAny(name, `./\:*?"<>|`) && strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

type SkillStatus struct {
	Directory string
	BaseDir   string `json:",omitempty"`
	Paused    bool
	Revision  int64
	Error     string
	Conflicts int
	Ack       string
}
type SkillCommand struct {
	ID       string
	Action   string
	Folder   string
	Previous string `json:",omitempty"`
}
