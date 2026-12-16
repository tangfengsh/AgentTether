package hub

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const workerUpdateSchema = `
CREATE TABLE IF NOT EXISTS worker_update_policies (
	device_id TEXT PRIMARY KEY,
	mode TEXT NOT NULL CHECK (mode IN ('auto','manual'))
);
CREATE TABLE IF NOT EXISTS worker_update_checks (
	device_id TEXT PRIMARY KEY REFERENCES devices(id),
	arch TEXT NOT NULL,
	capable INTEGER NOT NULL,
	checked_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS worker_updates (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL REFERENCES devices(id),
	version TEXT NOT NULL,
	digest TEXT NOT NULL,
	state TEXT NOT NULL,
	automatic INTEGER NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	install_by INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS one_active_worker_update ON worker_updates(device_id)
	WHERE state IN ('queued','downloading','waiting','installing');
CREATE INDEX IF NOT EXISTS worker_updates_by_device ON worker_updates(device_id);
UPDATE worker_updates SET state='canceled',detail='已切换到手动更新'
	WHERE automatic=1 AND state IN ('queued','downloading','waiting')
	AND (SELECT mode FROM worker_update_policies WHERE device_id='')='manual';
`

type workerReleases struct {
	root *os.Root
	key  ed25519.PublicKey
}

// SetWorkerReleases enables distribution of artifacts signed outside the Hub.
func (s *Server) SetWorkerReleases(directory, publicKey string) error {
	if publicKey == "" {
		return nil
	}
	key, err := protocol.ParseWorkerReleaseKey(publicKey)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	s.workerReleases = workerReleases{root: root, key: key}
	return nil
}

func (r workerReleases) latest(platform, arch string) *protocol.WorkerRelease {
	if r.root == nil || !protocol.ValidWorkerArch(arch) || (platform != "windows" && platform != "darwin") {
		return nil
	}
	release := protocol.WorkerRelease{Platform: platform, Arch: arch}
	file, err := r.root.Open(release.ManifestName())
	if err != nil {
		return nil
	}
	defer file.Close()
	if err := json.NewDecoder(io.LimitReader(file, 4096)).Decode(&release); err != nil ||
		release.Platform != platform || release.Arch != arch || release.Verify(r.key) != nil {
		return nil
	}
	info, err := r.root.Stat(release.BinaryName())
	if err != nil || !info.Mode().IsRegular() || info.Size() != release.Size {
		return nil
	}
	return &release
}

type updateReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type updateDevice struct {
	Platform, Version, Arch, Mode string
	Capable                       bool
	CheckedAt                     int64
}

func updateDefault(ctx context.Context, db updateReader) (mode string, err error) {
	err = db.QueryRowContext(ctx, "SELECT COALESCE((SELECT mode FROM worker_update_policies WHERE device_id=''),'auto')").Scan(&mode)
	return
}

func readUpdateDevice(ctx context.Context, db updateReader, id string) (device updateDevice, err error) {
	err = db.QueryRowContext(ctx, `SELECT d.platform,COALESCE(v.version,''),COALESCE(c.arch,''),COALESCE(c.capable,0),COALESCE(c.checked_at,0),
		COALESCE(g.mode,'auto')
		FROM devices d LEFT JOIN device_worker_versions v ON v.device_id=d.id
		LEFT JOIN worker_update_checks c ON c.device_id=d.id
		LEFT JOIN worker_update_policies g ON g.device_id=''
		WHERE d.id=? AND d.revoked=0`, id).
		Scan(&device.Platform, &device.Version, &device.Arch, &device.Capable, &device.CheckedAt, &device.Mode)
	return
}

const updateJobFields = "id,version,digest,state,automatic,detail,install_by"
const pendingUpdates = "'queued','downloading','waiting','installing'"

func readUpdateJob(row *sql.Row) (*protocol.WorkerUpdateJob, error) {
	var job protocol.WorkerUpdateJob
	err := row.Scan(&job.ID, &job.Version, &job.Digest, &job.State, &job.Automatic, &job.Detail, &job.InstallBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func activeUpdate(ctx context.Context, db updateReader, device string) (*protocol.WorkerUpdateJob, error) {
	return readUpdateJob(db.QueryRowContext(ctx, "SELECT "+updateJobFields+" FROM worker_updates WHERE device_id=? AND state IN ("+pendingUpdates+")", device))
}

func queueWorkerUpdate(ctx context.Context, tx *sql.Tx, device string, release *protocol.WorkerRelease, automatic bool) (*protocol.WorkerUpdateJob, error) {
	job := &protocol.WorkerUpdateJob{ID: "u-" + protocol.Token(), Version: release.Version, Digest: release.Digest, State: "queued", Automatic: automatic}
	_, err := tx.ExecContext(ctx, "INSERT INTO worker_updates(id,device_id,version,digest,state,automatic) VALUES(?,?,?,?,?,?)",
		job.ID, device, job.Version, job.Digest, job.State, automatic)
	return job, err
}

func usableUpdate(job *protocol.WorkerUpdateJob, device updateDevice, release *protocol.WorkerRelease) bool {
	return device.Capable && job != nil && release != nil && release.Digest == job.Digest && release.Version == job.Version &&
		(!job.Automatic || device.Mode == "auto")
}

func readWorkerUpdateRequest(w http.ResponseWriter, r *http.Request, digest string, value any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	hash := sha256.Sum256(body)
	if err != nil || protocol.Encode(hash[:]) != digest || json.Unmarshal(body, value) != nil {
		fail(w, http.StatusBadRequest, "invalid Worker update request")
		return false
	}
	return true
}

func (s *Server) checkWorkerUpdate(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.signedWorker(w, r, "worker-updates")
	if !ok {
		return
	}
	var check protocol.WorkerUpdateCheck
	if !readWorkerUpdateRequest(w, r, digest, &check) {
		return
	}
	if !protocol.ValidWorkerArch(check.Arch) || !protocol.ValidReleaseVersion(check.Version) {
		fail(w, http.StatusBadRequest, "invalid Worker version or architecture")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	d, err := readUpdateDevice(ctx, tx, device)
	if err != nil {
		updateError(w, err)
		return
	}
	now := time.Now().UnixMilli()
	release := s.workerReleases.latest(d.Platform, check.Arch)
	if release != nil && !protocol.WorkerVersionNewer(release.Version, check.Version) {
		release = nil
	}
	plan := protocol.WorkerUpdatePlan{Mode: d.Mode, CheckedAt: now, Release: release}
	if check.Inspect {
		write(w, http.StatusOK, plan)
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO worker_update_checks(device_id,arch,capable,checked_at) VALUES(?,?,?,?)
		ON CONFLICT(device_id) DO UPDATE SET arch=excluded.arch,capable=excluded.capable,checked_at=excluded.checked_at`,
		device, check.Arch, check.Capable, now); err != nil {
		internalError(w, err)
		return
	}
	d.Capable = check.Capable
	job, err := activeUpdate(ctx, tx, device)
	if err != nil {
		internalError(w, err)
		return
	}
	if job != nil {
		state, detail := "", ""
		switch {
		case job.State == "installing" && now > job.InstallBy+int64(2*time.Minute/time.Millisecond):
			state, detail = "failed", "安装回执已超时"
		case job.State != "installing" && !usableUpdate(job, d, release):
			state, detail = "canceled", "策略或发布版本已变更"
		}
		if state != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE worker_updates SET state=?,detail=? WHERE id=?", state, detail, job.ID); err != nil {
				internalError(w, err)
				return
			}
			job = nil
		}
	}
	if job == nil && d.Mode == "auto" && release != nil && d.Capable && check.Version == d.Version {
		var previouslyFailed bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM worker_updates WHERE device_id=? AND digest=? AND state IN ('failed','rolled_back'))`,
			device, release.Digest).Scan(&previouslyFailed)
		if err == nil && !previouslyFailed {
			job, err = queueWorkerUpdate(ctx, tx, device, release, true)
		}
		if err != nil {
			internalError(w, err)
			return
		}
	}
	if job != nil && usableUpdate(job, d, release) && (job.State != "installing" || now < job.InstallBy) {
		plan.Job = job
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, plan)
}

func (s *Server) workerUpdatePackage(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.signedWorker(w, r, "worker-updates")
	if !ok {
		return
	}
	ctx := r.Context()
	d, err := readUpdateDevice(ctx, s.db, device)
	if err != nil {
		updateError(w, err)
		return
	}
	job, err := activeUpdate(ctx, s.db, device)
	if err != nil {
		internalError(w, err)
		return
	}
	release := s.workerReleases.latest(d.Platform, d.Arch)
	if !usableUpdate(job, d, release) || job.ID != r.PathValue("id") {
		fail(w, http.StatusNotFound, "找不到授权的更新包")
		return
	}
	file, err := s.workerReleases.root.Open(release.BinaryName())
	if err != nil {
		updateError(w, err)
		return
	}
	defer file.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("ETag", `"`+release.Digest+`"`)
	http.ServeContent(w, r, release.BinaryName(), time.Time{}, file)
}

func (s *Server) reportWorkerUpdate(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.signedWorker(w, r, "worker-updates")
	if !ok {
		return
	}
	var report protocol.WorkerUpdateReport
	if !readWorkerUpdateRequest(w, r, digest, &report) {
		return
	}
	if !protocol.ValidID(report.ID) || len(report.Detail) > 240 {
		fail(w, http.StatusBadRequest, "invalid Worker update report")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	d, err := readUpdateDevice(ctx, tx, device)
	if err != nil {
		updateError(w, err)
		return
	}
	job, err := readUpdateJob(tx.QueryRowContext(ctx, "SELECT "+updateJobFields+" FROM worker_updates WHERE device_id=? AND id=?", device, report.ID))
	if err != nil {
		internalError(w, err)
		return
	}
	if job == nil {
		fail(w, http.StatusNotFound, "找不到更新任务")
		return
	}
	now := time.Now().UnixMilli()
	open := job.State == "queued" || job.State == "downloading" || job.State == "waiting"
	nextBy := job.InstallBy
	allowed := false
	switch report.State {
	case "downloading", "waiting":
		allowed = open && usableUpdate(job, d, s.workerReleases.latest(d.Platform, d.Arch))
	case "installing":
		release := s.workerReleases.latest(d.Platform, d.Arch)
		allowed = usableUpdate(job, d, release) && (open || (job.State == "installing" && now < job.InstallBy)) &&
			protocol.WorkerVersionNewer(job.Version, d.Version)
		if allowed && open {
			nextBy = now + int64(2*time.Minute/time.Millisecond)
		}
	case "succeeded":
		allowed = (job.State == "installing" || job.State == "succeeded" || (job.State == "failed" && job.InstallBy > 0)) &&
			d.Version == job.Version
	case "rolled_back":
		allowed = job.State == "installing" || job.State == "rolled_back" || (job.State == "failed" && job.InstallBy > 0)
	case "failed":
		allowed = open || job.State == "installing" || job.State == "failed"
	}
	if !allowed {
		fail(w, http.StatusConflict, "更新任务已变化或当前策略不允许安装")
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE worker_updates SET state=?,detail=?,install_by=? WHERE id=?", report.State, report.Detail, nextBy, job.ID); err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	job.State, job.Detail, job.InstallBy = report.State, report.Detail, nextBy
	write(w, http.StatusOK, job)
}

func updateError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusNotFound, "找不到设备或更新包")
		return
	}
	internalError(w, err)
}

// Use the standby Web ingress, which the primary updater already reaches.
// Only the three update operations can cross this boundary. The pair MAC
// binds the original Worker proof, verified again after stripping the prefix.
const updateRelayPrefix = "/v1/hub-pair/update-relay"

func updateRelayProof(key string, r *http.Request) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("AgentTether update relay v1\n" + r.Header.Get("X-AgentTether-Signature")))
	return protocol.Encode(mac.Sum(nil))
}

func (s *Server) updateRelayRoutes(mux *http.ServeMux, options ClusterOptions) {
	if options.Node != protocol.OfficeHub || options.Key == "" {
		return
	}
	inner := http.NewServeMux()
	inner.HandleFunc("POST /v1/workers/updates/check", s.checkWorkerUpdate)
	inner.HandleFunc("POST /v1/workers/updates/report", s.reportWorkerUpdate)
	inner.HandleFunc("GET /v1/workers/updates/{id}/package", s.workerUpdatePackage)
	target := http.StripPrefix(updateRelayPrefix, inner)
	relay := func(w http.ResponseWriter, r *http.Request) {
		if !hmac.Equal([]byte(r.Header.Get("X-AgentTether-Update-Relay")), []byte(updateRelayProof(options.Key, r))) {
			http.NotFound(w, r)
			return
		}
		target.ServeHTTP(w, r)
	}
	mux.HandleFunc("POST "+updateRelayPrefix+"/", relay)
	mux.HandleFunc("GET "+updateRelayPrefix+"/", relay)
}

// Advertise only verified local copies. The authority checks the device,
// policy and active job before returning a matching strong ETag.
func (s *Server) cachedWorkerPackages() map[string]*os.File {
	files := make(map[string]*os.File)
	for _, platform := range []string{"windows", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			rel := s.workerReleases.latest(platform, arch)
			if rel == nil {
				continue
			}
			f, err := s.workerReleases.root.Open(rel.BinaryName())
			if err != nil {
				continue
			}
			h := sha256.New()
			n, err := io.Copy(h, io.LimitReader(f, rel.Size+1))
			if err != nil || n != rel.Size || hex.EncodeToString(h.Sum(nil)) != rel.Digest {
				f.Close()
				continue
			}
			files[`"`+rel.Digest+`"`] = f
		}
	}
	return files
}

// Keep one update policy and job ledger when Workers stay on the primary.
// Relay only authenticated update routes. The office verifies the original
// method, URI, device signature and body digest again before acting.
func (s *Server) workerUpdateRoute(local http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := s.cluster
		if c == nil || c.options.Node != protocol.HomeHub {
			local(w, r)
			return
		}
		if c.options.OfficeWeb == "" || c.options.Key == "" || r.Header.Get("X-AgentTether-Update-Relay") != "" {
			fail(w, 503, "Worker update authority unavailable")
			return
		}
		_, digest, ok := s.signedWorker(w, r, "worker-updates")
		if !ok {
			return
		}
		var body io.Reader
		if r.Method == http.MethodPost {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
			sum := sha256.Sum256(raw)
			if err != nil || protocol.Encode(sum[:]) != digest {
				fail(w, 400, "invalid update body")
				return
			}
			body = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, c.options.OfficeWeb+updateRelayPrefix+r.URL.RequestURI(), body)
		if err != nil {
			internalError(w, err)
			return
		}
		for _, key := range []string{"X-AgentTether-Device", "X-AgentTether-Time", "X-AgentTether-SHA256", "X-AgentTether-Signature", "Content-Type"} {
			req.Header.Set(key, r.Header.Get(key))
		}
		req.Header.Set("X-AgentTether-Update-Relay", updateRelayProof(c.options.Key, req))
		var cached map[string]*os.File
		if r.Method == http.MethodGet {
			cached = s.cachedWorkerPackages()
			var tags []string
			for tag, f := range cached {
				defer f.Close()
				tags = append(tags, tag)
			}
			if len(tags) > 0 {
				req.Header.Set("If-None-Match", strings.Join(tags, ", "))
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		}
		res, err := c.client.Do(req)
		if err != nil {
			fail(w, 503, "Worker update authority unavailable")
			return
		}
		defer res.Body.Close()
		w.Header().Set("Cache-Control", "private, no-store")
		if res.StatusCode == http.StatusNotModified {
			f := cached[res.Header.Get("ETag")]
			if f == nil {
				fail(w, 502, "unexpected Worker package validator")
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "worker.bin", time.Time{}, f)
			return
		}
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		if _, err := io.Copy(w, res.Body); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}
