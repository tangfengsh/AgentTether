package worker

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/zalando/go-keyring"
)

func TestProjectAuthorization(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "project")
	outside := filepath.Join(dir, "outside")
	for _, path := range []string{real, outside} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var cfg Config
	if err := cfg.AddProject("repo", "Repository", real); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddProject("REPO", "Duplicate", outside); err == nil {
		t.Fatal("accepted a duplicate project ID")
	}
	if _, err := cfg.ResolveProject("unapproved"); err == nil {
		t.Fatal("accepted an unknown project")
	}
	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, real); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := cfg.ResolveProject("repo"); err == nil {
		t.Fatal("accepted a project redirected outside its authorized path")
	}
	if len(cfg.availableProjects()) != 0 {
		t.Fatal("reported an unavailable project")
	}
}

func TestDefaultWorkspaceIsProvisionedAndRejectsRedirects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	root, err := defaultWorkspace(path)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(root) != "workspace" {
		t.Fatal("unexpected default workspace")
	}
	if next, err := defaultWorkspace(path); err != nil || next != root {
		t.Fatalf("the workspace changed on reuse: %v", err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := defaultWorkspace(path); err == nil {
		t.Fatal("accepted a redirected default workspace")
	}
}

func TestPairingProjectsAndPresence(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native worker platforms only")
	}
	realKeyring := os.Getenv("AGENTTETHER_TEST_SYSTEM_KEYRING") == "1"
	if !realKeyring {
		keyring.MockInit()
	}
	server := httptest.NewUnstartedServer(nil)
	origin := "https://" + server.Listener.Addr().String()
	admin := protocol.Token()
	database := filepath.Join(t.TempDir(), "hub.db")
	h, err := hub.New(database, origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	server.Config.Handler = h.Handler()
	server.StartTLS()
	defer server.Close()

	path := filepath.Join(t.TempDir(), "worker.json")
	code := newPairingCode(t, server, admin)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The default Worker trust store must reject this transient test certificate.
	if err := Pair(ctx, path, server.URL, code, "test worker", ""); err == nil {
		t.Fatal("accepted an untrusted Hub certificate")
	}
	previousClient := httpClient
	trustedClient := *server.Client()
	trustedClient.CheckRedirect = previousClient.CheckRedirect
	httpClient = &trustedClient
	defer func() { httpClient = previousClient }()
	if err := Pair(ctx, path, server.URL, code, "test worker", ""); err != nil {
		t.Fatal(err)
	}
	replayConfig := filepath.Join(t.TempDir(), "replayed.json")
	if err := Pair(ctx, replayConfig, server.URL, code, "second worker", ""); err == nil {
		t.Fatal("accepted a reused pairing code")
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if realKeyring {
		t.Cleanup(func() {
			_ = keyring.Delete(keyService, cfg.DeviceID)
			if replay, err := Load(replayConfig); err == nil {
				_ = keyring.Delete(keyService, replay.DeviceID)
			}
		})
	}
	projectPath := t.TempDir()
	if err := cfg.AddProject("work", "Work", projectPath); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	key, err := loadKey(cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	verifyChallengeReplayRejection(t, ctx, server, cfg.DeviceID, key)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- Run(runCtx, path) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	device := waitDevice(t, ctx, server, admin, func(d protocol.Device) bool { return d.Online })
	if device.ID != cfg.DeviceID || len(device.Projects) != 2 || device.Projects[0].ID != "work" ||
		device.Projects[1].ID != protocol.DefaultWorkspaceID || device.LastSeen == 0 || device.WorkerVersion != protocol.ReleaseVersion {
		t.Fatalf("unexpected online device: %+v", device)
	}
	body := adminCall(t, server, admin, http.MethodGet, "/v1/admin/devices", http.StatusOK)
	if strings.Contains(string(body), projectPath) {
		t.Fatal("Hub leaked the local project path")
	}
	// A local grant change is published on an existing connection.
	if !cfg.RemoveProject("work") {
		t.Fatal("project did not exist in config")
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	waitDevice(t, ctx, server, admin, func(d protocol.Device) bool {
		return d.Online && len(d.Projects) == 1 && d.Projects[0].ID == protocol.DefaultWorkspaceID && d.LastSeen > device.LastSeen
	})
	adminCall(t, server, "", http.MethodGet, "/v1/admin/devices", http.StatusUnauthorized)
	adminCall(t, server, admin, http.MethodDelete, "/v1/admin/devices/"+cfg.DeviceID, http.StatusNoContent)
	waitDevice(t, ctx, server, admin, func(d protocol.Device) bool { return d.Revoked && !d.Online })
	_, err = connect(ctx, path, cfg, key, httpClient, nil)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected revoked device rejection, got %v", err)
	}
	reopened, err := hub.New(database, origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	request := httptest.NewRequest(http.MethodGet, "/v1/admin/devices", nil)
	request.Header.Set("Authorization", "Bearer "+admin)
	result := httptest.NewRecorder()
	reopened.Handler().ServeHTTP(result, request)
	var devices []protocol.Device
	if err := json.Unmarshal(result.Body.Bytes(), &devices); err != nil || len(devices) != 1 || !devices[0].Revoked {
		t.Fatalf("device revocation was not persisted: %s", result.Body)
	}
}

func verifyChallengeReplayRejection(t *testing.T, ctx context.Context, server *httptest.Server, id string, key ed25519.PrivateKey) {
	t.Helper()
	dial := func() (*websocket.Conn, protocol.Message) {
		t.Helper()
		url := "wss" + strings.TrimPrefix(server.URL, "https") + "/v1/workers/connect"
		conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: server.Client()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		var challenge protocol.Message
		if err := wsjson.Read(ctx, conn, &challenge); err != nil {
			t.Fatal(err)
		}
		return conn, challenge
	}
	first, challenge := dial()
	auth := protocol.Message{Type: "authenticate", Version: protocol.Version, DeviceID: id,
		Signature: protocol.Encode(ed25519.Sign(key, protocol.Proof("connect", server.URL, id, challenge.Nonce)))}
	if err := wsjson.Write(ctx, first, auth); err != nil {
		t.Fatal(err)
	}
	if err := expectMessage(ctx, first, "ready"); err != nil {
		t.Fatal(err)
	}
	_ = first.CloseNow()
	second, _ := dial()
	if err := wsjson.Write(ctx, second, auth); err != nil {
		t.Fatal(err)
	}
	if err := expectMessage(ctx, second, "ready"); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("expected replay to be rejected, got %v", err)
	}
}

func newPairingCode(t *testing.T, server *httptest.Server, admin string) string {
	t.Helper()
	body := adminCall(t, server, admin, http.MethodPost, "/v1/admin/pairing-codes", http.StatusCreated)
	var reply struct{ Code string }
	if err := json.Unmarshal(body, &reply); err != nil || reply.Code == "" {
		t.Fatalf("invalid pairing response: %s", body)
	}
	return reply.Code
}

func adminCall(t *testing.T, server *httptest.Server, admin, method, path string, status int) []byte {
	t.Helper()
	req, err := http.NewRequest(method, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+admin)
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != status {
		t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, path, res.StatusCode, status, body)
	}
	return body
}

func waitDevice(t *testing.T, ctx context.Context, server *httptest.Server, admin string, want func(protocol.Device) bool) protocol.Device {
	t.Helper()
	var latest []protocol.Device
	for {
		body := adminCall(t, server, admin, http.MethodGet, "/v1/admin/devices", http.StatusOK)
		if err := json.Unmarshal(body, &latest); err != nil {
			t.Fatal(err)
		}
		for _, device := range latest {
			if want(device) {
				return device
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("condition not met: %+v", latest)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestHubCertificateUsesDedicatedTLSRoots(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
	client, err := hubClient(certificate)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	resp, err := client.Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	transport := client.Transport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, s.Listener.Addr().String())
	}
	other := &http.Client{Transport: transport, Timeout: time.Second}
	defer other.CloseIdleConnections()
	resp, err = other.Get("https://unrelated-agenttether.example.test")
	if err == nil {
		resp.Body.Close()
		t.Fatal("accepted the certificate for an unrelated hostname")
	}
	if _, err := hubClient(certificate + certificate); err == nil {
		t.Fatal("accepted a multi-certificate bundle instead of a single trust anchor")
	}
}
