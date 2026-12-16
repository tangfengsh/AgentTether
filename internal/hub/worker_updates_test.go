package hub

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestWorkerUpdatePolicyAndAuthorization(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testWorkerUpdates(t, false, false) })
	t.Run("primaryRelay", func(t *testing.T) { testWorkerUpdates(t, true, false) })
	t.Run("primaryCached", func(t *testing.T) { testWorkerUpdates(t, true, true) })
}

func testWorkerUpdates(t *testing.T, relay, cached bool) {
	dir := t.TempDir()
	const origin = "https://hub.example.test"
	admin := protocol.Token()
	h, err := New(filepath.Join(dir, "hub.db"), origin, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	public, signingKey, _ := ed25519.GenerateKey(nil)
	payload := []byte("signed Windows binary fixture")
	hash := sha256.Sum256(payload)
	release := protocol.WorkerRelease{Platform: "windows", Arch: "amd64", Version: "0.3.1", Size: int64(len(payload)), Digest: hex.EncodeToString(hash[:])}
	if err := release.Sign(signingKey); err != nil {
		t.Fatal(err)
	}
	if err := h.SetWorkerReleases(dir, protocol.Encode(public)); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(release)
	for name, data := range map[string][]byte{release.ManifestName(): manifest, release.BinaryName(): payload} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	key := func() (string, ed25519.PrivateKey) {
		t.Helper()
		pub, priv, _ := ed25519.GenerateKey(nil)
		id := protocol.DeviceID(pub)
		if _, err := h.db.Exec("INSERT INTO devices(id,name,platform,public_key) VALUES(?,'fixture','windows',?)", id, pub); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec("INSERT INTO device_worker_versions(device_id,version) VALUES(?,'0.3.0')", id); err != nil {
			t.Fatal(err)
		}
		return id, priv
	}
	device, priv := key()
	other, otherKey := key()
	if _, err := h.db.Exec("INSERT INTO worker_update_policies(device_id,mode) VALUES(?,'auto'),(?,'manual')", device, other); err != nil {
		t.Fatal(err)
	}
	handler := h.Handler()
	workerHandler := handler
	if relay {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /", http.NotFound)
		pairKey := protocol.Token()
		h.updateRelayRoutes(mux, ClusterOptions{Node: protocol.OfficeHub, Key: pairKey})
		denied := httptest.NewRecorder()
		mux.ServeHTTP(denied, httptest.NewRequest("POST", updateRelayPrefix+"/v1/workers/updates/check", nil))
		if denied.Code != 404 {
			t.Fatal("missing pair authentication")
		}
		office := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cached && r.Method == "GET" && r.Header.Get("If-None-Match") == "" {
				t.Error("missing cached package validator")
			}
			if cached && r.Method == "GET" {
				result := httptest.NewRecorder()
				mux.ServeHTTP(result, r)
				if result.Code != http.StatusNotModified && result.Code != http.StatusNotFound {
					t.Errorf("unexpected conditional package response %d", result.Code)
				}
				w.Header().Set("ETag", result.Header().Get("ETag"))
				w.WriteHeader(result.Code)
				return
			}
			mux.ServeHTTP(w, r)
		}))
		defer office.Close()
		primary := &Server{db: h.db, cluster: &hubCluster{options: ClusterOptions{Node: protocol.HomeHub, WorkerIdentity: origin, OfficeWeb: office.URL, Key: pairKey}, client: office.Client()}}
		if cached {
			primary.workerReleases = h.workerReleases
		}
		workerHandler = primary.WorkerHandler()
	}
	call := func(method, path string, data any, cookie *http.Cookie, key ed25519.PrivateKey, id string, want int) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if data != nil {
			body, _ = json.Marshal(data)
		}
		r := httptest.NewRequest(method, origin+path, bytes.NewReader(body))
		r.Header.Set("Origin", origin)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if key != nil {
			stamp, digest := strconv.FormatInt(time.Now().Unix(), 10), ""
			if method == http.MethodPost {
				hash := sha256.Sum256(body)
				digest = protocol.Encode(hash[:])
			}
			r.Header.Set("X-AgentTether-Device", id)
			r.Header.Set("X-AgentTether-Time", stamp)
			r.Header.Set("X-AgentTether-SHA256", digest)
			r.Header.Set("X-AgentTether-Signature", protocol.Encode(ed25519.Sign(key,
				protocol.WorkerRequestProof("worker-updates", origin, id, method, r.URL.RequestURI(), stamp, digest))))
		}
		w := httptest.NewRecorder()
		if key != nil {
			workerHandler.ServeHTTP(w, r)
		} else {
			handler.ServeHTTP(w, r)
		}
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	cookie := call("POST", "/v1/app/login", map[string]string{"token": admin}, nil, nil, "", 201).Result().Cookies()[0]
	ui := func(method, path string, data any, want int) *httptest.ResponseRecorder {
		return call(method, "/v1/app/"+path, data, cookie, nil, "", want)
	}
	const check = "/v1/workers/updates/check"
	body := protocol.WorkerUpdateCheck{Version: "0.3.0", Arch: "amd64", Capable: true}
	call("POST", check, body, nil, nil, "", 401)
	planFor := func(id string, key ed25519.PrivateKey, data protocol.WorkerUpdateCheck) (out protocol.WorkerUpdatePlan) {
		t.Helper()
		got := call("POST", check, data, nil, key, id, 200)
		if err := json.NewDecoder(got.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return
	}
	plan := func(data protocol.WorkerUpdateCheck) protocol.WorkerUpdatePlan { return planFor(device, priv, data) }
	inspect := body
	inspect.Inspect = true
	if got := plan(inspect); got.Mode != "auto" || got.Release == nil || got.Job != nil {
		t.Fatalf("local check should report the default and create no job: %+v", got)
	}
	first := plan(body)
	if first.Job == nil || !first.Job.Automatic || first.Job.Digest != release.Digest {
		t.Fatalf("default policy did not authorize this signed update: %+v", first)
	}
	second := planFor(other, otherKey, body)
	if second.Mode != "auto" || second.Job == nil || !second.Job.Automatic {
		t.Fatalf("legacy device policy overrode the global default: %+v", second)
	}
	download := "/v1/workers/updates/" + first.Job.ID + "/package"
	call("GET", download, nil, nil, otherKey, other, 404)
	got := call("GET", download, nil, nil, priv, device, 200)
	if !bytes.Equal(got.Body.Bytes(), payload) {
		t.Fatal("invalid package body")
	}
	devicePath := "devices/" + device
	ui("POST", devicePath+"/update-policy", map[string]string{"mode": "manual"}, 404)
	ui("POST", "worker-updates/policy", map[string]string{"mode": "inherit"}, 400)
	ui("POST", "worker-updates/policy", map[string]string{"mode": "manual"}, 204)
	report := func(id, status string, want int) {
		call("POST", "/v1/workers/updates/report", protocol.WorkerUpdateReport{ID: id, State: status}, nil, priv, device, want)
	}
	report(first.Job.ID, "installing", 409)
	if got := plan(body); got.Mode != "manual" || got.Job != nil || got.Release == nil {
		t.Fatalf("manual policy should only detect a release: %+v", got)
	}
	call("POST", "/v1/workers/updates/report", protocol.WorkerUpdateReport{ID: second.Job.ID, State: "installing"}, nil, otherKey, other, 409)
	if got := planFor(other, otherKey, body); got.Mode != "manual" || got.Job != nil || got.Release == nil {
		t.Fatalf("manual policy must take effect on every device: %+v", got)
	}
	ui("POST", devicePath+"/updates", map[string]string{"version": release.Version}, 202)
	manual := plan(body).Job
	if manual == nil || manual.Automatic || manual.ID == first.Job.ID {
		t.Fatalf("missing explicit manual update: %+v", manual)
	}
	report(manual.ID, "waiting", 200)
	report(manual.ID, "installing", 200)
	report(manual.ID, "succeeded", 409)
	if _, err := h.db.Exec("UPDATE device_worker_versions SET version=? WHERE device_id=?", release.Version, device); err != nil {
		t.Fatal(err)
	}
	report(manual.ID, "succeeded", 200)
	report(manual.ID, "succeeded", 200)
	ui("POST", "worker-updates/policy", map[string]string{"mode": "auto"}, 204)
	if got := planFor(other, otherKey, body); got.Mode != "auto" || got.Job == nil || !got.Job.Automatic || got.Job.ID == second.Job.ID {
		t.Fatalf("enabling automatic updates must authorize the release again: %+v", got)
	}
	sameVersion := inspect
	sameVersion.Version = release.Version
	if got := plan(sameVersion); got.Release != nil {
		t.Fatalf("already installed release was offered again: %+v", got)
	}
	release.Version = "0.3.2"
	altered, _ := json.Marshal(release)
	if err := os.WriteFile(filepath.Join(dir, release.ManifestName()), altered, 0600); err != nil {
		t.Fatal(err)
	}
	if got := plan(inspect); got.Release != nil || got.Job != nil {
		t.Fatalf("accepted a manifest with altered metadata: %+v", got)
	}
}
