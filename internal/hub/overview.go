package hub

import (
	"context"
	"database/sql"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"agenttether/internal/protocol"
)

// Only the first conversation page is shared. Never cache searches, cursors,
// credentials, or complete transcripts. Mutating endpoints recheck permissions.
type overviewState struct {
	sessions, devices, approvals, acceptances, spaces atomic.Uint64
	mu                                                sync.Mutex
	pages                                             map[string]overviewPage
	loading                                           map[string]chan struct{}
}
type overviewPage struct {
	generation uint64
	expires    time.Time
	items      []protocol.Session
}

func (s *Server) overviewReader() *sql.DB {
	if s.overviewDB != nil {
		return s.overviewDB
	}
	return s.sessionReader()
}

func (s *Server) timelineReader() *sql.DB {
	if s.timelineDB != nil {
		return s.timelineDB
	}
	return s.sessionReader()
}

func (s *Server) recentPage(ctx context.Context, q sessionQuery) ([]protocol.Session, error) {
	o := &s.overview
	// Share only successful results. If the leading request is cancelled, one
	// of the remaining callers retries with its own deadline.
	var generation uint64
	for {
		o.mu.Lock()
		generation = o.sessions.Load()
		page, ok := o.pages[q.space]
		if ok && page.generation == generation && time.Now().Before(page.expires) {
			o.mu.Unlock()
			return page.items, nil
		}
		if done := o.loading[q.space]; done != nil {
			o.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
				continue
			}
		}
		if o.loading == nil {
			o.loading = make(map[string]chan struct{})
		}
		o.loading[q.space] = make(chan struct{})
		o.mu.Unlock()
		break
	}
	items, err := s.readSessions(ctx, q)
	o.mu.Lock()
	defer o.mu.Unlock()
	close(o.loading[q.space])
	delete(o.loading, q.space)
	if err != nil {
		return nil, err
	}
	if o.pages == nil || len(o.pages) >= 32 {
		o.pages = make(map[string]overviewPage)
	}
	if generation == o.sessions.Load() {
		o.pages[q.space] = overviewPage{generation, time.Now().Add(3 * time.Second), items}
	}
	return items, nil
}

func (s *Server) presenceChanged() {
	s.overview.devices.Add(1)
	s.overview.sessions.Add(1)
}

func (s *Server) dataChanged() {
	s.overview.sessions.Add(1)
	s.overview.approvals.Add(1)
	s.overview.acceptances.Add(1)
}

// Measure actual pool acquisition separately from query/scan time.
type slowRead struct {
	Operation string `json:"operation"`
	At        int64  `json:"at"`
	WaitMS    int64  `json:"waitMs"`
	QueryMS   int64  `json:"queryMs"`
	InUse     int    `json:"inUse"`
}

func (s *Server) readConn(ctx context.Context, db *sql.DB, name string) (*sql.Conn, func(), error) {
	start := time.Now()
	c, err := db.Conn(ctx)
	acquired := time.Now()
	finish := func() {
		if c != nil {
			_ = c.Close()
		}
		if time.Since(start) < 500*time.Millisecond {
			return
		}
		sample := &slowRead{name, time.Now().UnixMilli(), acquired.Sub(start).Milliseconds(), time.Since(acquired).Milliseconds(), db.Stats().InUse}
		s.lastSlowRead.Store(sample)
		log.Printf("slow SQLite read: operation=%s wait_ms=%d query_ms=%d in_use=%d canceled=%t", name, sample.WaitMS, sample.QueryMS, sample.InUse, ctx.Err() != nil)
	}
	if err != nil {
		finish()
		return nil, nil, err
	}
	return c, finish, nil
}
