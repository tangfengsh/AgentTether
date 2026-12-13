//go:build !darwin

package worker

import (
	"context"
	"errors"
)

func interruptClaudeForeground(context.Context, string, claudeLocalSession) error {
	return errors.New("这台电脑支持通过 Claude Code 后台会话远程停止")
}
