package protocol

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	MaxLocalReportBytes = 12 << 20
	MaxLocalReportReads = 4
	LocalReportProof    = "local-report"
	reportArtifactHost  = "report.invalid"
	reportFileHost      = "file.report.invalid"
)

// ProjectOnlyMessageFile is a relative entry by design. Older session-file
// Workers still check sensitive paths but never enable their absolute linked-
// document exception. The actual requested path remains in URL.
const ProjectOnlyMessageFile = "http://file.report.invalid/relative/project-only"

type LocalReportRead struct {
	// MessageFile is the verified link or ProjectOnlyMessageFile.
	MessageFile string           `json:"messageFile,omitempty"`
	ID          string           `json:"id"`
	URL         string           `json:"url"`
	FromMessage bool             `json:"fromMessage,omitempty"`
	Artifact    string           `json:"artifact,omitempty"`
	FileScope   *SessionDiffRead `json:"fileScope,omitempty"`
}

func (read LocalReportRead) Resource(raw string) (*url.URL, error) {
	if read.FileScope != nil {
		return SessionFileReportResource(raw)
	}
	if read.Artifact == "" && !read.FromMessage {
		return LocalReportURL(raw)
	}
	return LocalReportResource(raw, read.Artifact != "")
}

// LocalReportURL validates an explicitly shared loopback source.
func LocalReportURL(raw string) (*url.URL, error) {
	return parseHTTPReportURL(raw, false)
}

// MessageReportURL also accepts literal private IP addresses. The Worker
// checks that a private address is assigned to one of its own interfaces.
func MessageReportURL(raw string) (*url.URL, error) {
	return parseHTTPReportURL(raw, true)
}

func IsLANReportURL(target *url.URL) bool {
	_, ok := lanReportIP(target.Hostname())
	return ok
}

func lanReportIP(host string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(host)
	return ip, err == nil && ip.Zone() == "" && !ip.Is4In6() && ip.IsPrivate()
}

func parseHTTPReportURL(raw string, fromMessage bool) (*url.URL, error) {
	invalid := errors.New("expected a local HTTP report URL with an explicit port")
	u, ok := parseLocalReportURL(raw)
	if !ok {
		return nil, invalid
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	if host != "127.0.0.1" && host != "::1" {
		ip, ok := lanReportIP(host)
		if !fromMessage || !ok {
			return nil, invalid
		}
		host = ip.String()
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, invalid
	}
	u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return u, nil
}

// ArtifactReportURL gives a Codex visualization a virtual origin for resolving
// assets. Only the Worker resolves the original path against its Codex home.
func ArtifactReportURL(file string) (*url.URL, error) {
	slashed := strings.ReplaceAll(file, `\`, "/")
	base := path.Base(slashed)
	ext := strings.ToLower(path.Ext(base))
	if len(file) > 3072 || strings.IndexFunc(file, unicode.IsControl) >= 0 || (ext != ".html" && ext != ".htm") ||
		(!path.IsAbs(slashed) && (len(slashed) < 3 || slashed[1:3] != ":/")) {
		return nil, errors.New("expected a local visualization HTML file")
	}
	return LocalReportResource((&url.URL{Scheme: "http", Host: reportArtifactHost, Path: "/" + base}).String(), true)
}

func LocalReportResource(raw string, artifact bool) (*url.URL, error) {
	if !artifact {
		return MessageReportURL(raw)
	}
	u, ok := parseLocalReportURL(raw)
	if !ok || u.Host != reportArtifactHost {
		return nil, errors.New("invalid visualization resource")
	}
	return u, nil
}

var fileLineSuffix = regexp.MustCompile(`:([0-9]+)(?::[0-9]+)?$`)

func driveFilePath(s string) bool {
	return len(s) >= 3 && s[1:3] == ":/" && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z'))
}

// SessionFileReportURL encodes a filesystem reference without resolving it on
// the Hub. The Worker resolves relative paths against the session directory.
func SessionFileReportURL(raw string, page *url.URL) (*url.URL, error) {
	invalid := errors.New("invalid session file reference")
	if len(raw) > 3072 || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return nil, invalid
	}
	file, fragment, _ := strings.Cut(strings.TrimSpace(raw), "#")
	file = strings.ReplaceAll(file, `\`, "/")
	if strings.HasPrefix(strings.ToLower(file), "file://") {
		address, err := url.Parse(file)
		if err != nil || address.User != nil || address.RawQuery != "" || (address.Host != "" && !strings.EqualFold(address.Host, "localhost")) {
			return nil, invalid
		}
		file = address.Path
		if strings.HasPrefix(file, "/") && driveFilePath(file[1:]) {
			file = file[1:]
		}
	} else if decoded, err := url.PathUnescape(file); err == nil {
		file = decoded
	}
	file = strings.ReplaceAll(file, `\`, "/")
	if suffix := fileLineSuffix.FindStringSubmatchIndex(file); suffix != nil {
		if fragment == "" {
			fragment = "L" + file[suffix[2]:suffix[3]]
		}
		file = file[:suffix[0]]
	}
	drive := driveFilePath(file)
	name := file
	if drive {
		name = file[2:]
	}
	if name == "" || strings.HasPrefix(name, "//") || strings.ContainsAny(name, ":%\\") ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, invalid
	}
	absolute := drive || path.IsAbs(file)
	if !absolute && page != nil {
		base, baseAbsolute := SessionFilePath(page)
		if !baseAbsolute {
			return nil, invalid
		}
		file = path.Join(path.Dir(base), file)
		drive = driveFilePath(file)
		absolute = drive || path.IsAbs(file)
		if !absolute {
			return nil, invalid
		}
	}
	if drive {
		file = file[:2] + path.Clean(file[2:])
	} else {
		file = path.Clean(file)
	}
	if file == "." || file == ".." || file == "/" || strings.HasPrefix(file, "../") || (drive && len(file) == 3) {
		return nil, invalid
	}
	prefix := "/relative/"
	if absolute {
		prefix = "/absolute/"
	}
	return &url.URL{Scheme: "http", Host: reportFileHost, Path: prefix + strings.TrimPrefix(file, "/"), Fragment: fragment}, nil
}

func SessionFilePath(target *url.URL) (file string, absolute bool) {
	if target == nil || target.Host != reportFileHost {
		return "", false
	}
	if file, ok := strings.CutPrefix(target.Path, "/absolute/"); ok {
		if driveFilePath(file) {
			return file, true
		}
		return "/" + file, true
	}
	file, _ = strings.CutPrefix(target.Path, "/relative/")
	return file, false
}

func SessionFileReportResource(raw string) (*url.URL, error) {
	u, ok := parseLocalReportURL(raw)
	if ok && u.Host == reportFileHost && u.RawQuery == "" &&
		(strings.HasPrefix(u.Path, "/absolute/") || strings.HasPrefix(u.Path, "/relative/")) {
		file, _ := SessionFilePath(u)
		roundTrip, err := SessionFileReportURL((&url.URL{Path: file}).EscapedPath(), nil)
		if err == nil && roundTrip.Path == u.Path {
			return u, nil
		}
	}
	return nil, errors.New("invalid session file resource")
}

func parseLocalReportURL(raw string) (*url.URL, bool) {
	if len(raw) > 3072 || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Opaque != "" {
		return nil, false
	}
	if u.Path == "" {
		u.Path = "/"
	}
	clean := path.Clean(u.Path)
	if !strings.HasPrefix(u.Path, "/") || strings.ContainsAny(u.Path, "\\%") ||
		strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || (u.Path != clean && u.Path != clean+"/") {
		return nil, false
	}
	u.RawPath = ""
	u.ForceQuery = false
	return u, true
}

func LocalReportInScope(target, source *url.URL) bool {
	base := strings.TrimSuffix(source.Path, "/")
	return target.Host == source.Host && (target.Path == base || strings.HasPrefix(target.Path, base+"/"))
}
