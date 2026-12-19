package hub

import (
	"agenttether/internal/protocol"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSkillManagement(t *testing.T) {
	s, e := New(filepath.Join(t.TempDir(), "hub.db"), "https://localhost", protocol.Token())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	for i := 1; i <= 2; i++ {
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		m := protocol.SkillManifest{Space: protocol.SharedSkillCatalog, Revision: int64(i), Files: map[string]protocol.SkillFile{}}
		if i == 1 {
			m.Files["demo/SKILL.md"] = protocol.SkillFile{Digest: protocol.SkillDigest([]byte("a")), Size: 1}
		}
		if e = saveSkillManifest(ctx, tx, m, "test"); e != nil {
			t.Fatal(e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	post := func(body string, expected int) {
		w := httptest.NewRecorder()
		s.manageSkills(w, httptest.NewRequest("POST", "/v1/app/skills", strings.NewReader(body)))
		if w.Code != expected {
			t.Fatalf("got %d: %s", w.Code, w.Body.String())
		}
	}
	post(`{"Action":"restore","Revision":1,"Base":2}`, 400)
	restore := `{"Action":"restore","Name":"demo","Revision":1,"Base":2}`
	post(restore, 200)
	post(restore, 409)
	tx, e := s.reader().BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	m, e := readSkillManifest(ctx, tx)
	tx.Rollback()
	if e != nil || m.Revision != 3 || m.Files["demo/SKILL.md"].Size != 1 {
		t.Fatal(m, e)
	}
	s.mergeSkillReports(map[string]skillReport{"a": {Seen: time.Now().UnixMilli()}})
	post(`{"Action":"setup","Device":"a","Folder":"../outside"}`, 400)
	post(`{"Action":"relocate","Device":"a","Folder":"Shared","Previous":"old"}`, 409)
	post(`{"Action":"setup","Device":"a","Folder":"Shared"}`, 409)
	s.mergeSkillReports(map[string]skillReport{"second": {Seen: time.Now().UnixMilli(), SkillStatus: protocol.SkillStatus{Directory: "old", BaseDir: "/shared", Center: true}}})
	post(`{"Action":"relocate","Device":"second","Folder":"New","Previous":"old"}`, 200)
	if c := s.skillReports["second"].Command; c.Action != "relocate" || c.Previous != "old" || c.Folder != "New" {
		t.Fatal(c)
	}
	s.mergeSkillReports(map[string]skillReport{"a": {Seen: time.Now().UnixMilli() + 1, SkillStatus: protocol.SkillStatus{Center: true}}})
	post(`{"Action":"sync","Device":"a"}`, 409)
	post(`{"Action":"setup","Device":"a","Folder":"Shared"}`, 200)
	stale := s.skillReports["a"]
	ack := stale
	ack.Seen++
	ack.Ack = stale.Command.ID
	s.mergeSkillReports(map[string]skillReport{"a": ack})
	s.mergeSkillReports(map[string]skillReport{"a": stale})
	if s.skillReports["a"].Command.ID != "" {
		t.Fatal("acknowledged command replayed")
	}
}
