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
	for file, data := range map[string][]byte{"index.html": {}, name: body, name + ".gz": compressed.Bytes()} {
		if err := os.WriteFile(filepath.Join(web, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{}
	if err := s.ServeWeb(web); err != nil {
		t.Fatal(err)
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
