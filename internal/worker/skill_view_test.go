package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMacSkillViewPreservesLocalSkillsAndSharedFiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the filtered Codex view is enabled on macOS")
	}
	base, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	catalog := filepath.Join(home, ".agents", "skills")
	shared := filepath.Join(base, "shared")
	config := filepath.Join(base, "worker.json")
	local := filepath.Join(base, "local", "common")
	writeSkill := func(dir, body string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(local, "local skill")
	writeSkill(filepath.Join(shared, "common"), "shared skill")
	writeSkill(filepath.Join(shared, "unique"), "shared only")
	if err := os.MkdirAll(catalog, 0700); err != nil {
		t.Fatal(err)
	}
	localLink := filepath.Join(catalog, "common")
	if err := os.Symlink(local, localLink); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(catalog, "agenttether")
	if err := os.Symlink(shared, managed); err != nil {
		t.Fatal(err)
	}
	cfg := Config{SkillDirectory: shared}
	refresh := func() {
		t.Helper()
		if err := ensureConfiguredSkillLink(config, cfg, home, shared, ""); err != nil {
			t.Fatal(err)
		}
	}
	assertBody := func(dir, want string) {
		t.Helper()
		if body, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || string(body) != want {
			t.Fatalf("%s: got %q (%v), want %q", dir, body, err, want)
		}
	}
	refresh()
	if got, err := os.Readlink(localLink); err != nil || got != local {
		t.Fatalf("original link changed: %q, %v", got, err)
	}
	assertBody(localLink, "local skill")
	assertBody(filepath.Join(shared, "common"), "shared skill")
	assertBody(filepath.Join(managed, "unique"), "shared only")
	if _, err := os.Lstat(filepath.Join(managed, "common")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shared duplicate is visible: %v", err)
	}
	writeSkill(filepath.Join(shared, "unique"), "updated through sync")
	writeSkill(filepath.Join(shared, "added"), "new shared skill")
	refresh()
	assertBody(filepath.Join(managed, "unique"), "updated through sync")
	assertBody(filepath.Join(managed, "added"), "new shared skill")
	if err := os.Rename(filepath.Join(shared, "added"), filepath.Join(base, "removed")); err != nil {
		t.Fatal(err)
	}
	refresh()
	if _, err := os.Lstat(filepath.Join(managed, "added")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed Skill still has a view link: %v", err)
	}
}

func TestUnconfiguredWorkerDoesNotTouchSkills(t *testing.T) {
	home := t.TempDir()
	w := &taskWorker{path: filepath.Join(home, "worker.json")}
	if err := w.syncSkillDirectory(context.Background(), Config{}, home); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unconfigured sync touched the filesystem: %v (%v)", entries, err)
	}
}
