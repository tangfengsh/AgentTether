package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agenttether/internal/protocol"
)

func skillDirectory(config, dir, home string) (string, error) {
	root, err := canonicalRoot(dir)
	if err != nil {
		return "", fmt.Errorf("open Skill directory: %w", err)
	}
	configDir, err := filepath.Abs(filepath.Dir(config))
	if err != nil {
		return "", err
	}
	configDir, err = filepath.EvalSymlinks(configDir)
	if err != nil {
		return "", err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	if insideSkillDir(root, configDir) || insideSkillDir(root, filepath.Join(home, ".agents")) {
		return "", errors.New("Skill directory would include Worker configuration or the entire Agent configuration")
	}
	return root, nil
}

func insideSkillDir(parent, name string) bool {
	if parent == "" || name == "" {
		return false
	}
	rel, err := filepath.Rel(parent, name)
	return err == nil && filepath.IsLocal(rel)
}

func sameSkillPath(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return err == nil && rel == "."
}

func createSkillLink(dir, link string) error {
	if insideSkillDir(dir, link) {
		return errors.New("Codex Skill link would point back into its own directory")
	}
	if err := os.Symlink(dir, link); err != nil {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("create Codex directory symlink (requires Windows Developer Mode or symbolic-link privileges): %w", err)
		}
		return fmt.Errorf("create Codex directory symlink: %w", err)
	}
	log.Printf("Codex Skill link ready: %s -> %s", link, dir)
	return nil
}

func scanSkillDirectory(root *os.Root, base, remote map[string]protocol.SkillFile) (map[string]localSkillFile, error) {
	return scanSkillTree(root, ".", base, remote)
}

func scanSkillTree(root *os.Root, start string, base, remote map[string]protocol.SkillFile) (map[string]localSkillFile, error) {
	files := make(map[string]localSkillFile)
	manifest := make(map[string]protocol.SkillFile)
	total := 0
	err := fs.WalkDir(root.FS(), start, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if protocol.IgnoreSkillEntry(entry.Name()) || protocol.PrivateSkillPath(name) && !trackedSkillPath(name, base) && !trackedSkillPath(name, remote) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !protocol.ValidSkillPath(name) {
			return fmt.Errorf("unsupported Skill path: %s", name)
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			if trackedSkillPath(name, base) || trackedSkillPath(name, remote) {
				return fmt.Errorf("tracked Skill path is a link or special file: %s", name)
			}
			return nil
		}
		// Ignore oversized local export archives only if nobody tracks this
		// path. Omitting a tracked file would propagate a deletion.
		if strings.EqualFold(filepath.Ext(name), ".zip") {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Size() > protocol.MaxSkillFileBytes && !trackedSkillPath(name, base) && !trackedSkillPath(name, remote) {
				return nil
			}
		}
		hint := base[name]
		if hint.Digest == "" {
			hint = remote[name]
		}
		file, err := readSkillFile(root, filepath.FromSlash(name), hint)
		if err != nil {
			return err
		}
		if file.info.Digest == "" {
			return fmt.Errorf("Skill file changed while scanning: %s", name)
		}
		total += file.info.Size
		if total > protocol.MaxSkillBytes || len(files) >= protocol.MaxSkillFiles {
			return errors.New("local Skill directory exceeds the sync size or file count limit")
		}
		files[name], manifest[name] = file, file.info
		return nil
	})
	if err == nil {
		err = protocol.ValidateSkillFiles(manifest)
	}
	return files, err
}

func trackedSkillPath(name string, files map[string]protocol.SkillFile) bool {
	name = strings.ToLower(name)
	for file := range files {
		file = strings.ToLower(file)
		if file == name || strings.HasPrefix(file, name+"/") {
			return true
		}
	}
	return false
}

func readSkillFile(root *os.Root, name string, hint protocol.SkillFile) (localSkillFile, error) {
	var file localSkillFile
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) {
			return file, nil
		}
		if err != nil {
			return file, err
		}
		if !info.IsDir() {
			return file, fmt.Errorf("Skill path is obstructed: %s", parent)
		}
	}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
		return file, nil
	}
	if err != nil {
		return file, err
	}
	if !info.Mode().IsRegular() || info.Size() > protocol.MaxSkillFileBytes {
		return file, fmt.Errorf("unsupported Skill file: %s", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return file, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, protocol.MaxSkillFileBytes+1))
	if err != nil {
		return file, err
	}
	current, err := f.Stat()
	if err != nil {
		return file, err
	}
	if len(data) > protocol.MaxSkillFileBytes || !os.SameFile(info, current) ||
		info.Size() != current.Size() || len(data) != int(current.Size()) || info.ModTime() != current.ModTime() || info.Mode() != current.Mode() {
		return file, fmt.Errorf("Skill file changed while reading: %s", name)
	}
	executable := info.Mode().Perm()&0111 != 0
	if runtime.GOOS == "windows" {
		executable = hint.Executable
	}
	return localSkillFile{info: protocol.SkillFile{Digest: protocol.SkillDigest(data), Size: len(data), Executable: executable}, data: data}, nil
}

func (w *taskWorker) applySkillManifest(ctx context.Context, root *os.Root, stateDir string, base map[string]protocol.SkillFile, local map[string]localSkillFile, pending pendingSkillApply) error {
	var removals, replacements []string
	downloads := make(map[string][]byte)
	remote := pending.Target.Files
	for _, name := range allSkillPaths(local, remote) {
		wanted := remote[name]
		if wanted == local[name].info {
			continue
		}
		if pending.Before[name] != local[name].info {
			continue // This edit happened after the pending revision was staged.
		}
		if wanted.Digest == "" {
			removals = append(removals, name)
			continue
		}
		if _, ok := downloads[wanted.Digest]; !ok {
			data, err := w.downloadSkill(ctx, wanted)
			if err != nil {
				return err
			}
			downloads[wanted.Digest] = data
		}
		replacements = append(replacements, name)
	}
	savedConflict := false
	for _, name := range append(removals, replacements...) {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.FromSlash(name)
		before := local[name]
		current, err := readSkillFile(root, path, before.info)
		if err != nil {
			return err
		}
		if current.info != before.info {
			return fmt.Errorf("Skill edited while receiving changes: %s", name)
		}
		if before.info != base[name] && !savedConflict && len(local) > 0 {
			savedConflict = true
			if err := preserveSkillConflict(stateDir, local); err != nil {
				return err
			}
		}
		file := remote[name]
		if file.Digest == "" {
			if err := checkSkillFile(root, path, before.info); err != nil {
				return err
			}
			if err := root.Remove(path); err != nil {
				return err
			}
			for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
				if err := root.Remove(parent); err != nil {
					break // An existing file, including ignored local data, keeps the directory.
				}
			}
		} else if err := replaceSkillFile(root, path, before.info, file, downloads[file.Digest]); err != nil {
			return err
		}
	}
	return nil
}

// Keep a complete snapshot so a later explicit import cannot lose files
// that did not participate in the conflict.
func preserveSkillConflict(stateDir string, local map[string]localSkillFile) error {
	dir := filepath.Join(stateDir, "conflicts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	backup, err := os.MkdirTemp(dir, ".saving-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(backup)
	for name, content := range local {
		path := filepath.Join(backup, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if content.info.Executable {
			mode = 0700
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		if _, err = file.Write(content.data); err == nil {
			err = file.Sync()
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
	}
	final := filepath.Join(dir, "edit-"+protocol.Token())
	if err := os.Rename(backup, final); err != nil {
		return err
	}
	log.Printf("Skill conflict: saved local files to %s", final)
	return nil
}

func checkSkillFile(root *os.Root, path string, expected protocol.SkillFile) error {
	current, err := readSkillFile(root, path, expected)
	if err == nil && current.info != expected {
		return fmt.Errorf("Skill edited while receiving changes: %s", path)
	}
	return err
}

func replaceSkillFile(root *os.Root, path string, before, file protocol.SkillFile, data []byte) error {
	parent := filepath.Dir(path)
	if err := root.MkdirAll(parent, 0700); err != nil {
		return err
	}
	temp := filepath.Join(parent, ".agenttether-skill-"+protocol.Token())
	mode := os.FileMode(0600)
	if file.Executable {
		mode = 0700
	}
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := checkSkillFile(root, path, before); err != nil {
		return err
	}
	return root.Rename(temp, path)
}
