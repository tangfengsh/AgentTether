package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agenttether/internal/protocol"
)

func computerFolderRoots() []protocol.ProjectFolderRoot {
	var roots []protocol.ProjectFolderRoot
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		roots = append(roots, protocol.ProjectFolderRoot{ID: protocol.ComputerHomeFolder, Name: "个人文件夹", Location: home})
	}
	return append(roots, computerVolumes()...)
}

func computerFolderRoot(cfg Config, id string) (string, error) {
	for _, place := range computerFolderRoots() {
		if place.ID != id {
			continue
		}
		root, err := canonicalDirectory(place.Location)
		if err != nil {
			break
		}
		if observationOnlyDirectory(cfg, root) {
			return "", errors.New("这个文件夹只授权查看会话")
		}
		return root, nil
	}
	return "", errors.New("这台电脑上的磁盘或个人文件夹暂不可用")
}

func resolveProjectFolderSource(ctx context.Context, db workspaceReader, cfg Config, id string) (string, error) {
	if protocol.IsComputerFolderSource(id) {
		return computerFolderRoot(cfg, id)
	}
	return resolveProjectSource(ctx, db, cfg, id)
}

func computerFolderSelectionError(cfg Config, id, directory string) string {
	if !protocol.IsComputerFolderSource(id) {
		return ""
	}
	if filepath.Dir(directory) == directory {
		return "请选择磁盘中的一个文件夹"
	}
	if slices.ContainsFunc(cfg.Projects, func(project Workspace) bool {
		return project.ObserveOnly && folderContains(directory, project.Root)
	}) {
		return "此目录包含只授权查看会话的工作区，请选择具体文件夹"
	}
	return ""
}

func projectSourceDirectory(cfg Config, root, relative string) (string, error) {
	if relative == "" {
		return root, nil
	}
	local, err := filepath.Localize(relative)
	if err != nil || !protocol.ValidProjectFolderPath(relative) {
		return "", errors.New("请选择执行电脑上可用的源文件夹")
	}
	expected := filepath.Join(root, local)
	directory, err := canonicalRoot(expected)
	if err != nil || directory != expected || !withinProject(root, directory) {
		return "", errors.New("源文件夹已移动或不可用，请重新选择")
	}
	if observationOnlyDirectory(cfg, directory) {
		return "", errors.New("这个文件夹只授权查看会话")
	}
	return directory, nil
}

func observationOnlyDirectory(cfg Config, directory string) bool {
	return slices.ContainsFunc(cfg.Projects, func(project Workspace) bool {
		return project.ObserveOnly && folderContains(project.Root, directory)
	})
}

// Some filesystems expose the same directory with more than one spelling or mount path.
func folderContains(root, path string) bool {
	if withinProject(root, path) {
		return true
	}
	anchor, err := os.Stat(root)
	if err != nil {
		return false
	}
	for {
		candidate, err := os.Stat(path)
		if err == nil && os.SameFile(anchor, candidate) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

func (w *taskWorker) readProjectFolders(request protocol.ProjectFolderRead) protocol.ProjectFolderPage {
	result, err := w.projectFolderPage(request)
	result.ID = request.ID
	if err != nil {
		result.Error = err.Error()
	}
	return result
}

func (w *taskWorker) projectFolderPage(request protocol.ProjectFolderRead) (protocol.ProjectFolderPage, error) {
	var page protocol.ProjectFolderPage
	if !protocol.ValidID(request.ID) || !protocol.ValidProjectSourceID(request.SourceID) || !protocol.ValidProjectFolderPath(request.Path) ||
		(request.After != "" && !protocol.ValidProjectFolderName(request.After)) {
		return page, errors.New("文件夹选择已失效，请重新选择")
	}
	cfg, err := w.loadConfig()
	if err != nil {
		return page, errors.New("本机 Worker 配置暂不可用")
	}
	sourceRoot, err := resolveProjectFolderSource(w.ctx, w.outbox.db, cfg, request.SourceID)
	if err != nil {
		return page, errors.New("执行电脑上的源文件夹已不可用，请重新选择")
	}
	directory, err := projectSourceDirectory(cfg, sourceRoot, request.Path)
	if err != nil {
		return page, err
	}
	root, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return page, errors.New("电脑无法打开源文件夹")
	}
	defer root.Close()
	local, err := filepath.Rel(sourceRoot, directory)
	if err != nil {
		return page, errors.New("源文件夹已不可用，请重新选择")
	}
	folder, err := root.Open(local)
	if err != nil {
		return page, errors.New("电脑无法打开这个文件夹")
	}
	defer folder.Close()
	entries, err := folder.ReadDir(-1)
	if err != nil {
		return page, errors.New("电脑无法读取这个文件夹")
	}
	if _, err := projectSourceDirectory(cfg, sourceRoot, request.Path); err != nil {
		return page, err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	page.SelectionError = computerFolderSelectionError(cfg, request.SourceID, directory)
	page.Folders = make([]string, 0, min(len(entries), protocol.ProjectFolderPageSize))
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name <= request.After || !protocol.ValidProjectFolderName(name) ||
			observationOnlyDirectory(cfg, filepath.Join(directory, name)) {
			continue
		}
		if len(page.Folders) == protocol.ProjectFolderPageSize {
			page.More = true
			break
		}
		page.Folders = append(page.Folders, name)
	}
	return page, nil
}
