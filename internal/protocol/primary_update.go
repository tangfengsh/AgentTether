package protocol

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

var PrimaryReleaseKey string

const (
	PrimaryUpdateRoute = "/v1/hub-pair/primary-update"
	MaxPrimaryPackage  = 96 << 20
)

type PrimaryRelease struct {
	Version   string `json:"version"`
	Digest    string `json:"sha256"`
	Size      int64  `json:"size"`
	Signature string `json:"signature,omitempty"`
}

func (r PrimaryRelease) valid() bool {
	_, version := WorkerVersionParts(r.Version)
	digest, err := hex.DecodeString(r.Digest)
	return version && err == nil && len(digest) == sha256.Size && hex.EncodeToString(digest) == r.Digest &&
		r.Size > 0 && r.Size <= MaxPrimaryPackage
}

func (r PrimaryRelease) proof() []byte {
	r.Signature = ""
	body, _ := json.Marshal(r)
	return append([]byte("AgentTether/windows-primary-release/v1\n"), body...)
}

func (r *PrimaryRelease) Sign(key ed25519.PrivateKey) error {
	if !r.valid() || len(key) != ed25519.PrivateKeySize {
		return errors.New("invalid primary Hub release metadata")
	}
	r.Signature = Encode(ed25519.Sign(key, r.proof()))
	return nil
}

func (r PrimaryRelease) Verify(key ed25519.PublicKey) error {
	sig, err := Decode(r.Signature)
	if !r.valid() || err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, r.proof(), sig) {
		return errors.New("invalid primary Hub release signature")
	}
	return nil
}

func (r PrimaryRelease) PackageName() string { return r.Digest + ".zip" }

func PrimaryUpdateToken(pairKey []byte) string {
	mac := hmac.New(sha256.New, pairKey)
	mac.Write([]byte("AgentTether/primary-update/v1"))
	return Encode(mac.Sum(nil))
}

type PrimaryUpdateJob struct {
	ID        string                 `json:"id"`
	Release   PrimaryRelease         `json:"release"`
	State     string                 `json:"state"`
	ExpiresAt int64                  `json:"expiresAt"`
	Progress  *PrimaryUpdateProgress `json:"progress,omitempty"`
}

type PrimaryUpdateProgress struct {
	Step       string `json:"step"`
	StartedAt  int64  `json:"startedAt"`
	FailedStep string `json:"failedStep,omitempty"`
	ScriptLine int    `json:"scriptLine,omitempty"`
	Failure    string `json:"failure,omitempty"`
}

func (j PrimaryUpdateJob) Pending() bool {
	return j.State == "queued" || j.State == "installing"
}

type PrimaryUpdateCheck struct {
	Version    string `json:"version"`
	JobID      string `json:"jobId,omitempty"`
	State      string `json:"state,omitempty"`
	Step       string `json:"step,omitempty"`
	FailedStep string `json:"failedStep,omitempty"`
	ScriptLine int    `json:"scriptLine,omitempty"`
	Failure    string `json:"failure,omitempty"`
}
