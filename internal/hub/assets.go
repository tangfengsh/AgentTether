package hub

import (
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

func (s *Server) ServeWeb(dir string) error {
	if dir == "" {
		return nil
	}
	files := os.DirFS(dir)
	info, err := fs.Stat(files, "index.html")
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("web index must be a regular file")
	}
	server := http.FileServerFS(files)
	launcher := readStandbyLauncher(files)
	s.assets = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1" {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Accept-CH", browserDeviceHints)
			if launcher != nil && launcher.serveIndex(s, w, r) {
				return
			}
			server.ServeHTTP(w, r)
			return
		}
		if !fs.ValidPath(name) {
			http.NotFound(w, r)
			return
		}
		for _, part := range strings.Split(name, "/") {
			if strings.HasPrefix(part, ".") {
				http.NotFound(w, r)
				return
			}
		}
		info, err := fs.Stat(files, name)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(name, "_expo/static/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			if launcher != nil && name == launcher.bundle {
				launcher.allowStandby(s, w, r)
			}
			if strings.HasSuffix(name, ".js") && serveCompressedAsset(w, r, files, name, "text/javascript; charset=utf-8") {
				return
			}
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if filename, ok := strings.CutPrefix(name, "desktop-releases/"); ok {
			digest, suffix, _ := strings.Cut(filename, ".")
			hash, err := hex.DecodeString(digest)
			signedBinary := err == nil && len(hash) == 32 && (suffix == "bin" || suffix == "bin.gz")
			repairTool := filename == "AgentTether-Upgrade.exe"
			if filename == "AgentTether-Windows.zip" {
				// The first manual install downloads both architectures over the public relay.
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
				w.Header().Set("Content-Disposition", "attachment; filename=AgentTether-Windows.zip")
			}
			if signedBinary || repairTool || filename == "AgentTether-Upgrade.exe.gz" {
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
				if (suffix == "bin" || repairTool) && serveCompressedAsset(w, r, files, name, "application/octet-stream") {
					return
				}
			}
		}
		server.ServeHTTP(w, r)
	})
	return nil
}

func acceptsGzip(r *http.Request) bool {
	return encodingWeight(r, "gzip") > 0
}

func encodingWeight(r *http.Request, name string) float64 {
	for _, coding := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		encoding, parameters, _ := strings.Cut(coding, ";")
		if !strings.EqualFold(strings.TrimSpace(encoding), name) {
			continue
		}
		if strings.TrimSpace(parameters) == "" {
			return 1
		}
		param, raw, ok := strings.Cut(parameters, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(param), "q") {
			return 0
		}
		if value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && value > 0 && value <= 1 {
			return value
		}
		return 0
	}
	return 0
}

func serveCompressedAsset(w http.ResponseWriter, r *http.Request, files fs.FS, name, contentType string) bool {
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Header.Get("Range") != "" {
		return false
	}
	gz := encodingWeight(r, "gzip")
	br := 0.0
	if strings.HasSuffix(name, ".js") {
		br = encodingWeight(r, "br")
	}
	// Older installations may have just the gzip file. Respect explicit
	// weights and only use the smaller Brotli representation when offered.
	if br > 0 && br >= gz && serveEncodedFile(w, r, files, name, contentType, ".br", "br") {
		return true
	}
	if gz > 0 && serveEncodedFile(w, r, files, name, contentType, ".gz", "gzip") {
		return true
	}
	return br > 0 && br < gz && serveEncodedFile(w, r, files, name, contentType, ".br", "br")
}

func serveEncodedFile(w http.ResponseWriter, r *http.Request, files fs.FS, name, contentType, suffix, encoding string) bool {
	file, err := files.Open(name + suffix)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	reader, seekable := file.(io.ReadSeeker)
	if err != nil || !info.Mode().IsRegular() || !seekable {
		return false
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Encoding", encoding)
	http.ServeContent(w, r, path.Base(name), info.ModTime(), reader)
	return true
}

func securityHeaders(origin string, next http.Handler, peers ...string) http.HandlerFunc {
	connect := "'self' " + strings.Replace(origin, "https:", "wss:", 1)
	for _, peer := range peers {
		if peer != "" {
			connect += " " + peer
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(self), microphone=(self), geolocation=()")
		// React Native Web injects styles at runtime. The application has no inline scripts.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src "+connect+"; img-src 'self' data:; font-src 'self' data:; worker-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	}
}
