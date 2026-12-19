package hub

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agenttether/internal/protocol"
)

// Both Hubs submit reviews to the primary. Like other Worker commands, they
// travel over authenticated heartbeats. No filesystem paths enter the policy.
func (s *Server) queueSkillReview(w http.ResponseWriter, r *http.Request, req skillRequest) {
	if !s.centerReady(w) {
		return
	}
	var m protocol.SkillManifest
	if req.Action != "dismiss" {
		ctx := r.Context()
		tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			internalError(w, err)
			return
		}
		m, err = readSkillManifest(ctx, tx)
		tx.Rollback()
		if err != nil {
			internalError(w, err)
			return
		}
		if m.Revision != req.Base {
			fail(w, 409, "技能库已更新，请重新对比")
			return
		}
	}
	cmd := protocol.SkillCommand{ID: protocol.Token(), Action: req.Action, Base: req.Base, Previous: req.Previous, Folder: strings.TrimSpace(req.Path), ReviewID: req.ReviewID}
	s.mu.Lock()
	v := s.skillReports[req.Device]
	s.mu.Unlock()
	now := time.Now().UnixMilli()
	if !v.Center || !v.DirectorySetup || now-v.Seen > 30000 || v.Command.ID != "" && v.Expires > now || v.Directory != req.Previous {
		fail(w, 409, "Worker 未就绪或当前目录已变化，请刷新后重试")
		return
	}
	switch req.Action {
	case "compare":
		if cmd.Folder == "" || len(cmd.Folder) > 2048 || strings.ContainsAny(cmd.Folder, "\x00\r\n") {
			fail(w, 400, "请填写目标 Worker 上的绝对目录")
			return
		}
	case "dismiss":
		if v.Review == nil || req.ReviewID != v.Review.ID {
			fail(w, 409, "对比结果已更新")
			return
		}
	case "confirm":
		cmd.Choices, cmd.Agents = req.Choices, req.Agents
		if _, err := validateSkillReview(v, cmd, skillGroups(m.Files)); err != nil {
			fail(w, 409, err.Error())
			return
		}
	}
	// Do not replace a different command or a newer comparison that arrived
	// while the file list was being validated.
	s.mu.Lock()
	current := s.skillReports[req.Device]
	if current.Command.ID != v.Command.ID || current.Ack != v.Ack || current.Directory != v.Directory || current.Paused != v.Paused {
		s.mu.Unlock()
		fail(w, 409, "此 Worker 的状态已变化，请刷新后重试")
		return
	}
	current.Command = cmd
	current.Expires = now + 60000
	s.skillReports[req.Device] = current
	s.mu.Unlock()
	write(w, 200, cmd)
}

func validateSkillReview(v skillReport, cmd protocol.SkillCommand, groups map[string]map[string]protocol.SkillFile) (map[string]string, error) {
	rev := v.Review
	if !v.DirectorySetup || !v.Center || v.Paused || rev == nil || rev.Expires <= time.Now().UnixMilli() ||
		rev.ID == "" || rev.ID != cmd.ReviewID || rev.Directory == "" || rev.Directory != cmd.Folder ||
		v.Directory != rev.Previous || cmd.Previous != rev.Previous || cmd.Base != rev.Base {
		return nil, errors.New("目录对比已过期或同步已暂停，请重新对比")
	}
	if !validSkillAgents(v.Agents) || len(cmd.Agents) == 0 || len(cmd.Agents) > len(v.Agents) || len(cmd.Choices) > protocol.MaxSkillFiles {
		return nil, errors.New("请检查 Agent 与 Skill 数量")
	}
	for i, a := range cmd.Agents {
		if !slices.Contains(v.Agents, a) || slices.Contains(cmd.Agents[:i], a) {
			return nil, errors.New("请选择此 Worker 支持的 Agent")
		}
	}
	items := map[string]protocol.SkillReviewItem{}
	for _, item := range rev.Items {
		if items[item.Name].Name != "" || !protocol.ValidSkillName(item.Name) {
			return nil, errors.New("本机 Skill 列表无效")
		}
		items[item.Name] = item
	}
	seen := map[string]bool{}
	uploads := map[string]string{}
	for _, choice := range cmd.Choices {
		name := choice.Name
		item, local := items[name]
		hub := groups[name]
		if !protocol.ValidSkillName(name) || seen[name] || item.Error != "" || local && (item.Files < 1 || !protocol.ValidDeviceID(item.Checksum)) {
			return nil, errors.New("有重复或无法安全读取的 Skill，请重新对比")
		}
		seen[name] = true
		same := local && hub != nil && item.Checksum == protocol.SkillChecksum(hub)
		switch {
		case choice.Action == "upload" && local && hub == nil,
			choice.Action == "replace" && local && hub != nil && !same:
			uploads[name] = item.Checksum
		case choice.Action == "download" && hub != nil && !same, choice.Action == "reuse" && same:
		default:
			return nil, errors.New("选择与对比结果不符，请重新核对")
		}
	}
	return uploads, nil
}

// Validate the entire selected set again under the writer transaction. A
// failed file, unexpected upload or stale choice must not enroll the Worker,
// change other assignments or publish a partial library.
func (s *Server) applySkillReview(device string, upload protocol.SkillUpload, m *protocol.SkillManifest, p *skillPolicy, before map[string]map[string]protocol.SkillFile) error {
	s.mu.Lock()
	v := s.skillReports[device]
	s.mu.Unlock()
	cmd := v.Command
	if cmd.Action != "confirm" || cmd.ID != upload.ConfirmID || v.Expires <= time.Now().UnixMilli() || cmd.Base != upload.Revision {
		return errors.New("目录确认请求已过期，请重新对比")
	}
	expected, err := validateSkillReview(v, cmd, before)
	if err != nil {
		return err
	}
	groups := map[string]map[string]protocol.SkillFile{}
	for _, change := range upload.Changes {
		name := protocol.SkillName(change.Path)
		if expected[name] == "" || change.File.Digest == "" || protocol.PrivateSkillPath(change.Path) {
			return errors.New("上传范围与已确认的 Skill 不一致")
		}
		if change.Path == name+"/SKILL.md" && (len(bytes.TrimSpace(change.Data)) == 0 || !utf8.Valid(change.Data)) {
			return errors.New("SKILL.md 为空或编码无效")
		}
		if groups[name] == nil {
			groups[name] = map[string]protocol.SkillFile{}
		}
		groups[name][change.Path] = change.File
	}
	for name, sum := range expected {
		if groups[name][name+"/SKILL.md"].Digest == "" || protocol.SkillChecksum(groups[name]) != sum {
			return errors.New("本机文件已变更，请重新对比")
		}
	}
	for name := range expected {
		for path := range before[name] {
			delete(m.Files, path)
		}
	}
	if p.Confirmed == nil {
		p.Confirmed = map[string]string{}
	}
	p.Confirmed[device] = cmd.ID
	delete(p.Eligible, device)
	p.Enrolled[device] = v.Agents
	// Confirming a directory is additive. Existing modes, pins and other
	// devices' assignments are untouched, including during relocation.
	for _, choice := range cmd.Choices {
		for _, a := range cmd.Agents {
			list := p.Targets[choice.Name]
			if !slices.ContainsFunc(list, func(t protocol.SkillTarget) bool { return t.Device == device && t.Agent == a }) {
				p.Targets[choice.Name] = append(list, protocol.SkillTarget{Device: device, Agent: a, Mode: protocol.SkillSync})
			}
		}
	}
	return nil
}
