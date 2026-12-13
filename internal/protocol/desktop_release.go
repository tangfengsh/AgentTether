package protocol

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
)

// DesktopRelease has its own signing purpose. Worker releases and desktop
// releases are never interchangeable, even if a publisher reuses a key.
type DesktopRelease WorkerRelease

func (r DesktopRelease) proof() []byte {
	r.Signature = ""
	body, _ := json.Marshal(r)
	return append([]byte("AgentTether/desktop-release/v1\n"), body...)
}

func (r *DesktopRelease) Sign(key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize || r.Platform != "windows" || !WorkerRelease(*r).valid() {
		return errors.New("invalid desktop release metadata")
	}
	r.Signature = Encode(ed25519.Sign(key, r.proof()))
	return nil
}

func (r DesktopRelease) Verify(key ed25519.PublicKey) error {
	signature, err := Decode(r.Signature)
	if err != nil || r.Platform != "windows" || !WorkerRelease(r).valid() || len(key) != ed25519.PublicKeySize ||
		!ed25519.Verify(key, r.proof(), signature) {
		return errors.New("invalid desktop release signature")
	}
	return nil
}

func (r DesktopRelease) BinaryName() string { return WorkerRelease(r).BinaryName() }

func (r DesktopRelease) ManifestName() string { return WorkerRelease(r).ManifestName() }
