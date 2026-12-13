package worker

import (
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const label = "com.agenttether.worker"

func registerService(ctx context.Context, binary string) error {
	launcher, err := installServiceLauncher(binary)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	logDir := filepath.Join(filepath.Dir(filepath.Dir(binary)), "logs")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		return err
	}
	var value strings.Builder
	escape := func(input string) string {
		value.Reset()
		_ = xml.EscapeText(&value, []byte(input))
		return value.String()
	}
	data := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>run-service</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>15</integer>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, label, escape(launcher), escape(filepath.Join(logDir, "worker.log")), escape(filepath.Join(logDir, "worker-error.log")))
	path := filepath.Join(dir, label+".plist")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		return err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	target := domain + "/" + label
	if exec.CommandContext(ctx, "/bin/launchctl", "print", target).Run() == nil {
		if output, err := exec.CommandContext(ctx, "/bin/launchctl", "bootout", target).CombinedOutput(); err != nil {
			return fmt.Errorf("stop previous LaunchAgent: %w (%s)", err, output)
		}
	}
	if output, err := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", domain, path).CombinedOutput(); err != nil {
		return fmt.Errorf("register LaunchAgent in the current macOS login session: %w (%s)", err, output)
	}
	return nil
}

func quietWorkerChild(_ *exec.Cmd) {}
func HideWorkerServiceConsole()    {}
