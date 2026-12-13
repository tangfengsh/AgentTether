package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func interruptClaudeForeground(ctx context.Context, binary string, session claudeLocalSession) error {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return errors.New("无法核实 Claude Code 程序")
	}
	before, err := unix.SysctlKinfoProc("kern.proc.pid", session.PID)
	if err != nil || int(before.Proc.P_pid) != session.PID || before.Eproc.Ucred.Uid != uint32(os.Geteuid()) {
		return errors.New("Claude Code 原进程已变化，请刷新")
	}
	name := filepath.Base(resolved)
	start := before.Proc.P_starttime
	startedAt := start.Sec*1000 + int64(start.Usec)/1000
	if unix.ByteSliceToString(before.Proc.P_comm[:]) != name[:min(len(name), 16)] ||
		session.StartedAt < startedAt || session.StartedAt-startedAt > 5000 || ctx.Err() != nil {
		return errors.New("无法核实 Claude Code 原进程，请刷新")
	}
	if err := unix.Kill(session.PID, unix.SIGINT); err != nil {
		return errors.New("Claude Code 未收到停止请求")
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, err := unix.SysctlKinfoProc("kern.proc.pid", session.PID)
		if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) ||
			(errors.Is(err, unix.EIO) && errors.Is(unix.Kill(session.PID, 0), unix.ESRCH)) ||
			(err == nil && (current.Proc.P_pid == 0 || current.Proc.P_starttime != start)) {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("Claude Code 尚未确认退出，请检查当前状态")
		case <-ticker.C:
		}
	}
}
