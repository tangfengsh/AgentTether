//go:build !darwin && !windows

package agentprocess

import "os/exec"

func Prepare(_ *exec.Cmd) {}
func Contain(cmd *exec.Cmd) (func(), error) {
	return func() { _ = cmd.Process.Kill() }, nil
}
