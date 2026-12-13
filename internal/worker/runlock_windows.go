package worker

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
)

func runLock(path string) (func(), error) {
	f, err := os.OpenFile(path+".run.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	var offset windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset); err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errors.New("a Worker is already running with this configuration")
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
