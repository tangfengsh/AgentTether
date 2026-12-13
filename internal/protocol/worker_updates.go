package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// WorkerReleaseKey is the trusted publisher's public key, set in the bootstrap build.
var WorkerReleaseKey string

const MaxWorkerBinary = 64 << 20

// PublishedWorkerVersion is display metadata, without authorization or package digests.
type PublishedWorkerVersion struct {
	Arch    string `json:"arch"`
	Version string `json:"version"`
}

type WorkerRelease struct {
	Version   string `json:"version"`
	Platform  string `json:"platform"`
	Arch      string `json:"arch"`
	Digest    string `json:"sha256"`
	Size      int64  `json:"size"`
	Signature string `json:"signature,omitempty"`
}

func validWorkerPlatform(platform string) bool {
	return platform == "windows" || platform == "darwin"
}

func ValidWorkerArch(arch string) bool { return arch == "amd64" || arch == "arm64" }

func WorkerVersionParts(version string) (parts [3]uint32, ok bool) {
	fields := strings.Split(version, ".")
	if len(fields) != len(parts) {
		return parts, false
	}
	for i, field := range fields {
		number, err := strconv.ParseUint(field, 10, 32)
		if err != nil || strconv.FormatUint(number, 10) != field {
			return parts, false
		}
		parts[i] = uint32(number)
	}
	return parts, true
}

func WorkerVersionNewer(candidate, current string) bool {
	next, ok := WorkerVersionParts(candidate)
	have, known := WorkerVersionParts(current)
	if !ok || !known {
		return false
	}
	for i := range next {
		if next[i] != have[i] {
			return next[i] > have[i]
		}
	}
	return false
}

func ParseWorkerReleaseKey(value string) (ed25519.PublicKey, error) {
	key, err := Decode(strings.TrimSpace(value))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Worker release public key")
	}
	return ed25519.PublicKey(key), nil
}

func (r WorkerRelease) proof() []byte {
	r.Signature = ""
	body, _ := json.Marshal(r)
	return append([]byte("AgentTether/worker-release/v1\n"), body...)
}

func (r WorkerRelease) valid() bool {
	_, version := WorkerVersionParts(r.Version)
	digest, err := hex.DecodeString(r.Digest)
	return version && validWorkerPlatform(r.Platform) && ValidWorkerArch(r.Arch) && err == nil &&
		len(digest) == sha256.Size && hex.EncodeToString(digest) == r.Digest && r.Size > 0 && r.Size <= MaxWorkerBinary
}

func (r *WorkerRelease) Sign(key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize || !r.valid() {
		return errors.New("invalid Worker release metadata")
	}
	r.Signature = Encode(ed25519.Sign(key, r.proof()))
	return nil
}

func (r WorkerRelease) Verify(key ed25519.PublicKey) error {
	signature, err := Decode(r.Signature)
	if !r.valid() || len(key) != ed25519.PublicKeySize || err != nil || !ed25519.Verify(key, r.proof(), signature) {
		return errors.New("invalid Worker release signature")
	}
	return nil
}

func (r WorkerRelease) ManifestName() string { return r.Platform + "-" + r.Arch + ".json" }
func (r WorkerRelease) BinaryName() string   { return r.Digest + ".bin" }

func WorkerRequestProof(scope, origin, device, method, uri, timestamp, digest string) []byte {
	return Proof(scope, origin, device, method+"\n"+uri+"\n"+timestamp+"\n"+digest)
}

type WorkerUpdateCheck struct {
	Version string `json:"version"`
	Arch    string `json:"arch"`
	Capable bool   `json:"capable"`
	Inspect bool   `json:"inspect,omitempty"`
}

type WorkerUpdateJob struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Digest    string `json:"sha256"`
	State     string `json:"state"`
	Automatic bool   `json:"automatic"`
	Detail    string `json:"detail,omitempty"`
	InstallBy int64  `json:"installBy,omitempty"`
}

type WorkerUpdatePlan struct {
	Mode      string           `json:"mode"`
	CheckedAt int64            `json:"checkedAt"`
	Release   *WorkerRelease   `json:"release,omitempty"`
	Job       *WorkerUpdateJob `json:"job,omitempty"`
}

type WorkerUpdateReport struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}
