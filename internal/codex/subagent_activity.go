package codex

import (
	"strings"

	"agenttether/internal/protocol"
)

// SubagentActivityEvent projects both generations of Codex activity items.
func SubagentActivityEvent(item, operation, status, name string) (protocol.Event, bool) {
	switch strings.ToLower(item) {
	case "subagentactivity", "sub_agent_activity", "collabagenttoolcall", "collab_agent_tool_call":
	default:
		return protocol.Event{}, false
	}
	if !protocol.ValidID(operation) {
		operation = ""
	}
	if !protocol.ValidID(status) {
		status = "completed"
	}
	if !protocol.ValidName(name) {
		name = ""
	}
	const tool = "subagentActivity"
	return protocol.Event{Kind: "tool", Tool: tool, ToolTarget: operation,
		Text: strings.TrimSpace(tool + " " + status + " " + name)}, true
}
