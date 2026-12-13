//go:build !darwin && !windows

package worker

import (
	"context"
	"errors"
	"os/exec"
)

func registerService(_ context.Context, _ string) error {
	return errors.New("unsupported worker installation platform")
}

func quietWorkerChild(_ *exec.Cmd) {}
func HideWorkerServiceConsole()    {}
