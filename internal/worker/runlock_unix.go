//go:build darwin || linux

package worker

import (
	"errors"
	"os"
	"syscall"
)

func runLock(path string) (func(), error) {
	f, err := os.OpenFile(path+".run.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("a Worker is already running with this configuration")
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
