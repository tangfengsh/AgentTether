package worker

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"agenttether/internal/protocol"
)

type workerAddress struct {
	origin string
	lan    bool
}

func workerAddresses(hub string, e protocol.WorkerEndpoints) []workerAddress {
	addresses := []workerAddress{{origin: hub}}
	if e.LAN != "" {
		addresses = append(addresses, workerAddress{origin: e.LAN, lan: true})
	}
	if e.Tunnel != "" {
		addresses = append(addresses, workerAddress{origin: e.Tunnel})
	}
	return addresses
}

type activeWorkerRoute struct {
	address   workerAddress
	host      string
	transport http.RoundTripper
	owned     *http.Transport
}

// workerRouter changes only the transport destination. All Worker callers
// continue signing and addressing requests with the original Hub identity.
type workerRouter struct {
	hub     *url.URL
	direct  http.RoundTripper
	current atomic.Pointer[activeWorkerRoute]
}

func newWorkerRouter(hub, certificate string) (*workerRouter, *http.Client, error) {
	direct, err := hubClient(certificate)
	if err != nil {
		return nil, nil, err
	}
	origin, err := url.Parse(hub)
	if err != nil {
		return nil, nil, err
	}
	rt := &workerRouter{hub: origin, direct: roundTripper(direct)}
	if err := rt.use(workerAddress{origin: hub}); err != nil {
		return nil, nil, err
	}
	client := *direct
	client.Transport = rt
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return rt, &client, nil
}

func roundTripper(client *http.Client) http.RoundTripper {
	if client.Transport != nil {
		return client.Transport
	}
	return http.DefaultTransport
}

func (r *workerRouter) use(address workerAddress) error {
	if current := r.current.Load(); current != nil && current.address == address {
		return nil
	}
	target, err := url.Parse(address.origin)
	if err != nil {
		return err
	}
	next := &activeWorkerRoute{address: address, host: target.Host, transport: r.direct}
	switch {
	case address.lan:
		base, ok := r.direct.(*http.Transport)
		if !ok {
			return errors.New("LAN aliases require a native TLS transport")
		}
		transport := base.Clone()
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		transport.TLSClientConfig.ServerName = r.hub.Hostname()
		transport.Proxy = nil
		next.owned, next.transport = transport, transport
	case address.origin != r.hub.String():
		// A separate HTTPS tunnel uses its own hostname and system trust.
		next.transport = roundTripper(httpClient)
	}
	if previous := r.current.Swap(next); previous != nil && previous.owned != nil {
		previous.owned.CloseIdleConnections()
	}
	return nil
}

func (r *workerRouter) CloseIdleConnections() {
	if route := r.current.Load(); route != nil && route.owned != nil {
		route.owned.CloseIdleConnections()
	}
}

func (r *workerRouter) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != r.hub.Host {
		return nil, errors.New("refusing a request outside the configured Hub origin")
	}
	route := r.current.Load()
	if route.host == r.hub.Host {
		return route.transport.RoundTrip(req)
	}
	forward := req.Clone(req.Context())
	forward.URL.Host = route.host
	if route.address.lan {
		forward.Host = r.hub.Host
	} else {
		forward.Host = route.host
	}
	return route.transport.RoundTrip(forward)
}

type cachedWorkerEndpoints struct {
	Hub       string                   `json:"hub"`
	DeviceID  string                   `json:"deviceId"`
	Endpoints protocol.WorkerEndpoints `json:"endpoints"`
}

func readWorkerEndpoints(path string, cfg Config) protocol.WorkerEndpoints {
	var cached cachedWorkerEndpoints
	if readLocalUpdate(path+".routes.json", &cached) != nil || cached.Hub != cfg.Hub ||
		cached.DeviceID != cfg.DeviceID || cached.Endpoints.Validate(cfg.Hub) != nil {
		return protocol.WorkerEndpoints{}
	}
	return cached.Endpoints
}

func rememberWorkerEndpoints(path string, cfg Config, endpoints protocol.WorkerEndpoints) error {
	if err := endpoints.Validate(cfg.Hub); err != nil {
		return err
	}
	if endpoints == readWorkerEndpoints(path, cfg) {
		return nil
	}
	return writeLocalUpdate(path+".routes.json", cachedWorkerEndpoints{Hub: cfg.Hub, DeviceID: cfg.DeviceID, Endpoints: endpoints})
}

func rememberEnrollmentRoutes(path string, cfg Config, invite protocol.WorkerInvite) error {
	if err := rememberWorkerEndpoints(path, cfg, invite.Endpoints); err != nil {
		return err
	}
	if invite.HubPair != nil {
		return rememberHubPair(path, cfg, *invite.HubPair)
	}
	return nil
}

func pickEnrollmentRoute(ctx context.Context, router *workerRouter, client *http.Client, invite protocol.WorkerInvite) error {
	addresses := workerAddresses(invite.Hub, invite.Endpoints)
	if invite.HubPair != nil {
		addresses = []workerAddress{{origin: invite.HubPair.HomeWorker}}
	}
	for _, address := range addresses {
		if err := router.use(address); err != nil {
			continue
		}
		probe, stop := context.WithTimeout(ctx, 3*time.Second)
		valid := probeWorkerHub(probe, client, invite.Hub)
		stop()
		if valid {
			return nil
		}
	}
	return errors.New("none of the invited HTTPS routes could verify the Hub")
}

func probeWorkerHub(ctx context.Context, client *http.Client, hub string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hub+"/v1/workers/identity", nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var identity struct {
		Hub     string
		Version int
	}
	return res.StatusCode == http.StatusOK &&
		json.NewDecoder(io.LimitReader(res.Body, 2048)).Decode(&identity) == nil && identity.Hub == hub && identity.Version == protocol.Version
}
