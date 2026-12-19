package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

// Simulate both legacy layouts. No active machine's configuration or Agent
// directories are used, even when the machine running the test has Skills.
func TestSkillUpgradePreservesLocalAndLegacyLinks(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("requires a Worker platform")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	keyring.MockInit()
	server := httptest.NewUnstartedServer(nil)
	admin := protocol.Token()
	path := filepath.Join(t.TempDir(), "test.db")
	h, err := hub.New(path, "https://"+server.Listener.Addr().String(), admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	server.Config.Handler = h.Handler()
	server.StartTLS()
	defer server.Close()
	old := httpClient
	httpClient = server.Client()
	defer func() { httpClient = old }()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	manifest := protocol.SkillManifest{Space: protocol.SharedSkillCatalog, Revision: 101, Files: map[string]protocol.SkillFile{}}
	legacy := map[string]string{"common": "shared", "unique": "original rollout"}
	for name, body := range legacy {
		f := protocol.SkillFile{Digest: protocol.SkillDigest([]byte(body)), Size: len(body)}
		manifest.Files[name+"/SKILL.md"] = f
		_, err = db.Exec("INSERT INTO skill_sync_contents(space,digest,content) VALUES(?,?,?)", manifest.Space, f.Digest, []byte(body))
		check(err)
	}
	raw, err := json.Marshal(manifest.Files)
	check(err)
	_, err = db.Exec("INSERT INTO skill_sync_revisions(space,revision,files,device,created_at) VALUES(?,?,?,?,?)", manifest.Space, manifest.Revision, string(raw), "old", time.Now().UnixMilli())
	check(err)
	type machine struct {
		w                                 *taskWorker
		cfg                               Config
		home, dir, state, entry, personal string
	}
	setup := func(name string) machine {
		home, err := canonicalDirectory(t.TempDir())
		check(err)
		config := filepath.Join(home, "config", "worker.json")
		check(Pair(ctx, config, server.URL, newPairingCode(t, server, admin), name, ""))
		cfg, err := Load(config)
		check(err)
		dir := filepath.Join(home, "original")
		cfg.SkillDirectory = dir
		check(Save(config, cfg))
		key, err := loadKey(cfg.DeviceID)
		check(err)
		w := &taskWorker{ctx: ctx, path: config, identity: cfg, media: attachmentTransport{server.Client(), key}}
		catalog := agentSkillCatalog(home, protocol.AgentCodex)
		check(os.MkdirAll(catalog, 0700))
		check(os.MkdirAll(dir, 0700))
		return machine{w, cfg, home, dir, skillStateDir(config, cfg, dir), filepath.Join(catalog, "agenttether"), filepath.Join(catalog, "common")}
	}
	// All devices predate migration. The one without a checkpoint must
	// not inherit the old shared catalog.
	filtered, direct, blank := setup("Filtered"), setup("Direct"), setup("Blank")
	blocked := setup("Occupied entry")
	write := func(dir, text string) {
		t.Helper()
		check(os.MkdirAll(dir, 0700))
		check(os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0600))
	}
	assertBody := func(dir, want string) {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if e != nil || string(b) != want {
			t.Fatalf("unexpected body %s %q %v", dir, b, e)
		}
	}
	link := func(source, entry string) {
		t.Helper()
		if err := os.Symlink(source, entry); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("requires directory symlink support: %v", err)
			}
			t.Fatal(err)
		}
	}
	original := filepath.Join(filtered.home, "private")
	write(original, "personal content")
	link(original, filtered.personal)
	view := filepath.Join(filtered.state, "codex-view")
	check(os.MkdirAll(view, 0700))
	link(view, filtered.entry)
	link(direct.dir, direct.entry)
	for _, m := range []machine{filtered, direct} {
		for name, body := range legacy {
			write(filepath.Join(m.dir, name), body)
		}
		check(checkpointSkills(filepath.Join(m.state, "manifest.json"), manifest))
	}
	link(filepath.Join(filtered.dir, "unique"), filepath.Join(view, "unique"))
	write(filepath.Join(filtered.dir, "unpublished"), "local only")
	keep := map[string]os.FileInfo{}
	for _, entry := range []string{filtered.personal, filtered.entry, direct.entry, filepath.Join(view, "unique"), filepath.Join(original, "SKILL.md"), filepath.Join(filtered.dir, "unique", "SKILL.md")} {
		keep[entry], err = os.Lstat(entry)
		check(err)
	}
	sync := func(m machine) protocol.SkillStatus {
		t.Helper()
		status, err := m.w.syncAssignedSkills(ctx, m.cfg, m.home, m.dir)
		check(err)
		return status
	}
	a := sync(filtered)
	if len(a.Installs) != 2 || a.Installs[0].Source != "local" || a.Installs[1].Source != "hub" || a.Revision != 102 {
		t.Fatal(a)
	}
	if b := sync(direct); len(b.Installs) != 2 || b.Revision != 103 {
		t.Fatal(b)
	}
	if c := sync(blank); len(c.Installs) != 0 || c.Revision != 104 {
		t.Fatal(c)
	}
	if _, err = os.Lstat(blank.entry); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created an empty umbrella for a new Worker")
	}
	if _, err = os.Lstat(filepath.Join(view, "common")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("exposed a duplicate")
	}
	if _, err = os.Lstat(filepath.Join(direct.dir, "unpublished")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published an unassigned local Skill")
	}
	// A pre-existing directory in place of a link must survive. A failed
	// installation still checkpoints its verified files, then retries the
	// link on an unchanged revision when the local user frees the path.
	check(checkpointSkills(filepath.Join(blocked.state, "manifest.json"), manifest))
	write(blocked.entry, "protected")
	report, linkErr := blocked.w.syncAssignedSkills(ctx, blocked.cfg, blocked.home, blocked.dir)
	if linkErr == nil || len(report.Installs) != 2 || report.Installs[0].Source != "blocked" || report.Revision != 105 {
		t.Fatalf("wrong receipt for a blocked entry: %+v %v", report, linkErr)
	}
	assertBody(blocked.entry, "protected")
	if _, err = os.Stat(filepath.Join(blocked.state, "pending.json")); !os.IsNotExist(err) {
		t.Fatal("a blocked entry left a checkout pending")
	}
	moved := filepath.Join(blocked.home, "user-moved-entry")
	check(os.Rename(blocked.entry, moved))
	if retry := sync(blocked); retry.Revision != 105 || retry.Installs[0].Source != "hub" {
		t.Fatal("did not retry the entry on the existing revision")
	}
	assertBody(moved, "protected")
	assertBody(filepath.Join(blocked.entry, "unique"), "original rollout")
	for entry, old := range keep {
		if now, e := os.Lstat(entry); e != nil || !os.SameFile(old, now) {
			t.Fatalf("touched %s", entry)
		}
	}
	write(filepath.Join(direct.dir, "unique"), "from direct")
	sync(direct)
	sync(filtered)
	assertBody(filepath.Join(view, "unique"), "from direct")
	assertBody(filtered.personal, "personal content")
	if _, err = os.Lstat(filepath.Join(blank.dir, "unique")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blank received an unassigned Skill")
	}

	t.Setenv("HOME", filtered.home)
	t.Setenv("USERPROFILE", filtered.home)
	check(filtered.w.activateSkillDirectory(filtered.cfg, filtered.home, skillConfirmation{Owner: replyOwner(filtered.cfg), ID: protocol.Token(), Previous: filtered.dir, Directory: filepath.Join(filtered.home, "AgentTetherSkills", "New")}))
	relocated := filtered
	relocated.cfg, err = Load(filtered.w.path)
	check(err)
	relocated.dir = relocated.cfg.SkillDirectory
	sync(relocated)
	if now, e := os.Lstat(filtered.entry); e != nil || !os.SameFile(keep[filtered.entry], now) {
		t.Fatal("replaced original umbrella")
	}
	if !sameSkillLink(filepath.Join(view, "unique"), filepath.Join(relocated.dir, "unique")) {
		t.Fatal("managed entry still targets previous folder")
	}
	write(filepath.Join(relocated.dir, "unique"), "from new directory")
	sync(relocated)
	sync(direct)
	assertBody(filepath.Join(direct.dir, "unique"), "from new directory")
	assertBody(filepath.Join(filtered.dir, "unique"), "from direct")
	assertBody(filtered.personal, "personal content")
	if !sameSkillLink(direct.entry, direct.dir) {
		t.Fatal("legacy direct umbrella changed")
	}
	// Retain a pre-existing direct Codex link on switch. Only newly
	// assigned names need an extra managed view.
	newDir := filepath.Join(direct.home, "new direct folder")
	check(direct.w.activateSkillDirectory(direct.cfg, direct.home, skillConfirmation{Owner: replyOwner(direct.cfg), ID: protocol.Token(), Previous: direct.dir, Directory: newDir}))
	next := direct
	next.cfg, err = Load(next.w.path)
	check(err)
	next.dir = newDir
	status := sync(next)
	if len(status.Installs) != 2 || status.Installs[1].Source != "same" {
		t.Fatalf("failed to reuse the original link: %+v", status)
	}
	if now, e := os.Lstat(direct.entry); e != nil || !os.SameFile(keep[direct.entry], now) {
		t.Fatal("replaced a direct umbrella")
	}
	write(filepath.Join(relocated.dir, "unique"), "new edit after switching")
	sync(relocated)
	sync(next)
	assertBody(filepath.Join(newDir, "unique"), "new edit after switching")
	assertBody(filepath.Join(direct.dir, "unique"), "from new directory")
	if _, e := os.Lstat(filepath.Join(filepath.Dir(direct.entry), "agenttether-shared", "unique")); !os.IsNotExist(e) {
		t.Fatal("duplicate entry after switching")
	}
}
