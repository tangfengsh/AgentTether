package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const appSchema = `
CREATE TABLE IF NOT EXISTS app_sessions (
	id TEXT PRIMARY KEY,
	token_hash BLOB NOT NULL UNIQUE,
	client TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS app_grants (
	hash BLOB PRIMARY KEY,
	kind TEXT NOT NULL,
	session_id TEXT NOT NULL REFERENCES app_sessions(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS app_session_details (
	session_id TEXT PRIMARY KEY REFERENCES app_sessions(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL DEFAULT 0,
	last_opened_at INTEGER NOT NULL,
	label TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS app_session_names (
	session_id TEXT PRIMARY KEY REFERENCES app_sessions(id) ON DELETE CASCADE,
	name TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS app_session_browser_devices (
	session_id TEXT PRIMARY KEY REFERENCES app_sessions(id) ON DELETE CASCADE,
	device TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS hub_admin_password (
	id INTEGER PRIMARY KEY CHECK(id=1),
	salt BLOB NOT NULL CHECK(length(salt)=16),
	digest BLOB NOT NULL CHECK(length(digest)=32)
);
`

const (
	appCookie           = "__Host-agenttether"
	browserCookieAge    = 400 * 24 * 60 * 60
	nativeSessionTTL    = 30 * 24 * time.Hour
	linkTTL             = 2 * time.Minute
	liveTTL             = 20 * time.Second
	appActivityInterval = 15 * time.Second
)

type appSession struct {
	ID               string `json:"-"`
	Client           string `json:"client"`
	ExpiresAt        int64  `json:"expiresAt"`
	LastActiveAt     int64  `json:"-"`
	HasBrowserDevice bool   `json:"-"`
}

func (s appSession) browser() bool {
	return s.Client == "web" || s.Client == mobileWebClient
}

func (s appSession) native() bool { return s.Client == "ios" || s.Client == "android" }

type appSessionKey struct{}

func currentApp(r *http.Request) appSession {
	return r.Context().Value(appSessionKey{}).(appSession)
}

func (s *Server) appRoutes(mux *http.ServeMux) {
	s.registerHubJoinAdmin(mux)
	s.primaryUpdateRoutes(mux, true)
	mux.HandleFunc("GET /v1/admin/app-sessions", s.admin(s.listAppSessions))
	mux.HandleFunc("DELETE /v1/admin/app-sessions/{id}", s.admin(s.revokeAppSession))
	mux.HandleFunc("POST /v1/app/login", s.appLogin)
	if s.cluster != nil {
		mux.HandleFunc("POST /v1/app/hub-pair/desktop-link", s.webAdmin(s.createDesktopHandoff))
	}
	mux.HandleFunc("POST /v1/app/link-codes", s.operator(s.appLinkCode))
	mux.HandleFunc("POST /v1/app/worker-codes", s.operator(s.pair))
	mux.HandleFunc("GET /v1/app/installers/macos/{arch}", s.webAdmin(s.downloadMacWorker))
	mux.HandleFunc("GET /v1/app/live", s.appLive)
	mux.HandleFunc("GET /v1/app/worker-updates", s.webAdmin(s.workerUpdateOverview))
	mux.HandleFunc("POST /v1/app/worker-updates/policy", s.webAdmin(s.setWorkerUpdatePolicy))
	mux.HandleFunc("POST /v1/app/devices/{device}/updates", s.webAdmin(s.requestWorkerUpdate))
	s.appCommonRoutes(mux)
}

func (s *Server) appCommonRoutes(mux *http.ServeMux) {
	s.workflowRoutes(mux)
	s.sharingRoutes(mux)
	mux.HandleFunc("GET /v1/app/latency", func(w http.ResponseWriter, r *http.Request) {
		if s.allowHubProbe(w, r) {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("GET /v1/app/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err := s.checkAppDatabase(r.Context()); err != nil {
			fail(w, http.StatusServiceUnavailable, "Hub is unavailable")
			return
		}
		write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("PUT /v1/app/notification-rules/{rule}", s.operator(s.setNotificationRule))
	mux.HandleFunc("POST /v1/app/notifications", s.operator(s.registerNotification))
	mux.HandleFunc("DELETE /v1/app/notifications/{provider}", s.operator(s.removeNotification))
	if s.cluster != nil {
		mux.HandleFunc("GET /v1/app/hub-pair/status", s.pairStatus)
		mux.HandleFunc("POST /v1/app/hub-pair/browser-link", s.operator(s.createBrowserHandoff))
		mux.HandleFunc("POST /v1/app/hub-pair/browser", s.useBrowserHandoff)
	}
	mux.HandleFunc("POST /v1/app/pair", s.appPair)
	mux.HandleFunc("POST /v1/app/pair/recipient", s.pairRecipient)
	mux.HandleFunc("GET /v1/app/me", s.operator(s.appMe))
	mux.HandleFunc("GET /v1/app/login-session", s.operator(s.ownLoginSession))
	mux.HandleFunc("POST /v1/app/login-session/name", s.operator(s.nameLoginSession))
	mux.HandleFunc("POST /v1/app/login-management/unlock", s.operator(s.unlockLoginManagement))
	mux.HandleFunc("POST /v1/app/login-management/password", s.operator(s.changeAdminPassword))
	mux.HandleFunc("GET /v1/app/login-sessions", s.operator(s.listAppSessions))
	mux.HandleFunc("DELETE /v1/app/login-sessions/{id}", s.loginManagement(s.revokeAppSession))
	mux.HandleFunc("POST /v1/app/logout", s.operator(s.appLogout))
	mux.HandleFunc("POST /v1/app/live-ticket", s.operator(s.appLiveTicket))
	mux.HandleFunc("GET /v1/app/skills", s.operator(s.skillPage))
	mux.HandleFunc("POST /v1/app/skills", s.operator(s.manageSkills))
	mux.HandleFunc("GET /v1/app/devices", s.dashboardRead(s.list))
	mux.HandleFunc("GET /v1/app/spaces", s.dashboardRead(s.listSpaces))
	mux.HandleFunc("POST /v1/app/spaces", s.operator(s.createSpace))
	mux.HandleFunc("PATCH /v1/app/spaces/{id}", s.operator(s.renameSpace))
	mux.HandleFunc("DELETE /v1/app/spaces/{id}", s.operator(s.deleteSpace))
	mux.HandleFunc("POST /v1/app/spaces/{id}/devices", s.operator(s.assignSpaceDevices))
	mux.HandleFunc("PUT /v1/app/spaces/{id}/notifications", s.operator(s.setSpaceNotifications))
	mux.HandleFunc("PUT /v1/app/space-view", s.operator(s.saveSpaceView))
	mux.HandleFunc("GET /v1/app/devices/{device}/project-folders", s.operator(s.projectFolders))
	mux.HandleFunc("POST /v1/app/devices/{device}/projects", s.operator(s.createProject))
	mux.HandleFunc("GET /v1/app/devices/{device}/project-creations/{id}", s.operator(s.projectCreation))
	mux.HandleFunc("GET /v1/app/installers/windows-x64.zip", s.operator(s.downloadWindowsWorker))
	mux.HandleFunc("GET "+harmonyReleasePrefix+"latest", s.operator(s.latestHarmonyRelease))
	mux.HandleFunc("GET "+harmonyReleasePrefix+"{release}/{asset}", s.harmonyReleaseAsset)
	mux.HandleFunc("GET /v1/app/sessions", s.dashboardRead(s.sessions))
	mux.HandleFunc("GET /v1/app/session-projects", s.dashboardRead(s.sessionProjects))
	mux.HandleFunc("GET /v1/app/session-agents", s.dashboardRead(s.sessionAgents))
	mux.HandleFunc("GET /v1/app/sessions/{id}", s.dashboardRead(s.sessionSummary))
	mux.HandleFunc("GET /v1/app/sessions/{id}/subagents", s.operator(s.sessionSubagents))
	mux.HandleFunc("GET /v1/app/sessions/{id}/events", s.operator(s.sessionEvents))
	mux.HandleFunc("GET /v1/app/sessions/{id}/dispatches", s.operator(s.sessionDispatches))
	mux.HandleFunc("GET /v1/app/sessions/{id}/timeline", s.dashboardRead(s.sessionTimeline))
	mux.HandleFunc("POST /v1/app/sessions/{id}/tools", s.operator(s.sessionTool))
	mux.HandleFunc("GET /v1/app/sessions/{id}/diff", s.operator(s.sessionDiff))
	mux.HandleFunc("GET /v1/app/sessions/{id}/reports", s.operator(s.sessionReports))
	mux.HandleFunc("GET /v1/app/sessions/{id}/local-report", s.operator(s.openLocalReport))
	mux.HandleFunc("POST /v1/app/sessions/{id}/local-report", s.operator(s.openLocalReport))
	mux.HandleFunc("GET "+localReportView+"{ticket}/{resource...}", s.viewLocalReport)
	mux.HandleFunc("POST /v1/app/sessions/{id}/actions", s.operator(s.createSessionAction))
	mux.HandleFunc("POST /v1/app/sessions/{id}/deletion", s.operator(s.createSessionDeletion))
	mux.HandleFunc("GET /v1/app/sessions/{id}/deletion", s.operator(s.sessionDeletion))
	mux.HandleFunc("POST /v1/app/sessions/{id}/replies", s.operator(s.createSessionReply))
	mux.HandleFunc("GET /v1/app/sessions/{id}/replies/{reply}", s.operator(s.sessionReplyStatus))
	mux.HandleFunc("POST /v1/app/sessions/{id}/replies/{reply}/handoff", s.operator(s.handoffClaudeReply))
	mux.HandleFunc("DELETE /v1/app/sessions/{id}/replies/{reply}", s.operator(s.cancelSessionReply))
	mux.HandleFunc("POST /v1/app/sessions/{id}/attachments", s.operator(s.uploadAppAttachment))
	mux.HandleFunc("GET /v1/app/sessions/{id}/attachments/{attachment}", s.operator(s.appAttachment))
	mux.HandleFunc("GET /v1/app/sessions/{id}/models", s.operator(s.sessionModels))
	mux.HandleFunc("GET /v1/app/approvals", s.dashboardRead(s.approvals))
	mux.HandleFunc("POST /v1/app/sessions/{id}/approvals/{approval}/decision", s.operator(s.createDesktopDecision))
	mux.HandleFunc("POST /v1/app/tasks", s.operator(s.createTask))
	mux.HandleFunc("GET /v1/app/tasks/{id}", s.operator(s.getTask))
	mux.HandleFunc("POST /v1/app/tasks/{id}/controls", s.operator(s.controlTask))
}

// Leave room for the client's 60s read budget on listeners with a short
// default write deadline. Keep other routes (including mutations) unchanged.
func (s *Server) dashboardRead(next http.HandlerFunc) http.HandlerFunc {
	handle := s.operator(next)
	return func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(65 * time.Second))
		handle(w, r)
	}
}

func (s *Server) operator(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appOrigin := s.appOrigin(r)
		if origin := r.Header.Get("Origin"); origin != "" && origin != appOrigin {
			fail(w, http.StatusForbidden, "unexpected request origin")
			return
		}
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !bearer {
			cookie, err := r.Cookie(appCookie)
			if err != nil {
				fail(w, http.StatusUnauthorized, "sign in required")
				return
			}
			if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != appOrigin {
				fail(w, http.StatusForbidden, "same-origin request required")
				return
			}
			token = cookie.Value
		}
		if r.Method == http.MethodGet && !strings.HasSuffix(r.URL.Path, "/live") {
			start := time.Now()
			defer func() {
				if elapsed := time.Since(start); elapsed >= time.Second || r.Context().Err() != nil {
					log.Printf("slow app read: route=%s total_ms=%d canceled=%t", r.Pattern, elapsed.Milliseconds(), r.Context().Err() != nil)
				}
			}()
		}
		session, err := s.sessionByToken(r.Context(), token)
		if errors.Is(err, sql.ErrNoRows) && validSecret(token) {
			s.memberRequest(w, r, token, bearer)
			return
		}
		publicSession := session.Client == mobileWebClient || (session.native() && strings.HasPrefix(session.ID, mobileNativeSessionPrefix))
		validEntrance := publicSession == isMobileWeb(r)
		if s.cluster != nil && session.native() && isMobileWeb(r) {
			validEntrance = true
		}
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (session.browser() == bearer ||
			!validEntrance)) {
			fail(w, http.StatusUnauthorized, "sign in required")
			return
		}
		if err != nil {
			internalError(w, err)
			return
		}
		if err := s.recordAppActivity(r, session); err != nil && !errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil {
			log.Printf("could not record login session activity: %v", err)
		}
		next(w, r.WithContext(context.WithValue(r.Context(), appSessionKey{}, session)))
		if r.Method != "GET" && r.Method != "HEAD" && r.URL.Path != "/v1/app/live-ticket" && r.Pattern != "POST /v1/app/sessions/{id}/tools" {
			s.dataChanged()
			s.overview.devices.Add(1)
		}
	}
}

func (s *Server) webAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.operator(func(w http.ResponseWriter, r *http.Request) {
		if currentApp(r).Client != "web" {
			fail(w, http.StatusForbidden, "请在 Hub 管理端操作")
			return
		}
		next(w, r)
	})
}

func validSecret(value string) bool {
	if len(value) != 43 {
		return false
	}
	data, err := protocol.Decode(value)
	return err == nil && len(data) == 32 && protocol.Encode(data) == value
}

func (s *Server) sessionByToken(ctx context.Context, token string) (appSession, error) {
	var session appSession
	if !validSecret(token) {
		return session, sql.ErrNoRows
	}
	hash := sha256.Sum256([]byte(token))
	err := s.reader().QueryRowContext(ctx, `SELECT a.id,a.client,a.expires_at,COALESCE(d.last_opened_at,0),b.session_id IS NOT NULL
		FROM app_sessions a LEFT JOIN app_session_details d ON d.session_id=a.id
		LEFT JOIN app_session_browser_devices b ON b.session_id=a.id
		WHERE a.token_hash=? AND (a.expires_at=0 OR a.expires_at>?)`,
		hash[:], time.Now().UnixMilli()).Scan(&session.ID, &session.Client, &session.ExpiresAt, &session.LastActiveAt, &session.HasBrowserDevice)
	return session, err
}

func createAppSession(ctx context.Context, tx *sql.Tx, client string, publicEntrance bool, headers http.Header) (appSession, string, error) {
	session := appSession{Client: client}
	prefix := "app-"
	if publicEntrance && session.native() {
		prefix = mobileNativeSessionPrefix
	}
	session.ID = prefix + protocol.Token()
	now := time.Now()
	if !session.browser() {
		session.ExpiresAt = now.Add(nativeSessionTTL).UnixMilli()
	}
	token := protocol.Token()
	hash := sha256.Sum256([]byte(token))
	_, err := tx.ExecContext(ctx, "INSERT INTO app_sessions(id,token_hash,client,expires_at) VALUES(?,?,?,?)",
		session.ID, hash[:], client, session.ExpiresAt)
	if err != nil {
		return session, "", err
	}
	var device browserDevice
	if session.browser() {
		device = detectBrowserDevice(headers)
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO app_session_details(session_id,created_at,last_opened_at,label) VALUES(?,?,?,?)",
		session.ID, now.UnixMilli(), now.UnixMilli(), device.label())
	if err == nil && session.browser() {
		err = storeBrowserDevice(ctx, tx, session.ID, now.UnixMilli(), device)
	}
	return session, token, err
}

func setAppCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: appCookie, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (s *Server) appLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.origin {
		fail(w, http.StatusForbidden, "same-origin request required")
		return
	}
	var input struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !readRequest(w, r, &input) {
		return
	}
	credential := input.Password
	if input.Token != "" {
		if input.Password != "" {
			fail(w, http.StatusBadRequest, "请提供一个登录凭据")
			return
		}
		credential = input.Token
	}
	if !s.beginAdminVerification(w) {
		return
	}
	defer s.credentialAuth.lock.Unlock()
	if !s.verifyAdminCredential(w, r, credential, true, http.StatusUnauthorized) {
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM app_sessions WHERE expires_at>0 AND expires_at<=?", time.Now().UnixMilli()); err != nil {
		internalError(w, err)
		return
	}
	if err := replaceBrowserSession(ctx, tx, r, "web"); err != nil {
		internalError(w, err)
		return
	}
	session, token, err := createAppSession(ctx, tx, "web", false, r.Header)
	if err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	setAppCookie(w, token, browserCookieAge)
	write(w, http.StatusCreated, session)
}

func (s *Server) appPair(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Code   string `json:"code"`
		Client string `json:"client"`
	}
	if !readRequest(w, r, &input) {
		return
	}
	origin := r.Header.Get("Origin")
	mobile := isMobileWeb(r)
	client, kind := input.Client, "link"
	switch input.Client {
	case "web":
		if origin != s.appOrigin(r) {
			fail(w, http.StatusForbidden, "same-origin request required")
			return
		}
		if mobile {
			client, kind = mobileWebClient, mobileLinkGrant
		}
	case "ios", "android":
		if origin != "" && origin != s.appOrigin(r) {
			fail(w, http.StatusForbidden, "unexpected request origin")
			return
		}
		if mobile {
			kind = mobileAppLinkGrant
		}
	default:
		fail(w, http.StatusBadRequest, "unsupported app platform")
		return
	}
	if !validSecret(input.Code) {
		fail(w, http.StatusUnauthorized, "invalid or expired link code")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	hash := sha256.Sum256([]byte(input.Code))
	_, err = useAppGrant(ctx, tx, hash, kind, "")
	if kind == mobileLinkGrant && errors.Is(err, sql.ErrNoRows) {
		// HarmonyOS opens the App QR inside its WebView and uses browser login.
		_, err = useAppGrant(ctx, tx, hash, mobileAppLinkGrant, "")
	}
	if errors.Is(err, sql.ErrNoRows) {
		tx.Rollback()
		s.pairMember(w, r, hash, client)
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if input.Client == "web" {
		if err := replaceBrowserSession(ctx, tx, r, client); err != nil {
			internalError(w, err)
			return
		}
	}
	session, token, err := createAppSession(ctx, tx, client, mobile, r.Header)
	if err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	if input.Client == "web" {
		setAppCookie(w, token, browserCookieAge)
		write(w, http.StatusCreated, session)
		return
	}
	write(w, http.StatusCreated, struct {
		appSession
		Token string `json:"token"`
	}{session, token})
}

func replaceBrowserSession(ctx context.Context, tx *sql.Tx, r *http.Request, client string) error {
	cookie, err := r.Cookie(appCookie)
	if err != nil || !validSecret(cookie.Value) {
		return nil
	}
	hash := sha256.Sum256([]byte(cookie.Value))
	_, err = tx.ExecContext(ctx, "DELETE FROM app_sessions WHERE token_hash=? AND client=?", hash[:], client)
	return err
}

func useAppGrant(ctx context.Context, tx *sql.Tx, hash [32]byte, kind, owner string) (string, error) {
	var session string
	now := time.Now().UnixMilli()
	err := tx.QueryRowContext(ctx, `DELETE FROM app_grants WHERE hash=? AND kind=? AND expires_at>?
		AND (?='' OR session_id=?)
		AND EXISTS(SELECT 1 FROM app_sessions s WHERE s.id=app_grants.session_id AND (s.expires_at=0 OR s.expires_at>?))
		RETURNING session_id`, hash[:], kind, now, owner, owner, now).Scan(&session)
	return session, err
}

func (s *Server) recordAppActivity(r *http.Request, session appSession) error {
	now := time.Now().UnixMilli()
	cutoff := now - appActivityInterval.Milliseconds()
	refreshBrowserDevice := session.browser() && (!session.HasBrowserDevice || r.URL.Path == "/v1/app/me")
	if session.LastActiveAt > cutoff && !refreshBrowserDevice {
		return nil
	}
	var device browserDevice
	if session.browser() {
		device = detectBrowserDevice(r.Header)
	}
	// Concurrent dashboard reads for one login should not queue duplicate writes.
	if _, busy := s.activity.LoadOrStore(session.ID, true); busy {
		return nil
	}
	store := func(parent context.Context) error {
		defer s.activity.Delete(session.ID)
		ctx, cancel := context.WithTimeout(parent, 250*time.Millisecond)
		defer cancel()
		tx, finish, err := s.beginSQLiteWrite(ctx, "app_activity")
		if err != nil {
			return err
		}
		defer finish()
		// Older Hubs updated last_opened_at only when checking the app profile.
		// Use the same timestamp so those visits are still visible after updating.
		_, err = tx.ExecContext(ctx, `INSERT INTO app_session_details(session_id,last_opened_at,label)
		SELECT id,?,? FROM app_sessions WHERE id=? AND (expires_at=0 OR expires_at>?)
		ON CONFLICT(session_id) DO UPDATE SET last_opened_at=MAX(app_session_details.last_opened_at,excluded.last_opened_at),
		label=COALESCE(NULLIF(excluded.label,''),app_session_details.label)
		WHERE app_session_details.last_opened_at<=? OR (excluded.label<>'' AND excluded.label<>app_session_details.label)`,
			now, device.label(), session.ID, now, cutoff)
		if err != nil {
			return err
		}
		if session.browser() {
			if err := storeBrowserDevice(ctx, tx, session.ID, now, device); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	// An existing mobile browser can restore its session before the optional
	// activity update finishes. Keep first registration and legacy migration synchronous.
	knownMobile := session.Client == mobileWebClient && session.HasBrowserDevice && session.ExpiresAt == 0
	if session.LastActiveAt != 0 && (!refreshBrowserDevice || knownMobile) && r.Method == "GET" && r.URL.Path != "/v1/app/login-session" && r.URL.Path != "/v1/app/login-sessions" {
		go func() {
			if err := store(context.Background()); err != nil && !errors.Is(err, context.DeadlineExceeded) {
				log.Printf("record app activity: %v", err)
			}
		}()
		return nil
	}
	return store(r.Context())
}

func (s *Server) appMe(w http.ResponseWriter, r *http.Request) {
	session := currentApp(r)
	if session.browser() {
		if session.ExpiresAt != 0 {
			res, err := s.db.ExecContext(r.Context(), "UPDATE app_sessions SET expires_at=0 WHERE id=? AND (expires_at=0 OR expires_at>?)",
				session.ID, time.Now().UnixMilli())
			if err != nil {
				internalError(w, err)
				return
			}
			if count, err := res.RowsAffected(); err != nil || count == 0 {
				fail(w, http.StatusUnauthorized, "sign in required")
				return
			}
			session.ExpiresAt = 0
		}
		// The operator already validated the host-only browser cookie.
		cookie, _ := r.Cookie(appCookie)
		setAppCookie(w, cookie.Value, browserCookieAge)
	}
	replyScope := sha256.Sum256([]byte("reply-outbox\x00" + session.ID))
	workerVersions, latestWorkerVersion := s.publishedWorkerVersions()
	pair := s.clusterProfile()
	if pair != nil && session.Client == mobileWebClient {
		if err := s.reader().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM hub_pair_browser_ready WHERE session_id=?)", session.ID).Scan(&pair.BrowserReady); err != nil {
			internalError(w, err)
			return
		}
	}
	profile := struct {
		appSession
		deviceVersions
		ReplyScope         string                            `json:"replyScope"`
		PushProviders      []string                          `json:"pushProviders"`
		WebPushKey         string                            `json:"webPushKey,omitempty"`
		MobileWebOrigin    string                            `json:"mobileWebOrigin,omitempty"`
		LANPhoneOrigin     string                            `json:"lanPhoneOrigin,omitempty"`
		MacWorkerVersions  []protocol.PublishedWorkerVersion `json:"macWorkerVersions,omitempty"`
		HubPair            *protocol.HubProfile              `json:"hubPair,omitempty"`
		MemberOverview     bool                              `json:"memberOverview,omitempty"`
		Sharing            bool                              `json:"sharing,omitempty"`
		LinkedDispatches   bool                              `json:"linkedDispatches,omitempty"`
		ManagedFollowups   bool                              `json:"managedFollowups,omitempty"`
		PersistentLive     bool                              `json:"persistentLive"`
		Workflows          bool                              `json:"workflows,omitempty"`
		WorkflowAcceptance bool                              `json:"workflowAcceptance,omitempty"`
	}{MemberOverview: true, Sharing: s.sharingPrimary(), appSession: session, deviceVersions: s.deviceVersions(latestWorkerVersion),
		ReplyScope: protocol.Encode(replyScope[:]), PushProviders: s.push.providers(), WebPushKey: s.push.webPublic,
		HubPair: pair, LinkedDispatches: true, ManagedFollowups: true, PersistentLive: true, Workflows: s.workflowsEnabled(),
		WorkflowAcceptance: s.workflowsEnabled()}
	if session.Client == "web" {
		profile.MobileWebOrigin = s.mobileWebOrigin
		if !localOnlyPhoneOrigin(s.origin) {
			profile.LANPhoneOrigin = s.origin
		}
		profile.MacWorkerVersions = workerVersions["darwin"]
	}
	write(w, http.StatusOK, profile)
}

func (s *Server) appLogout(w http.ResponseWriter, r *http.Request) {
	session := currentApp(r)
	if _, err := s.db.ExecContext(r.Context(), "DELETE FROM app_sessions WHERE id=?", session.ID); err != nil {
		internalError(w, err)
		return
	}
	if session.browser() {
		setAppCookie(w, "", -1)
	}
	s.closeAppStreams(session.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) revokeAppSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.HasPrefix(id, "member-") {
		s.revokeMemberLogin(w, r, id)
		return
	}
	if current, ok := r.Context().Value(appSessionKey{}).(appSession); ok && id == current.ID {
		fail(w, http.StatusConflict, "请用「退出登录」结束当前会话")
		return
	}
	result, err := s.db.ExecContext(r.Context(), "DELETE FROM app_sessions WHERE id=?", id)
	if err != nil {
		internalError(w, err)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if count == 0 {
		fail(w, http.StatusNotFound, "app session not found")
		return
	}
	s.closeAppStreams(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) appLinkCode(w http.ResponseWriter, r *http.Request) {
	if currentApp(r).Client != "web" {
		fail(w, http.StatusForbidden, "create link codes in the Web console")
		return
	}
	origin, kind := s.origin, "link"
	target := r.URL.Query().Get("target")
	switch target {
	case "", "lan-web":
	case "mobile-app":
		if s.mobileWebOrigin != "" {
			origin, kind = s.mobileWebOrigin, mobileAppLinkGrant
		}
	case mobileWebClient:
		if s.mobileWebOrigin == "" {
			fail(w, http.StatusNotFound, "mobile Web is not configured")
			return
		}
		origin, kind = s.mobileWebOrigin, mobileLinkGrant
	default:
		fail(w, http.StatusBadRequest, "unsupported link target")
		return
	}
	if target != "" && kind == "link" && localOnlyPhoneOrigin(origin) {
		fail(w, http.StatusBadRequest, "当前地址只能在本机打开。请在 Hub 配置手机可访问的 HTTPS 地址。")
		return
	}
	code, expiry, err := s.createAppGrant(r.Context(), currentApp(r).ID, kind, linkTTL)
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusCreated, map[string]any{"code": code, "origin": origin, "expiresAt": expiry})
}

func (s *Server) appLiveTicket(w http.ResponseWriter, r *http.Request) {
	kind := "live"
	if isMobileWeb(r) {
		kind = mobileLiveGrant
		if currentApp(r).native() {
			kind = mobileNativeLiveGrant
		}
	}
	code, _, err := s.createAppGrant(r.Context(), currentApp(r).ID, kind, liveTTL)
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusCreated, map[string]string{"ticket": code})
}

func (s *Server) createAppGrant(ctx context.Context, session, kind string, ttl time.Duration) (string, int64, error) {
	token := protocol.Token()
	hash := sha256.Sum256([]byte(token))
	expiry := time.Now().Add(ttl).UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM app_grants WHERE expires_at<=?", time.Now().UnixMilli()); err != nil {
		return "", 0, err
	}
	if kind == "link" || kind == mobileLinkGrant || kind == mobileAppLinkGrant || kind == loginManagementGrant {
		if _, err := tx.ExecContext(ctx, "DELETE FROM app_grants WHERE session_id=? AND kind=?", session, kind); err != nil {
			return "", 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO app_grants(hash,kind,session_id,expires_at) VALUES(?,?,?,?)", hash[:], kind, session, expiry); err != nil {
		return "", 0, err
	}
	return token, expiry, tx.Commit()
}
