package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFindNativeWindowsCodexWithoutPath(t *testing.T) {
	local, roaming := t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", roaming)
	t.Setenv("CODEX_CLI_PATH", "codex.exe")
	t.Setenv("CODEX_INSTALL_DIR", "")
	create := func(root, name string) string {
		t.Helper()
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("test binary"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	check := func(want string) {
		t.Helper()
		if path := installedWindowsCodex(); path != want {
			t.Fatalf("found %q, want %q", path, want)
		}
	}
	check("")
	npm := create(filepath.Join(roaming, "npm", "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin"), "codex.exe")
	check(npm)
	desktop := filepath.Join(local, "OpenAI", "Codex", "bin")
	create(filepath.Join(desktop, ".staging-ignored"), "codex.exe")
	older := create(filepath.Join(desktop, "ffffffffffffffff"), "codex.exe")
	current := create(filepath.Join(desktop, "1234567890abcdef"), "codex.exe")
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Dir(older), yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	check(current)
	standalone := create(filepath.Join(local, "Programs", "OpenAI", "Codex", "bin"), "codex.exe")
	check(standalone)
}
