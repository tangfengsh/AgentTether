package hub

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopDownloadCompressionKeepsSignedBytes(t *testing.T) {
	web := t.TempDir()
	name := "desktop-releases/" + strings.Repeat("a", 64) + ".bin"
	body := []byte("signed desktop executable bytes")
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, writeErr := writer.Write(body)
	if err := writer.Close(); writeErr != nil || err != nil {
		t.Fatalf("compress fixture: %v, %v", writeErr, err)
	}
	if err := os.Mkdir(filepath.Join(web, "desktop-releases"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string][]byte{"index.html": {}, name: body, name + ".gz": compressed.Bytes(), "desktop-releases/AgentTether-Windows.zip": body} {
		if err := os.WriteFile(filepath.Join(web, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{}
	if err := s.ServeWeb(web); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		s.assets.ServeHTTP(w, httptest.NewRequest(method, "/desktop-releases/AgentTether-Windows.zip", nil))
		if w.Code != http.StatusOK || w.Header().Get("Content-Disposition") != "attachment; filename=AgentTether-Windows.zip" ||
			(method == http.MethodGet && !bytes.Equal(w.Body.Bytes(), body)) {
			t.Fatalf("desktop package %s: %d %v", method, w.Code, w.Header())
		}
	}
	for _, fixture := range []struct {
		encoding, acceptRange string
		want                  []byte
		status                int
		gzip                  bool
	}{
		{encoding: "gzip, deflate", want: body, status: http.StatusOK, gzip: true},
		{encoding: "gzip;q=0", want: body, status: http.StatusOK},
		{encoding: "gzip", acceptRange: "bytes=0-5", want: body[:6], status: http.StatusPartialContent},
	} {
		request := httptest.NewRequest(http.MethodGet, "/"+name, nil)
		request.Header.Set("Accept-Encoding", fixture.encoding)
		request.Header.Set("Range", fixture.acceptRange)
		recorder := httptest.NewRecorder()
		s.assets.ServeHTTP(recorder, request)
		if recorder.Code != fixture.status || (recorder.Header().Get("Content-Encoding") == "gzip") != fixture.gzip ||
			recorder.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("unexpected response: status=%d headers=%v", recorder.Code, recorder.Header())
		}
		delivered := recorder.Body.Bytes()
		if fixture.gzip {
			reader, err := gzip.NewReader(recorder.Body)
			if err != nil {
				t.Fatal(err)
			}
			delivered, err = io.ReadAll(reader)
			_ = reader.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(delivered, fixture.want) {
			t.Fatalf("delivered %q, want %q", delivered, fixture.want)
		}
	}
}

func TestLauncherScriptAndSessionCompression(t *testing.T) {
	web := t.TempDir()
	name := "_expo/static/js/web/index-abcdef.js"
	body := []byte(strings.Repeat("/* abcdef0123456789 */", 300))
	if err := os.MkdirAll(filepath.Join(web, filepath.Dir(name)), 0700); err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string][]byte{"index.html": {}, name: body, name + ".gz": compressed.Bytes()} {
		if err := os.WriteFile(filepath.Join(web, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{}
	if err := s.ServeWeb(web); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		handler http.HandlerFunc
		typ     string
		cache   string
		plain   []byte
	}{
		{s.assets.ServeHTTP, "text/javascript", "immutable", body},
		{func(w http.ResponseWriter, r *http.Request) { writeSessionPage(w, r, []string{string(body)}) }, "application/json", "no-store", []byte("[\"" + string(body) + "\"]\n")},
	} {
		for _, encoding := range []string{"", "gzip;q=0", "br, gzip;q=0.7"} {
			request := httptest.NewRequest(http.MethodGet, "/"+name, nil)
			request.Header.Set("Accept-Encoding", encoding)
			result := httptest.NewRecorder()
			item.handler(result, request)
			wantGzip := encoding == "br, gzip;q=0.7"
			if result.Code != http.StatusOK || !strings.HasPrefix(result.Header().Get("Content-Type"), item.typ) ||
				!strings.Contains(result.Header().Get("Cache-Control"), item.cache) || result.Header().Get("Vary") != "Accept-Encoding" ||
				(result.Header().Get("Content-Encoding") == "gzip") != wantGzip {
				t.Fatalf("headers for %s %q: %v", item.typ, encoding, result.Header())
			}
			data := result.Body.Bytes()
			if wantGzip {
				if len(data) >= len(item.plain) {
					t.Fatal("compressed page too large")
				}
				reader, err := gzip.NewReader(result.Body)
				if err != nil {
					t.Fatal(err)
				}
				data, err = io.ReadAll(reader)
				_ = reader.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(data, item.plain) {
				t.Fatalf("changed content for %s %q", item.typ, encoding)
			}
		}
	}
}

func TestLauncherNegotiatesPrecompressedScripts(t *testing.T) {
	web := t.TempDir()
	const name = "_expo/static/js/web/index-abcdef.js"
	const body = "console.log(1);"
	// A complete Brotli stream for the script above.
	const br = "\x0b\x07\x80" + body + "\x03"
	var gz bytes.Buffer
	writer := gzip.NewWriter(&gz)
	if _, err := io.WriteString(writer, body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(web, filepath.Dir(name)), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{"index.html": "", name: body, name + ".br": br, name + ".gz": gz.String()} {
		if err := os.WriteFile(filepath.Join(web, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{}
	if err := s.ServeWeb(web); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ accept, encoding, data string }{
		{"br", "br", br},
		{"gzip, deflate, br, zstd", "br", br},
		{"BR; Q=1, gzip;q=0.5", "br", br},
		{"br;q=0.2, gzip", "gzip", gz.String()},
		{"br;q=0, gzip", "gzip", gz.String()},
		{"br;q=bogus, gzip;q=0", "", body},
		{"br;q=0", "", body},
		{"", "", body},
	} {
		req := httptest.NewRequest(http.MethodGet, "/"+name, nil)
		req.Header.Set("Accept-Encoding", tc.accept)
		res := httptest.NewRecorder()
		s.assets.ServeHTTP(res, req)
		if res.Code != http.StatusOK || res.Header().Get("Vary") != "Accept-Encoding" ||
			res.Header().Get("Content-Encoding") != tc.encoding || res.Body.String() != tc.data {
			t.Errorf("accept %q: %d %v, %d bytes", tc.accept, res.Code, res.Header(), res.Body.Len())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/"+name, nil)
	req.Header.Set("Accept-Encoding", "br, gzip")
	req.Header.Set("Range", "bytes=0-2")
	res := httptest.NewRecorder()
	s.assets.ServeHTTP(res, req)
	if res.Code != http.StatusPartialContent || res.Header().Get("Content-Encoding") != "" || res.Body.String() != body[:3] {
		t.Fatal("range must refer to uncompressed script bytes")
	}
}
