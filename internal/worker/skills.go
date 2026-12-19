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

	"agenttether/internal/protocol"
)

const maxSkillManifest = 3 << 20

func ConfigureSkillDirectory(config, dir string) error {
	cfg, err := Load(config)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root, _, err := reviewSkillPath(config, home, dir)
	if err != nil {
		return err
	}
	// A CLI suggestion must go through the same review as an app path.
	cfg.SuggestedSkillDirectory = root
	if err := Save(config, cfg); err != nil {
		return err
	}
	fmt.Printf("Proposed Skill directory: %s\nCompare and confirm in Settings > Skill Center > Workers.\n", root)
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
	// Never apply an earlier checkout's ownership ledger to a newly
	// confirmed folder, even when switching back to a previously used path.
	if cfg.SkillGeneration != "" {
		root += "\x00" + cfg.SkillGeneration
	}
	key := protocol.SkillDigest([]byte(replyOwner(cfg) + "\x00" + root + "\x00" + protocol.SharedSkillCatalog))
	parent := filepath.Dir(config)
	if resolved, err := filepath.EvalSymlinks(parent); err == nil {
		parent = resolved
	}
	return filepath.Join(parent, "skill-sync", key)
}

func (w *taskWorker) syncSkillDirectory(ctx context.Context, cfg Config, home string) error {
	if cfg.SkillDirectory == "" {
		return nil
	}
	dir, err := skillDirectory(w.path, cfg.SkillDirectory, home)
	if err != nil {
		return err
	}
	if !sameSkillPath(cfg.SkillDirectory, dir) {
		return errors.New("Skill directory now resolves to a different path; configure the actual directory again")
	}
	_, err = w.syncAssignedSkills(ctx, cfg, home, dir)
	return err
}

func (w *taskWorker) reconcileSkills(ctx context.Context, cfg Config, dir string) error {
	_, err := w.syncAssignedSkills(ctx, cfg, "", dir)
	return err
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
	} else {
		query := url.Values{"center": {"1"}}
		if known.Managed && known.Space != "" {
			query.Set("space", known.Space)
			query.Set("revision", strconv.FormatInt(known.Revision, 10))
		}
		path += "?" + query.Encode()
	}
	res, err := w.media.request(ctx, w.identity, "skills", method, path, body)
	if err != nil {
		return protocol.SkillManifest{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified && method == http.MethodGet && known.Managed && known.Space != "" {
		return known, nil
	}
	if res.StatusCode != http.StatusOK {
		if upload != nil && upload.ConfirmID != "" && (res.StatusCode == 400 || res.StatusCode == 409 || res.StatusCode == 413 || res.StatusCode == 422) {
			return protocol.SkillManifest{}, &skillReviewRejected{skillHTTPError(res)}
		}
		return protocol.SkillManifest{}, skillHTTPError(res)
	}
	m, err := decodeSkillManifest(res.Body)
	if err == nil && !m.Managed {
		err = errors.New("请先升级 Hub 技能中心")
	}
	return m, err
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
	if err := protocol.ValidateSkillFiles(manifest.Files); err != nil {
		return err
	}
	if manifest.Managed {
		return validateAssignmentManifest(manifest)
	}
	return nil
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
