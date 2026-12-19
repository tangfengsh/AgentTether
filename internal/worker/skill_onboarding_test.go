package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

// Two independent signed Workers, separate home folders, an initially empty
// real Hub and a dropped response after the first successful commit.
func TestSkillReviewSignedWorkers(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("requires native Worker pairing")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	keyring.MockInit()
	server := httptest.NewUnstartedServer(nil)
	token := protocol.Token()
	h, err := hub.New(filepath.Join(t.TempDir(), "db"), "https://"+server.Listener.Addr().String(), token)
	check(err)
	defer h.Close()
	handler := h.Handler()
	var drop atomic.Bool
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == protocol.WorkerSkillsPath && drop.Swap(false) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code == 200 {
				w.WriteHeader(503)
				return
			}
			w.WriteHeader(rec.Code)
			w.Write(rec.Body.Bytes())
			return
		}
		handler.ServeHTTP(w, r)
	})
	server.StartTLS()
	defer server.Close()
	previous := httpClient
	httpClient = server.Client()
	defer func() { httpClient = previous }()
	type machine struct {
		w         *taskWorker
		cfg       Config
		home, dir string
		st        protocol.SkillStatus
	}
	newWorker := func(name string) *machine {
		t.Helper()
		home, err := canonicalDirectory(t.TempDir())
		check(err)
		path := filepath.Join(home, "config", "worker.json")
		check(Pair(ctx, path, server.URL, newPairingCode(t, server, token), name, ""))
		cfg, err := Load(path)
		check(err)
		key, err := loadKey(cfg.DeviceID)
		check(err)
		w := &taskWorker{ctx: ctx, path: path, identity: cfg, media: attachmentTransport{server.Client(), key}}
		st := protocol.SkillStatus{Center: true, DirectorySetup: true, Agents: skillAgents()}
		_, err = w.skillCheck(st)
		check(err)
		return &machine{w, cfg, home, filepath.Join(home, name+" skills"), st}
	}
	a, b := newWorker("Alpha"), newWorker("Beta")
	var cookie *http.Cookie
	post := func(path string, body any, code int) {
		t.Helper()
		raw, err := json.Marshal(body)
		check(err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/app/"+path, bytes.NewReader(raw))
		check(err)
		req.Header.Set("Origin", server.URL)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := server.Client().Do(req)
		check(err)
		defer res.Body.Close()
		if res.StatusCode != code {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("unexpected HTTP %d %s", res.StatusCode, data)
		}
		if cookie == nil {
			cookie = res.Cookies()[0]
		}
	}
	post("login", map[string]string{"token": token}, 201)
	compare := func(m *machine, base int64) {
		t.Helper()
		post("skills", map[string]any{"Action": "compare", "Device": m.cfg.DeviceID, "Path": m.dir, "Previous": m.cfg.SkillDirectory, "Base": base}, 200)
		cmd, err := m.w.skillCheck(m.st)
		check(err)
		if cmd.Action != "compare" {
			t.Fatal("missing review command")
		}
		check(m.w.reviewAction(cmd, m.cfg, m.home, &m.st))
		m.st.Ack = cmd.ID
		_, err = m.w.skillCheck(m.st)
		check(err)
	}
	confirm := func(m *machine, choices []protocol.SkillChoice, want int) error {
		t.Helper()
		r := m.st.Review
		post("skills", map[string]any{"Action": "confirm", "Device": m.cfg.DeviceID, "Previous": r.Previous, "Path": r.Directory, "ReviewID": r.ID, "Base": r.Base, "Agents": []string{protocol.AgentCodex}, "Choices": choices}, want)
		if want != 200 {
			return nil
		}
		cmd, err := m.w.skillCheck(m.st)
		check(err)
		if cmd.Action != "confirm" {
			t.Fatal("missing confirm command")
		}
		m.st.Ack = cmd.ID
		return m.w.reviewAction(cmd, m.cfg, m.home, &m.st)
	}
	sync := func(m *machine) {
		t.Helper()
		cfg, err := Load(m.w.path)
		check(err)
		if cfg.SkillDirectory != m.dir {
			t.Fatalf("directory %q, want %q", cfg.SkillDirectory, m.dir)
		}
		m.cfg = cfg
		result, err := m.w.syncAssignedSkills(ctx, cfg, m.home, m.dir)
		check(err)
		m.st.Revision, m.st.Directory, m.st.Installs = result.Revision, cfg.SkillDirectory, result.Installs
		_, err = m.w.skillCheck(m.st)
		check(err)
	}
	file := func(root string) string { return filepath.Join(root, "demo", "SKILL.md") }
	write := func(path, body string) {
		t.Helper()
		check(os.MkdirAll(filepath.Dir(path), 0700))
		check(os.WriteFile(path, []byte(body), 0600))
	}
	read := func(path, want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		check(err)
		if string(data) != want {
			t.Fatalf("%s: %s, want %s", path, data, want)
		}
	}
	write(file(a.dir), "original")
	write(filepath.Join(a.dir, "unselected", "SKILL.md"), "unshared")
	write(filepath.Join(a.dir, "demo", ".env"), "only at home")
	src, err := os.Lstat(file(a.dir))
	check(err)
	compare(a, 0)
	compare(b, 0)
	if _, err := os.Stat(b.dir); !os.IsNotExist(err) {
		t.Fatal("created a folder during compare")
	}
	check(confirm(a, []protocol.SkillChoice{{Name: "demo", Action: "download"}}, 409))
	drop.Store(true)
	if err := confirm(a, []protocol.SkillChoice{{Name: "demo", Action: "upload"}}, 200); err == nil {
		t.Fatal("missing injected disconnect")
	}
	if cfg, err := Load(a.w.path); err != nil || cfg.SkillDirectory != "" {
		t.Fatal("activated before acknowledgement")
	}
	if pending, err := a.w.recoverSkillDirectory(a.cfg, a.home); err != nil || !pending {
		t.Fatal("receipt not recovered", err)
	}
	sync(a)
	if a.st.Revision != 1 || len(a.st.Installs) != 1 || a.st.Installs[0].Checkout == "" {
		t.Fatal(a.st)
	}
	check(confirm(b, nil, 409)) // stale Hub cursor
	compare(b, 1)
	check(confirm(b, []protocol.SkillChoice{{Name: "demo", Action: "download"}}, 200))
	sync(b)
	read(file(b.dir), "original")
	for _, path := range []string{"demo/.env", "unselected/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(b.dir, path)); !os.IsNotExist(err) {
			t.Fatal("unselected content was published")
		}
	}
	copyA := filepath.Join(a.st.Installs[0].Checkout, "SKILL.md")
	if now, err := os.Lstat(file(a.dir)); err != nil || !os.SameFile(now, src) || now.ModTime() != src.ModTime() {
		t.Fatal("original modified on enrollment")
	}
	write(file(a.dir), "explicit edit in original")
	src, err = os.Lstat(file(a.dir))
	check(err)
	sync(a)
	sync(b)
	read(file(b.dir), "explicit edit in original")
	read(copyA, "explicit edit in original")
	write(file(b.dir), "from beta")
	sync(b)
	sync(a)
	read(copyA, "from beta")
	read(file(a.dir), "explicit edit in original")
	write(copyA, "from alpha")
	sync(a)
	sync(b)
	read(file(b.dir), "from alpha")
	if b.st.Revision != 5 || b.st.Installs[0].Version != 4 {
		t.Fatal("unexpected revisions", b.st)
	}
	if now, err := os.Lstat(file(a.dir)); err != nil || !os.SameFile(now, src) || now.ModTime() != src.ModTime() {
		t.Fatal("original modified")
	}
	read(filepath.Join(a.dir, "demo", ".env"), "only at home")
	write(file(a.dir), "unmerged changes")
	sync(a)
	sync(b)
	read(file(b.dir), "from alpha")
	read(file(a.dir), "unmerged changes")
	if b.st.Revision != 5 {
		t.Fatal("an older local source replaced a newer shared version")
	}
}
