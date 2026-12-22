// Package desktophubs keeps the Windows switcher's origin-only history.
package desktophubs

import (
	"slices"

	"agenttether/internal/protocol"
)

// List always pins the configured Hub. Previously saved entries are untrusted.
func List(home, current string, recent []string) []string {
	result := []string{home}
	for _, value := range append([]string{current}, recent...) {
		origin, err := protocol.Origin(value)
		if err != nil || origin != value || slices.Contains(result, origin) {
			continue
		}
		result = append(result, origin)
		if len(result) == 16 {
			break
		}
	}
	return result
}
