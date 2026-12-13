package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

func TestInstalledWorkerAutoUpdateAndRollback(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("requires a native Worker platform")
	}
	dir := t.TempDir()
	keyring.MockInit()
	pub, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	oldPublisher := protocol.WorkerReleaseKey
	protocol.WorkerReleaseKey = protocol.Encode(pub)
	defer func() { protocol.WorkerReleaseKey = oldPublisher }()

	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(bin, workerBinaryName())
	buildWorker := func(path, version, extra string) {
		t.Helper()
		flags := "-X agenttether/internal/protocol.WorkerReleaseKey=" + protocol.WorkerReleaseKey +
			" -X agenttether/internal/protocol.ReleaseVersion=" + version + " " + extra
		if output, err := exec.Command("go", "build", "-ldflags", flags, "-o", path, "./testdata/managedworker").CombinedOutput(); err != nil {
			t.Fatalf("compile supervised Worker fixture: %v: %s", err, output)
		}
	}
	buildWorker(worker, "0.3.0", "")
	next, broken := filepath.Join(dir, "next"), filepath.Join(dir, "broken")
	buildWorker(next, "0.3.1", "")
	buildWorker(broken, "0.3.3", "-X main.failAtStartup=1")
	var blocked string
	if runtime.GOOS == "windows" {
		blocked = filepath.Join(dir, "blocked")
		buildWorker(blocked, "0.3.4", "")
	}
	codex := filepath.Join(dir, "codex")
	if runtime.GOOS == "windows" {
		codex += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", codex, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("compile task fixture: %s: %v", output, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()
	releases := filepath.Join(dir, "published")
	if err := os.Mkdir(releases, 0700); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	origin := "https://" + server.Listener.Addr().String()
	admin := protocol.Token()
	h, err := hub.New(filepath.Join(dir, "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.SetWorkerReleases(releases, protocol.WorkerReleaseKey); err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = h.Handler()
	server.StartTLS()
	defer server.Close()
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	config := filepath.Join(dir, "worker.json")
	if err := Pair(ctx, config, origin, newPairingCode(t, server, admin), "update fixture", cert); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(config)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CodexBinary = codex
	if err := cfg.AddProject("work", "Work", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := Save(config, cfg); err != nil {
		t.Fatal(err)
	}
	secret, err := keyring.Get(keyService, cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTTETHER_FIXTURE_DEVICE_KEY", secret)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- RunService(runCtx, config) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	publish := func(path, version string, corrupt bool) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		release := protocol.WorkerRelease{Platform: runtime.GOOS, Arch: runtime.GOARCH, Version: version,
			Digest: hex.EncodeToString(hash[:]), Size: int64(len(data))}
		if err := release.Sign(signer); err != nil {
			t.Fatal(err)
		}
		if corrupt {
			data[len(data)-1] ^= 1
			// Reuse a signed release's hash under a different version while serving altered content.
		}
		if err := os.WriteFile(filepath.Join(releases, release.BinaryName()), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := writeLocalUpdate(filepath.Join(releases, release.ManifestName()), release); err != nil {
			t.Fatal(err)
		}
	}
	login, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/v1/app/login", strings.NewReader(`{"token":"`+admin+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Header.Set("Origin", origin)
	response, err := server.Client().Do(login)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 201 || len(response.Cookies()) != 1 {
		t.Fatalf("fixture sign-in failed: %d", response.StatusCode)
	}
	adminCookie := response.Cookies()[0]
	readStatus := func() *protocol.WorkerUpdateJob {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/v1/app/worker-updates", nil)
		req.AddCookie(adminCookie)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var overview struct {
			DefaultMode string
			Devices     map[string]struct{ Job *protocol.WorkerUpdateJob }
		}
		if err := json.NewDecoder(res.Body).Decode(&overview); err != nil || overview.DefaultMode != "auto" {
			t.Fatalf("auto policy was not the default: %s, %v", overview.DefaultMode, err)
		}
		return overview.Devices[cfg.DeviceID].Job
	}
	waitPhase := func(version, phase string) *protocol.WorkerUpdateJob {
		t.Helper()
		var job *protocol.WorkerUpdateJob
		for ctx.Err() == nil {
			job = readStatus()
			if job != nil && job.Version == version && job.State == phase {
				return job
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("expected %s to be %s, last state: %+v", version, phase, job)
		return nil
	}
	waitVersion := func(version string) {
		t.Helper()
		waitDevice(t, ctx, server, admin, func(device protocol.Device) bool {
			return device.ID == cfg.DeviceID && device.Online && device.WorkerVersion == version
		})
	}
	waitVersion("0.3.0")
	wait, finish := context.WithTimeout(ctx, 5*time.Second)
	defer finish()
	if err := waitForServiceConnection(wait, config, cfg.DeviceID, "0.3.0", started); err != nil {
		t.Fatalf("the installed Worker did not persist its first confirmed Hub sync: %v", err)
	}
	const taskPath = "/v1/admin/tasks/update-while-working"
	doTaskRequest(t, server, admin, http.MethodPost, "/v1/admin/tasks", map[string]string{
		"id": "update-while-working", "deviceId": cfg.DeviceID, "projectId": "work", "prompt": "keep running until stopped",
	}, 201)
	events, closeEvents := openTaskStream(t, ctx, server, admin, taskPath+"/events")
	defer closeEvents()
	waitEvent(t, events, func(event protocol.Event) bool { return event.Kind == "approval" })
	publish(next, "0.3.1", false)
	waitPhase("0.3.1", "waiting")
	waitVersion("0.3.0")
	if task := readJSON[protocol.Task](t, server, admin, taskPath); task.Status != "running" {
		t.Fatalf("update interrupted the active task: %s", task.Status)
	}
	doTaskRequest(t, server, admin, http.MethodPost, taskPath+"/controls", protocol.Control{ID: "test-stop", Kind: "stop"}, 202)
	waitEvent(t, events, func(event protocol.Event) bool { return event.Kind == "stopped" })
	updated := waitPhase("0.3.1", "succeeded")
	if !updated.Automatic {
		t.Fatal("expected the Hub to queue the update automatically")
	}
	waitVersion("0.3.1")
	t.Logf("automatic update %s succeeded and Worker v0.3.1 reconnected", updated.ID)

	publish(next, "0.3.2", true)
	waitPhase("0.3.2", "failed")
	waitVersion("0.3.1")

	publish(broken, "0.3.3", false)
	waitPhase("0.3.3", "rolled_back")
	waitVersion("0.3.1")
	if runtime.GOOS == "windows" {
		oldBinary, err := os.ReadFile(worker)
		if err != nil {
			t.Fatal(err)
		}
		// On Windows os.Open permits reading and writing, but does not share deletion.
		lock, err := os.Open(worker)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		publish(blocked, "0.3.4", false)
		failed := waitPhase("0.3.4", "failed")
		if !failed.Automatic || failed.Detail != "无法替换 Worker 程序，已继续运行上一版 Worker" {
			t.Fatalf("unexpected outcome for locked Worker: %+v", failed)
		}
		waitVersion("0.3.1")
		retained, err := os.ReadFile(worker)
		if err != nil || sha256.Sum256(retained) != sha256.Sum256(oldBinary) {
			t.Fatalf("the old executable did not survive a blocked replacement: %v", err)
		}
		t.Logf("locked automatic update %s reported failed; Worker v0.3.1 reconnected with the same executable", failed.ID)
	}
	if loaded, err := Load(config); err != nil || loaded.DeviceID != cfg.DeviceID || len(loaded.Projects) != 1 {
		t.Fatalf("update altered the pairing or projects: %+v, %v", loaded.DeviceID, err)
	}
}
