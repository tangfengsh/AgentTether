package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

// Hub-created directories are kept beside the default workspace. The display
// name is never used as a filesystem path.
func projectDirectory(configPath, device, id string, create bool) (string, error) {
	if !protocol.ValidDeviceID(device) || !protocol.ValidCreatedProjectID(id) {
		return "", errors.New("invalid project directory identity")
	}
	parent, err := filepath.Abs(filepath.Dir(configPath))
	if err != nil {
		return "", err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", err
	}
	defer root.Close()
	base := "hub-projects"
	deviceDir := filepath.Join(base, "device-"+device)
	relative := filepath.Join(deviceDir, id)
	for _, dir := range []string{base, deviceDir, relative} {
		if create {
			if err := root.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
		info, err := root.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errors.New("project path is not a real directory")
		}
	}
	path := filepath.Join(parent, relative)
	canonical, err := canonicalRoot(path)
	if err != nil {
		return "", err
	}
	if canonical != path {
		return "", errors.New("project directory resolves outside its expected location")
	}
	return path, nil
}

func (w *taskWorker) advertisedProjects(ctx context.Context, cfg Config) ([]protocol.Project, error) {
	projects := cfg.advertisedProjects(w.path)
	for i := range projects {
		if projects[i].ID == protocol.DefaultWorkspaceID {
			projects[i].CanCreateProjects = true
			projects[i].CanBrowseFolders = true
			projects[i].FolderRoots = computerFolderRoots()
		}
		if _, configured := cfg.workspace(projects[i].ID); configured && !projects[i].ObserveOnly {
			projects[i].CanUseAsSource = true
		}
	}
	rows, err := w.outbox.db.QueryContext(ctx, `SELECT p.id,p.name,COALESCE(s.source_id,''),COALESCE(s.root,'')`+managedProjectTables+
		` WHERE p.device_id=? ORDER BY p.rowid`, cfg.DeviceID)
	if err != nil {
		return nil, err
	}
	capacity := 64 - len(cfg.Projects)
	for capacity > 0 && rows.Next() {
		var project storedProject
		if err := rows.Scan(&project.ID, &project.Name, &project.sourceKey, &project.sourceRoot); err != nil {
			rows.Close()
			return nil, err
		}
		if slices.ContainsFunc(cfg.Projects, func(p Workspace) bool { return strings.EqualFold(p.ID, project.ID) }) {
			continue
		}
		if root, err := project.directory(w.path, cfg); err == nil {
			if project.sourceKey != "" {
				project.Location = workspaceLocation(root)
			}
			projects = append(projects, project.Project)
			capacity--
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if capacity > 0 {
		recent, err := recentWorkspaces(ctx, w.outbox.db, cfg)
		if err != nil {
			return nil, err
		}
		for _, project := range recent[:min(len(recent), capacity)] {
			projects = append(projects, project.Project)
		}
	}
	return projects, nil
}

func (w *taskWorker) resolveManagedProject(ctx context.Context, cfg Config, id string) (string, error) {
	if id == protocol.DefaultWorkspaceID {
		return defaultWorkspace(w.path)
	}
	if _, configured := cfg.workspace(id); configured || !protocol.ValidCreatedProjectID(id) {
		return resolveProjectSource(ctx, w.outbox.db, cfg, id)
	}
	project := storedProject{Project: protocol.Project{ID: id}}
	if err := w.outbox.db.QueryRowContext(ctx, managedProjectByID, cfg.DeviceID, id).
		Scan(&project.Name, &project.sourceKey, &project.sourceRoot); err != nil {
		return "", err
	}
	return project.directory(w.path, cfg)
}

const managedProjectTables = ` FROM hub_projects p LEFT JOIN hub_project_sources s
	ON s.device_id=p.device_id AND s.project_id=p.id`
const managedProjectByID = `SELECT p.name,COALESCE(s.source_id,''),COALESCE(s.root,'')` + managedProjectTables + ` WHERE p.device_id=? AND p.id=?`

type storedProject struct {
	protocol.Project
	sourceKey, sourceRoot string
}

func (p storedProject) directory(configPath string, cfg Config) (string, error) {
	if p.sourceKey == "" {
		return projectDirectory(configPath, cfg.DeviceID, p.ID, false)
	}
	sourceID, relative, _ := strings.Cut(p.sourceKey, "/")
	if protocol.IsComputerFolderSource(sourceID) {
		if root, err := computerFolderRoot(cfg, sourceID); err == nil && root == p.sourceRoot {
			return resolveFolderForProject(cfg, sourceID, root, relative)
		}
		return "", errors.New("源文件夹已不可用或授权已变更")
	}
	if _, configured := cfg.workspace(sourceID); configured {
		if root, err := cfg.ResolveProject(sourceID); err == nil && root == p.sourceRoot {
			return projectSourceDirectory(cfg, root, relative)
		}
	} else if cfg.ObserveAllAgentSessions && cfg.ObserveSince > 0 && protocol.ValidRecentProjectID(sourceID) {
		root, err := canonicalRoot(p.sourceRoot)
		if err == nil && root == p.sourceRoot && recentWorkspaceID(cfg.DeviceID, root) == sourceID &&
			isRecentProject(root, recentHome(), cfg.Projects) {
			return projectSourceDirectory(cfg, root, relative)
		}
	}
	return "", errors.New("源文件夹已不可用或授权已变更")
}

func resolveFolderForProject(cfg Config, id, root, relative string) (string, error) {
	directory, err := projectSourceDirectory(cfg, root, relative)
	if err != nil {
		return "", err
	}
	if message := computerFolderSelectionError(cfg, id, directory); message != "" {
		return "", errors.New(message)
	}
	return directory, nil
}

type workspaceReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func resolveProjectSource(ctx context.Context, reader workspaceReader, cfg Config, id string) (string, error) {
	if _, configured := cfg.workspace(id); configured || !protocol.ValidRecentProjectID(id) {
		return cfg.ResolveProject(id)
	}
	recent, err := recentWorkspaces(ctx, reader, cfg)
	if err != nil {
		return "", err
	}
	for _, project := range recent {
		if project.ID == id {
			return project.resolveRoot()
		}
	}
	return "", errors.New("the recently used project is no longer available")
}

func workspaceLocation(root string) string {
	return transcriptTitle(filepath.Base(filepath.Dir(root)) + " / " + filepath.Base(root))
}

func recentWorkspaces(ctx context.Context, reader workspaceReader, cfg Config) ([]Workspace, error) {
	if !cfg.ObserveAllAgentSessions || cfg.ObserveSince == 0 {
		return nil, nil
	}
	rows, err := reader.QueryContext(ctx, `SELECT cwd FROM observation_cursor WHERE cwd<>''
		GROUP BY cwd ORDER BY MAX(updated_at) DESC,cwd LIMIT 96`)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return nil, err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	var result []Workspace
	seen := make(map[string]bool)
	home := recentHome()
	for _, path := range paths {
		root, err := canonicalRoot(path)
		if err != nil || !isRecentProject(root, home, cfg.Projects) {
			continue
		}
		name := observedWorkspace(root)
		if name == "" {
			continue
		}
		id := recentWorkspaceID(cfg.DeviceID, root)
		if seen[id] {
			continue
		}
		seen[id] = true
		result = append(result, Workspace{Root: root, Project: protocol.Project{
			ID: id, Name: name, Recent: true, Location: workspaceLocation(root), CanUseAsSource: true,
		}})
		if len(result) == 12 {
			break
		}
	}
	return result, nil
}

func recentWorkspaceID(device, root string) string {
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	hash := sha256.Sum256([]byte(device + "\x00" + root))
	return "recent-" + protocol.Encode(hash[:])
}

func recentHome() string {
	home, _ := os.UserHomeDir()
	root, _ := canonicalRoot(home)
	return root
}

func isRecentProject(root, home string, configured []Workspace) bool {
	for _, project := range configured {
		// A discovered directory must not bypass an explicit local project grant.
		if withinProject(project.Root, root) || withinProject(root, project.Root) {
			return false
		}
	}
	if home != "" && withinProject(home, root) {
		if strings.EqualFold(filepath.Base(filepath.Dir(root)), "WorkBuddy") {
			if _, err := time.Parse("2006-01-02-15-04-05", filepath.Base(root)); err == nil {
				return false
			}
		}
		path, _ := filepath.Rel(home, root)
		top, _, nested := strings.Cut(path, string(filepath.Separator))
		if strings.HasPrefix(top, ".") || strings.EqualFold(top, "Library") || strings.EqualFold(top, "AppData") {
			return false
		}
		if !nested && slices.Contains([]string{"desktop", "documents", "downloads"}, strings.ToLower(top)) {
			return false
		}
		return true
	}
	// Outside the home directory, only advertise an observed repository or
	// worktree, rather than widening dispatch to a system or shared folder.
	info, err := os.Lstat(filepath.Join(root, ".git"))
	return err == nil && (info.IsDir() || info.Mode().IsRegular())
}

func withinProject(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (w *taskWorker) createProject(request protocol.ProjectCreation) {
	project := request.Project
	if !protocol.ValidID(request.ID) || !protocol.ValidCreatedProjectID(project.ID) || !protocol.ValidName(project.Name) ||
		request.ExpiresAt <= time.Now().UnixMilli() {
		return
	}
	result := protocol.Event{Kind: protocol.ProjectCreatedEvent, ControlID: request.ID, ProjectID: project.ID}
	if err := w.persistProject(request, result); err != nil {
		log.Printf("create project %s: %v", project.ID, err)
		result.Text = err.Error()
		if err := w.outbox.append(w.ctx, result); err != nil {
			log.Printf("persist project creation failure: %v", err)
		}
	}
	w.notify()
}

func (w *taskWorker) persistProject(request protocol.ProjectCreation, result protocol.Event) error {
	if request.SourcePath != "" && request.SourceProjectID == "" {
		return errors.New("请选择执行电脑上可用的源文件夹")
	}
	cfg, err := w.loadConfig()
	if err != nil {
		return errors.New("本机 Worker 配置暂不可用")
	}
	project := request.Project
	if slices.ContainsFunc(cfg.Projects, func(p Workspace) bool { return strings.EqualFold(p.ID, project.ID) }) {
		return errors.New("项目 ID 与本机已授权的项目冲突")
	}
	tx, err := w.outbox.db.BeginTx(w.ctx, nil)
	if err != nil {
		return errors.New("本机项目记录暂不可用")
	}
	defer tx.Rollback()
	stored := storedProject{Project: protocol.Project{ID: project.ID}}
	sourceKey := request.SourceKey()
	err = tx.QueryRowContext(w.ctx, managedProjectByID, cfg.DeviceID, project.ID).Scan(&stored.Name, &stored.sourceKey, &stored.sourceRoot)
	if errors.Is(err, sql.ErrNoRows) {
		var count int
		if err := tx.QueryRowContext(w.ctx, "SELECT COUNT(*) FROM hub_projects WHERE device_id=?", cfg.DeviceID).Scan(&count); err != nil {
			return errors.New("本机项目记录暂不可用")
		}
		if count+len(cfg.Projects) >= 64 {
			return errors.New("这台电脑已达到 64 个项目的上限")
		}
		var sourceRoot string
		if request.SourceProjectID != "" {
			sourceRoot, err = resolveProjectFolderSource(w.ctx, tx, cfg, request.SourceProjectID)
			if err != nil {
				return errors.New("执行电脑上的源文件夹已不可用，请重新选择")
			}
			if _, err := resolveFolderForProject(cfg, request.SourceProjectID, sourceRoot, request.SourcePath); err != nil {
				return err
			}
		} else if _, err := projectDirectory(w.path, cfg.DeviceID, project.ID, true); err != nil {
			return errors.New("电脑无法在 Worker 工作区创建空白项目")
		}
		if _, err := tx.ExecContext(w.ctx, "INSERT INTO hub_projects(device_id,id,name) VALUES(?,?,?)", cfg.DeviceID, project.ID, project.Name); err != nil {
			return errors.New("电脑未能保存项目记录")
		}
		if sourceRoot != "" {
			if _, err := tx.ExecContext(w.ctx, `INSERT INTO hub_project_sources(device_id,project_id,source_id,root) VALUES(?,?,?,?)`,
				cfg.DeviceID, project.ID, sourceKey, sourceRoot); err != nil {
				return errors.New("电脑未能保存源文件夹")
			}
		}
	} else {
		if err != nil || stored.Name != project.Name || stored.sourceKey != sourceKey {
			return errors.New("电脑无法确认已有项目")
		}
		if _, err := stored.directory(w.path, cfg); err != nil {
			return errors.New("该项目的目录已不可用")
		}
	}
	result.Success = true
	event, body, err := prepareEvent(result)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(w.ctx, "INSERT INTO outbox(id,body) VALUES(?,?)", event.ID, string(body)); err != nil {
		return errors.New("电脑未能保存项目创建回执")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("电脑未能提交项目记录")
	}
	return nil
}
