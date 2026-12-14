package hub

import (
	"bytes"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"agenttether/internal/protocol"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	markdownhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var visualizationPage = template.Must(template.New("visualization").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>可视化报告</title><style>html,body{margin:0;height:100%}iframe{display:block;border:0;width:100%;height:100%}{{.CSS}}</style><iframe title="可视化报告" sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="{{.Content}}"></iframe></html>`))

const reportLight = `:root{color-scheme:light!important;--at-report-text:#17241f;--at-report-surface:#fff;--at-report-raised:#edf1eb;--at-report-link:#126851;--at-report-line:#d8e0d6}`
const reportDark = `
:root {
  color-scheme:dark!important;
  --at-report-text:#eaf2ee;--at-report-surface:#131a17;--at-report-raised:#25332c;--at-report-link:#91ddbe;--at-report-line:#3c4d44;
  --ink:var(--at-report-text);--muted:#acbfb5;--accent:var(--at-report-link);--line:var(--at-report-line);
  --surface:#1b2520;--subtle:var(--at-report-raised);--header:#1b2520;
}
html,body { background:var(--at-report-surface)!important;color:var(--at-report-text)!important }
a:not(.button) { color:var(--at-report-link) }
pre { background:var(--at-report-raised);color:var(--at-report-text) }
.button.primary { background:var(--at-report-link);color:#10291e }
`

func reportAppearanceCSS(r *http.Request) string {
	if cookie, err := r.Cookie("agenttether-appearance"); err == nil {
		switch cookie.Value {
		case "light":
			return reportLight
		case "dark":
			return reportDark
		}
	}
	return reportLight + "@media (prefers-color-scheme:dark){" + reportDark + "}"
}

var reportMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	// The generated HTML is filtered before it enters the report sandbox.
	goldmark.WithRendererOptions(markdownhtml.WithUnsafe()),
)

const markdownReportHeader = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>本机报告</title>
<style>
body{margin:0;padding:16px;font:16px/1.65 system-ui,sans-serif;color:var(--at-report-text);background:var(--at-report-surface)}
main{max-width:900px;margin:auto;overflow-wrap:anywhere}
img{max-width:100%;height:auto}a{color:var(--at-report-link)}pre{overflow:auto;padding:12px;background:var(--at-report-raised)}
table{display:block;overflow:auto;border-collapse:collapse}
td,th{padding:6px 10px;border:1px solid var(--at-report-line)}
</style></head><body><main>`

func writeReportResource(w http.ResponseWriter, r *http.Request, view reportView, result localReportResult) {
	body := result.body
	kind, _, _ := mime.ParseMediaType(result.mediaType)
	if kind == "" || kind == "application/octet-stream" {
		kind, _, _ = mime.ParseMediaType(http.DetectContentType(body))
	}
	if view.file {
		switch strings.ToLower(path.Ext(result.finalURL.Path)) {
		case ".pdf":
			writeDocumentPreview(w, r, result, "pdf")
			return
		case ".xls", ".xlsx":
			writeDocumentPreview(w, r, result, "excel")
			return
		case ".sql", ".txt", ".log", ".tsv":
			kind = "text/plain"
		case ".md", ".markdown":
			var document bytes.Buffer
			document.WriteString(markdownReportHeader)
			if err := reportMarkdown.Convert(body, &document); err != nil {
				writeReportError(w, r, http.StatusBadGateway, "无法显示这份报告。")
				return
			}
			document.WriteString("</main></body></html>")
			body, kind = document.Bytes(), "text/html"
		default:
			if kind != "text/html" && kind != "text/css" && strings.HasPrefix(http.DetectContentType(body), "text/plain") {
				kind = "text/plain"
			}
		}
	}
	visualization := view.artifact && kind == "text/html"
	w.Header().Set("Content-Security-Policy", reportPolicy(view.origin, view.prefix, visualization))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	contentType := kind
	switch kind {
	case "text/html":
		theme := reportAppearanceCSS(r)
		parsed, err := previewReportHTML(body, result.finalURL, view, theme)
		if err != nil {
			writeReportError(w, r, http.StatusBadGateway, "无法显示这份报告。")
			return
		}
		if visualization {
			// Keep authored rendering scripts inside an opaque frame. The enclosing
			// document's CSP blocks network calls and other frame destinations.
			var page bytes.Buffer
			if err := visualizationPage.Execute(&page, struct {
				CSS     template.CSS
				Content string
			}{template.CSS(theme), string(parsed)}); err != nil {
				writeReportError(w, r, http.StatusBadGateway, "无法显示这份可视化报告。")
				return
			}
			parsed = page.Bytes()
		}
		body = parsed
		contentType = "text/html; charset=utf-8"
	case "text/css":
		body = []byte(previewReportCSS(string(body), result.finalURL, view))
		contentType = "text/css; charset=utf-8"
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif", "image/svg+xml", "image/bmp", "font/woff", "font/woff2":
		// The browser decodes these media types without activating HTML.
	case "text/plain", "text/csv", "text/markdown", "application/json":
		contentType = "text/plain; charset=utf-8"
	case "application/pdf":
		// Chromium's PDF viewer requires embedding its own sandboxed plugin.
		// Keep the fetched bytes isolated as a downloadable document.
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": protocol.AttachmentName(path.Base(result.finalURL.Path))}))
	default:
		contentType = "application/octet-stream"
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": protocol.AttachmentName(path.Base(result.finalURL.Path))}))
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(result.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func previewReportHTML(body []byte, page *url.URL, view reportView, theme string) ([]byte, error) {
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	previewReportNodes(root, page, view)
	if head := findReportHead(root); head != nil {
		style := &html.Node{Type: html.ElementNode, DataAtom: atom.Style, Data: "style"}
		style.AppendChild(&html.Node{Type: html.TextNode, Data: theme})
		head.AppendChild(style)
	}
	var output bytes.Buffer
	err = html.Render(&output, root)
	return output.Bytes(), err
}

func findReportHead(node *html.Node) *html.Node {
	if node.Type == html.ElementNode && node.DataAtom == atom.Head {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if head := findReportHead(child); head != nil {
			return head
		}
	}
	return nil
}

func previewReportNodes(parent *html.Node, page *url.URL, view reportView) {
	for node := parent.FirstChild; node != nil; {
		next := node.NextSibling
		if node.Type == html.ElementNode && omitReportElement(node, view.artifact) {
			parent.RemoveChild(node)
		} else {
			if node.Type == html.ElementNode {
				if image := reportAttribute(node, "data-preview"); node.DataAtom == atom.Button && image != "" {
					// The report center uses these buttons for screenshot popups.
					// A normal link opens the same image in the isolated viewer.
					node.Data, node.DataAtom = "a", atom.A
					node.Attr = append(node.Attr, html.Attribute{Key: "href", Val: image})
				}
				previewReportAttributes(node, page, view)
			}
			if node.Type == html.TextNode && parent.DataAtom == atom.Style {
				node.Data = previewReportCSS(node.Data, page, view)
			}
			previewReportNodes(node, page, view)
		}
		node = next
	}
}

func omitReportElement(node *html.Node, visualization bool) bool {
	switch node.DataAtom {
	case atom.Script:
		return !visualization || reportAttribute(node, "src") != ""
	case atom.Base, atom.Iframe, atom.Object, atom.Embed, atom.Form, atom.Dialog:
		return true
	case atom.Meta:
		return reportAttribute(node, "http-equiv") != "" || strings.EqualFold(reportAttribute(node, "name"), "csrf")
	case atom.Link:
		return !strings.EqualFold(reportAttribute(node, "rel"), "stylesheet")
	case atom.Button:
		return reportAttribute(node, "data-jira") != ""
	default:
		return false
	}
}

func reportAttribute(node *html.Node, key string) string {
	for _, a := range node.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func previewReportAttributes(node *html.Node, page *url.URL, view reportView) {
	attributes := node.Attr[:0]
	for _, a := range node.Attr {
		if !view.artifact && strings.HasPrefix(a.Key, "on") {
			continue
		}
		switch a.Key {
		case "action", "formaction", "srcdoc", "srcset", "target", "ping", "integrity", "data-preview":
			continue
		case "href", "src", "poster":
			a.Val = reportResourceURL(a.Val, page, view, a.Key != "href")
			if a.Val == "" {
				continue
			}
		case "style":
			a.Val = previewReportCSS(a.Val, page, view)
		}
		attributes = append(attributes, a)
	}
	node.Attr = attributes
}

func reportResourceURL(raw string, page *url.URL, view reportView, allowImageData bool) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "#") || (allowImageData && strings.HasPrefix(raw, "data:image/")) {
		return raw
	}
	if raw == "" {
		return ""
	}
	if view.file {
		address, _ := url.Parse(raw)
		if !allowImageData && address != nil && address.User == nil && address.Hostname() != "" &&
			(address.Scheme == "http" || address.Scheme == "https") {
			switch strings.ToLower(address.Hostname()) {
			case "localhost", "::1", "127.0.0.1", "0.0.0.0":
				return ""
			default:
				return address.String()
			}
		}
		target, err := protocol.SessionFileReportURL(raw, page)
		if err != nil {
			return ""
		}
		return view.path(target)
	}
	reference, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	target, err := protocol.LocalReportResource(page.ResolveReference(reference).String(), view.artifact)
	if err != nil || target.Host != page.Host {
		return ""
	}
	return view.path(target)
}

var reportCSSURL = regexp.MustCompile(`(?i)url\(\s*(?:"([^"]*)"|'([^']*)'|([^\s()"']+))\s*\)`)

func previewReportCSS(css string, page *url.URL, view reportView) string {
	return reportCSSURL.ReplaceAllStringFunc(css, func(match string) string {
		groups := reportCSSURL.FindStringSubmatch(match)
		address := groups[1] + groups[2] + groups[3]
		return `url("` + strings.ReplaceAll(reportResourceURL(address, page, view, true), `"`, `%22`) + `")`
	})
}
