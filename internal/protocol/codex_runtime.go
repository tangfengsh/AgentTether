package protocol

import "regexp"

var desktopVersionPattern = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,8}){3}$`)

// CodexRuntime describes local reply connectivity without reporting process
// arguments, filesystem paths, credentials, or conversation contents.
type CodexRuntime struct {
	DesktopVersion string `json:"desktopVersion,omitempty"`
	CliVersion     string `json:"cliVersion,omitempty"`
	DaemonVersion  string `json:"daemonVersion,omitempty"`
	ProcessesRead  bool   `json:"processesRead,omitempty"`
	DesktopRunning bool   `json:"desktopRunning,omitempty"`
	PrivateServer  bool   `json:"privateServer,omitempty"`
	UnixServer     bool   `json:"unixServer,omitempty"`
	OtherServer    bool   `json:"otherServer,omitempty"`
	PipesRead      bool   `json:"pipesRead,omitempty"`
	DesktopPipe    bool   `json:"desktopPipe,omitempty"`
	LocalPipe      bool   `json:"localPipe,omitempty"`
	OtherCodexPipe bool   `json:"otherCodexPipe,omitempty"`
	AppToolsPipe   bool   `json:"appToolsPipe,omitempty"`
	AppToolsReady  bool   `json:"appToolsReady,omitempty"`
	AppToolsModel  bool   `json:"appToolsModel,omitempty"`
	DesktopWindow  string `json:"desktopWindow,omitempty"`
	ControlSocket  bool   `json:"controlSocket,omitempty"`
	DaemonReady    bool   `json:"daemonReady,omitempty"`
}

func ValidCodexDesktopVersion(version string) bool {
	return desktopVersionPattern.MatchString(version)
}

func (r CodexRuntime) Valid() bool {
	switch r.DesktopWindow {
	case "", "unavailable", "accessible", "other-session", "no-window", "no-document", "no-desktop-process":
	default:
		return false
	}
	if r.DesktopVersion != "" && !ValidCodexDesktopVersion(r.DesktopVersion) {
		return false
	}
	for _, version := range []string{r.CliVersion, r.DaemonVersion} {
		if version != "" && !ValidReleaseVersion(version) {
			return false
		}
	}
	return true
}
