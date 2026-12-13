package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"agenttether/internal/protocol"
	"golang.org/x/crypto/nacl/box"
)

const hubJoinWindow = 10 * time.Minute

// Pairing windows are held in memory. Restarting the primary closes its
// enrollment endpoints until an administrator opens a new window.
type hubJoinWindowState struct {
	mu       sync.Mutex
	expires  time.Time
	pending  []*hubJoinCandidate
	approved string
}

type hubJoinCandidate struct {
	Node      protocol.HubJoinNode
	Challenge protocol.HubJoinChallenge
	key       [32]byte
	proof     [32]byte
	grant     string
}

type hubJoinCandidateView struct {
	protocol.HubJoinNode
	ID   string `json:"id"`
	Code string `json:"code"`
}

type hubJoinStatus struct {
	ExpiresAt int64                  `json:"expiresAt,omitempty"`
	LastSync  int64                  `json:"lastSyncAt,omitempty"`
	Approved  string                 `json:"approved,omitempty"`
	Pending   []hubJoinCandidateView `json:"pending"`
}

func (c *hubCluster) joinStatus(now time.Time) hubJoinStatus {
	window := &c.join
	status := hubJoinStatus{LastSync: c.lastSync.Load(), Pending: []hubJoinCandidateView{}}
	if now.Before(window.expires) {
		status.ExpiresAt = window.expires.UnixMilli()
		status.Approved = window.approved
		for _, item := range window.pending {
			status.Pending = append(status.Pending, hubJoinCandidateView{item.Node, item.Challenge.ID, item.Challenge.Code})
		}
	}
	return status
}

func (s *Server) registerHubJoinPublic(mux *http.ServeMux) {
	if s.cluster == nil || s.cluster.options.Node != protocol.HomeHub {
		return
	}
	mux.HandleFunc("POST "+protocol.HubJoinRequestRoute, s.hubJoinRequest)
	mux.HandleFunc("POST "+protocol.HubJoinClaimRoute, s.hubJoinClaim)
}

func (s *Server) registerHubJoinAdmin(mux *http.ServeMux) {
	if s.cluster == nil || s.cluster.options.Node != protocol.HomeHub {
		return
	}
	mux.HandleFunc("GET /v1/app/hub-pair/enrollment", s.webAdmin(s.hubJoinAdmin))
	mux.HandleFunc("POST /v1/app/hub-pair/enrollment", s.webAdmin(s.hubJoinAdmin))
}

func (s *Server) hubJoinAdmin(w http.ResponseWriter, r *http.Request) {
	c := s.cluster
	window := &c.join
	window.mu.Lock()
	defer window.mu.Unlock()
	now := time.Now()
	if r.Method == http.MethodGet {
		write(w, http.StatusOK, c.joinStatus(now))
		return
	}
	var input struct{ Action, ID, Code string }
	if !readHubJoinJSON(w, r, &input) {
		return
	}
	switch input.Action {
	case "open":
		if c.lastSync.Load() > now.Add(-time.Minute).UnixMilli() {
			fail(w, http.StatusConflict, "hub_join_already_connected")
			return
		}
		if !now.Before(window.expires) {
			window.expires, window.pending, window.approved = now.Add(hubJoinWindow), nil, ""
		}
	case "close":
		window.expires, window.pending, window.approved = time.Time{}, nil, ""
	case "approve":
		if !now.Before(window.expires) {
			fail(w, http.StatusGone, "hub_join_window_closed")
			return
		}
		if window.approved == input.ID && input.ID != "" {
			write(w, http.StatusOK, c.joinStatus(now))
			return
		}
		if window.approved != "" || c.lastSync.Load() > now.Add(-time.Minute).UnixMilli() {
			fail(w, http.StatusConflict, "hub_join_already_connected")
			return
		}
		for _, item := range window.pending {
			if input.ID == item.Challenge.ID && input.Code == item.Challenge.Code {
				grant := protocol.HubJoinGrant{
					HubJoinNode: item.Node, Key: c.options.Key,
					PrimaryWeb: c.options.HomeWeb, PrimaryWorker: c.options.HomeWorker,
				}
				payload, err := json.Marshal(grant)
				if err != nil {
					internalError(w, err)
					return
				}
				sealed, err := box.SealAnonymous(nil, payload, &item.key, rand.Reader)
				if err != nil {
					internalError(w, err)
					return
				}
				window.approved = item.Challenge.ID
				item.grant = protocol.Encode(sealed)
				window.pending = []*hubJoinCandidate{item}
				log.Printf("Primary Hub approved standby enrollment for %s", item.Node.Web)
				write(w, http.StatusOK, c.joinStatus(now))
				return
			}
		}
		fail(w, http.StatusBadRequest, "hub_join_request_missing")
		return
	default:
		fail(w, http.StatusBadRequest, "hub_join_invalid_request")
		return
	}
	write(w, http.StatusOK, c.joinStatus(now))
}

func readHubJoinJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	return readRequest(w, r, dst)
}

func (s *Server) hubJoinRequest(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" {
		fail(w, http.StatusForbidden, "hub_join_invalid_request")
		return
	}
	var input protocol.HubJoinRequest
	if !readHubJoinJSON(w, r, &input) {
		return
	}
	c := s.cluster
	window := &c.join
	window.mu.Lock()
	defer window.mu.Unlock()
	if !time.Now().Before(window.expires) {
		fail(w, http.StatusGone, "hub_join_window_closed")
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Identity != c.options.WorkerIdentity || input.Web != c.options.OfficeWeb ||
		input.Worker != c.options.OfficeWorker || input.LAN != c.options.OfficeLAN ||
		!validSecret(input.PublicKey) || input.Name == "" || !utf8.ValidString(input.Name) ||
		utf8.RuneCountInString(input.Name) > 80 || strings.ContainsFunc(input.Name, unicode.IsControl) {
		fail(w, http.StatusBadRequest, "The standby identity or addresses differ from the primary Hub settings.")
		return
	}
	keyBytes, _ := protocol.Decode(input.PublicKey)
	key := [32]byte(keyBytes)
	for _, item := range window.pending {
		if item.key == key {
			write(w, http.StatusOK, item.Challenge)
			return
		}
	}
	if window.approved != "" {
		fail(w, http.StatusConflict, "hub_join_already_connected")
		return
	}
	if len(window.pending) >= 12 {
		fail(w, http.StatusTooManyRequests, "hub_join_window_full")
		return
	}
	proof := protocol.Token()
	sealed, err := box.SealAnonymous(nil, []byte(proof), &key, rand.Reader)
	if err != nil {
		fail(w, http.StatusBadRequest, "hub_join_invalid_request")
		return
	}
	// Generate a display code independently of the secret proof.
	var code string
	for code == "" {
		number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			internalError(w, err)
			return
		}
		code = fmt.Sprintf("%06d", number.Int64())
		for _, item := range window.pending {
			if code == item.Challenge.Code {
				code = ""
				break
			}
		}
	}
	item := &hubJoinCandidate{
		Node: input.HubJoinNode, key: key, proof: sha256.Sum256([]byte(proof)),
		Challenge: protocol.HubJoinChallenge{ID: protocol.Token(), Code: code,
			Challenge: protocol.Encode(sealed), ExpiresAt: window.expires.UnixMilli()},
	}
	window.pending = append(window.pending, item)
	write(w, http.StatusCreated, item.Challenge)
}

func (s *Server) hubJoinClaim(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" {
		fail(w, http.StatusForbidden, "hub_join_invalid_request")
		return
	}
	var input protocol.HubJoinClaim
	if !readHubJoinJSON(w, r, &input) {
		return
	}
	window := &s.cluster.join
	window.mu.Lock()
	defer window.mu.Unlock()
	if !time.Now().Before(window.expires) {
		fail(w, http.StatusGone, "hub_join_window_closed")
		return
	}
	proof := sha256.Sum256([]byte(input.Proof))
	for _, item := range window.pending {
		if item.Challenge.ID == input.ID && subtle.ConstantTimeCompare(proof[:], item.proof[:]) == 1 {
			if item.grant == "" {
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusAccepted)
			} else {
				// Replaying a successful claim only returns the same ciphertext.
				// This lets the original standby retry a lost HTTP response.
				write(w, http.StatusOK, map[string]string{"grant": item.grant})
			}
			return
		}
	}
	fail(w, http.StatusUnauthorized, "hub_join_request_missing")
}
