package worker

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agenttether/internal/protocol"
)

func (w *taskWorker) scanTraeTranscripts(cfg Config) error {
	paths, result := traeDBPaths()
	for _, path := range paths {
		result = errors.Join(result, w.readTraeDB(cfg, path))
	}
	return result
}

func traeDBPaths() ([]string, error) {
	base := os.Getenv("APPDATA")
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		base = filepath.Join(home, "Library", "Application Support")
	}
	if !filepath.IsAbs(base) {
		return nil, nil
	}
	var paths []string
	var result error
	for _, app := range []string{"Trae", "Trae CN"} {
		root := filepath.Join(base, app, "User")
		global := filepath.Join(root, "globalStorage")
		if info, err := os.Lstat(global); err == nil && info.IsDir() {
			paths = append(paths, filepath.Join(global, "state.vscdb"))
		}
		workspaces := filepath.Join(root, "workspaceStorage")
		info, err := os.Lstat(workspaces)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(workspaces)
		if err != nil {
			result = errors.Join(result, err)
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				paths = append(paths, filepath.Join(workspaces, entry.Name(), "state.vscdb"))
			}
		}
	}
	return paths, result
}

const traeTranscriptKey = "memento/icube-ai-agent-storage"
const traePayloadQuery = `SELECT value FROM ItemTable WHERE key=? AND length(CAST(value AS BLOB))<=33554432`

func openTraeDB(path, mode string) (*sql.DB, error) {
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=" + mode}
	return sql.Open("sqlite", uri.String())
}

func (w *taskWorker) readTraeDB(cfg Config, path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	db, err := openTraeDB(path, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var payload []byte
	err = db.QueryRowContext(w.ctx, traePayloadQuery, traeTranscriptKey).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	hash := sha256.Sum256(payload)
	key := "trae-snapshot\x00" + path
	cursor, err := w.outbox.cursor(w.ctx, key)
	fingerprint := protocol.Encode(hash[:])
	if err != nil || cursor.NativeID == fingerprint {
		return err
	}
	var store struct{ List []json.RawMessage }
	if json.Unmarshal(payload, &store) != nil {
		return nil
	}
	project := projectForCWD(cfg, "")
	var events []protocol.Event
	for _, raw := range store.List {
		var session struct {
			SessionID, Title     string
			CreatedAt, UpdatedAt json.RawMessage
			Messages             []struct {
				Role, Content    string
				Timestamp        json.RawMessage
				AgentTaskContent json.RawMessage
			}
		}
		if json.Unmarshal(raw, &session) != nil || strings.TrimSpace(session.SessionID) == "" {
			continue
		}
		id := agentTranscriptID(protocol.AgentTrae, session.SessionID)
		started := transcriptTime(transcriptRecord{Timestamp: session.CreatedAt, CreatedAt: session.UpdatedAt}, info.ModTime())
		for index, message := range session.Messages {
			at := transcriptTime(transcriptRecord{Timestamp: message.Timestamp}, started).UnixMilli()
			add := func(event protocol.Event) {
				digest := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s", id, index, event.Kind))
				event.ID = "e-" + protocol.Encode(digest[:])
				event.NativeSessionID, event.ProjectID, event.Agent, event.CreatedAt = id, project, protocol.AgentTrae, at
				if cfg.sharesObservation(event) {
					events = append(events, event)
				}
			}
			kind, content := "", strings.TrimSpace(safeText(message.Content))
			switch strings.ToLower(message.Role) {
			case "user":
				kind = "user_message"
			case "assistant":
				kind = "output"
				var task struct {
					Content, Text, Proposal string
				}
				if json.Unmarshal(message.AgentTaskContent, &task) == nil {
					if content == "" {
						for _, text := range []string{task.Content, task.Text, task.Proposal} {
							if content = strings.TrimSpace(safeText(text)); content != "" {
								break
							}
						}
					}
				}
			}
			if kind != "" && content != "" {
				add(protocol.Event{Kind: kind, Text: content, SessionTitle: transcriptTitle(session.Title)})
			}
		}
	}
	if err := w.outbox.checkpoint(w.ctx, observationCursor{Path: key, NativeID: fingerprint}, events); err != nil {
		return err
	}
	if len(events) != 0 {
		w.notify()
	}
	return nil
}
