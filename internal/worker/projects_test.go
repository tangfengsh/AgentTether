package worker

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestProjectFolderReadAndLinkStayInsideSourceGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	root := t.TempDir()
	for _, directory := range []string{"services", "observed", ".git"} {
		if err := os.Mkdir(filepath.Join(root, directory), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "external")); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Hub: "https://hub.example", DeviceID: protocol.Token()}
	if err := cfg.AddProject("source", "Source", root); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddObservedProject("observe", "Observe", filepath.Join(root, "observed"), false); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(cfg.Projects[1].Root, alias); err != nil {
			t.Fatal(err)
		}
		if !observationOnlyDirectory(cfg, alias) || computerFolderSelectionError(cfg, protocol.ComputerHomeFolder, alias) == "" {
			t.Fatal("a second path to an observe-only folder bypassed its grant")
		}
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	w := &taskWorker{ctx: context.Background(), path: path, identity: cfg, outbox: box}
	page := w.readProjectFolders(protocol.ProjectFolderRead{ID: "read", SourceID: "source"})
	if page.Error != "" || !slices.Equal(page.Folders, []string{"services"}) || page.More {
		t.Fatalf("unexpected folder listing: %+v", page)
	}
	project := protocol.Project{ID: "hub-" + protocol.Token(), Name: "Services"}
	request := protocol.ProjectCreation{ID: "creation", Project: project, SourceProjectID: "source", SourcePath: "services"}
	result := protocol.Event{Kind: protocol.ProjectCreatedEvent, ControlID: request.ID, ProjectID: project.ID}
	for _, restricted := range []string{"../elsewhere", "observed", "external"} {
		page := w.readProjectFolders(protocol.ProjectFolderRead{ID: "read", SourceID: "source", Path: restricted})
		if page.Error == "" || len(page.Folders) != 0 {
			t.Fatalf("read outside folder grant: %+v", page)
		}
		bad := request
		bad.SourcePath = restricted
		if err := w.persistProject(bad, result); err == nil {
			t.Fatalf("linked restricted folder %q", restricted)
		}
	}
	if err := w.persistProject(request, result); err != nil {
		t.Fatal(err)
	}
	if directory, err := w.resolveManagedProject(w.ctx, cfg, project.ID); err != nil || directory != filepath.Join(cfg.Projects[0].Root, "services") {
		t.Fatalf("wrong source directory: %q, %v", directory, err)
	}
	request.SourcePath = ""
	if err := w.persistProject(request, result); err == nil {
		t.Fatal("retry changed the working directory to the root")
	}
	if err := cfg.AddObservedProject("observe-services", "Only observe", filepath.Join(root, "services"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := w.resolveManagedProject(w.ctx, cfg, project.ID); err == nil {
		t.Fatal("dispatch ignored the new observe-only grant")
	}
}

func TestCreatedProjectSurvivesRetryAndWorkerRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	cfg := Config{Hub: "https://hub.example", DeviceID: protocol.Token()}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	w := &taskWorker{ctx: context.Background(), path: path, identity: cfg}
	open := func() {
		t.Helper()
		var err error
		w.outbox, err = openOutbox(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	open()
	request := protocol.ProjectCreation{
		ID: "creation", Project: protocol.Project{ID: "hub-" + protocol.Token(), Name: "新项目 / Demo"},
		ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
	}
	w.createProject(request)
	root, err := w.resolveManagedProject(w.ctx, cfg, request.Project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("existing work"), 0600); err != nil {
		t.Fatal(err)
	}
	w.outbox.db.Close()

	open()
	defer w.outbox.db.Close()
	w.createProject(request)
	events, _, _, err := w.outbox.batch(w.ctx)
	if err != nil || len(events) != 2 || !events[0].Success || !events[1].Success {
		t.Fatalf("expected durable success before and after retry, got %+v: %v", events, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "keep.txt"))
	if err != nil || string(data) != "existing work" {
		t.Fatalf("retry changed project contents: %s, %v", data, err)
	}
	projects, err := w.advertisedProjects(w.ctx, cfg)
	if err != nil || len(projects) != 2 || projects[1].ID != request.Project.ID || projects[1].Name != request.Project.Name {
		t.Fatalf("expected default and a single created project, got %+v: %v", projects, err)
	}
	other := cfg
	other.DeviceID = protocol.Token()
	if _, err := w.resolveManagedProject(w.ctx, other, request.Project.ID); err == nil {
		t.Fatal("another device identity resolved the created project")
	}
}

func TestProjectDirectoryRefusesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links can require additional privileges")
	}
	parent := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(parent, "hub-projects")); err != nil {
		t.Fatal(err)
	}
	if _, err := projectDirectory(filepath.Join(parent, "worker.json"), protocol.Token(), "hub-"+protocol.Token(), true); err == nil {
		t.Fatal("project directory accepted a symlink")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("project creation escaped the Worker directory: %v, %v", entries, err)
	}
}

func TestLinkedProjectUsesPinnedAuthorizedSource(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "worker.json")
	cfg := Config{Hub: "https://hub.example", DeviceID: protocol.Token(), ObserveAllAgentSessions: true, ObserveSince: 1}
	if err := cfg.AddProject("source", "Source", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	w := &taskWorker{ctx: ctx, path: path, identity: cfg, outbox: box}
	id := "hub-" + protocol.Token()
	request := protocol.ProjectCreation{ID: "link", Project: protocol.Project{ID: id, Name: "Linked"}, SourceProjectID: "source",
		ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	result := protocol.Event{Kind: protocol.ProjectCreatedEvent, ControlID: request.ID, ProjectID: id}
	for range 2 {
		if err := w.persistProject(request, result); err != nil {
			t.Fatal(err)
		}
	}
	if root, err := w.resolveManagedProject(ctx, cfg, id); err != nil || root != cfg.Projects[0].Root {
		t.Fatalf("linked project ran outside the selected source: %q, %v", root, err)
	}
	request.SourceProjectID = ""
	if err := w.persistProject(request, result); err == nil {
		t.Fatal("a replay was allowed to replace the original source")
	}
	if _, err := projectDirectory(path, cfg.DeviceID, id, false); err == nil {
		t.Fatal("linking a project created an extra workspace")
	}
	cfg.Projects[0].ObserveOnly = true
	if _, err := w.resolveManagedProject(ctx, cfg, id); err == nil {
		t.Fatal("linked project bypassed the source permission")
	}
	projects, err := w.advertisedProjects(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		if project.ID == id || (project.ID == "source" && project.CanUseAsSource) {
			t.Fatal("linked project advertised a revoked source")
		}
	}
}

func TestLinkedRecentProjectOutlastsRecentList(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "worker.json")
	cfg := Config{Hub: "https://hub.example", DeviceID: protocol.Token(), ObserveAllAgentSessions: true, ObserveSince: 1}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	root, err := canonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	if err := box.checkpoint(ctx, observationCursor{Path: "fixture", NativeID: "fixture", CWD: root}, nil); err != nil {
		t.Fatal(err)
	}
	w := &taskWorker{ctx: ctx, path: path, identity: cfg, outbox: box}
	id := "hub-" + protocol.Token()
	request := protocol.ProjectCreation{ID: "recent-link", Project: protocol.Project{ID: id, Name: "Linked recent project"},
		SourceProjectID: recentWorkspaceID(cfg.DeviceID, root), ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	result := protocol.Event{Kind: protocol.ProjectCreatedEvent, ControlID: request.ID, ProjectID: id}
	if err := w.persistProject(request, result); err != nil {
		t.Fatal(err)
	}
	if _, err := box.db.ExecContext(ctx, "DELETE FROM observation_cursor WHERE path='fixture'"); err != nil {
		t.Fatal(err)
	}
	if err := w.persistProject(request, result); err != nil {
		t.Fatalf("replaying the same request lost the pinned source: %v", err)
	}
	if got, err := w.resolveManagedProject(ctx, cfg, id); err != nil || got != root {
		t.Fatalf("linked source disappeared with the recent list: %q, %v", got, err)
	}
	cfg.ObserveAllAgentSessions = false
	if _, err := w.resolveManagedProject(ctx, cfg, id); err == nil {
		t.Fatal("linked recent project ignored revoked sharing")
	}
}

func TestRecentWorkspacesRespectConfiguredScopeAndResolveLocally(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	open := filepath.Join(dir, "real-repo")
	restricted := filepath.Join(dir, "observed-only")
	for _, root := range []string{open, restricted} {
		if err := os.MkdirAll(filepath.Join(root, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	canonical, err := canonicalRoot(open)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{DeviceID: protocol.Token(), ObserveAllAgentSessions: true, ObserveSince: time.Now().UnixMilli()}
	if err := cfg.AddObservedProject("restricted", "Observed only", restricted, true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "worker.json")
	box, err := openOutbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	for id, cwd := range map[string]string{"recent": open, "alias": open, "restricted": restricted} {
		if err := box.checkpoint(ctx, observationCursor{Path: id, NativeID: id, CWD: cwd}, nil); err != nil {
			t.Fatal(err)
		}
	}
	w := &taskWorker{ctx: ctx, path: path, outbox: box}
	projects, err := w.advertisedProjects(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var recent []protocol.Project
	for _, project := range projects {
		if project.Recent {
			recent = append(recent, project)
		}
	}
	if len(recent) != 1 || recent[0].Name != "real-repo" || !protocol.ValidRecentProjectID(recent[0].ID) {
		t.Fatalf("wrong recent workspaces: %+v", recent)
	}
	if got, err := w.resolveManagedProject(ctx, cfg, recent[0].ID); err != nil || got != canonical {
		t.Fatalf("could not resolve the advertised workspace: %v %v", got, err)
	}
	if _, err := w.resolveManagedProject(ctx, cfg, "restricted"); err == nil {
		t.Fatal("observe-only configuration accepted a new task")
	}
	cfg.ObserveAllAgentSessions = false
	if _, err := w.resolveManagedProject(ctx, cfg, recent[0].ID); err == nil {
		t.Fatal("workspace could still be resolved after session sharing was removed")
	}
}

func TestRecentWorkspacesSkipAutomaticWorkBuddyDirectories(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "Documents", "WorkBuddy")
	if isRecentProject(filepath.Join(parent, "2026-11-16-18-10-54"), home, nil) {
		t.Fatal("the WorkBuddy session directory was advertised as a project")
	}
	if !isRecentProject(filepath.Join(parent, "delivery-service"), home, nil) {
		t.Fatal("a named project in the WorkBuddy folder was excluded")
	}
}
