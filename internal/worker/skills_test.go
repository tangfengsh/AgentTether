package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

func TestSkillSyncBetweenWorkers(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("Worker pairing is supported on Windows and macOS")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	keyring.MockInit()
	server := httptest.NewUnstartedServer(nil)
	admin := protocol.Token()
	h, err := hub.New(filepath.Join(t.TempDir(), "hub.db"), "https://"+server.Listener.Addr().String(), admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var offline atomic.Value
	handler := h.Handler()
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if device, _ := offline.Load().(string); device != "" && device == r.Header.Get("X-AgentTether-Device") && strings.HasPrefix(r.URL.Path, protocol.WorkerSkillsPath) {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	})
	server.StartTLS()
	defer server.Close()
	oldClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = oldClient })

	type machine struct {
		worker *taskWorker
		cfg    Config
		home   string
	}
	newMachine := func(name, folder string) machine {
		t.Helper()
		config := filepath.Join(t.TempDir(), "worker.json")
		if err := Pair(ctx, config, server.URL, newPairingCode(t, server, admin), name, ""); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(config)
		if err != nil {
			t.Fatal(err)
		}
		home := t.TempDir()
		dir := filepath.Join(t.TempDir(), folder)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		cfg.SkillDirectory, err = canonicalDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := Save(config, cfg); err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(cfg.DeviceID)
		if err != nil {
			t.Fatal(err)
		}
		return machine{&taskWorker{path: config, identity: cfg, media: attachmentTransport{server.Client(), key}}, cfg, home}
	}
	a, b, c := newMachine("First", "skill"), newMachine("Second", "shared skills"), newMachine("Third", "library")
	sync := func(machines ...machine) {
		t.Helper()
		for _, m := range machines {
			if err := m.worker.reconcileSkills(ctx, m.cfg, m.cfg.SkillDirectory); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := func(m machine, name string) string {
		return filepath.Join(m.cfg.SkillDirectory, filepath.FromSlash(name))
	}
	put := func(m machine, name, data string) {
		t.Helper()
		file := path(m, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(file, want string) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, want %q: %v", file, data, want, err)
		}
	}
	const skill = "demo/SKILL.md"
	put(a, "local-only/SKILL.md", "private")
	sync(a, b, c)
	if _, err := os.Stat(path(b, "local-only/SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("shared a folder without an assignment")
	}
	var cookie *http.Cookie
	post := func(url string, body any, want int) {
		t.Helper()
		data, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+url, bytes.NewReader(data))
		req.Header.Set("Origin", server.URL)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("%d %s", res.StatusCode, data)
		}
		if cookie == nil {
			cookie = res.Cookies()[0]
		}
	}
	post("/v1/app/login", map[string]string{"token": admin}, 201)
	post("/v1/app/skills", map[string]any{"Action": "create", "Base": 3, "Name": "demo", "Text": "initial"}, 200)
	var targets []protocol.SkillTarget
	for _, m := range []machine{a, b, c} {
		targets = append(targets, protocol.SkillTarget{Device: m.cfg.DeviceID, Agent: protocol.AgentCodex, Mode: protocol.SkillSync})
	}
	post("/v1/app/skills", map[string]any{"Action": "assign", "Base": 4, "Assignments": map[string][]protocol.SkillTarget{"demo": targets}}, 200)
	sync(a, b, c)
	check(path(a, skill), "initial")
	put(a, "demo/.env", "local only")
	sync(a, b, c)
	check(path(b, skill), "initial")
	check(path(c, skill), "initial")
	if _, err := os.Stat(path(b, "demo/.env")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("local file synchronized: %v", err)
	}
	if err := a.worker.syncSkillDirectory(ctx, a.cfg, a.home); err != nil {
		if runtime.GOOS != "windows" || !strings.Contains(err.Error(), "symbolic-link privileges") {
			t.Fatal(err)
		}
	} else {
		check(filepath.Join(a.home, ".agents", "skills", "agenttether", "demo", "SKILL.md"), "initial")
	}

	offline.Store(b.cfg.DeviceID)
	put(b, "demo/notes.txt", "edit from B while offline")
	if err := b.worker.reconcileSkills(ctx, b.cfg, b.cfg.SkillDirectory); err == nil {
		t.Fatal("expected an offline sync error")
	}
	put(c, skill, "edit from C")
	sync(c)
	offline.Store("")
	sync(b, a, c)
	for _, m := range []machine{a, b, c} {
		check(path(m, skill), "edit from C")
		check(path(m, "demo/notes.txt"), "edit from B while offline")
	}

	put(a, skill, "published edit")
	put(b, skill, "conflicting local edit")
	sync(a, b, c)
	check(path(b, skill), "published edit")
	check(path(c, skill), "published edit")
	state := skillStateDir(b.worker.path, b.cfg, b.cfg.SkillDirectory)
	backups, err := filepath.Glob(filepath.Join(state, "conflicts", "*", "demo", "SKILL.md"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected one conflict backup, got %v: %v", backups, err)
	}
	check(backups[0], "conflicting local edit")

	// A local removal of SKILL.md is never a global deletion. Interrupted
	// checkpoints are reconciled against the current authorization.
	base, err := readSkillBaseline(filepath.Join(state, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path(a, skill)); err != nil {
		t.Fatal(err)
	}
	sync(a)
	check(path(a, skill), "published edit")
	deleted, err := a.worker.requestSkillManifest(ctx, nil, protocol.SkillManifest{})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeLocalUpdate(filepath.Join(state, "pending.json"), pendingSkillApply{Before: base.Files, Target: deleted}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path(b, skill)); err != nil {
		t.Fatal(err)
	}
	put(a, skill, "published edit")
	sync(a, b, b, c)
	check(path(b, skill), "published edit")
	check(path(c, skill), "published edit")

	if err := os.Rename(path(b, "demo/notes.txt"), path(b, "demo/renamed.txt")); err != nil {
		t.Fatal(err)
	}
	sync(b, a, c)
	check(path(c, "demo/renamed.txt"), "edit from B while offline")
	if _, err := os.Stat(path(a, "demo/notes.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("renamed file still has its old path: %v", err)
	}

	if err := os.Rename(b.cfg.SkillDirectory, b.cfg.SkillDirectory+"-offline"); err != nil {
		t.Fatal(err)
	}
	if err := b.worker.syncSkillDirectory(ctx, b.cfg, b.home); err == nil {
		t.Fatal("missing Skill directory did not report an error")
	}
	sync(c)
	check(path(c, "demo/renamed.txt"), "edit from B while offline")

	homeVar := "HOME"
	if runtime.GOOS == "windows" {
		homeVar = "USERPROFILE"
	}
	t.Setenv(homeVar, a.home)
	loop, stop := context.WithCancel(ctx)
	a.worker.ctx = loop
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.worker.runSkillSync()
	}()
	defer func() { stop(); <-done }()
	put(a, "demo/automatic.txt", "background sync")
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		sync(c)
		if data, err := os.ReadFile(path(c, "demo/automatic.txt")); err == nil && string(data) == "background sync" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("background Worker edit did not synchronize")
		case <-ticker.C:
		}
	}
}
