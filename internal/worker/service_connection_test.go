package worker

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstallerRequiresCurrentWorkerConnection(t *testing.T) {
	config := filepath.Join(t.TempDir(), "worker.json")
	since := time.Now()
	status := serviceConnection{DeviceID: "paired-device", Version: "0.3.1", At: since.Add(-time.Second).UnixMilli()}
	write := func() {
		t.Helper()
		if err := writeLocalUpdate(serviceConnectionPath(config), status); err != nil {
			t.Fatal(err)
		}
	}
	wait := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		return waitForServiceConnection(ctx, config, "paired-device", "0.3.1", since)
	}
	write()
	if err := wait(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("installer accepted a stale receipt: %v", err)
	}
	status.At, status.Version = time.Now().UnixMilli(), "0.3.0"
	write()
	if err := wait(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("installer accepted a receipt from the old binary: %v", err)
	}
	status.Version, status.Error = "0.3.1", "could not connect to the Hub"
	write()
	if err := wait(); err == nil || !strings.Contains(err.Error(), status.Error) {
		t.Fatalf("installer lost the connection failure: %v", err)
	}
	status.Error = ""
	write()
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}
