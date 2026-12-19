package worker

import (
	"agenttether/internal/protocol"
	"os"
	"path/filepath"
	"testing"
)

func TestSkillControlBoundary(t *testing.T) {
	home := t.TempDir()
	w := &taskWorker{path: filepath.Join(home, "worker.json")}
	cfg := Config{SkillDirectory: filepath.Join(home, "existing")}
	for _, folder := range []string{"", ".", "../secret", "a/b", "a\\b", home} {
		if w.skillAction(protocol.SkillCommand{Action: "setup", Folder: folder}, Config{}, home) == nil {
			t.Fatalf("accepted %q", folder)
		}
	}
	if w.skillAction(protocol.SkillCommand{Action: "setup", Folder: "new"}, cfg, home) == nil {
		t.Fatal("replaced enrolled folder")
	}
	for _, action := range []string{"pause", "resume"} {
		if e := w.skillAction(protocol.SkillCommand{Action: action}, cfg, home); e != nil {
			t.Fatal(e)
		}
		_, e := os.Stat(w.path + ".skills-paused")
		if (action == "pause") != (e == nil) {
			t.Fatal(action, e)
		}
	}
}

func TestSkillOversizedLocalExport(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("ok"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "big.zip"), make([]byte, protocol.MaxSkillFileBytes+1), 0600); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	files, e := scanSkillDirectory(root, nil, nil)
	if e != nil || len(files) != 1 || files["SKILL.md"].info.Size != 2 {
		t.Fatal(e)
	}
	tracked := map[string]protocol.SkillFile{"big.zip": {}}
	if _, e = scanSkillDirectory(root, tracked, nil); e == nil {
		t.Fatal("tracked export disappeared")
	}
	if _, e = scanSkillDirectory(root, nil, tracked); e == nil {
		t.Fatal("remote export ignored")
	}
}

func TestSkillRelocatePreservesOldFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	w := &taskWorker{path: filepath.Join(home, "config", "worker.json")}
	old := filepath.Join(home, "old")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(old, "SKILL.md")
	if err := os.WriteFile(f, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Hub: "https://hub.example", DeviceID: protocol.Token(), SkillDirectory: old}
	if err := Save(w.path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := w.skillAction(protocol.SkillCommand{Action: "pause"}, cfg, home); err != nil {
		t.Fatal(err)
	}
	cmd := protocol.SkillCommand{Action: "relocate", Folder: "New", Previous: "stale"}
	if w.skillAction(cmd, cfg, home) == nil {
		t.Fatal("accepted stale directory")
	}
	cmd.Previous = old
	canonicalHome, err := canonicalDirectory(home)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Folder = "Reused"
	state := skillStateDir(w.path, cfg, filepath.Join(canonicalHome, "AgentTetherSkills", cmd.Folder))
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	if w.skillAction(cmd, cfg, home) == nil {
		t.Fatal("accepted a stale sync checkpoint")
	}
	cmd.Folder = "New"
	if w.skillAction(cmd, cfg, home) == nil {
		t.Fatal("legacy relocation bypassed confirmation")
	}
	destPath := filepath.Join(canonicalHome, "AgentTetherSkills", "New")
	if err := ConfigureSkillDirectory(w.path, destPath); err != nil {
		t.Fatal(err)
	}
	suggested, err := Load(w.path)
	if err != nil || suggested.SkillDirectory != old || suggested.SuggestedSkillDirectory != destPath {
		t.Fatal("proposal activated before confirmation")
	}
	if _, err := os.Stat(destPath); !os.IsNotExist(err) {
		t.Fatal("proposal created a directory")
	}
	if err := w.activateSkillDirectory(cfg, home, skillConfirmation{Owner: replyOwner(cfg), ID: protocol.Token(), Previous: old, Directory: destPath}); err != nil {
		t.Fatal(err)
	}
	updated, err := Load(w.path)
	dest, resolveErr := filepath.EvalSymlinks(filepath.Join(home, "AgentTetherSkills", "New"))
	if err != nil || resolveErr != nil || updated.SkillDirectory != dest || updated.DeviceID != cfg.DeviceID {
		t.Fatal("unexpected config", err, resolveErr)
	}
	if b, err := os.ReadFile(f); err != nil || string(b) != "local" {
		t.Fatal("old Skill modified")
	}
	if _, err := os.Stat(w.path + ".skills-paused"); err != nil {
		t.Fatal("lost pause state")
	}
}
