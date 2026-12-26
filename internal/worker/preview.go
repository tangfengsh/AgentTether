package worker

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync"
	"time"

	"agenttether/internal/protocol"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// The phone sees pixels, never application HTML in the Hub origin. Each
// preview has a disposable browser profile. All network requests are served
// by the Worker from one explicitly shared source, without browser cookies.
type previewBrowser struct {
	ctx    context.Context
	close  func()
	source *url.URL
	slots  chan struct{}
	mu     sync.Mutex
	last   time.Time
	next   int64
	mobile bool
}

func allowedPreview(raw string, base *url.URL) (*url.URL, bool) {
	u, err := protocol.LocalReportURL(raw)
	return u, err == nil && protocol.LocalReportInScope(u, base)
}

func (b *previewBrowser) serve(w *taskWorker, e *fetch.EventRequestPaused) {
	target := chromedp.FromContext(b.ctx).Target
	if target == nil {
		return
	}
	ctx, cancel := context.WithTimeout(cdp.WithExecutor(b.ctx, target), 6*time.Second)
	defer cancel()
	served := false
	defer func() {
		if !served {
			_ = fetch.FailRequest(e.RequestID, network.ErrorReasonBlockedByClient).Do(ctx)
		}
	}()
	if e.Request.Method != "GET" {
		return
	}
	u, ok := allowedPreview(e.Request.URL, b.source)
	if !ok {
		return
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	case <-ctx.Done():
		return
	}
	cfg, err := w.loadConfig()
	if err != nil || !slices.Contains(cfg.LocalReports, b.source.String()) {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return
	}
	// RoundTrip does not follow redirects. Never relay credentials or Set-Cookie.
	resp, err := reportTransport.RoundTrip(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, protocol.MaxLocalReportBytes+1))
	if err != nil || len(data) > protocol.MaxLocalReportBytes {
		return
	}
	headers := []*fetch.HeaderEntry{
		{Name: "Content-Type", Value: resp.Header.Get("Content-Type")},
		{Name: "Cache-Control", Value: "no-store"},
		{Name: "Content-Security-Policy", Value: "default-src 'self' data: blob:; script-src 'self' 'unsafe-inline' blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; worker-src 'none'; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'; sandbox allow-same-origin allow-scripts"},
	}
	served = fetch.FulfillRequest(e.RequestID, int64(resp.StatusCode)).WithResponseHeaders(headers).WithBody(base64.StdEncoding.EncodeToString(data)).Do(ctx) == nil
}

func newPreview(w *taskWorker, source *url.URL, mobile bool) *previewBrowser {
	opts := slices.Clone(chromedp.DefaultExecAllocatorOptions[:])
	opts = append(opts, chromedp.ProxyServer("http://127.0.0.1:0"), chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		chromedp.Flag("no-sandbox", false), chromedp.Flag("disable-popup-blocking", false), chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"))
	if path := os.Getenv("AGENTTETHER_CHROME"); path != "" {
		opts = append(opts, chromedp.ExecPath(path))
	}
	allocator, stop := chromedp.NewExecAllocator(w.ctx, opts...)
	browser, cancel := chromedp.NewContext(allocator)
	b := &previewBrowser{ctx: browser, source: source, slots: make(chan struct{}, 4), last: time.Now(), mobile: mobile}
	b.close = sync.OnceFunc(func() { cancel(); stop() })
	chromedp.ListenTarget(browser, func(event any) {
		if req, ok := event.(*fetch.EventRequestPaused); ok {
			go b.serve(w, req)
		}
	})
	return b
}

func (t *workspaceTools) removeBrowser(k toolKey, b *previewBrowser) {
	t.mu.Lock()
	if t.browsers[k] == b {
		delete(t.browsers, k)
	}
	t.mu.Unlock()
	go b.close()
}

func (t *workspaceTools) watchBrowser(w *taskWorker, k toolKey, b *previewBrowser) {
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	defer t.removeBrowser(k, b)
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-tick.C:
			b.mu.Lock()
			idle := time.Since(b.last)
			b.mu.Unlock()
			cfg, err := w.loadConfig()
			if err != nil || idle > 2*time.Minute || !slices.Contains(cfg.LocalReports, b.source.String()) {
				return
			}
		}
	}
}

func (t *workspaceTools) preview(ctx context.Context, w *taskWorker, k toolKey, r protocol.WorkspaceRequest, cfg Config) (*protocol.WorkspaceResult, string) {
	t.mu.Lock()
	if t.browsers == nil {
		t.browsers = make(map[toolKey]*previewBrowser)
	}
	b := t.browsers[k]
	opening := b == nil && r.Kind == "preview-open"
	if opening {
		source, err := protocol.LocalReportURL(r.URL)
		if err != nil || !slices.Contains(cfg.LocalReports, source.String()) {
			t.mu.Unlock()
			return nil, toolDenied
		}
		if len(t.browsers) >= 2 {
			t.mu.Unlock()
			return nil, "workspace_busy"
		}
		b = newPreview(w, source, r.Mobile)
		t.browsers[k] = b
		w.executions.Go(func() { t.watchBrowser(w, k, b) })
	}
	t.mu.Unlock()
	if b == nil {
		return nil, "preview_closed"
	}
	if r.Kind == "preview-close" || !slices.Contains(cfg.LocalReports, b.source.String()) {
		t.removeBrowser(k, b)
		return &protocol.WorkspaceResult{Exited: true}, ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last = time.Now()
	var actions []chromedp.Action
	if opening {
		actions = append(actions, fetch.Enable())
	}
	if opening || r.Mobile != b.mobile {
		width, height := protocol.PreviewSize(r.Mobile)
		actions = append(actions, chromedp.EmulateViewport(int64(width), int64(height)))
		b.mobile = r.Mobile
	}
	if opening {
		actions = append(actions, chromedp.Navigate(b.source.String()))
	}
	if r.Kind != "preview-open" && r.Kind != "preview-poll" {
		if r.Sequence != b.next+1 {
			return nil, "workspace_sequence"
		}
		b.next++
		switch r.Kind {
		case "preview-reload":
			actions = append(actions, chromedp.Navigate(b.source.String()))
		case "preview-click":
			actions = append(actions, chromedp.MouseClickXY(float64(r.X), float64(r.Y)))
		case "preview-scroll":
			actions = append(actions, input.DispatchMouseEvent(input.MouseWheel, 180, 340).WithDeltaX(0).WithDeltaY(float64(r.Y)))
		case "preview-input":
			actions = append(actions, input.InsertText(r.Input))
		default:
			return nil, toolDenied
		}
	}
	var image []byte
	actions = append(actions, chromedp.Sleep(180*time.Millisecond), chromedp.ActionFunc(func(c context.Context) error {
		var err error
		image, err = page.CaptureScreenshot().WithFormat(page.CaptureScreenshotFormatJpeg).WithQuality(82).Do(c)
		return err
	}))
	// Use the long-lived tab context for the initial navigation; cancel a hung
	// render when the bounded Worker operation ends.
	stop := context.AfterFunc(ctx, b.close)
	err := chromedp.Run(b.ctx, actions...)
	stop()
	if err != nil || len(image) > maxToolFile {
		t.removeBrowser(k, b)
		return nil, "preview_render"
	}
	return &protocol.WorkspaceResult{Content: image, Media: "image/jpeg", Sequence: b.next}, ""
}
