package protocol

import (
	"strings"
	"testing"
)

func TestWorkspaceRequestBounds(t *testing.T) {
	for _, r := range []WorkspaceRequest{
		{Kind: "files", Search: strings.Repeat("字", 100)},
		{Kind: "file", Path: "src/demo.ts"},
		{Kind: "preview-click", Handle: "v", Sequence: 1, Mobile: true, X: 389, Y: 843},
		{Kind: "preview-click", Handle: "v", Sequence: 1, X: 1279, Y: 799},
		{Kind: "preview-scroll", Handle: "v", Sequence: 1, Y: -480},
		{Kind: "preview-open", Handle: "v", URL: "http://127.0.0.1:8790/demo/"},
		{Kind: "terminal-input", Handle: "v", Sequence: 1, Input: "\x03"},
	} {
		if !r.Valid() {
			t.Fatalf("rejected valid request %+v", r)
		}
	}
	for _, r := range []WorkspaceRequest{
		{Kind: "files", Search: strings.Repeat("字", 101)},
		{Kind: "file", Path: "/root"},
		{Kind: "files", Path: "../project"},
		{Kind: "file", Path: "dir\\file"},
		{Kind: "files", Offset: -1},
		{Kind: "preview-click", Handle: "v", Sequence: 1, Mobile: true, X: 390, Y: 3},
		{Kind: "preview-click", Handle: "v", Sequence: 1, X: 20, Y: 800},
		{Kind: "preview-click", Handle: "v", Sequence: 1, X: 0, Y: -1},
		{Kind: "preview-open", Handle: "v", URL: "https://example.test/"},
		{Kind: "preview-reload", Handle: "v"},
		{Kind: "terminal-open", Handle: "v", Input: "x"},
		{Kind: "terminal-input", Handle: "v", Input: "x"},
		{Kind: "terminal-input", Sequence: 1, Input: "x"},
		{Kind: "unknown"},
	} {
		if r.Valid() {
			t.Fatalf("accepted invalid request %+v", r)
		}
	}
}
