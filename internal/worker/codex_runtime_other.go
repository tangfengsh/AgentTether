//go:build !windows

package worker

import (
	"context"

	"agenttether/internal/protocol"
)

func inspectCodexRuntime(context.Context, string, string) *protocol.CodexRuntime {
	return nil
}
