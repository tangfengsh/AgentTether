package codex

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"agenttether/internal/agentprocess"
)

//go:embed desktop_window_windows.ps1
var desktopWindowScript string

var sendWindowsDesktopReply = sendReplyThroughWindowsUI

func DesktopWindowState(ctx context.Context) string {
	state, err := sendReplyThroughWindowsUI(ctx, desktopWindowReply{ProbeOnly: true})
	if err != nil {
		return "unavailable"
	}
	switch state {
	case "accessible", "other-session", "no-window", "no-document", "no-desktop-process":
		return state
	}
	return "unavailable"
}

func sendReplyThroughWindowsUI(ctx context.Context, reply desktopWindowReply) (string, error) {
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return "", errors.New("Windows PowerShell is unavailable")
	}
	// Keep the UTF-16 Base64 command below the Windows command-line limit.
	lines := strings.Split(desktopWindowScript, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	var encoded []byte
	for _, char := range utf16.Encode([]rune(strings.Join(lines, "\n"))) {
		encoded = binary.LittleEndian.AppendUint16(encoded, char)
	}
	if base64.StdEncoding.EncodedLen(len(encoded)) > 32000 {
		return "", errors.New("Codex Desktop automation command exceeds the Windows command-line limit")
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return "", err
	}
	powershell := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, powershell, "-NoProfile", "-NonInteractive", "-STA", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	cmd.Stdin = bytes.NewReader(payload)
	agentprocess.Prepare(cmd)
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var status string
	err = json.Unmarshal(output, &status)
	return status, err
}
