package hub

import (
	"agenttether/internal/protocol"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"
)

type skillReport struct {
	protocol.SkillStatus
	Seen    int64
	Command protocol.SkillCommand
	Expires int64
}

func (s *Server) skillControl(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.skillWorker(w, r)
	if !ok {
		return
	}
	data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	var status protocol.SkillStatus
	if e != nil || protocol.SkillDigest(data) != digest || json.Unmarshal(data, &status) != nil {
		fail(w, 400, "invalid status")
		return
	}
	s.mu.Lock()
	if s.skillReports == nil {
		s.skillReports = map[string]skillReport{}
	}
	v := s.skillReports[device]
	v.SkillStatus = status
	v.Seen = time.Now().UnixMilli()
	if status.Ack == v.Command.ID || v.Seen > v.Expires {
		v.Command = protocol.SkillCommand{}
	}
	s.skillReports[device] = v
	s.mu.Unlock()
	write(w, 200, v.Command)
}

type versionInfo struct {
	Revision, Time int64
	Device         string
}

func (s *Server) skillPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	db := s.reader()
	rows, e := db.QueryContext(ctx, "SELECT revision,created_at,device FROM skill_sync_revisions WHERE space=? ORDER BY revision DESC", protocol.SharedSkillCatalog)
	if e != nil {
		internalError(w, e)
		return
	}
	defer rows.Close()
	versions := []versionInfo{}
	for rows.Next() {
		var v versionInfo
		if e = rows.Scan(&v.Revision, &v.Time, &v.Device); e != nil {
			internalError(w, e)
			return
		}
		versions = append(versions, v)
	}
	if e = rows.Err(); e != nil {
		internalError(w, e)
		return
	}
	rev, _ := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if rev == 0 && len(versions) > 0 {
		rev = versions[0].Revision
	}
	files := map[string]protocol.SkillFile{}
	if rev != 0 {
		var raw string
		if e = db.QueryRowContext(ctx, "SELECT files FROM skill_sync_revisions WHERE space=? AND revision=?", protocol.SharedSkillCatalog, rev).Scan(&raw); e != nil {
			fail(w, 404, "版本不存在")
			return
		}
		if e = json.Unmarshal([]byte(raw), &files); e != nil {
			internalError(w, e)
			return
		}
	}
	if path := r.URL.Query().Get("file"); path != "" {
		f, ok := files[path]
		if !ok {
			fail(w, 404, "文件不存在")
			return
		}
		var data []byte
		if e = db.QueryRowContext(ctx, "SELECT content FROM skill_sync_contents WHERE space=? AND digest=?", protocol.SharedSkillCatalog, f.Digest).Scan(&data); e != nil {
			internalError(w, e)
			return
		}
		if !utf8.Valid(data) {
			fail(w, 422, "二进制文件无法预览")
			return
		}
		write(w, 200, string(data))
		return
	}
	reports := map[string]skillReport{}
	now := time.Now().UnixMilli()
	s.mu.Lock()
	for k, v := range s.skillReports {
		if now > v.Expires {
			v.Command = protocol.SkillCommand{}
		}
		reports[k] = v
	}
	s.mu.Unlock()
	write(w, 200, map[string]any{"files": files, "versions": versions, "reports": reports, "now": now, "primary": s.cluster == nil || s.cluster.options.Node != protocol.OfficeHub})
}
func (s *Server) manageSkills(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Device, Action, Folder, Previous string
		Revision, Base                   int64
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req) != nil {
		fail(w, 400, "invalid request")
		return
	}
	switch req.Action {
	case "pause", "resume", "sync", "setup", "relocate":
		if (req.Action == "relocate" || req.Action == "setup") && !protocol.ValidSkillFolder(req.Folder) {
			fail(w, 400, "请填写有效的新文件夹名称")
			return
		}
		s.mu.Lock()
		v, ok := s.skillReports[req.Device]
		now := time.Now().UnixMilli()
		if !ok || now-v.Seen > 30000 || v.Command.ID != "" && v.Expires > now {
			s.mu.Unlock()
			fail(w, 409, "电脑未连接此 Hub 或正在执行操作")
			return
		}
		if req.Action == "relocate" && (v.BaseDir == "" || v.Directory == "" || req.Previous != v.Directory) || req.Action == "setup" && v.Directory != "" {
			s.mu.Unlock()
			fail(w, 409, "请检查 Worker 版本并刷新当前目录")
			return
		}
		var id [16]byte
		rand.Read(id[:])
		v.Command = protocol.SkillCommand{ID: hex.EncodeToString(id[:]), Action: req.Action, Folder: req.Folder, Previous: req.Previous}
		v.Expires = now + 30000
		s.skillReports[req.Device] = v
		s.mu.Unlock()
		write(w, 200, v.Command)
	case "restore":
		if s.cluster != nil && s.cluster.options.Node == protocol.OfficeHub {
			fail(w, 409, "请在主 Hub 恢复版本")
			return
		}
		ctx := r.Context()
		tx, finish, e := s.beginSQLiteWrite(ctx, "skill_restore")
		if e != nil {
			internalError(w, e)
			return
		}
		defer finish()
		m, e := readSkillManifest(ctx, tx)
		if e != nil {
			internalError(w, e)
			return
		}
		if m.Revision != req.Base || req.Revision >= m.Revision {
			fail(w, 409, "版本已变化，请刷新")
			return
		}
		var raw string
		if e = tx.QueryRowContext(ctx, "SELECT files FROM skill_sync_revisions WHERE space=? AND revision=?", m.Space, req.Revision).Scan(&raw); e != nil {
			fail(w, 404, "版本不存在")
			return
		}
		m.Files = nil
		if json.Unmarshal([]byte(raw), &m.Files) != nil || protocol.ValidateSkillFiles(m.Files) != nil {
			fail(w, 422, "版本不可用")
			return
		}
		m.Revision++
		if e = saveSkillManifest(ctx, tx, m, "restore"); e == nil {
			e = tx.Commit()
		}
		if e != nil {
			internalError(w, e)
			return
		}
		w.WriteHeader(204)
	default:
		fail(w, 400, "invalid action")
	}
}

// Exchange recent observations and short-lived requests on the existing
// authenticated heartbeat. Do not refresh timestamps when relaying them.
func (s *Server) mergeSkillReports(peer map[string]skillReport) {
	if len(peer) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.skillReports == nil {
		s.skillReports = map[string]skillReport{}
	}
	now := time.Now().UnixMilli()
	for id, in := range peer {
		local := s.skillReports[id]
		if in.Seen > local.Seen {
			local.SkillStatus = in.SkillStatus
			local.Seen = in.Seen
		}
		if in.Expires > local.Expires && in.Expires > now {
			local.Command = in.Command
			local.Expires = in.Expires
		}
		if local.Ack == local.Command.ID || local.Expires <= now {
			local.Command = protocol.SkillCommand{}
		}
		s.skillReports[id] = local
	}
}
