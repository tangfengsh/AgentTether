package worker

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
)

func TestWorkerLANAddressUsesOriginalTLSIdentity(t *testing.T) {
	var sni, host atomic.Value
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sni.Store(r.TLS.ServerName)
		host.Store(r.Host)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	address, _ := url.Parse(server.URL)
	cert := server.Certificate()
	hostname := strings.ReplaceAll(cert.DNSNames[0], "*", "hub")
	origin := "https://" + hostname + ":" + address.Port()
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))

	router, client, err := newWorkerRouter(origin, certificate)
	if err != nil {
		t.Fatal(err)
	}
	defer router.CloseIdleConnections()
	alias := workerAddress{origin: server.URL, lan: true}
	if err := router.use(alias); err != nil {
		t.Fatal(err)
	}
	res, err := client.Get(origin + "/v1/workers/identity")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if gotHost, gotSNI := host.Load(), sni.Load(); gotHost != hostname+":"+address.Port() || gotSNI != hostname {
		t.Fatalf("LAN alias changed TLS identity or host routing: %v %v", gotHost, gotSNI)
	}
	if res, err := client.Get(server.URL + "/v1/workers/identity"); err == nil {
		res.Body.Close()
		t.Fatal("router must refuse requests outside the original Hub origin")
	}
	wrongOrigin := "https://different-hub.invalid"
	wrong, client, err := newWorkerRouter(wrongOrigin, certificate)
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.CloseIdleConnections()
	if err := wrong.use(alias); err != nil {
		t.Fatal(err)
	}
	if res, err := client.Get(wrongOrigin + "/v1/workers/identity"); err == nil {
		res.Body.Close()
		t.Fatal("LAN alias must retain hostname verification even with a trust anchor")
	}
}

func TestWorkerTunnelReusesDeviceAndReplaysProgress(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("requires a native Worker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	t.Setenv(supervisedEnv, "0")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	tunnel := httptest.NewUnstartedServer(nil)
	t.Cleanup(tunnel.Close)
	var primary, fallback workerNetwork
	var blocked atomic.Bool
	var tunneledChecks atomic.Int64
	decorate := func(next http.Handler) http.Handler {
		routed := primary.decorate(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if blocked.Load() && strings.HasPrefix(r.URL.Path, "/v1/workers/") {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			routed.ServeHTTP(w, r)
		})
	}
	home := t.TempDir()
	s, admin, cfg, path := startConfiguredWorker(t, ctx, "", func(c *Config) {
		c.CodexHome = home
		c.ObserveAllAgentSessions = true
		c.ObserveSince = time.Now().UnixMilli()
	}, decorate, func(h *hub.Server) {
		handler := fallback.decorate(h.WorkerHandler())
		tunnel.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/workers/updates/check" {
				tunneledChecks.Add(1)
			}
			handler.ServeHTTP(w, r)
		})
		tunnel.StartTLS()
		if err := h.ConfigureWorkerNetwork(protocol.WorkerEndpoints{Tunnel: tunnel.URL}, nil); err != nil {
			t.Fatal(err)
		}
	})
	waitFor(t, ctx, func() bool { return readWorkerEndpoints(path, cfg).Tunnel == tunnel.URL })
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Connection == "direct" })

	rollout := testRollout(t, home, "route-session", cfg.Projects[0].Root)
	session := protocol.SessionID(cfg.DeviceID, "manual", "route-session")
	writeRollout(t, rollout, time.Now(), "response_item", assistantMessage("Before route change"))
	waitTimeline(t, ctx, s, admin, session, "Before route change")
	fallback.setOffline(true)
	blocked.Store(true)
	primary.setOffline(true)
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && !d.Online })
	writeRollout(t, rollout, time.Now(), "response_item", assistantMessage("Buffered while both routes were down"))
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	waitFor(t, ctx, func() bool {
		var pending bool
		err := box.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM outbox WHERE json_extract(body,'$.text')=?)",
			"Buffered while both routes were down").Scan(&pending)
		if err != nil {
			t.Fatal(err)
		}
		return pending
	})
	fallback.setOffline(false)
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Connection == "tunnel" })
	waitTimeline(t, ctx, s, admin, session, "Buffered while both routes were down")
	if _, err := CheckWorkerUpdate(ctx, path); err != nil || tunneledChecks.Load() == 0 {
		t.Fatalf("signed Worker HTTP request did not use the tunnel: %v", err)
	}
	events := readJSON[[]protocol.Event](t, s, admin, "/v1/admin/sessions/"+session+"/events")
	var count int
	for _, event := range events {
		if event.Text == "Buffered while both routes were down" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("outbox event was reported %d times", count)
	}
	adminCall(t, tunnel, admin, http.MethodGet, "/v1/admin/devices", http.StatusNotFound)
	adminCall(t, tunnel, admin, http.MethodGet, "/v1/app/me", http.StatusNotFound)
	var created struct{ Invite string }
	if err := json.Unmarshal(adminCall(t, s, admin, http.MethodPost, "/v1/admin/pairing-codes", http.StatusCreated), &created); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(t.TempDir(), "worker.json")
	if err := PairWithInvite(ctx, remote, "remote worker", created.Invite); err != nil {
		t.Fatal(err)
	}
	paired, err := Load(remote)
	if err != nil || paired.Hub != cfg.Hub || readWorkerEndpoints(remote, paired).Tunnel != tunnel.URL {
		t.Fatalf("remote enrollment did not save the original Hub and route: %v", err)
	}
	if err := PairWithInvite(ctx, remote, "remote worker", created.Invite); err == nil {
		t.Fatal("Worker invite was accepted a second time")
	}
	primary.setOffline(false)
	blocked.Store(false)
	fallback.setOffline(true)
	waitDevice(t, ctx, s, admin, func(d protocol.Device) bool { return d.ID == cfg.DeviceID && d.Connection == "direct" })
}
