//go:build !windows

package main

import "errors"

func primaryUpdaterCommand(_ []string) error {
	return errors.New("the primary Hub updater runs on Windows")
}

func supportedPrimaryUpdater() bool { return false }
