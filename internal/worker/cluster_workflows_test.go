package worker

import (
	"bytes"
	"context"
	"database/sql"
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

// The phone submits on the public Hub while both project checkouts are attached
// to the private Hub. Lose the development bundle ACK and move its Worker to
// the public Hub while the phone resumes the same workflow on the private Hub.
func TestWorkflowAcrossHubPair(t *testing.T) {
	t.Run("lost upload acknowledgement", func(t *testing.T) { testWorkflowAcrossHubPair(t, false, false) })
	t.Run("acknowledged bundle missing on surviving Hub", func(t *testing.T) { testWorkflowAcrossHubPair(t, true, false) })
}

func TestWorkflowTeamAcrossHubPair(t *testing.T) { testWorkflowAcrossHubPair(t, false, true) }
func testWorkflowAcrossHubPair(t *testing.T, partition, team bool) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("native pairing platforms only")
	}
	t.Setenv(supervisedEnv, "0")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	root := t.TempDir()
	ledger := filepath.Join(root, "starts")
	t.Setenv("AGENTTETHER_TEST_WORKFLOW_STARTS", ledger)
	binary := filepath.Join(root, "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	public, private := httptest.NewUnstartedServer(nil), httptest.NewUnstartedServer(nil)
	pubURL, privateURL := "https://"+public.Listener.Addr().String(), "https://"+private.Listener.Addr().String()
	pubToken, privToken := protocol.Token(), protocol.Token()
	pub, err := hub.New(filepath.Join(root, "public.db"), pubURL, pubToken)
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	priv, err := hub.New(filepath.Join(root, "private.db"), privateURL, privToken)
	if err != nil {
		t.Fatal(err)
	}
	defer priv.Close()
	pair := hub.ClusterOptions{Node: protocol.HomeHub, Key: protocol.Token(), WorkerIdentity: privateURL, HomeWorker: pubURL, HomeWeb: pubURL, OfficeWeb: privateURL}
	if err := pub.ConfigureCluster(ctx, pair); err != nil {
		t.Fatal(err)
	}
	pubNetwork := &workerNetwork{offline: true}
	var cut atomic.Bool
	var restores atomic.Int64
	pubHandler := pubNetwork.decorate(pub.Handler())
	public.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut.Load() && r.URL.Path == "/v1/hub-pair/exchange" {
			w.WriteHeader(503)
			return
		}
		if cut.Load() && r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/v1/workers/workflow-tasks/") {
			restores.Add(1)
		}
		pubHandler.ServeHTTP(w, r)
	})
	public.StartTLS()
	defer public.Close()
	pair.Node = protocol.OfficeHub
	pair.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: public.Certificate().Raw})
	if err := priv.ConfigureCluster(ctx, pair); err != nil {
		t.Fatal(err)
	}
	privNetwork := &workerNetwork{}
	uploaded, drop := make(chan struct{}), make(chan struct{})
	var first sync.Once
	handler := privNetwork.decorate(priv.Handler())
	private.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/v1/workers/workflow-tasks/") {
			attempt := false
			first.Do(func() { attempt = true })
			if attempt {
				if partition {
					cut.Store(true)
				}
				record := httptest.NewRecorder()
				handler.ServeHTTP(record, r)
				if record.Code != 204 {
					w.WriteHeader(record.Code)
					return
				}
				close(uploaded)
				select {
				case <-drop:
				case <-ctx.Done():
				}
				if partition {
					w.WriteHeader(204)
				} else {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				return
			}
		}
		handler.ServeHTTP(w, r)
	})
	private.StartTLS()
	defer private.Close()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	startExchange := sync.OnceFunc(func() {
		if team {
			// Exercise a cold pair: let the first Worker report models before
			// either Hub knows the other supports team workflows.
			db, err := sql.Open("sqlite", filepath.Join(root, "private.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			waitFor(t, ctx, func() bool {
				var reported bool
				return db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM worker_codex_models)").Scan(&reported) == nil && reported
			})
		}
		wg.Go(func() { priv.RunCluster(ctx) })
	})
	if !team {
		startExchange()
	}
	keyring.MockInit()
	prev := httpClient
	httpClient = private.Client()
	defer func() { httpClient = prev }()
	work := filepath.Join(root, "mac-project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	reviewTestGit(t, work, "init")
	writeReviewFixture(t, work, "value.txt", "1\n")
	reviewTestGit(t, work, "add", ".")
	reviewTestGit(t, work, "commit", "-m", "baseline")
	other := filepath.Join(root, "win-project")
	reviewTestGit(t, work, "clone", "--no-hardlinks", work, other)
	start := func(name, project, repo string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "worker.json")
		if err := Pair(ctx, path, privateURL, newPairingCode(t, private, privToken), name, ""); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.CodexBinary, cfg.CodexHome = binary, t.TempDir()
		if err := cfg.AddProject(project, name, repo); err != nil {
			t.Fatal(err)
		}
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			if err := Run(ctx, path); err != nil {
				t.Error(err)
			}
		})
		startExchange()
		waitDevice(t, ctx, private, privToken, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Online && d.WorkflowTasks })
		waitDevice(t, ctx, public, pubToken, func(d protocol.Device) bool {
			return d.ID == cfg.DeviceID && !d.Online && d.WorkflowTasks && len(d.Projects) > 1
		})
		return cfg.DeviceID
	}
	win := start("Windows fixture", "win", other)
	mac := start("Mac fixture", "mac", work)
	home, office := workflowAPI(t, ctx, public), workflowAPI(t, ctx, private)
	login := func(token string) map[string]string { return map[string]string{"token": token} }
	ph := home("POST", "/login", login(pubToken), nil, 201, nil)
	pc := office("POST", "/login", login(privToken), nil, 201, nil)
	steps := []map[string]string{}
	for _, role := range []string{"develop", "review", "regression"} {
		device, project := win, "win"
		if role == "develop" {
			device, project = mac, "mac"
		}
		home("PUT", "/workflow-bots/"+role, map[string]string{"id": role, "role": role, "name": role, "deviceId": device, "agent": "codex"}, ph, 200, nil)
		steps = append(steps, map[string]string{"botId": role, "deviceId": device, "projectId": project})
	}
	const id = "workflow-home-fixture"
	input := map[string]any{"id": id, "spaceId": "default", "baseRef": "HEAD", "prompt": "Update the fixture", "steps": steps}
	expected := 3
	if team {
		expected++
		for {
			var catalog map[string]map[string][]protocol.CodexModel
			home("GET", "/workflow-models?space=default", nil, ph, 200, &catalog)
			if len(catalog[mac]["codex"]) > 0 && len(catalog[win]["codex"]) > 0 {
				break
			}
			time.Sleep(120 * time.Millisecond)
		}
		var selected []map[string]any
		for i, step := range steps {
			selected = append(selected, map[string]any{"botId": step["botId"], "role": step["botId"], "agent": "codex", "model": "fixture", "stage": i + 1, "deviceId": step["deviceId"], "projectId": step["projectId"]})
		}
		input["version"], input["steps"] = 2, selected
	}
	// The other node cannot invent the plan even before its first receipt.
	office("POST", "/workflows", input, pc, 503, nil)
	home("POST", "/workflows", input, ph, 201, nil)
	select {
	case <-uploaded:
	case <-ctx.Done():
		t.Fatal("development did not upload")
	}
	var progress struct {
		Status, SessionID, Base, Candidate string
		Steps                              []struct{ Status, CheckedCommit string }
	}
	office("POST", "/workflows", input, pc, 200, &progress)
	if progress.SessionID != "w-"+id || progress.Status != "running" || len(progress.Steps) != expected {
		t.Fatalf("switch did not recover running plan: %+v", progress)
	}
	if partition {
		close(drop)
		for {
			office("GET", "/workflows/"+id, nil, pc, 200, &progress)
			if progress.Steps[0].Status == "completed" {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("source did not acknowledge development: %+v", progress)
			case <-time.After(75 * time.Millisecond):
			}
		}
	}
	pubNetwork.setOffline(false)
	privNetwork.setOffline(true)
	if !partition {
		close(drop)
	}
	waitDevice(t, ctx, public, pubToken, func(d protocol.Device) bool { return d.ID == mac && d.Online })
	for _, read := range []struct {
		api    func(string, string, any, *http.Cookie, int, any) *http.Cookie
		cookie *http.Cookie
	}{{home, ph}, {office, pc}} {
		for {
			read.api("GET", "/workflows/"+id, nil, read.cookie, 200, &progress)
			if progress.Status == "completed" {
				break
			}
			if progress.Status != "queued" && progress.Status != "running" {
				t.Fatalf("unexpected final state: %+v", progress)
			}
			select {
			case <-ctx.Done():
				t.Fatalf("workflow did not finish: %+v", progress)
			case <-time.After(120 * time.Millisecond):
			}
		}
		if !protocol.ValidWorkflowCommit(progress.Candidate) || progress.Candidate == progress.Base || len(progress.Steps) != expected {
			t.Fatalf("invalid candidate: %+v", progress)
		}
		if cut.Load() {
			if restores.Load() == 0 {
				t.Fatal("surviving Hub completed without requesting missing artifact")
			}
			cut.Store(false)
		}
		for _, step := range progress.Steps[expected-3:] {
			if step.CheckedCommit != progress.Candidate || step.Status != "completed" {
				t.Fatalf("candidate mismatch: %+v", progress)
			}
		}
	}
	counts, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"develop " + progress.Base, "review " + progress.Candidate, "regression " + progress.Candidate} {
		if bytes.Count(counts, []byte(step)) != 1 {
			t.Fatalf("unexpected executions: %s", counts)
		}
	}
	if len(strings.Fields(string(counts))) != 6 {
		t.Fatalf("extra execution: %s", counts)
	}
	accept := map[string]string{"candidate": progress.Candidate, "decision": "accepted"}
	office("POST", "/workflows/"+id+"/acceptance", accept, pc, http.StatusConflict, nil)
	home("POST", "/workflows/"+id+"/acceptance", accept, ph, http.StatusOK, nil)
	for {
		var read struct{ Acceptance struct{ Decision string } }
		office("GET", "/workflows/"+id, nil, pc, http.StatusOK, &read)
		if read.Acceptance.Decision == "accepted" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("acceptance did not replicate to the other Hub")
		case <-time.After(120 * time.Millisecond):
		}
	}
	office("POST", "/workflows/"+id+"/acceptance", accept, pc, http.StatusOK, nil)
	t.Logf("Both Hubs completed the same run. Executions:\n%s", counts)
}
