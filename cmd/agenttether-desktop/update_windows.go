package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"agenttether/internal/protocol"
	"golang.org/x/sys/windows"
)

const desktopReleasePath = "/desktop-releases/"

type desktopUpdate struct {
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Latest   string `json:"latest,omitempty"`
	Step     string `json:"step,omitempty"`
	Received int64  `json:"received,omitempty"`
	Total    int64  `json:"total,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Code     uint32 `json:"code,omitempty"`
}

type desktopUpdateRun struct {
	progress atomic.Pointer[desktopUpdate]
	result   chan desktopUpdate
}

func (w *hubWindow) sendDesktopUpdate() {
	if w.view == nil {
		return
	}
	current := w.update
	current.Kind = "desktop-update"
	body, _ := json.Marshal(current)
	encoded, _ := windows.UTF16PtrFromString(string(body))
	_ = method(w.view, webviewPostMessage).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(encoded)))
}

func (w *hubWindow) checkDesktopUpdate(install bool) {
	if w.updateResults != nil {
		w.sendDesktopUpdate()
		return
	}
	if desktopReleaseKey == "" {
		w.update.Status = "unconfigured"
		w.sendDesktopUpdate()
		return
	}
	status := "checking"
	if install {
		status = "installing"
	}
	expected := w.update.Latest
	w.update = desktopUpdate{Status: status, Latest: expected}
	w.sendDesktopUpdate()
	run := &desktopUpdateRun{result: make(chan desktopUpdate, 1)}
	w.updateResults = run
	origins := []string{w.pair.Home, w.pair.Office, w.origin}
	original := w.executableFile
	pinned := w.pinned
	management := w.origin
	go func() {
		run.result <- fetchDesktopUpdate(desktopUpdateRequest{
			origins: origins, management: management, pinned: pinned, current: desktopVersion, arch: runtime.GOARCH,
			expected: expected, install: install, original: original, args: os.Args[1:],
			report: func(update desktopUpdate) { run.progress.Store(&update) },
		})
	}()
}

func (w *hubWindow) pollDesktopUpdate() {
	if w.updateResults == nil {
		if w.update.Status == "restarting" {
			w.finish(nil)
		}
		return
	}
	run := w.updateResults
	select {
	case result := <-run.result:
		w.updateResults = nil
		w.update = result
		if w.check != nil {
			w.finishDesktopCheck()
			return
		}
		w.sendDesktopUpdate()
	default:
		if latest := run.progress.Load(); latest != nil && *latest != w.update {
			w.update = *latest
			w.sendDesktopUpdate()
		}
	}
}

func (w *hubWindow) finishDesktopCheck() {
	if !w.checkDone || w.updateResults != nil {
		return
	}
	if desktopReleaseKey != "" {
		if w.update.Latest == "" {
			w.finish(errors.New("the desktop could not verify a published update manifest"))
			return
		}
		_, _ = fmt.Fprintln(w.check, "WEBVIEW2_DESKTOP_LATEST_VERSION", w.update.Latest)
	}
	w.finish(nil)
}

type desktopUpdateRequest struct {
	origins          []string
	management       string
	pinned           *x509.Certificate
	current, arch    string
	expected, target string
	install          bool
	original         os.FileInfo
	args             []string
	report           func(desktopUpdate)
}

func fetchDesktopUpdate(request desktopUpdateRequest) desktopUpdate {
	key, err := protocol.ParseWorkerReleaseKey(desktopReleaseKey)
	if err != nil {
		return desktopUpdate{Status: "unconfigured"}
	}
	type candidate struct {
		origin  string
		client  *http.Client
		release protocol.DesktopRelease
	}
	var candidates []candidate
	seen := make(map[string]bool)
	for _, origin := range request.origins {
		if origin == "" || seen[origin] {
			continue
		}
		seen[origin] = true
		cert := request.pinned
		if origin != request.management {
			cert = nil
		}
		client := desktopHTTPClient(cert)
		var release protocol.DesktopRelease
		if err := readDesktopRelease(client, origin, request.arch, &release); err != nil || release.Arch != request.arch || release.Verify(key) != nil {
			client.CloseIdleConnections()
			continue
		}
		defer client.CloseIdleConnections()
		candidates = append(candidates, candidate{origin, client, release})
	}
	if len(candidates) == 0 {
		if request.install {
			return desktopUpdate{Status: "failed", Latest: request.expected}
		}
		return desktopUpdate{Status: "unavailable"}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return protocol.WorkerVersionNewer(candidates[i].release.Version, candidates[j].release.Version)
	})
	latest := candidates[0].release.Version
	if !protocol.WorkerVersionNewer(latest, request.current) {
		if request.install && protocol.WorkerVersionNewer(request.expected, request.current) {
			return desktopUpdate{Status: "failed", Latest: request.expected}
		}
		return desktopUpdate{Status: "current", Latest: latest}
	}
	if !request.install {
		return desktopUpdate{Status: "available", Latest: latest}
	}
	if request.expected != "" && protocol.WorkerVersionNewer(request.expected, latest) {
		return desktopUpdate{Status: "failed", Latest: request.expected}
	}
	status := desktopUpdate{Status: "installing", Latest: latest}
	report := func(step string, received, total int64) {
		status.Step, status.Received, status.Total = step, received, total
		request.report(status)
	}
	target := request.target
	if target == "" {
		target, err = os.Executable()
		if err != nil {
			return status.failed(err)
		}
	}
	var failure error
	for _, option := range candidates {
		if option.release.Version != latest {
			break
		}
		file, err := downloadDesktopRelease(option.client, option.origin, option.release, filepath.Dir(target), report)
		if err != nil {
			failure = err
			continue
		}
		defer os.Remove(file)
		report("replace", 0, 0)
		err = replaceDesktopExecutable(target, file, request.original, request.args, func() { report("restart", 0, 0) })
		if err != nil {
			return status.failed(err)
		}
		status.Status = "restarting"
		return status
	}
	return status.failed(failure)
}

var (
	errUpdateBusy     = errors.New("desktop update is already running")
	errDesktopChanged = errors.New("the installed desktop has changed")
	errRestoreFailed  = errors.New("could not restore the previous desktop")
)

// Only expose a known reason and the OS code to the WebView, never a local
// path, a request URL, or the contents of an error from a remote server.
func (s desktopUpdate) failed(err error) desktopUpdate {
	s.Status = "failed"
	var code syscall.Errno
	if errors.As(err, &code) {
		s.Code = uint32(code)
	}
	switch {
	case errors.Is(err, errRestoreFailed):
		s.Reason = "restore"
	case errors.Is(err, errDesktopChanged):
		s.Reason = "changed"
	case errors.Is(err, errUpdateBusy):
		s.Reason = "busy"
	case errors.Is(err, windows.ERROR_DISK_FULL), errors.Is(err, windows.ERROR_HANDLE_DISK_FULL):
		s.Reason = "disk"
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		s.Reason = "denied"
	case desktopFileBusy(err):
		s.Reason = "locked"
	}
	return s
}

func desktopHTTPClient(pinned *x509.Certificate) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if pinned != nil {
		roots := x509.NewCertPool()
		roots.AddCert(pinned)
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Transport: transport, Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func readDesktopRelease(client *http.Client, origin, arch string, release *protocol.DesktopRelease) error {
	manifest := protocol.DesktopRelease{Platform: "windows", Arch: arch}
	response, err := client.Get(origin + desktopReleasePath + manifest.ManifestName())
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("desktop release information is unavailable")
	}
	return json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(release)
}

func downloadDesktopRelease(client *http.Client, origin string, release protocol.DesktopRelease, dir string,
	report func(string, int64, int64)) (name string, err error) {
	// The staging file lives beside the installed program so all final renames
	// are on the same volume. Install settings and the WebView profile are separate.
	report("download", 0, release.Size)
	file, err := os.CreateTemp(dir, ".agenttether-update-*.exe")
	if err != nil {
		return "", err
	}
	defer func() {
		_ = file.Close()
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	download := *client
	download.Timeout = 2 * time.Minute
	response, err := download.Get(origin + desktopReleasePath + release.BinaryName())
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", errors.New("download desktop update")
	}
	hash := sha256.New()
	progress := &desktopDownloadProgress{size: release.Size, report: report}
	size, err := io.Copy(io.MultiWriter(file, hash, progress), io.LimitReader(response.Body, release.Size+1))
	if err != nil {
		return "", err
	}
	if size < release.Size {
		return "", errors.New("incomplete desktop update download")
	}
	report("verify", 0, 0)
	if size != release.Size || hex.EncodeToString(hash.Sum(nil)) != release.Digest {
		return "", errors.New("desktop update checksum mismatch")
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return "", err
	}
	return file.Name(), nil
}

type desktopDownloadProgress struct {
	received, size int64
	next           time.Time
	report         func(string, int64, int64)
}

func (p *desktopDownloadProgress) Write(data []byte) (int, error) {
	p.received += int64(len(data))
	if now := time.Now(); !now.Before(p.next) || p.received == p.size {
		p.report("download", min(p.received, p.size), p.size)
		p.next = now.Add(150 * time.Millisecond)
	}
	return len(data), nil
}

func desktopFileBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_USER_MAPPED_FILE) || errors.Is(err, windows.ERROR_DELETE_PENDING)
}

// Windows can briefly lock a freshly written executable during inspection.
// Keep the wait bounded and never retry an identity or integrity failure.
func retryDesktopFile(action func() error) error {
	err := action()
	for _, delay := range []time.Duration{75, 150, 300, 600, 900} {
		if !desktopFileBusy(err) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			break
		}
		time.Sleep(delay * time.Millisecond)
		err = action()
	}
	return err
}

// MoveFile fails if the destination exists. Never overwrite a file another
// installer placed in the gap between moving the old program and the new one.
func moveDesktopFile(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dest, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFile(src, dest)
}

func checkDesktopFile(path string, original os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || original == nil || !os.SameFile(original, current) {
		return errDesktopChanged
	}
	return nil
}

func replaceDesktopExecutable(installed, staged string, original os.FileInfo, args []string, restarting func()) error {
	dir := filepath.Dir(installed)
	pathHash := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(installed))))
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mutexName, _ := windows.UTF16PtrFromString(`Local\AgentTether-Desktop-Update-` + hex.EncodeToString(pathHash[:]))
	mutex, createErr := windows.CreateMutex(nil, false, mutexName)
	if createErr != nil && !errors.Is(createErr, windows.ERROR_ALREADY_EXISTS) {
		return createErr
	}
	defer windows.CloseHandle(mutex)
	wait, err := windows.WaitForSingleObject(mutex, 0)
	if err != nil {
		return err
	}
	if wait != windows.WAIT_OBJECT_0 && wait != windows.WAIT_ABANDONED {
		return errUpdateBusy
	}
	defer windows.ReleaseMutex(mutex)
	var next os.FileInfo
	if err := retryDesktopFile(func() error {
		var err error
		next, err = os.Lstat(staged)
		if err != nil {
			return err
		}
		if !next.Mode().IsRegular() || !os.SameFile(next, next) {
			return errDesktopChanged
		}
		return nil
	}); err != nil {
		return err
	}
	// Preserve the existing backup until the new app has actually started.
	// A locked .previous from a prior update must not block this installation.
	previous := installed + ".previous"
	backup := previous
	if _, err := os.Lstat(previous); !errors.Is(err, os.ErrNotExist) {
		backup = previous + "-" + protocol.Token()[:12]
	}
	if err := retryDesktopFile(func() error {
		if err := checkDesktopFile(installed, original); err != nil {
			return err
		}
		return moveDesktopFile(installed, backup)
	}); err != nil {
		return err
	}
	rollback := func(cause error) error {
		if err := retryDesktopFile(func() error { return moveDesktopFile(backup, installed) }); err != nil {
			return errors.Join(errRestoreFailed, err, cause)
		}
		return cause
	}
	if err := retryDesktopFile(func() error { return moveDesktopFile(staged, installed) }); err != nil {
		return rollback(err)
	}
	restarting()
	err = retryDesktopFile(func() error {
		if err := checkDesktopFile(installed, next); err != nil {
			return err
		}
		app := exec.Command(installed, args...)
		app.Dir = dir
		if err := app.Start(); err != nil {
			return err
		}
		_ = app.Process.Release()
		return nil
	})
	if err != nil {
		if moveErr := retryDesktopFile(func() error {
			if err := checkDesktopFile(installed, next); err != nil {
				return err
			}
			return moveDesktopFile(installed, staged)
		}); moveErr != nil {
			return errors.Join(errRestoreFailed, moveErr, err)
		}
		return rollback(err)
	}
	if backup != previous {
		if info, err := os.Lstat(previous); err == nil && info.Mode().IsRegular() {
			_ = os.Rename(backup, previous) // best effort; retain the unique backup if still locked
		}
	}
	return nil
}
