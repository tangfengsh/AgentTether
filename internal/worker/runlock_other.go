//go:build !darwin && !linux && !windows

package worker

import "errors"

func runLock(_ string) (func(), error) {
	return nil, errors.New("worker execution is supported on Windows, macOS and Linux")
}
