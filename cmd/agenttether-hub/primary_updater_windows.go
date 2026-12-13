package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"agenttether/internal/protocol"
	"golang.org/x/sys/windows"
)

func supportedPrimaryUpdater() bool {
	_, err := protocol.ParseWorkerReleaseKey(protocol.PrimaryReleaseKey)
	return err == nil
}

func primaryUpdaterCommand(args []string) error {
	key, err := protocol.ParseWorkerReleaseKey(protocol.PrimaryReleaseKey)
	if err != nil {
		return errors.New("no trusted publisher for primary Hub updates")
	}
	if len(args) != 0 {
		return errors.New("unexpected primary updater arguments")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(executable)
	lock, err := os.OpenFile(filepath.Join(dir, "update.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(windows.Handle(lock.Fd()), flags, 0, 1, 0, new(windows.Overlapped)); err != nil {
		return err
	}
	output, err := os.OpenFile(filepath.Join(dir, "updater.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer output.Close()
	if err := runPrimaryUpdater(dir, key, output); err != nil {
		log.New(output, "", log.LstdFlags).Print(err)
		return err
	}
	return nil
}

func runPrimaryUpdater(dir string, key []byte, output io.Writer) error {
	if err := loadHubEnv(filepath.Join(dir, "updater.env")); err != nil {
		return err
	}
	standby := os.Getenv("AGENTTETHER_CLUSTER_STANDBY_WEB_URL")
	if origin, err := protocol.Origin(standby); err != nil || origin != standby {
		return errors.New("invalid standby address for the primary Hub updater")
	}
	secret, err := protocol.Decode(os.Getenv("AGENTTETHER_CLUSTER_KEY"))
	if err != nil || len(secret) != 32 {
		return errors.New("invalid pairing key for the primary Hub updater")
	}
	fingerprint := sha256.Sum256(secret)
	adminURL := os.Getenv("AGENTTETHER_PUBLIC_URL")
	admin, err := url.Parse(adminURL)
	if err != nil || admin.Scheme != "https" || admin.Hostname() != "localhost" {
		return errors.New("invalid loopback Hub admin address")
	}
	ca, err := os.ReadFile(filepath.Join(dir, "root.crt"))
	if err != nil {
		return err
	}
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM(ca) {
		return errors.New("invalid local Hub CA")
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	localTransport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trust, MinVersion: tls.VersionTLS12}}
	defer localTransport.CloseIdleConnections()
	local := &http.Client{Transport: localTransport, Timeout: 3 * time.Second, CheckRedirect: noRedirect}
	remote := &http.Client{Timeout: 3 * time.Minute, CheckRedirect: noRedirect}
	systemDirectory, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	powershell := filepath.Join(systemDirectory, "WindowsPowerShell", "v1.0", "powershell.exe")
	updater := primaryUpdater{
		standby: standby, token: protocol.PrimaryUpdateToken(secret), key: key, dir: dir, client: remote,
		version: func(ctx context.Context) string {
			return installedPrimaryVersion(ctx, local, adminURL, protocol.Encode(fingerprint[:]))
		},
		install: func(directory, version string) error {
			script := filepath.Join(directory, "scripts", "install-primary-hub.ps1")
			cmd := exec.Command(powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
				"-File", script, "-UpgradeOnly", "-UpdaterExpectedVersion", version,
				"-ExistingHubFile", filepath.Join(dir, "Existing-Hub.env"))
			cmd.Dir, cmd.Stdout, cmd.Stderr = directory, output, output
			err := cmd.Run()
			if err != nil {
				// Give the old task a chance to listen after rollback.
				for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
					if installedPrimaryVersion(context.Background(), local, adminURL, protocol.Encode(fingerprint[:])) != "" {
						break
					}
				}
			}
			return err
		},
	}
	var previous string
	logger := log.New(output, "primary updater: ", log.LstdFlags)
	for {
		err := updater.poll(context.Background())
		if err == nil {
			previous = ""
		} else if err.Error() != previous {
			previous = err.Error()
			logger.Print(err)
		}
		time.Sleep(20 * time.Second)
	}
}

func installedPrimaryVersion(ctx context.Context, client *http.Client, origin, pair string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/v1/app/hub-pair/status", nil)
	if err != nil {
		return ""
	}
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var state struct{ ID, Node, Version string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&state) != nil ||
		state.ID != pair || state.Node != protocol.HomeHub {
		return ""
	}
	if _, ok := protocol.WorkerVersionParts(state.Version); !ok {
		return ""
	}
	return state.Version
}
