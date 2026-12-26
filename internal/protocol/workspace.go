package protocol

import (
	"io/fs"
	"strings"
	"unicode/utf8"
)

// WorkspaceRequest uses the same signed, bounded Worker transport as session
// reviews. The Hub derives Login from the authenticated owner, never the body.
type WorkspaceRequest struct {
	Kind     string `json:"kind"`
	Path     string `json:"path,omitempty"`
	Search   string `json:"search,omitempty"`
	Handle   string `json:"handle,omitempty"`
	Sequence int64  `json:"sequence,omitempty"`
	Input    string `json:"input,omitempty"`
	URL      string `json:"url,omitempty"`
	Mobile   bool   `json:"mobile,omitempty"`
	X        int    `json:"x,omitempty"`
	Y        int    `json:"y,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}

func (r WorkspaceRequest) Valid() bool {
	if len(r.Path) > 1024 || utf8.RuneCountInString(r.Search) > 100 || len(r.Input) > 2048 || len(r.URL) > 1800 ||
		!utf8.ValidString(r.Path) || strings.ContainsAny(r.Path, "\\:\x00\r\n") || r.Offset < 0 || r.Offset > 1<<30 {
		return false
	}
	switch r.Kind {
	case "files", "file":
		return (r.Path == "" && r.Kind == "files") || (fs.ValidPath(r.Path) && r.Path != ".")
	case "quota", "sources":
		return true
	case "terminal-open", "terminal-poll", "terminal-close", "preview-poll", "preview-close":
		return ValidID(r.Handle) && r.Input == ""
	case "preview-open":
		_, err := LocalReportURL(r.URL)
		return ValidID(r.Handle) && err == nil
	case "terminal-input", "preview-input":
		return ValidID(r.Handle) && r.Sequence > 0 && r.Input != ""
	case "preview-reload":
		return ValidID(r.Handle) && r.Sequence > 0 && r.Input == ""
	case "preview-click":
		width, height := PreviewSize(r.Mobile)
		return ValidID(r.Handle) && r.Sequence > 0 && r.X >= 0 && r.X < width && r.Y >= 0 && r.Y < height
	case "preview-scroll":
		return ValidID(r.Handle) && r.Sequence > 0 && r.Y >= -1200 && r.Y <= 1200
	}
	return false
}

func PreviewSize(mobile bool) (int, int) {
	if mobile {
		return 390, 844
	}
	return 1280, 800
}

type WorkspaceEntry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory,omitempty"`
	Size      int64  `json:"size,omitempty"`
}
type UsageWindow struct {
	Minutes int     `json:"minutes"`
	Used    float64 `json:"used"`
	Reset   int64   `json:"reset"`
}
type WorkspaceResult struct {
	Entries  []WorkspaceEntry `json:"entries,omitempty"`
	Sources  []string         `json:"sources,omitempty"`
	Windows  []UsageWindow    `json:"windows,omitempty"`
	Updated  int64            `json:"updated,omitempty"`
	Text     string           `json:"text,omitempty"`
	Media    string           `json:"media,omitempty"`
	Content  []byte           `json:"content,omitempty"`
	More     bool             `json:"more,omitempty"`
	Exited   bool             `json:"exited,omitempty"`
	Sequence int64            `json:"sequence,omitempty"`
	Offset   int              `json:"offset,omitempty"`
}
