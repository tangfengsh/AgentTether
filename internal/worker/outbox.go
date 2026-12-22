package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"agenttether/internal/protocol"
	_ "modernc.org/sqlite"
)

const localSchema = `
CREATE TABLE IF NOT EXISTS outbox (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	body TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS hub_pair_tasks (
	owner TEXT NOT NULL,
	id TEXT NOT NULL,
	job BLOB NOT NULL,
	state TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (owner,id)
);
CREATE TABLE IF NOT EXISTS workflow_bundle_cache (
 owner TEXT NOT NULL, task_id TEXT NOT NULL, base TEXT NOT NULL, candidate TEXT NOT NULL,
 content BLOB NOT NULL, saved_at INTEGER NOT NULL, PRIMARY KEY(owner,task_id)
);
CREATE TABLE IF NOT EXISTS workflow_terminal_events (
 owner TEXT NOT NULL, task_id TEXT NOT NULL, event_id TEXT NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(owner,task_id)
);
CREATE TABLE IF NOT EXISTS hub_pair_controls (
	owner TEXT NOT NULL,
	task TEXT NOT NULL,
	id TEXT NOT NULL,
	PRIMARY KEY (owner,task,id)
);
CREATE TABLE IF NOT EXISTS shared_agent_sessions (
 owner TEXT NOT NULL, task_id TEXT NOT NULL, member TEXT NOT NULL, project TEXT NOT NULL,
 agent TEXT NOT NULL, root TEXT NOT NULL, thread TEXT NOT NULL, PRIMARY KEY(owner,task_id)
);
CREATE TABLE IF NOT EXISTS task_review_contexts (
	owner TEXT NOT NULL,
	task_id TEXT NOT NULL,
	cwd TEXT NOT NULL,
	base TEXT NOT NULL,
	PRIMARY KEY(owner,task_id)
);
CREATE TABLE IF NOT EXISTS workflow_workspaces (
	owner TEXT NOT NULL,
	task_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	project_root TEXT NOT NULL,
	repo TEXT NOT NULL,
	checkout TEXT NOT NULL,
	directory TEXT NOT NULL,
	base TEXT NOT NULL,
	PRIMARY KEY(owner,task_id)
);
CREATE TABLE IF NOT EXISTS hub_projects (
	device_id TEXT NOT NULL,
	id TEXT NOT NULL,
	name TEXT NOT NULL,
	PRIMARY KEY(device_id,id)
);
CREATE TABLE IF NOT EXISTS hub_project_sources (
	device_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	source_id TEXT NOT NULL,
	root TEXT NOT NULL,
	PRIMARY KEY(device_id,project_id)
);
CREATE TABLE IF NOT EXISTS agent_reply_echoes (uuid TEXT PRIMARY KEY, reply_id TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS claude_question_prompts (
	owner TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	approval_id TEXT NOT NULL,
	turn_id TEXT PRIMARY KEY,
	expires_at INTEGER NOT NULL,
	answers TEXT NOT NULL DEFAULT '',
	delivered INTEGER NOT NULL DEFAULT 0,
	UNIQUE(owner,thread_id,approval_id)
);
CREATE TABLE IF NOT EXISTS reply_inbox (
	owner TEXT NOT NULL,
	id TEXT NOT NULL,
	body TEXT NOT NULL,
	state TEXT NOT NULL,
	receipt_id TEXT NOT NULL,
	received_at INTEGER NOT NULL,
	PRIMARY KEY(owner,id)
);
CREATE INDEX IF NOT EXISTS reply_inbox_pending ON reply_inbox(owner,state,received_at);
CREATE TABLE IF NOT EXISTS hub_pair_reply_inputs (
	owner TEXT NOT NULL,
	id TEXT NOT NULL,
	digest BLOB NOT NULL,
	PRIMARY KEY (owner,id)
);
CREATE TABLE IF NOT EXISTS hub_pair_reply_events (
	owner TEXT NOT NULL,
	id TEXT NOT NULL,
	kind TEXT NOT NULL,
	event TEXT NOT NULL,
	PRIMARY KEY (owner,id,kind)
);
CREATE TABLE IF NOT EXISTS session_deletion_inbox (
	owner TEXT NOT NULL,
	id TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	result TEXT,
	PRIMARY KEY(owner,id)
);
CREATE TABLE IF NOT EXISTS observation_cursor (
	path TEXT PRIMARY KEY,
	native_id TEXT NOT NULL,
	offset INTEGER NOT NULL,
	cwd TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS observation_cursor_workspaces ON observation_cursor(cwd,updated_at DESC);
CREATE TABLE IF NOT EXISTS observation_codex_metadata (
	path TEXT PRIMARY KEY
);
CREATE TABLE IF NOT EXISTS observation_claude_cursor (
	path TEXT PRIMARY KEY,
	state TEXT NOT NULL
);
`

type outbox struct{ db *sql.DB }

type observationCursor struct {
	Path, NativeID, CWD string
	Offset              int64
	Claude              *claudeTranscriptState
	CodexMetadata       bool
}

func openOutbox(config string) (*outbox, error) {
	path := filepath.Join(filepath.Dir(config), filepath.Base(config)+".state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, query := range []string{"PRAGMA busy_timeout=2000", "PRAGMA journal_mode=WAL", "PRAGMA synchronous=FULL", localSchema} {
		if _, err := db.Exec(query); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &outbox{db: db}, nil
}

func prepareEvent(e protocol.Event) (protocol.Event, []byte, error) {
	if e.ID == "" {
		e.ID = "e-" + protocol.Token()
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UnixMilli()
	}
	data, err := json.Marshal(e)
	return e, data, err
}

func (b *outbox) append(ctx context.Context, e protocol.Event) error {
	e, data, err := prepareEvent(e)
	if err != nil {
		return err
	}
	_, err = b.db.ExecContext(ctx, "INSERT OR IGNORE INTO outbox(id,body) VALUES(?,?)", e.ID, string(data))
	return err
}

func (b *outbox) cursor(ctx context.Context, path string) (observationCursor, error) {
	c := observationCursor{Path: path}
	err := b.db.QueryRowContext(ctx, `SELECT native_id,offset,cwd,
		EXISTS(SELECT 1 FROM observation_codex_metadata WHERE path=?1) FROM observation_cursor WHERE path=?1`, path).
		Scan(&c.NativeID, &c.Offset, &c.CWD, &c.CodexMetadata)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return c, err
}

func (b *outbox) loadClaudeCursor(ctx context.Context, cursor *observationCursor) error {
	cursor.Claude = &claudeTranscriptState{Questions: make(map[string]bool)}
	if cursor.Offset == 0 {
		return nil
	}
	var body string
	err := b.db.QueryRowContext(ctx, "SELECT state FROM observation_claude_cursor WHERE path=?", cursor.Path).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), cursor.Claude)
}

func (b *outbox) checkpoint(ctx context.Context, c observationCursor, events []protocol.Event) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range events {
		e, data, err := prepareEvent(e)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbox(id,body) VALUES(?,?)
			ON CONFLICT(id) DO UPDATE SET body=excluded.body
			WHERE json_extract(outbox.body,'$.kind')='tool' AND json_extract(excluded.body,'$.kind')='tool'
			AND ((COALESCE(json_extract(outbox.body,'$.text'),'')='' AND json_extract(excluded.body,'$.text')<>'')
				OR (COALESCE(json_extract(outbox.body,'$.toolTarget'),'')='' AND json_extract(excluded.body,'$.toolTarget')<>''))`, e.ID, string(data)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO observation_cursor(path,native_id,offset,cwd,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET native_id=excluded.native_id,offset=excluded.offset,cwd=excluded.cwd,updated_at=excluded.updated_at`,
		c.Path, c.NativeID, c.Offset, c.CWD, time.Now().UnixMilli()); err != nil {
		return err
	}
	if c.CodexMetadata {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO observation_codex_metadata(path) VALUES(?)`, c.Path); err != nil {
			return err
		}
	}
	if c.Claude != nil {
		if len(c.Claude.Questions) == 0 && c.Claude.StatusAt == 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM observation_claude_cursor WHERE path=?", c.Path); err != nil {
				return err
			}
		} else {
			body, err := json.Marshal(c.Claude)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO observation_claude_cursor(path,state) VALUES(?,?)
				ON CONFLICT(path) DO UPDATE SET state=excluded.state`, c.Path, string(body)); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (b *outbox) batch(ctx context.Context) (events []protocol.Event, through int64, more bool, err error) {
	rows, err := b.db.QueryContext(ctx, "SELECT seq,body FROM outbox ORDER BY seq LIMIT ?", protocol.EventBatch+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(events) == protocol.EventBatch {
			more = true
			break
		}
		var body string
		if err := rows.Scan(&through, &body); err != nil {
			return nil, 0, false, err
		}
		var e protocol.Event
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			return nil, 0, false, err
		}
		events = append(events, e)
	}
	return events, through, more, rows.Err()
}

func (b *outbox) acknowledge(ctx context.Context, through int64) error {
	if through == 0 {
		return nil
	}
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE reply_inbox SET state='ready' WHERE state='staged'
		AND receipt_id IN (SELECT id FROM outbox WHERE seq<=?)`, through); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM reply_inbox WHERE state='deferred'
		AND receipt_id IN (SELECT id FROM outbox WHERE seq<=?)`, through); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM outbox WHERE seq<=?", through); err != nil {
		return err
	}
	return tx.Commit()
}
