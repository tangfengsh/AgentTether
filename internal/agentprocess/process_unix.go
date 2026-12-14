//go:build darwin || linux

package agentprocess

import (
	"os/exec"
	"sync"
	"syscall"
)

func Prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func Contain(cmd *exec.Cmd) (func(), error) {
	return sync.OnceFunc(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }), nil
}
