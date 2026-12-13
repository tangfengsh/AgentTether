package hub

import (
	"net/http"
	"time"

	"agenttether/internal/protocol"
)

func (s *Server) workerStandby(w http.ResponseWriter, r *http.Request) {
	c := s.cluster
	if c == nil || r.URL.Query().Get("pair") != c.pair.ID || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	device, _, ok := s.signedWorker(w, r, "hub-standby")
	if !ok {
		return
	}
	now := time.Now()
	c.workersMu.Lock()
	c.standby[device] = now
	takeover := now.Before(c.takeovers[device])
	if !takeover {
		delete(c.takeovers, device)
	}
	c.workersMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	write(w, http.StatusOK, protocol.HubStandby{ID: c.pair.ID, Node: c.options.Node, Takeover: takeover})
}

func (s *Server) requestWorkerTakeover(device string) {
	if s.cluster == nil {
		return
	}
	s.mu.Lock()
	online := s.online[device] != nil
	s.mu.Unlock()
	if online {
		return
	}
	c := s.cluster
	c.workersMu.Lock()
	c.takeovers[device] = time.Now().Add(25 * time.Second)
	c.workersMu.Unlock()
}

func (s *Server) clearWorkerTakeover(device string) {
	if c := s.cluster; c != nil {
		c.workersMu.Lock()
		delete(c.takeovers, device)
		delete(c.standby, device)
		c.workersMu.Unlock()
	}
}

func (s *Server) workerOnStandby(device string) bool {
	c := s.cluster
	if c == nil {
		return false
	}
	c.workersMu.Lock()
	defer c.workersMu.Unlock()
	return time.Since(c.standby[device]) < 15*time.Second
}

func (s *Server) workerOnlineOnPeer(device string) bool {
	c := s.cluster
	if c == nil || time.Since(time.UnixMilli(c.lastSync.Load())) > 8*time.Second {
		return false
	}
	c.workersMu.Lock()
	defer c.workersMu.Unlock()
	return c.peerWorkers[device]
}
