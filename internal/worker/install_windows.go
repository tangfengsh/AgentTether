package worker

import (
	"context"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func registerService(ctx context.Context, binary string) error {
	if err := stopWindowsWorker(ctx, binary); err != nil {
		return err
	}
	launcher, err := installServiceLauncher(binary)
	if err != nil {
		return err
	}
	return registerWindowsTask(ctx, launcher, "run-service -background")
}

func quietWorkerChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

func HideWorkerServiceConsole() {
	_, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call()
}
