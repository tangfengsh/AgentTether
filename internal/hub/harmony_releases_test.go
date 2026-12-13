package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestHarmonyReleaseDistribution(t *testing.T) {
	const mobileOrigin = "https://phone.example.test"
	const privateOrigin = "https://hub.example.test"
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), privateOrigin, protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	put := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	web := t.TempDir()
	put(filepath.Join(web, "index.html"), "AgentTether")
	if err := h.ServeWeb(web); err != nil {
		t.Fatal(err)
	}
	releases := t.TempDir()
	if err := h.SetHarmonyReleases(releases); err != nil {
		t.Fatal(err)
	}
	mobile, err := h.EnableMobileWeb(mobileOrigin)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := h.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, token, err := createAppSession(t.Context(), tx, mobileWebClient, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	latest := harmonyReleasePrefix + "latest"
	request := func(method, path, bytes string, signedIn bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, mobileOrigin+path, nil)
		if signedIn {
			req.AddCookie(&http.Cookie{Name: appCookie, Value: token})
		}
		if bytes != "" {
			req.Header.Set("Range", bytes)
		}
		response := httptest.NewRecorder()
		mobile.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s: status %d, want %d, %s", method, path, response.Code, status, response.Body.String())
		}
		return response
	}
	request("GET", latest, "", false, 401)
	request("GET", latest, "", true, 204)

	id := protocol.Token()
	folder := filepath.Join(releases, id)
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := harmonyReleasePrefix + id + "/"
	base := mobileOrigin + path
	descriptor := fmt.Sprintf(`{"app":{"bundleName":%q,"bundleType":"app","versionCode":105,"versionName":"0.1.5",
	"deployDomain":"phone.example.test","icons":{"normal":%q,"large":%q},
	"modules":[{"type":"entry","packageUrl":%q,"packageHash":%q}]},"sign":"test-signature"}`,
		harmonyBundle, base+"icon.png", base+"icon-large.png", base+"entry.hap", strings.Repeat("f", 64))
	put(filepath.Join(folder, "manifest.json5"), descriptor)
	put(filepath.Join(releases, "latest"), id+"\n")
	request("GET", latest, "", true, 503)
	request("GET", path+"install", "", false, 404)
	put(filepath.Join(folder, "entry.hap"), "1234567890")
	put(filepath.Join(folder, "icon.png"), "icon")
	put(filepath.Join(folder, "icon-large.png"), "large icon")

	response := request("GET", latest, "", true, 200)
	var release harmonyRelease
	if err := json.Unmarshal(response.Body.Bytes(), &release); err != nil ||
		release != (harmonyRelease{VersionCode: 105, VersionName: "0.1.5", Manifest: path + "manifest.json5"}) {
		t.Fatalf("unexpected release: %+v, %v", release, err)
	}
	request("GET", latest, "", false, 401)
	request("GET", harmonyReleasePrefix+"unknown/entry.hap", "", false, 404)
	request("GET", harmonyReleasePrefix+protocol.Token()+"/install", "", false, 404)
	request("GET", path+"private.p12", "", false, 404)
	install := request("GET", path+"install", "", false, 200)
	deepLink := `href="store://enterprise/manifest?url=` + url.QueryEscape(base+"manifest.json5") + `"`
	if install.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		install.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(install.Body.String(), deepLink) ||
		!strings.Contains(install.Body.String(), "AgentTether v0.1.5") {
		t.Fatalf("unexpected installation page: %s", install.Body.String())
	}
	if head := request("HEAD", path+"manifest.json5", "", false, 200); head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("installer must be able to discover the descriptor size")
	}
	if part := request("GET", path+"entry.hap", "bytes=2-4", false, 206); part.Body.String() != "345" ||
		part.Header().Get("Content-Range") != "bytes 2-4/10" {
		t.Fatalf("installer range response: %s %v", part.Body.String(), part.Header())
	}

	put(filepath.Join(folder, "manifest.json5"), strings.Replace(descriptor, base+"entry.hap", "https://untrusted.example/entry.hap", 1))
	request("GET", latest, "", true, 503)
	request("GET", path+"install", "", false, 404)
}
