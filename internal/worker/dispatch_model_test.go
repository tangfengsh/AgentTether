package worker

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

// Exercise both CLI boundaries without sending any prompts to a real model.
func TestDispatchModelToAgent(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX Claude fixture")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTTETHER_WORKBUDDY_HOME", t.TempDir())
	t.Setenv(supervisedEnv, "0")
	const claude = `#!/bin/sh
read -r input
case "$input" in
  *control_request*) echo '{"type":"control_response","response":{"request_id":"models","response":{"models":[{"value":"sonnet[1m]"}]}}}' ;;
  *) while [ "$#" -gt 1 ] && [ "$1" != "--model" ]; do shift; done
     [ "$2" = 'sonnet[1m]' ] || exit 1
     echo '{"type":"result","result":"ok"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claude), 0700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(bin, "codex")
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/fakecodex").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	server, admin, cfg, _ := startConfiguredWorker(t, ctx, binary, func(c *Config) { c.CodexHome = t.TempDir() }, nil, nil)
	request := workflowAPI(t, ctx, server)
	cookie := request("POST", "/login", map[string]string{"token": admin}, nil, http.StatusCreated, nil)
	waitFor(t, ctx, func() bool {
		var models map[string]map[string][]protocol.CodexModel
		request("GET", "/workflow-models?space=default", nil, cookie, 200, &models)
		return len(models[cfg.DeviceID]["codex"]) > 0 && len(models[cfg.DeviceID]["claude-code"]) > 0
	})
	for _, item := range []struct{ agent, model, effort string }{{"codex", "fixture", "high"}, {"claude-code", "sonnet[1m]", ""}} {
		id := "select-" + item.agent
		request("POST", "/tasks", map[string]string{"id": id, "deviceId": cfg.DeviceID, "agent": item.agent, "projectId": "work", "prompt": "Check dispatch model", "model": item.model, "reasoningEffort": item.effort}, cookie, 201, nil)
		waitFor(t, ctx, func() bool {
			job := readJSON[protocol.Task](t, server, admin, "/v1/admin/tasks/"+id)
			if job.Status == "failed" || job.Status == "unknown" {
				t.Fatalf("agent rejected model: %+v", job)
			}
			return job.Status == "completed"
		})
	}
}
