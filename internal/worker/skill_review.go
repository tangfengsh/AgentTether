package worker

import (
	"agenttether/internal/protocol"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Interpret paths on the Worker, never on the phone or the Hub. Resolve only
// real local folders. Even a missing leaf is checked before it may be created.
func reviewSkillPath(config, home, raw string) (string, bool, error) {
	bad := errors.New("请填写本机绝对路径，不能使用根目录、主目录、链接或 Agent 配置目录")
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", false, bad
	}
	raw = filepath.FromSlash(raw)
	sep := string(filepath.Separator)
	if strings.HasPrefix(raw, "~"+sep) {
		raw = home + raw[1:]
	}
	if runtime.GOOS == "windows" {
		if strings.HasPrefix(strings.ToUpper(raw), "%USERPROFILE%"+sep) {
			raw = home + raw[len("%USERPROFILE%"):]
		}
		if len(filepath.VolumeName(raw)) != 2 || strings.Contains(raw[2:], ":") {
			return "", false, bad
		}
	}
	if !filepath.IsAbs(raw) {
		return "", false, bad
	}
	for _, part := range strings.Split(raw, sep) {
		if part == ".." || protocol.PrivateSkillPath(part) {
			return "", false, bad
		}
		switch strings.ToLower(part) {
		case ".agents", ".codex", ".claude", ".config", ".local", ".kube", ".docker", ".azure", ".gcloud":
			return "", false, bad
		}
		if runtime.GOOS == "windows" && part != "" && !strings.HasSuffix(part, ":") && !protocol.ValidSkillPath(part) {
			return "", false, bad
		}
	}
	dir := filepath.Clean(raw)
	// These system aliases are canonical on macOS, including os.TempDir().
	if runtime.GOOS == "darwin" && (strings.HasPrefix(dir, "/var/") || strings.HasPrefix(dir, "/tmp/")) {
		dir = "/private" + dir
	}
	parent, err := canonicalDirectory(filepath.Dir(config))
	if err != nil {
		return "", false, err
	}
	home, err = canonicalDirectory(home)
	if err != nil {
		return "", false, err
	}
	if filepath.Dir(dir) == dir || insideSkillDir(dir, home) || insideSkillDir(dir, parent) || insideSkillDir(parent, dir) {
		return "", false, bad
	}
	exists := true
	for d := dir; filepath.Dir(d) != d; d = filepath.Dir(d) {
		item, err := os.Lstat(d)
		if errors.Is(err, fs.ErrNotExist) {
			exists = false
			continue
		}
		if err != nil || !item.IsDir() || item.Mode()&os.ModeSymlink != 0 {
			return "", false, bad
		}
		canonical, err := filepath.EvalSymlinks(d)
		if err != nil || !sameSkillPath(canonical, d) {
			return "", false, bad
		}
		break
	}
	return dir, exists, nil
}

// Scan exactly one level of Skill roots. Do not discover Agent catalogs,
// follow symlinks, create missing paths or stage file data during comparison.
func (w *taskWorker) compareSkills(c protocol.SkillCommand, cfg Config, home string, uploads map[string]bool) (*protocol.SkillReview, []protocol.SkillChange, error) {
	if c.Previous != cfg.SkillDirectory {
		return nil, nil, errors.New("当前目录已变化，请重新对比")
	}
	dir, exists, err := reviewSkillPath(w.path, home, c.Folder)
	if err != nil {
		return nil, nil, err
	}
	if old := cfg.SkillDirectory; old != "" && !sameSkillPath(old, dir) && (insideSkillDir(dir, old) || insideSkillDir(old, dir)) {
		return nil, nil, errors.New("新旧同步目录不能相互嵌套")
	}
	result := &protocol.SkillReview{ID: c.ID, Directory: dir, Previous: c.Previous, Base: c.Base, Exists: exists, Expires: time.Now().Add(10 * time.Minute).UnixMilli(), Items: []protocol.SkillReviewItem{}}
	if !exists {
		return result, nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if info, e := root.Lstat("SKILL.md"); e == nil && info.Mode().IsRegular() {
		return nil, nil, errors.New("请选择包含多个 Skill 文件夹的上级目录")
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	var changes []protocol.SkillChange
	total := 0
	fold := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !protocol.ValidSkillName(name) || protocol.PrivateSkillPath(name) {
			continue
		}
		item := protocol.SkillReviewItem{Name: name}
		if entry.Type()&os.ModeSymlink != 0 {
			item.Error = "已有软链接，保留原样"
		} else {
			if !entry.IsDir() {
				continue
			}
			meta, e := root.Lstat(filepath.Join(name, "SKILL.md"))
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			if e != nil || !meta.Mode().IsRegular() {
				item.Error = "无法安全读取 SKILL.md，保留原样"
			} else {
				files, e := scanSkillTree(root, name, nil, nil)
				if e != nil || files[name+"/SKILL.md"].info.Digest == "" {
					item.Error = "含不支持的文件或超过大小限制"
				} else {
					item.Files = len(files)
					item.Checksum = protocol.SkillChecksum(fileInfoMap(files))
					if uploads[name] {
						for path, file := range files {
							total += len(file.data)
							if total > protocol.MaxSkillBytes || len(changes) >= protocol.MaxSkillFiles || protocol.PrivateSkillPath(path) {
								return nil, nil, errors.New("所选文件超过同步限制或包含受保护内容")
							}
							changes = append(changes, protocol.SkillChange{Path: path, File: file.info, Data: file.data})
						}
					}
				}
			}
		}
		lower := strings.ToLower(name)
		if fold[lower] {
			return nil, nil, fmt.Errorf("存在仅大小写不同的 Skill %s，请先在本机核对", name)
		}
		fold[lower] = true
		result.Items = append(result.Items, item)
		if len(result.Items) > protocol.MaxSkillFiles {
			return nil, nil, errors.New("该目录包含过多 Skill，请选择更具体的目录")
		}
	}
	return result, changes, nil
}

func (w *taskWorker) confirmSkills(c protocol.SkillCommand, cfg Config, home string, r *protocol.SkillReview) error {
	stale := errors.New("目录或文件已变化，请重新对比")
	if r == nil || c.ReviewID != r.ID || r.ID == "" || !protocol.ValidDeviceID(c.ID) ||
		c.Base != r.Base || c.Folder != r.Directory || r.Previous != c.Previous || time.Now().UnixMilli() >= r.Expires {
		return stale
	}
	if _, err := os.Stat(w.path + ".skills-paused"); !os.IsNotExist(err) {
		return errors.New("请先恢复同步")
	}
	upload := map[string]bool{}
	for _, choice := range c.Choices {
		if choice.Action == "upload" || choice.Action == "replace" {
			upload[choice.Name] = true
		}
	}
	current, changes, err := w.compareSkills(c, cfg, home, upload)
	if err != nil {
		return err
	}
	if current.Directory != r.Directory || current.Exists != r.Exists || !slices.Equal(current.Items, r.Items) {
		return stale
	}
	// A bad drive or a read-only destination must not commit assignments and
	// leave the Worker permanently trying to switch to an unusable folder.
	if !sameSkillPath(cfg.SkillDirectory, r.Directory) {
		if err := prepareSkillDestination(r.Directory, r.Exists); err != nil {
			return err
		}
	}
	// Only an explicitly approved real directory may contribute later edits.
	// An Agent symlink or a download into a conflicting name never can.
	sources := map[string]string{}
	for _, choice := range c.Choices {
		if choice.Action != "download" {
			for _, item := range r.Items {
				if item.Name == choice.Name && item.Checksum != "" && item.Error == "" {
					sources[item.Name] = item.Checksum
				}
			}
		}
	}
	return w.commitSkillDirectory(cfg, home, c, changes, sources)
}

func prepareSkillDestination(dir string, exists bool) error {
	if !exists {
		parent := filepath.Dir(dir)
		for {
			if _, err := os.Lstat(parent); err == nil {
				break
			} else if !os.IsNotExist(err) || filepath.Dir(parent) == parent {
				return err
			}
			parent = filepath.Dir(parent)
		}
		root, err := os.OpenRoot(parent)
		if err != nil {
			return err
		}
		defer root.Close()
		rel, err := filepath.Rel(parent, dir)
		if err != nil || !filepath.IsLocal(rel) {
			return errors.New("无法安全创建同步目录")
		}
		if err = root.MkdirAll(filepath.Dir(rel), 0700); err != nil {
			return err
		}
		if err = root.Mkdir(rel, 0700); err != nil {
			return err
		}
	}
	if actual, err := canonicalRoot(dir); err != nil || !sameSkillPath(actual, dir) {
		return errors.New("目标目录已变化，请重新对比")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	probe := ".agenttether-skill-check-" + protocol.Token()
	f, err := root.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("同步目录不可写，请选择其他目录或检查权限: %w", err)
	}
	return errors.Join(f.Close(), root.Remove(probe))
}

// A selected original may publish edits while all three snapshots have a
// common base. An independent Hub/copy edit always wins over an automatic
// merge. Never interpret a removed directory or a substituted link as data.
func originalSkillFiles(dir, name string, base map[string]protocol.SkillFile) map[string]localSkillFile {
	if !protocol.ValidSkillName(name) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	files, err := scanSkillTree(root, name, base, nil)
	if err != nil || files[name+"/SKILL.md"].info.Digest == "" {
		return nil
	}
	return files
}

func originalSkillChecksum(dir, name string) string {
	return protocol.SkillChecksum(fileInfoMap(originalSkillFiles(dir, name, nil)))
}

func (c *skillCheckout) originalEdits(dir, last string) []protocol.SkillChange {
	if c.mode != protocol.SkillSync || c.slot != "" || c.dir == dir || !maps.Equal(c.base, c.want) ||
		!maps.Equal(c.base, fileInfoMap(c.local)) || protocol.SkillChecksum(c.base) != last {
		return nil
	}
	files := originalSkillFiles(dir, c.name, c.base)
	if files == nil {
		return nil
	}
	return collectSkillChanges(c.base, files, c.want)
}
