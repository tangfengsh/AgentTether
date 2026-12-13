package worker

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"agenttether/internal/agentprocess"
	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

// Inspect only local Codex endpoints and same-user processes. PowerShell
// classifies command lines on the Worker and returns the flags only.
const codexRuntimeProbe = `
$ErrorActionPreference = 'Stop'
$out = @{}
try {
    $pkg = Get-AppxPackage -Name OpenAI.Codex -ErrorAction Stop | Select-Object -First 1
    if ($pkg) { $out.desktopVersion = $pkg.Version.ToString() }
} catch {}
try {
    $owner = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $rows = Get-CimInstance Win32_Process -Filter "Name = 'codex.exe' OR Name = 'ChatGPT.exe'"
    foreach ($row in $rows) {
        try { $identity = Invoke-CimMethod -InputObject $row -MethodName GetOwnerSid } catch { continue }
        if ($identity.Sid -ne $owner) { continue }
        $line = [string]$row.CommandLine
        if ($line -match '(?i)\sapp-server(?:\s|$)') {
            if ($line -match '(?i)\s--listen(?:=|\s+)"?unix://') { $out.unixServer = $true }
            elseif ($line -match '(?i)\s--listen(?:=|\s+)"?wss?://') {
                if ($row.ParentProcessId -ne [int]$env:AGENTTETHER_CODEX_PROBE_PARENT) { $out.otherServer = $true }
            }
            elseif ($line -notmatch '(?i)\sapp-server\s+(?:proxy|daemon)(?:\s|$)') {
                $out.privateServer = $true
            }
        }
        elseif ($row.ExecutablePath -match '(?i)\\(?:OpenAI\.Codex|OpenAI\.ChatGPT)_[^\\]+\\') {
            $out.desktopRunning = $true
        }
    }
    $out.processesRead = $true
} catch {}
try {
    foreach ($pipe in [IO.Directory]::GetFiles('\\.\pipe\')) {
        $name = $pipe.Substring('\\.\pipe\'.Length)
        if ($name -ieq 'codex-ipc') { $out.desktopPipe = $true }
        elseif ($name -ieq 'LOCAL\codex-ipc') { $out.localPipe = $true }
        elseif ($name -match '(?i)(?:^|\\)codex-(?:ipc|desktop|app-server)(?:-|\\|$)') {
            $out.otherCodexPipe = $true
        }
    }
    $out.pipesRead = $true
} catch {}
$out | ConvertTo-Json -Compress
`

func inspectCodexRuntime(ctx context.Context, configured, home string) *protocol.CodexRuntime {
	info := &protocol.CodexRuntime{}
	systemRoot := os.Getenv("SystemRoot")
	if filepath.IsAbs(systemRoot) {
		probe, cancel := context.WithTimeout(ctx, 18*time.Second)
		powershell := filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		var script []byte
		for _, char := range utf16.Encode([]rune(codexRuntimeProbe)) {
			script = binary.LittleEndian.AppendUint16(script, char)
		}
		cmd := exec.CommandContext(probe, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(script))
		cmd.Env = append(cmd.Environ(), "AGENTTETHER_CODEX_PROBE_PARENT="+strconv.Itoa(os.Getpid()))
		agentprocess.Prepare(cmd)
		if body, err := cmd.Output(); err == nil {
			_ = json.Unmarshal(body, info)
		}
		cancel()
	}
	if !protocol.ValidCodexDesktopVersion(info.DesktopVersion) {
		info.DesktopVersion = ""
	}
	_, err := os.Lstat(desktopSocket(home))
	info.ControlSocket = err == nil
	if info.DesktopRunning {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		info.AppToolsPipe, info.AppToolsReady, info.AppToolsModel = codex.DesktopAppTools(probe)
		cancel()
		probe, cancel = context.WithTimeout(ctx, 6*time.Second)
		info.DesktopWindow = codex.DesktopWindowState(probe)
		cancel()
	}
	binary, err := codex.BinaryPath(configured)
	if err != nil {
		return info
	}
	versionCtx, stopVersion := context.WithTimeout(ctx, 2*time.Second)
	version := exec.CommandContext(versionCtx, binary, "--version")
	agentprocess.Prepare(version)
	if body, err := version.Output(); err == nil {
		value, found := strings.CutPrefix(strings.TrimSpace(string(body)), "codex-cli ")
		if found && protocol.ValidReleaseVersion(value) {
			info.CliVersion = value
		}
	}
	stopVersion()
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, binary, "app-server", "daemon", "version")
	cmd.Env = append(cmd.Environ(), "CODEX_HOME="+home)
	agentprocess.Prepare(cmd)
	if body, err := cmd.Output(); err == nil {
		var result struct {
			Status           string
			CliVersion       string
			AppServerVersion string
		}
		if json.Unmarshal(body, &result) == nil {
			info.DaemonReady = result.Status == "running"
			if protocol.ValidReleaseVersion(result.CliVersion) {
				info.CliVersion = result.CliVersion
			}
			if protocol.ValidReleaseVersion(result.AppServerVersion) {
				info.DaemonVersion = result.AppServerVersion
			}
		}
	}
	return info
}
