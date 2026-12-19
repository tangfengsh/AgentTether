package worker

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
	"github.com/zalando/go-keyring"
)

func TestSkillCenterBrowser(t *testing.T) {
	if os.Getenv("AGENTTETHER_UI_SKILLS") != "1" || runtime.GOOS != "darwin" {
		t.Skip("opt in to the isolated, native Skill browser test")
	}
	front, err := filepath.Abs("../../frontend")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	keyring.MockInit()
	server := httptest.NewUnstartedServer(nil)
	admin := protocol.Token()
	h, err := hub.New(filepath.Join(t.TempDir(), "hub.db"), "https://"+server.Listener.Addr().String(), admin)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.ServeWeb(filepath.Join(front, "dist")); err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = h.Handler()
	server.StartTLS()
	defer server.Close()
	previous := httpClient
	httpClient = server.Client()
	defer func() { httpClient = previous }()
	env := os.Environ()
	home, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	shared := filepath.Join(home, "shared")
	personal := filepath.Join(home, "original")
	catalog := filepath.Join(home, ".agents", "skills")
	bin := filepath.Join(home, ".local", "bin")
	for _, path := range []string{shared, catalog, personal, bin} {
		if err = os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Agent discovery tests the file's executable bit. No Agent is launched.
	if err = os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(personal, "SKILL.md"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(catalog, "private")
	if err = os.Symlink(personal, original); err != nil {
		t.Fatal(err)
	}
	start := func(name, dir string) string {
		t.Helper()
		config := filepath.Join(t.TempDir(), "worker.json")
		if err := Pair(ctx, config, server.URL, newPairingCode(t, server, admin), name, ""); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(config)
		if err != nil {
			t.Fatal(err)
		}
		cfg.SkillDirectory = dir
		if err = Save(config, cfg); err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(cfg.DeviceID)
		if err != nil {
			t.Fatal(err)
		}
		loop, stop := context.WithCancel(ctx)
		worker := &taskWorker{ctx: loop, path: config, identity: cfg, media: attachmentTransport{server.Client(), key}}
		done := make(chan struct{})
		go func() { defer close(done); worker.runSkillSync() }()
		t.Cleanup(func() { stop(); <-done })
		return cfg.DeviceID
	}
	active := start("Development Mac", "")
	inactive := start("Not enabled", "")
	spki := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for _, file := range []struct{ path, text string }{
		{"archive/SKILL.md", "---\nname: archive\ndescription: Test upload\n---\nA ZIP with a nested file."},
		{"archive/references/note.md", "Nested file from the phone"},
	} {
		entry, err := writer.Create(file.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(file.text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(map[string]string{
		"active": active, "inactive": inactive, "root": home, "archive": base64.StdEncoding.EncodeToString(archive.Bytes()),
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "node", "node_modules/@playwright/test/cli.js", "test", "skill-center.spec.ts")
	cmd.Dir = front
	cmd.Env = append(env, "AGENTTETHER_UI_ORIGIN="+server.URL, "AGENTTETHER_UI_ADMIN="+admin, "AGENTTETHER_UI_SKILL_FIXTURE="+string(cfg), "AGENTTETHER_UI_TLS_SPKI="+base64.StdEncoding.EncodeToString(spki[:]))
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Skill browser: %v\n%s", err, output)
	}
	t.Log(string(output))
	if dest, err := os.Readlink(original); err != nil || dest != personal {
		t.Fatal("private entry changed")
	}
	if content, err := os.ReadFile(filepath.Join(personal, "SKILL.md")); err != nil || string(content) != "private" {
		t.Fatal("private content changed")
	}
}
