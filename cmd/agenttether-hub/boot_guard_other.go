//go:build !windows

package main

import "errors"

func nativeBootCommand(_ []string) func() error { return nil }

func guardPrimaryDatabase(_, _ string) (func(), error) {
	return nil, errors.New("managed primary database directory requires Windows")
}
