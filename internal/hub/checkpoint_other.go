//go:build !windows

package hub

func sampleCheckpointPressure(_ *sqliteCheckpoint) *checkpointPressure { return nil }
