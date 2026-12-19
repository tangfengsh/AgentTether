package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"agenttether/internal/protocol"
)

const skillSchema = `
CREATE TABLE IF NOT EXISTS skill_sync_contents (
	space TEXT NOT NULL,
	digest TEXT NOT NULL,
	content BLOB NOT NULL,
	PRIMARY KEY (space,digest)
);
CREATE TABLE IF NOT EXISTS skill_sync_revisions (
	space TEXT NOT NULL,
	revision INTEGER NOT NULL,
	files TEXT NOT NULL,
	device TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (space,revision)
);
CREATE TABLE IF NOT EXISTS skill_center_revisions (
	revision INTEGER PRIMARY KEY,
	policy TEXT NOT NULL
);
`

func (s *Server) skillWorker(w http.ResponseWriter, r *http.Request) (device, digest string, ok bool) {
	if r.Header.Get("Origin") != "" {
		fail(w, http.StatusForbidden, "Skill sync is available to Workers")
		return "", "", false
	}
	device, digest, ok = s.signedWorker(w, r, "skills")
	if !ok {
		return "", "", false
	}
	if c := s.cluster; c != nil && !c.peerSkills.Load() {
		fail(w, http.StatusServiceUnavailable, "Skill sync requires both Hubs to be upgraded")
		return "", "", false
	}
	w.Header().Set("Cache-Control", "no-store")
	return device, digest, true
}

func readSkillManifest(ctx context.Context, tx *sql.Tx) (protocol.SkillManifest, error) {
	manifest := protocol.SkillManifest{Space: protocol.SharedSkillCatalog, Files: map[string]protocol.SkillFile{}}
	var files string
	err := tx.QueryRowContext(ctx, `SELECT revision,files FROM skill_sync_revisions WHERE space=? ORDER BY revision DESC LIMIT 1`, manifest.Space).
		Scan(&manifest.Revision, &files)
	if errors.Is(err, sql.ErrNoRows) {
		return manifest, nil
	}
	if err != nil {
		return manifest, err
	}
	return manifest, json.Unmarshal([]byte(files), &manifest.Files)
}

func (s *Server) workerSkillManifest(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.skillWorker(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	if query.Get("center") != "1" {
		fail(w, http.StatusUpgradeRequired, "请升级 Worker 后使用技能中心")
		return
	}
	// A matching cursor covers content, enrollment and assignment changes.
	// Avoid decoding and projecting every file on every idle Worker poll.
	if rev, err := strconv.ParseInt(query.Get("revision"), 10, 64); err == nil && rev > 0 && query.Get("space") == protocol.SharedSkillCatalog {
		var current bool
		err = s.reader().QueryRowContext(r.Context(), `SELECT EXISTS(
			SELECT 1 FROM skill_center_revisions AS c, json_each(c.policy, '$.enrolled') AS e
			WHERE c.revision=? AND e.key=? AND c.revision=(
				SELECT MAX(revision) FROM skill_sync_revisions WHERE space=?))`,
			rev, device, protocol.SharedSkillCatalog).Scan(&current)
		if err != nil {
			internalError(w, err)
			return
		}
		if current {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	manifest, err := s.assignedSkills(r.Context(), device)
	if err != nil {
		internalError(w, err)
		return
	}
	if !manifest.Managed {
		fail(w, 409, "等待技能中心登记设备")
		return
	}
	write(w, 200, manifest)
}

func (s *Server) assignedSkills(ctx context.Context, device string) (protocol.SkillManifest, error) {
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return protocol.SkillManifest{}, err
	}
	defer tx.Rollback()
	m, err := readSkillManifest(ctx, tx)
	if err != nil {
		return protocol.SkillManifest{}, err
	}
	p, err := skillPolicyAt(ctx, tx, m.Revision)
	if err != nil || p == nil || p.Enrolled[device] == nil {
		return protocol.SkillManifest{}, err
	}
	return projectSkills(ctx, tx, m, p, device)
}

func containsSkillDigest(files map[string]protocol.SkillFile, digest string) bool {
	for _, f := range files {
		if f.Digest == digest {
			return true
		}
	}
	return false
}

func (s *Server) workerSkillContent(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.skillWorker(w, r)
	if !ok {
		return
	}
	digest := r.PathValue("digest")
	if !protocol.ValidDeviceID(digest) {
		http.NotFound(w, r)
		return
	}
	m, err := s.assignedSkills(r.Context(), device)
	if err != nil {
		internalError(w, err)
		return
	}
	allowed := containsSkillDigest(m.Files, digest)
	for _, files := range m.Extra {
		allowed = allowed || containsSkillDigest(files, digest)
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	var data []byte
	err = s.reader().QueryRowContext(r.Context(), `SELECT content FROM skill_sync_contents WHERE space=? AND digest=?
		AND EXISTS(SELECT 1 FROM devices WHERE id=? AND revoked=0)`, protocol.SharedSkillCatalog, digest, device).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

func (s *Server) pushWorkerSkills(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.skillWorker(w, r)
	if !ok || !s.centerReady(w) || !s.takeAttachmentSlot(w) {
		return
	}
	defer func() { <-s.attachmentSlots }()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxSkillBody))
	if err != nil || protocol.SkillDigest(data) != digest {
		fail(w, http.StatusBadRequest, "invalid Skill upload body")
		return
	}
	var upload protocol.SkillUpload
	if json.Unmarshal(data, &upload) != nil || upload.Space != protocol.SharedSkillCatalog || !validSkillUpload(upload) {
		fail(w, http.StatusBadRequest, "invalid Skill changes")
		return
	}
	if c := s.cluster; c != nil && c.options.Node == protocol.OfficeHub {
		c.forwardSkillUpload(w, r, data)
		return
	}
	ctx := r.Context()
	if !s.prepareSharedSkillCatalog(w, ctx) {
		return
	}
	tx, finish, err := s.beginSQLiteWrite(ctx, "skill_sync")
	if err != nil {
		internalError(w, err)
		return
	}
	defer finish()
	var active bool
	err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE id=? AND revoked=0)", device).Scan(&active)
	if err != nil {
		internalError(w, err)
		return
	}
	if !active {
		fail(w, http.StatusUnauthorized, "Worker access was revoked")
		return
	}
	manifest, err := readSkillManifest(ctx, tx)
	if err != nil {
		internalError(w, err)
		return
	}
	if upload.ConfirmID == "" && manifest.Revision != upload.Revision {
		fail(w, http.StatusConflict, "Skill revision advanced")
		return
	}
	p, err := currentSkillPolicy(ctx, tx, manifest)
	if err != nil {
		internalError(w, err)
		return
	}
	before := skillGroups(manifest.Files)
	if upload.ConfirmID != "" {
		if p.Confirmed[device] == upload.ConfirmID {
			// The previous request committed but the Worker lost the reply.
			out, err := projectSkills(ctx, tx, manifest, p, device)
			if err != nil {
				internalError(w, err)
				return
			}
			write(w, 200, out)
			return
		}
		if upload.CheckReceipt || upload.Revision != manifest.Revision {
			fail(w, 409, "技能库已变化或确认未完成，请重新对比")
			return
		}
		if err := s.applySkillReview(device, upload, &manifest, p, before); err != nil {
			fail(w, 409, err.Error())
			return
		}
	} else if upload.ImportID != "" {
		if p == nil || p.Enrolled[device] == nil || !s.allowLocalSkillImport(device, upload) {
			fail(w, 403, "本机导入未授权或内容已变化")
			return
		}
		name := protocol.SkillName(upload.Changes[0].Path)
		for path := range before[name] {
			delete(manifest.Files, path)
		}
	} else if !permitsSkillUpload(p, device, upload.Changes) {
		fail(w, 403, "只能发布已分配且允许双向同步的 Skill，不能删除整个 Skill")
		return
	}
	for _, change := range upload.Changes {
		if change.File.Digest == "" {
			delete(manifest.Files, change.Path)
		} else {
			manifest.Files[change.Path] = change.File
		}
	}
	if err := protocol.ValidateSkillFiles(manifest.Files); err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	for _, change := range upload.Changes {
		if change.File.Digest == "" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO skill_sync_contents(space,digest,content) VALUES(?,?,COALESCE(?,X''))`, manifest.Space, change.File.Digest, change.Data); err != nil {
			internalError(w, err)
			return
		}
	}
	p.record(manifest.Revision+1, before, skillGroups(manifest.Files))
	out, err := projectSkills(ctx, tx, manifest, p, device)
	if err == nil {
		err = commitSkillRevision(ctx, tx, &manifest, p, device)
	}
	if err != nil {
		internalError(w, err)
		return
	}
	out.Revision = manifest.Revision
	write(w, 200, out)
}

func saveSkillManifest(ctx context.Context, tx *sql.Tx, manifest protocol.SkillManifest, device string) error {
	files, err := json.Marshal(manifest.Files)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO skill_sync_revisions(space,revision,files,device,created_at) VALUES(?,?,?,?,?)`,
		manifest.Space, manifest.Revision, string(files), device, time.Now().UnixMilli())
	return err
}

func (c *hubCluster) forwardSkillUpload(w http.ResponseWriter, original *http.Request, data []byte) {
	// The primary revalidates the original Worker signature and assigns the revision.
	request, err := http.NewRequestWithContext(original.Context(), http.MethodPost,
		c.options.HomeWorker+original.URL.RequestURI(), bytes.NewReader(data))
	if err != nil {
		internalError(w, err)
		return
	}
	for _, header := range []string{"X-AgentTether-Device", "X-AgentTether-Time", "X-AgentTether-SHA256", "X-AgentTether-Signature", "Content-Type"} {
		request.Header.Set(header, original.Header.Get(header))
	}
	response, err := c.client.Do(request)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "primary Hub is unavailable; retry Skill upload later")
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func validSkillUpload(upload protocol.SkillUpload) bool {
	if upload.ConfirmID != "" {
		if !protocol.ValidDeviceID(upload.ConfirmID) || upload.ImportID != "" || upload.CheckReceipt && len(upload.Changes) != 0 {
			return false
		}
	} else if len(upload.Changes) == 0 || upload.CheckReceipt {
		return false
	}
	if upload.Revision < 0 || len(upload.Changes) > 2*protocol.MaxSkillFiles {
		return false
	}
	names := make(map[string]bool, len(upload.Changes))
	for _, change := range upload.Changes {
		if !protocol.ValidSkillPath(change.Path) || names[change.Path] {
			return false
		}
		names[change.Path] = true
		if change.File == (protocol.SkillFile{}) && len(change.Data) == 0 {
			continue
		}
		if !change.File.Matches(change.Data) {
			return false
		}
	}
	return true
}
