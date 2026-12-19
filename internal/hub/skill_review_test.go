package hub

import (
	"maps"
	"slices"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestReviewAllowsOnlyConfirmedFilesAndActions(t *testing.T) {
	makeItem := func(name, body string) (protocol.SkillReviewItem, protocol.SkillChange) {
		c := skillChange(name+"/SKILL.md", []byte(body), false)
		return protocol.SkillReviewItem{Name: name, Files: 1, Checksum: protocol.SkillChecksum(map[string]protocol.SkillFile{c.Path: c.File})}, c
	}
	local, one := makeItem("local", "new")
	different, two := makeItem("different", "my copy")
	same, sameChange := makeItem("same", "same")
	_, old := makeItem("different", "old copy")
	_, download := makeItem("download", "download")
	files := map[string]protocol.SkillFile{
		old.Path:            old.File,
		"different/retired": old.File,
		sameChange.Path:     sameChange.File,
		download.Path:       download.File,
	}
	groups := skillGroups(files)
	until := time.Now().Add(time.Minute).UnixMilli()
	review := &protocol.SkillReview{Directory: "custom", ID: protocol.Token(), Base: 2, Expires: until, Items: []protocol.SkillReviewItem{local, different, same, {Name: "link", Error: "protected"}}}
	cmd := protocol.SkillCommand{ID: protocol.Token(), Action: "confirm", Folder: "custom", Base: 2, ReviewID: review.ID, Agents: []string{protocol.AgentCodex}}
	v := skillReport{Expires: until, SkillStatus: protocol.SkillStatus{Center: true, DirectorySetup: true, Review: review, Agents: cmd.Agents}}
	for _, choices := range [][]protocol.SkillChoice{
		{{Name: "local", Action: "download"}},
		{{Name: "local", Action: "upload"}, {Name: "local", Action: "upload"}},
		{{Name: "different", Action: "upload"}},
		{{Name: "different", Action: "reuse"}},
		{{Name: "same", Action: "replace"}},
		{{Name: "link", Action: "upload"}},
		{{Name: "other", Action: "download"}},
		{{Name: "../credentials", Action: "replace"}},
	} {
		cmd.Choices = choices
		if _, err := validateSkillReview(v, cmd, groups); err == nil {
			t.Fatalf("invalid selection %+v", choices)
		}
	}
	cmd.Choices = []protocol.SkillChoice{
		{Name: "local", Action: "upload"}, {Name: "different", Action: "replace"},
		{Name: "same", Action: "reuse"}, {Name: "download", Action: "download"},
	}
	for _, mutate := range []func(*protocol.SkillCommand){
		func(c *protocol.SkillCommand) { c.Agents = nil },
		func(c *protocol.SkillCommand) { c.Agents = []string{"claude-code"} },
		func(c *protocol.SkillCommand) { c.ReviewID = protocol.Token() },
		func(c *protocol.SkillCommand) { c.Previous = "different" },
		func(c *protocol.SkillCommand) { c.Base = 3 },
		func(c *protocol.SkillCommand) { c.Folder = "other" },
	} {
		bad := cmd
		mutate(&bad)
		if _, err := validateSkillReview(v, bad, groups); err == nil {
			t.Fatal("modified request accepted")
		}
	}
	v.Command = cmd
	s := &Server{skillReports: map[string]skillReport{"a": v}}
	kept := []protocol.SkillTarget{{Device: "b", Agent: "codex", Mode: "sync"}, {Device: "a", Agent: "codex", Mode: "pinned", Pin: 1}}
	p := &skillPolicy{Targets: map[string][]protocol.SkillTarget{"same": slices.Clone(kept)}, Enrolled: map[string][]string{}, History: map[string][]int64{}}
	m := protocol.SkillManifest{Revision: 2, Space: protocol.SharedSkillCatalog, Files: maps.Clone(files)}
	upload := protocol.SkillUpload{Space: m.Space, Revision: 2, ConfirmID: cmd.ID}
	for _, changes := range [][]protocol.SkillChange{
		{one}, {two}, {one, two, download}, {one, old}, {one, two, skillChange("local/.env", []byte("private"), false)},
	} {
		upload.Changes = changes
		if err := s.applySkillReview("a", upload, &m, p, groups); err == nil {
			t.Fatal("accepted changed upload")
		}
		if !maps.Equal(m.Files, files) || len(p.Enrolled) > 0 || p.Confirmed["a"] != "" || len(p.Targets) != 1 {
			t.Fatal("partial mutation")
		}
	}
	upload.Changes = []protocol.SkillChange{one, two}
	if err := s.applySkillReview("a", upload, &m, p, groups); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Targets["same"], kept) || p.Confirmed["a"] != cmd.ID || len(p.Targets) != 4 || m.Files["different/retired"].Digest != "" {
		t.Fatal("did not preserve pins, scope or selected replacements")
	}
	review.Expires = 1
	if _, err := validateSkillReview(v, cmd, groups); err == nil {
		t.Fatal("expired summary accepted")
	}
}
