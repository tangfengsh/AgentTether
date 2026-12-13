package hub

import (
	"database/sql"
	"net/http"

	"agenttether/internal/protocol"
)

func (s *Server) workerUpdateOverview(w http.ResponseWriter, r *http.Request) {
	type deviceStatus struct {
		Capable   bool                      `json:"capable"`
		CheckedAt int64                     `json:"checkedAt,omitempty"`
		Available string                    `json:"availableVersion,omitempty"`
		Job       *protocol.WorkerUpdateJob `json:"job,omitempty"`
	}
	ctx := r.Context()
	mode, err := updateDefault(ctx, s.db)
	if err != nil {
		internalError(w, err)
		return
	}
	devices, err := s.devices(ctx)
	if err != nil {
		internalError(w, err)
		return
	}
	statuses := make(map[string]deviceStatus)
	for _, device := range devices {
		if device.Revoked {
			continue
		}
		d, err := readUpdateDevice(ctx, s.db, device.ID)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			internalError(w, err)
			return
		}
		latest := s.workerReleases.latest(d.Platform, d.Arch)
		item := deviceStatus{Capable: d.Capable, CheckedAt: d.CheckedAt}
		if latest != nil && protocol.WorkerVersionNewer(latest.Version, d.Version) {
			item.Available = latest.Version
		}
		item.Job, err = readUpdateJob(s.db.QueryRowContext(ctx, "SELECT "+updateJobFields+" FROM worker_updates WHERE device_id=? ORDER BY rowid DESC LIMIT 1", device.ID))
		if err != nil {
			internalError(w, err)
			return
		}
		statuses[device.ID] = item
	}
	write(w, http.StatusOK, struct {
		DefaultMode string                  `json:"defaultMode"`
		Configured  bool                    `json:"configured"`
		Devices     map[string]deviceStatus `json:"devices"`
	}{mode, s.workerReleases.root != nil, statuses})
}

func (s *Server) setWorkerUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var input struct{ Mode string }
	if !readRequest(w, r, &input) {
		return
	}
	if input.Mode != "auto" && input.Mode != "manual" {
		fail(w, http.StatusBadRequest, "无效的更新策略")
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO worker_update_policies(device_id,mode) VALUES('',?)
		ON CONFLICT(device_id) DO UPDATE SET mode=excluded.mode`, input.Mode)
	if err == nil && input.Mode == "manual" {
		_, err = tx.ExecContext(ctx, `UPDATE worker_updates SET state='canceled',detail='已切换到手动更新'
			WHERE automatic=1 AND state IN ('queued','downloading','waiting')`)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) requestWorkerUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device")
	var input struct{ Version string }
	if !readRequest(w, r, &input) {
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	d, err := readUpdateDevice(ctx, tx, id)
	if err != nil {
		updateError(w, err)
		return
	}
	release := s.workerReleases.latest(d.Platform, d.Arch)
	if !d.Capable || release == nil || release.Version != input.Version || !protocol.WorkerVersionNewer(release.Version, d.Version) {
		fail(w, http.StatusConflict, "当前没有可安装的更新")
		return
	}
	job, err := activeUpdate(ctx, tx, id)
	if err == nil && job == nil {
		job, err = queueWorkerUpdate(ctx, tx, id, release, false)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusAccepted, job)
}
