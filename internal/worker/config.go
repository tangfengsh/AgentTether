package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agenttether/internal/protocol"
)

type Workspace struct {
	protocol.Project
	Terminal        bool   `json:"terminal,omitempty"`
	Root            string `json:"root"`
	IncludeExisting bool   `json:"includeExisting,omitempty"`
}

type Config struct {
	Hub                     string      `json:"hub"`
	HubCertificate          string      `json:"hubCertificate,omitempty"`
	DeviceID                string      `json:"deviceId"`
	Projects                []Workspace `json:"projects"`
	CodexBinary             string      `json:"codexBinary,omitempty"`
	CodexHome               string      `json:"codexHome,omitempty"`
	ObserveSince            int64       `json:"observeSince,omitempty"`
	ObserveAllAgentSessions bool        `json:"observeAllAgentSessions,omitempty"`
	LocalReports            []string    `json:"localReports,omitempty"`
	SkillDirectory          string      `json:"skillDirectory,omitempty"`
	SuggestedSkillDirectory string      `json:"suggestedSkillDirectory,omitempty"`
	SkillGeneration         string      `json:"skillGeneration,omitempty"`
}

func ConfigPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "AgentTether", "worker.json"), nil
}

func Load(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	origin, err := protocol.Origin(cfg.Hub)
	if err != nil || origin != cfg.Hub || !protocol.ValidDeviceID(cfg.DeviceID) || (cfg.CodexHome != "" && !filepath.IsAbs(cfg.CodexHome)) {
		return cfg, errors.New("invalid worker identity configuration")
	}
	return cfg, nil
}

func Save(path string, cfg Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".worker-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func canonicalRoot(root string) (string, error) {
	path, err := canonicalDirectory(root)
	if err != nil {
		return "", err
	}
	if filepath.Dir(path) == path {
		return "", errors.New("a filesystem root cannot be authorized as a project")
	}
	return path, nil
}

func canonicalDirectory(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", errors.New("project path must be absolute")
	}
	path, err := filepath.EvalSymlinks(filepath.Clean(root))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("project path must be a directory")
	}
	return path, nil
}

func (c *Config) AddProject(id, name, root string) error {
	return c.addProject(Workspace{Project: protocol.Project{ID: id, Name: name}, Root: root})
}

func (c *Config) AddObservedProject(id, name, root string, includeExisting bool) error {
	return c.addProject(Workspace{
		Project: protocol.Project{ID: id, Name: name, ObserveOnly: true},
		Root:    root, IncludeExisting: includeExisting,
	})
}

func (c *Config) addProject(project Workspace) error {
	if !protocol.ValidID(project.ID) || !protocol.ValidName(project.Name) {
		return errors.New("invalid project ID or name")
	}
	for _, item := range c.Projects {
		if strings.EqualFold(item.ID, project.ID) {
			return fmt.Errorf("project %q already exists; remove it before replacing its authorization", project.ID)
		}
	}
	if len(c.Projects) >= 64 {
		return errors.New("at most 64 projects may be authorized")
	}
	path, err := canonicalRoot(project.Root)
	if err != nil {
		return err
	}
	project.Root = path
	c.Projects = append(c.Projects, project)
	return nil
}

func (c *Config) RemoveProject(id string) bool {
	for i, p := range c.Projects {
		if p.ID == id {
			c.Projects = append(c.Projects[:i], c.Projects[i+1:]...)
			return true
		}
	}
	return false
}

func (c *Config) AllowCodexReply(projectID, threadID string, allow bool) error {
	if !protocol.ValidID(threadID) {
		return errors.New("invalid native Codex thread ID")
	}
	for i := range c.Projects {
		p := &c.Projects[i]
		if p.ID != projectID {
			continue
		}
		if allow {
			if _, err := p.resolveRoot(); err != nil {
				return err
			}
			p.BlockedCodexThreads = slices.DeleteFunc(p.BlockedCodexThreads, func(id string) bool { return id == threadID })
			return nil
		}
		if !slices.Contains(p.BlockedCodexThreads, threadID) {
			if len(p.BlockedCodexThreads) >= 64 {
				return errors.New("at most 64 threads can be blocked per project")
			}
			p.BlockedCodexThreads = append(p.BlockedCodexThreads, threadID)
		}
		p.CodexThreads = slices.DeleteFunc(p.CodexThreads, func(id string) bool { return id == threadID })
		return nil
	}
	return errors.New("project is not authorized on this computer")
}

func (c Config) workspace(id string) (Workspace, bool) {
	for _, p := range c.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Workspace{}, false
}

func (p Workspace) resolveRoot() (string, error) {
	root, err := canonicalRoot(p.Root)
	if err != nil {
		return "", err
	}
	if root != p.Root {
		return "", errors.New("authorized project path now resolves elsewhere")
	}
	return root, nil
}

// ResolveProject authorizes executing a managed task on this computer.
func (c Config) ResolveProject(id string) (string, error) {
	p, ok := c.workspace(id)
	if !ok || p.ObserveOnly {
		return "", errors.New("project is not authorized for dispatch on this computer")
	}
	return p.resolveRoot()
}

func defaultWorkspace(configPath string) (string, error) {
	return resolveDefaultWorkspace(configPath, true)
}

func resolveDefaultWorkspace(configPath string, create bool) (string, error) {
	parent, err := filepath.Abs(filepath.Dir(configPath))
	if err != nil {
		return "", err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	path := filepath.Join(parent, "workspace")
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	root, err := canonicalRoot(path)
	if err != nil {
		return "", err
	}
	if root != path {
		return "", errors.New("default workspace resolves outside its expected directory")
	}
	return root, nil
}

func (c Config) advertisedProjects(configPath string) []protocol.Project {
	projects := c.availableProjects()
	if _, err := defaultWorkspace(configPath); err == nil {
		projects = append(projects, protocol.Project{ID: protocol.DefaultWorkspaceID, Name: "独立工作区"})
	}
	return projects
}

func (c Config) sharesObservation(e protocol.Event) bool {
	p, ok := c.workspace(e.ProjectID)
	if c.ObserveSince == 0 {
		return false
	}
	if e.Agent != "" && e.Agent != protocol.AgentCodex && !c.ObserveAllAgentSessions {
		return false
	}
	if c.ObserveAllAgentSessions && (ok || e.ProjectID == protocol.AllAgentSessionsID) {
		return true
	}
	if !ok {
		return false
	}
	if e.CreatedAt >= c.ObserveSince {
		return true
	}
	if p.IncludeExisting {
		switch e.Kind {
		case "session_started", "running", "tool", "turn_completed", "interrupted", "user_message":
			return true
		}
	}
	return false
}

func (c Config) availableProjects() []protocol.Project {
	projects := make([]protocol.Project, 0, len(c.Projects)+1)
	var textReplyAgents []string
	if c.ObserveSince > 0 && c.ObserveAllAgentSessions {
		textReplyAgents = availableTextReplyAgents()
	}
	for _, p := range c.Projects {
		if root, err := p.resolveRoot(); err == nil {
			p.Location = workspaceLocation(root)
			p.CodexReplies = c.ObserveSince > 0
			p.TextReplyAgents = textReplyAgents
			if p.CodexReplies {
				p.SessionActions = []string{protocol.StopTurn}
			}
			if !p.CodexReplies {
				p.CodexThreads = nil
			}
			projects = append(projects, p.Project)
		}
	}
	if c.ObserveSince > 0 && c.ObserveAllAgentSessions {
		projects = append(projects, protocol.Project{
			ID: protocol.AllAgentSessionsID, Name: "全部 Agent 会话", ObserveOnly: true, CodexReplies: true, TextReplyAgents: textReplyAgents, SessionActions: []string{protocol.StopTurn},
		})
	}
	return projects
}
