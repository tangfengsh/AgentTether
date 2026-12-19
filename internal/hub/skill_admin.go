package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

const skillAdminRelay = "/v1/hub-pair/skill-center"

type skillRequest struct {
	ReviewID                          string
	Choices                           []protocol.SkillChoice
	Agents                            []string
	Device, Action, Folder, Previous  string
	Name, Agent, Path, Text, Checksum string
	Revision, Base                    int64
	Archive                           []byte
	Assignments                       map[string][]protocol.SkillTarget
}

// The app authenticates on its own Hub. The standby uses the same private
// pair ingress as replication. Never forward the operator's cookie or token.
func (s *Server) relaySkillAdmin(w http.ResponseWriter, r *http.Request) {
	c := s.cluster
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw, err := protocol.Decode(token)
	digest := sha256.Sum256(raw)
	if c == nil || c.options.Node != protocol.HomeHub || !ok || err != nil || len(raw) != 32 || subtle.ConstantTimeCompare(digest[:], c.secret[:]) != 1 || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	s.manageSkills(w, r)
}

func (c *hubCluster) forwardSkillAdmin(w http.ResponseWriter, r *http.Request, data []byte) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, c.options.HomeWorker+skillAdminRelay, bytes.NewReader(data))
	if err != nil {
		internalError(w, err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.options.Key)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		fail(w, 503, "无法确认主 Hub 的处理结果，请刷新核对后再操作")
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 64<<10))
}

func (s *Server) publishSkill(w http.ResponseWriter, r *http.Request, req skillRequest) {
	ctx := r.Context()
	if !s.centerReady(w) || !s.prepareSharedSkillCatalog(w, ctx) {
		return
	}
	var archive map[string]protocol.SkillChange
	var err error
	if req.Action == "archive" {
		archive, err = unpackSkill(req.Name, req.Archive)
		if err != nil {
			fail(w, 422, err.Error())
			return
		}
	}
	tx, finish, err := s.beginSQLiteWrite(ctx, "skill_center")
	if err != nil {
		internalError(w, err)
		return
	}
	defer finish()
	m, err := readSkillManifest(ctx, tx)
	if err != nil {
		internalError(w, err)
		return
	}
	if req.Base != m.Revision {
		fail(w, 409, "技能库已更新，请刷新并核对后重试")
		return
	}
	p, err := currentSkillPolicy(ctx, tx, m)
	if err != nil {
		internalError(w, err)
		return
	}
	before := skillGroups(m.Files)
	source := "hub"
	if req.Action != "assign" && !protocol.ValidSkillName(req.Name) {
		fail(w, 400, "请指定一个有效的 Skill 目录名")
		return
	}
	switch req.Action {
	case "assign":
		if len(req.Assignments) == 0 {
			fail(w, 400, "请选择 Skill")
			return
		}
		for name, targets := range req.Assignments {
			if before[name] == nil {
				fail(w, 404, "Skill 不存在")
				return
			}
			if err := validateTargets(ctx, tx, p, name, targets); err != nil {
				fail(w, 422, err.Error())
				return
			}
			if len(targets) == 0 {
				delete(p.Targets, name)
			} else {
				p.Targets[name] = targets
			}
		}
		source = "assignment"
	case "delete":
		if before[req.Name] == nil {
			fail(w, 404, "Skill 不存在")
			return
		}
		for path := range before[req.Name] {
			delete(m.Files, path)
		}
		delete(p.Targets, req.Name)
		source = "retire"
	case "restore":
		if !slices.Contains(p.History[req.Name], req.Revision) {
			fail(w, 404, "该 Skill 版本不存在")
			return
		}
		old, err := skillFilesAt(ctx, tx, req.Revision)
		if err != nil {
			internalError(w, err)
			return
		}
		for path := range before[req.Name] {
			delete(m.Files, path)
		}
		maps.Copy(m.Files, protocol.SkillFiles(old, req.Name))
		source = "restore"
	case "create", "edit", "archive":
		if req.Action == "create" && before[req.Name] != nil {
			fail(w, 409, "Skill 已存在")
			return
		}
		if req.Action == "edit" && before[req.Name] == nil {
			fail(w, 404, "Skill 不存在")
			return
		}
		if req.Action == "archive" {
			for path := range before[req.Name] {
				delete(m.Files, path)
			}
		} else {
			if req.Action == "create" || req.Path == "" {
				req.Path = req.Name + "/SKILL.md"
			}
			if !protocol.ValidSkillPath(req.Path) || protocol.SkillName(req.Path) != req.Name || protocol.PrivateSkillPath(req.Path) || len(req.Text) > protocol.MaxSkillFileBytes || !utf8.ValidString(req.Text) {
				fail(w, 422, "文件路径或大小无效")
				return
			}
			if req.Path == req.Name+"/SKILL.md" && strings.TrimSpace(req.Text) == "" {
				fail(w, 422, "SKILL.md 不能为空")
				return
			}
			archive = map[string]protocol.SkillChange{req.Path: skillChange(req.Path, []byte(req.Text), m.Files[req.Path].Executable)}
		}
		for path, change := range archive {
			m.Files[path] = change.File
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO skill_sync_contents(space,digest,content) VALUES(?,?,COALESCE(?,X''))", m.Space, change.File.Digest, change.Data); err != nil {
				internalError(w, err)
				return
			}
		}
	default:
		fail(w, 400, "无效的技能操作")
		return
	}
	if err := protocol.ValidateSkillFiles(m.Files); err != nil {
		fail(w, 422, err.Error())
		return
	}
	if req.Action != "assign" && maps.Equal(before[req.Name], protocol.SkillFiles(m.Files, req.Name)) {
		fail(w, 409, "内容与当前版本相同")
		return
	}
	p.record(m.Revision+1, before, skillGroups(m.Files))
	if err := commitSkillRevision(ctx, tx, &m, p, source); err != nil {
		internalError(w, err)
		return
	}
	write(w, 200, map[string]int64{"revision": m.Revision})
}

func validateTargets(ctx context.Context, tx *sql.Tx, p *skillPolicy, name string, targets []protocol.SkillTarget) error {
	seen := map[[2]string]bool{}
	for _, t := range targets {
		key := [2]string{t.Device, t.Agent}
		if seen[key] || !protocol.ValidDispatchAgent(t.Agent) || !slices.Contains(p.Enrolled[t.Device], t.Agent) {
			return errors.New("请选择已启用管理的电脑和支持的 Agent，不能重复分配")
		}
		seen[key] = true
		var active bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE id=? AND revoked=0)", t.Device).Scan(&active); err != nil || !active {
			return errors.New("电脑已移除")
		}
		switch t.Mode {
		case protocol.SkillSync, protocol.SkillReceive:
			if t.Pin != 0 {
				return errors.New("非固定模式不能指定版本")
			}
		case protocol.SkillPinned:
			if !slices.Contains(p.History[name], t.Pin) {
				return errors.New("该 Skill 没有指定的版本")
			}
		default:
			return errors.New("请选择同步模式")
		}
	}
	return nil
}

func skillChange(path string, data []byte, exe bool) protocol.SkillChange {
	return protocol.SkillChange{Path: path, File: protocol.SkillFile{Digest: protocol.SkillDigest(data), Size: len(data), Executable: exe}, Data: data}
}

// Archives may contain one enclosing folder. Read bounded regular files
// directly, never extract a user-supplied path on the Hub.
func unpackSkill(name string, raw []byte) (map[string]protocol.SkillChange, error) {
	invalid := errors.New("ZIP 必须为单个 Skill，包含 SKILL.md，不能含链接、凭证或越界路径")
	if !protocol.ValidSkillName(name) || len(raw) > protocol.MaxSkillBytes {
		return nil, invalid
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) > 2*protocol.MaxSkillFiles {
		return nil, invalid
	}
	prefix := ""
	for _, f := range z.File {
		if f.Name == "SKILL.md" {
			prefix = ""
			break
		}
		if strings.Count(f.Name, "/") == 1 && strings.HasSuffix(f.Name, "/SKILL.md") {
			prefix = strings.TrimSuffix(f.Name, "SKILL.md")
		}
	}
	files := map[string]protocol.SkillChange{}
	total := 0
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if strings.HasPrefix(f.Name, "__MACOSX/") || strings.HasSuffix(f.Name, ".DS_Store") {
			continue
		}
		if !f.Mode().IsRegular() || !strings.HasPrefix(f.Name, prefix) || !protocol.ValidSkillPath(f.Name) || protocol.PrivateSkillPath(f.Name) || f.UncompressedSize64 > protocol.MaxSkillFileBytes {
			return nil, invalid
		}
		path := name + "/" + strings.TrimPrefix(f.Name, prefix)
		if !protocol.ValidSkillPath(path) || files[path].Path != "" {
			return nil, invalid
		}
		reader, err := f.Open()
		if err != nil {
			return nil, invalid
		}
		data, err := io.ReadAll(io.LimitReader(reader, protocol.MaxSkillFileBytes+1))
		reader.Close()
		total += len(data)
		if err != nil || len(data) > protocol.MaxSkillFileBytes || total > protocol.MaxSkillBytes {
			return nil, invalid
		}
		files[path] = skillChange(path, data, f.Mode()&0111 != 0)
	}
	if b := files[name+"/SKILL.md"].Data; len(bytes.TrimSpace(b)) == 0 || !utf8.Valid(b) {
		return nil, invalid
	}
	return files, nil
}

func (s *Server) allowLocalSkillImport(device string, upload protocol.SkillUpload) bool {
	s.mu.Lock()
	v := s.skillReports[device]
	s.mu.Unlock()
	c := v.Command
	if c.Action != "import" || c.ID != upload.ImportID || upload.Revision != c.Base || !validSkillImport(v, c) {
		return false
	}
	files := map[string]protocol.SkillFile{}
	for _, change := range upload.Changes {
		if protocol.SkillName(change.Path) != c.Name || change.File.Digest == "" || protocol.PrivateSkillPath(change.Path) {
			return false
		}
		files[change.Path] = change.File
	}
	return files[c.Name+"/SKILL.md"].Digest != "" && protocol.SkillChecksum(files) == c.Checksum
}

func decodeSkillAction(data []byte) (skillRequest, error) {
	var req skillRequest
	err := json.Unmarshal(data, &req)
	return req, err
}
