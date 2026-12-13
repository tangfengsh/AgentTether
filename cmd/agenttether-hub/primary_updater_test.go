package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
)

func TestPrimaryUpdateThroughStandby(t *testing.T) {
	for _, scenario := range []struct {
		name, want       string
		tamper, rollback bool
	}{
		{name: "verified upgrade", want: "succeeded"},
		{name: "failed startup preserves original version", want: "rolled_back", rollback: true},
		{name: "modified package is never executed", want: "failed", tamper: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			public, private, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			releases := t.TempDir()
			var payload bytes.Buffer
			archive := zip.NewWriter(&payload)
			file, err := archive.Create(primaryBundleDirectory + "/scripts/install-primary-hub.ps1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(file, "test installer"); err != nil {
				t.Fatal(err)
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(payload.Bytes())
			release := protocol.PrimaryRelease{Version: "1.0.2", Size: int64(payload.Len()), Digest: hex.EncodeToString(digest[:])}
			if err := release.Sign(private); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(release)
			if err != nil {
				t.Fatal(err)
			}
			if scenario.tamper {
				payload.Bytes()[0] ^= 1
			}
			if err := os.WriteFile(filepath.Join(releases, release.PackageName()), payload.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(releases, "release.json"), data, 0600); err != nil {
				t.Fatal(err)
			}

			server := httptest.NewUnstartedServer(nil)
			origin := "https://" + server.Listener.Addr().String()
			credential := protocol.Token()
			s, err := hub.New(filepath.Join(t.TempDir(), "standby.db"), origin, credential)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			pairKey := protocol.Token()
			if err := s.ConfigureCluster(t.Context(), hub.ClusterOptions{
				Node: protocol.OfficeHub, Key: pairKey, WorkerIdentity: origin,
				HomeWorker: "https://primary.example.test", HomeWeb: "https://primary.example.test",
				OfficeWorker: "https://worker.example.test", OfficeWeb: "https://standby.example.test",
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.ConfigurePrimaryUpdates(releases, protocol.Encode(public)); err != nil {
				t.Fatal(err)
			}
			server.Config.Handler = s.Handler()
			server.StartTLS()
			t.Cleanup(server.Close)
			adminRoute := "/v1/app/hub-pair/primary-update"
			request := func(method, route, body string, cookie *http.Cookie, want int) *http.Response {
				t.Helper()
				r, err := http.NewRequest(method, origin+route, bytes.NewBufferString(body))
				if err != nil {
					t.Fatal(err)
				}
				if method == http.MethodPost {
					r.Header.Set("Origin", origin)
					r.Header.Set("Content-Type", "application/json")
				}
				if cookie != nil {
					r.AddCookie(cookie)
				}
				res, err := server.Client().Do(r)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { res.Body.Close() })
				if res.StatusCode != want {
					body, _ := io.ReadAll(res.Body)
					t.Fatalf("%s %s status = %d, expected %d: %s", method, route, res.StatusCode, want, body)
				}
				return res
			}
			request(http.MethodGet, adminRoute, "", nil, http.StatusUnauthorized)
			request(http.MethodPost, protocol.PrimaryUpdateRoute, "{}", nil, http.StatusUnauthorized)
			login := request(http.MethodPost, "/v1/app/login", `{"token":"`+credential+`"}`, nil, http.StatusCreated)
			cookie := login.Cookies()[0]
			upgrade := `{"sha256":"` + release.Digest + `"}`
			request(http.MethodPost, adminRoute, upgrade, cookie, http.StatusConflict)
			readStatus := func() struct {
				Version string                     `json:"version"`
				Job     *protocol.PrimaryUpdateJob `json:"job"`
			} {
				t.Helper()
				res := request(http.MethodGet, adminRoute, "", cookie, http.StatusOK)
				var status struct {
					Version string                     `json:"version"`
					Job     *protocol.PrimaryUpdateJob `json:"job"`
				}
				if err := json.NewDecoder(res.Body).Decode(&status); err != nil {
					t.Fatal(err)
				}
				return status
			}
			key, _ := protocol.Decode(pairKey)
			version, installations := "1.0.1", 0
			var updater primaryUpdater
			updater = primaryUpdater{
				standby: origin, token: protocol.PrimaryUpdateToken(key), key: public,
				dir: t.TempDir(), client: server.Client(),
				version: func(context.Context) string { return version },
			}
			updater.install = func(dir, target string) error {
				installations++
				if script, err := os.ReadFile(filepath.Join(dir, "scripts", "install-primary-hub.ps1")); err != nil || string(script) != "test installer" {
					t.Fatalf("incorrect installer: %q, %v", script, err)
				}
				job := readStatus().Job
				if job.State != "installing" || job.Progress.Step != "preparing" {
					t.Fatalf("installer started with unexpected status: %+v", job)
				}
				report := func(step, failedStep string) {
					t.Helper()
					_, err := updater.check(t.Context(), protocol.PrimaryUpdateCheck{
						JobID: job.ID, State: "installing", Step: step, FailedStep: failedStep,
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				report("check_startup", "")
				report("stop_service", "") // A delayed progress report must not move the stage backwards.
				progress := readStatus()
				if progress.Job.Progress.Step != "check_startup" || progress.Version != version {
					t.Fatalf("unexpected progress %+v, version %s", progress.Job.Progress, progress.Version)
				}
				if scenario.rollback {
					report("rollback", "check_startup")
					return errors.New("fixture startup failure after restoring previous version")
				}
				report("cleanup", "")
				version = target
				return nil
			}
			if err := updater.poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			request(http.MethodPost, adminRoute, upgrade, cookie, http.StatusAccepted)
			request(http.MethodPost, adminRoute, upgrade, cookie, http.StatusConflict)
			if job := readStatus().Job; job.Progress.Step != "queued" || job.Progress.StartedAt == 0 {
				t.Fatalf("missing queue progress: %+v", job)
			}
			err = updater.poll(t.Context())
			if (err != nil) != (scenario.tamper || scenario.rollback) {
				t.Fatalf("unexpected install result: %v", err)
			}
			status := readStatus()
			if status.Job == nil || status.Job.State != scenario.want || status.Version != version {
				t.Fatalf("unexpected update status: %+v", status.Job)
			}
			step, failedStep := "cleanup", ""
			if scenario.tamper {
				step, failedStep = "verifying", "verifying"
			}
			if scenario.rollback {
				step, failedStep = "rollback", "check_startup"
			}
			if progress := status.Job.Progress; progress == nil || progress.Step != step || progress.FailedStep != failedStep {
				t.Fatalf("unexpected final progress: %+v", progress)
			}
			if err := updater.poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			if (scenario.tamper && installations != 0) || (!scenario.tamper && installations != 1) {
				t.Fatalf("unexpected number of installer runs: %d", installations)
			}
		})
	}
}

func TestPrimaryUpdaterRejectsArchiveTraversal(t *testing.T) {
	var payload bytes.Buffer
	archive := zip.NewWriter(&payload)
	if _, err := archive.Create(primaryBundleDirectory + "/../invalid.ps1"); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "archive.zip")
	if err := os.WriteFile(file, payload.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := unpackPrimaryBundle(file, dir); err == nil {
		t.Fatal("archive with traversal was accepted")
	}
}
