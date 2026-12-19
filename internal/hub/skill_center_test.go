package hub

import (
	"agenttether/internal/protocol"
	"archive/zip"
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func skillAdminRequest(t *testing.T, s *Server, req skillRequest, want int) {
	t.Helper()
	body, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	s.manageSkills(w, httptest.NewRequest("POST", "/v1/app/skills", bytes.NewReader(body)))
	if w.Code != want {
		t.Fatalf("action %s, status %d, want %d: %s", req.Action, w.Code, want, w.Body)
	}
}

func TestSkillCenterHistoryMigrationAndSelectiveRestore(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hub.db")
	token := protocol.Token()
	s, err := New(path, "https://localhost", token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	device := protocol.Token()
	if _, err := s.db.ExecContext(ctx, "INSERT INTO devices(id,name,platform,public_key) VALUES(?,?,?,?)", device, "First", "darwin", make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	first := skillChange("first/SKILL.md", []byte("1"), false)
	second := skillChange("second/SKILL.md", []byte("first revision"), false)
	revision2 := skillChange(second.Path, []byte("second revision"), false)
	current := protocol.SkillManifest{Space: protocol.SharedSkillCatalog, Files: map[string]protocol.SkillFile{}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, v := range []protocol.SkillChange{first, second, revision2} {
		current.Revision++
		current.Files[v.Path] = v.File
		if _, err := tx.ExecContext(ctx, "INSERT INTO skill_sync_contents VALUES(?,?,?)", current.Space, v.File.Digest, v.Data); err != nil {
			t.Fatal(err)
		}
		if err := saveSkillManifest(ctx, tx, current, device); err != nil {
			t.Fatal(err)
		}
	}
	p, err := currentSkillPolicy(ctx, tx, current)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Eligible[device] || !slices.Equal(p.History["first"], []int64{1}) || !slices.Equal(p.History["second"], []int64{2, 3}) {
		t.Fatalf("history migration %+v", p)
	}
	p.Enrolled[device] = []string{protocol.AgentCodex, protocol.AgentClaudeCode}
	if err = commitSkillRevision(ctx, tx, &current, p, "enrollment"); err != nil {
		t.Fatal(err)
	}
	codex := protocol.SkillTarget{Device: device, Agent: protocol.AgentCodex, Mode: protocol.SkillSync}
	claude := protocol.SkillTarget{Device: device, Agent: protocol.AgentClaudeCode, Mode: protocol.SkillPinned, Pin: 2}
	skillAdminRequest(t, s, skillRequest{Action: "assign", Base: 4, Assignments: map[string][]protocol.SkillTarget{"first": {claude}}}, 422)
	skillAdminRequest(t, s, skillRequest{Action: "assign", Base: 4, Assignments: map[string][]protocol.SkillTarget{"second": {codex, codex}}}, 422)
	skillAdminRequest(t, s, skillRequest{Action: "assign", Base: 4, Assignments: map[string][]protocol.SkillTarget{"second": {claude, codex}}}, 200)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = New(path, "https://localhost", token)
	if err != nil {
		t.Fatal(err)
	}
	assigned, err := s.assignedSkills(ctx, device)
	if err != nil || len(assigned.Bindings) != 2 || len(assigned.Files) != 1 || assigned.Files[second.Path] != revision2.File || assigned.Extra[protocol.AgentClaudeCode][second.Path] != second.File {
		t.Fatalf("split checkout after restart: %+v %v", assigned, err)
	}
	skillAdminRequest(t, s, skillRequest{Action: "edit", Name: "first", Text: "not rolled back", Base: 5}, 200)
	skillAdminRequest(t, s, skillRequest{Action: "restore", Name: "second", Revision: 2, Base: 5}, 409)
	skillAdminRequest(t, s, skillRequest{Action: "restore", Name: "second", Revision: 2, Base: 6}, 200)
	w := httptest.NewRecorder()
	s.skillPage(w, httptest.NewRequest("GET", "/v1/app/skills", nil))
	var page struct {
		History map[string][]int64
		Files   map[string]protocol.SkillFile
		Devices []protocol.Device
	}
	if err = json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Devices) != 1 || page.Files[first.Path].Digest != protocol.SkillDigest([]byte("not rolled back")) || page.Files[second.Path] != second.File || !slices.Equal(page.History["first"], []int64{1, 6}) || !slices.Equal(page.History["second"], []int64{2, 3, 7}) {
		t.Fatalf("restore leaked into other Skill %+v", page)
	}
	skillAdminRequest(t, s, skillRequest{Action: "delete", Name: "second", Base: 7}, 200)
	assigned, err = s.assignedSkills(ctx, device)
	if err != nil || len(assigned.Bindings) != 0 || len(assigned.Files) != 0 {
		t.Fatalf("retired Skill still sent: %v %+v", err, assigned)
	}
	skillAdminRequest(t, s, skillRequest{Action: "restore", Name: "second", Revision: 3, Base: 8}, 200)
	assigned, err = s.assignedSkills(ctx, device)
	if err != nil || len(assigned.Files) != 0 {
		t.Fatal("restore silently reassigned retired Skill")
	}
}

func TestSkillCenterArchiveAndImportBoundaries(t *testing.T) {
	zipFile := func(path string, mode os.FileMode) []byte {
		var body bytes.Buffer
		zw := zip.NewWriter(&body)
		for _, key := range []string{"skill/SKILL.md", path} {
			header := &zip.FileHeader{Name: key}
			if key == path {
				header.SetMode(mode)
			}
			f, err := zw.CreateHeader(header)
			if err != nil {
				t.Fatal(err)
			}
			f.Write([]byte("test"))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return body.Bytes()
	}
	for _, path := range []string{"../SKILL.md", "skill/../outside", "other/SKILL.md", "skill/.env.local", "skill/secret.pem", "skill/SKILL.md", "skill/file:stream", "skill/.ssh/key"} {
		if _, err := unpackSkill("demo", zipFile(path, 0600)); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	if _, err := unpackSkill("demo", zipFile("skill/code", os.ModeSymlink|0600)); err == nil {
		t.Fatal("accepted link")
	}
	files, err := unpackSkill("demo", zipFile("skill/code", 0700))
	if err != nil || len(files) != 2 || !files["demo/code"].File.Executable {
		t.Fatal(err, files)
	}
	s := &Server{}
	sum := protocol.SkillChecksum(map[string]protocol.SkillFile{"demo/code": files["demo/code"].File, "demo/SKILL.md": files["demo/SKILL.md"].File})
	upload := protocol.SkillUpload{Revision: 4, Space: protocol.SharedSkillCatalog, ImportID: "explicit", Changes: slices.Collect(maps.Values(files))}
	if s.allowLocalSkillImport("device", upload) {
		t.Fatal("import allowed without a command")
	}
	v := skillReport{Seen: time.Now().UnixMilli(), Expires: time.Now().Add(time.Minute).UnixMilli(), SkillStatus: protocol.SkillStatus{Center: true, Directory: "root", Local: []protocol.LocalSkill{{Agent: "codex", Name: "demo", Checksum: sum}}}, Command: protocol.SkillCommand{ID: "explicit", Name: "demo", Action: "import", Agent: "codex", Checksum: sum, Base: 4}}
	s.skillReports = map[string]skillReport{"device": v}
	if !s.allowLocalSkillImport("device", upload) {
		t.Fatal("confirmed import refused")
	}
	upload.Changes = upload.Changes[:1]
	if s.allowLocalSkillImport("device", upload) {
		t.Fatal("incomplete import accepted")
	}
	w := httptest.NewRecorder()
	s.relaySkillAdmin(w, httptest.NewRequest(http.MethodPost, skillAdminRelay, nil))
	if w.Code != 404 {
		t.Fatal("unexpected public relay")
	}
}
