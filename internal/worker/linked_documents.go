package worker

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"agenttether/internal/protocol"
)

func sensitiveDocument(file string) bool {
	for part := range strings.SplitSeq(strings.ToLower(filepath.ToSlash(file)), "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") {
			return true
		}
		switch part {
		case "etc", "proc", "sys", "dev", "windows", "programdata", "appdata", "keychains", "private keys", "id_rsa", "id_ed25519", "shadow", "passwd", "auth.json", "kubeconfig", "login data":
			return true
		}
		for _, mark := range []string{"credential", "password", "secret", "private_key", "private-key", "apikey", "api_key", "api-key", "access_token", "access-token", "密码", "密钥"} {
			if strings.Contains(part, mark) {
				return true
			}
		}
	}
	switch strings.ToLower(filepath.Ext(file)) {
	case ".key", ".pem", ".p12", ".pfx", ".kdbx", ".jks", ".env", ".ppk":
		return true
	}
	return false
}

func reportAsset(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".avif", ".bmp", ".svg", ".css", ".woff", ".woff2":
		return true
	}
	return false
}

// The Hub verifies the message and signs each resource URL. A document outside
// the workspace grants no access to neighbouring documents or parent paths.
func readLinkedDocument(entry, target *url.URL) (int, string, string, []byte) {
	original, abs := protocol.SessionFilePath(entry)
	file, full := protocol.SessionFilePath(target)
	original, file = filepath.FromSlash(original), filepath.FromSlash(file)
	denied := func() (int, string, string, []byte) { return http.StatusForbidden, "", "", nil }
	if !abs || !full || !filepath.IsAbs(original) || !filepath.IsAbs(file) || sensitiveDocument(original) || sensitiveDocument(file) {
		return denied()
	}
	ext := strings.ToLower(filepath.Ext(original))
	if original != file {
		if ext != ".html" && ext != ".htm" && ext != ".md" && ext != ".markdown" && ext != ".css" {
			return denied()
		}
		if filepath.Dir(original) != filepath.Dir(file) || !reportAsset(strings.ToLower(filepath.Ext(file))) {
			return denied()
		}
	} else if !reportAsset(ext) {
		switch ext {
		case ".md", ".markdown", ".txt", ".log", ".sql", ".html", ".htm", ".csv", ".tsv", ".pdf", ".xlsx", ".xls", ".json", ".xml", ".yaml", ".yml", ".go", ".py", ".java", ".js", ".ts", ".tsx", ".jsx", ".rs", ".c", ".cpp", ".h", ".cs", ".kt", ".swift", ".sh", ".ps1":
		default:
			return denied()
		}
	}
	// Pin the directory and refuse symlinks, including links in parent paths.
	dir := filepath.Dir(file)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir || sensitiveDocument(resolved) {
		return denied()
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return denied()
	}
	defer root.Close()
	name := filepath.Base(file)
	info, err := root.Lstat(name)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	if !info.Mode().IsRegular() {
		return denied()
	}
	status, media, final, data := readReportFile(root, name, target)
	if status == http.StatusOK && !reportAsset(strings.ToLower(filepath.Ext(file))) {
		lower := strings.ToLower(string(data))
		for _, token := range []string{"private key-----", "\"access_token\":", "\"private_key\":", "\"client_secret\":"} {
			if strings.Contains(lower, token) {
				return denied()
			}
		}
	}
	return status, media, final, data
}
