package hub

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func validSessionID(id string) bool {
	if task, ok := strings.CutPrefix(id, "t-"); ok {
		return protocol.ValidID(task)
	}
	if run, ok := strings.CutPrefix(id, "w-"); ok {
		return protocol.ValidID(run)
	}
	key, ok := strings.CutPrefix(id, "s-")
	return ok && validSecret(key)
}

type liveSubscription struct {
	SessionID    string           `json:"sessionId"`
	After        int64            `json:"after"`
	Subscription int64            `json:"subscription"`
	Page         *livePageRequest `json:"page,omitempty"`
}

func readLiveSubscriptions(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, updates chan<- liveSubscription) {
	defer cancel()
	for {
		var next liveSubscription
		if wsjson.Read(ctx, conn, &next) != nil {
			return
		}
		if next.Page != nil {
			if next.Subscription != 0 || next.SessionID != "" || next.After != 0 || !next.Page.valid() {
				return
			}
		} else if next.Subscription <= 0 || next.After < 0 || (next.SessionID != "" && !validSessionID(next.SessionID)) {
			return
		}
		select {
		case updates <- next:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) appLive(w http.ResponseWriter, r *http.Request) {
	mobile := isMobileWeb(r)
	origin := r.Header.Get("Origin")
	mobileNative := mobileNativeLive(r)
	if (mobile || origin != "") && origin != s.appOrigin(r) && !(mobileNative && origin == "") {
		fail(w, http.StatusForbidden, "unexpected request origin")
		return
	}
	select {
	case s.appSockets <- struct{}{}:
		defer func() { <-s.appSockets }()
	default:
		fail(w, http.StatusServiceUnavailable, "too many live connections")
		return
	}
	// The configured public origin was checked above. A private reverse proxy may
	// rewrite Host, so the library's host-based comparison cannot be used here.
	options := websocket.AcceptOptions{InsecureSkipVerify: true}
	if mobile && s.standbyReads() {
		options.CompressionMode = websocket.CompressionNoContextTakeover
	}
	conn, err := websocket.Accept(w, r, &options)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4096)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	var request struct {
		Ticket string `json:"ticket"`
		App    bool   `json:"app"`
		liveSubscription
	}
	if err := wsjson.Read(ctx, conn, &request); err != nil {
		cancel()
		return
	}
	validTarget := request.App && request.SessionID == "" || !request.App && validSessionID(request.SessionID)
	if request.Page != nil || !validSecret(request.Ticket) || !validTarget || request.After < 0 {
		cancel()
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid subscription")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		cancel()
		return
	}
	hash := sha256.Sum256([]byte(request.Ticket))
	kind, owner := "live", ""
	if mobileNative {
		kind = mobileNativeLiveGrant
	} else if mobile {
		kind, owner = mobileLiveGrant, currentApp(r).ID
	}
	session, err := useAppGrant(ctx, tx, hash, kind, owner)
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	cancel()
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid or expired ticket")
		return
	}

	s.liveMu.Lock()
	if s.liveConnections[session] == nil {
		s.liveConnections[session] = map[*websocket.Conn]bool{}
	}
	s.liveConnections[session][conn] = true
	s.liveMu.Unlock()
	defer func() {
		s.liveMu.Lock()
		delete(s.liveConnections[session], conn)
		if len(s.liveConnections[session]) == 0 {
			delete(s.liveConnections, session)
		}
		s.liveMu.Unlock()
	}()
	var updates chan liveSubscription
	if request.App {
		ctx, cancel = context.WithCancel(r.Context())
		defer cancel()
		updates = make(chan liveSubscription)
		go readLiveSubscriptions(ctx, cancel, conn, updates)
	} else {
		ctx = conn.CloseRead(r.Context())
	}
	if !s.appSessionAlive(ctx, session) {
		return
	}
	snapshot := func() [5]uint64 {
		return [5]uint64{s.overview.sessions.Load(), s.overview.devices.Load(), s.overview.approvals.Load(), s.overview.acceptances.Load(), s.overview.spaces.Load()}
	}
	previous := snapshot()
	var updatesDue <-chan time.Time
	if request.App {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		updatesDue = ticker.C
	}
	var pages *pageReader
	ready := map[string]any{"type": "ready", "overview": request.App}
	if request.App && mobile && s.standbyReads() {
		pages = &pageReader{last: make(map[string]time.Time), requests: make(chan livePageRequest, 4)}
		ready["pageReads"] = true
		go s.servePages(ctx, conn, session, pages.requests)
	}
	if err := s.writeLive(ctx, conn, ready); err != nil {
		return
	}
	poll := time.NewTicker(220 * time.Millisecond)
	defer poll.Stop()
	check := time.NewTicker(4 * time.Second)
	defer check.Stop()
	subscription := request.liveSubscription
	for {
		var ticks <-chan time.Time
		if subscription.SessionID != "" {
			ticks = poll.C
		}
		select {
		case <-ctx.Done():
			return
		case <-updatesDue:
			current := snapshot()
			if current != previous {
				changed := []string{}
				for i, name := range []string{"sessions", "devices", "approvals", "acceptances", "spaces"} {
					if previous[i] != current[i] {
						changed = append(changed, name)
					}
				}
				if !s.appSessionAlive(ctx, session) || s.writeLive(ctx, conn, map[string]any{"type": "overview", "changed": changed}) != nil {
					return
				}
				previous = current
			}
			continue
		case next := <-updates:
			if next.Page != nil {
				pages.offer(*next.Page)
				continue
			}
			subscription = next
		case <-ticks:
		case <-check.C:
			if !s.appSessionAlive(ctx, session) {
				return
			}
			if err := s.writeLive(ctx, conn, map[string]string{"type": "ping"}); err != nil {
				return
			}
			continue
		}
		if subscription.SessionID == "" {
			continue
		}
		events, err := s.liveEvents(ctx, subscription.SessionID, subscription.After)
		if err != nil {
			return
		}
		if len(events) > 0 {
			if err := s.writeLive(ctx, conn, struct {
				Type         string           `json:"type"`
				Events       []protocol.Event `json:"events"`
				Subscription int64            `json:"subscription,omitempty"`
			}{"events", events, subscription.Subscription}); err != nil {
				return
			}
			subscription.After = events[len(events)-1].Seq
		}
	}
}

func (s *Server) liveEvents(ctx context.Context, id string, after int64) ([]protocol.Event, error) {
	if task, ok := strings.CutPrefix(id, "t-"); ok {
		return s.readEvents(ctx, task, after)
	}
	return s.readStoredEvents(ctx, "SELECT seq,body FROM observed_events WHERE session_id=? AND seq>? ORDER BY seq LIMIT 100", id, after)
}

func (s *Server) writeLive(ctx context.Context, conn *websocket.Conn, value any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(ctx, conn, value)
}

func (s *Server) appSessionAlive(ctx context.Context, id string) bool {
	var alive int
	err := s.reader().QueryRowContext(ctx, "SELECT 1 FROM app_sessions WHERE id=? AND (expires_at=0 OR expires_at>?)", id, time.Now().UnixMilli()).Scan(&alive)
	return err == nil && alive == 1
}

func (s *Server) closeAppStreams(id string) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	for key, sockets := range s.liveConnections {
		if id != "" && key != id {
			continue
		}
		for conn := range sockets {
			_ = conn.CloseNow()
		}
		delete(s.liveConnections, key)
	}
}
