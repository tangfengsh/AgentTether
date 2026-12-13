//go:build !windows

package main

func nativeBootCommand(_ []string) func() error { return nil }
