package hub

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestSkillPublicationAndReplication(t *testing.T) {
	ctx := t.Context()
	const origin = "https://office.example.test"
	primaryTLS := httptest.NewUnstartedServer(nil)
	defer primaryTLS.Close()
	primary := "https://" + primaryTLS.Listener.Addr().String()
	options := ClusterOptions{Key: protocol.Token(), WorkerIdentity: origin, HomeWorker: primary,
		HomeWeb: primary, OfficeWeb: origin}
	start := func(node, url string) *Server {
		t.Helper()
		s, err := New(filepath.Join(t.TempDir(), "hub.db"), url, protocol.Token())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		opt := options
		opt.Node = node
		if err := s.ConfigureCluster(ctx, opt); err != nil {
			t.Fatal(err)
		}
		return s
	}
	home := start(protocol.HomeHub, primary)
	x := home.WorkerHandler()
	var primaryUnavailable atomic.Bool
	primaryTLS.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if primaryUnavailable.Load() {
			http.Error(w, "primary unavailable", http.StatusServiceUnavailable)
			return
		}
		x.ServeHTTP(w, r)
	})
	primaryTLS.StartTLS()
	options.PeerCA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: primaryTLS.Certificate().Raw})
	office := start(protocol.OfficeHub, origin)
	y := office.WorkerHandler()
	enroll := func(space string) ed25519.PrivateKey {
		t.Helper()
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := home.db.ExecContext(ctx, "INSERT OR IGNORE INTO spaces(id,name) VALUES(?,?)", space, space); err != nil {
			t.Fatal(err)
		}
		if _, err := home.db.ExecContext(ctx, "INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)", protocol.DeviceID(pub), space, "test", []byte(pub)); err != nil {
			t.Fatal(err)
		}
		if _, err := home.db.ExecContext(ctx, "INSERT INTO device_spaces(device_id,space_id) VALUES(?,?)", protocol.DeviceID(pub), space); err != nil {
			t.Fatal(err)
		}
		return key
	}
	key, other := enroll("space-skills"), enroll("space-other")
	request := func(h http.Handler, key ed25519.PrivateKey, method, path string, upload *protocol.SkillUpload, want int) []byte {
		t.Helper()
		var data []byte
		if upload != nil {
			var err error
			data, err = json.Marshal(upload)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(data))
		if key != nil {
			device := protocol.DeviceID(key.Public().(ed25519.PublicKey))
			stamp := strconv.FormatInt(time.Now().Unix(), 10)
			var digest string
			if method == http.MethodPost {
				digest = protocol.SkillDigest(data)
				req.Header.Set("X-AgentTether-SHA256", digest)
			}
			req.Header.Set("X-AgentTether-Device", device)
			req.Header.Set("X-AgentTether-Time", stamp)
			req.Header.Set("X-AgentTether-Signature", protocol.Encode(ed25519.Sign(key, protocol.WorkerRequestProof("skills", origin, device, method, path, stamp, digest))))
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("%s %s = %d, want %d (%s)", method, path, response.Code, want, response.Body)
		}
		return response.Body.Bytes()
	}
	exchange := func(from, to *Server, skillSupport bool) {
		t.Helper()
		message, err := from.readReplicaExchange(ctx)
		if err != nil {
			t.Fatal(err)
		}
		message.Skills = skillSupport
		if err := to.applyReplicaExchange(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	exchange(office, home, false)
	request(x, nil, http.MethodGet, protocol.WorkerSkillsPath, nil, http.StatusUnauthorized)
	request(x, key, http.MethodGet, protocol.WorkerSkillsPath, nil, http.StatusServiceUnavailable)
	exchange(office, home, true)
	exchange(home, office, true)

	data := []byte("skill contents")
	file := protocol.SkillFile{Digest: protocol.SkillDigest(data), Size: len(data)}
	upload := protocol.SkillUpload{Space: protocol.SharedSkillCatalog, Changes: []protocol.SkillChange{{Path: "demo/SKILL.md", File: file, Data: data}}}
	request(x, key, http.MethodPost, protocol.WorkerSkillsPath, &upload, http.StatusOK)
	request(x, key, http.MethodPost, protocol.WorkerSkillsPath, &upload, http.StatusConflict)
	path := protocol.WorkerSkillsPath + "/" + file.Digest
	if got := request(x, other, http.MethodGet, path, nil, http.StatusOK); !bytes.Equal(got, data) {
		t.Fatalf("Worker in another space downloaded %q", got)
	}
	exchange(home, office, true)
	if got := request(y, other, http.MethodGet, path, nil, http.StatusOK); !bytes.Equal(got, data) {
		t.Fatalf("standby download = %q", got)
	}
	assertHubsMatch := func(revision int64) {
		t.Helper()
		first := request(x, key, http.MethodGet, protocol.WorkerSkillsPath, nil, http.StatusOK)
		second := request(y, other, http.MethodGet, protocol.WorkerSkillsPath, nil, http.StatusOK)
		var manifest protocol.SkillManifest
		if err := json.Unmarshal(first, &manifest); err != nil || manifest.Revision != revision || !bytes.Equal(first, second) {
			t.Fatalf("expected both Hubs at revision %d, got %s and %s: %v", revision, first, second, err)
		}
	}
	assertHubsMatch(1)
	upload.Revision = 1
	upload.Changes = []protocol.SkillChange{{Path: "demo/SKILL.md"}}
	primaryUnavailable.Store(true)
	request(y, other, http.MethodPost, protocol.WorkerSkillsPath, &upload, http.StatusServiceUnavailable)
	if got := request(y, key, http.MethodGet, path, nil, http.StatusOK); !bytes.Equal(got, data) {
		t.Fatalf("standby download while primary is offline = %q", got)
	}
	primaryUnavailable.Store(false)
	request(y, other, http.MethodPost, protocol.WorkerSkillsPath, &upload, http.StatusOK)
	exchange(home, office, true)
	assertHubsMatch(2)
}

func TestImportLegacySkillCatalogs(t *testing.T) {
	ctx := t.Context()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	first := []byte("default version")
	second := []byte("shared extra skill")
	conflict := []byte("alternate version")
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	add := func(space string, files map[string][]byte) {
		t.Helper()
		manifest := protocol.SkillManifest{Space: space, Revision: 1, Files: map[string]protocol.SkillFile{}}
		for path, content := range files {
			digest := protocol.SkillDigest(content)
			manifest.Files[path] = protocol.SkillFile{Digest: digest, Size: len(content)}
			if _, err := tx.ExecContext(ctx, `INSERT INTO skill_sync_contents(space,digest,content) VALUES(?,?,?)`, space, digest, content); err != nil {
				t.Fatal(err)
			}
		}
		if err := saveSkillManifest(ctx, tx, manifest, "legacy-device"); err != nil {
			t.Fatal(err)
		}
	}
	add(defaultSpace, map[string][]byte{"demo/SKILL.md": first})
	add("space-other", map[string][]byte{"demo/SKILL.md": conflict, "extra/SKILL.md": second})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.importLegacySkillCatalogs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	read, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Rollback()
	manifest, err := readSkillManifest(ctx, read)
	if err != nil || manifest.Revision != 1 || len(manifest.Files) != 2 ||
		manifest.Files["demo/SKILL.md"].Digest != protocol.SkillDigest(first) || manifest.Files["extra/SKILL.md"].Digest != protocol.SkillDigest(second) {
		t.Fatalf("imported global manifest = %+v: %v", manifest, err)
	}
	var contents []byte
	if err := read.QueryRowContext(ctx, "SELECT content FROM skill_sync_contents WHERE space=? AND digest=?", "space-other", protocol.SkillDigest(conflict)).Scan(&contents); err != nil || !bytes.Equal(contents, conflict) {
		t.Fatalf("archived conflict = %q: %v", contents, err)
	}
}
