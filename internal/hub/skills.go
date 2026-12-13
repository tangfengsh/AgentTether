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
	_, _, ok := s.skillWorker(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if !s.prepareSharedSkillCatalog(w, ctx) {
		return
	}
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	manifest, err := readSkillManifest(ctx, tx)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	query := r.URL.Query()
	if query.Get("space") == manifest.Space && query.Get("revision") == strconv.FormatInt(manifest.Revision, 10) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	write(w, http.StatusOK, manifest)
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
	var data []byte
	err := s.reader().QueryRowContext(r.Context(), `SELECT content FROM skill_sync_contents WHERE space=? AND digest=?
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
	if !ok || !s.takeAttachmentSlot(w) {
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
	if manifest.Revision != upload.Revision {
		fail(w, http.StatusConflict, "Skill revision advanced")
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
	manifest.Revision++
	err = saveSkillManifest(ctx, tx, manifest, device)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, manifest)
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
	if upload.Revision < 0 || len(upload.Changes) == 0 || len(upload.Changes) > 2*protocol.MaxSkillFiles {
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
