package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"agenttether/internal/protocol"
)

const (
	offlineReport       = "执行电脑当前离线，重新上线后可以打开报告。"
	localReportView     = "/v1/report-view/"
	localReportLifetime = 20 * time.Minute
	localReportWait     = 28 * time.Second
)

type memberReport struct {
	digest, revision string
	seq              int64
}

type reportGrant struct {
	member                 *memberReport
	owner, session, device string
	view                   reportView
	source                 protocol.LocalReportRead
	target                 *url.URL
	expires                time.Time
}

type reportCapabilities struct {
	shared, fromMessage, lan, sessionFiles, memberCheckoutFiles bool
}

func (c reportCapabilities) supports(source protocol.LocalReportRead) bool {
	if source.MessageFile == protocol.ProjectOnlyMessageFile && source.FileScope != nil && protocol.MemberTask(source.FileScope.TaskID) && !c.memberCheckoutFiles {
		return false
	}
	if !c.shared || (source.FromMessage && !c.fromMessage) || (source.FileScope != nil && !c.sessionFiles) {
		return false
	}
	target, err := url.Parse(source.URL)
	return err == nil && (c.lan || !protocol.IsLANReportURL(target))
}

type reportView struct {
	origin, prefix string
	key            string
	artifact, file bool
}

type localReportResult struct {
	status    int
	mediaType string
	finalURL  *url.URL
	body      []byte
}

type pendingLocalReport struct {
	request  protocol.LocalReportRead
	device   string
	queuedAt time.Time
	lease    time.Time
	result   chan localReportResult
	done     bool
}

type reportRelay struct {
	mu      sync.Mutex
	grants  map[string]reportGrant
	pending map[string]*pendingLocalReport
	uploads chan struct{}
}

func (s *Server) localReportDevice(ctx context.Context, id string) (string, error) {
	var device string
	query := `SELECT d.id FROM observed_sessions x JOIN devices d ON d.id=x.device_id WHERE x.id=? AND d.revoked=0`
	if task, managed := strings.CutPrefix(id, "t-"); managed {
		id = task
		query = `SELECT d.id FROM tasks x JOIN devices d ON d.id=x.device_id WHERE x.id=? AND d.revoked=0`
	}
	err := s.reader().QueryRowContext(ctx, query, id).Scan(&device)
	return device, err
}

func (s *Server) localReportAvailability(device string, source protocol.LocalReportRead) (int, string) {
	s.mu.Lock()
	online, supported := s.online[device] != nil, s.workerLocalReports[device]
	s.mu.Unlock()
	if online && !supported.supports(source) {
		return http.StatusConflict, "更新这台电脑的 Worker 后可以打开本机报告。"
	}
	if !online && !s.workerOnStandby(device) {
		if s.workerOnlineOnPeer(device) {
			return http.StatusServiceUnavailable, "这台电脑连接在另一台 Hub，请切换 Hub 后打开报告。"
		}
		return http.StatusServiceUnavailable, offlineReport
	}
	return http.StatusOK, ""
}

func (s *Server) openLocalReport(w http.ResponseWriter, r *http.Request) {
	s.openReport(w, r, nil)
}

func (s *Server) openReport(w http.ResponseWriter, r *http.Request, member *memberReport) {
	id := r.PathValue("id")
	var input struct {
		URL, Artifact, LocalFile string
		Seq                      int64
	}
	if r.Method == http.MethodGet {
		query := r.URL.Query()
		input.URL, input.Artifact, input.LocalFile = query.Get("url"), query.Get("artifact"), query.Get("localFile")
		if seq := query.Get("seq"); seq != "" {
			if n, err := strconv.ParseInt(seq, 10, 64); err == nil && n > 0 {
				input.Seq = n
			} else {
				input.Seq = -1
			}
		}
	} else if !readRequest(w, r, &input) {
		return
	}
	reportError := func(status int, reason string) {
		if r.Method == http.MethodGet {
			writeReportError(w, r, status, reason)
		} else {
			fail(w, status, reason)
		}
	}
	if member != nil && (input.LocalFile == "" || input.Seq <= 0) {
		reportError(http.StatusForbidden, "只能预览授权会话消息中的文件。")
		return
	}
	var target *url.URL
	var err error
	fields := 0
	for _, value := range []string{input.URL, input.Artifact, input.LocalFile} {
		if value != "" {
			fields++
		}
	}
	switch {
	case input.LocalFile != "":
		target, err = protocol.SessionFileReportURL(input.LocalFile, nil)
	case input.Artifact != "":
		target, err = protocol.ArtifactReportURL(input.Artifact)
	default:
		target, err = protocol.MessageReportURL(input.URL)
	}
	if err != nil || fields != 1 || !validSessionID(id) || input.Seq < 0 || (input.URL == "" && input.Seq == 0) {
		reportError(http.StatusBadRequest, "本机报告地址无效。")
		return
	}
	source := protocol.LocalReportRead{URL: target.String(), Artifact: input.Artifact}
	var device string
	if input.LocalFile != "" {
		var scope protocol.SessionDiffRead
		device, scope, err = s.reviewTarget(r.Context(), id)
		scope.ID = ""
		source.FileScope = &scope
	} else {
		device, err = s.localReportDevice(r.Context(), id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		reportError(http.StatusNotFound, "找不到这条会话的执行电脑。")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if input.Seq != 0 {
		source.FromMessage, err = s.reportFromMessage(r.Context(), id, input.Seq, source)
		if err != nil {
			internalError(w, err)
			return
		}
	}
	if (input.URL == "" || protocol.IsLANReportURL(target)) && !source.FromMessage {
		reportError(http.StatusForbidden, "找不到这份报告对应的会话消息。")
		return
	}
	if input.LocalFile != "" && source.FromMessage {
		source.MessageFile = target.String()
		if member != nil {
			member.seq = input.Seq
			source.MessageFile = protocol.ProjectOnlyMessageFile
		}
	}
	if status, reason := s.localReportAvailability(device, source); status != http.StatusOK {
		if input.LocalFile != "" && reason == offlineReport {
			reason = "电脑离线，暂时无法预览文件。"
		}
		reportError(status, reason)
		return
	}
	now := time.Now()
	ticket := protocol.Token()
	view := reportView{origin: s.appOrigin(r), prefix: localReportView + ticket, key: protocol.Token(),
		artifact: input.Artifact != "", file: input.LocalFile != ""}
	grant := reportGrant{member: member, session: id, device: device, view: view, source: source, target: target,
		expires: now.Add(localReportLifetime)}
	if member == nil {
		grant.owner = currentApp(r).ID
	}
	s.reports.mu.Lock()
	for key, value := range s.reports.grants {
		if !now.Before(value.expires) {
			delete(s.reports.grants, key)
		}
	}
	if len(s.reports.grants) >= 256 {
		s.reports.mu.Unlock()
		reportError(http.StatusTooManyRequests, "打开的报告过多，请稍后再试。")
		return
	}
	s.reports.grants[ticket] = grant
	s.reports.mu.Unlock()
	result := view.path(target)
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, result, http.StatusSeeOther)
		return
	}
	write(w, http.StatusCreated, map[string]string{"path": result})
}

// Each resource URL is scoped to the exact path and query advertised by the
// message or a previously opened report. The ticket alone cannot open a URL.
func (v reportView) signature(target *url.URL) string {
	mac := hmac.New(sha256.New, []byte(v.key))
	_, _ = io.WriteString(mac, target.RequestURI())
	return protocol.Encode(mac.Sum(nil))
}

func (v reportView) path(target *url.URL) string {
	return (&url.URL{Path: v.prefix + "/" + v.signature(target) + target.Path, RawQuery: target.RawQuery, Fragment: target.Fragment}).String()
}

// A shared preview is bound to the issuing login. Recheck the current grant
// and workspace before dispatch and again after the asynchronous Worker read.
func (s *Server) reportAuthorized(r *http.Request, grant reportGrant) bool {
	ctx := r.Context()
	if grant.member == nil {
		return s.appSessionAlive(ctx, grant.owner)
	}
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer {
		cookie, err := r.Cookie(appCookie)
		if err != nil {
			return false
		}
		token = cookie.Value
	}
	digest := memberDigest(token)
	if digest != grant.member.digest {
		return false
	}
	m, _, ok := s.memberLogin(r, digest, bearer)
	if !ok || m.Revision != grant.member.revision || (!s.sharingPrimary() && !s.confirmMember(r, digest, m.Revision)) {
		return false
	}
	device, scope, err := s.reviewTarget(ctx, grant.session)
	scope.ID = ""
	if err != nil || device != grant.device || grant.source.FileScope == nil || scope != *grant.source.FileScope {
		return false
	}
	if ok, err := s.reportFromMessage(ctx, grant.session, grant.member.seq, grant.source); err != nil || !ok {
		return false
	}
	if task, managed := strings.CutPrefix(grant.session, "t-"); managed {
		return protocol.MemberTask(task) && sharedAccess(ctx, s.reader(), m, task, "")
	}
	ws := &memberWorkspace{member: m, local: map[string]bool{}}
	if _, err := s.memberDevices(ctx, m, ws); err != nil {
		return false
	}
	_, ok = s.localSessionAccess(ctx, ws, grant.session)
	return ok
}

func (s *Server) viewLocalReport(w http.ResponseWriter, r *http.Request) {
	ticket := r.PathValue("ticket")
	s.reports.mu.Lock()
	grant, found := s.reports.grants[ticket]
	s.reports.mu.Unlock()
	if !found || !time.Now().Before(grant.expires) || grant.view.origin != s.appOrigin(r) || !s.reportAuthorized(r, grant) {
		writeReportError(w, r, http.StatusNotFound, "查看入口已失效，请从原会话重新打开报告。")
		return
	}
	device, err := s.localReportDevice(r.Context(), grant.session)
	if err != nil || device != grant.device {
		writeReportError(w, r, http.StatusNotFound, "找不到这条会话的执行电脑。")
		return
	}
	signature, resource, _ := strings.Cut(r.PathValue("resource"), "/")
	target, err := grant.source.Resource((&url.URL{Scheme: grant.target.Scheme, Host: grant.target.Host,
		Path: "/" + resource, RawQuery: r.URL.RawQuery}).String())
	if err != nil || (grant.member != nil && target.RequestURI() != grant.target.RequestURI()) || !hmac.Equal([]byte(signature), []byte(grant.view.signature(target))) {
		writeReportError(w, r, http.StatusNotFound, "找不到这个报告资源，请从原会话重新打开报告。")
		return
	}
	if status, reason := s.localReportAvailability(device, grant.source); status != http.StatusOK {
		writeReportError(w, r, status, reason)
		return
	}
	// Reports can wait for a busy Worker without increasing timeouts for the
	// rest of the Hub's HTTP and WebSocket traffic.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(localReportWait + 6*time.Second))
	s.awaitLocalReport(w, r, grant, target)
}

func (s *Server) awaitLocalReport(w http.ResponseWriter, r *http.Request, grant reportGrant, target *url.URL) {
	request := grant.source
	request.ID, request.URL = "report-"+protocol.Token(), target.String()
	job := &pendingLocalReport{device: grant.device, queuedAt: time.Now(), result: make(chan localReportResult, 1), request: request}
	s.reports.mu.Lock()
	if len(s.reports.pending) >= 128 {
		s.reports.mu.Unlock()
		writeReportError(w, r, http.StatusTooManyRequests, "正在读取的报告资源过多，请稍后刷新。")
		return
	}
	s.reports.pending[job.request.ID] = job
	s.reports.mu.Unlock()
	defer func() {
		s.reports.mu.Lock()
		delete(s.reports.pending, job.request.ID)
		s.reports.mu.Unlock()
	}()
	s.requestWorkerTakeover(grant.device)
	timeout := time.NewTimer(localReportWait)
	defer timeout.Stop()
	select {
	case result := <-job.result:
		if grant.member != nil && !s.reportAuthorized(r, grant) {
			writeReportError(w, r, http.StatusForbidden, "文件预览授权已失效。")
			return
		}
		if result.status < 200 || result.status >= 300 {
			reason := localReportFailure(result.status)
			if grant.view.file && result.status == http.StatusForbidden {
				file, _ := protocol.SessionFilePath(target)
				reason = fmt.Sprintf("执行电脑拒绝读取「%s」（403）。请从原会话直接打开文件链接，并检查执行电脑上的 Worker 版本和会话共享状态。敏感文件和跨目录资源无法预览。", path.Base(file))
			} else if protocol.IsLANReportURL(target) && result.status == http.StatusForbidden {
				reason = "局域网报告须由原会话的执行电脑提供。"
			}
			writeReportError(w, r, result.status, reason)
			return
		}
		writeReportResource(w, r, grant.view, result)
	case <-timeout.C:
		writeReportError(w, r, http.StatusGatewayTimeout, "等待执行电脑读取报告超时，可以刷新重试。")
	case <-r.Context().Done():
	}
}

func (s *Server) takeLocalReportReads(device string, slots int, capabilities reportCapabilities) []protocol.LocalReportRead {
	if slots <= 0 {
		return nil
	}
	slots = min(slots, protocol.MaxLocalReportReads)
	s.reports.mu.Lock()
	defer s.reports.mu.Unlock()
	now := time.Now()
	var ready []*pendingLocalReport
	for _, job := range s.reports.pending {
		if job.device == device && !job.done && !now.Before(job.lease) && capabilities.supports(job.request) {
			ready = append(ready, job)
		}
	}
	slices.SortFunc(ready, func(a, b *pendingLocalReport) int { return a.queuedAt.Compare(b.queuedAt) })
	var requests []protocol.LocalReportRead
	for _, job := range ready[:min(len(ready), slots)] {
		job.lease = now.Add(10 * time.Second)
		requests = append(requests, job.request)
	}
	return requests
}

func (s *Server) receiveLocalReport(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.signedWorker(w, r, protocol.LocalReportProof)
	if !ok {
		return
	}
	id := r.PathValue("read")
	s.reports.mu.Lock()
	job := s.reports.pending[id]
	matches := job != nil && job.device == device && !job.done
	s.reports.mu.Unlock()
	if !matches {
		fail(w, http.StatusNotFound, "report request is no longer active")
		return
	}
	query := r.URL.Query()
	status, statusErr := strconv.Atoi(query.Get("status"))
	if statusErr != nil || status < 200 || status > 599 || (status >= 300 && status < 400) || len(query.Get("media")) > 256 {
		fail(w, http.StatusBadRequest, "invalid report metadata")
		return
	}
	result := localReportResult{status: status, mediaType: query.Get("media")}
	if status < 300 {
		initial, err := job.request.Resource(job.request.URL)
		final, finalErr := job.request.Resource(query.Get("url"))
		if err != nil || finalErr != nil || initial.Host != final.Host {
			fail(w, http.StatusBadRequest, "report result left the requested host")
			return
		}
		result.finalURL = final
	}
	select {
	case s.reports.uploads <- struct{}{}:
		defer func() { <-s.reports.uploads }()
	default:
		fail(w, http.StatusServiceUnavailable, "too many concurrent report results")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(16 * time.Second))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxLocalReportBytes))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "report resource exceeded its size limit")
		return
	}
	sum := sha256.Sum256(data)
	if protocol.Encode(sum[:]) != digest {
		fail(w, http.StatusBadRequest, "report body did not match its signature")
		return
	}
	result.body = data
	s.reports.mu.Lock()
	if s.reports.pending[id] == job && !job.done {
		job.done = true
		job.result <- result
	}
	s.reports.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func localReportFailure(status int) string {
	switch status {
	case http.StatusForbidden, http.StatusUnauthorized:
		return "该地址还未在执行电脑共享，或报告服务拒绝了读取。"
	case http.StatusNotFound:
		return "执行电脑上的报告或附件已找不到。"
	case http.StatusRequestEntityTooLarge:
		return "这份报告资源太大，单个资源最多 12 MB。"
	default:
		return "执行电脑上的报告服务暂时无法打开，请确认服务还在运行。"
	}
}

var reportErrorPage = template.Must(template.New("report").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>本机报告</title><style>body{margin:0;background:var(--at-report-surface);color:var(--at-report-text);font:16px/1.6 system-ui,sans-serif}main{max-width:640px;padding:20px;margin:auto}{{.CSS}}</style><main><h1>本机报告</h1><p>{{.Message}}</p></main></html>`))

func writeReportError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	w.WriteHeader(status)
	_ = reportErrorPage.Execute(w, struct {
		CSS     template.CSS
		Message string
	}{template.CSS(reportAppearanceCSS(r)), message})
}

func reportPolicy(origin, prefix string, visualization bool) string {
	assets := origin + prefix + "/"
	sandbox := "sandbox allow-downloads"
	if visualization {
		sandbox = "sandbox allow-scripts; script-src 'unsafe-inline'; frame-src 'none'"
	}
	return fmt.Sprintf("%s; default-src 'none'; style-src 'unsafe-inline' %s; img-src data: %s; font-src %s; base-uri 'none'; form-action 'none'; frame-ancestors 'none'", sandbox, assets, assets, assets)
}
