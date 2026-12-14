package hub

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestBrowserHubPairLauncher(t *testing.T) {
	if os.Getenv("AGENTTETHER_UI_E2E") != "1" {
		t.Skip("opt in to the isolated browser fixture")
	}
	front, err := filepath.Abs("../../frontend")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()

	homeWorker := httptest.NewUnstartedServer(nil)
	defer homeWorker.Close()
	homePhone := httptest.NewUnstartedServer(nil)
	defer homePhone.Close()
	officePhone := httptest.NewUnstartedServer(nil)
	defer officePhone.Close()
	officeAdmin := httptest.NewUnstartedServer(nil)
	defer officeAdmin.Close()
	_, port, err := net.SplitHostPort(homePhone.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, adminPort, err := net.SplitHostPort(officeAdmin.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	officeOrigin := "https://office.localhost:" + adminPort
	officeToken := protocol.Token()
	options := ClusterOptions{Node: protocol.HomeHub, Key: protocol.Token(), WorkerIdentity: officeOrigin,
		HomeWorker: "https://" + homeWorker.Listener.Addr().String(), HomeWeb: "https://localhost:" + port,
		OfficeWeb: "https://" + officePhone.Listener.Addr().String()}
	dir := t.TempDir()
	newNode := func(name, origin, adminToken string) (*Server, http.Handler) {
		t.Helper()
		node, err := New(filepath.Join(dir, name+".db"), origin, adminToken)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = node.Close() })
		if err := node.ConfigureCluster(ctx, options); err != nil {
			t.Fatal(err)
		}
		if err := node.ServeWeb(filepath.Join(front, "dist")); err != nil {
			t.Fatal(err)
		}
		webOrigin := options.HomeWeb
		if options.Node == protocol.OfficeHub {
			webOrigin = options.OfficeWeb
		}
		handler, err := node.EnableMobileWeb(webOrigin)
		if err != nil {
			t.Fatal(err)
		}
		return node, handler
	}

	home, homeHandler := newNode("home", "https://home-private.example.test", protocol.Token())
	var offline atomic.Bool
	homePhone.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/__test/offline" {
			offline.Store(true)
			home.closeAppStreams("")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/__test/online" {
			offline.Store(false)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if offline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		homeHandler.ServeHTTP(w, r)
	})
	homePhone.StartTLS()
	workerHandler := home.WorkerHandler()
	homeWorker.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		workerHandler.ServeHTTP(w, r)
	})
	homeWorker.StartTLS()
	options.Node = protocol.OfficeHub
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: homeWorker.Certificate().Raw})
	office, officeHandler := newNode("office", officeOrigin, officeToken)
	officePhone.Config.Handler = officeHandler
	officePhone.StartTLS()
	officeAdmin.Config.Handler = office.Handler()
	officeAdmin.StartTLS()

	tx, err := office.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, nativeToken, err := createAppSession(ctx, tx, "android", false, http.Header{})
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Pair Office PC", "Pair Home PC"} {
		device := protocol.Token()
		if _, err := office.db.ExecContext(ctx, `INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,'windows',X'00')`, device, name); err != nil {
			t.Fatal(err)
		}
	}
	homeTx, err := home.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer homeTx.Rollback()
	session, _, err := createAppSession(ctx, homeTx, "web", false, http.Header{})
	if err != nil {
		t.Fatal(err)
	}
	harmonyIssuer, _, err := createAppSession(ctx, homeTx, "web", false, http.Header{})
	if err != nil {
		t.Fatal(err)
	}
	if err := homeTx.Commit(); err != nil {
		t.Fatal(err)
	}
	code, _, err := home.createAppGrant(ctx, session.ID, mobileLinkGrant, linkTTL)
	if err != nil {
		t.Fatal(err)
	}
	harmonyCode, _, err := home.createAppGrant(ctx, harmonyIssuer.ID, mobileLinkGrant, linkTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := office.exchangeCluster(ctx); err != nil {
		t.Fatal(err)
	}
	checkPairedNativeLive(t, ctx, homePhone, options.HomeWeb, nativeToken)
	done := make(chan struct{})
	go func() { defer close(done); office.RunCluster(ctx) }()
	defer func() { cancel(); <-done }()
	command := exec.CommandContext(ctx, "node", "node_modules/@playwright/test/cli.js", "test", "tests/hub-pair.spec.ts")
	command.Dir = front
	spki := sha256.Sum256(homePhone.Certificate().RawSubjectPublicKeyInfo)
	output := os.Getenv("AGENTTETHER_UI_OUTPUT_DIR")
	if output == "" {
		output = filepath.Join(dir, "browser")
	}
	command.Env = append(os.Environ(), "AGENTTETHER_UI_PAIR_HOME="+options.HomeWeb, "AGENTTETHER_UI_PAIR_OFFICE="+options.OfficeWeb,
		"AGENTTETHER_UI_PAIR_DESKTOP="+officeOrigin, "AGENTTETHER_UI_PAIR_DESKTOP_TOKEN="+officeToken,
		"AGENTTETHER_UI_PAIR_CODE="+code, "AGENTTETHER_UI_PAIR_HARMONY_CODE="+harmonyCode,
		"AGENTTETHER_UI_TLS_SPKI="+base64.StdEncoding.EncodeToString(spki[:]), "AGENTTETHER_UI_OUTPUT_DIR="+output)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("browser Hub pair journey: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
}

func checkPairedNativeLive(t *testing.T, ctx context.Context, phone *httptest.Server, origin, token string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, phone.URL+"/v1/app/live-ticket", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := phone.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var grant struct{ Ticket string }
	decodeErr := json.NewDecoder(res.Body).Decode(&grant)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated || decodeErr != nil || grant.Ticket == "" {
		t.Fatalf("native ticket HTTP %d: %v", res.StatusCode, decodeErr)
	}
	// React Native may send an Origin even though it does not use a Web cookie.
	conn, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(phone.URL, "https")+"/v1/app/live", &websocket.DialOptions{
		HTTPClient: phone.Client(), HTTPHeader: http.Header{"Origin": []string{origin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, map[string]string{"ticket": grant.Ticket, "sessionId": "t-native-test"}); err != nil {
		t.Fatal(err)
	}
	var frame struct{ Type string }
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Type != "ready" {
		t.Fatalf("native live connection: %+v %v", frame, err)
	}
}
