package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"agenttether/internal/protocol"
)

// CopyPrimaryDatabase is an installer operation. The Windows installer stops
// the registered service and pins the directories first. Never open the old
// database with SQLite: even a successful recovery must only change the copy.
func CopyPrimaryDatabase(source, target string) (string, error) {
	for _, path := range []string{source, target} {
		if !filepath.IsAbs(path) || filepath.Base(path) != "agenttether.db" {
			return "", errors.New("expected an absolute native Hub database path")
		}
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", errors.New("database destination must be empty")
	}
	// SQLite rebuilds the transient shared memory index from the copied WAL.
	for _, suffix := range []string{"", "-wal", "-journal"} {
		info, err := os.Lstat(source + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || (suffix == "" && info.Size() < 100) {
			return "", errors.New("incomplete or invalid primary database file")
		}
		if err := copyDatabaseFile(source+suffix, target+suffix, info.Size()); err != nil {
			return "", fmt.Errorf("copy primary database%s: %w", suffix, err)
		}
	}
	// Use rw without create, so recovery of a cold WAL or hot journal works
	// even when the old process was stopped abruptly by Task Scheduler.
	db, err := openFilePool(target, 1, "rw")
	if err != nil {
		return "", err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var id, node, check string
	if err := db.QueryRowContext(ctx, "SELECT cluster_id,node FROM hub_cluster_state WHERE id=1 AND applying=0").Scan(&id, &node); err != nil {
		return "", fmt.Errorf("check copied Hub identity: %w", err)
	}
	if node != protocol.HomeHub || id == "" {
		return "", errors.New("copy is not a paired primary Hub")
	}
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&check); err != nil {
		return "", fmt.Errorf("check copied database: %w", err)
	}
	if check != "ok" {
		return "", errors.New("copied database failed SQLite quick_check")
	}
	return id, db.Close()
}

func copyDatabaseFile(source, target string, size int64) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer dst.Close()
	from, to := sha256.New(), sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, from), src)
	if err != nil {
		return err
	}
	if err = dst.Sync(); err != nil {
		return err
	}
	if _, err = dst.Seek(0, io.SeekStart); err != nil {
		return err
	}
	m, err := io.Copy(to, dst)
	if err != nil {
		return err
	}
	if n != size || n != m || !bytes.Equal(from.Sum(nil), to.Sum(nil)) {
		return errors.New("database file verification failed")
	}
	return dst.Close()
}
