package main

import (
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
	"agenttether/internal/worker"
)

func TestSetupObservation(t *testing.T) {
	for option, want := range map[string]bool{"": true, " -observe-agents": true, " -observe-agents=false": false, " --observe-agents=0": false} {
		if got, err := setupObservation("worker install -invite 'example'" + option); err != nil || got != want {
			t.Fatalf("%q: got %t, %v", option, got, err)
		}
	}
	if _, err := setupObservation("worker install -observe-agents=invalid"); err == nil {
		t.Fatal("invalid sync choice accepted")
	}
}

func TestPairingObservationChoice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := worker.Save(path, worker.Config{Hub: "https://localhost:8443", DeviceID: protocol.Token()}); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		if err := saveAgentObservation(path, enabled); err != nil {
			t.Fatal(err)
		}
		cfg, err := worker.Load(path)
		if err != nil || cfg.ObserveAllAgentSessions != enabled || (cfg.ObserveSince != 0) != enabled {
			t.Fatalf("failed to persist sync=%t: %v", enabled, err)
		}
	}
}
