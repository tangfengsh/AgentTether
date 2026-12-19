package hub

import (
	"agenttether/internal/protocol"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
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
	data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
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
	db, e := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		internalError(w, e)
		return
	}
	defer db.Rollback()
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
	latest := int64(0)
	if len(versions) > 0 {
		latest = versions[0].Revision
	}
	p, e := skillPolicyAt(ctx, db, latest)
	if e == nil && p == nil {
		p, e = migrateSkillPolicy(ctx, db, protocol.SkillManifest{Revision: latest})
	}
	if e != nil {
		internalError(w, e)
		return
	}
	if e = db.Commit(); e != nil {
		internalError(w, e)
		return
	}
	devices, e := s.devices(ctx)
	if e != nil {
		internalError(w, e)
		return
	}
	devices = slices.DeleteFunc(devices, func(d protocol.Device) bool { return d.Revoked })
	for i := range devices {
		d := &devices[i]
		d.Projects = nil
		d.PeerOnline = s.workerOnlineOnPeer(d.ID)
		s.mu.Lock()
		d.Online = s.online[d.ID] != nil
		s.mu.Unlock()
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
	checksums := map[string]string{}
	for name, group := range skillGroups(files) {
		checksums[name] = protocol.SkillChecksum(group)
	}
	write(w, 200, map[string]any{"devices": devices, "history": p.History, "enrolled": p.Enrolled, "targets": p.Targets, "files": files, "checksums": checksums, "versions": versions, "reports": reports, "now": now, "primary": s.cluster == nil || s.cluster.options.Node != protocol.OfficeHub})
}
func (s *Server) manageSkills(w http.ResponseWriter, r *http.Request) {
	if !s.takeAttachmentSlot(w) {
		return
	}
	defer func() { <-s.attachmentSlots }()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxSkillBody))
	if err != nil {
		fail(w, 413, "Skill 文件过大")
		return
	}
	req, err := decodeSkillAction(data)
	if err != nil {
		fail(w, 400, "invalid request")
		return
	}
	if c := s.cluster; c != nil && c.options.Node == protocol.OfficeHub && req.Action != "setup" && req.Action != "pause" && req.Action != "resume" && req.Action != "relocate" && req.Action != "sync" {
		c.forwardSkillAdmin(w, r, data)
		return
	}
	switch req.Action {
	case "compare", "confirm", "dismiss":
		s.queueSkillReview(w, r, req)
	case "pause", "resume", "sync", "setup", "relocate", "import":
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
		if !v.Center || v.DirectorySetup && (req.Action == "setup" || req.Action == "relocate") ||
			req.Action == "setup" && v.Directory != "" || req.Action != "setup" && v.Directory == "" ||
			req.Action == "relocate" && (v.BaseDir == "" || req.Previous != v.Directory) {
			s.mu.Unlock()
			fail(w, 409, "请检查 Worker 版本并刷新当前目录")
			return
		}
		var id [16]byte
		rand.Read(id[:])
		v.Command = protocol.SkillCommand{ID: hex.EncodeToString(id[:]), Action: req.Action, Folder: req.Folder, Previous: req.Previous, Name: req.Name, Agent: req.Agent, Checksum: req.Checksum, Base: req.Base}
		v.Expires = now + 30000
		if req.Action == "import" && !validSkillImport(v, v.Command) {
			s.mu.Unlock()
			fail(w, 409, "本机 Skill 或版本已变化，请刷新")
			return
		}
		s.skillReports[req.Device] = v
		s.mu.Unlock()
		write(w, 200, v.Command)
	default:
		s.publishSkill(w, r, req)
	}
}

func validSkillImport(v skillReport, c protocol.SkillCommand) bool {
	return v.Center && v.Directory != "" && !v.Paused && v.Expires > time.Now().UnixMilli() && protocol.ValidSkillName(c.Name) && c.Checksum != "" && slices.ContainsFunc(v.Local, func(l protocol.LocalSkill) bool {
		return l.Name == c.Name && l.Agent == c.Agent && l.Error == "" && l.Checksum == c.Checksum
	})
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
