package worker

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"agenttether/internal/protocol"
)

type serviceConnection struct {
	DeviceID string `json:"deviceId"`
	Version  string `json:"version"`
	At       int64  `json:"at"`
	Error    string `json:"error,omitempty"`
}

func serviceConnectionPath(config string) string {
	return filepath.Join(filepath.Dir(config), "logs", "hub-connection.json")
}

func (w *taskWorker) recordServiceConnection(problem error) {
	if w.updater == nil {
		return
	}
	status := serviceConnection{DeviceID: w.identity.DeviceID, Version: protocol.ReleaseVersion, At: time.Now().UnixMilli()}
	if problem != nil {
		status.Error = problem.Error()
	}
	if err := writeLocalUpdate(serviceConnectionPath(w.path), status); err != nil {
		log.Print("save Worker connection status: ", err)
	}
}

func waitForServiceConnection(ctx context.Context, path, device, version string, since time.Time) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		var status serviceConnection
		err := readLocalUpdate(serviceConnectionPath(path), &status)
		if err == nil && status.DeviceID == device && status.Version == version && status.At >= since.UnixMilli() {
			if status.Error == "" {
				return nil
			}
			last = errors.New(status.Error)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			last = err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), last)
		case <-ticker.C:
		}
	}
}
