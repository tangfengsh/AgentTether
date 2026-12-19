package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"agenttether/internal/protocol"
)

// Policy is immutable and indexed by the same cursor as the file manifest.
// Replication writes contents, then policy, then the manifest. The last row
// makes both the policy and the referenced content visible together.
type skillPolicy struct {
	// Idempotent receipt for a Worker recovering a lost confirmation response.
	Confirmed map[string]string                 `json:"confirmed,omitempty"`
	Retired   map[string]int64                  `json:"retired,omitempty"`
	Legacy    int64                             `json:"legacy"`
	Eligible  map[string]bool                   `json:"eligible,omitempty"`
	Enrolled  map[string][]string               `json:"enrolled"`
	Targets   map[string][]protocol.SkillTarget `json:"targets"`
	// Revisions in ascending order, independent of reassignments and other Skills.
	History map[string][]int64 `json:"history"`
}

func skillPolicyAt(ctx context.Context, tx *sql.Tx, rev int64) (*skillPolicy, error) {
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT policy FROM skill_center_revisions WHERE revision=?", rev).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		var missing bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM skill_center_revisions WHERE revision<?)", rev).Scan(&missing); err != nil {
			return nil, err
		}
		if missing {
			return nil, errors.New("missing Skill policy for current revision")
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p skillPolicy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	if p.Targets == nil || p.Enrolled == nil || p.History == nil {
		return nil, errors.New("invalid Skill policy")
	}
	return &p, nil
}

func skillFilesAt(ctx context.Context, tx *sql.Tx, rev int64) (map[string]protocol.SkillFile, error) {
	var raw string
	if err := tx.QueryRowContext(ctx, "SELECT files FROM skill_sync_revisions WHERE space=? AND revision=?", protocol.SharedSkillCatalog, rev).Scan(&raw); err != nil {
		return nil, err
	}
	var files map[string]protocol.SkillFile
	err := json.Unmarshal([]byte(raw), &files)
	return files, err
}

func skillGroups(files map[string]protocol.SkillFile) map[string]map[string]protocol.SkillFile {
	groups := map[string]map[string]protocol.SkillFile{}
	for path, file := range files {
		name := protocol.SkillName(path)
		if _, ok := files[name+"/SKILL.md"]; !ok || !protocol.ValidSkillName(name) {
			continue
		}
		if groups[name] == nil {
			groups[name] = map[string]protocol.SkillFile{}
		}
		groups[name][path] = file
	}
	return groups
}

func (p *skillPolicy) record(rev int64, old, current map[string]map[string]protocol.SkillFile) {
	for name, files := range current {
		if !maps.Equal(files, old[name]) {
			p.History[name] = append(p.History[name], rev)
		}
	}
	for name := range old {
		if current[name] == nil {
			delete(p.Targets, name)
			if p.Retired == nil {
				p.Retired = map[string]int64{}
			}
			p.Retired[name] = rev
		}
	}
}

// Read the pre-upgrade history once, without rewriting any old revision.
// Only devices already paired before migration can inherit an old checkpoint.
func migrateSkillPolicy(ctx context.Context, tx *sql.Tx, m protocol.SkillManifest) (*skillPolicy, error) {
	p := &skillPolicy{Legacy: m.Revision, Eligible: map[string]bool{}, Enrolled: map[string][]string{}, Targets: map[string][]protocol.SkillTarget{}, History: map[string][]int64{}}
	if m.Revision == 0 {
		return p, nil
	}
	devs, err := tx.QueryContext(ctx, "SELECT id FROM devices WHERE revoked=0")
	if err != nil {
		return nil, err
	}
	defer devs.Close()
	for devs.Next() {
		var id string
		if err := devs.Scan(&id); err != nil {
			return nil, err
		}
		p.Eligible[id] = true
	}
	if err := devs.Err(); err != nil {
		return nil, err
	}
	devs.Close()
	rows, err := tx.QueryContext(ctx, "SELECT revision,files FROM skill_sync_revisions WHERE space=? ORDER BY revision", protocol.SharedSkillCatalog)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var last map[string]map[string]protocol.SkillFile
	for rows.Next() {
		var rev int64
		var raw string
		var files map[string]protocol.SkillFile
		if err := rows.Scan(&rev, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &files); err != nil {
			return nil, err
		}
		current := skillGroups(files)
		p.record(rev, last, current)
		last = current
	}
	return p, rows.Err()
}

func currentSkillPolicy(ctx context.Context, tx *sql.Tx, m protocol.SkillManifest) (*skillPolicy, error) {
	p, err := skillPolicyAt(ctx, tx, m.Revision)
	if err == nil && p == nil {
		return migrateSkillPolicy(ctx, tx, m)
	}
	return p, err
}

func commitSkillRevision(ctx context.Context, tx *sql.Tx, m *protocol.SkillManifest, p *skillPolicy, source string) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	m.Revision++
	if _, err = tx.ExecContext(ctx, "INSERT INTO skill_center_revisions(revision,policy) VALUES(?,?)", m.Revision, string(data)); err != nil {
		return err
	}
	if err = saveSkillManifest(ctx, tx, *m, source); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) centerReady(w http.ResponseWriter) bool {
	if c := s.cluster; c != nil && !c.peerSkillCenter.Load() {
		fail(w, 503, "等待两台 Hub 完成技能中心升级并连接")
		return false
	}
	return true
}

func (s *Server) enrollSkills(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.skillWorker(w, r)
	if !ok || !s.centerReady(w) {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
	var req protocol.SkillEnrollment
	if err != nil || protocol.SkillDigest(data) != digest || json.Unmarshal(data, &req) != nil || req.Revision < 0 || !validSkillAgents(req.Agents) {
		fail(w, 400, "invalid Skill enrollment")
		return
	}
	if c := s.cluster; c != nil && c.options.Node == protocol.OfficeHub {
		c.forwardSkillUpload(w, r, data)
		return
	}
	ctx := r.Context()
	if !s.prepareSharedSkillCatalog(w, ctx) {
		return
	}
	tx, finish, err := s.beginSQLiteWrite(ctx, "skill_enroll")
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
	p, err := currentSkillPolicy(ctx, tx, m)
	if err != nil {
		internalError(w, err)
		return
	}
	agents, seen := p.Enrolled[device]
	if !seen && p.Eligible[device] && req.Revision > 0 && req.Revision <= p.Legacy {
		old, err := skillFilesAt(ctx, tx, req.Revision)
		if err != nil || req.Checksum != protocol.SkillChecksum(old) {
			fail(w, 409, "旧版 Skill 校验不一致，已保留本机文件")
			return
		}
		for name := range skillGroups(old) {
			if _, ok := m.Files[name+"/SKILL.md"]; !ok {
				continue
			}
			// A Skill retired and republished since the migration is a new opt-in.
			if p.Retired[name] > req.Revision {
				continue
			}
			p.Targets[name] = append(p.Targets[name], protocol.SkillTarget{Device: device, Agent: protocol.AgentCodex, Mode: protocol.SkillSync})
		}
	}
	if !seen || !slices.Equal(agents, req.Agents) {
		delete(p.Eligible, device)
		p.Enrolled[device] = req.Agents
		if err := commitSkillRevision(ctx, tx, &m, p, "enrollment"); err != nil {
			internalError(w, err)
			return
		}
	}
	write(w, 200, map[string]int64{"revision": m.Revision})
}

func validSkillAgents(agents []string) bool {
	return slices.Equal(agents, []string{protocol.AgentCodex}) || slices.Equal(agents, []string{protocol.AgentCodex, protocol.AgentClaudeCode})
}

// Project even POST responses. Neither older revisions nor a guessed digest
// grant access to unassigned Skills.
func projectSkills(ctx context.Context, tx *sql.Tx, m protocol.SkillManifest, p *skillPolicy, device string) (protocol.SkillManifest, error) {
	out := protocol.SkillManifest{Space: m.Space, Revision: m.Revision, Managed: true, Files: map[string]protocol.SkillFile{}}
	if p == nil || p.Enrolled[device] == nil {
		return out, nil
	}
	out.Agents = p.Enrolled[device]
	cache := map[int64]map[string]protocol.SkillFile{m.Revision: m.Files}
	for _, name := range slices.Sorted(maps.Keys(p.Targets)) {
		var bindings []protocol.SkillBinding
		for _, t := range p.Targets[name] {
			if t.Device != device {
				continue
			}
			version := len(p.History[name])
			if t.Mode == protocol.SkillPinned {
				i, ok := slices.BinarySearch(p.History[name], t.Pin)
				if !ok {
					return out, fmt.Errorf("invalid pinned Skill %s", name)
				}
				version = i + 1
			}
			b := protocol.SkillBinding{SkillTarget: t, Name: name, Version: version}
			if t.Mode == protocol.SkillSync {
				bindings = append([]protocol.SkillBinding{b}, bindings...)
			} else {
				bindings = append(bindings, b)
			}
		}
		for i, b := range bindings {
			if i != 0 && (b.Mode != bindings[0].Mode || b.Pin != bindings[0].Pin) {
				b.Slot = b.Agent
			}
			src := m.Files
			if b.Mode == protocol.SkillPinned {
				if cache[b.Pin] == nil {
					files, err := skillFilesAt(ctx, tx, b.Pin)
					if err != nil {
						return out, err
					}
					cache[b.Pin] = files
				}
				src = cache[b.Pin]
			}
			dst := out.Files
			if b.Slot != "" {
				if out.Extra == nil {
					out.Extra = map[string]map[string]protocol.SkillFile{}
				}
				if out.Extra[b.Slot] == nil {
					out.Extra[b.Slot] = map[string]protocol.SkillFile{}
				}
				dst = out.Extra[b.Slot]
			}
			for path, file := range src {
				if strings.HasPrefix(path, name+"/") {
					dst[path] = file
				}
			}
			out.Bindings = append(out.Bindings, b)
		}
	}
	return out, nil
}

func permitsSkillUpload(p *skillPolicy, device string, changes []protocol.SkillChange) bool {
	if p == nil {
		return false
	}
	for _, change := range changes {
		name := protocol.SkillName(change.Path)
		if protocol.PrivateSkillPath(change.Path) || change.Path == name+"/SKILL.md" && change.File.Digest == "" {
			return false
		}
		if !slices.ContainsFunc(p.Targets[name], func(t protocol.SkillTarget) bool { return t.Device == device && t.Mode == protocol.SkillSync }) {
			return false
		}
	}
	return true
}
