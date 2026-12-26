package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"agenttether/internal/protocol"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS pairing_codes (
	hash BLOB PRIMARY KEY,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	platform TEXT NOT NULL,
	public_key BLOB NOT NULL,
	last_seen INTEGER NOT NULL DEFAULT 0,
	revoked INTEGER NOT NULL DEFAULT 0,
	projects TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS device_reply_inbox (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
	supported INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS device_worker_versions (
	device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
	version TEXT NOT NULL
);
`

func openStore(path string) (*sql.DB, error) {
	// database/sql may replace a canceled transaction's connection. Put
	// connection-local settings on every writer instead of losing them on
	// reconnect. WAL mode itself persists in the database.
	pragmas := []string{"busy_timeout(5000)", "foreign_keys(ON)", "cache_size(-32768)"}
	file := isStoreFile(path)
	if file {
		var err error
		path, err = storeURI(path, url.Values{"_pragma": append(pragmas, "wal_autocheckpoint(8192)")})
		if err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	init := []string{"PRAGMA journal_mode = WAL"}
	if !file {
		for _, pragma := range pragmas {
			init = append(init, "PRAGMA "+pragma)
		}
	}
	for _, statement := range append(init, schema, taskSchema, dispatchAgentSchema, sessionSchema, desktopApprovalSchema, sessionReplySchema, sessionActionSchema, sessionDeletionSchema, appSchema, sharingSchema, spaceSchema, projectCreationSchema, pushSchema, attachmentSchema, modelSchema, workerUpdateSchema, workflowSchema, skillSchema) {
		if _, err := db.Exec(statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("initialize database: %w", err)
		}
	}
	return db, nil
}

func openReadStore(path string, connections int) (*sql.DB, error) {
	return openFilePool(path, connections, "ro")
}

func isStoreFile(path string) bool {
	// Private in-memory databases and custom SQLite URIs keep their existing
	// connection semantics.
	return path != "" && path != ":memory:" && !strings.HasPrefix(path, "file:")
}

func storeURI(path string, params url.Values) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: params.Encode()}
	return uri.String(), nil
}

func openFilePool(path string, connections int, mode string) (*sql.DB, error) {
	if !isStoreFile(path) {
		return nil, nil
	}
	uri, err := storeURI(path, url.Values{"mode": {mode}, "_pragma": {"busy_timeout(1000)", "cache_size(-8192)", "temp_store(MEMORY)"}})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(connections)
	db.SetMaxIdleConns(connections)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func (s *Server) reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func (s *Server) sessionReader() *sql.DB {
	if s.sessionReadDB != nil {
		return s.sessionReadDB
	}
	return s.reader()
}

func (s *Server) checkAppDatabase(ctx context.Context) error {
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return s.reader().PingContext(check)
}

var errPairing = errors.New("invalid, expired, or already used pairing code")

func (s *Server) createCode(ctx context.Context, now, expires int64) (string, error) {
	code := protocol.Token()
	hash := sha256.Sum256([]byte(code))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM pairing_codes WHERE expires_at <= ?", now); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO pairing_codes(hash, expires_at) VALUES(?, ?)", hash[:], expires); err != nil {
		return "", err
	}
	return code, tx.Commit()
}

func (s *Server) enroll(ctx context.Context, code string, now int64, d protocol.Device, key []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hash := sha256.Sum256([]byte(code))
	result, err := tx.ExecContext(ctx, "DELETE FROM pairing_codes WHERE hash = ? AND expires_at > ?", hash[:], now)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errPairing
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)",
		d.ID, d.Name, d.Platform, key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) devices(ctx context.Context) ([]protocol.Device, error) {
	return s.devicesInSpace(ctx, "")
}

func (s *Server) devicesInSpace(ctx context.Context, space string) ([]protocol.Device, error) {
	group := deviceSpaceSQL("d.id")
	rows, err := s.reader().QueryContext(ctx, `SELECT d.id,d.name,d.platform,d.last_seen,d.revoked,d.projects,COALESCE(v.version,''),COALESCE(c.arch,''),a.agents,`+group+`,w.device_id IS NOT NULL,b.device_id IS NOT NULL
		FROM devices d LEFT JOIN device_worker_versions v ON v.device_id=d.id
		LEFT JOIN device_dispatch_agents a ON a.device_id=d.id
		LEFT JOIN device_workflow_tasks w ON w.device_id=d.id
		LEFT JOIN device_bot_dispatch b ON b.device_id=d.id
		LEFT JOIN worker_update_checks c ON c.device_id=d.id
		WHERE (?1='' OR `+group+`=?1) ORDER BY d.name,d.id`, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []protocol.Device{}
	for rows.Next() {
		var d protocol.Device
		var projects string
		var agents sql.NullString
		if err := rows.Scan(&d.ID, &d.Name, &d.Platform, &d.LastSeen, &d.Revoked, &projects, &d.WorkerVersion, &d.WorkerArch, &agents, &d.SpaceID, &d.WorkflowTasks, &d.BotDispatch); err != nil {
			return nil, err
		}
		d.BotDispatch = d.BotDispatch && s.botsEnabled()
		if err := json.Unmarshal([]byte(projects), &d.Projects); err != nil {
			return nil, err
		}
		if agents.Valid {
			if err := json.Unmarshal([]byte(agents.String), &d.DispatchAgents); err != nil {
				return nil, err
			}
		}
		items = append(items, d)
	}
	return items, rows.Err()
}
