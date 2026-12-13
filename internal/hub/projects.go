package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const projectCreationSchema = `
CREATE TABLE IF NOT EXISTS project_creations (
	id TEXT PRIMARY KEY,
	device_id TEXT NOT NULL REFERENCES devices(id),
	issuer_id TEXT NOT NULL,
	project_id TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	state TEXT NOT NULL DEFAULT 'pending',
	error TEXT NOT NULL DEFAULT '',
	expires_at INTEGER NOT NULL,
	retry_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS project_creation_delivery ON project_creations(device_id,state,retry_at);
CREATE TABLE IF NOT EXISTS project_creation_sources (
	id TEXT PRIMARY KEY REFERENCES project_creations(id) ON DELETE CASCADE,
	source_id TEXT NOT NULL
);
`

const projectCreationGrant = `EXISTS(SELECT 1 FROM json_each(d.projects) p
	WHERE json_extract(p.value,'$.id')='` + protocol.DefaultWorkspaceID + `'
	AND json_extract(p.value,'$.canCreateProjects')=1)`

const projectFolderGrant = `EXISTS(SELECT 1 FROM json_each(d.projects) p
	WHERE json_extract(p.value,'$.id')='` + protocol.DefaultWorkspaceID + `'
	AND json_extract(p.value,'$.canBrowseFolders')=1)`

func projectSourceGrant(source string) string {
	return `EXISTS(SELECT 1 FROM json_each(d.projects) p WHERE json_extract(p.value,'$.id')=` + source + `
		AND json_extract(p.value,'$.canUseAsSource')=1 AND COALESCE(json_extract(p.value,'$.observeOnly'),0)=0)`
}

func (s *Server) projectFolderSourceGrant(source string) string {
	grant := projectSourceGrant(source)
	if !s.computerFolders {
		return grant
	}
	return `(` + grant + ` OR EXISTS(SELECT 1 FROM json_each(d.projects) p,json_each(p.value,'$.folderRoots') f
		WHERE json_extract(p.value,'$.id')='` + protocol.DefaultWorkspaceID + `'
		AND json_extract(f.value,'$.id')=` + source + `))`
}

type projectCreationStatus struct {
	protocol.ProjectCreation
	DeviceID string `json:"deviceId"`
	State    string `json:"state"`
	Error    string `json:"error,omitempty"`
}

const projectCreationColumns = `c.id,c.device_id,c.project_id,c.name,c.state,c.error,c.expires_at,
	COALESCE((SELECT source_id FROM project_creation_sources WHERE id=c.id),''),
	COALESCE((SELECT json_extract(p.value,'$.location') FROM devices d,json_each(d.projects) p
		WHERE d.id=c.device_id AND json_extract(p.value,'$.id')=c.project_id),'')`

func readProjectCreation(row *sql.Row) (projectCreationStatus, error) {
	var result projectCreationStatus
	var sourceKey string
	err := row.Scan(&result.ID, &result.DeviceID, &result.Project.ID, &result.Project.Name, &result.State, &result.Error,
		&result.ExpiresAt, &sourceKey, &result.Project.Location)
	result.SetSourceKey(sourceKey)
	if result.State == "pending" && result.ExpiresAt <= time.Now().UnixMilli() {
		result.State = "expired"
	}
	return result, err
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	device := r.PathValue("device")
	var input struct {
		ID, Name        string
		SourceProjectID string `json:"sourceProjectId"`
		SourcePath      string `json:"sourcePath"`
	}
	if !readRequest(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !protocol.ValidDeviceID(device) || !protocol.ValidID(input.ID) || !protocol.ValidName(input.Name) {
		fail(w, http.StatusBadRequest, "请输入有效的项目名称（最多 100 字节）")
		return
	}
	if (input.SourceProjectID != "" || input.SourcePath != "") &&
		(!protocol.ValidProjectSourceID(input.SourceProjectID) || !protocol.ValidProjectFolderPath(input.SourcePath)) {
		fail(w, http.StatusBadRequest, "请选择执行电脑上可用的源文件夹")
		return
	}
	ctx := r.Context()
	issuer := currentApp(r).ID
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	tx, finish, err := s.beginSQLiteWrite(ctx, "project_create")
	if err != nil {
		internalError(w, err)
		return
	}
	defer finish()
	previous, err := readProjectCreation(tx.QueryRowContext(ctx, "SELECT "+projectCreationColumns+" FROM project_creations c WHERE c.id=? AND c.issuer_id=?", input.ID, issuer))
	if err == nil {
		if previous.DeviceID != device || previous.Project.Name != input.Name ||
			previous.SourceProjectID != input.SourceProjectID || previous.SourcePath != input.SourcePath {
			fail(w, http.StatusConflict, "创建请求已用于其他项目")
			return
		}
		write(w, http.StatusAccepted, previous)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return
	}
	var allowed bool
	err = tx.QueryRowContext(ctx, "SELECT "+projectCreationGrant+" FROM devices d WHERE d.id=? AND d.revoked=0", device).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "电脑不存在或已撤销")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if !allowed {
		fail(w, http.StatusConflict, "这台电脑需要更新 Worker 才能创建项目")
		return
	}
	s.mu.Lock()
	online := s.online[device] != nil
	s.mu.Unlock()
	if !online {
		fail(w, http.StatusConflict, "请等电脑上线后再创建项目")
		return
	}
	if input.SourceProjectID != "" {
		var canBrowse bool
		if err := tx.QueryRowContext(ctx, "SELECT "+s.projectFolderSourceGrant("?1")+","+projectFolderGrant+" FROM devices d WHERE d.id=?2",
			input.SourceProjectID, device).Scan(&allowed, &canBrowse); err != nil {
			internalError(w, err)
			return
		}
		if !allowed {
			fail(w, http.StatusConflict, "执行电脑上的源文件夹已不可用，请重新选择")
			return
		}
		if input.SourcePath != "" && !canBrowse {
			fail(w, http.StatusConflict, "更新这台电脑的 Worker 后可以添加子文件夹")
			return
		}
	}

	now := time.Now()
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_creations
		WHERE device_id=? AND state='pending' AND expires_at>?)`, device, now.UnixMilli()).Scan(&pending); err != nil {
		internalError(w, err)
		return
	}
	if pending {
		fail(w, http.StatusConflict, "这台电脑还有项目正在创建")
		return
	}
	project := protocol.Project{ID: "hub-" + protocol.Token(), Name: input.Name}
	expires := now.Add(time.Minute).UnixMilli()
	request := protocol.ProjectCreation{ID: input.ID, Project: project, SourceProjectID: input.SourceProjectID,
		SourcePath: input.SourcePath, ExpiresAt: expires}
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO project_creations(id,device_id,issuer_id,project_id,name,expires_at) VALUES(?,?,?,?,?,?)`,
		input.ID, device, issuer, project.ID, project.Name, expires)
	if err != nil {
		internalError(w, err)
		return
	}
	count, err := res.RowsAffected()
	if err != nil {
		internalError(w, err)
		return
	}
	if count != 1 {
		fail(w, http.StatusConflict, "创建请求 ID 已使用")
		return
	}
	if sourceKey := request.SourceKey(); sourceKey != "" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO project_creation_sources(id,source_id) VALUES(?,?)", input.ID, sourceKey); err != nil {
			internalError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusAccepted, projectCreationStatus{ProjectCreation: request, DeviceID: device, State: "pending"})
}

func (s *Server) projectCreation(w http.ResponseWriter, r *http.Request) {
	result, err := readProjectCreation(s.db.QueryRowContext(r.Context(), "SELECT "+projectCreationColumns+
		" FROM project_creations c WHERE c.id=? AND c.device_id=? AND c.issuer_id=?", r.PathValue("id"), r.PathValue("device"), currentApp(r).ID))
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "找不到这条项目创建请求")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, result)
}

func (s *Server) takeProjectCreation(ctx context.Context, tx *sql.Tx, device string) (*protocol.ProjectCreation, error) {
	now := time.Now()
	var request protocol.ProjectCreation
	var sourceKey string
	err := tx.QueryRowContext(ctx, `SELECT p.id,p.project_id,p.name,p.expires_at,COALESCE(source.source_id,'')
		FROM project_creations p JOIN devices d ON d.id=p.device_id JOIN app_sessions issuer ON issuer.id=p.issuer_id
		LEFT JOIN project_creation_sources source ON source.id=p.id
		WHERE d.id=? AND d.revoked=0 AND p.state='pending' AND p.expires_at>? AND p.retry_at<=?
		AND (issuer.expires_at=0 OR issuer.expires_at>?) AND `+projectCreationGrant+`
		AND (source.source_id IS NULL OR (`+s.projectFolderSourceGrant(`SUBSTR(source.source_id,1,INSTR(source.source_id||'/','/')-1)`)+`
			AND (INSTR(source.source_id,'/')=0 OR `+projectFolderGrant+`)))
		ORDER BY p.expires_at LIMIT 1`, device, now.UnixMilli(), now.UnixMilli(), now.UnixMilli()).
		Scan(&request.ID, &request.Project.ID, &request.Project.Name, &request.ExpiresAt, &sourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	request.SetSourceKey(sourceKey)
	_, err = tx.ExecContext(ctx, "UPDATE project_creations SET retry_at=? WHERE id=?", now.Add(3*time.Second).UnixMilli(), request.ID)
	return &request, err
}

func acceptProjectCreation(ctx context.Context, tx *sql.Tx, device string, e protocol.Event) error {
	state := "failed"
	message := e.Text
	if e.Success {
		var advertised bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM project_creations c JOIN devices d ON d.id=c.device_id,json_each(d.projects) p
			WHERE c.id=? AND c.device_id=? AND c.project_id=? AND d.revoked=0
			AND json_extract(p.value,'$.id')=c.project_id AND json_extract(p.value,'$.name')=c.name
			AND COALESCE(json_extract(p.value,'$.observeOnly'),0)=0)`, e.ControlID, device, e.ProjectID).Scan(&advertised); err != nil {
			return err
		}
		if advertised {
			state, message = "ready", ""
		} else {
			message = "电脑未能发布该项目，请检查 Worker"
		}
	}
	if message == "" && state == "failed" {
		message = "电脑未能创建项目"
	}
	_, err := tx.ExecContext(ctx, `UPDATE project_creations SET state=?,error=?
		WHERE id=? AND device_id=? AND project_id=? AND state='pending'`, state, message, e.ControlID, device, e.ProjectID)
	return err
}
