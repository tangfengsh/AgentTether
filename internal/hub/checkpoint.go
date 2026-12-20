package hub

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"agenttether/internal/protocol"
)

type sqliteStorage struct {
	drive                     string
	beats, persisted, batched atomic.Uint64
	last                      atomic.Pointer[sqliteCheckpoint]
}

// Only the Windows drive letter and aggregate counters can cross the
// authenticated Hub pair link. Do not send a database path or share name.
type sqliteCheckpoint struct {
	At        int64               `json:"at"`
	Drive     string              `json:"drive,omitempty"`
	ElapsedMS int64               `json:"elapsedMs"`
	Frames    int                 `json:"frames"`
	Copied    int                 `json:"copied"`
	Busy      int                 `json:"busy"`
	Beats     uint64              `json:"beats"`
	Persisted uint64              `json:"persisted"`
	Batched   uint64              `json:"batched"`
	Pressure  *checkpointPressure `json:"pressure,omitempty"`
}

// Sample the Windows host at checkpoint time even when its Worker cannot
// connect. Only aggregate counters go to the paired Hub. Faults include
// soft faults, so an increase alone is not evidence of disk paging.
type checkpointPressure struct {
	AvailableMB uint64 `json:"availableMB"`
	MemoryPct   uint32 `json:"memoryPct"`
	WorkingMB   uint64 `json:"workingMB"`
	Faults      uint32 `json:"faults"`
	CPUPct      int    `json:"cpuPct"` // -1 before the first sampling interval
	idle, total uint64
}

func (p *checkpointPressure) cpuSince(previous *sqliteCheckpoint) {
	p.CPUPct = -1
	if previous == nil || previous.Pressure == nil {
		return
	}
	prev := previous.Pressure
	if prev.total == 0 || p.total <= prev.total || p.idle < prev.idle {
		return
	}
	elapsed, idle := p.total-prev.total, p.idle-prev.idle
	if idle <= elapsed {
		p.CPUPct = int(100 * float64(elapsed-idle) / float64(elapsed))
	}
}

func (p *checkpointPressure) detail() string {
	if p == nil || p.MemoryPct > 100 || p.CPUPct < -1 || p.CPUPct > 100 {
		return ""
	}
	return fmt.Sprintf(" available_mb=%d memory_pct=%d hub_working_mb=%d hub_faults=%d cpu_pct=%d",
		p.AvailableMB, p.MemoryPct, p.WorkingMB, p.Faults, p.CPUPct)
}

func driveLetter(volume string) string {
	if len(volume) == 2 && volume[1] == ':' {
		v := strings.ToUpper(volume[:1])
		if len(v) == 1 && v[0] >= 'A' && v[0] <= 'Z' {
			return v
		}
	}
	return ""
}

func (s *sqliteStorage) init(path string) {
	if abs, err := filepath.Abs(path); err == nil {
		s.drive = driveLetter(filepath.VolumeName(abs))
	}
}

func (c *hubCluster) logPeerCheckpoint(x *sqliteCheckpoint) {
	if x == nil || x.At <= c.peerCheckpointAt || x.ElapsedMS < 0 || x.Frames < 0 || x.Copied < 0 || x.Copied > x.Frames || x.Persisted > x.Beats {
		return
	}
	if c.peerCheckpointAt != 0 && x.At-c.peerCheckpointAt < 60000 && x.ElapsedMS < slowSQLiteWriteThreshold.Milliseconds() && x.Busy == 0 {
		return
	}
	c.peerCheckpointAt = x.At
	log.Printf("primary Hub SQLite checkpoint: drive=%s elapsed_ms=%d frames=%d copied=%d busy=%d heartbeats=%d persisted=%d batched_acks=%d%s at_ms=%d", driveLetter(x.Drive+":"), x.ElapsedMS, x.Frames, x.Copied, x.Busy, x.Beats, x.Persisted, x.Batched, x.Pressure.detail(), x.At)
}

// Rewriting the same index pages every five seconds can saturate a shared
// disk with random writes. Combine small checkpoints, still draining large
// logs promptly. The 8192-page SQLite fallback and synchronous mode remain
// unchanged. A transaction is durable in the WAL before it is acknowledged.
func (x *sqliteCheckpoint) nextDelay() time.Duration {
	if x == nil || x.Busy != 0 || x.Copied < x.Frames || x.Frames >= 2048 {
		return 5 * time.Second
	}
	if x.Frames >= 512 {
		return 12 * time.Second
	}
	return 25 * time.Second
}

func (s *Server) RunCheckpoints(ctx context.Context) {
	if s.checkpointDB == nil {
		return
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			delay := 5 * time.Second
			if err := s.checkpoint(ctx); err == nil {
				delay = s.storage.last.Load().nextDelay()
			} else if ctx.Err() == nil {
				log.Printf("SQLite passive checkpoint: %v", err)
			}
			timer.Reset(delay)
		}
	}
}

func (s *Server) checkpoint(ctx context.Context) error {
	start := time.Now()
	d := &s.storage
	x := &sqliteCheckpoint{Drive: d.drive}
	if err := s.checkpointDB.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&x.Busy, &x.Frames, &x.Copied); err != nil {
		return err
	}
	x.At = time.Now().UnixMilli()
	x.ElapsedMS = time.Since(start).Milliseconds()
	x.Persisted = d.persisted.Load()
	x.Beats = d.beats.Load()
	x.Batched = d.batched.Load()
	if s.cluster != nil && s.cluster.options.Node == protocol.HomeHub {
		x.Pressure = sampleCheckpointPressure(d.last.Load())
	}
	d.last.Store(x)
	if x.ElapsedMS >= slowSQLiteWriteThreshold.Milliseconds() {
		log.Printf("slow SQLite checkpoint: elapsed_ms=%d frames=%d copied=%d busy=%d", x.ElapsedMS, x.Frames, x.Copied, x.Busy)
	}
	return nil
}
