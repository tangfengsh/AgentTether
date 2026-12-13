package hub

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"agenttether/internal/protocol"
)

const harmonyReleasePrefix = "/v1/app/harmony-releases/"
const harmonyBundle = "com.agenttether.harmony"

var harmonyInstallPage = template.Must(template.New("harmony-install").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>安装 AgentTether</title>
<style>
body { color-scheme: light dark; font: 1rem system-ui; max-width: 30rem; margin: 3rem auto; padding: 0 1.25rem; }
a { display: inline-block; padding: .75rem 1rem; border: 1px solid; border-radius: .5rem; }
</style>
</head>
<body>
<main>
<h1>AgentTether v{{.Version}}</h1>
<p>请在华为浏览器打开此页，并在系统界面确认安装。</p>
<a href="{{.InstallURL}}">下载安装</a>
</main>
</body>
</html>`))

type harmonyRelease struct {
	VersionCode int    `json:"versionCode"`
	VersionName string `json:"versionName"`
	Manifest    string `json:"manifest"`
}

type harmonyManifest struct {
	App struct {
		BundleName   string `json:"bundleName"`
		BundleType   string `json:"bundleType"`
		VersionCode  int    `json:"versionCode"`
		VersionName  string `json:"versionName"`
		DeployDomain string `json:"deployDomain"`
		Icons        struct {
			Normal string `json:"normal"`
			Large  string `json:"large"`
		} `json:"icons"`
		Modules []struct {
			Type        string `json:"type"`
			PackageURL  string `json:"packageUrl"`
			PackageHash string `json:"packageHash"`
		} `json:"modules"`
	} `json:"app"`
	Sign string `json:"sign"`
}

// SetHarmonyReleases opens the operator's read-only directory of signed HarmonyOS releases.
func (s *Server) SetHarmonyReleases(directory string) error {
	if directory == "" {
		return nil
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	s.harmonyReleases = root
	return nil
}

func readReleaseFile(root *os.Root, name string, limit int64) ([]byte, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("invalid release file")
	}
	return io.ReadAll(io.LimitReader(file, limit))
}

func (s *Server) latestHarmonyRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	root := s.harmonyReleases
	if root == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	current, err := readReleaseFile(root, "latest", 128)
	if errors.Is(err, fs.ErrNotExist) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	id := strings.TrimSpace(string(current))
	if err != nil || !validSecret(id) {
		fail(w, http.StatusServiceUnavailable, "invalid HarmonyOS release pointer")
		return
	}
	release, err := loadHarmonyRelease(root, s.appOrigin(r), id)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	write(w, http.StatusOK, release)
}

func loadHarmonyRelease(root *os.Root, origin, id string) (harmonyRelease, error) {
	var descriptor harmonyManifest
	data, err := readReleaseFile(root, id+"/manifest.json5", 1<<20)
	if err != nil || json.Unmarshal(data, &descriptor) != nil || !descriptor.valid(origin, id) {
		return harmonyRelease{}, errors.New("HarmonyOS release is invalid for this Hub address")
	}
	for _, name := range []string{"entry.hap", "icon.png", "icon-large.png"} {
		info, err := root.Stat(id + "/" + name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return harmonyRelease{}, errors.New("HarmonyOS release files are missing")
		}
	}
	return harmonyRelease{
		VersionCode: descriptor.App.VersionCode, VersionName: descriptor.App.VersionName,
		Manifest: harmonyReleasePrefix + id + "/manifest.json5",
	}, nil
}

func (s *Server) serveHarmonyInstallPage(w http.ResponseWriter, r *http.Request, id string) {
	origin := s.appOrigin(r)
	release, err := loadHarmonyRelease(s.harmonyReleases, origin, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	page := struct {
		Version    string
		InstallURL template.URL
	}{
		Version: release.VersionName,
		// The fixed deep link wraps the validated manifest URL on this Hub.
		InstallURL: template.URL("store://enterprise/manifest?url=" + url.QueryEscape(origin+release.Manifest)),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_ = harmonyInstallPage.Execute(w, page)
}

func (m harmonyManifest) valid(origin, id string) bool {
	app := m.App
	hub, err := url.Parse(origin)
	if err != nil || hub.Scheme != "https" || net.ParseIP(hub.Hostname()) != nil || app.DeployDomain != hub.Hostname() ||
		app.BundleName != harmonyBundle || app.BundleType != "app" || app.VersionCode <= 0 ||
		!protocol.ValidReleaseVersion(app.VersionName) || strings.TrimSpace(m.Sign) == "" || len(app.Modules) != 1 {
		return false
	}
	base := origin + harmonyReleasePrefix + id + "/"
	entry := app.Modules[0]
	hash, err := hex.DecodeString(entry.PackageHash)
	return err == nil && len(hash) == 32 && entry.Type == "entry" && entry.PackageURL == base+"entry.hap" &&
		app.Icons.Normal == base+"icon.png" && app.Icons.Large == base+"icon-large.png"
}

func (s *Server) harmonyReleaseAsset(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("release"), r.PathValue("asset")
	if s.harmonyReleases == nil || !validSecret(id) {
		http.NotFound(w, r)
		return
	}
	var contentType string
	switch name {
	case "install":
		s.serveHarmonyInstallPage(w, r, id)
		return
	case "manifest.json5":
		contentType = "application/json"
	case "entry.hap":
		contentType = "application/octet-stream"
	case "icon.png", "icon-large.png":
		contentType = "image/png"
	default:
		http.NotFound(w, r)
		return
	}
	file, err := s.harmonyReleases.Open(id + "/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, no-store")
	// The system installer fetches the unguessable release URL and uses HEAD and Range requests.
	http.ServeContent(w, r, name, info.ModTime(), file)
}
