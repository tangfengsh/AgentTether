package worker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agenttether/internal/protocol"
)

func ensureConfiguredSkillLink(config string, cfg Config, home, dir, previous string) error {
	if runtime.GOOS != "darwin" {
		return ensureSkillLink(home, dir, previous)
	}
	catalog := filepath.Join(home, ".agents", "skills")
	if resolved, err := filepath.EvalSymlinks(catalog); err == nil {
		catalog = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	configDir, err := canonicalDirectory(filepath.Dir(config))
	if err != nil {
		return err
	}
	config = filepath.Join(configDir, filepath.Base(config))
	view := filepath.Join(skillStateDir(config, cfg, dir), "codex-view")
	from := []string{dir, view, previous}
	if previous != "" {
		from = append(from, filepath.Join(skillStateDir(config, cfg, previous), "codex-view"))
	}
	target := dir
	if !insideSkillDir(catalog, dir) {
		target, err = updateSkillView(catalog, dir, view)
		if err != nil {
			return err
		}
	}
	return ensureSkillLink(home, target, from...)
}

// Build Codex's view outside the synchronized directory. Hiding an entry here
// must never remove it from the local catalog or publish a deletion to the Hub.
func updateSkillView(catalog, dir, view string) (string, error) {
	localEntries, err := os.ReadDir(catalog)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	sharedEntries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	localNames := make(map[string]string, len(localEntries))
	for _, entry := range localEntries {
		if !strings.EqualFold(entry.Name(), "agenttether") {
			localNames[strings.ToLower(entry.Name())] = entry.Name()
		}
	}
	visible := make(map[string]bool, len(sharedEntries))
	excluded := false
	for _, entry := range sharedEntries {
		name := entry.Name()
		if protocol.IgnoreSkillEntry(name) || !entry.IsDir() && !entry.Type().IsRegular() {
			continue
		}
		local, found := localNames[strings.ToLower(name)]
		if found && entry.IsDir() && hasSkillManifest(filepath.Join(dir, name)) && hasSkillManifest(filepath.Join(catalog, local)) {
			excluded = true
			continue
		}
		visible[name] = true
	}
	if !excluded {
		return dir, nil
	}
	if err := refreshSkillView(view, dir, visible); err != nil {
		return "", err
	}
	return view, nil
}

func hasSkillManifest(path string) bool {
	info, err := os.Stat(filepath.Join(path, "SKILL.md"))
	return err == nil && info.Mode().IsRegular()
}

func refreshSkillView(view, dir string, visible map[string]bool) error {
	if err := os.MkdirAll(view, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(view)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("Codex Skill view is not a directory: %s", view)
	}
	root, err := os.OpenRoot(view)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		target, err := root.Readlink(name)
		if err != nil || !sameSkillPath(target, filepath.Join(dir, name)) {
			return fmt.Errorf("unexpected entry in Codex Skill view: %s", name)
		}
		if visible[name] {
			delete(visible, name)
		} else if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for name := range visible {
		target := filepath.Join(dir, name)
		if err := root.Symlink(target, name); err != nil {
			if existing, readErr := root.Readlink(name); readErr != nil || !sameSkillPath(existing, target) {
				return err
			}
		}
	}
	return nil
}
