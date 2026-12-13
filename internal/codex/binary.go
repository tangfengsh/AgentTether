package codex

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func installedWindowsCodex() string {
	local := os.Getenv("LOCALAPPDATA")
	standalone := os.Getenv("CODEX_INSTALL_DIR")
	if !filepath.IsAbs(standalone) && filepath.IsAbs(local) {
		standalone = filepath.Join(local, "Programs", "OpenAI", "Codex", "bin")
	}
	desktop := ""
	if filepath.IsAbs(local) {
		desktop = filepath.Join(local, "OpenAI", "Codex", "bin")
	}
	for _, path := range []string{os.Getenv("CODEX_CLI_PATH"), filepath.Join(standalone, "codex.exe"), filepath.Join(desktop, "codex.exe")} {
		if nativeWindowsCodex(path) {
			return path
		}
	}
	if path := desktopWindowsCodex(desktop); path != "" {
		return path
	}
	return npmWindowsCodex(os.Getenv("APPDATA"))
}

// The Windows desktop app stages its CLI in a version-specific per-user folder.
func desktopWindowsCodex(root string) string {
	if !filepath.IsAbs(root) {
		return ""
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	var newestPath string
	var newest time.Time
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 16 {
			continue
		}
		if _, err := hex.DecodeString(entry.Name()); err != nil {
			continue
		}
		path := filepath.Join(root, entry.Name(), "codex.exe")
		info, err := entry.Info()
		if err == nil && (newestPath == "" || info.ModTime().After(newest)) && nativeWindowsCodex(path) {
			newestPath, newest = path, info.ModTime()
		}
	}
	return newestPath
}

func npmWindowsCodex(roaming string) string {
	if !filepath.IsAbs(roaming) {
		return ""
	}
	modules := filepath.Join(roaming, "npm", "node_modules")
	main := filepath.Join(modules, "@openai", "codex")
	type platform struct{ arch, triple string }
	targets := []platform{{"x64", "x86_64-pc-windows-msvc"}}
	if runtime.GOARCH == "arm64" {
		targets = append([]platform{{"arm64", "aarch64-pc-windows-msvc"}}, targets...)
	}
	for _, target := range targets {
		name := "codex-win32-" + target.arch
		for _, pkg := range []string{filepath.Join(main, "node_modules", "@openai", name), filepath.Join(modules, "@openai", name), main} {
			for _, dir := range []string{"bin", "codex"} {
				path := filepath.Join(pkg, "vendor", target.triple, dir, "codex.exe")
				if nativeWindowsCodex(path) {
					return path
				}
			}
		}
	}
	return ""
}

func nativeWindowsCodex(path string) bool {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}
