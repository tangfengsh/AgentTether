package codex

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

type TurnError struct {
	Message string `json:"message"`
}

func (e *TurnError) Detail() string {
	if e == nil {
		return ""
	}
	text := strings.TrimSpace(strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, e.Message))
	if len(text) <= protocol.MaxOutput {
		return text
	}
	end := protocol.MaxOutput - len("…")
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}
