package worker

import (
	"agenttether/internal/protocol"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func hasSkillManifest(path string) bool {
	info, err := os.Stat(filepath.Join(path, "SKILL.md"))
	return err == nil && info.Mode().IsRegular()
}

func agentSkillCatalog(home, agent string) string {
	if agent == protocol.AgentClaudeCode {
		return filepath.Join(home, ".claude", "skills")
	}
	return filepath.Join(home, ".agents", "skills")
}

func sameSkillLink(link, target string) bool {
	if target == "" {
		return false
	}
	got, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(got) {
		got = filepath.Join(filepath.Dir(link), got)
	}
	return sameSkillPath(filepath.Clean(got), target)
}

func (l skillLayout) umbrella(home string) string {
	name := "agenttether"
	if l.Direct != "" {
		name = "agenttether-shared"
	}
	return filepath.Join(agentSkillCatalog(home, protocol.AgentCodex), name)
}

func (l skillLayout) previousCatalog(home string) string {
	if l.Direct != "" && sameSkillLink(filepath.Join(agentSkillCatalog(home, protocol.AgentCodex), "agenttether"), l.Direct) {
		return l.Direct
	}
	return ""
}

func findLocalEntry(home, agent, name string, l skillLayout) string {
	if home == "" {
		return ""
	}
	catalogs := []string{agentSkillCatalog(home, agent)}
	if agent == protocol.AgentCodex {
		catalogs = append(catalogs, filepath.Join(home, ".codex", "skills"))
		if previous := l.previousCatalog(home); previous != "" {
			catalogs = append(catalogs, previous)
		}
	}
	for _, catalog := range catalogs {
		link := filepath.Join(catalog, name)
		if sameSkillLink(link, l.Links[link]) {
			continue
		}
		if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
			return link
		}
	}
	return ""
}

// Inventory is built only for opted-in, running Workers. No paths come from
// an import command: re-discover the requested name in an allowed catalog.
func localSkillSources(home, dir, state string, l skillLayout, m protocol.SkillManifest) map[[2]string]string {
	sources := map[[2]string]string{}
	add := func(agent, root string) {
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			name := entry.Name()
			if !protocol.ValidSkillName(name) || agent == "directory" && entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			path := filepath.Join(root, name)
			if sameSkillLink(path, l.Links[path]) || !hasSkillManifest(path) {
				continue
			}
			if agent == "directory" {
				kind := l.Locations[name]
				if kind == "managed" || kind == "legacy" && m.Files[name+"/SKILL.md"].Digest != "" {
					continue
				}
			}
			key := [2]string{agent, name}
			if sources[key] == "" {
				sources[key] = path
			}
		}
	}
	add("directory", dir)
	for _, agent := range m.Agents {
		if !protocol.ValidDispatchAgent(agent) {
			continue
		}
		add(agent, agentSkillCatalog(home, agent))
		if agent == protocol.AgentCodex {
			add(agent, filepath.Join(home, ".codex", "skills"))
			if previous := l.previousCatalog(home); previous != "" && !sameSkillPath(previous, dir) {
				add(agent, previous)
			}
		}
	}
	entries, _ := os.ReadDir(filepath.Join(state, "conflicts"))
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "edit-") {
			add("conflict/"+entry.Name(), filepath.Join(state, "conflicts", entry.Name()))
		}
	}
	return sources
}

func readLocalSkill(source, name string) (map[string]localSkillFile, error) {
	if !protocol.ValidSkillName(name) || !hasSkillManifest(source) {
		return nil, errors.New("无效的本机 Skill")
	}
	// A local Skill may itself be a user-created symlink. Open only its
	// resolved folder. Never descend into any nested symlink.
	root, err := os.OpenRoot(source)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, err := scanSkillDirectory(root, nil, nil)
	if err != nil {
		return nil, err
	}
	if files["SKILL.md"].info.Digest == "" {
		return nil, errors.New("缺少 SKILL.md")
	}
	out := map[string]localSkillFile{}
	for path, f := range files {
		key := name + "/" + path
		if protocol.PrivateSkillPath(key) || !protocol.ValidSkillPath(key) {
			return nil, errors.New("存在不支持的本机文件")
		}
		out[key] = f
	}
	return out, nil
}

func skillInventory(home, dir, state string, l skillLayout, m protocol.SkillManifest) ([]protocol.LocalSkill, map[[2]string]string) {
	sources := localSkillSources(home, dir, state, l, m)
	var items []protocol.LocalSkill
	checksums := map[[2]string]string{}
	for key, path := range sources {
		item := protocol.LocalSkill{Agent: key[0], Name: key[1]}
		files, err := readLocalSkill(path, item.Name)
		if err != nil {
			item.Error = "本机文件超出同步限制或无法安全读取"
		} else {
			item.Files = len(files)
			item.Checksum = protocol.SkillChecksum(fileInfoMap(files))
			checksums[key] = item.Checksum
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b protocol.LocalSkill) int { return strings.Compare(a.Agent+"/"+a.Name, b.Agent+"/"+b.Name) })
	return items, checksums
}

// The alias has a distinct Skill name as well as a distinct directory. The
// user's original entry and its front matter are never edited or renamed.
func skillAlias(state, source, name, agent string) (string, error) {
	dir := filepath.Join(state, "aliases", agent, name+"-hub")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(dir); err != nil || !sameSkillPath(resolved, dir) {
		return "", errors.New("别名目录已被替换")
	}
	data, err := os.ReadFile(filepath.Join(source, "SKILL.md"))
	if err != nil {
		return "", err
	}
	body := strings.ReplaceAll(string(data), "\r\n", "\n")
	title := "name: " + name + "-hub"
	if strings.HasPrefix(body, "---\n") {
		parts := strings.SplitN(body, "\n---", 2)
		if len(parts) != 2 {
			return "", errors.New("SKILL.md 元数据格式错误")
		}
		lines := strings.Split(parts[0], "\n")
		lines = slices.DeleteFunc(lines, func(x string) bool { return strings.HasPrefix(x, "name:") })
		body = strings.Join(lines, "\n") + "\n" + title + "\n---" + parts[1]
	} else {
		body = "---\n" + title + "\ndescription: Hub " + name + "\n---\n" + body
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	old, err := readSkillFile(root, "SKILL.md", protocol.SkillFile{})
	if err != nil {
		return "", err
	}
	f := protocol.SkillFile{Digest: protocol.SkillDigest([]byte(body)), Size: len(body)}
	if f != old.info {
		if err := replaceSkillFile(root, "SKILL.md", old.info, f, []byte(body)); err != nil {
			return "", err
		}
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Name() == "SKILL.md" || protocol.PrivateSkillPath(entry.Name()) || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		link, target := filepath.Join(dir, entry.Name()), filepath.Join(source, entry.Name())
		if !sameSkillLink(link, target) {
			if err := os.Symlink(target, link); err != nil {
				return "", err
			}
		}
	}
	return dir, nil
}

func (l skillLayout) adoptLegacyLinks(umbrella, view, dir string, base protocol.SkillManifest) {
	// Adopt only links inside our pre-existing private Mac view, matching
	// both the legacy checkpoint and the original configured path.
	if !base.Managed && sameSkillLink(umbrella, view) {
		for name, kind := range l.Locations {
			link, target := filepath.Join(view, name), filepath.Join(dir, name)
			if kind == "legacy" && base.Files[name+"/SKILL.md"].Digest != "" && sameSkillLink(link, target) {
				l.Links[link] = target
			}
		}
	}
}

// Transfer only the entry ledger. Contents and checkpoints stay in the
// previous folder. A new checkout must never treat that folder as deleted.
func carrySkillView(config, home string, cfg Config, dest string) error {
	old := cfg.SkillDirectory
	state := skillStateDir(config, cfg, old)
	base, err := readSkillBaseline(filepath.Join(state, "manifest.json"))
	if err != nil {
		return err
	}
	previous, err := readSkillLayout(state, base)
	if err != nil {
		return err
	}
	umbrella := previous.umbrella(home)
	view := previous.viewDir(state)
	previous.adoptLegacyLinks(umbrella, view, old, base)
	next, err := readSkillLayout(dest, protocol.SkillManifest{})
	if err != nil {
		return err
	}
	if sameSkillLink(umbrella, view) {
		next.ViewID = filepath.Base(filepath.Dir(view))
	}
	next.Direct = previous.Direct
	if next.Direct == "" && sameSkillLink(umbrella, old) {
		next.Direct = old
	}
	for link, target := range previous.Links {
		if sameSkillLink(link, target) {
			next.Links[link] = target
		}
	}
	if next.ViewID == "" && len(next.Links) == 0 && next.Direct == "" {
		return nil
	}
	return next.save(dest)
}

func updateSkillInstallations(home, dir, state string, l skillLayout, base, remote protocol.SkillManifest) ([]protocol.SkillInstall, []protocol.LocalSkill, error) {
	catalog := agentSkillCatalog(home, protocol.AgentCodex)
	umbrella := l.umbrella(home)
	view := l.viewDir(state)
	direct := directCodexLink(home, dir)
	oldLinks := maps.Clone(l.Links)
	l.adoptLegacyLinks(umbrella, view, dir, base)
	if err := withdrawManagedFiles(dir, state, l, base, remote); err != nil {
		return nil, nil, err
	}
	locals, checksums := skillInventory(home, dir, state, l, remote)
	desired := map[string]string{}
	var installs []protocol.SkillInstall
	var problems []error
	for _, b := range remote.Bindings {
		source := l.location(dir, state, b)
		sum := protocol.SkillChecksum(protocol.SkillFiles(skillSlotFiles(remote, b.Slot), b.Name))
		item := protocol.SkillInstall{Name: b.Name, Agent: b.Agent, Version: b.Version, Source: "hub", Checksum: sum}
		if !sameSkillPath(filepath.Dir(source), dir) {
			item.Checkout = source
		}
		entry := b.Name
		local := findLocalEntry(home, b.Agent, b.Name, l)
		if local != "" {
			item.LocalAgent = b.Agent
		}
		// An existing folder inside the configured root also remains local.
		// If it lacks an Agent entry, expose it only for this assignment.
		if local == "" && l.Locations[b.Name] == "private" && (l.Originals[b.Name] == "" || direct) && checksums[[2]string{"directory", b.Name}] != "" {
			item.LocalAgent = "directory"
			if direct && b.Agent == protocol.AgentCodex {
				local = filepath.Join(dir, b.Name)
			}
		}
		if item.LocalAgent != "" {
			item.Source = "local"
			if checksums[[2]string{item.LocalAgent, b.Name}] == sum {
				item.Source = "same"
			}
			if !b.UseHub || item.Source == "same" {
				if local != "" {
					installs = append(installs, item)
					continue
				}
				source = filepath.Join(dir, b.Name)
			} else if local == "" {
				item.Source = "hub"
			} else {
				var err error
				entry += "-hub"
				source, err = skillAlias(state, source, b.Name, b.Agent)
				if err != nil {
					item.Source = "blocked"
					item.Error = err.Error()
					installs = append(installs, item)
					problems = append(problems, err)
					continue
				}
				item.Source = "alias"
			}
		}
		if item.LocalAgent == "" && l.Originals[b.Name] != "" {
			item.LocalAgent = "directory"
		}
		if b.Agent == protocol.AgentCodex && direct && sameSkillPath(source, filepath.Join(dir, entry)) {
			installs = append(installs, item)
			continue
		}
		parent := agentSkillCatalog(home, b.Agent)
		if b.Agent == protocol.AgentCodex && !direct {
			if err := ensureViewLink(umbrella, view); err != nil {
				item.Source = "blocked"
				item.Error = err.Error()
				installs = append(installs, item)
				problems = append(problems, err)
				continue
			}
			parent = view
		}
		link := filepath.Join(parent, entry)
		desired[link] = source
		if err := l.installLink(link, source); err != nil {
			item.Source = "blocked"
			item.Error = err.Error()
			problems = append(problems, err)
		}
		installs = append(installs, item)
	}
	for link, target := range l.Links {
		if desired[link] != "" {
			continue
		}
		parent := filepath.Dir(link)
		if (parent == view || parent == catalog || parent == agentSkillCatalog(home, protocol.AgentClaudeCode)) && sameSkillLink(link, target) {
			if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
				problems = append(problems, err)
				continue
			}
		}
		delete(l.Links, link)
	}
	if !maps.Equal(oldLinks, l.Links) {
		if err := l.save(state); err != nil {
			return nil, nil, errors.Join(append(problems, err)...)
		}
	}
	return installs, locals, errors.Join(problems...)
}

func ensureViewLink(link, view string) error {
	if err := os.MkdirAll(view, 0700); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(view)
	if err != nil || !sameSkillPath(resolved, view) {
		return errors.New("托管 Skill 视图路径发生变化")
	}
	if sameSkillLink(link, view) {
		return nil
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("已有本机入口 %s，已保留", link)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		return err
	}
	return createSkillLink(view, link)
}

func (l skillLayout) installLink(link, target string) error {
	if !hasSkillManifest(target) {
		return errors.New("托管 Skill 副本校验失败")
	}
	old := l.Links[link]
	if old == target && sameSkillLink(link, old) {
		return nil
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		if !sameSkillLink(link, old) {
			return fmt.Errorf("入口 %s 已被占用，已保留", link)
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		return err
	}
	if err := createSkillLink(target, link); err != nil {
		if old != "" {
			_ = os.Symlink(old, link)
		}
		return err
	}
	l.Links[link] = target
	return nil
}

// A direct legacy Codex link exposes the configured directory itself.
// Withdraw only files created by the managed checkout that are unchanged.
// A complete backup stays outside discovery. Never remove pre-upgrade files,
// personal additions, links, secret files or a directory with other entries.
func withdrawManagedFiles(dir, state string, l skillLayout, base, remote protocol.SkillManifest) error {
	for name, kind := range l.Locations {
		if kind != "managed" || !protocol.ValidSkillName(name) || base.Files[name+"/SKILL.md"].Digest == "" || remote.Files[name+"/SKILL.md"].Digest != "" {
			continue
		}
		if err := withdrawSkill(dir, state, name, protocol.SkillFiles(base.Files, name)); err != nil {
			return err
		}
		delete(l.Locations, name)
		if err := l.save(state); err != nil {
			return err
		}
	}
	return nil
}
func withdrawSkill(dir, state, name string, files map[string]protocol.SkillFile) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	copies := map[string]localSkillFile{}
	for path, f := range files {
		file, err := readSkillFile(root, filepath.FromSlash(path), f)
		if err != nil || file.info != f {
			return nil
		}
		copies[path] = file
	}
	backup := filepath.Join(state, "withdrawn", protocol.SkillChecksum(files))
	if err := os.MkdirAll(backup, 0700); err != nil {
		return err
	}
	out, err := os.OpenRoot(backup)
	if err != nil {
		return err
	}
	defer out.Close()
	for path, file := range copies {
		path = filepath.FromSlash(path)
		old, err := readSkillFile(out, path, file.info)
		if err != nil {
			return err
		}
		if old.info != file.info {
			if err := replaceSkillFile(out, path, old.info, file.info, file.data); err != nil {
				return err
			}
		}
	}
	for path, f := range files {
		path = filepath.FromSlash(path)
		if err := checkSkillFile(root, path, f); err != nil {
			return err
		}
		if err := root.Remove(path); err != nil {
			return err
		}
		for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
			if root.Remove(parent) != nil {
				break
			}
		}
	}
	return nil
}
