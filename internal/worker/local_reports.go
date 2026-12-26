package worker

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

func (c *Config) ShareLocalReport(raw string, enabled bool) error {
	source, err := protocol.LocalReportURL(raw)
	if err != nil {
		return err
	}
	if source.RawQuery != "" || source.Fragment != "" || source.ForceQuery {
		return errors.New("provide the base URL of the report without a query or fragment")
	}
	key := source.String()
	if !enabled {
		c.LocalReports = slices.DeleteFunc(c.LocalReports, func(value string) bool { return value == key })
		return nil
	}
	if slices.Contains(c.LocalReports, key) {
		return nil
	}
	if len(c.LocalReports) >= 16 {
		return errors.New("at most 16 local report sources can be shared")
	}
	c.LocalReports = append(c.LocalReports, key)
	return nil
}

var reportTransport = &http.Transport{
	MaxIdleConns: 12, MaxIdleConnsPerHost: protocol.MaxLocalReportReads,
	IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
}

func (w *taskWorker) readLocalReport(job protocol.LocalReportRead) {
	defer func() {
		w.localReportJobs.Delete(job.ID)
		w.localReportReads.Add(-1)
		w.notify()
	}()
	ctx, cancel := context.WithTimeout(w.ctx, 7*time.Second)
	status, mediaType, finalURL, body := w.fetchLocalReport(ctx, job)
	cancel()
	query := url.Values{"status": {strconv.Itoa(status)}, "media": {mediaType}, "url": {finalURL}}
	ctx, cancel = context.WithTimeout(w.ctx, 12*time.Second)
	defer cancel()
	result, err := w.media.request(ctx, w.identity, protocol.LocalReportProof, http.MethodPost, "/v1/workers/local-report/"+job.ID+"?"+query.Encode(), body)
	if err == nil {
		result.Body.Close()
	}
}

func (w *taskWorker) fetchLocalReport(ctx context.Context, job protocol.LocalReportRead) (int, string, string, []byte) {
	target, err := job.Resource(job.URL)
	if err != nil {
		return http.StatusForbidden, "", "", nil
	}
	config, err := w.loadConfig()
	if err != nil {
		return http.StatusServiceUnavailable, "", "", nil
	}
	if job.FileScope != nil {
		if !job.FromMessage || job.Artifact != "" {
			return http.StatusForbidden, "", "", nil
		}
		return w.fetchSessionFile(ctx, config, *job.FileScope, target, job.MessageFile)
	}
	if job.Artifact != "" {
		if !job.FromMessage {
			return http.StatusForbidden, "", "", nil
		}
		return fetchVisualization(config.CodexHome, job.Artifact, target)
	}
	// Reload the grants at each read so revoking a source also stops reads from
	// an already-open preview. Do not forward any browser headers or cookies.
	allowed := func(target *url.URL) bool {
		if job.FromMessage {
			return true // The Hub verified the original link and signed this resource path.
		}
		return slices.ContainsFunc(config.LocalReports, func(raw string) bool {
			scope, err := protocol.LocalReportURL(raw)
			return err == nil && protocol.LocalReportInScope(target, scope)
		})
	}
	if !allowed(target) {
		return http.StatusForbidden, "", "", nil
	}
	transport := reportTransport
	if protocol.IsLANReportURL(target) {
		ip := net.ParseIP(target.Hostname())
		if !ownsReportAddress(ip) {
			return http.StatusForbidden, "", "", nil
		}
		// Bind the connection to this address as well as checking it. The
		// destination must still belong to this Worker at the time of dialing.
		transport = reportTransport.Clone()
		defer transport.CloseIdleConnections()
		dialer := &net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: ip}}
		transport.DialContext = dialer.DialContext
	}
	client := http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		next, err := job.Resource(req.URL.String())
		if err != nil || next.Host != target.Host || len(via) >= 4 || !allowed(next) {
			return errors.New("redirect left the shared report source")
		}
		next.Fragment = ""
		req.URL = next
		req.Header.Del("Referer")
		return nil
	}}
	target.Fragment = ""
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return http.StatusBadRequest, "", "", nil
	}
	res, err := client.Do(request)
	if err != nil {
		return http.StatusBadGateway, "", "", nil
	}
	defer res.Body.Close()
	if res.ContentLength > protocol.MaxLocalReportBytes {
		return http.StatusRequestEntityTooLarge, "", "", nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, protocol.MaxLocalReportBytes+1))
	if err != nil {
		return http.StatusBadGateway, "", "", nil
	}
	if len(data) > protocol.MaxLocalReportBytes {
		return http.StatusRequestEntityTooLarge, "", "", nil
	}
	return res.StatusCode, res.Header.Get("Content-Type"), res.Request.URL.String(), data
}

func ownsReportAddress(ip net.IP) bool {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(addresses, func(address net.Addr) bool {
		local, ok := address.(*net.IPNet)
		return ok && local.IP.Equal(ip)
	})
}

func (w *taskWorker) fetchSessionFile(ctx context.Context, cfg Config, scope protocol.SessionDiffRead, target *url.URL, messageFile string) (int, string, string, []byte) {
	cwd, _, err := w.sessionReviewWorkspace(ctx, scope)
	if err != nil {
		return http.StatusForbidden, "", "", nil
	}
	rootPath := cwd
	var workflow *workflowWorkspace
	if scope.TaskID != "" {
		workflow, err = w.workflowReviewWorkspace(ctx, scope, "")
		if err != nil {
			return http.StatusForbidden, "", "", nil
		}
		if workflow != nil {
			cwd = workflow.directory
		}
	}
	file, absolute := protocol.SessionFilePath(target)
	file = filepath.FromSlash(file)
	if absolute {
		if !filepath.IsAbs(file) {
			return http.StatusForbidden, "", "", nil
		}
	} else {
		if !filepath.IsLocal(file) {
			return http.StatusForbidden, "", "", nil
		}
		file = filepath.Join(cwd, file)
	}
	if project, ok := cfg.workspace(scope.ProjectID); ok && workflow == nil && !protocol.MemberTask(scope.TaskID) {
		rootPath, err = project.resolveRoot()
		if err != nil {
			return http.StatusForbidden, "", "", nil
		}
	}
	if messageFile != "" {
		entry, err := protocol.SessionFileReportResource(messageFile)
		if err != nil {
			return http.StatusForbidden, "", "", nil
		}
		original, abs := protocol.SessionFilePath(entry)
		if abs && filepath.IsAbs(filepath.FromSlash(original)) {
			if _, inside := sharedReportPath(rootPath, filepath.FromSlash(original)); !inside {
				if scope.Agent == protocol.AgentCodex && scope.ThreadID != "" && entry.Path == target.Path {
					if status, media, final, data := fetchCodexSessionImage(cfg.CodexHome, scope.ThreadID, file, target); status != http.StatusForbidden {
						return status, media, final, data
					}
				}
				return readLinkedDocument(entry, target)
			}
		}
		if sensitiveDocument(file) {
			return http.StatusForbidden, "", "", nil
		}
	}
	if _, ok := sharedReportPath(rootPath, file); !ok {
		if messageFile != protocol.ProjectOnlyMessageFile && absolute && scope.Agent == protocol.AgentCodex && scope.ThreadID != "" {
			return fetchCodexSessionImage(cfg.CodexHome, scope.ThreadID, file, target)
		}
		return http.StatusForbidden, "", "", nil
	}
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	if messageFile != "" && sensitiveDocument(resolved) {
		return http.StatusForbidden, "", "", nil
	}
	resource, ok := sharedReportPath(rootPath, resolved)
	if !ok {
		return http.StatusForbidden, "", "", nil
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	defer root.Close()
	// Keep the written path as the base for relative links in the document.
	final, err := protocol.SessionFileReportURL((&url.URL{Path: filepath.ToSlash(file)}).EscapedPath(), nil)
	if err != nil {
		return http.StatusForbidden, "", "", nil
	}
	return readReportFile(root, resource, final)
}

func fetchCodexSessionImage(configuredHome, thread, file string, target *url.URL) (int, string, string, []byte) {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		return http.StatusForbidden, "", "", nil
	}
	home, err := codexHome(configuredHome)
	if err != nil {
		return http.StatusServiceUnavailable, "", "", nil
	}
	// A message can reference images produced by its own Codex thread, even
	// when Codex saved them outside the working directory.
	folder := filepath.Join("generated_images", thread)
	resource, ok := sharedReportPath(filepath.Join(home, folder), file)
	if !ok {
		visualizations := filepath.Join(home, "visualizations")
		path, ok := sharedReportPath(visualizations, file)
		parts := strings.SplitN(path, string(filepath.Separator), 5)
		if !ok || len(parts) != 5 || parts[3] != thread {
			return http.StatusForbidden, "", "", nil
		}
		if _, err := time.Parse("2006/01/02", strings.Join(parts[:3], "/")); err != nil {
			return http.StatusForbidden, "", "", nil
		}
		folder = filepath.Join("visualizations", filepath.Join(parts[:4]...))
		resource = parts[4]
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	directory := filepath.Join(home, folder)
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	if relative, err := filepath.Rel(directory, resolved); err != nil || relative != "." {
		return http.StatusForbidden, "", "", nil
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	defer root.Close()
	status, _, final, data := readReportFile(root, resource, target)
	if status != http.StatusOK {
		return status, "", "", nil
	}
	media := protocol.AttachmentType(data)
	if media == "application/octet-stream" {
		return http.StatusUnsupportedMediaType, "", "", nil
	}
	return status, media, final, data
}

func sharedReportPath(root, file string) (string, bool) {
	relative, err := filepath.Rel(root, file)
	if err != nil || !filepath.IsLocal(relative) {
		return "", false
	}
	for component := range strings.SplitSeq(relative, string(filepath.Separator)) {
		if strings.HasPrefix(component, ".") {
			return "", false
		}
	}
	return relative, true
}

func fetchVisualization(configuredHome, original string, target *url.URL) (int, string, string, []byte) {
	entry, err := protocol.ArtifactReportURL(original)
	if err != nil {
		return http.StatusForbidden, "", "", nil
	}
	home, err := codexHome(configuredHome)
	if err != nil {
		return http.StatusServiceUnavailable, "", "", nil
	}
	scope := filepath.Join(home, "visualizations")
	file := filepath.FromSlash(original)
	relative, err := filepath.Rel(scope, file)
	resource := filepath.FromSlash(strings.TrimPrefix(target.Path, "/"))
	if err != nil || !filepath.IsAbs(file) || !filepath.IsLocal(relative) || !filepath.IsLocal(resource) || filepath.Base(relative) != strings.TrimPrefix(entry.Path, "/") {
		return http.StatusForbidden, "", "", nil
	}
	root, err := os.OpenRoot(scope)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	defer root.Close()
	directory, err := root.OpenRoot(filepath.Dir(relative))
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	defer directory.Close()
	return readReportFile(directory, resource, target)
}

func readReportFile(root *os.Root, resource string, target *url.URL) (int, string, string, []byte) {
	info, err := root.Stat(resource)
	if err != nil || !info.Mode().IsRegular() {
		return http.StatusNotFound, "", "", nil
	}
	if info.Size() > protocol.MaxLocalReportBytes {
		return http.StatusRequestEntityTooLarge, "", "", nil
	}
	input, err := root.Open(resource)
	if err != nil {
		return http.StatusNotFound, "", "", nil
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, protocol.MaxLocalReportBytes+1))
	if err != nil {
		return http.StatusBadGateway, "", "", nil
	}
	if len(data) > protocol.MaxLocalReportBytes {
		return http.StatusRequestEntityTooLarge, "", "", nil
	}
	return http.StatusOK, mime.TypeByExtension(strings.ToLower(filepath.Ext(resource))), target.String(), data
}
