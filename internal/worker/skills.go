package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"agenttether/internal/protocol"
)

const maxSkillManifest = 3 << 20

func ConfigureSkillDirectory(config, dir string) error {
	cfg, err := Load(config)
	if err != nil {
		return err
	}
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
		return errors.New("choose an absolute Skill directory below the filesystem root")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root, err := skillDirectory(config, dir, home)
	if err != nil {
		return err
	}
	previous := cfg.SkillDirectory
	if previous != "" && !sameSkillPath(previous, root) {
		if err := ensureSkillLink(home, root, previous); err != nil {
			return err
		}
	}
	cfg.SkillDirectory = root
	if err := Save(config, cfg); err != nil {
		return err
	}
	fmt.Printf("Skill directory: %s\n", root)
	if err := ensureSkillLink(home, root, previous); err != nil {
		return fmt.Errorf("Skill directory saved, but Codex link setup failed: %w", err)
	}
	return nil
}

type localSkillFile struct {
	info protocol.SkillFile
	data []byte
}

type pendingSkillApply struct {
	Target protocol.SkillManifest        `json:"target"`
	Before map[string]protocol.SkillFile `json:"before"`
}

func skillStateDir(config string, cfg Config, root string) string {
	key := protocol.SkillDigest([]byte(replyOwner(cfg) + "\x00" + root + "\x00" + protocol.SharedSkillCatalog))
	return filepath.Join(filepath.Dir(config), "skill-sync", key)
}

func (w *taskWorker) runSkillSync() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var lastError string
	for w.ctx.Err() == nil {
		cfg, err := w.loadConfig()
		if err == nil && cfg.SkillDirectory != "" {
			home, homeErr := os.UserHomeDir()
			if homeErr == nil {
				err = w.syncSkillDirectory(w.ctx, cfg, home)
			} else {
				err = homeErr
			}
		}
		if err == nil {
			lastError = ""
		} else if w.ctx.Err() == nil && err.Error() != lastError {
			lastError = err.Error()
			log.Printf("Skill sync: %v", err)
		}
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *taskWorker) syncSkillDirectory(ctx context.Context, cfg Config, home string) error {
	dir, err := skillDirectory(w.path, cfg.SkillDirectory, home)
	if err != nil {
		return err
	}
	if !sameSkillPath(cfg.SkillDirectory, dir) {
		return errors.New("Skill directory now resolves to a different path; configure the actual directory again")
	}
	linkErr := ensureSkillLink(home, dir, "")
	return errors.Join(linkErr, w.reconcileSkills(ctx, cfg, dir))
}

func (w *taskWorker) reconcileSkills(ctx context.Context, cfg Config, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	stateDir := skillStateDir(w.path, cfg, dir)
	statePath := filepath.Join(stateDir, "manifest.json")
	base, err := readSkillBaseline(statePath)
	if err != nil {
		return err
	}
	remote, err := w.requestSkillManifest(ctx, nil, base)
	if err != nil {
		return err
	}
	if base.Revision > remote.Revision {
		return errors.New("Hub Skill revision is older than the local checkpoint")
	}
	pendingPath := filepath.Join(stateDir, "pending.json")
	pending, err := readPendingSkillApply(pendingPath)
	if err != nil {
		return err
	}
	if pending != nil {
		if pending.Target.Revision > remote.Revision || pending.Target.Revision < base.Revision {
			return errors.New("pending Skill sync belongs to a different Hub revision")
		}
		local, err := scanSkillDirectory(root, base.Files, pending.Target.Files)
		if err != nil {
			return err
		}
		return w.completeSkillApply(ctx, root, stateDir, base, local, *pending)
	}
	local, err := scanSkillDirectory(root, base.Files, remote.Files)
	if err != nil {
		return err
	}
	changes := collectSkillChanges(base.Files, local, remote.Files)
	if len(changes) != 0 {
		upload := protocol.SkillUpload{Space: remote.Space, Revision: remote.Revision, Changes: changes}
		remote, err = w.requestSkillManifest(ctx, &upload, protocol.SkillManifest{})
		if err != nil {
			return err
		}
	}
	if base.Space == remote.Space && base.Revision == remote.Revision {
		return nil
	}
	before := make(map[string]protocol.SkillFile, len(local))
	for name, file := range local {
		before[name] = file.info
	}
	if maps.Equal(before, remote.Files) {
		return checkpointSkills(statePath, remote)
	}
	intent := pendingSkillApply{Before: before, Target: remote}
	if err := writeLocalUpdate(pendingPath, intent); err != nil {
		return err
	}
	return w.completeSkillApply(ctx, root, stateDir, base, local, intent)
}

func (w *taskWorker) completeSkillApply(ctx context.Context, root *os.Root, stateDir string, base protocol.SkillManifest, local map[string]localSkillFile, pending pendingSkillApply) error {
	if err := w.applySkillManifest(ctx, root, stateDir, base.Files, local, pending); err != nil {
		return err
	}
	if err := checkpointSkills(filepath.Join(stateDir, "manifest.json"), pending.Target); err != nil {
		return err
	}
	return os.Remove(filepath.Join(stateDir, "pending.json"))
}

func checkpointSkills(path string, manifest protocol.SkillManifest) error {
	if err := writeLocalUpdate(path, manifest); err != nil {
		return err
	}
	log.Printf("Skill sync applied revision %d (%d files)", manifest.Revision, len(manifest.Files))
	return nil
}

func readPendingSkillApply(path string) (*pendingSkillApply, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var pending pendingSkillApply
	err = json.NewDecoder(io.LimitReader(f, 2*maxSkillManifest+1024)).Decode(&pending)
	if err != nil {
		return nil, err
	}
	if err := validateSkillManifest(pending.Target); err != nil {
		return nil, err
	}
	return &pending, protocol.ValidateSkillFiles(pending.Before)
}

func readSkillBaseline(path string) (protocol.SkillManifest, error) {
	var base protocol.SkillManifest
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return base, err
	}
	defer f.Close()
	base, err = decodeSkillManifest(f)
	if err != nil {
		return base, fmt.Errorf("read local Skill checkpoint: %w", err)
	}
	return base, nil
}

func collectSkillChanges(base map[string]protocol.SkillFile, local map[string]localSkillFile, remote map[string]protocol.SkillFile) []protocol.SkillChange {
	var changes []protocol.SkillChange
	for _, name := range allSkillPaths(local, remote) {
		file := local[name]
		if file.info != base[name] && remote[name] == base[name] {
			changes = append(changes, protocol.SkillChange{Path: name, File: file.info, Data: file.data})
		}
	}
	return changes
}

func allSkillPaths(local map[string]localSkillFile, remote map[string]protocol.SkillFile) []string {
	names := slices.Collect(maps.Keys(local))
	for name := range remote {
		if _, exists := local[name]; !exists {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (w *taskWorker) requestSkillManifest(ctx context.Context, upload *protocol.SkillUpload, known protocol.SkillManifest) (protocol.SkillManifest, error) {
	method := http.MethodGet
	path := protocol.WorkerSkillsPath
	var body []byte
	if upload != nil {
		method = http.MethodPost
		var err error
		body, err = json.Marshal(upload)
		if err != nil {
			return protocol.SkillManifest{}, err
		}
	} else if known.Space != "" {
		query := url.Values{"space": {known.Space}, "revision": {strconv.FormatInt(known.Revision, 10)}}
		path += "?" + query.Encode()
	}
	res, err := w.media.request(ctx, w.identity, "skills", method, path, body)
	if err != nil {
		return protocol.SkillManifest{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified && method == http.MethodGet && known.Space != "" {
		return known, nil
	}
	if res.StatusCode != http.StatusOK {
		return protocol.SkillManifest{}, skillHTTPError(res)
	}
	return decodeSkillManifest(res.Body)
}

func decodeSkillManifest(r io.Reader) (protocol.SkillManifest, error) {
	var manifest protocol.SkillManifest
	err := json.NewDecoder(io.LimitReader(r, maxSkillManifest)).Decode(&manifest)
	if err == nil {
		err = validateSkillManifest(manifest)
	}
	return manifest, err
}

func validateSkillManifest(manifest protocol.SkillManifest) error {
	if manifest.Space != protocol.SharedSkillCatalog || manifest.Revision < 0 || manifest.Files == nil {
		return errors.New("invalid Skill manifest")
	}
	return protocol.ValidateSkillFiles(manifest.Files)
}

func skillHTTPError(res *http.Response) error {
	var body struct{ Error string }
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body)
	if body.Error != "" {
		return fmt.Errorf("Hub Skill sync HTTP %d: %s", res.StatusCode, body.Error)
	}
	return fmt.Errorf("Hub Skill sync HTTP %d", res.StatusCode)
}

func (w *taskWorker) downloadSkill(ctx context.Context, file protocol.SkillFile) ([]byte, error) {
	res, err := w.media.request(ctx, w.identity, "skills", http.MethodGet, protocol.WorkerSkillsPath+"/"+file.Digest, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, skillHTTPError(res)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(file.Size)+1))
	if err == nil && !file.Matches(data) {
		err = errors.New("downloaded Skill file failed verification")
	}
	return data, err
}
