package codex

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"

	"agenttether/internal/agentprocess"
)

var findDesktopAppTools = findWindowsDesktopAppTools

var localDesktopToolPipe = regexp.MustCompile(`(?i)^\\\\\.\\pipe\\(?:LOCAL\\)?[a-z0-9_.-]{1,190}$`)

// The token in the app-server command line can be escaped by more than one
// configuration layer. Only local pipe names are returned to the Worker.
const discoverWindowsAppTools = `
$ErrorActionPreference = 'Stop'
$names = @()
try {
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $processes = Get-CimInstance Win32_Process -Filter "Name = 'codex.exe' OR Name = 'ChatGPT.exe'"
    foreach ($p in $processes) {
        $line = [string]$p.CommandLine
        $index = $line.IndexOf('CODEX_APP_TOOLS_PIPE_PATH', [StringComparison]::OrdinalIgnoreCase)
        if ($index -lt 0) { continue }
        try { $owner = Invoke-CimMethod -InputObject $p -MethodName GetOwnerSid } catch { continue }
        if ($owner.Sid -ne $sid) { continue }
        $escaped = $line.Substring($index)
        $match = [regex]::Match($escaped, '(?i)\\{2,}\.\\+pipe\\+(?:(LOCAL)\\+)?([a-z0-9_.-]{1,190})')
        if ($match.Success) {
            $scope = if ($match.Groups[1].Success) { 'LOCAL\' } else { '' }
            $names += '\\.\pipe\' + $scope + $match.Groups[2].Value
        }
    }
} catch {}
try {
    $names += [IO.Directory]::GetFiles('\\.\pipe\') | Where-Object {
        $_ -match '(?i)^\\\\\.\\pipe\\(?:LOCAL\\)?codex-(?:desktop-)?app-tools(?:[-_.]|$)'
    }
} catch {}
ConvertTo-Json -InputObject @($names | Select-Object -Unique -First 8) -Compress
`

func findWindowsDesktopAppTools(ctx context.Context) []openDesktopToolPipe {
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return nil
	}
	var script []byte
	for _, char := range utf16.Encode([]rune(discoverWindowsAppTools)) {
		script = binary.LittleEndian.AppendUint16(script, char)
	}
	powershell := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(script))
	agentprocess.Prepare(cmd)
	body, err := cmd.Output()
	if err != nil {
		return nil
	}
	var names []string
	if json.Unmarshal(body, &names) != nil {
		return nil
	}
	var pipes []openDesktopToolPipe
	for _, name := range names {
		if localDesktopToolPipe.MatchString(name) && !strings.EqualFold(name, `\\.\pipe\codex-ipc`) {
			pipes = append(pipes, func() (desktopOwnerPipe, error) { return openWindowsCodexPipe(name, true) })
		}
	}
	return pipes
}
