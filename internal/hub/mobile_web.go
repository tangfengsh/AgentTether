package hub

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"agenttether/internal/protocol"
)

const (
	mobileWebClient           = "mobile-web"
	mobileLinkGrant           = "mobile-link"
	mobileAppLinkGrant        = "mobile-app-link"
	mobileLiveGrant           = "mobile-live"
	mobileNativeLiveGrant     = "hub-pair-native-live"
	mobileNativeSessionPrefix = "app-mobile-"
)

type mobileWebKey struct{}

func isMobileWeb(r *http.Request) bool {
	enabled, _ := r.Context().Value(mobileWebKey{}).(bool)
	return enabled
}

func mobileNativeLive(r *http.Request) bool {
	_, err := r.Cookie(appCookie)
	return isMobileWeb(r) && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && errors.Is(err, http.ErrNoCookie)
}

func localOnlyPhoneOrigin(origin string) bool {
	address, err := url.Parse(origin)
	if err != nil || address.Hostname() == "" {
		return true
	}
	host := strings.TrimSuffix(strings.ToLower(address.Hostname()), ".")
	ip := net.ParseIP(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip.IsLoopback() || ip.IsUnspecified()
}

func (s *Server) appOrigin(r *http.Request) string {
	if isMobileWeb(r) {
		return s.mobileWebOrigin
	}
	return s.origin
}

// EnableMobileWeb configures the public entrance. On a shared HTTPS origin it
// also serves the authenticated Worker and Hub exchange routes.
// Call it before starting either HTTP server.
func (s *Server) EnableMobileWeb(rawOrigin string) (http.Handler, error) {
	origin, err := protocol.Origin(rawOrigin)
	if err != nil {
		return nil, err
	}
	publicURL, _ := url.Parse(origin)
	privateURL, _ := url.Parse(s.origin)
	if publicURL.Hostname() == privateURL.Hostname() {
		return nil, errors.New("mobile Web must use a separate hostname for its session cookie")
	}
	if s.assets == nil {
		return nil, errors.New("mobile Web requires the Web bundle")
	}
	if s.cluster != nil {
		expected := s.cluster.options.OfficeWeb
		if s.cluster.options.Node == protocol.HomeHub {
			expected = s.cluster.options.HomeWeb
		}
		if origin != expected {
			return nil, errors.New("public mobile URL must match this Hub pair node")
		}
	}
	s.mobileWebOrigin = origin
	mux := http.NewServeMux()
	s.appCommonRoutes(mux)
	s.registerHubJoinPublic(mux)
	s.primaryUpdateRoutes(mux, false)
	if s.cluster != nil {
		s.updateRelayRoutes(mux, s.cluster.options)
	}
	browserLive := s.operator(s.appLive)
	mux.HandleFunc("GET /v1/app/live", func(w http.ResponseWriter, r *http.Request) {
		if mobileNativeLive(r) {
			s.appLive(w, r)
			return
		}
		browserLive(w, r)
	})
	mux.Handle("GET /", s.assets)
	mobile := securityHeaders(origin, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-AgentTether-Mobile-Web", "1")
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mobileWebKey{}, true)))
	}), s.peerWeb(origin))
	if origin != s.workerEndpoints.Tunnel {
		return mobile, nil
	}
	public := http.NewServeMux()
	worker := s.WorkerHandler()
	public.Handle("/v1/workers/", worker)
	if s.cluster != nil {
		public.Handle(replicaRoute, worker)
		public.Handle(skillAdminRelay, worker)
	}
	public.Handle("/", mobile)
	return public, nil
}
