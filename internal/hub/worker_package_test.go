package hub

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"agenttether/internal/protocol"
)

func TestPublishedWorkerVersionsIncludeOfflineBootstrap(t *testing.T) {
	dir := t.TempDir()
	var packageBody bytes.Buffer
	archive := zip.NewWriter(&packageBody)
	entry, err := archive.Create("worker-version.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(entry, "0.3.4\n"); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	installer := filepath.Join(dir, "worker.zip")
	if err := os.WriteFile(installer, packageBody.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	hub := &Server{}
	if err := hub.SetWindowsWorkerPackage(installer); err != nil {
		t.Fatal(err)
	}
	if _, latest := hub.publishedWorkerVersions(); latest != "0.3.4" {
		t.Fatalf("expected the bundled version with no signed releases, got %q", latest)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("signed macOS package")
	sum := sha256.Sum256(body)
	release := protocol.WorkerRelease{Version: "0.4.0", Platform: "darwin", Arch: "arm64", Digest: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	if err := release.Sign(key); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(release)
	for name, data := range map[string][]byte{release.ManifestName(): manifest, release.BinaryName(): body} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := hub.SetWorkerReleases(dir, protocol.Encode(pub)); err != nil {
		t.Fatal(err)
	}
	defer hub.workerReleases.root.Close()
	if _, latest := hub.publishedWorkerVersions(); latest != "0.4.0" {
		t.Fatalf("expected the newer signed release with no devices, got %q", latest)
	}

	devices := []protocol.Device{
		{Name: "offline Windows", Platform: "windows"},
		{Name: "current macOS", Platform: "darwin", WorkerVersion: "0.4.0", WorkerArch: "arm64", Online: true},
		{Name: "other architecture", Platform: "darwin", WorkerArch: "amd64"},
	}
	hub.addPublishedWorkerVersions(devices)
	if got := devices[0].WorkerReleases; len(got) != 1 || got[0].Version != "0.3.4" || devices[0].WorkerVersion != "" || devices[0].Online {
		t.Fatalf("offline device lost or confused package metadata: %+v", devices[0])
	}
	if got := devices[1].WorkerReleases; len(got) != 1 || got[0].Version != "0.4.0" {
		t.Fatalf("published version disappeared when device was up to date: %+v", devices[1])
	}
	if len(devices[2].WorkerReleases) != 0 {
		t.Fatalf("device received a release for a different architecture: %+v", devices[2])
	}
}
