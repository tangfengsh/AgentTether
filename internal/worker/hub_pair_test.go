package worker

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

func TestHubPairRestoresReplyReceiptsWithoutStartingAgain(t *testing.T) {
	ctx := t.Context()
	box, err := openOutbox(filepath.Join(t.TempDir(), "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	owner := "office-pair-identity"
	reply := protocol.SessionReply{ID: "same-reply", ThreadID: "native-thread", ProjectID: "work", Agent: protocol.AgentCodex,
		Inbox: true, Text: "reply once", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	if err := box.receiveReplyMode(ctx, owner, reply, true); err != nil {
		t.Fatal(err)
	}
	acknowledge := func(kind string) protocol.Event {
		t.Helper()
		events, through, _, err := box.batch(ctx)
		if err != nil || len(events) != 1 || events[0].Kind != kind {
			t.Fatalf("receipt %s: %+v %v", kind, events, err)
		}
		if err := box.acknowledge(ctx, through); err != nil {
			t.Fatal(err)
		}
		return events[0]
	}
	staged := acknowledge("reply_received")
	if assignment, err := box.startReply(ctx, owner); err != nil || assignment == nil || assignment.ID != reply.ID {
		t.Fatalf("first assignment: %+v %v", assignment, err)
	}
	accepted := replyEvent(reply, "reply_result")
	accepted.Success = true
	if err := box.settleReply(ctx, owner, accepted); err != nil {
		t.Fatal(err)
	}
	result := acknowledge("reply_result")
	if err := box.restorePairReplies(ctx, owner, []string{reply.ID}); err != nil {
		t.Fatal(err)
	}
	reply.ExpiresAt++
	if err := box.receiveReplyMode(ctx, owner, reply, true); err != nil {
		t.Fatal(err)
	}
	events, through, _, err := box.batch(ctx)
	if err != nil || len(events) != 2 || events[0].ID != staged.ID || events[1].ID != result.ID {
		t.Fatalf("portable reply receipts: %+v %v", events, err)
	}
	if err := box.acknowledge(ctx, through); err != nil {
		t.Fatal(err)
	}
	if assignment, err := box.startReply(ctx, owner); err != nil || assignment != nil {
		t.Fatalf("settled reply was restarted: %+v %v", assignment, err)
	}
	reply.Text = "different reply"
	if err := box.receiveReplyMode(ctx, owner, reply, true); err == nil {
		t.Fatal("the same reply ID was accepted with a different body")
	}
}

func TestHubPairDiscardsPreviousWriterWaitWhenTheSameReplyIsRestaged(t *testing.T) {
	ctx := t.Context()
	box, err := openOutbox(filepath.Join(t.TempDir(), "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	const owner = "paired-worker"
	reply := protocol.SessionReply{ID: "wait-for-writer", ThreadID: "original-thread", ProjectID: "work", Agent: protocol.AgentCodex,
		Text: "continue once", Inbox: true, StartOnly: true, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	acknowledge := func() []protocol.Event {
		t.Helper()
		events, through, _, err := box.batch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := box.acknowledge(ctx, through); err != nil {
			t.Fatal(err)
		}
		return events
	}
	if err := box.receiveReplyMode(ctx, owner, reply, true); err != nil {
		t.Fatal(err)
	}
	acknowledge()
	if next, err := box.startReply(ctx, owner); next == nil || err != nil {
		t.Fatalf("could not claim original reply: %+v %v", next, err)
	}
	busy := replyEvent(reply, "reply_result")
	busy.ReplyState = protocol.ReplyWaitingTerminal
	if err := box.settleReply(ctx, owner, busy); err != nil {
		t.Fatal(err)
	}
	acknowledge()
	if err := box.restorePairReplies(ctx, owner, []string{reply.ID}); err != nil {
		t.Fatal(err)
	}
	if err := box.receiveReplyMode(ctx, owner, reply, true); err != nil {
		t.Fatal(err)
	}
	for _, event := range acknowledge() {
		if event.IsCodexWriterWait() {
			t.Fatal("previous deferral was replayed during a new attempt")
		}
	}
	if next, err := box.startReply(ctx, owner); next == nil || next.ID != reply.ID || err != nil {
		t.Fatalf("unacknowledged or duplicate delivery: %+v %v", next, err)
	}
}

func TestWorkerPairsDirectlyWithHomeHub(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	t.Setenv(supervisedEnv, "0")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	dir := t.TempDir()

	officeHTTP := httptest.NewUnstartedServer(nil)
	defer officeHTTP.Close()
	officeOrigin := "https://" + officeHTTP.Listener.Addr().String()
	officeAdmin, homeAdmin := protocol.Token(), protocol.Token()
	office, err := hub.New(filepath.Join(dir, "office.db"), officeOrigin, officeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	defer office.Close()
	var officeWorkerCalls atomic.Int64
	var officeHandler atomic.Value
	officeHTTP.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/workers/") {
			officeWorkerCalls.Add(1)
		}
		officeHandler.Load().(http.Handler).ServeHTTP(w, r)
	})
	officeHTTP.StartTLS()
	officeCertificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: officeHTTP.Certificate().Raw})

	homeHTTP := httptest.NewUnstartedServer(nil)
	defer homeHTTP.Close()
	homeOrigin := "https://" + homeHTTP.Listener.Addr().String()
	home, err := hub.New(filepath.Join(dir, "home.db"), homeOrigin, homeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	defer home.Close()
	options := hub.ClusterOptions{Node: protocol.HomeHub, Key: protocol.Token(), WorkerIdentity: officeOrigin,
		HomeWorker: homeOrigin, HomeWeb: "https://home.example.test", OfficeWeb: "https://office.example.test",
		OfficeCertificate: string(officeCertificate)}
	if err := home.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	homeNetwork := &workerNetwork{}
	homeHTTP.Config.Handler = homeNetwork.decorate(home.Handler())
	homeHTTP.StartTLS()
	options.Node = protocol.OfficeHub
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: homeHTTP.Certificate().Raw})
	if err := office.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	officeHandler.Store(office.Handler())

	keyring.MockInit()
	previousClient := httpClient
	trustedClient := *homeHTTP.Client()
	trustedClient.CheckRedirect = previousClient.CheckRedirect
	httpClient = &trustedClient
	defer func() { httpClient = previousClient }()
	body := adminCall(t, homeHTTP, homeAdmin, http.MethodPost, "/v1/admin/pairing-codes", http.StatusCreated)
	var result struct{ Invite string }
	if err := json.Unmarshal(body, &result); err != nil || !strings.HasPrefix(result.Invite, "at-worker-v2.") {
		t.Fatalf("expected a home invitation, decoding error: %v", err)
	}
	configPath := filepath.Join(dir, "worker.json")
	if err := PairWithInvite(ctx, configPath, "home Worker", result.Invite); err != nil {
		t.Fatal(err)
	}
	if officeWorkerCalls.Load() != 0 {
		t.Fatal("home enrollment contacted the office Hub")
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Hub != officeOrigin || cfg.HubCertificate != strings.TrimSpace(string(officeCertificate)) {
		t.Fatal("home enrollment did not preserve the common Hub identity and office TLS trust")
	}
	if pair := readHubPair(configPath, cfg); pair.HomeWorker != homeOrigin {
		t.Fatalf("home route was not saved for the first connection: %+v", pair)
	}
	cfg.CodexHome = t.TempDir()
	if err := Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	workerDone := make(chan error, 1)
	go func() { workerDone <- Run(ctx, configPath) }()
	defer func() {
		cancel()
		if err := <-workerDone; err != nil {
			t.Error(err)
		}
	}()
	workerOnline := func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Online }
	waitDevice(t, ctx, homeHTTP, homeAdmin, workerOnline)

	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		office.RunCluster(ctx)
	}()
	defer func() { cancel(); <-syncDone }()
	waitDevice(t, ctx, officeHTTP, officeAdmin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID })
	homeNetwork.setOffline(true)
	waitDevice(t, ctx, officeHTTP, officeAdmin, workerOnline)
}

func TestWorkerSwitchesHubWithoutReplayingATask(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	t.Setenv(supervisedEnv, "0")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	t.Setenv("AGENTTETHER_TEST_RECORD_STARTS", "1")
	root := t.TempDir()
	binary := filepath.Join(root, "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("build Codex fixture: %v: %s", err, output)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 48*time.Second)
	defer cancel()

	officeHTTP := httptest.NewUnstartedServer(nil)
	defer officeHTTP.Close()
	homeHTTP := httptest.NewUnstartedServer(nil)
	defer homeHTTP.Close()
	officeOrigin := "https://" + officeHTTP.Listener.Addr().String()
	homeOrigin := "https://" + homeHTTP.Listener.Addr().String()
	officeAdmin, homeAdmin := protocol.Token(), protocol.Token()
	homeHub, err := hub.New(filepath.Join(root, "home.db"), homeOrigin, homeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	defer homeHub.Close()
	options := hub.ClusterOptions{Node: protocol.HomeHub, Key: protocol.Token(), WorkerIdentity: officeOrigin, HomeWorker: homeOrigin,
		HomeWeb: "https://home.example.test", OfficeWeb: "https://office.example.test"}
	if err := homeHub.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	var link sync.RWMutex
	var isolated bool
	setIsolated := func(value bool) {
		// Drain exchanges that already passed the network check. Otherwise
		// one can snapshot the task created after the simulated partition.
		link.Lock()
		isolated = value
		link.Unlock()
	}
	homeNetwork := &workerNetwork{}
	next := homeNetwork.decorate(homeHub.Handler())
	homeHTTP.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/hub-pair/exchange" || r.URL.Path == "/v1/workers/hub-standby" {
			link.RLock()
			defer link.RUnlock()
			if isolated {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
	homeHTTP.StartTLS()
	officeHub, err := hub.New(filepath.Join(root, "office.db"), officeOrigin, officeAdmin)
	if err != nil {
		t.Fatal(err)
	}
	defer officeHub.Close()
	options.Node = protocol.OfficeHub
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: homeHTTP.Certificate().Raw})
	if err := officeHub.ConfigureCluster(ctx, options); err != nil {
		t.Fatal(err)
	}
	officeHTTP.Config.Handler = officeHub.Handler()
	officeHTTP.StartTLS()
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		officeHub.RunCluster(ctx)
	}()
	defer func() { cancel(); <-syncDone }()

	keyring.MockInit()
	oldClient := httpClient
	httpClient = officeHTTP.Client()
	defer func() { httpClient = oldClient }()
	configPath := filepath.Join(root, "worker.json")
	if err := Pair(ctx, configPath, officeOrigin, newPairingCode(t, officeHTTP, officeAdmin), "pair worker", ""); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CodexBinary, cfg.CodexHome = binary, t.TempDir()
	work := t.TempDir()
	if err := cfg.AddProject("work", "Work", work); err != nil {
		t.Fatal(err)
	}
	work = cfg.Projects[0].Root
	if err := Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	waitDevice(t, ctx, homeHTTP, homeAdmin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID })
	workerDone := make(chan error, 1)
	go func() { workerDone <- Run(ctx, configPath) }()
	defer func() {
		cancel()
		if err := <-workerDone; err != nil {
			t.Error(err)
		}
	}()
	workerReady := func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Online && len(d.Projects) > 0 }
	waitDevice(t, ctx, homeHTTP, homeAdmin, workerReady)
	waitDevice(t, ctx, officeHTTP, officeAdmin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Standby && !d.Online })

	setIsolated(true)
	defer setIsolated(false)
	const taskID = "portable-task"
	const taskPath = "/v1/admin/tasks/" + taskID
	task := map[string]string{"id": taskID, "deviceId": cfg.DeviceID, "projectId": "work", "prompt": "offline replay exercise"}
	doTaskRequest(t, homeHTTP, homeAdmin, http.MethodPost, "/v1/admin/tasks", task, http.StatusCreated)
	events, closeEvents := openTaskStream(t, ctx, homeHTTP, homeAdmin, taskPath+"/events")
	waitEvent(t, events, func(e protocol.Event) bool { return e.Kind == "output" && e.Text == "initial output" })
	closeEvents()
	adminCall(t, officeHTTP, officeAdmin, http.MethodGet, taskPath, http.StatusNotFound)

	homeNetwork.setOffline(true)
	defer homeNetwork.setOffline(false)
	waitDevice(t, ctx, officeHTTP, officeAdmin, workerReady)
	waitForPairTask(t, ctx, officeHTTP, officeAdmin, taskPath)
	officeEvents, closeOffice := openTaskStream(t, ctx, officeHTTP, officeAdmin, taskPath+"/events")
	defer closeOffice()
	waitEvent(t, officeEvents, func(e protocol.Event) bool { return e.Kind == "running" || e.Kind == "approval" })
	doTaskRequest(t, officeHTTP, officeAdmin, http.MethodPost, "/v1/admin/tasks", task, http.StatusOK)
	if err := os.WriteFile(filepath.Join(work, ".replay-release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, officeEvents, func(e protocol.Event) bool { return e.Kind == "completed" })
	setIsolated(false)
	homeNetwork.setOffline(false)
	homeEvents, closeHome := openTaskStream(t, ctx, homeHTTP, homeAdmin, taskPath+"/events")
	defer closeHome()
	waitEvent(t, homeEvents, func(e protocol.Event) bool { return e.Kind == "completed" })
	if got := readJSON[protocol.Task](t, homeHTTP, homeAdmin, taskPath).Status; got != "completed" {
		t.Fatalf("home status after synchronization: %s", got)
	}
	waitDevice(t, ctx, homeHTTP, homeAdmin, workerReady)
	starts, err := os.ReadFile(filepath.Join(work, ".task-starts"))
	if err != nil || strings.Count(string(starts), "start\n") != 1 {
		t.Fatalf("task must start exactly once: %q %v", starts, err)
	}
}

func waitForPairTask(t *testing.T, ctx context.Context, node *httptest.Server, admin, path string) {
	t.Helper()
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, node.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+admin)
		resp, err := node.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return
		}
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("unexpected paired task status HTTP %d", resp.StatusCode)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("Worker task receipt did not reach the standby Hub")
}
