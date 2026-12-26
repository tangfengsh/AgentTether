package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestBrowserUI(t *testing.T) {
	if os.Getenv("AGENTTETHER_UI_E2E") != "1" {
		t.Skip("opt in to the isolated browser fixture")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("requires a native Worker host")
	}
	t.Setenv(supervisedEnv, "0")
	front, err := filepath.Abs("../../frontend")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(front, "dist", "index.html")); err != nil {
		t.Fatal("build the Web bundle first: ", err)
	}
	binary := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("build fake Codex: %v: %s", err, output)
	}
	workerCLI := filepath.Join(filepath.Dir(binary), "agenttether-worker")
	if runtime.GOOS == "windows" {
		workerCLI += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", workerCLI, "../../cmd/agenttether-worker").CombinedOutput(); err != nil {
		t.Fatalf("build bot-request helper: %v: %s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	codexHome := t.TempDir()
	claudeHome := t.TempDir()
	workBuddyHome := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", workBuddyHome)
	var root string
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	outsideProject, err := os.MkdirTemp(home, "AgentTether-browser-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(outsideProject) })
	linkedSource := filepath.Join(outsideProject, "services", "worker-api")
	if err := os.MkdirAll(linkedSource, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkedSource, ".linked-project-fixture"), []byte("source folder"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaRoot := t.TempDir()
	mediaRoot, err = filepath.EvalSymlinks(mediaRoot)
	if err != nil {
		t.Fatal(err)
	}
	report := browserReportFixture(t)
	defer report.Close()
	var replies <-chan desktopTestRequest
	var desktopActive *atomic.Bool
	const mediaThread = "media-session"
	var decorate func(http.Handler) http.Handler
	var weakLink *replyNetworkFixture
	if runtime.GOOS == "darwin" {
		reviewTestGit(t, mediaRoot, "init")
		writeReviewFixture(t, mediaRoot, "review target.ts", "export const retryLimit = 1;\nexport const fallbackMode = 'off';\n")
		reviewTestGit(t, mediaRoot, "add", ".")
		reviewTestGit(t, mediaRoot, "commit", "-m", "isolated review baseline")
		writeReviewFixture(t, mediaRoot, "review target.ts", "export const retryLimit = 2;\nexport const fallbackMode = 'off';\n")
		reviewTestGit(t, mediaRoot, "add", "review target.ts")
		writeReviewFixture(t, mediaRoot, "review target.ts", "export const retryLimit = 2;\nexport const fallbackMode = 'safe';\n")
		writeReviewFixture(t, mediaRoot, "report-cache.txt", "not yet staged")
		codexHome, desktopActive, replies = desktopFixture(t, ctx, mediaThread, &mediaRoot, nil, nil)
		weakLink = &replyNetworkFixture{offers: make(chan string, 8), receipts: make(chan protocol.Event, 8)}
		decorate = func(next http.Handler) http.Handler { return weakLink.wrap(t, ctx, next) }
	}
	mobile := httptest.NewUnstartedServer(nil)
	defer mobile.Close()
	_, port, err := net.SplitHostPort(mobile.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	mobileOrigin := "https://localhost:" + port
	const publishedVersion = "0.9.0"
	releaseDirectory := t.TempDir()
	pub, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	releaseBody := []byte("isolated Worker release")
	digest := sha256.Sum256(releaseBody)
	release := protocol.WorkerRelease{Version: publishedVersion, Platform: runtime.GOOS,
		Digest: hex.EncodeToString(digest[:]), Size: int64(len(releaseBody))}
	if err := os.WriteFile(filepath.Join(releaseDirectory, release.BinaryName()), releaseBody, 0600); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		release.Arch = arch
		if err := release.Sign(signer); err != nil {
			t.Fatal(err)
		}
		if err := writeLocalUpdate(filepath.Join(releaseDirectory, release.ManifestName()), release); err != nil {
			t.Fatal(err)
		}
	}
	server, admin, workerConfig, config := startConfiguredWorker(t, ctx, binary, func(cfg *Config) {
		cfg.CodexHome = codexHome
		cfg.ObserveSince = time.Now().UnixMilli() - 100
		cfg.ObserveAllAgentSessions = true
		root = cfg.Projects[0].Root
		reviewTestGit(t, root, "init")
		writeReviewFixture(t, root, "baseline.txt", "initial")
		reviewTestGit(t, root, "add", "baseline.txt")
		reviewTestGit(t, root, "commit", "-m", "isolated member task baseline")
	}, decorate, func(h *hub.Server) {
		h.EnableComputerFolders()
		if err := h.SetWorkerReleases(releaseDirectory, protocol.Encode(pub)); err != nil {
			t.Fatal(err)
		}
		if err := h.ServeWeb(filepath.Join(front, "dist")); err != nil {
			t.Fatal(err)
		}
		handler, err := h.EnableMobileWeb(mobileOrigin)
		if err != nil {
			t.Fatal(err)
		}
		mobile.Config.Handler = handler
		mobile.StartTLS()
	})
	workerKey, err := loadKey(workerConfig.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	updater := &workerUpdater{identity: workerConfig, media: attachmentTransport{client: server.Client(), key: workerKey}, key: pub}
	if result, err := updater.check(ctx, false); err != nil || result.Job == nil || !result.Job.Automatic {
		t.Fatalf("seed automatic update for the isolated browser fixture: %+v, %v", result, err)
	}
	timelineStart := time.Now().Add(-time.Hour)
	// The session must predate its archived messages. Otherwise opening the
	// file can get sorted between tool events, depending on fixture write speed.
	rollout := testRolloutAt(t, codexHome, "manual-session", root, timelineStart)
	for i := 1; i <= 130; i++ {
		writeRollout(t, rollout, timelineStart.Add(time.Duration(i)*time.Second), "response_item",
			assistantMessage(fmt.Sprintf("Timeline archive %03d", i)))
	}
	activityStart := time.Now().Add(-10 * time.Millisecond)
	writeRollout(t, rollout, activityStart, "event_msg", map[string]string{"type": "task_started", "turn_id": "manual-turn"})
	for i, item := range []map[string]any{
		{"type": "CommandExecution", "status": "completed", "command": "/bin/zsh -lc cat frontend/src/api.ts",
			"parsed_cmd": []map[string]string{{"type": "read", "name": "api.ts", "path": "frontend/src/api.ts"}}},
		{"type": "CommandExecution", "status": "failed", "command": "/bin/zsh -lc npm test"},
		{"type": "Extension", "kind": "web.search", "action": map[string]string{"type": "search", "query": "TRAE fixture search"}},
	} {
		writeRollout(t, rollout, activityStart.Add(time.Duration(i+1)*time.Millisecond), "event_msg", map[string]any{
			"type": "item_completed", "item": item,
		})
	}
	writeRollout(t, rollout, activityStart.Add(4*time.Millisecond), "response_item", assistantMessage("manual session fixture"))
	writeRollout(t, rollout, activityStart.Add(5*time.Millisecond), "event_msg", map[string]string{
		"type": "stream_error", "message": "Retrying an upstream failure",
	})
	writeRollout(t, rollout, activityStart.Add(6*time.Millisecond), "event_msg", map[string]any{
		"type": "task_complete", "turn_id": "fixture-failed-turn", "error": map[string]string{
			"message": "stream disconnected before completion: fixture provider (HTTP 502)",
		},
	})
	hookObservation(t, ctx, config, "PermissionRequest", root)
	claudeProject := filepath.Join(claudeHome, "projects", "example")
	if err := os.MkdirAll(claudeProject, 0700); err != nil {
		t.Fatal(err)
	}
	claudePath := filepath.Join(claudeProject, "claude-fixture.jsonl")
	latest := time.Now().Add(5 * time.Second)
	writeAgentFixtureLine(t, claudePath, map[string]any{"type": "user", "sessionId": "claude-fixture", "cwd": mediaRoot,
		"timestamp": latest, "message": map[string]any{"role": "user", "content": "Claude fixture question"}})
	writeAgentFixtureLine(t, claudePath, map[string]any{"type": "assistant", "sessionId": "claude-fixture", "cwd": mediaRoot,
		"timestamp": latest.Add(time.Millisecond), "message": map[string]any{"role": "assistant", "stop_reason": "end_turn",
			"content": []map[string]string{{"type": "text", "text": "Claude fixture response"}}}})
	writeClaudeQuestionFixture(t, claudePath, mediaRoot, "toolu_browser_question", latest.Add(2*time.Millisecond), []protocol.Question{
		{Question: "选择要处理的范围", Header: "实现范围", Options: []protocol.QuestionOption{
			{Label: "完整实现", Description: "同步网页上的选择提示"}, {Label: "只写方案"},
		}},
	})
	workBuddyProject := filepath.Join(workBuddyHome, "projects", "example")
	if err := os.MkdirAll(workBuddyProject, 0700); err != nil {
		t.Fatal(err)
	}
	workBuddyPath := filepath.Join(workBuddyProject, "delete-fixture.jsonl")
	writeAgentFixtureLine(t, workBuddyPath, map[string]any{"type": "message", "role": "user", "cwd": mediaRoot,
		"timestamp": time.Now(), "content": "WorkBuddy deletion fixture"})
	writeAgentFixtureLine(t, workBuddyPath, map[string]any{"type": "turn_completed", "timestamp": time.Now()})
	var media string
	if replies != nil {
		media = testRollout(t, codexHome, mediaThread, mediaRoot)
		writeRollout(t, media, time.Now(), "event_msg", map[string]any{"type": "item_completed", "item": map[string]any{
			"type": "UserMessage", "content": []map[string]string{
				{"type": "text", "text": "Can you review the attached screenshot?\n**Cloudflare Tunnel + Access&#x20;**&#32;怎么设置？\n`&#x20;`"},
				{"type": "image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(fixturePNG(t))},
			},
		}})
		writeRollout(t, media, time.Now(), "response_item", assistantMessage("The screenshot is attached to your question."))
		child := filepath.Join(filepath.Dir(media), "rollout-fixture-reviewer.jsonl")
		start := time.Now()
		writeRollout(t, child, start, "session_meta", map[string]any{
			"id": "fixture-reviewer", "cwd": mediaRoot, "thread_source": "subagent", "subagent_history_start_ordinal": 2,
			"source": map[string]any{"subagent": map[string]any{"thread_spawn": map[string]any{
				"parent_thread_id": mediaThread, "depth": 1, "agent_nickname": "Fixture reviewer",
			}}},
		})
		writeRollout(t, child, start, "response_item", assistantMessage("Copied parent history fixture"))
		writeRollout(t, child, start.Add(time.Millisecond), "event_msg", map[string]string{"type": "task_started"})
		writeRollout(t, child, start.Add(2*time.Millisecond), "response_item", assistantMessage("The subagent found two review notes."))
		writeRollout(t, child, start.Add(3*time.Millisecond), "event_msg", map[string]string{"type": "task_complete"})
		writeRollout(t, media, start, "event_msg", map[string]any{"type": "item_completed", "item": map[string]string{
			"type": "SubAgentActivity", "kind": "started", "agent_path": "Fixture reviewer",
		}})
		visuals := filepath.Join(codexHome, "visualizations", "fixture")
		if err := os.MkdirAll(visuals, 0700); err != nil {
			t.Fatal(err)
		}
		visual := filepath.Join(visuals, "report with spaces.html")
		for name, data := range map[string][]byte{
			visual: []byte(`<!doctype html><h1>正在渲染</h1><img src="shot.png" alt="HTML 报告截图"><script>
try { window.parent.document.title; } catch { document.querySelector('h1').textContent = '本机 HTML 报告'; }
</script>`),
			filepath.Join(visuals, "shot.png"): fixturePNG(t),
		} {
			if err := os.WriteFile(name, data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		marker, err := json.Marshal(map[string]string{"path": filepath.ToSlash(visual), "title": "Lite 空箱入库测试报告", "mode": "wide"})
		if err != nil {
			t.Fatal(err)
		}
		writeRollout(t, media, time.Now(), "response_item", assistantMessage("五站闭环。[报告中心]("+report.URL+"/#business-steps)\n\n\ue200visualize\ue202"+string(marker)+"\ue201"))
		imageDir := filepath.Join(codexHome, "visualizations", "2026", "12", "03", mediaThread)
		if err := os.MkdirAll(imageDir, 0700); err != nil {
			t.Fatal(err)
		}
		image := filepath.Join(imageDir, "generated image.png")
		if err := os.WriteFile(image, fixturePNG(t), 0600); err != nil {
			t.Fatal(err)
		}
		writeRollout(t, media, time.Now(), "response_item", assistantMessage("已生成需求图。\n\n![生成的需求图](<"+filepath.ToSlash(image)+">)"))
	}
	const archivedCount = 42
	archivedAt := time.Now().UTC().AddDate(0, 0, -2)
	archivedDir := filepath.Join(codexHome, "sessions", filepath.FromSlash(archivedAt.Format("2006/01/02")))
	if err := os.MkdirAll(archivedDir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= archivedCount; i++ {
		id := fmt.Sprintf("archive-%02d", i)
		path := filepath.Join(archivedDir, "rollout-"+id+".jsonl")
		stamp := archivedAt.Add(time.Duration(i) * time.Second)
		writeRollout(t, path, stamp, "session_meta", map[string]string{"id": id, "cwd": root})
		writeRollout(t, path, stamp, "event_msg", map[string]string{
			"type": "user_message", "message": fmt.Sprintf("Earlier request %02d", i),
		})
		writeRollout(t, path, stamp.Add(time.Millisecond), "response_item", assistantMessage("Earlier output"))
	}
	waitFor(t, ctx, func() bool {
		archived := 0
		manualReady := false
		for _, item := range readJSON[[]protocol.Session](t, server, admin, "/v1/admin/sessions") {
			if strings.HasPrefix(item.Reference, "archive-") && item.Preview == "Earlier output" {
				archived++
			}
			if item.Reference == "manual-session" && item.Preview == "manual session fixture" {
				manualReady = true
			}
		}
		return manualReady && archived == archivedCount
	})
	command := exec.CommandContext(ctx, "node", "node_modules/@playwright/test/cli.js", "test")
	command.Dir = front
	spki := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	command.Env = append(os.Environ(), "AGENTTETHER_UI_ORIGIN="+server.URL, "AGENTTETHER_UI_ADMIN="+admin, "AGENTTETHER_UI_WRITE=1", "AGENTTETHER_UI_TLS_SPKI="+base64.StdEncoding.EncodeToString(spki[:]))
	command.Env = append(command.Env, "AGENTTETHER_UI_MOBILE_ORIGIN="+mobileOrigin, "AGENTTETHER_UI_RELEASE="+protocol.ReleaseVersion)
	command.Env = append(command.Env, "AGENTTETHER_UI_PUBLISHED_RELEASE="+publishedVersion)
	command.Env = append(command.Env, "AGENTTETHER_UI_UNREGISTERED_FOLDER="+filepath.Base(outsideProject))
	if claudeBinary() != "" {
		command.Env = append(command.Env, "AGENTTETHER_UI_CLAUDE=1")
	}
	if replies != nil {
		command.Env = append(command.Env, "AGENTTETHER_UI_MEDIA=1")
	}
	desktopRPCs := make(chan desktopTestRequest, 3)
	if replies != nil {
		go func() {
			for {
				select {
				case rpc := <-replies:
					switch rpc.Method {
					case "turn/start":
						desktopActive.Store(true)
						writeRollout(t, media, time.Now(), "event_msg", map[string]string{"type": "task_started", "turn_id": "active-turn"})
					case "turn/interrupt":
						writeRollout(t, media, time.Now(), "event_msg", map[string]string{"type": "turn_aborted", "turn_id": "active-turn"})
					}
					select {
					case desktopRPCs <- rpc:
					case <-ctx.Done():
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("browser journey: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
	if _, err := os.Stat(workBuddyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the mobile browser did not delete the original WorkBuddy fixture: %v", err)
	}
	device := waitDevice(t, ctx, server, admin, func(device protocol.Device) bool {
		return device.ID == workerConfig.DeviceID && len(device.Projects) >= 4
	})
	var linked, blank protocol.Project
	for _, project := range device.Projects {
		switch project.Name {
		case "手机项目 Demo":
			linked = project
		case "空白项目 Demo":
			blank = project
		}
	}
	if linked.ID == "" || linked.Location != workspaceLocation(linkedSource) || blank.ID == "" {
		t.Fatal("linked and blank projects were not published separately")
	}
	if _, err := projectDirectory(config, workerConfig.DeviceID, blank.ID, false); err != nil {
		t.Fatalf("new project was not created on the selected Worker: %v", err)
	}
	current, err := Load(config)
	if err != nil || len(current.Projects) != len(workerConfig.Projects) {
		t.Fatalf("project creation changed locally configured projects: %v", err)
	}
	if replies != nil {
		var firstReplyID string
		select {
		case rpc := <-desktopRPCs:
			if rpc.Method != "turn/start" || rpc.Params.ThreadID != mediaThread || rpc.Params.Model != fixtureModel || rpc.Params.Effort != "high" ||
				len(rpc.Params.Input) != 2 || rpc.Params.Input[1].Type != "localImage" ||
				!strings.Contains(rpc.Params.Input[0].Text, "notes.txt") ||
				!strings.Contains(rpc.Params.Input[0].Text, "review target.ts · 新行 1–2") ||
				!strings.Contains(rpc.Params.Input[0].Text, "请核对重试上限和回退设置。") {
				t.Fatalf("unexpected mobile attachment RPC: %+v", rpc)
			}
			firstReplyID = strings.TrimPrefix(rpc.Params.ClientUserMessageID, protocol.CodexReplyMessagePrefix)
		default:
			t.Fatal("mobile reply never reached the desktop daemon")
		}
		for _, method := range []string{"turn/steer", "turn/interrupt"} {
			select {
			case rpc := <-desktopRPCs:
				if rpc.Method != method || rpc.Params.ThreadID != mediaThread ||
					(method == "turn/steer" && (rpc.Params.ExpectedTurnID != "active-turn" || len(rpc.Params.Input) != 1 || rpc.Params.Input[0].Text != "Steer the original turn.")) ||
					(method == "turn/interrupt" && rpc.Params.TurnID != "active-turn") {
					t.Fatalf("unexpected mobile control RPC: %+v", rpc)
				}
			default:
				t.Fatalf("%s never reached the desktop daemon", method)
			}
		}
		select {
		case rpc := <-desktopRPCs:
			t.Fatalf("a native operation ran twice: %s", rpc.Method)
		default:
		}
		if len(weakLink.offers) != 3 || len(weakLink.receipts) != 3 || !weakLink.attachmentLost.Load() {
			t.Fatalf("weak link faults not fully exercised: offers=%d receipts=%d attachment dropped=%t",
				len(weakLink.offers), len(weakLink.receipts), weakLink.attachmentLost.Load())
		}
		if first, second := <-weakLink.offers, <-weakLink.offers; first != firstReplyID || second != firstReplyID {
			t.Fatalf("the Hub changed the ID when reoffering the reply: %q %q", first, second)
		}
		if first, second := <-weakLink.receipts, <-weakLink.receipts; first.ID != second.ID ||
			first.ControlID != firstReplyID || second.ControlID != firstReplyID {
			t.Fatal("the Worker changed the receipt after a dropped acknowledgment")
		}
	}
}

func browserReportFixture(t *testing.T) *httptest.Server {
	t.Helper()
	image := fixturePNG(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>报告中心</title><link rel="stylesheet" href="/assets/report.css"><script>document.title='unsafe report script'</script></head><body><h1 id="business-steps">报告中心</h1><a href="/run/detail?view=all">查看测试报告</a></body></html>`)
	})
	mux.HandleFunc("GET /assets/report.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		_, _ = fmt.Fprint(w, `h1 { color: rgb(18, 99, 76); }`)
	})
	mux.HandleFunc("GET /run/detail", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("view") != "all" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><h1>逐站测试报告</h1><details><summary>测试步骤</summary><p>第一站确认完成</p></details><button class="shot" data-preview="/run/shot.png"><img src="shot.png" alt="第一站截图">查看截图</button><a href="evidence.txt">日志证据</a>`)
	})
	mux.HandleFunc("GET /run/shot.png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(image)
	})
	mux.HandleFunc("GET /run/evidence.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprint(w, "第一站日志证据")
	})
	return httptest.NewServer(mux)
}

type replyNetworkFixture struct {
	deliveryLost, receiptLost, attachmentLost atomic.Bool
	offers                                    chan string
	receipts                                  chan protocol.Event
	deleteOfferLost, deleteResultLost         atomic.Bool
	deleteOffers                              chan protocol.SessionDeletion
	deleteResults                             chan protocol.Event
}

func (f *replyNetworkFixture) wrap(t *testing.T, ctx context.Context, next http.Handler) http.Handler {
	t.Helper()
	backend := httptest.NewServer(next)
	t.Cleanup(backend.Close)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workers/connect" {
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/workers/replies/") &&
				f.attachmentLost.CompareAndSwap(false, true) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		worker, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer worker.CloseNow()
		hub, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(backend.URL, "http")+r.URL.Path, nil)
		if err != nil {
			return
		}
		defer hub.CloseNow()
		worker.SetReadLimit(512 << 10)
		hub.SetReadLimit(512 << 10)
		var challenge protocol.Message
		if wsjson.Read(ctx, hub, &challenge) != nil || wsjson.Write(ctx, worker, challenge) != nil {
			return
		}
		for {
			var request, response protocol.Message
			if wsjson.Read(ctx, worker, &request) != nil {
				return
			}
			for _, event := range request.Events {
				if f.deleteResults != nil && event.Kind == protocol.SessionDeletionResult {
					f.deleteResults <- event
					if f.deleteResultLost.CompareAndSwap(false, true) {
						return
					}
				}
			}
			if wsjson.Write(ctx, hub, request) != nil || wsjson.Read(ctx, hub, &response) != nil {
				return
			}
			if response.SessionDeletion != nil && f.deleteOffers != nil {
				f.deleteOffers <- *response.SessionDeletion
				if f.deleteOfferLost.CompareAndSwap(false, true) {
					return
				}
			}
			if response.Reply != nil {
				f.offers <- response.Reply.ID
				if f.deliveryLost.CompareAndSwap(false, true) {
					return
				}
			}
			for _, event := range request.Events {
				if event.Kind == "reply_received" {
					f.receipts <- event
					if f.receiptLost.CompareAndSwap(false, true) {
						return
					}
				}
			}
			if wsjson.Write(ctx, worker, response) != nil {
				return
			}
		}
	})
}
