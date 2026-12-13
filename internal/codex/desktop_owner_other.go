//go:build !windows

package codex

import "context"

var dialDesktopOwner func() (desktopOwnerPipe, error)
var findDesktopAppTools func(context.Context) []openDesktopToolPipe
var sendWindowsDesktopReply func(context.Context, desktopWindowReply) (string, error)
