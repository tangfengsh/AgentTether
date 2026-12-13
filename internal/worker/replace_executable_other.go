//go:build !windows

package worker

import (
	"context"
	"os"
)

func replaceExecutable(ctx context.Context, source, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(source, target)
}
