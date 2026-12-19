package hub

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
)

// The public standby can answer a stalled first-page GET over the app's
// authenticated live connection. These are values, not paths or commands.
// Keep this separate from subscriptions and their event cursors.
type livePageRequest struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	Space   string `json:"space,omitempty"`
	Session string `json:"session,omitempty"`
}

func (p livePageRequest) valid() bool {
	if p.ID <= 0 || p.ID > 1<<53-1 {
		return false
	}
	switch p.Kind {
	case "recent", "acceptances":
		return p.Session == "" && (p.Space == "" || validSpace(p.Space))
	case "summary", "timeline":
		return p.Space == "" && validSessionID(p.Session)
	default:
		return false
	}
}

type livePageResponse struct {
	Type string          `json:"type"`
	ID   int64           `json:"id"`
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

func (s *Server) livePage(ctx context.Context, p livePageRequest) (any, error) {
	switch p.Kind {
	case "recent":
		return s.recentPage(ctx, sessionQuery{space: p.Space, beforeAt: math.MaxInt64, limit: 11, excludeManaged: true})
	case "summary":
		return s.readSessionSummary(ctx, p.Session)
	case "timeline":
		return s.readTimelinePage(ctx, p.Session, nil)
	case "acceptances":
		return s.readWorkflowAcceptances(ctx, p.Space)
	}
	return nil, nil
}

// One bounded queue and one reader per live socket. A slow query cannot
// block pings, event delivery or a change of subscription. Any miss simply
// leaves the original GET in charge of success, failure and timeout.
type pageReader struct {
	last     map[string]time.Time
	requests chan livePageRequest
}

func (q *pageReader) offer(p livePageRequest) {
	if q == nil || !p.valid() || time.Since(q.last[p.Kind]) < time.Second {
		return
	}
	select {
	case q.requests <- p:
		q.last[p.Kind] = time.Now()
	default:
	}
}

func (s *Server) servePages(ctx context.Context, conn *websocket.Conn, session string, requests <-chan livePageRequest) {
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-requests:
			read, cancel := context.WithTimeout(ctx, 2*time.Second)
			if !s.appSessionAlive(read, session) {
				cancel()
				return
			}
			value, err := s.livePage(read, p)
			if err != nil || value == nil || read.Err() != nil {
				cancel()
				continue
			}
			body, err := json.Marshal(value)
			if err != nil || len(body) > 384<<10 || !s.appSessionAlive(read, session) {
				cancel()
				continue
			}
			cancel()
			if s.writeLive(ctx, conn, livePageResponse{"page", p.ID, p.Kind, body}) != nil {
				return
			}
		}
	}
}

func (s *Server) standbyReads() bool {
	return s.cluster != nil && s.cluster.options.Node == protocol.OfficeHub
}
