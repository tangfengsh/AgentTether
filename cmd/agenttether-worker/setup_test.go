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

func TestTerminalAuthorizationIsLocalAndOptIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	cfg := worker.Config{DeviceID: protocol.Token(), Hub: "https://example.test"}
	if err := cfg.AddProject("repo", "Repo", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddObservedProject("readonly", "Readonly", t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	if err := worker.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	check := func(enabled bool) {
		t.Helper()
		loaded, err := worker.Load(path)
		if err != nil || len(loaded.Projects) != 2 || loaded.Projects[0].Terminal != enabled || loaded.Projects[1].Terminal || loaded.DeviceID != cfg.DeviceID {
			t.Fatalf("wrong saved project permissions (want enabled=%v): %v", enabled, err)
		}
	}
	check(false)
	for _, id := range []string{"readonly", "missing", ""} {
		if err := run(t.Context(), []string{"project-terminal", "-config", path, "-id", id, "-enable"}); err == nil {
			t.Fatalf("accepted %q", id)
		}
		check(false)
	}
	command := []string{"project-terminal", "-config", path, "-id", "repo"}
	if err := run(t.Context(), append(command, "-enable")); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := run(t.Context(), command); err != nil {
		t.Fatal(err)
	}
	check(false)
}
