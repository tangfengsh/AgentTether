package hub

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"agenttether/internal/protocol"
	webpush "github.com/SherClockHolmes/webpush-go"
)

const pushSchema = `
CREATE TABLE IF NOT EXISTS app_push_registrations (
	id INTEGER PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES app_sessions(id) ON DELETE CASCADE,
	provider TEXT NOT NULL,
	address TEXT NOT NULL,
	p256dh TEXT NOT NULL DEFAULT '',
	auth TEXT NOT NULL DEFAULT '',
	UNIQUE(provider,address),
	UNIQUE(session_id,provider)
);
CREATE TABLE IF NOT EXISTS app_push_queue (
	id INTEGER PRIMARY KEY,
	registration_id INTEGER NOT NULL REFERENCES app_push_registrations(id) ON DELETE CASCADE,
	payload TEXT NOT NULL,
	due_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS app_push_due ON app_push_queue(due_at,id);
`

type PushOptions struct {
	Expo                  bool
	ExpoAccessToken       string
	WebPublic             string
	WebPrivate            string
	WebContact            string
	HarmonyProject        string
	HarmonyServiceAccount string
	HarmonyCategory       string
	HarmonyTest           bool
}

type pushConfig struct {
	expo       bool
	expoAccess string
	webPublic  string
	webPrivate string
	webContact string
	harmony    *harmonyPush
	client     *http.Client
}

type harmonyPush struct {
	project  string
	keyID    string
	issuer   string
	key      *rsa.PrivateKey
	category string
	test     bool
}

func (s *Server) ConfigurePush(options PushOptions) error {
	config := pushConfig{expo: options.Expo, expoAccess: options.ExpoAccessToken,
		webPublic: options.WebPublic, webPrivate: options.WebPrivate, webContact: options.WebContact,
		client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
	if options.WebPublic != "" || options.WebPrivate != "" || options.WebContact != "" {
		public, pubErr := protocol.Decode(options.WebPublic)
		private, keyErr := protocol.Decode(options.WebPrivate)
		key, scalarErr := ecdh.P256().NewPrivateKey(private)
		if pubErr != nil || keyErr != nil || scalarErr != nil || !bytes.Equal(key.PublicKey().Bytes(), public) ||
			(!strings.HasPrefix(options.WebContact, "mailto:") && !strings.HasPrefix(options.WebContact, "https://")) {
			return errors.New("set a matching VAPID key pair and a Web Push contact")
		}
	}
	if options.HarmonyProject != "" || options.HarmonyServiceAccount != "" || options.HarmonyCategory != "" || options.HarmonyTest {
		if !protocol.ValidID(options.HarmonyProject) || !protocol.ValidID(options.HarmonyCategory) || options.HarmonyServiceAccount == "" {
			return errors.New("set the HarmonyOS project ID, notification category, and service-account key file")
		}
		content, err := os.ReadFile(options.HarmonyServiceAccount)
		if err != nil {
			return fmt.Errorf("open HarmonyOS service-account key: %w", err)
		}
		var account struct {
			KeyID      string `json:"key_id"`
			PrivateKey string `json:"private_key"`
			SubAccount string `json:"sub_account"`
		}
		if err := json.Unmarshal(content, &account); err != nil || account.KeyID == "" || account.SubAccount == "" {
			return errors.New("invalid HarmonyOS service-account file")
		}
		block, _ := pem.Decode([]byte(account.PrivateKey))
		if block == nil {
			return errors.New("invalid HarmonyOS service-account PEM")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		key, ok := parsed.(*rsa.PrivateKey)
		if err != nil || !ok || key.N.BitLen() < 2048 {
			return errors.New("HarmonyOS Push Kit requires a PKCS8 RSA private key of at least 2048 bits")
		}
		config.harmony = &harmonyPush{options.HarmonyProject, account.KeyID, account.SubAccount, key, options.HarmonyCategory, options.HarmonyTest}
	}
	s.push = config
	return nil
}

func GenerateWebPushKeys() (private, public string, err error) {
	return webpush.GenerateVAPIDKeys()
}

func (p pushConfig) providers() []string {
	values := []string{}
	if p.expo {
		values = append(values, "expo")
	}
	if p.webPublic != "" {
		values = append(values, "web")
	}
	if p.harmony != nil {
		values = append(values, "harmony")
	}
	return values
}

func (p pushConfig) enabled(provider string) bool {
	switch provider {
	case "expo":
		return p.expo
	case "web":
		return p.webPublic != ""
	case "harmony":
		return p.harmony != nil
	default:
		return false
	}
}

type registration struct {
	Provider string `json:"provider"`
	Address  string `json:"address"`
	Key      string `json:"key,omitempty"`
	Auth     string `json:"auth,omitempty"`
}

var (
	expoAddress    = regexp.MustCompile(`^(ExponentPushToken|ExpoPushToken)\[[A-Za-z0-9_-]{8,128}\]$`)
	harmonyAddress = regexp.MustCompile(`^[A-Za-z0-9_./=+:-]{32,512}$`)
)

func validRegistration(r registration, client string) bool {
	browser := client == "web" || client == mobileWebClient
	switch r.Provider {
	case "expo":
		return (client == "ios" || client == "android") && expoAddress.MatchString(r.Address) && r.Key == "" && r.Auth == ""
	case "harmony":
		return browser && harmonyAddress.MatchString(r.Address) && r.Key == "" && r.Auth == ""
	case "web":
		k, keyErr := protocol.Decode(r.Key)
		a, authErr := protocol.Decode(r.Auth)
		return browser && allowedWebEndpoint(r.Address) && keyErr == nil && authErr == nil && len(k) == 65 && k[0] == 4 && len(a) == 16
	}
	return false
}

func allowedWebEndpoint(address string) bool {
	if len(address) > 2048 {
		return false
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.Path == "" ||
		(u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Push registrations are user-supplied. Keep the outbound request on known
	// browser push services, without following redirects to other hosts.
	return host == "fcm.googleapis.com" || host == "updates.push.services.mozilla.com" ||
		host == "web.push.apple.com" || strings.HasSuffix(host, ".web.push.apple.com") || strings.HasSuffix(host, ".notify.windows.com")
}

func (s *Server) registerNotification(w http.ResponseWriter, r *http.Request) {
	var input registration
	if !readRequest(w, r, &input) {
		return
	}
	session := currentApp(r)
	if !s.push.enabled(input.Provider) || !validRegistration(input, session.Client) {
		fail(w, http.StatusBadRequest, "invalid or unavailable notification registration")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM share_push WHERE provider=? AND address=?", input.Provider, input.Address); err != nil {
		internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM app_push_registrations
		WHERE provider=? AND ((session_id=? AND address<>?) OR (address=? AND session_id<>?))`,
		input.Provider, session.ID, input.Address, input.Address, session.ID); err != nil {
		internalError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_push_registrations(session_id,provider,address,p256dh,auth) VALUES(?,?,?,?,?)
		ON CONFLICT(provider,address) DO UPDATE SET p256dh=excluded.p256dh,auth=excluded.auth`,
		session.ID, input.Provider, input.Address, input.Key, input.Auth); err != nil {
		internalError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeNotification(w http.ResponseWriter, r *http.Request) {
	if _, err := s.db.ExecContext(r.Context(), "DELETE FROM app_push_registrations WHERE session_id=? AND provider=?",
		currentApp(r).ID, r.PathValue("provider")); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type pushMessage struct {
	Category string    `json:"category,omitempty"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	Data     pushRoute `json:"data"`
}

type pushRoute struct {
	HubScope   string `json:"hubScope,omitempty"`
	SessionID  string `json:"sessionId"`
	ApprovalID string `json:"approvalId,omitempty"`
}

func enqueuePush(ctx context.Context, tx *sql.Tx, e protocol.Event, sessionID string) error {
	now := time.Now()
	expires := now.Add(time.Hour).UnixMilli()
	msg := pushMessage{Category: e.Kind, Title: "AgentTether", Data: pushRoute{SessionID: sessionID}}
	switch e.Kind {
	case "approval":
		msg.Body = "有一项操作等待审批"
		if len(e.Questions) != 0 {
			if e.CreatedAt < now.Add(-2*time.Minute).UnixMilli() {
				return nil
			}
			msg.Category = "question"
			msg.Body = "Agent 有问题等你回答"
		}
		msg.Data.ApprovalID = e.ApprovalID
		expires = e.ExpiresAt
	case "completed":
		msg.Body = "一项任务已完成"
	case "failed":
		msg.Body = "一项任务执行失败"
	default:
		return nil
	}
	if expires <= now.UnixMilli() || (e.Kind != "approval" && e.CreatedAt < now.Add(-time.Hour).UnixMilli()) {
		return nil
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if protocol.MemberTask(e.TaskID) {
		_, err = tx.ExecContext(ctx, `INSERT INTO share_queue(registration,payload,due,expires)
 SELECT p.id,?,?,? FROM share_push p JOIN share_logins l ON l.digest=p.digest JOIN share_tasks a ON a.member=l.member JOIN share_members m ON m.id=a.member AND m.revision=a.revision WHERE a.task=? AND l.expires>?`, string(body), now.UnixMilli(), expires, e.TaskID, now.UnixMilli())
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO app_push_queue(registration_id,payload,due_at,expires_at)
		SELECT r.id,?,?,? FROM app_push_registrations r JOIN app_sessions s ON s.id=r.session_id
		WHERE (s.expires_at=0 OR s.expires_at>?)
		AND (NOT ? OR EXISTS (SELECT 1 FROM app_space_views v WHERE v.session_id = s.id
		  AND json_extract(v.notifications,'$."event-local"')='on'))`,
		string(body), now.UnixMilli(), expires, now.UnixMilli(),
		strings.HasPrefix(sessionID, "s-") && (e.Kind == "completed" || e.Kind == "failed"))
	return err
}

func (s *Server) RunPush(ctx context.Context) {
	if len(s.push.providers()) == 0 {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.sharingPrimary() {
				now := time.Now().UnixMilli()
				if _, err := s.db.ExecContext(ctx, "DELETE FROM share_queue WHERE expires<=? OR registration IN (SELECT p.id FROM share_push p JOIN share_logins l ON l.digest=p.digest WHERE l.expires<=?)", now, now); err != nil && ctx.Err() == nil {
					log.Printf("member notification cleanup: %v", err)
				}
			}
			for range 20 {
				memberFound, err := s.deliverMemberPush(ctx)
				if err != nil {
					if ctx.Err() == nil {
						log.Printf("member notifications: %v", err)
					}
					break
				}
				found, err := s.deliverPush(ctx)
				if err != nil {
					if ctx.Err() == nil {
						log.Printf("notification queue: %v", err)
					}
					break
				}
				if !found && !memberFound {
					break
				}
			}
		}
	}
}

func (s *Server) deliverPush(ctx context.Context) (bool, error) {
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM app_push_queue WHERE expires_at <= ? OR registration_id IN
		(SELECT r.id FROM app_push_registrations r JOIN app_sessions a ON a.id=r.session_id WHERE a.expires_at<>0 AND a.expires_at<=?)`,
		now.UnixMilli(), now.UnixMilli()); err != nil {
		return false, err
	}
	var id, registrationID int64
	var attempts int
	var stored string
	var loginID string
	var r registration
	err := s.db.QueryRowContext(ctx, `SELECT q.id,r.id,q.payload,q.attempts,r.provider,r.address,r.p256dh,r.auth,r.session_id
		FROM app_push_queue q JOIN app_push_registrations r ON r.id=q.registration_id WHERE q.due_at<=? ORDER BY q.id LIMIT 1`,
		now.UnixMilli()).Scan(&id, &registrationID, &stored, &attempts, &r.Provider, &r.Address, &r.Key, &r.Auth, &loginID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var msg pushMessage
	if err := json.Unmarshal([]byte(stored), &msg); err != nil {
		return false, err
	}
	muted, err := s.spacePushMuted(ctx, loginID, msg.Data.SessionID, msg.Category)
	if err != nil {
		return false, err
	}
	if muted {
		_, err = s.db.ExecContext(ctx, "DELETE FROM app_push_queue WHERE id=?", id)
		return true, err
	}
	if msg.Data.ApprovalID != "" {
		var pending bool
		if taskID, managed := strings.CutPrefix(msg.Data.SessionID, "t-"); managed {
			err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_approvals WHERE task_id=? AND id=? AND state='pending' AND expires_at>?)`,
				taskID, msg.Data.ApprovalID, now.UnixMilli()).Scan(&pending)
		} else {
			err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM observed_approvals WHERE session_id=? AND id=? AND expires_at>?)`,
				msg.Data.SessionID, msg.Data.ApprovalID, now.UnixMilli()).Scan(&pending)
		}
		if err != nil {
			return false, err
		}
		if !pending {
			_, err = s.db.ExecContext(ctx, "DELETE FROM app_push_queue WHERE id=?", id)
			return true, err
		}
	}
	result := pushDrop
	if s.push.enabled(r.Provider) {
		if r.Provider == "expo" {
			scope := sha256.Sum256([]byte("reply-outbox\x00" + loginID))
			msg.Data.HubScope = protocol.Encode(scope[:])
		}
		result = s.push.send(ctx, r, msg)
	}
	switch {
	case result == pushUnregistered:
		_, err = s.db.ExecContext(ctx, "DELETE FROM app_push_registrations WHERE id=?", registrationID)
	case result == pushRetry && attempts < 4:
		_, err = s.db.ExecContext(ctx, "UPDATE app_push_queue SET attempts=attempts+1,due_at=? WHERE id=?",
			time.Now().Add(time.Duration(5<<attempts)*time.Second).UnixMilli(), id)
	default:
		_, err = s.db.ExecContext(ctx, "DELETE FROM app_push_queue WHERE id=?", id)
	}
	return true, err
}

type pushResult uint8

const (
	pushSent pushResult = iota
	pushDrop
	pushRetry
	pushUnregistered
)

func (p pushConfig) send(ctx context.Context, r registration, msg pushMessage) pushResult {
	msg.Category = "" // Internal routing metadata is not needed by the provider.
	switch r.Provider {
	case "expo":
		return p.sendExpo(ctx, r.Address, msg)
	case "web":
		if !allowedWebEndpoint(r.Address) {
			return pushDrop
		}
		data, err := json.Marshal(msg)
		if err != nil {
			return pushDrop
		}
		sub := &webpush.Subscription{Endpoint: r.Address, Keys: webpush.Keys{P256dh: r.Key, Auth: r.Auth}}
		response, err := webpush.SendNotificationWithContext(ctx, data, sub, &webpush.Options{
			Subscriber: strings.TrimPrefix(p.webContact, "mailto:"), VAPIDPublicKey: p.webPublic, VAPIDPrivateKey: p.webPrivate,
			TTL: 120, HTTPClient: p.client,
		})
		if err != nil {
			return pushRetry
		}
		defer response.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		if response.StatusCode == http.StatusGone || response.StatusCode == http.StatusNotFound {
			return pushUnregistered
		}
		return pushStatus(response.StatusCode)
	case "harmony":
		return p.sendHarmony(ctx, r.Address, msg)
	default:
		return pushDrop
	}
}

func (p pushConfig) sendExpo(ctx context.Context, address string, msg pushMessage) pushResult {
	body := map[string]any{"to": address, "title": msg.Title, "body": msg.Body, "data": msg.Data, "channelId": "agenttether", "sound": "default"}
	if msg.Data.ApprovalID != "" {
		body["ttl"] = 120
	}
	headers := map[string]string{}
	if p.expoAccess != "" {
		headers["Authorization"] = "Bearer " + p.expoAccess
	}
	code, data, err := p.post(ctx, "https://exp.host/--/api/v2/push/send", headers, body)
	if err != nil {
		return pushRetry
	}
	if result := pushStatus(code); result != pushSent {
		return result
	}
	var ticket struct {
		Data struct {
			Status  string `json:"status"`
			Details struct {
				Error string `json:"error"`
			} `json:"details"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &ticket) != nil {
		return pushRetry
	}
	switch ticket.Data.Details.Error {
	case "DeviceNotRegistered":
		return pushUnregistered
	case "MessageRateExceeded":
		return pushRetry
	}
	if ticket.Data.Status == "ok" {
		return pushSent
	}
	return pushDrop
}

func (p pushConfig) sendHarmony(ctx context.Context, address string, msg pushMessage) pushResult {
	jwt, err := p.harmony.jwt(time.Now())
	if err != nil {
		return pushDrop
	}
	body := map[string]any{
		"payload": map[string]any{"notification": map[string]any{
			"category": p.harmony.category, "title": msg.Title, "body": msg.Body,
			"clickAction": map[string]any{"actionType": 0, "data": msg.Data},
		}},
		"target":      map[string]any{"token": []string{address}},
		"pushOptions": map[string]any{"testMessage": p.harmony.test, "ttl": 120},
	}
	endpoint := "https://push-api.cloud.huawei.com/v3/" + p.harmony.project + "/messages:send"
	code, data, err := p.post(ctx, endpoint, map[string]string{"Authorization": "Bearer " + jwt, "push-type": "0"}, body)
	if err != nil {
		return pushRetry
	}
	if result := pushStatus(code); result != pushSent {
		return result
	}
	var reply struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return pushRetry
	}
	if reply.Code == "80000000" || reply.Code == "0" {
		return pushSent
	}
	return pushDrop
}

func (p *harmonyPush) jwt(now time.Time) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "PS256", "typ": "JWT", "kid": p.keyID})
	payload, _ := json.Marshal(map[string]any{
		"iss": p.issuer, "aud": "https://oauth-login.cloud.huawei.com/oauth2/v3/token",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	})
	unsigned := protocol.Encode(header) + "." + protocol.Encode(payload)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPSS(rand.Reader, p.key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		return "", err
	}
	return unsigned + "." + protocol.Encode(sig), nil
}

func (p pushConfig) post(ctx context.Context, endpoint string, headers map[string]string, value any) (int, []byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	response, err := p.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	return response.StatusCode, data, err
}

func pushStatus(code int) pushResult {
	switch {
	case code >= 200 && code < 300:
		return pushSent
	case code == 429 || code >= 500:
		return pushRetry
	default:
		return pushDrop
	}
}
