package worker

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agenttether/internal/protocol"
)

func TestLocalReportReadsOnlySharedLoopbackPaths(t *testing.T) {
	var outside atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		outside.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer foreign.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /report/index", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("view") != "all" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, "shared report")
	})
	mux.HandleFunc("GET /report/internal-redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/report/index?view=all", http.StatusFound)
	})
	mux.HandleFunc("GET /report/cross-port", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, foreign.URL, http.StatusFound)
	})
	mux.HandleFunc("GET /report/outside-prefix", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/secret", http.StatusFound)
	})
	mux.HandleFunc("GET /secret", func(w http.ResponseWriter, _ *http.Request) {
		outside.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	path := filepath.Join(t.TempDir(), "worker.json")
	cfg := Config{Hub: "https://hub.example.test", DeviceID: protocol.Token()}
	if err := cfg.ShareLocalReport(server.URL+"/report/", true); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	w := taskWorker{path: path, identity: cfg}
	for _, test := range []struct {
		target string
		status int
	}{
		{server.URL + "/report/internal-redirect", http.StatusOK},
		{server.URL + "/report/cross-port", http.StatusBadGateway},
		{server.URL + "/report/outside-prefix", http.StatusBadGateway},
		{server.URL + "/report/%252e%252e/secret", http.StatusForbidden},
		{server.URL + "/secret", http.StatusForbidden},
		{"http://192.168.1.10:8790/report/", http.StatusForbidden},
	} {
		status, _, _, body := w.fetchLocalReport(t.Context(), protocol.LocalReportRead{URL: test.target})
		if status != test.status || (status == http.StatusOK && string(body) != "shared report") {
			t.Errorf("%s returned HTTP %d: %s", test.target, status, body)
		}
	}
	if outside.Load() != 0 {
		t.Fatalf("a request reached an unshared destination: %d", outside.Load())
	}
	if err := cfg.ShareLocalReport(server.URL+"/report/", false); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if status, _, _, _ := w.fetchLocalReport(t.Context(), protocol.LocalReportRead{URL: server.URL + "/report/index?view=all"}); status != http.StatusForbidden {
		t.Fatalf("revoked source was still readable: %d", status)
	}
}

func TestLANReportReadsOnlyFromTheOriginalWorker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	cfg := Config{Hub: "https://hub.example.test", DeviceID: protocol.Token()}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	w := taskWorker{path: path, identity: cfg}
	foreign := "http://[fd65:745c:e13b::a129]:8790/report"
	if status, _, _, _ := w.fetchLocalReport(t.Context(), protocol.LocalReportRead{URL: foreign, FromMessage: true}); status != http.StatusForbidden {
		t.Fatalf("a private IP not owned by the Worker returned HTTP %d", status)
	}

	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var listener net.Listener
	for _, address := range addresses {
		local, ok := address.(*net.IPNet)
		if ok && local.IP.To4() != nil && local.IP.IsPrivate() {
			listener, err = net.Listen("tcp4", net.JoinHostPort(local.IP.String(), "0"))
			if err == nil {
				break
			}
		}
	}
	if listener == nil {
		t.Skip("requires a private IPv4 interface for the report server")
	}
	defer listener.Close()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, foreign, http.StatusFound)
		} else if r.URL.Path == "/report" && r.URL.Query().Get("id") == "fixture" {
			_, _ = fmt.Fprint(w, "LAN report")
		} else {
			http.NotFound(w, r)
		}
	}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()

	for _, tt := range []struct {
		path        string
		fromMessage bool
		status      int
	}{
		{"/report?id=fixture", true, http.StatusOK},
		{"/report?id=fixture", false, http.StatusForbidden},
		{"/redirect", true, http.StatusBadGateway},
	} {
		status, _, _, body := w.fetchLocalReport(t.Context(), protocol.LocalReportRead{URL: server.URL + tt.path, FromMessage: tt.fromMessage})
		if status != tt.status || (status == http.StatusOK && string(body) != "LAN report") {
			t.Errorf("%s from message %t returned HTTP %d: %s", tt.path, tt.fromMessage, status, body)
		}
	}
}

func TestVisualizationReportReadsWithinItsFolder(t *testing.T) {
	home := t.TempDir()
	folder := filepath.Join(home, "visualizations", "thread")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(folder, "report 1.html")
	report := []byte("<!doctype html><h1>Test report</h1>")
	outside := filepath.Join(home, "outside.html")
	for _, file := range []string{entry, outside} {
		if err := os.WriteFile(file, report, 0600); err != nil {
			t.Fatal(err)
		}
	}
	target, err := protocol.ArtifactReportURL(entry)
	if err != nil {
		t.Fatal(err)
	}
	if status, _, _, body := fetchVisualization(home, entry, target); status != http.StatusOK || string(body) != string(report) {
		t.Fatalf("expected the visualization HTML, got %d %q", status, body)
	}
	if status, _, _, _ := fetchVisualization(home, outside, target); status != http.StatusForbidden {
		t.Fatalf("access outside visualizations returned %d", status)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "external.html")); err == nil {
		resource := target.ResolveReference(&url.URL{Path: "external.html"})
		if status, _, _, _ := fetchVisualization(home, entry, resource); status != http.StatusNotFound {
			t.Fatalf("outside symlink returned %d", status)
		}
	}
}

func TestSessionFileReadsUseTheOriginalWorkspace(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "work")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside.md")
	for _, file := range []string{filepath.Join(root, "report 1.md"), filepath.Join(root, ".env"), outside} {
		if err := os.WriteFile(file, []byte("# Review result"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(dir, "worker.json")
	cfg := Config{Hub: "https://hub.example.test", DeviceID: protocol.Token(), ObserveSince: 1}
	if err := cfg.AddProject("work", "Work", root); err != nil {
		t.Fatal(err)
	}
	if err := Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(configPath)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	if _, err := box.db.Exec(`INSERT INTO observation_cursor(path,native_id,offset,cwd,updated_at) VALUES('transcript','thread',0,?,1)`, root); err != nil {
		t.Fatal(err)
	}
	w := taskWorker{path: configPath, identity: cfg, outbox: box}
	scope := &protocol.SessionDiffRead{ProjectID: "work", ThreadID: "thread", Agent: protocol.AgentCodex}
	read := func(file string, fromMessage bool, want int) {
		t.Helper()
		address, err := protocol.SessionFileReportURL(filepath.ToSlash(file), nil)
		if err != nil {
			t.Fatal(err)
		}
		status, _, final, body := w.fetchLocalReport(t.Context(), protocol.LocalReportRead{URL: address.String(), FromMessage: fromMessage, FileScope: scope})
		if status != want {
			t.Fatalf("%s returned %d instead of %d", file, status, want)
		}
		if want == 200 && (string(body) != "# Review result" || !strings.Contains(final, "/absolute/")) {
			t.Fatalf("expected file content and a base for nested resources: %q %v", body, final)
		}
	}
	read("report 1.md", true, 200)
	read("report 1.md", false, 403)
	read(outside, true, 403)
	for _, file := range []string{outside, filepath.Join(root, "secret.txt"), filepath.Join(root, "report 1.md")} {
		address, _ := protocol.SessionFileReportURL(filepath.ToSlash(file), nil)
		status, _, _, _ := w.fetchLocalReport(t.Context(), protocol.LocalReportRead{URL: address.String(), FromMessage: true, FileScope: scope, MessageFile: protocol.ProjectOnlyMessageFile})
		if file == filepath.Join(root, "report 1.md") && status != 200 || file != filepath.Join(root, "report 1.md") && status != 403 {
			t.Fatal(file, status)
		}
	}
	read(".env", true, 403)
	if err := os.Symlink(outside, filepath.Join(root, "linked.md")); err == nil {
		read("linked.md", true, 403)
	}
}

func TestSessionFileReadsImagesFromTheSameCodexThread(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".codex")
	image := fixturePNG(t)
	write := func(data []byte, parts ...string) string {
		t.Helper()
		name := filepath.Join(home, filepath.Join(parts...))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	generated := write(image, "generated_images", "thread", "generated.png")
	visualization := write(image, "visualizations", "2026", "12", "03", "thread", "report image.png")
	other := write(image, "visualizations", "2026", "12", "03", "other", "report image.png")
	outside := write(image, "attachments", "unshared.png")
	wrongType := write([]byte("<html>"), "generated_images", "thread", "not-image.png")
	otherFile := write([]byte("private"), "generated_images", "thread", "secret.txt")
	read := func(file string, want int) {
		t.Helper()
		target, err := protocol.SessionFileReportURL(filepath.ToSlash(file), nil)
		if err != nil {
			t.Fatal(err)
		}
		status, media, final, data := fetchCodexSessionImage(home, "thread", file, target)
		if status != want {
			t.Fatalf("%s returned %d instead of %d", file, status, want)
		}
		if want == http.StatusOK && (media != "image/png" || final != target.String() || !bytes.Equal(data, image)) {
			t.Fatalf("%s did not return the original image", file)
		}
	}
	read(generated, http.StatusOK)
	read(visualization, http.StatusOK)
	read(other, http.StatusForbidden)
	read(outside, http.StatusForbidden)
	read(wrongType, http.StatusUnsupportedMediaType)
	read(otherFile, http.StatusForbidden)
	if link := filepath.Join(filepath.Dir(visualization), "linked.png"); os.Symlink(other, link) == nil {
		read(link, http.StatusNotFound)
	}
}

func TestLinkedDocumentsOutsideWorkspace(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SKILL.md", "update.sql", "index.html", "plot.png", "theme.css", "password.txt", ".env", "credentials/config.json", "nested/other.png", "private.md"} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		body := "sample"
		if name == "private.md" {
			body = "-----BEGIN OPENSSH PRIVATE KEY-----"
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ref := func(name string) *url.URL {
		u, err := protocol.SessionFileReportURL(filepath.ToSlash(filepath.Join(dir, name)), nil)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	check := func(entry, name string, want int) {
		t.Helper()
		status, _, _, _ := readLinkedDocument(ref(entry), ref(name))
		if status != want {
			t.Errorf("%s -> %s: got %d want %d", entry, name, status, want)
		}
	}
	for _, name := range []string{"SKILL.md", "update.sql", "index.html"} {
		check(name, name, 200)
	}
	for _, name := range []string{"plot.png", "theme.css"} {
		check("index.html", name, 200)
	}
	for _, name := range []string{"password.txt", ".env", "credentials/config.json", "private.md"} {
		check(name, name, 403)
	}
	check("index.html", "update.sql", 403)
	check("update.sql", "plot.png", 403)
	check("index.html", "nested/other.png", 403)
	if os.Symlink(filepath.Join(dir, "update.sql"), filepath.Join(dir, "linked.md")) == nil {
		check("linked.md", "linked.md", 403)
	}
}
