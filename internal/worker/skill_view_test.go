package worker

import (
	"agenttether/internal/protocol"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMacSkillViewPreservesLocalSkillsAndSharedFiles(t *testing.T) {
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
	cfg := Config{SkillDirectory: shared}
	state := skillStateDir(config, cfg, shared)
	view := filepath.Join(state, "codex-view")
	if err := os.MkdirAll(view, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(view, managed); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shared, "unique"), filepath.Join(view, "unique")); err != nil {
		t.Fatal(err)
	}
	original, _ := os.Lstat(managed)
	oldEntry, _ := os.Lstat(filepath.Join(view, "unique"))
	var previous protocol.SkillManifest
	refresh := func() {
		t.Helper()
		current := protocol.SkillManifest{Agents: []string{protocol.AgentCodex}, Managed: true, Files: map[string]protocol.SkillFile{}}
		children, _ := os.ReadDir(shared)
		for _, child := range children {
			name := child.Name()
			files, err := readLocalSkill(filepath.Join(shared, name), name)
			if err != nil {
				t.Fatal(err)
			}
			for path, data := range fileInfoMap(files) {
				current.Files[path] = data
			}
			current.Bindings = append(current.Bindings, protocol.SkillBinding{Name: name, Version: 1, SkillTarget: protocol.SkillTarget{Agent: protocol.AgentCodex, Mode: protocol.SkillSync}})
		}
		if previous.Files == nil {
			previous.Files = current.Files
		}
		layout, err := readSkillLayout(state, previous)
		if err != nil {
			t.Fatal(err)
		}
		if err := layout.plan(home, shared, state, previous, current); err != nil {
			t.Fatal(err)
		}
		installs, _, err := updateSkillInstallations(home, shared, state, layout, previous, current)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range installs {
			if i.Name == "common" && i.Source != "local" {
				t.Fatal("lost local priority")
			}
		}
		if now, _ := os.Lstat(managed); !os.SameFile(original, now) {
			t.Fatal("recreated the umbrella link")
		}
		if now, _ := os.Lstat(filepath.Join(view, "unique")); !os.SameFile(oldEntry, now) {
			t.Fatal("recreated unchanged managed entry")
		}
		previous = current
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
