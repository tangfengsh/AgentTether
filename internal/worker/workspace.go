package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

const (
	toolDenied  = "workspace_denied"
	toolMissing = "workspace_missing"
	maxToolFile = 1 << 20
)

func (w *taskWorker) workspaceRequest(ctx context.Context, cwd string, read protocol.SessionDiffRead) (*protocol.WorkspaceResult, string) {
	r := read.Tool
	if r == nil || !r.Valid() || len(read.Login) != 43 || protocol.MemberTask(read.TaskID) {
		return nil, toolDenied
	}
	cfg, err := w.loadConfig()
	if err != nil {
		return nil, toolDenied
	}
	if r.Kind == "quota" {
		return w.sessionQuota(ctx, cfg, read), ""
	}
	// Observation-only sources and catch-all home directory observations do not
	// grant browsing rights. Require a registered, dispatchable project.
	_, configured := cfg.workspace(read.ProjectID)
	if read.ProjectID == protocol.AllAgentSessionsID || !configured && protocol.ValidRecentProjectID(read.ProjectID) {
		return nil, toolDenied
	}
	root, err := w.resolveManagedProject(ctx, cfg, read.ProjectID)
	if err != nil {
		return nil, toolDenied
	}
	if relative, ok := sharedReportPath(root, cwd); root != cwd && (!ok || sensitiveDocument(relative)) {
		return nil, toolDenied
	}
	switch r.Kind {
	case "files", "file":
		return workspaceFiles(ctx, cwd, *r)
	case "sources":
		return &protocol.WorkspaceResult{Sources: cfg.LocalReports}, ""
	}
	key := toolKey{read.Login, read.ProjectID, read.TaskID, read.ThreadID, read.Agent, cwd, r.Handle}
	if strings.HasPrefix(r.Kind, "terminal-") {
		project, ok := cfg.workspace(read.ProjectID)
		if !ok || project.ObserveOnly || !project.Terminal {
			return nil, "terminal_disabled"
		}
		return w.tools.terminal(ctx, w, key, *r)
	}
	return w.tools.preview(ctx, w, key, *r, cfg)
}

func allowedName(path string) bool {
	return path != "" && fs.ValidPath(path) && !strings.ContainsAny(path, "\\:\x00\r\n") && !sensitiveDocument(path) && len(path) <= 1024
}

func workspaceFiles(ctx context.Context, cwd string, r protocol.WorkspaceRequest) (*protocol.WorkspaceResult, string) {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return nil, toolDenied
	}
	defer root.Close()
	path := r.Path
	if path != "" {
		if !allowedName(path) {
			return nil, toolDenied
		}
		// Reject links in every path component, including links pointing at
		// hidden files inside the root. Root also prevents escapes during a race.
		prefix := ""
		for part := range strings.SplitSeq(path, "/") {
			prefix += part
			info, e := root.Lstat(filepath.FromSlash(prefix))
			if e != nil {
				return nil, toolMissing
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, toolDenied
			}
			prefix += "/"
		}
	}
	result := &protocol.WorkspaceResult{}
	if r.Kind == "file" {
		info, err := root.Lstat(filepath.FromSlash(path))
		if err != nil || !info.Mode().IsRegular() {
			return nil, toolDenied
		}
		if info.Size() > maxToolFile {
			return nil, "workspace_size"
		}
		file, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			return nil, toolMissing
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
			return nil, toolDenied
		}
		body, err := io.ReadAll(io.LimitReader(file, maxToolFile+1))
		if err != nil || len(body) > maxToolFile {
			return nil, "workspace_size"
		}
		switch media := http.DetectContentType(body); media {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
			result.Content = body
			result.Media = media
		default:
			if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
				return nil, "workspace_binary"
			}
			lower := strings.ToLower(string(body))
			for _, token := range []string{"private key-----", "\"access_token\":", "\"private_key\":", "\"client_secret\":"} {
				if strings.Contains(lower, token) {
					return nil, toolDenied
				}
			}
			// Reserve room for JSON escaping and the signed response envelope.
			if data, _ := json.Marshal(string(body)); len(data) > protocol.MaxDiffResponse-2048 {
				return nil, "workspace_size"
			}
			result.Text = string(body)
		}
		return result, ""
	}
	if path == "" {
		path = "."
	}
	dir, err := root.Stat(filepath.FromSlash(path))
	if err != nil || !dir.IsDir() {
		return nil, toolMissing
	}
	term := strings.ToLower(strings.TrimSpace(r.Search))
	visited, matched := 0, 0
	err = fs.WalkDir(root.FS(), path, func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if name == path {
				return err
			}
			return nil
		}
		if name == path {
			return nil
		}
		visited++
		if visited > 30000 {
			result.More = true
			return fs.SkipAll
		}
		if entry.Type()&os.ModeSymlink != 0 || !allowedName(name) || entry.IsDir() && entry.Name() == "node_modules" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if strings.Contains(strings.ToLower(entry.Name()), term) {
			if matched >= r.Offset {
				if len(result.Entries) >= 100 {
					result.More = true
					return fs.SkipAll
				}
				if info, e := entry.Info(); e == nil && (info.IsDir() || info.Mode().IsRegular()) {
					result.Entries = append(result.Entries, protocol.WorkspaceEntry{Name: name, Directory: entry.IsDir(), Size: info.Size()})
				}
			}
			matched++
		}
		if entry.IsDir() && term == "" {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, toolMissing
	}
	if result.More && visited <= 30000 {
		result.Offset = matched
	}
	return result, ""
}

// Rate limits are optional and account-specific. Only read the most recent
// numeric Codex snapshot in this thread, never the credentials or transcript.
func (w *taskWorker) sessionQuota(ctx context.Context, cfg Config, read protocol.SessionDiffRead) *protocol.WorkspaceResult {
	empty := &protocol.WorkspaceResult{}
	if read.Agent != protocol.AgentCodex || read.ThreadID == "" {
		return empty
	}
	var path string
	if w.outbox.db.QueryRowContext(ctx, "SELECT path FROM observation_cursor WHERE native_id=? ORDER BY updated_at DESC LIMIT 1", read.ThreadID).Scan(&path) != nil {
		return empty
	}
	path, _, _ = strings.Cut(path, "\x00")
	home, err := codexHome(cfg.CodexHome)
	if err != nil {
		return empty
	}
	base := filepath.Join(home, "sessions")
	relative, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(relative) || !strings.HasSuffix(path, ".jsonl") || !strings.HasPrefix(filepath.Base(path), "rollout-") {
		return empty
	}
	dir, err := os.OpenRoot(base)
	if err != nil {
		return empty
	}
	defer dir.Close()
	f, err := dir.Open(relative)
	if err != nil {
		return empty
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return empty
	}
	start := max(0, info.Size()-(2<<20))
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return empty
	}
	if start > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	return parseQuota(data)
}

func parseQuota(data []byte) *protocol.WorkspaceResult {
	type window struct {
		Used    *float64 `json:"used_percent"`
		Minutes int      `json:"window_minutes"`
		Reset   int64    `json:"resets_at"`
	}
	result := &protocol.WorkspaceResult{}
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"rate_limits"`)) {
			continue
		}
		var item struct {
			Timestamp time.Time
			Type      string
			Payload   struct {
				Type   string
				Limits struct{ Primary, Secondary window } `json:"rate_limits"`
			}
		}
		if json.Unmarshal(line, &item) != nil || item.Type != "event_msg" || item.Payload.Type != "token_count" || item.Timestamp.IsZero() || item.Timestamp.UnixMilli() < result.Updated {
			continue
		}
		var windows []protocol.UsageWindow
		for _, v := range []window{item.Payload.Limits.Primary, item.Payload.Limits.Secondary} {
			if v.Used != nil && *v.Used >= 0 && *v.Used <= 100 && v.Minutes > 0 && v.Minutes <= 525600 && v.Reset >= 0 && v.Reset < math.MaxInt64/1000 {
				windows = append(windows, protocol.UsageWindow{Minutes: v.Minutes, Used: *v.Used, Reset: v.Reset * 1000})
			}
		}
		if len(windows) > 0 {
			result.Windows = windows
			result.Updated = item.Timestamp.UnixMilli()
		}
	}
	return result
}
