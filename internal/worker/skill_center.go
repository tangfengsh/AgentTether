package worker

import (
	"agenttether/internal/protocol"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func skillAgents() []string {
	agents := []string{protocol.AgentCodex}
	if claudeBinary() != "" {
		agents = append(agents, protocol.AgentClaudeCode)
	}
	return agents
}

func (w *taskWorker) enrollSkills(ctx context.Context, base protocol.SkillManifest, agents []string) (int64, error) {
	req := protocol.SkillEnrollment{Agents: agents}
	if !base.Managed && base.Revision > 0 {
		req.Revision = base.Revision
		req.Checksum = protocol.SkillChecksum(base.Files)
	}
	data, _ := json.Marshal(req)
	res, err := w.media.request(ctx, w.identity, "skills", http.MethodPost, protocol.WorkerSkillsPath+"/enroll", data)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return 0, skillHTTPError(res)
	}
	var receipt struct{ Revision int64 }
	err = json.NewDecoder(res.Body).Decode(&receipt)
	return receipt.Revision, err
}

func validateAssignmentManifest(m protocol.SkillManifest) error {
	invalid := errors.New("invalid Skill assignments")
	if len(m.Extra) > 2 {
		return invalid
	}
	names := map[string]map[string]protocol.SkillBinding{"": {}}
	for agent, files := range m.Extra {
		if !protocol.ValidDispatchAgent(agent) || protocol.ValidateSkillFiles(files) != nil {
			return invalid
		}
		names[agent] = map[string]protocol.SkillBinding{}
	}
	seen := map[[2]string]bool{}
	for _, b := range m.Bindings {
		key := [2]string{b.Name, b.Agent}
		if !protocol.ValidSkillName(b.Name) || !protocol.ValidDispatchAgent(b.Agent) || seen[key] || b.Version <= 0 || b.Slot != "" && (b.Slot != b.Agent || b.Mode == protocol.SkillSync) || names[b.Slot] == nil {
			return invalid
		}
		if b.Mode != protocol.SkillSync && b.Mode != protocol.SkillReceive && b.Mode != protocol.SkillPinned {
			return invalid
		}
		if old, ok := names[b.Slot][b.Name]; ok && (old.Mode != b.Mode || old.Pin != b.Pin || old.Version != b.Version) {
			return invalid
		}
		seen[key] = true
		names[b.Slot][b.Name] = b
	}
	for slot, group := range names {
		files := skillSlotFiles(m, slot)
		for n := range group {
			if files[n+"/SKILL.md"].Digest == "" {
				return invalid
			}
		}
		for path := range files {
			if _, ok := group[protocol.SkillName(path)]; !ok {
				return invalid
			}
		}
	}
	return nil
}

func skillSlotFiles(m protocol.SkillManifest, slot string) map[string]protocol.SkillFile {
	if slot == "" {
		return m.Files
	}
	return m.Extra[slot]
}

type skillCheckout struct {
	name, slot, dir, mode string
	root                  *os.Root
	base, want            map[string]protocol.SkillFile
	local                 map[string]localSkillFile
}

type skillLayout struct {
	// A user-selected original is read only. The checksum identifies its
	// last common version with the writable checkout.
	Originals map[string]string `json:",omitempty"`
	// A previous direct Codex umbrella remains in place on relocation.
	Direct string `json:",omitempty"`
	// Keys are Skill names, values are storage classes (never paths from a Hub).
	Locations map[string]string
	// Keep the existing umbrella symlink stable across local folder changes.
	// This is a local state directory ID, never a remotely supplied path.
	ViewID string `json:",omitempty"`
	// Only exact, locally recorded symbolic links may be withdrawn.
	Links map[string]string
}

func readSkillLayout(state string, base protocol.SkillManifest) (skillLayout, error) {
	l := skillLayout{Locations: map[string]string{}, Links: map[string]string{}}
	f, err := os.Open(filepath.Join(state, "layout.json"))
	if err == nil {
		defer f.Close()
		if err = json.NewDecoder(f).Decode(&l); err != nil {
			return l, err
		}
		if l.Locations == nil || l.Links == nil || l.ViewID != "" && !protocol.ValidDeviceID(l.ViewID) {
			return l, errors.New("invalid Skill layout")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return l, err
	}
	if !base.Managed {
		for path := range base.Files {
			n := protocol.SkillName(path)
			if _, ok := l.Locations[n]; protocol.ValidSkillName(n) && !ok {
				l.Locations[n] = "legacy"
			}
		}
	}
	return l, nil
}

func (l skillLayout) viewDir(state string) string {
	if l.ViewID != "" {
		state = filepath.Join(filepath.Dir(state), l.ViewID)
	}
	return filepath.Join(state, "codex-view")
}

func (l skillLayout) save(state string) error {
	return writeLocalUpdate(filepath.Join(state, "layout.json"), l)
}

func (l skillLayout) rootDir(dir, state, name, slot string) string {
	if slot != "" {
		return filepath.Join(state, "copies", slot)
	}
	if l.Locations[name] == "private" {
		return filepath.Join(state, "copies", "shared")
	}
	return dir
}
func (l skillLayout) location(dir, state string, b protocol.SkillBinding) string {
	return filepath.Join(l.rootDir(dir, state, b.Name, b.Slot), b.Name)
}

func directCodexLink(home, dir string) bool {
	if home == "" {
		return false
	}
	path := filepath.Join(home, ".agents", "skills", "agenttether")
	if target, err := filepath.EvalSymlinks(path); err == nil && sameSkillPath(target, dir) {
		return true
	}
	return insideSkillDir(filepath.Join(home, ".agents", "skills"), dir)
}

func hasBinding(m protocol.SkillManifest, agent, name, slot string) bool {
	return slices.ContainsFunc(m.Bindings, func(b protocol.SkillBinding) bool { return b.Name == name && b.Agent == agent && b.Slot == slot })
}

func (l skillLayout) plan(home, dir, state string, base, remote protocol.SkillManifest) error {
	changed := false
	for name := range l.Originals {
		if !slices.ContainsFunc(remote.Bindings, func(b protocol.SkillBinding) bool { return b.Name == name && b.Mode == protocol.SkillSync }) {
			delete(l.Originals, name)
			changed = true
		}
	}
	direct := directCodexLink(home, dir)
	for _, b := range remote.Bindings {
		if b.Slot != "" {
			continue
		}
		kind := l.Locations[b.Name]
		isolated := direct && (!hasBinding(remote, protocol.AgentCodex, b.Name, "") || findLocalEntry(home, protocol.AgentCodex, b.Name, l) != "")
		active := base.Files[b.Name+"/SKILL.md"].Digest != ""
		if kind == "managed" && isolated && active {
			// A direct Codex link would otherwise expose a Claude-only
			// assignment or the writable half of a split checkout.
			if err := withdrawSkill(dir, state, b.Name, protocol.SkillFiles(base.Files, b.Name)); err != nil {
				return err
			}
		}
		if kind == "legacy" && !active || isolated {
			if kind != "private" {
				l.Locations[b.Name] = "private"
				changed = true
			}
			continue
		}
		if kind != "" {
			continue
		}
		// Existing entries (even an empty directory or a broken link) are local
		// and never become an upload source simply because of a matching name.
		_, err := os.Lstat(filepath.Join(dir, b.Name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		kind = "managed"
		if err == nil {
			kind = "private"
		}
		l.Locations[b.Name] = kind
		changed = true
	}
	if !changed {
		if _, err := os.Stat(filepath.Join(state, "layout.json")); err == nil {
			return nil
		}
	}
	return l.save(state)
}

func (c *skillCheckout) scan() (map[string]localSkillFile, error) {
	info, err := c.root.Lstat(c.name)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]localSkillFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("Skill %s 目录被链接或文件占用，未改动", c.name)
	}
	return scanSkillTree(c.root, c.name, c.base, c.want)
}

func (c *skillCheckout) changes(base protocol.SkillManifest) []protocol.SkillChange {
	if c.mode != protocol.SkillSync || c.slot != "" || c.base[c.name+"/SKILL.md"].Digest == "" || c.local[c.name+"/SKILL.md"].info.Digest == "" {
		return nil
	}
	if base.Managed && !slices.ContainsFunc(base.Bindings, func(b protocol.SkillBinding) bool { return b.Name == c.name && b.Mode == protocol.SkillSync }) {
		return nil
	}
	return collectSkillChanges(c.base, c.local, c.want)
}

func fileInfoMap(files map[string]localSkillFile) map[string]protocol.SkillFile {
	out := make(map[string]protocol.SkillFile, len(files))
	for path, file := range files {
		out[path] = file.info
	}
	return out
}

func (w *taskWorker) syncAssignedSkills(ctx context.Context, cfg Config, home, dir string) (protocol.SkillStatus, error) {
	var status protocol.SkillStatus
	if cfg.SkillDirectory == "" || dir == "" {
		return status, nil
	}
	state := skillStateDir(w.path, cfg, dir)
	path := filepath.Join(state, "manifest.json")
	base, err := readSkillBaseline(path)
	if err != nil {
		return status, err
	}
	status.Revision = base.Revision
	agents := skillAgents()
	var minRevision int64
	if !base.Managed || !slices.Equal(base.Agents, agents) {
		minRevision, err = w.enrollSkills(ctx, base, agents)
		if err != nil {
			return status, err
		}
	}
	remote, err := w.requestSkillManifest(ctx, nil, base)
	if err != nil {
		return status, err
	}
	if remote.Revision < max(base.Revision, minRevision) {
		return status, errors.New("等待主备 Hub 同步分配记录")
	}
	for _, b := range remote.Bindings {
		if b.Device != cfg.DeviceID {
			return status, errors.New("不属于此设备的 Skill 分配")
		}
	}
	layout, err := readSkillLayout(state, base)
	if err != nil {
		return status, err
	}
	if err = layout.plan(home, dir, state, base, remote); err != nil {
		return status, err
	}
	pendingPath := filepath.Join(state, "pending.json")
	pending, err := readPendingSkillApply(pendingPath)
	if err != nil {
		return status, err
	}
	if pending != nil && pending.Target.Revision > remote.Revision {
		return status, errors.New("等待 Hub 更新到中断前的版本")
	}
	var copies []*skillCheckout
	var changes []protocol.SkillChange
	seen := map[[2]string]bool{}
	for _, b := range remote.Bindings {
		key := [2]string{b.Name, b.Slot}
		if seen[key] {
			continue
		}
		seen[key] = true
		c := &skillCheckout{name: b.Name, slot: b.Slot, mode: b.Mode, dir: layout.rootDir(dir, state, b.Name, b.Slot), base: protocol.SkillFiles(skillSlotFiles(base, b.Slot), b.Name), want: protocol.SkillFiles(skillSlotFiles(remote, b.Slot), b.Name)}
		if c.dir != dir {
			if err = os.MkdirAll(c.dir, 0700); err != nil {
				return status, err
			}
			resolved, e := filepath.EvalSymlinks(c.dir)
			if e != nil || !sameSkillPath(resolved, c.dir) {
				return status, errors.New("托管副本目录被替换")
			}
		}
		c.root, err = os.OpenRoot(c.dir)
		if err != nil {
			return status, err
		}
		defer c.root.Close()
		c.local, err = c.scan()
		if err != nil {
			return status, err
		}
		if pending == nil {
			edits := c.changes(base)
			if len(edits) == 0 && layout.Originals[c.name] != "" {
				edits = c.originalEdits(dir, layout.Originals[c.name])
			}
			changes = append(changes, edits...)
		}
		copies = append(copies, c)
	}
	if len(changes) > 0 {
		upload := protocol.SkillUpload{Space: remote.Space, Revision: remote.Revision, Changes: changes}
		remote, err = w.requestSkillManifest(ctx, &upload, protocol.SkillManifest{})
		if err != nil {
			return status, err
		}
	}
	// Only apply the latest authorized projection, even if power failed during
	// an older download. Never resume a revoked assignment from pending.json.
	staged := false
	for _, c := range copies {
		c.want = protocol.SkillFiles(skillSlotFiles(remote, c.slot), c.name)
		before := fileInfoMap(c.local)
		if maps.Equal(before, c.want) {
			continue
		}
		if !staged {
			if err = writeLocalUpdate(pendingPath, pendingSkillApply{Before: map[string]protocol.SkillFile{}, Target: remote}); err != nil {
				return status, err
			}
			staged = true
		}
		intent := pendingSkillApply{Before: before, Target: protocol.SkillManifest{Files: c.want}}
		if err = w.applySkillManifest(ctx, c.root, state, c.base, c.local, intent); err != nil {
			return status, err
		}
		actual, err := c.scan()
		if err != nil {
			return status, err
		}
		if !maps.Equal(fileInfoMap(actual), c.want) {
			return status, fmt.Errorf("Skill %s 处理期间发生变更，等待重新核对", c.name)
		}
	}
	var linkErr error
	// Advance only when the read-only original and verified copy agree.
	// Divergent files stay available for deliberate manual publication.
	updated := false
	for name, old := range layout.Originals {
		sum := protocol.SkillChecksum(protocol.SkillFiles(remote.Files, name))
		if old != sum && originalSkillChecksum(dir, name) == sum {
			layout.Originals[name] = sum
			updated = true
		}
	}
	if updated {
		if err = layout.save(state); err != nil {
			return status, err
		}
	}
	if home != "" {
		status.Installs, status.Local, linkErr = updateSkillInstallations(home, dir, state, layout, base, remote)
		if linkErr != nil && status.Installs == nil {
			return status, linkErr
		}
	}
	// A blocked Agent entry must not leave an otherwise verified checkout
	// in recovery mode. Retry links on every pass, including HTTP 304.
	if !base.Managed || base.Revision != remote.Revision {
		if err = checkpointSkills(path, remote); err != nil {
			return status, err
		}
	}
	if staged || pending != nil {
		if err = os.Remove(pendingPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return status, err
		}
	}
	status.Revision = remote.Revision
	return status, linkErr
}

func (w *taskWorker) importLocalSkill(c protocol.SkillCommand, cfg Config, home string) error {
	if cfg.SkillDirectory == "" || !protocol.ValidSkillName(c.Name) || c.Checksum == "" {
		return errors.New("本机 Skill 未启用导入")
	}
	if _, err := os.Stat(w.path + ".skills-paused"); !os.IsNotExist(err) {
		return errors.New("同步已暂停")
	}
	dir, err := skillDirectory(w.path, cfg.SkillDirectory, home)
	if err != nil || !sameSkillPath(cfg.SkillDirectory, dir) {
		return errors.New("同步目录已变化")
	}
	state := skillStateDir(w.path, cfg, dir)
	base, err := readSkillBaseline(filepath.Join(state, "manifest.json"))
	if err != nil || !base.Managed || base.Revision != c.Base {
		return errors.New("版本已变化，请重新检查本机 Skill")
	}
	layout, err := readSkillLayout(state, base)
	if err != nil {
		return err
	}
	candidates := localSkillSources(home, dir, state, layout, base)
	source := candidates[[2]string{c.Agent, c.Name}]
	if source == "" {
		return errors.New("不支持导入此入口")
	}
	files, err := readLocalSkill(source, c.Name)
	if err != nil || protocol.SkillChecksum(fileInfoMap(files)) != c.Checksum {
		return errors.New("本机文件已变化，请刷新后再导入")
	}
	upload := protocol.SkillUpload{Space: protocol.SharedSkillCatalog, Revision: c.Base, ImportID: c.ID}
	for path, file := range files {
		if protocol.PrivateSkillPath(path) || !strings.HasPrefix(path, c.Name+"/") {
			return errors.New("导入包含受保护的文件")
		}
		upload.Changes = append(upload.Changes, protocol.SkillChange{Path: path, File: file.info, Data: file.data})
	}
	_, err = w.requestSkillManifest(w.ctx, &upload, protocol.SkillManifest{})
	return err
}
