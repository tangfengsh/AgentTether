package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"agenttether/internal/protocol"
)

const workerUpdateAPI = "/v1/workers/updates"
const supervisedEnv = "AGENTTETHER_SUPERVISED_WORKER"
const trialEnv = "AGENTTETHER_WORKER_UPDATE_TRIAL"
const healthEnv = "AGENTTETHER_WORKER_HEALTH_TOKEN"

var errInstallWorkerUpdate = errors.New("hand off to the Worker service installer")

type updateHandoff struct {
	ID        string                 `json:"id"`
	Release   protocol.WorkerRelease `json:"release"`
	InstallBy int64                  `json:"installBy"`
}

type workerUpdater struct {
	path     string
	identity Config
	media    attachmentTransport
	key      ed25519.PublicKey
	ready    atomic.Pointer[updateHandoff]
	wake     chan struct{}
	trial    string
	health   string
	healthy  bool // owned by the connection loop
}

type workerUpdateHTTPError int

func (e workerUpdateHTTPError) Error() string { return fmt.Sprintf("update API returned HTTP %d", e) }

func updateDirectory(path string) string { return filepath.Join(filepath.Dir(path), "worker-updates") }
func (u *workerUpdater) journal() string {
	return filepath.Join(updateDirectory(u.path), "pending.json")
}
func (u *workerUpdater) outcome() string {
	return filepath.Join(updateDirectory(u.path), "outcome.json")
}
func (u *workerUpdater) stage(id string) string {
	return filepath.Join(updateDirectory(u.path), id)
}

func writeLocalUpdate(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	next, err := os.CreateTemp(filepath.Dir(path), ".update-*")
	if err != nil {
		return err
	}
	defer os.Remove(next.Name())
	defer next.Close()
	if err := json.NewEncoder(next).Encode(value); err != nil {
		return err
	}
	if err := next.Sync(); err != nil {
		return err
	}
	if err := next.Close(); err != nil {
		return err
	}
	return os.Rename(next.Name(), path)
}

func readLocalUpdate(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewDecoder(io.LimitReader(f, 4096)).Decode(value)
}

func postWorkerUpdate[T any](ctx context.Context, u *workerUpdater, action string, payload any) (T, error) {
	var value T
	body, err := json.Marshal(payload)
	if err != nil {
		return value, err
	}
	res, err := u.media.request(ctx, u.identity, "worker-updates", http.MethodPost, workerUpdateAPI+action, body)
	if err != nil {
		return value, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return value, workerUpdateHTTPError(res.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&value)
	return value, err
}

func (u *workerUpdater) report(ctx context.Context, id, state, detail string) (protocol.WorkerUpdateJob, error) {
	return postWorkerUpdate[protocol.WorkerUpdateJob](ctx, u, "/report", protocol.WorkerUpdateReport{ID: id, State: state, Detail: detail})
}

// CheckWorkerUpdate reads the Hub's policy using the existing device identity.
func CheckWorkerUpdate(ctx context.Context, path string) (protocol.WorkerUpdatePlan, error) {
	cfg, err := Load(path)
	if err != nil {
		return protocol.WorkerUpdatePlan{}, err
	}
	key, err := loadKey(cfg.DeviceID)
	if err != nil {
		return protocol.WorkerUpdatePlan{}, err
	}
	router, client, err := newWorkerRouter(cfg.Hub, cfg.HubCertificate)
	if err != nil {
		return protocol.WorkerUpdatePlan{}, err
	}
	defer router.CloseIdleConnections()
	publisher, _ := protocol.ParseWorkerReleaseKey(protocol.WorkerReleaseKey)
	u := &workerUpdater{identity: cfg, media: attachmentTransport{client: client, key: key}, key: publisher}
	for _, address := range workerAddresses(cfg.Hub, readWorkerEndpoints(path, cfg)) {
		if err = router.use(address); err != nil {
			continue
		}
		var plan protocol.WorkerUpdatePlan
		plan, err = u.check(ctx, true)
		if err == nil {
			if plan.Release != nil {
				err = u.verifyRelease(*plan.Release)
			}
			return plan, err
		}
		if errors.Is(err, workerUpdateHTTPError(http.StatusUnauthorized)) || ctx.Err() != nil {
			break
		}
	}
	return protocol.WorkerUpdatePlan{}, err
}

func (u *workerUpdater) check(ctx context.Context, inspect bool) (protocol.WorkerUpdatePlan, error) {
	return postWorkerUpdate[protocol.WorkerUpdatePlan](ctx, u, "/check", protocol.WorkerUpdateCheck{
		Version: protocol.ReleaseVersion, Arch: runtime.GOARCH, Capable: len(u.key) != 0, Inspect: inspect,
	})
}

func (u *workerUpdater) verifyRelease(release protocol.WorkerRelease) error {
	if release.Platform != runtime.GOOS || release.Arch != runtime.GOARCH || !protocol.WorkerVersionNewer(release.Version, protocol.ReleaseVersion) {
		return errors.New("Worker release does not match this computer or version")
	}
	return release.Verify(u.key)
}

func (u *workerUpdater) wakeCheck() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (u *workerUpdater) run(ctx context.Context) {
	// Start on the first authenticated Worker connection.
	select {
	case <-ctx.Done():
		return
	case <-u.wake:
	}
	ticker := time.NewTicker(12 * time.Second)
	defer ticker.Stop()
	for {
		if err := u.refresh(ctx); err != nil && ctx.Err() == nil {
			log.Print("Worker update check: ", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-u.wake:
		case <-ticker.C:
		}
	}
}

func (u *workerUpdater) refresh(ctx context.Context) error {
	if _, err := os.Stat(u.journal()); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var outcome protocol.WorkerUpdateReport
	if err := readLocalUpdate(u.outcome(), &outcome); err == nil {
		_, err := u.report(ctx, outcome.ID, outcome.State, outcome.Detail)
		if err != nil && !errors.Is(err, workerUpdateHTTPError(http.StatusNotFound)) {
			return err
		}
		if protocol.ValidID(outcome.ID) {
			_ = os.RemoveAll(u.stage(outcome.ID))
		}
		if err := os.Remove(u.outcome()); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	plan, err := u.check(ctx, false)
	if err != nil {
		return err
	}
	previous := u.ready.Load()
	if plan.Job == nil || plan.Release == nil || (previous != nil && previous.ID != plan.Job.ID) {
		u.ready.Store(nil)
	}
	if plan.Job == nil || plan.Release == nil {
		return nil
	}
	job, release := plan.Job, *plan.Release
	if !protocol.ValidID(job.ID) || release.Digest != job.Digest || release.Version != job.Version {
		return errors.New("invalid Worker update assignment")
	}
	if err := u.verifyRelease(release); err != nil {
		_, _ = u.report(ctx, job.ID, "failed", "升级包签名或目标平台校验失败")
		return err
	}
	if previous != nil && previous.ID == job.ID {
		return nil
	}
	staged := filepath.Join(u.stage(job.ID), "worker.next")
	if !matchesRelease(staged, release) {
		if _, err := u.report(ctx, job.ID, "downloading", ""); err != nil {
			return err
		}
		if err := u.download(ctx, job.ID, release, staged); err != nil {
			if errors.Is(err, errInvalidWorkerBinary) {
				_, _ = u.report(ctx, job.ID, "failed", "升级包完整性校验失败")
			}
			return err
		}
	}
	if job.State != "installing" {
		if _, err := u.report(ctx, job.ID, "waiting", ""); err != nil {
			return err
		}
	}
	u.ready.Store(&updateHandoff{ID: job.ID, Release: release})
	return nil
}

var errInvalidWorkerBinary = errors.New("Worker package does not match signed digest")

func verifyWorkerBinary(input io.Reader, out io.Writer, release protocol.WorkerRelease) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(input, release.Size+1))
	if err != nil {
		return err
	}
	if n != release.Size || hex.EncodeToString(hash.Sum(nil)) != release.Digest {
		return errInvalidWorkerBinary
	}
	return nil
}

func matchesRelease(path string, release protocol.WorkerRelease) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	return verifyWorkerBinary(file, io.Discard, release) == nil
}

func (u *workerUpdater) download(ctx context.Context, id string, release protocol.WorkerRelease, path string) error {
	transport := u.media
	client := *transport.client
	client.Timeout = 2 * time.Minute
	transport.client = &client
	response, err := transport.request(ctx, u.identity, "worker-updates", http.MethodGet, workerUpdateAPI+"/"+id+"/package", nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return workerUpdateHTTPError(response.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return err
	}
	defer file.Close()
	defer os.Remove(file.Name())
	if err := verifyWorkerBinary(response.Body, file, release); err != nil {
		return err
	}
	if err := file.Chmod(0700); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (u *workerUpdater) trialPending() bool {
	if u.trial == "" {
		return false
	}
	_, err := os.Stat(u.journal())
	return !errors.Is(err, os.ErrNotExist)
}

func (u *workerUpdater) confirmTrial() error {
	if u.healthy || !u.trialPending() {
		return nil
	}
	var pending updateHandoff
	if err := readLocalUpdate(u.journal(), &pending); err != nil {
		return err
	}
	if u.trial != pending.ID || protocol.ReleaseVersion != pending.Release.Version || pending.Release.Verify(u.key) != nil {
		return errors.New("updated Worker does not match the staged release")
	}
	if err := writeLocalUpdate(filepath.Join(u.stage(u.trial), "healthy.json"), u.health); err != nil {
		return err
	}
	u.healthy = true
	return nil
}

func (w *taskWorker) finishWorkerUpdate(ctx context.Context, candidate *updateHandoff, more bool) error {
	u := w.updater
	if candidate == nil || candidate != u.ready.Load() || more || w.active != nil ||
		w.replying.Load() || w.actingOnSession.Load() || w.deletingSession.Load() || w.decidingDesktop.Load() ||
		w.readingSessionDiff.Load() || w.tools.busy() || w.localCodex.Load().RunningTurns() {
		return nil
	}
	textReply := false
	w.activeTextReplies.Range(func(_, _ any) bool { textReply = true; return false })
	if textReply {
		return nil
	}
	var inbox bool
	if err := w.outbox.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reply_inbox WHERE owner=? AND state IN ('staged','ready','started'))",
		replyOwner(w.identity)).Scan(&inbox); err != nil || inbox {
		return err
	}
	job, err := u.report(ctx, candidate.ID, "installing", "")
	if err != nil {
		u.ready.CompareAndSwap(candidate, nil)
		if !errors.Is(err, workerUpdateHTTPError(http.StatusConflict)) {
			log.Print("Worker update authorization: ", err)
		}
		return nil
	}
	if job.ID != candidate.ID || job.InstallBy <= time.Now().UnixMilli() {
		return errors.New("invalid Worker install authorization")
	}
	next := *candidate
	next.InstallBy = job.InstallBy
	if err := writeLocalUpdate(u.journal(), next); err != nil {
		u.ready.CompareAndSwap(candidate, nil)
		_, _ = u.report(ctx, candidate.ID, "failed", "无法写入本机升级状态")
		return err
	}
	return errInstallWorkerUpdate
}
