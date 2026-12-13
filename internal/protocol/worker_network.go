package protocol

import (
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

// WorkerEndpoints are alternative paths to the same Hub signature audience.
type WorkerEndpoints struct {
	LAN    string `json:"lan,omitempty"`
	Tunnel string `json:"tunnel,omitempty"`
}

func (e WorkerEndpoints) Validate(hub string) error {
	for _, value := range []string{e.LAN, e.Tunnel} {
		if value == "" {
			continue
		}
		origin, err := Origin(value)
		if err != nil || origin != value || len(origin) > 512 || value == hub {
			return errors.New("Worker routes must use a distinct canonical HTTPS origin")
		}
	}
	if e.LAN != "" {
		address, _ := url.Parse(e.LAN)
		ip, err := netip.ParseAddr(address.Hostname())
		if err != nil || ip.Zone() != "" || !(ip.IsPrivate() || ip.IsLoopback()) {
			return errors.New("the LAN Worker route must be a private IP address")
		}
	}
	if e.Tunnel != "" && e.Tunnel == e.LAN {
		return errors.New("the Worker tunnel must have its own HTTPS origin")
	}
	return nil
}

type WorkerInvite struct {
	Hub         string          `json:"hub"`
	Code        string          `json:"code"`
	ExpiresAt   int64           `json:"expiresAt"`
	Certificate string          `json:"certificate,omitempty"`
	Endpoints   WorkerEndpoints `json:"endpoints"`
	HubPair     *HubPair        `json:"hubPair,omitempty"`
}

const (
	workerInvitePrefix       = "at-worker-v1"
	pairedWorkerInvitePrefix = "at-worker-v2"
)
const MaxWorkerInvite = 10 << 10

func (p WorkerInvite) Encode() (string, error) {
	body, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	prefix := workerInvitePrefix
	if p.HubPair != nil {
		prefix = pairedWorkerInvitePrefix
	}
	encoded := prefix + "." + Encode(body)
	if len(encoded) > MaxWorkerInvite {
		return "", errors.New("Worker invite is too large")
	}
	return encoded, nil
}

func ParseWorkerInvite(encoded string, now int64) (WorkerInvite, error) {
	var p WorkerInvite
	prefix, payload, ok := strings.Cut(strings.TrimSpace(encoded), ".")
	if !ok || len(encoded) > MaxWorkerInvite || (prefix != workerInvitePrefix && prefix != pairedWorkerInvitePrefix) {
		return p, errors.New("invalid AgentTether Worker invite")
	}
	body, err := Decode(payload)
	if err != nil || json.Unmarshal(body, &p) != nil {
		return p, errors.New("invalid AgentTether Worker invite")
	}
	hub, err := Origin(p.Hub)
	code, codeErr := Decode(p.Code)
	if err != nil || hub != p.Hub || codeErr != nil || len(code) != 32 || p.Endpoints.Validate(hub) != nil {
		return p, errors.New("invalid AgentTether Worker invite")
	}
	if (p.HubPair != nil) != (prefix == pairedWorkerInvitePrefix) ||
		(p.HubPair != nil && p.HubPair.Validate(hub) != nil) {
		return p, errors.New("invalid Hub pair in the Worker invite")
	}
	if p.ExpiresAt <= now {
		return p, errors.New("AgentTether Worker invite expired")
	}
	return p, nil
}
