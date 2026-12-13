package hub

import (
	"context"
	"database/sql"
	"log"
	"time"
)

const slowSQLiteWriteThreshold = 500 * time.Millisecond

type slowSQLiteWrite struct {
	Operation string `json:"operation"`
	At        int64  `json:"at"`
	HeldMS    int64  `json:"heldMs"`
	WaitMS    int64  `json:"waitMs"`
}

// Measure time waiting for the writer separately from time holding it. Neither
// the local log nor the authenticated peer message includes queries or values.
func (s *Server) beginSQLiteWrite(ctx context.Context, operation string) (*sql.Tx, func(), error) {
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
			Operation: operation, At: time.Now().UnixMilli(), HeldMS: held.Milliseconds(), WaitMS: wait.Milliseconds(),
		}
		s.lastSlowSQLiteWrite.Store(sample)
		log.Printf("slow SQLite write: operation=%s held_ms=%d wait_ms=%d", sample.Operation, sample.HeldMS, sample.WaitMS)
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
		log.Printf("primary Hub slow SQLite write: operation=%s held_ms=%d wait_ms=%d", sample.Operation, sample.HeldMS, sample.WaitMS)
	}
}
