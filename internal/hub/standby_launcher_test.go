package hub

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestStandbyLauncherPinsOnlyPairedPublicBundle(t *testing.T) {
	const primary = "https://primary.test:9001"
	const standby = "https://standby.test"
	const bundle = "/_expo/static/js/web/index-0123456789abcdef0123456789abcdef.js"
	const entry = `<script src="` + bundle + `" defer></script>`
	const index = `<html><head>` + launcherTag + `</head><body><div id="root"></div>` + entry + `</body></html>`
	const script = "window.bootCount++"
	sum := sha512.Sum384([]byte(script))
	hash := "sha384-" + base64.StdEncoding.EncodeToString(sum[:])
	web := t.TempDir()
	if err := os.MkdirAll(filepath.Join(web, filepath.Dir(bundle)), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(web, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", index)
	write(bundle, script)
	write(bundle+".br", "compressed")
	write("appearance.js", "/* theme */")
	s := &Server{origin: "https://localhost"}
	if err := s.ServeWeb(web); err != nil {
		t.Fatal(err)
	}
	get := func(site, path, origin string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, site+path, nil)
		if site != s.origin {
			s.mobileWebOrigin = site
			req = req.WithContext(context.WithValue(req.Context(), mobileWebKey{}, true))
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Accept-Encoding", "br, gzip")
		w := httptest.NewRecorder()
		securityHeaders(site, s.assets, s.peerWeb(site)).ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d for %s", w.Code, path)
		}
		return w
	}
	original := func(site, page string) {
		t.Helper()
		w := get(site, "/", "")
		if w.Body.String() != page || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self';") {
			t.Fatalf("unexpected launcher or CSP for %s", site)
		}
	}
	original(standby, index)
	s.cluster = &hubCluster{options: ClusterOptions{Node: protocol.OfficeHub, HomeWeb: primary, OfficeWeb: standby}}
	original(s.origin, index)
	w := get(standby, "/?session=private", "")
	for _, fragment := range []string{`data-primary="` + primary + `"`, `data-src="` + bundle + `"`, `data-integrity="` + hash + `"`} {
		if !strings.Contains(w.Body.String(), fragment) {
			t.Errorf("missing %s", fragment)
		}
	}
	if strings.Contains(w.Body.String(), entry) || strings.Contains(w.Body.String(), "private") ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self' '"+hash+"';") {
		t.Fatal("expected single launch with a pinned script and no navigation data")
	}
	if get(standby, bundle, primary).Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("standby unexpectedly accepted cross-origin access")
	}
	s.cluster.options.Node = protocol.HomeHub
	original(primary, index)
	for _, tt := range []struct{ site, path, origin, allow string }{
		{primary, bundle, standby, standby},
		{primary, bundle, standby + ".other.test", ""},
		{primary, bundle, "null", ""},
		{primary, "/", standby, ""},
		{primary, "/appearance.js", standby, ""},
		{s.origin, bundle, standby, ""},
	} {
		h := get(tt.site, tt.path, tt.origin).Header()
		if h.Get("Access-Control-Allow-Origin") != tt.allow || h.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("unexpected asset access for %+v", tt)
		}
		if tt.allow != "" && (h.Get("Content-Encoding") != "br" || !strings.Contains(strings.Join(h.Values("Vary"), ","), "Origin")) {
			t.Fatal("missing origin variation on compressed response")
		}
	}
	s.cluster.options.Node = protocol.OfficeHub
	for _, page := range []string{strings.Replace(index, "?v=2", "", 1), index + entry, strings.Replace(index, ".js\" defer", ".js?x\" defer", 1)} {
		write("index.html", page)
		if err := s.ServeWeb(web); err != nil {
			t.Fatal(err)
		}
		original(standby, page)
	}
}
