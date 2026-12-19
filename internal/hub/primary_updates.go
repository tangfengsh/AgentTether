package hub

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"agenttether/internal/protocol"
)

type primaryUpdates struct {
	root *os.Root
	key  ed25519.PublicKey
	mu   sync.Mutex
}

type primaryUpdateStatus struct {
	Ready      bool                       `json:"ready"`
	CanUpgrade bool                       `json:"canUpgrade"`
	Version    string                     `json:"version"`
	CheckedAt  int64                      `json:"checkedAt"`
	Release    *protocol.PrimaryRelease   `json:"release,omitempty"`
	Job        *protocol.PrimaryUpdateJob `json:"job,omitempty"`
}

const primaryUpdaterOnline = 90 * time.Second

var primaryUpdateSteps = []string{
	"queued", "downloading", "verifying", "preparing", "check_location", "check_task",
	"check_storage", "rebuild_hub", "rebuild_web", "rebuild_windows", "rebuild_mac", "check_volume",
	"pin_directory", "check_identity", "prepare_boot", "check_tree", "check_binary", "stage_assets", "check_downloads",
	"check_running", "stop_service", "backup_database", "replace_files", "start_service", "check_startup",
	"finalizing", "cleanup", "preflight_failed", "rollback",
}

// The installer must not send exception messages, paths, command lines or
// environment values to the other Hub. Accept only bounded diagnostic codes.
func validPrimaryProgress(check protocol.PrimaryUpdateCheck) bool {
	rank := slices.Index(primaryUpdateSteps, check.Step)
	failedRank := slices.Index(primaryUpdateSteps, check.FailedStep)
	if check.Step != "" && (check.State != "installing" || rank < slices.Index(primaryUpdateSteps, "preparing")) {
		return false
	}
	if check.FailedStep == "" {
		return check.ScriptLine == 0 && check.Failure == "" && check.Step != "preflight_failed"
	}
	if check.Step != "rollback" && check.Step != "preflight_failed" || failedRank < slices.Index(primaryUpdateSteps, "preparing") ||
		failedRank >= rank || failedRank >= slices.Index(primaryUpdateSteps, "preflight_failed") ||
		check.Step == "preflight_failed" && failedRank >= slices.Index(primaryUpdateSteps, "stop_service") {
		return false
	}
	if check.ScriptLine < 0 || check.ScriptLine > 20000 {
		return false
	}
	switch check.Failure {
	case "", "timeout", "access", "missing", "io", "integrity", "configuration", "system":
		return true
	}
	return false
}

func advancePrimaryUpdate(job *protocol.PrimaryUpdateJob, step, failedStep string, now int64) bool {
	rank := slices.Index(primaryUpdateSteps, step)
	if job.Progress == nil {
		job.Progress = &protocol.PrimaryUpdateProgress{Step: step, StartedAt: now, FailedStep: failedStep}
		return true
	}
	prior := slices.Index(primaryUpdateSteps, job.Progress.Step)
	if rank <= prior {
		return false
	}
	job.Progress.Step, job.Progress.StartedAt = step, now
	if failedStep != "" {
		job.Progress.FailedStep = failedStep
	}
	return true
}

func (s *Server) ConfigurePrimaryUpdates(dir, publisher string) error {
	if dir == "" {
		return nil
	}
	if s.cluster == nil || s.cluster.options.Node != protocol.OfficeHub {
		return errors.New("primary Hub releases require a paired standby Hub")
	}
	key, err := protocol.ParseWorkerReleaseKey(publisher)
	if err != nil {
		return errors.New("invalid primary Hub release public key")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS primary_updates (
		id INTEGER PRIMARY KEY CHECK(id=1), version TEXT NOT NULL DEFAULT '',
		checked_at INTEGER NOT NULL DEFAULT 0, job TEXT NOT NULL DEFAULT 'null'
	);
	INSERT OR IGNORE INTO primary_updates(id) VALUES(1);`); err != nil {
		root.Close()
		return err
	}
	s.primaryUpdates.root, s.primaryUpdates.key = root, key
	return nil
}

func (s *Server) primaryUpdateRoutes(mux *http.ServeMux, admin bool) {
	if admin && s.cluster != nil && s.cluster.options.Node == protocol.OfficeHub {
		mux.HandleFunc("GET /v1/app/hub-pair/primary-update", s.webAdmin(s.managePrimaryUpdate))
		mux.HandleFunc("POST /v1/app/hub-pair/primary-update", s.webAdmin(s.managePrimaryUpdate))
	}
	if s.primaryUpdates.root != nil {
		mux.HandleFunc("POST "+protocol.PrimaryUpdateRoute, s.primaryUpdatePeer(s.checkPrimaryUpdate))
		mux.HandleFunc("GET "+protocol.PrimaryUpdateRoute+"/{job}/package", s.primaryUpdatePeer(s.primaryUpdatePackage))
	}
}

func (s *Server) primaryUpdatePeer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		key, _ := protocol.Decode(s.cluster.options.Key)
		if r.Header.Get("Origin") != "" ||
			subtle.ConstantTimeCompare([]byte(token), []byte(protocol.PrimaryUpdateToken(key))) != 1 {
			fail(w, http.StatusUnauthorized, "invalid primary Hub authorization")
			return
		}
		next(w, r)
	}
}

func (p *primaryUpdates) latest() *protocol.PrimaryRelease {
	file, err := p.root.Open("release.json")
	if err != nil {
		return nil
	}
	defer file.Close()
	var release protocol.PrimaryRelease
	if err := json.NewDecoder(io.LimitReader(file, 4096)).Decode(&release); err != nil || release.Verify(p.key) != nil {
		return nil
	}
	info, err := p.root.Stat(release.PackageName())
	if err != nil || !info.Mode().IsRegular() || info.Size() != release.Size {
		return nil
	}
	return &release
}

func (s *Server) primaryUpdateStatus(r *http.Request) (primaryUpdateStatus, error) {
	var status primaryUpdateStatus
	var job string
	err := s.reader().QueryRowContext(r.Context(), "SELECT version, checked_at, job FROM primary_updates WHERE id=1").
		Scan(&status.Version, &status.CheckedAt, &job)
	if err == nil {
		err = json.Unmarshal([]byte(job), &status.Job)
	}
	if status.Job != nil && status.Job.State == "queued" && status.Job.ExpiresAt <= time.Now().UnixMilli() {
		status.Job.State = "expired"
	}
	return status, err
}

func (s *Server) savePrimaryUpdate(r *http.Request, status primaryUpdateStatus) error {
	job, err := json.Marshal(status.Job)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(r.Context(), "UPDATE primary_updates SET version=?, checked_at=?, job=? WHERE id=1",
		status.Version, status.CheckedAt, string(job))
	return err
}

func (s *Server) managePrimaryUpdate(w http.ResponseWriter, r *http.Request) {
	p := &s.primaryUpdates
	if p.root == nil {
		if r.Method == http.MethodGet {
			write(w, http.StatusOK, primaryUpdateStatus{})
			return
		}
		fail(w, http.StatusConflict, "备用 Hub 未配置主 Hub 发布")
		return
	}
	if r.Method == http.MethodPost {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
	status, err := s.primaryUpdateStatus(r)
	if err != nil {
		internalError(w, err)
		return
	}
	status.Release = p.latest()
	status.Ready = status.CheckedAt >= time.Now().Add(-primaryUpdaterOnline).UnixMilli() && status.Version != ""
	status.CanUpgrade = status.Ready && status.Release != nil && protocol.WorkerVersionNewer(status.Release.Version, status.Version)
	if r.Method == http.MethodGet {
		write(w, http.StatusOK, status)
		return
	}
	var target struct {
		Digest string `json:"sha256"`
	}
	if !readPrimaryUpdate(w, r, &target) {
		return
	}
	if status.Job != nil && status.Job.Pending() {
		fail(w, http.StatusConflict, "主 Hub 已有一项升级在处理")
		return
	}
	now := time.Now()
	if !status.Ready {
		fail(w, http.StatusConflict, "主 Hub 升级组件未就绪")
		return
	}
	if !status.CanUpgrade || status.Release.Digest != target.Digest {
		fail(w, http.StatusConflict, "没有可用的新版主 Hub，请刷新")
		return
	}
	status.Job = &protocol.PrimaryUpdateJob{
		ID: protocol.Token(), Release: *status.Release, State: "queued", ExpiresAt: now.Add(30 * time.Minute).UnixMilli(),
	}
	advancePrimaryUpdate(status.Job, "queued", "", now.UnixMilli())
	if err := s.savePrimaryUpdate(r, status); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusAccepted, status)
}

func readPrimaryUpdate(w http.ResponseWriter, r *http.Request, value any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || json.Unmarshal(data, value) != nil {
		fail(w, http.StatusBadRequest, "invalid primary update request")
		return false
	}
	return true
}

func (s *Server) checkPrimaryUpdate(w http.ResponseWriter, r *http.Request) {
	var check protocol.PrimaryUpdateCheck
	if !readPrimaryUpdate(w, r, &check) {
		return
	}
	if _, valid := protocol.WorkerVersionParts(check.Version); !valid && check.Version != "" {
		fail(w, http.StatusBadRequest, "invalid primary Hub version")
		return
	}
	if !validPrimaryProgress(check) {
		fail(w, http.StatusBadRequest, "invalid primary Hub update step")
		return
	}
	s.primaryUpdates.mu.Lock()
	defer s.primaryUpdates.mu.Unlock()
	status, err := s.primaryUpdateStatus(r)
	if err != nil {
		internalError(w, err)
		return
	}
	job := status.Job
	matches := job != nil && job.Pending() && job.ID == check.JobID
	now := time.Now().UnixMilli()
	if check.Step != "" {
		// The signed installer reports steps even with an older updater. The
		// updater itself remains responsible for confirming the running version.
		if matches && job.State == "installing" && advancePrimaryUpdate(job, check.Step, check.FailedStep, now) {
			job.Progress.ScriptLine, job.Progress.Failure = check.ScriptLine, check.Failure
			status.CheckedAt = now
			if err := s.savePrimaryUpdate(r, status); err != nil {
				internalError(w, err)
				return
			}
		}
		write(w, http.StatusOK, (*protocol.PrimaryUpdateJob)(nil))
		return
	}
	status.Version, status.CheckedAt = check.Version, now
	if matches {
		switch check.State {
		case "installing":
			job.State = check.State
			advancePrimaryUpdate(job, "preparing", "", now)
		case "failed", "rolled_back", "unavailable":
			job.State = check.State
			if job.Progress != nil && job.Progress.FailedStep == "" {
				job.Progress.FailedStep = job.Progress.Step
			}
		case "succeeded":
			if check.Version == job.Release.Version {
				job.State = check.State
			}
		}
	}
	if err := s.savePrimaryUpdate(r, status); err != nil {
		internalError(w, err)
		return
	}
	if job == nil || !job.Pending() {
		write(w, http.StatusOK, (*protocol.PrimaryUpdateJob)(nil))
		return
	}
	write(w, http.StatusOK, job)
}

func (s *Server) primaryUpdatePackage(w http.ResponseWriter, r *http.Request) {
	status, err := s.primaryUpdateStatus(r)
	if err != nil {
		internalError(w, err)
		return
	}
	job := status.Job
	if job == nil || !job.Pending() || job.ID != r.PathValue("job") || job.Release.Verify(s.primaryUpdates.key) != nil {
		http.NotFound(w, r)
		return
	}
	file, err := s.primaryUpdates.root.Open(job.Release.PackageName())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != job.Release.Size {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/zip")
	// The public browser listener has a short default response deadline.
	// A verified package download may need the full updater HTTP timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Minute))
	if r.Header.Get("Range") != "" {
		http.ServeContent(w, r, "AgentTether-Primary-Hub.zip", info.ModTime(), file)
		return
	}
	s.recordPrimaryTransfer(r, job.ID, "downloading")
	transfer := &primaryPackageTransfer{ResponseWriter: w}
	http.ServeContent(transfer, r, "AgentTether-Primary-Hub.zip", info.ModTime(), file)
	if transfer.status == http.StatusOK && transfer.written == info.Size() {
		s.recordPrimaryTransfer(r, job.ID, "verifying")
	}
}

type primaryPackageTransfer struct {
	http.ResponseWriter
	status  int
	written int64
}

func (w *primaryPackageTransfer) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *primaryPackageTransfer) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.written += int64(n)
	return n, err
}

func (s *Server) recordPrimaryTransfer(r *http.Request, id, step string) {
	if !s.primaryUpdates.mu.TryLock() {
		return
	}
	defer s.primaryUpdates.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
	defer cancel()
	r = r.WithContext(ctx)
	status, err := s.primaryUpdateStatus(r)
	job := status.Job
	if err == nil && job != nil && job.State == "queued" && job.ID == id &&
		advancePrimaryUpdate(job, step, "", time.Now().UnixMilli()) {
		_ = s.savePrimaryUpdate(r, status)
	}
}
