package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
	"golang.org/x/sys/windows"
)

func TestDesktopUpdateErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{windows.ERROR_SHARING_VIOLATION, "locked"},
		{windows.ERROR_ACCESS_DENIED, "denied"},
		{windows.ERROR_DISK_FULL, "disk"},
		{errUpdateBusy, "busy"},
		{errDesktopChanged, "changed"},
		{errors.Join(errRestoreFailed, windows.ERROR_SHARING_VIOLATION), "restore"},
	} {
		state := desktopUpdate{Status: "installing", Step: "replace"}
		out := state.failed(&os.PathError{Op: "rename", Path: "private-folder", Err: tc.err})
		raw, _ := json.Marshal(out)
		if out.Status != "failed" || out.Step != "replace" || out.Reason != tc.reason || bytes.Contains(raw, []byte("private-folder")) {
			t.Fatalf("unexpected failure message: %s", raw)
		}
	}
	attempts := 0
	if err := retryDesktopFile(func() error {
		attempts++
		if attempts == 1 {
			return windows.ERROR_LOCK_VIOLATION
		}
		return nil
	}); err != nil || attempts != 2 {
		t.Fatal("temporary file lock was not retried")
	}
}

func TestDesktopUpdateTransaction(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"normal", "previous-locked", "unexpected-backup", "different-file", "missing-stage", "cannot-start"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "AgentTether.exe")
			backup := target + ".previous"
			staged := filepath.Join(dir, "staged.exe")
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			old := []byte("original")
			write(target, old)
			info, err := os.Stat(target)
			if err != nil || !os.SameFile(info, info) {
				t.Fatal("capture file ID", err)
			}
			if name != "missing-stage" {
				write(staged, payload)
			}
			switch name {
			case "previous-locked":
				write(backup, []byte("prior"))
				lock, err := os.Open(backup)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "unexpected-backup":
				if err := os.Mkdir(backup, 0700); err != nil {
					t.Fatal(err)
				}
			case "different-file":
				if err := os.Rename(target, target+".saved"); err != nil {
					t.Fatal(err)
				}
				old = []byte("other installation")
				write(target, old)
			case "cannot-start":
				write(staged, []byte("invalid PE"))
			}
			// Run only the empty child test suite, never a desktop session.
			restart := false
			err = replaceDesktopExecutable(target, staged, info, []string{"-test.run=^$"}, func() { restart = true })
			body, readErr := os.ReadFile(target)
			if readErr != nil {
				t.Fatal(readErr)
			}
			switch name {
			case "different-file", "missing-stage", "cannot-start":
				if err == nil || !bytes.Equal(body, old) || restart != (name == "cannot-start") {
					t.Fatalf("failed update did not preserve original, restart=%v err=%v", restart, err)
				}
			default:
				if err != nil || !restart || !bytes.Equal(body, payload) {
					t.Fatal("replacement failed", err)
				}
				files, _ := filepath.Glob(backup + "*")
				found := false
				for _, path := range files {
					b, _ := os.ReadFile(path)
					found = found || bytes.Equal(b, old)
				}
				if !found {
					t.Fatal("missing rollback copy")
				}
				if name == "unexpected-backup" {
					if fi, err := os.Stat(backup); err != nil || !fi.IsDir() {
						t.Fatal("unexpected backup path was modified")
					}
				}
			}
		})
	}
}

func TestDesktopRepairRejectsOldOrCorruptRelease(t *testing.T) {
	pub, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	oldKey := desktopReleaseKey
	t.Cleanup(func() { desktopReleaseKey = oldKey })
	desktopReleaseKey = protocol.Encode(pub)
	data := []byte("update")
	sum := sha256.Sum256(data)
	release := protocol.DesktopRelease{Version: "0.1.147", Platform: "windows", Arch: "amd64", Size: int64(len(data)), Digest: hex.EncodeToString(sum[:])}
	if err := release.Sign(signer); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == desktopReleasePath+release.ManifestName() {
			_ = json.NewEncoder(w).Encode(release)
			return
		}
		_, _ = w.Write([]byte("broken"))
	}))
	defer server.Close()
	dir := t.TempDir()
	target := filepath.Join(dir, "AgentTether.exe")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	request := desktopUpdateRequest{origins: []string{server.URL}, management: server.URL, pinned: server.Certificate(), arch: "amd64", current: "0.1.148", expected: "0.1.147", install: true, target: target, original: original, report: func(desktopUpdate) {}}
	if out := fetchDesktopUpdate(request); out.Status != "current" {
		t.Fatalf("downgrade offered: %+v", out)
	}
	request.current = "0.1.144"
	if out := fetchDesktopUpdate(request); out.Status != "failed" || out.Step != "verify" {
		t.Fatalf("corrupt update: %+v", out)
	}
	got, err := os.ReadFile(target)
	if string(got) != "old" || err != nil {
		t.Fatal("corrupt update replaced the desktop")
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 {
		t.Fatal("download not cleaned up")
	}
}
