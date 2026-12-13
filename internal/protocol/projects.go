package protocol

import (
	"io/fs"
	"strings"
	"unicode"
)

const ProjectCreatedEvent = "project_creation_result"

type ProjectCreation struct {
	ID              string  `json:"id"`
	Project         Project `json:"project"`
	SourceProjectID string  `json:"sourceProjectId,omitempty"`
	SourcePath      string  `json:"sourcePath,omitempty"`
	ExpiresAt       int64   `json:"expiresAt"`
}

// SourceKey keeps existing project grants readable and makes a child-folder grant
// distinct from its parent in the stored request.
func (p ProjectCreation) SourceKey() string {
	if p.SourcePath == "" {
		return p.SourceProjectID
	}
	return p.SourceProjectID + "/" + p.SourcePath
}

func (p *ProjectCreation) SetSourceKey(key string) {
	p.SourceProjectID, p.SourcePath, _ = strings.Cut(key, "/")
}

const ProjectFolderPageSize = 80

const (
	ComputerHomeFolder  = "_folder_home"
	ComputerDiskFolder  = "_folder_disk"
	ComputerDrivePrefix = "_folder_drive_"
)

type ProjectFolderRoot struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
}

func IsComputerFolderSource(id string) bool {
	if id == ComputerHomeFolder || id == ComputerDiskFolder {
		return true
	}
	letter, ok := strings.CutPrefix(id, ComputerDrivePrefix)
	return ok && len(letter) == 1 && letter[0] >= 'A' && letter[0] <= 'Z'
}

func ValidProjectSourceID(id string) bool {
	return ValidID(id) || IsComputerFolderSource(id)
}

type ProjectFolderRead struct {
	ID       string `json:"id"`
	SourceID string `json:"sourceId"`
	Path     string `json:"path,omitempty"`
	After    string `json:"after,omitempty"`
}

type ProjectFolderPage struct {
	ID             string   `json:"id"`
	Folders        []string `json:"folders"`
	More           bool     `json:"more,omitempty"`
	SelectionError string   `json:"selectionError,omitempty"`
	Error          string   `json:"error,omitempty"`
}

func ValidProjectFolderName(name string) bool {
	return len(name) > 0 && len(name) <= 255 && fs.ValidPath(name) && !strings.HasPrefix(name, ".") &&
		!strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) == -1
}

func ValidProjectFolderPath(path string) bool {
	if path == "" {
		return true
	}
	if len(path) > 2048 {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if !ValidProjectFolderName(part) {
			return false
		}
	}
	return true
}

func ValidCreatedProjectID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "hub-")
	return ok && ValidDeviceID(suffix)
}

func ValidRecentProjectID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "recent-")
	return ok && ValidDeviceID(suffix)
}
