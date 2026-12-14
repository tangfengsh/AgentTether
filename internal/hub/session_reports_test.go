package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestSessionFileReferencesAndMarkdownPreview(t *testing.T) {
	message := `[复测报告](/Users/test/work/artifacts/test-report.md:12) · [交付报告](<C:\Work Area\summary.md>)` +
		"\nfile:///Users/test/work/evidence%20one.png\n" + `[External](https://example.test/report)`
	reports := reportsInEvent(42, protocol.Event{Kind: "output", Text: message})
	if len(reports) != 3 || reports[0].Title != "复测报告" || reports[0].Seq != 42 || reports[1].Title != "交付报告" {
		t.Fatalf("unexpected file references: %+v", reports)
	}
	page, err := protocol.SessionFileReportURL(reports[0].LocalFile, nil)
	if err != nil || page.Fragment != "L12" {
		t.Fatalf("expected a file location: %v %v", page, err)
	}
	preview := reportView{origin: "https://hub.example.test", prefix: "/v1/report-view/ticket", key: protocol.Token(), file: true}
	var expected []string
	for _, ref := range []string{"evidence/Shot%20%231.png", "../notes/next.md", "file:///Users/test/work/summary.md"} {
		link, err := protocol.SessionFileReportURL(ref, page)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := protocol.SessionFileReportResource(link.String())
		if err != nil || decoded.Path != link.Path {
			t.Fatalf("resource did not round trip: %v %v", decoded, err)
		}
		expected = append(expected, preview.path(link))
	}
	response := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, preview.path(page), nil)
	r.AddCookie(&http.Cookie{Name: "agenttether-appearance", Value: "dark"})
	writeReportResource(response, r, preview, localReportResult{status: 200, finalURL: page, body: []byte(`# 测试报告

| 工位 | 结果 |
| --- | --- |
| 一号 | 通过 |

![截图](evidence/Shot%20%231.png)
[相关说明](../notes/next.md)
[交付](file:///Users/test/work/summary.md)
<script>window.alert("unsafe")</script>
`)})
	previewHTML := response.Body.String()
	for _, content := range append(expected, "<table>", "<td>通过</td>", "截图") {
		if !strings.Contains(previewHTML, content) {
			t.Errorf("preview is missing %q", content)
		}
	}
	if strings.Contains(previewHTML, "<script") || !strings.Contains(response.Header().Get("Content-Security-Policy"), "sandbox allow-downloads") {
		t.Fatal("Markdown preview should use the isolated report renderer")
	}
	if !strings.Contains(previewHTML, "color-scheme:dark!important") || strings.Contains(previewHTML, "prefers-color-scheme") {
		t.Fatal("manual dark appearance should apply inside the sandbox")
	}
}

func TestSessionReportsPageThroughHistory(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	device := protocol.Token()
	session := "s-" + protocol.Token()
	if _, err := h.db.Exec(`INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)`,
		device, "Fixture", "darwin", bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO observed_sessions(id,device_id,native_id,project_id,status,updated_at) VALUES(?,?,?,?,?,?)`,
		session, device, "fixture-thread", "demo", "idle", 1); err != nil {
		t.Fatal(err)
	}
	appendEvent := func(event protocol.Event) {
		t.Helper()
		body, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`INSERT INTO observed_events(session_id,body) VALUES(?,?)`, session, body); err != nil {
			t.Fatal(err)
		}
	}
	const lanReport = "http://192.168.1.20:60284/run?id=fixture#result"
	appendEvent(protocol.Event{Kind: "output", Text: "[First report](" + lanReport + ")"})
	for i := 0; i < reportEventPage; i++ {
		appendEvent(protocol.Event{Kind: "output", Text: fmt.Sprintf("[Run %d](http://localhost:8790/run/%d)", i, i)})
	}
	for range 52 {
		appendEvent(protocol.Event{Kind: "output", Text: "ordinary recent message"})
	}
	page := func(query string) sessionReportPage {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/reports"+query, nil)
		request.SetPathValue("id", session)
		response := httptest.NewRecorder()
		h.sessionReports(response, request)
		var result sessionReportPage
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("unexpected report list: %d %s", response.Code, response.Body)
		}
		return result
	}
	recent := page("")
	if len(recent.Items) != reportEventPage || recent.NextBefore == 0 || recent.Items[0].Title != "Run 31" {
		t.Fatalf("expected a full report page from earlier in the session: %+v", recent)
	}
	older := page(fmt.Sprintf("?before=%d", recent.NextBefore))
	if len(older.Items) != 1 || older.Items[0].Title != "First report" || older.Items[0].URL != lanReport || older.NextBefore != 0 {
		t.Fatalf("expected the remaining report on the second page: %+v", older)
	}
	source := protocol.LocalReportRead{URL: lanReport, FromMessage: true}
	for _, seq := range []int64{older.Items[0].Seq, recent.Items[0].Seq} {
		found, err := h.reportFromMessage(t.Context(), session, seq, source)
		if err != nil || found != (seq == older.Items[0].Seq) {
			t.Fatalf("LAN report verification for message %d: %t %v", seq, found, err)
		}
	}
	t.Run("report checks do not queue behind a write", func(t *testing.T) {
		tx, err := h.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec("UPDATE devices SET revoked=1 WHERE id=?", device); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if got, err := h.localReportDevice(ctx, session); err != nil || got != device {
			t.Fatalf("report device: %q, %v", got, err)
		}
		if got, scope, err := h.reviewTarget(ctx, session); err != nil || got != device || scope.ThreadID != "fixture-thread" {
			t.Fatalf("file scope: %q, %v", got, err)
		}
		if found, err := h.reportFromMessage(ctx, session, older.Items[0].Seq, source); err != nil || !found {
			t.Fatalf("message verification: %t, %v", found, err)
		}
	})
	legacy := reportCapabilities{shared: true, fromMessage: true}
	current := reportCapabilities{shared: true, fromMessage: true, lan: true}
	if legacy.supports(source) || !current.supports(source) {
		t.Fatal("a LAN report should require a Worker that supports LAN reports")
	}
	request := httptest.NewRequest(http.MethodGet, "/local-report?url=http%3A%2F%2F192.168.1.20%3A60284%2Frun", nil)
	request.SetPathValue("id", session)
	response := httptest.NewRecorder()
	h.openLocalReport(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("a LAN URL without a matching message returned HTTP %d", response.Code)
	}
}

func TestMessageDocumentPreviewIsolation(t *testing.T) {
	for _, ext := range []string{"pdf", "xls", "xlsx", "sql"} {
		t.Run(ext, func(t *testing.T) {
			page, err := protocol.SessionFileReportURL("D:/work/test."+ext, nil)
			if err != nil {
				t.Fatal(err)
			}
			raw := []byte("SELECT 1; </template><script>alert(1)</script>")
			w := httptest.NewRecorder()
			writeReportResource(w, httptest.NewRequest(http.MethodGet, "/", nil), reportView{file: true}, localReportResult{status: 200, finalURL: page, body: raw})
			if w.Code != 200 || w.Header().Get("Content-Disposition") != "" {
				t.Fatalf("expected inline preview: %d %v", w.Code, w.Header())
			}
			if ext == "sql" {
				if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || !bytes.Equal(w.Body.Bytes(), raw) {
					t.Fatal("SQL must remain plain text")
				}
				return
			}
			csp := w.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "sandbox allow-scripts;") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "script-src 'nonce-") || !strings.Contains(csp, "default-src 'none'") {
				t.Fatalf("unexpected CSP: %s", csp)
			}
			if strings.Contains(w.Body.String(), "alert(1)") || !strings.Contains(w.Body.String(), `src="/document-viewer.js"`) {
				t.Fatal("document must only be data for the bundled viewer")
			}
		})
	}
}
