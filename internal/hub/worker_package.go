package hub

import (
	"archive/zip"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

// SetWindowsWorkerPackage configures the static installation package before serving HTTP.
func (s *Server) SetWindowsWorkerPackage(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("Windows Worker package must be a regular file")
	}
	s.windowsWorkerZIP = path
	s.windowsWorkerVersion = bundledWorkerVersion(path)
	return nil
}

func bundledWorkerVersion(path string) string {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return ""
	}
	defer archive.Close()
	entry, err := archive.Open("worker-version.txt")
	if err != nil {
		return ""
	}
	defer entry.Close()
	raw, err := io.ReadAll(io.LimitReader(entry, 70))
	version := strings.TrimSpace(string(raw))
	if err != nil || len(raw) == 70 || !protocol.ValidReleaseVersion(version) {
		return ""
	}
	return version
}

func (s *Server) publishedWorkerVersions() (map[string][]protocol.PublishedWorkerVersion, string) {
	catalog := make(map[string][]protocol.PublishedWorkerVersion, 2)
	latest := s.windowsWorkerVersion
	for _, platform := range []string{"windows", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			version := ""
			if platform == "windows" && arch == "amd64" {
				version = s.windowsWorkerVersion
			}
			if release := s.workerReleases.latest(platform, arch); release != nil {
				if version == "" || protocol.WorkerVersionNewer(release.Version, version) {
					version = release.Version
				}
				if _, known := protocol.WorkerVersionParts(latest); !known || protocol.WorkerVersionNewer(release.Version, latest) {
					latest = release.Version
				}
			}
			if version != "" {
				catalog[platform] = append(catalog[platform], protocol.PublishedWorkerVersion{Arch: arch, Version: version})
			}
		}
	}
	return catalog, latest
}

type deviceVersions struct {
	HubVersion           string `json:"hubVersion"`
	LatestWorkerVersion  string `json:"latestWorkerVersion,omitempty"`
	WindowsWorkerPackage bool   `json:"windowsWorkerPackage,omitempty"`
	WindowsWorkerVersion string `json:"windowsWorkerVersion,omitempty"`
}

func (s *Server) deviceVersions(latest string) deviceVersions {
	return deviceVersions{
		HubVersion: protocol.ReleaseVersion, LatestWorkerVersion: latest,
		WindowsWorkerPackage: s.windowsWorkerZIP != "", WindowsWorkerVersion: s.windowsWorkerVersion,
	}
}

func (s *Server) addPublishedWorkerVersions(devices []protocol.Device) string {
	catalog, latest := s.publishedWorkerVersions()
	for i := range devices {
		d := &devices[i]
		for _, release := range catalog[d.Platform] {
			if d.WorkerArch == "" || release.Arch == d.WorkerArch {
				d.WorkerReleases = append(d.WorkerReleases, release)
			}
		}
	}
	return latest
}

func (s *Server) downloadWindowsWorker(w http.ResponseWriter, r *http.Request) {
	if s.windowsWorkerZIP == "" {
		fail(w, http.StatusNotFound, "Windows 接入包暂未提供")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Content-Type", "application/zip")
	filename := "AgentTether-Windows-x64"
	if s.windowsWorkerVersion != "" {
		filename += "-v" + s.windowsWorkerVersion
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`.zip"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeFile(w, r, s.windowsWorkerZIP)
}

func (s *Server) downloadMacWorker(w http.ResponseWriter, r *http.Request) {
	arch := r.PathValue("arch")
	release := s.workerReleases.latest("darwin", arch)
	if release == nil {
		fail(w, http.StatusNotFound, "macOS 接入包暂未提供")
		return
	}
	file, err := s.workerReleases.root.Open(release.BinaryName())
	if err != nil {
		internalError(w, err)
		return
	}
	defer file.Close()
	name := "agenttether-worker-darwin-" + arch
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, name, time.Time{}, file)
}
