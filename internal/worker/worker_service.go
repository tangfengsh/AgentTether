package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"agenttether/internal/protocol"
)

func workerBinaryName() string {
	if runtime.GOOS == "windows" {
		return "agenttether-worker.exe"
	}
	return "agenttether-worker"
}

// The scheduled task/LaunchAgent owns a separate executable so the Worker can
// exit cleanly before the supervisor replaces its locked binary on Windows.
func installServiceLauncher(binary string) (string, error) {
	name := "agenttether-worker-service"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	launcher := filepath.Join(filepath.Dir(binary), name)
	return launcher, copyExecutable(binary, launcher)
}

// RunService supervises the installed Worker and completes staged updates.
func RunService(ctx context.Context, path string) error {
	if _, err := Load(path); err != nil {
		return err
	}
	unlock, err := runLock(path + ".service")
	if err != nil {
		return err
	}
	defer unlock()
	key, _ := protocol.ParseWorkerReleaseKey(protocol.WorkerReleaseKey)
	u := workerUpdater{path: path, key: key}
	binary := filepath.Join(filepath.Dir(path), "bin", workerBinaryName())
	for ctx.Err() == nil {
		var pending updateHandoff
		err := readLocalUpdate(u.journal(), &pending)
		var proc *serviceWorker
		switch {
		case err == nil:
			proc, err = u.installWorkerUpdate(ctx, binary, pending, 45*time.Second)
		case errors.Is(err, os.ErrNotExist):
			err = nil
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			break
		}
		if proc == nil {
			proc, err = startServiceWorker(ctx, binary, path, "", "")
			if err != nil {
				return err
			}
		}
		err = <-proc.done
		if ctx.Err() != nil {
			break
		}
		if _, statErr := os.Stat(u.journal()); errors.Is(statErr, os.ErrNotExist) {
			return err
		} else if statErr != nil {
			return statErr
		}
	}
	return nil
}

type serviceWorker struct {
	cmd  *exec.Cmd
	done <-chan error
}

func startServiceWorker(ctx context.Context, binary, config, trial, token string) (*serviceWorker, error) {
	cmd := exec.CommandContext(ctx, binary, "run", "-config", config)
	cmd.Env = append(os.Environ(), supervisedEnv+"=1", trialEnv+"="+trial, healthEnv+"="+token)
	cmd.Stdout, cmd.Stderr = log.Writer(), log.Writer()
	quietWorkerChild(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return &serviceWorker{cmd, done}, nil
}

func (u *workerUpdater) installWorkerUpdate(ctx context.Context, binary string, pending updateHandoff, healthTimeout time.Duration) (*serviceWorker, error) {
	if !protocol.ValidID(pending.ID) {
		return nil, errors.New("invalid local Worker update journal")
	}
	dir := u.stage(pending.ID)
	next, previous := filepath.Join(dir, "worker.next"), filepath.Join(dir, "worker.previous")
	backup, backupErr := os.Stat(previous)
	if backupErr != nil && !errors.Is(backupErr, os.ErrNotExist) {
		return nil, backupErr
	}
	if backup != nil && !backup.Mode().IsRegular() {
		return nil, errors.New("invalid previous Worker binary")
	}
	release := pending.Release
	result := protocol.WorkerUpdateReport{ID: pending.ID, State: "failed", Detail: "升级包或安装授权已失效"}
	var trial *serviceWorker
	if release.Platform == runtime.GOOS && release.Arch == runtime.GOARCH && release.Verify(u.key) == nil &&
		time.Now().UnixMilli() < pending.InstallBy && matchesRelease(next, release) {
		if backup == nil {
			if err := copyExecutable(binary, previous); err != nil {
				return nil, fmt.Errorf("back up the current Worker: %w", err)
			}
		}
		replaceCtx, cancelReplace := context.WithDeadline(ctx, time.UnixMilli(pending.InstallBy))
		err := copyExecutableContext(replaceCtx, next, binary)
		cancelReplace()
		if err != nil {
			log.Print("replace Worker: ", err)
			result.Detail = "无法替换 Worker 程序"
		} else {
			var err error
			trial, err = u.startWorkerTrial(ctx, binary, pending.ID, healthTimeout)
			if err == nil {
				result.State, result.Detail = "succeeded", ""
			} else {
				log.Print("updated Worker did not become ready: ", err)
				result.Detail = "新版未能确认上线"
			}
		}
		// A failed trial is always stopped before restoring the old executable.
		if trial == nil {
			backup, backupErr = os.Stat(previous)
			if backupErr != nil {
				return nil, backupErr
			}
		}
	}
	if trial == nil && backup != nil {
		if runtime.GOOS == "windows" && installedWorkerMatchesBackup(binary, previous, backup.Size()) {
			result.Detail += "，已继续运行上一版 Worker"
		} else {
			if err := copyExecutable(previous, binary); err != nil {
				return nil, fmt.Errorf("restore prior Worker, saved at %s: %w", previous, err)
			}
			result.State, result.Detail = "rolled_back", "已恢复上一版 Worker"
		}
	}
	if err := writeLocalUpdate(u.outcome(), result); err != nil {
		stopWorkerTrial(trial)
		return nil, err
	}
	if err := os.Remove(u.journal()); err != nil {
		stopWorkerTrial(trial)
		return nil, err
	}
	return trial, nil
}

func installedWorkerMatchesBackup(binary, previous string, size int64) bool {
	if size <= 0 {
		return false
	}
	file, err := os.Open(previous)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	read, err := io.Copy(hash, io.LimitReader(file, size+1))
	return err == nil && read == size && matchesRelease(binary, protocol.WorkerRelease{
		Size: size, Digest: hex.EncodeToString(hash.Sum(nil)),
	})
}

func (u *workerUpdater) startWorkerTrial(ctx context.Context, binary, id string, timeout time.Duration) (*serviceWorker, error) {
	token := protocol.Token()
	child, err := startServiceWorker(ctx, binary, u.path, id, token)
	if err != nil {
		return nil, err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	health := filepath.Join(u.stage(id), "healthy.json")
	for {
		select {
		case err := <-child.done:
			return nil, fmt.Errorf("updated Worker exited before becoming ready (%v)", err)
		case <-ctx.Done():
			stopWorkerTrial(child)
			return nil, ctx.Err()
		case <-deadline.C:
			stopWorkerTrial(child)
			return nil, errors.New("timed out confirming arrival at the Hub")
		case <-ticker.C:
			var seen string
			if err := readLocalUpdate(health, &seen); err == nil && seen == token {
				select {
				case err := <-child.done:
					return nil, fmt.Errorf("updated Worker stopped during startup (%v)", err)
				default:
					return child, nil
				}
			}
		}
	}
}

func stopWorkerTrial(proc *serviceWorker) {
	if proc != nil {
		_ = proc.cmd.Process.Kill()
		<-proc.done
	}
}
