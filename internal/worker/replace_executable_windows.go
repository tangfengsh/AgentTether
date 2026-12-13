package worker

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func replaceExecutable(ctx context.Context, source, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Rename(source, target)
	if !executableReplaceBlocked(err) {
		return err
	}
	log.Printf("Worker executable replacement blocked; retrying: %v", err)
	for _, delay := range [...]time.Duration{50, 100, 200, 400, 800, 800} {
		timer := time.NewTimer(delay * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Join(err, ctxErr)
		}
		err = os.Rename(source, target)
		if !executableReplaceBlocked(err) {
			return err
		}
	}
	return err
}

func executableReplaceBlocked(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
