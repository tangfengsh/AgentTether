package protocol

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

func TestDesktopReleaseSignatureCannotBeUsedForWorker(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	release := DesktopRelease{Version: "0.1.0", Platform: "windows", Arch: "arm64", Digest: strings.Repeat("a", 64), Size: 100}
	if err := release.Sign(private); err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(public); err != nil {
		t.Fatal(err)
	}
	if err := WorkerRelease(release).Verify(public); err == nil {
		t.Fatal("accepted a desktop artifact as a Worker update")
	}
	release.Arch = "amd64"
	if err := release.Verify(public); err == nil {
		t.Fatal("accepted a release with modified architecture")
	}
}
