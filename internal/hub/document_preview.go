package hub

import (
	"agenttether/internal/protocol"
	"encoding/base64"
	"html/template"
	"net/http"
	"path"
)

// Only the bundled reader can execute. The file is inert base64, and the
// opaque report origin cannot access Hub cookies, storage or network APIs.
var documentPreview = template.Must(template.New("document").Parse(`<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Name}}</title><style>{{.CSS}}
body{margin:0;background:var(--at-report-surface);color:var(--at-report-text);font:15px/1.5 system-ui}
header{position:sticky;top:0;background:var(--at-report-raised);padding:10px;display:flex;flex-wrap:wrap;align-items:center;gap:8px}
strong{overflow-wrap:anywhere;flex:1;min-width:100px}button,select{min-height:44px;font:inherit;max-width:100%}p{margin:0}
main{overflow:auto;padding:8px}canvas{display:block;width:100%;max-width:1100px;margin:auto}
table{border-collapse:collapse}td{padding:5px 9px;border:1px solid var(--at-report-line);white-space:pre;max-width:60vw;overflow:auto}
</style><body data-kind="{{.Kind}}"><header><strong>{{.Name}}</strong><p>正在加载…</p><select aria-label="工作表" hidden></select>
<nav hidden><button>上一页</button> <button>下一页</button></nav></header><main></main>
<template>{{.Data}}</template><script nonce="{{.Nonce}}" src="/document-viewer.js"></script></body></html>`))

func writeDocumentPreview(w http.ResponseWriter, r *http.Request, result localReportResult, kind string) {
	nonce := base64.StdEncoding.EncodeToString([]byte(protocol.Token()))
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodHead {
		return
	}
	_ = documentPreview.Execute(w, struct {
		Name, Kind, Nonce, Data string
		CSS                     template.CSS
	}{path.Base(result.finalURL.Path), kind, nonce, base64.StdEncoding.EncodeToString(result.body), template.CSS(reportAppearanceCSS(r))})
}
