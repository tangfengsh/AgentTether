package worker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/zalando/go-keyring"
)

const keyService = "AgentTether Worker"

var httpClient = &http.Client{
	Timeout: 12 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// hubClient limits the optional trust anchor to this worker connection.
func hubClient(certificate string) (*http.Client, error) {
	if certificate == "" {
		return httpClient, nil
	}
	block, rest := pem.Decode([]byte(strings.TrimSpace(certificate)))
	if block == nil || block.Type != "CERTIFICATE" || strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("expected one PEM-encoded Hub certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse Hub certificate: %w", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	client := *httpClient
	client.Transport = transport
	return &client, nil
}

func Pair(ctx context.Context, path, hubURL, code, name, certificate string) error {
	return pair(ctx, path, name, protocol.WorkerInvite{Hub: hubURL, Code: code, Certificate: certificate}, false)
}

func PairWithInvite(ctx context.Context, path, name, invitation string) error {
	invite, err := protocol.ParseWorkerInvite(invitation, time.Now().Unix())
	if err != nil {
		return err
	}
	return pair(ctx, path, name, invite, true)
}

func pair(ctx context.Context, path, name string, invite protocol.WorkerInvite, probe bool) error {
	hubURL, code, certificate := invite.Hub, invite.Code, invite.Certificate
	hubURL, err := protocol.Origin(hubURL)
	if err != nil {
		return err
	}
	if !protocol.ValidWorkerOS(runtime.GOOS) {
		return errors.New("worker pairing is supported on Windows, macOS and Linux")
	}
	rawCode, err := protocol.Decode(code)
	if err != nil || len(rawCode) != 32 || !protocol.ValidName(name) {
		return errors.New("invalid pairing code or device name")
	}
	cfg, configErr := Load(path)
	if configErr == nil {
		if cfg.Hub != hubURL {
			return errors.New("config is already bound to another Hub; use a separate config")
		}
		if certificate == "" {
			certificate = cfg.HubCertificate
		}
		if cfg.HubCertificate != "" && strings.TrimSpace(certificate) != strings.TrimSpace(cfg.HubCertificate) {
			return errors.New("config is already bound to a different Hub certificate")
		}
	} else if !errors.Is(configErr, os.ErrNotExist) {
		return configErr
	}
	certificate = strings.TrimSpace(certificate)
	router, client, err := newWorkerRouter(hubURL, certificate)
	if err != nil {
		return err
	}
	defer router.CloseIdleConnections()
	if probe {
		if err := pickEnrollmentRoute(ctx, router, client, invite); err != nil {
			return err
		}
	}
	var key ed25519.PrivateKey
	if errors.Is(configErr, os.ErrNotExist) {
		pub, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		key = private
		cfg = Config{Hub: hubURL, HubCertificate: certificate, DeviceID: protocol.DeviceID(pub), Projects: []Workspace{}}
		if err := keyring.Set(keyService, cfg.DeviceID, protocol.Encode(key.Seed())); err != nil {
			return fmt.Errorf("save device identity in system credential store: %w", err)
		}
		if err := Save(path, cfg); err != nil {
			_ = keyring.Delete(keyService, cfg.DeviceID)
			return err
		}
		if invite.HubPair != nil {
			if err := rememberEnrollmentRoutes(path, cfg, invite); err != nil {
				return err
			}
		}
	} else {
		key, err = loadKey(cfg.DeviceID)
		if err != nil {
			return err
		}
	}
	payload := protocol.Enrollment{
		Code: code, Name: name, Platform: runtime.GOOS,
		PublicKey: protocol.Encode(key.Public().(ed25519.PublicKey)),
		Signature: protocol.Encode(ed25519.Sign(key, protocol.Proof("enroll", hubURL, cfg.DeviceID, code))),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/v1/workers/enroll", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("connect to enrollment endpoint: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		return fmt.Errorf("enrollment was refused (HTTP %d)", response.StatusCode)
	}
	var device protocol.Device
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&device); err != nil ||
		device.ID != cfg.DeviceID || device.Revoked {
		return errors.New("invalid enrollment response")
	}
	if cfg.HubCertificate != certificate {
		cfg.HubCertificate = certificate
		if err := Save(path, cfg); err != nil {
			return err
		}
	}
	if probe {
		return rememberEnrollmentRoutes(path, cfg, invite)
	}
	return nil
}

func loadKey(id string) (ed25519.PrivateKey, error) {
	encoded, err := keyring.Get(keyService, id)
	if err != nil {
		return nil, fmt.Errorf("load device identity from system credential store: %w", err)
	}
	seed, err := protocol.Decode(encoded)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid private key in system credential store")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if protocol.DeviceID(key.Public().(ed25519.PublicKey)) != id {
		return nil, errors.New("device identity does not match the configured ID")
	}
	return key, nil
}

func Run(ctx context.Context, path string) error {
	identity, err := Load(path)
	if err != nil {
		return err
	}
	router, client, err := newWorkerRouter(identity.Hub, identity.HubCertificate)
	if err != nil {
		return err
	}
	defer router.CloseIdleConnections()
	unlock, err := runLock(path)
	if err != nil {
		return err
	}
	defer unlock()
	key, err := loadKey(identity.DeviceID)
	if err != nil {
		return err
	}
	box, err := openOutbox(path)
	if err != nil {
		return err
	}
	defer box.db.Close()
	if err := box.recoverReplies(ctx, replyOwner(identity)); err != nil {
		return err
	}
	if err := box.recoverPairTasks(ctx, replyOwner(identity)); err != nil {
		return err
	}
	lifetime, cancel := context.WithCancel(ctx)
	w := &taskWorker{ctx: lifetime, path: path, identity: identity, outbox: box, wake: make(chan struct{}, 1), failures: make(chan string, 1),
		media: attachmentTransport{client: client, key: key}}
	if os.Getenv(supervisedEnv) == "1" {
		publisher, _ := protocol.ParseWorkerReleaseKey(protocol.WorkerReleaseKey)
		w.updater = &workerUpdater{path: path, identity: identity, media: w.media, key: publisher,
			wake: make(chan struct{}, 1), trial: os.Getenv(trialEnv), health: os.Getenv(healthEnv)}
		w.executions.Go(func() { w.updater.run(lifetime) })
	}
	w.executions.Go(w.observe)
	w.executions.Go(w.observeAgentTranscripts)
	w.executions.Go(w.refreshCodexService)
	w.executions.Go(w.refreshClaudeModels)
	w.executions.Go(w.observeDesktopApprovals)
	w.executions.Go(w.runSkillSync)
	defer func() { cancel(); w.executions.Wait() }()
	delay := time.Second
	first := ""
	for ctx.Err() == nil {
		changing := false
		for _, address := range clusterWorkerAddresses(path, identity, first) {
			if err := router.use(address); err != nil {
				log.Printf("Hub route unavailable: %v", err)
				continue
			}
			w.route = address
			connected, err := connect(ctx, path, identity, key, client, w)
			if errors.Is(err, errSwitchHub) {
				first, changing = w.nextHub, true
				break
			}
			if errors.Is(err, errInstallWorkerUpdate) || ctx.Err() != nil {
				return nil
			}
			w.recordServiceConnection(err)
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
				if address.origin == readHubPair(path, identity).HomeWorker {
					continue
				}
				log.Printf("Hub rejected this device; worker stopped: %v", err)
				return nil
			}
			log.Printf("Hub connection via %s closed: %v", address.origin, err)
			if connected {
				delay = time.Second
			}
		}
		if changing {
			delay = time.Second
			continue
		}
		first = ""
		timer := time.NewTimer(delay + time.Duration(rand.Int64N(int64(delay/2))))
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
	return nil
}

func (w *taskWorker) loadConfig() (Config, error) {
	cfg, err := Load(w.path)
	if err != nil {
		return cfg, err
	}
	if cfg.Hub != w.identity.Hub || cfg.DeviceID != w.identity.DeviceID {
		return cfg, errors.New("worker identity changed; restart the worker")
	}
	return cfg, nil
}

func (w *taskWorker) presence(ctx context.Context) ([]protocol.Project, []string, error) {
	cfg, err := w.loadConfig()
	if err != nil {
		return nil, nil, err
	}
	projects, err := w.advertisedProjects(ctx, cfg)
	return projects, availableDispatchAgents(cfg), err
}

func connect(ctx context.Context, path string, cfg Config, key ed25519.PrivateKey, client *http.Client, worker *taskWorker) (bool, error) {
	timeout := 10 * time.Second
	if worker != nil && readHubPair(path, cfg).ID != "" {
		timeout = 3500 * time.Millisecond
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(cfg.Hub, "https")+"/v1/workers/connect",
		&websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(128 << 10)
	var challenge protocol.Message
	if err := wsjson.Read(dialCtx, conn, &challenge); err != nil {
		return false, err
	}
	nonce, err := protocol.Decode(challenge.Nonce)
	if err != nil || len(nonce) != 32 || challenge.Type != "challenge" || challenge.Version != protocol.Version {
		return false, errors.New("invalid Hub challenge")
	}
	var projects []protocol.Project
	var agents []string
	if worker != nil {
		projects, agents, err = worker.presence(dialCtx)
	} else {
		projects = cfg.advertisedProjects(path)
		agents = availableDispatchAgents(cfg)
	}
	if err != nil {
		return false, err
	}
	auth := protocol.Message{Type: "authenticate", Version: protocol.Version, WorkerVersion: protocol.ReleaseVersion, DeviceID: cfg.DeviceID,
		Projects: projects, DispatchAgents: &agents, HubPairCapable: worker != nil, LocalReports: worker != nil, MessageReports: worker != nil,
		LANReports: worker != nil, SessionFiles: worker != nil, MemberCheckoutFiles: worker != nil,
		SessionDiffs: worker != nil, WorkflowTasks: worker != nil, TeamWorkflows: worker != nil, SharedTasks: worker != nil, SharedTurns: worker != nil, SharedStages: worker != nil, TaskModels: worker != nil,
		BotDispatch: worker != nil,
		Signature:   protocol.Encode(ed25519.Sign(key, protocol.Proof("connect", cfg.Hub, cfg.DeviceID, challenge.Nonce)))}
	if err := wsjson.Write(dialCtx, conn, auth); err != nil {
		return false, err
	}
	var ready protocol.Message
	if err := wsjson.Read(dialCtx, conn, &ready); err != nil {
		return false, err
	}
	if ready.Type != "ready" {
		return false, errors.New("expected ready from Hub")
	}
	cancel()
	var switchError error
	if worker != nil {
		switchError = worker.acceptHubPair(ready)
		if switchError != nil && !errors.Is(switchError, errSwitchHub) {
			return true, switchError
		}
	}
	if ready.WorkerEndpoints != nil {
		if err := rememberWorkerEndpoints(path, cfg, *ready.WorkerEndpoints); err != nil {
			log.Print("could not save authenticated Hub routes: ", err)
		}
	}
	if switchError != nil {
		return true, switchError
	}
	log.Printf("online with %d authorized project(s)", len(projects))

	if worker == nil {
		return true, nil
	}
	if worker.updater != nil {
		if worker.updater.trialPending() && !ready.WorkerUpdates {
			return true, errors.New("the Hub cannot confirm the updated Worker")
		}
		if ready.WorkerUpdates {
			worker.updater.wakeCheck()
		}
	}
	return true, worker.serveConnection(ctx, conn, ready)
}

func heartbeat(ctx context.Context, conn *websocket.Conn, projects []protocol.Project, agents []string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, conn, protocol.Message{Type: "heartbeat", Projects: projects, DispatchAgents: &agents}); err != nil {
		return err
	}
	return expectMessage(ctx, conn, "heartbeat_ack")
}

func expectMessage(ctx context.Context, conn *websocket.Conn, expected string) error {
	var response protocol.Message
	if err := wsjson.Read(ctx, conn, &response); err != nil {
		return err
	}
	if response.Type != expected {
		return fmt.Errorf("expected %s from Hub", expected)
	}
	return nil
}
