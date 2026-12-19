package worker

import (
	"agenttether/internal/protocol"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDirectoryReviewReadOnly(t *testing.T) {
	home, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &taskWorker{path: filepath.Join(home, "config", "worker.json")}
	cfg := Config{Hub: "https://hub.example", DeviceID: protocol.Token()}
	if err = Save(w.path, cfg); err != nil {
		t.Fatal(err)
	}
	request := protocol.SkillCommand{ID: protocol.Token(), Action: "compare", Folder: filepath.Join(home, "Team Skills")}
	for _, folder := range []string{"", "../skills", "relative", home, filepath.Dir(home), filepath.Dir(w.path), filepath.Join(home, "config", "secrets"), filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".codex", "skills"), filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".ssh", "dir"), home + string(filepath.Separator) + "dir" + string(filepath.Separator) + ".." + string(filepath.Separator) + "other"} {
		if _, _, err := reviewSkillPath(w.path, home, folder); err == nil {
			t.Fatalf("accepted %q", folder)
		}
	}
	st := protocol.SkillStatus{}
	if err := w.reviewAction(request, cfg, home, &st); err != nil || st.Review.Exists || len(st.Review.Items) != 0 {
		t.Fatal("bad preview", st.Review, err)
	}
	if _, err := os.Stat(request.Folder); !os.IsNotExist(err) {
		t.Fatal("preview created the folder")
	}
	if err := w.reviewAction(protocol.SkillCommand{Action: "dismiss", ReviewID: st.Review.ID}, cfg, home, &st); err != nil || st.Review != nil {
		t.Fatal("dismiss", err)
	}
	makeFile := func(name, body string) string {
		t.Helper()
		dest := filepath.Join(request.Folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return dest
	}
	src := makeFile("chosen/SKILL.md", "confirmed")
	makeFile("chosen/.env", "secret")
	makeFile("chosen/credentials/key", "private")
	makeFile("chosen/nested/content", "nested")
	makeFile("chosen/private.pem", "private")
	makeFile("other/SKILL.md", "ignore")
	makeFile("not-a-skill/memo", "memo")
	original, _ := os.Lstat(src)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Dir(src), filepath.Join(request.Folder, "linked")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Dir(filepath.Dir(w.path)), filepath.Join(request.Folder, "chosen", "nested-link")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := reviewSkillPath(w.path, home, filepath.Join(request.Folder, "linked", "subfolder")); err == nil {
			t.Fatal("walked linked parent")
		}
	}
	result, changes, err := w.compareSkills(request, cfg, home, nil)
	if err != nil || !result.Exists || len(changes) != 0 || result.Items[0].Name != "chosen" || result.Items[0].Files != 2 {
		t.Fatal(result, len(changes), err)
	}
	if runtime.GOOS != "windows" && (len(result.Items) != 3 || result.Items[1].Name != "linked" || result.Items[1].Checksum != "" || result.Items[1].Error == "") {
		t.Fatal(result)
	}
	_, changes, err = w.compareSkills(request, cfg, home, map[string]bool{"chosen": true})
	if err != nil || len(changes) != 2 {
		t.Fatal("selection size", len(changes), err)
	}
	for _, c := range changes {
		if !strings.HasPrefix(c.Path, "chosen/") || protocol.PrivateSkillPath(c.Path) {
			t.Fatalf("unexpected upload path %s", c.Path)
		}
	}
	if now, _ := os.Lstat(src); !os.SameFile(now, original) || now.ModTime() != original.ModTime() {
		t.Fatal("wrote during preview")
	}
	confirm := protocol.SkillCommand{Action: "confirm", ID: protocol.Token(), Folder: request.Folder, ReviewID: result.ID, Choices: []protocol.SkillChoice{{Action: "upload", Name: "chosen"}}}
	makeFile("chosen/SKILL.md", "mid-review edit")
	if err := w.confirmSkills(confirm, cfg, home, result); err == nil || !strings.Contains(err.Error(), "重新对比") {
		t.Fatalf("accepted stale data: %v", err)
	}
	if got, _ := Load(w.path); got.SkillDirectory != "" {
		t.Fatal("activated before confirmation")
	}
	for _, path := range []string{w.path + ".skills-confirm", filepath.Join(home, ".agents"), filepath.Join(filepath.Dir(w.path), "skill-sync")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("unexpected write", path)
		}
	}
}
