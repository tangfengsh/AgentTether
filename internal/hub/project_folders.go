package hub

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"agenttether/internal/protocol"
)

type queuedProjectFolderRead struct {
	request protocol.ProjectFolderRead
	result  chan protocol.ProjectFolderPage
}

// EnableComputerFolders allows this Hub's signed-in clients to add a project
// from the folders visible to an enrolled Worker's account. Call at startup.
func (s *Server) EnableComputerFolders() {
	s.computerFolders = true
}

func validProjectFolderRoots(p protocol.Project) bool {
	if len(p.FolderRoots) == 0 {
		return true
	}
	if p.ID != protocol.DefaultWorkspaceID || !p.CanBrowseFolders || len(p.FolderRoots) > 27 {
		return false
	}
	seen := make(map[string]bool, len(p.FolderRoots))
	for _, root := range p.FolderRoots {
		if !protocol.IsComputerFolderSource(root.ID) || seen[root.ID] || !protocol.ValidName(root.Name) ||
			root.Location == "" || len(root.Location) > 4096 || strings.IndexFunc(root.Location, unicode.IsControl) != -1 {
			return false
		}
		seen[root.ID] = true
	}
	return true
}

func (s *Server) projectFolders(w http.ResponseWriter, r *http.Request) {
	device := r.PathValue("device")
	query := r.URL.Query()
	request := protocol.ProjectFolderRead{ID: "folders-" + protocol.Token(), SourceID: query.Get("source"),
		Path: query.Get("path"), After: query.Get("after")}
	if !protocol.ValidDeviceID(device) || !protocol.ValidProjectSourceID(request.SourceID) || !protocol.ValidProjectFolderPath(request.Path) ||
		(request.After != "" && !protocol.ValidProjectFolderName(request.After)) {
		fail(w, http.StatusBadRequest, "请选择执行电脑上可用的源文件夹")
		return
	}
	pending := s.queueProjectFolderRead(w, r, device, request)
	if pending == nil {
		return
	}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.projectFolderReads[device] == pending {
			delete(s.projectFolderReads, device)
		}
	}()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case page := <-pending.result:
		if page.Error != "" {
			fail(w, http.StatusConflict, page.Error)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		write(w, http.StatusOK, page)
	case <-timer.C:
		fail(w, http.StatusGatewayTimeout, "等待电脑读取文件夹超时，请重试")
	case <-r.Context().Done():
	}
}

func (s *Server) queueProjectFolderRead(w http.ResponseWriter, r *http.Request, device string, request protocol.ProjectFolderRead) *queuedProjectFolderRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	var browse, source bool
	err := s.db.QueryRowContext(r.Context(), "SELECT "+projectFolderGrant+","+s.projectFolderSourceGrant("?1")+
		" FROM devices d WHERE d.id=?2 AND d.revoked=0", request.SourceID, device).Scan(&browse, &source)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "电脑不存在或已撤销")
	case err != nil:
		internalError(w, err)
	case s.online[device] == nil:
		fail(w, http.StatusConflict, "电脑上线后可以浏览文件夹")
	case !browse:
		fail(w, http.StatusConflict, "更新这台电脑的 Worker 后可以浏览子文件夹")
	case !source:
		fail(w, http.StatusConflict, "执行电脑上的源文件夹已不可用，请重新选择")
	case s.projectFolderReads[device] != nil:
		fail(w, http.StatusTooManyRequests, "这台电脑正在读取文件夹，请重试")
	default:
		pending := &queuedProjectFolderRead{request: request, result: make(chan protocol.ProjectFolderPage, 1)}
		s.projectFolderReads[device] = pending
		return pending
	}
	return nil
}

// Called with the authenticated Worker connection and the Hub mutex held.
func (s *Server) syncProjectFolders(device string, msg protocol.Message) *protocol.ProjectFolderRead {
	pending := s.projectFolderReads[device]
	if pending == nil {
		return nil
	}
	if page := msg.ProjectFolders; page != nil && page.ID == pending.request.ID {
		delete(s.projectFolderReads, device)
		if !validProjectFolderPage(pending.request, page) {
			page = &protocol.ProjectFolderPage{Error: "电脑返回的文件夹列表不可用，请重试"}
		}
		pending.result <- *page
		return nil
	}
	if msg.PollProjectFolders {
		return &pending.request
	}
	return nil
}

func validProjectFolderPage(request protocol.ProjectFolderRead, page *protocol.ProjectFolderPage) bool {
	if page.Error != "" {
		return len(page.Error) <= 250 && len(page.Folders) == 0 && !page.More && page.SelectionError == ""
	}
	if len(page.SelectionError) > 250 || page.Folders == nil || len(page.Folders) > protocol.ProjectFolderPageSize || (page.More && len(page.Folders) == 0) {
		return false
	}
	previous := request.After
	for _, name := range page.Folders {
		if !protocol.ValidProjectFolderName(name) || name <= previous {
			return false
		}
		previous = name
	}
	return true
}
