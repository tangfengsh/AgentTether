package hub

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"
)

const slowSQLiteWriteThreshold = 500 * time.Millisecond

type slowSQLiteWrite struct {
	Operation string             `json:"operation"`
	At        int64              `json:"at"`
	HeldMS    int64              `json:"heldMs"`
	WaitMS    int64              `json:"waitMs"`
	Batch     *sqliteBatchTiming `json:"batch,omitempty"`
}

// Only counts and timings cross the pair connection. A nil CommitMS
// distinguishes an early rollback from a fast commit.
type sqliteBatchTiming struct {
	Items    int    `json:"items"`
	CommitMS *int64 `json:"commitMs,omitempty"`
}

func (b *sqliteBatchTiming) commit(tx *sql.Tx) error {
	start := time.Now()
	err := tx.Commit()
	elapsed := time.Since(start).Milliseconds()
	b.CommitMS = &elapsed
	return err
}

func (s *slowSQLiteWrite) detail() string {
	if s.Batch == nil || s.Batch.Items < 0 {
		return ""
	}
	if s.Batch.CommitMS == nil {
		return fmt.Sprintf(" items=%d commit=not_attempted", s.Batch.Items)
	}
	commit := *s.Batch.CommitMS
	if commit < 0 || commit > s.HeldMS {
		return ""
	}
	return fmt.Sprintf(" items=%d apply_ms=%d commit_ms=%d", s.Batch.Items, s.HeldMS-commit, commit)
}

// Measure time waiting for the writer separately from time holding it. Neither
// the local log nor the authenticated peer message includes queries or values.
func (s *Server) beginSQLiteWrite(ctx context.Context, operation string) (*sql.Tx, func(), error) {
	return s.beginSQLiteBatch(ctx, operation, nil)
}

func (s *Server) beginSQLiteBatch(ctx context.Context, operation string, batch *sqliteBatchTiming) (*sql.Tx, func(), error) {
	start := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	acquired := time.Now()
	return tx, func() {
		_ = tx.Rollback()
		wait, held := acquired.Sub(start), time.Since(acquired)
		if held < slowSQLiteWriteThreshold && wait < slowSQLiteWriteThreshold {
			return
		}
		sample := &slowSQLiteWrite{
			Operation: operation, Batch: batch, At: time.Now().UnixMilli(), HeldMS: held.Milliseconds(), WaitMS: wait.Milliseconds(),
		}
		s.lastSlowSQLiteWrite.Store(sample)
		log.Printf("slow SQLite write: operation=%s held_ms=%d wait_ms=%d%s", sample.Operation, sample.HeldMS, sample.WaitMS, sample.detail())
	}, nil
}

func (s *Server) logPeerSQLiteWrite(sample *slowSQLiteWrite) {
	if sample == nil || sample.At <= 0 || max(sample.HeldMS, sample.WaitMS) < slowSQLiteWriteThreshold.Milliseconds() || sample.WaitMS < 0 {
		return
	}
	switch sample.Operation {
	case "cluster_apply", "worker_sync", "worker_heartbeat", "worker_connect", "app_activity", "session_delete", "project_create", "worker_revoke":
	default:
		return
	}
	if previous := s.cluster.peerSQLiteWriteAt.Load(); sample.At > previous && s.cluster.peerSQLiteWriteAt.CompareAndSwap(previous, sample.At) {
		log.Printf("primary Hub slow SQLite write: operation=%s held_ms=%d wait_ms=%d%s at_ms=%d", sample.Operation, sample.HeldMS, sample.WaitMS, sample.detail(), sample.At)
	}
}
