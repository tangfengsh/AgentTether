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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"agenttether/internal/protocol"
)

type primaryUpdater struct {
	standby string
	token   string
	key     ed25519.PublicKey
	dir     string
	client  *http.Client
	version func(context.Context) string
	install func(directory, version string) error
}

type primaryUpdateJournal struct {
	ID       string `json:"id"`
	Previous string `json:"previous"`
	Target   string `json:"target"`
	State    string `json:"state"`
}

const primaryBundleDirectory = "AgentTether-Windows-Primary-Hub"

func (u primaryUpdater) request(ctx context.Context, method, route string, body []byte) (*http.Response, error) {
	endpoint, err := url.JoinPath(u.standby, route)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+u.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("standby returned HTTP %d", res.StatusCode)
	}
	return res, nil
}

func (u primaryUpdater) check(ctx context.Context, check protocol.PrimaryUpdateCheck) (*protocol.PrimaryUpdateJob, error) {
	data, err := json.Marshal(check)
	if err != nil {
		return nil, err
	}
	res, err := u.request(ctx, http.MethodPost, protocol.PrimaryUpdateRoute, data)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var job *protocol.PrimaryUpdateJob
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&job)
	return job, err
}

func (u primaryUpdater) save(j primaryUpdateJournal) error {
	file, err := os.CreateTemp(u.dir, ".update-status-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = errors.Join(json.NewEncoder(file).Encode(j), file.Sync(), file.Close())
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(u.dir, "status.json"))
}

func (u primaryUpdater) poll(ctx context.Context) error {
	current := u.version(ctx)
	check := protocol.PrimaryUpdateCheck{Version: current}
	journal := filepath.Join(u.dir, "status.json")
	if data, err := os.ReadFile(journal); err == nil {
		var previous primaryUpdateJournal
		if err := json.Unmarshal(data, &previous); err != nil {
			return err
		}
		if previous.State == "installing" {
			previous.State = primaryUpdateOutcome(current, previous, false)
			if err := u.save(previous); err != nil {
				return err
			}
		}
		check.JobID, check.State = previous.ID, previous.State
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	job, err := u.check(ctx, check)
	if err != nil || job == nil || current == "" || job.ID == check.JobID {
		return err
	}
	id, err := protocol.Decode(job.ID)
	if err != nil || len(id) != 32 || protocol.Encode(id) != job.ID {
		return errors.New("invalid primary update job")
	}
	attempt := primaryUpdateJournal{ID: job.ID, Previous: current, Target: job.Release.Version}
	if current == job.Release.Version && job.Release.Verify(u.key) == nil {
		attempt.State = "succeeded"
		return u.finish(ctx, attempt, current)
	}
	if job.Release.Verify(u.key) != nil || !protocol.WorkerVersionNewer(job.Release.Version, current) {
		attempt.State = "failed"
		return errors.Join(errors.New("primary Hub package signature or version rejected"), u.finish(ctx, attempt, current))
	}
	return u.apply(ctx, *job, attempt)
}

func (u primaryUpdater) finish(ctx context.Context, journal primaryUpdateJournal, version string) error {
	if err := u.save(journal); err != nil {
		return err
	}
	_, err := u.check(ctx, protocol.PrimaryUpdateCheck{Version: version, JobID: journal.ID, State: journal.State})
	return err
}

func primaryUpdateOutcome(version string, attempt primaryUpdateJournal, installFailed bool) string {
	switch version {
	case attempt.Target:
		if !installFailed {
			return "succeeded"
		}
		return "unavailable"
	case attempt.Previous:
		return "rolled_back"
	default:
		return "unavailable"
	}
}

func (u primaryUpdater) apply(ctx context.Context, job protocol.PrimaryUpdateJob, attempt primaryUpdateJournal) error {
	staging, err := os.MkdirTemp(u.dir, "stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	bundle := filepath.Join(staging, "package.zip")
	if err := u.download(ctx, job, bundle); err != nil {
		attempt.State = "failed"
		return errors.Join(err, u.finish(ctx, attempt, attempt.Previous))
	}
	if err := unpackPrimaryBundle(bundle, staging); err != nil {
		attempt.State = "failed"
		return errors.Join(err, u.finish(ctx, attempt, attempt.Previous))
	}
	reply, err := u.check(ctx, protocol.PrimaryUpdateCheck{Version: attempt.Previous, JobID: job.ID, State: "installing"})
	if err != nil || reply == nil || reply.ID != job.ID || reply.Release != job.Release || reply.State != "installing" {
		return err
	}
	attempt.State = "installing"
	if err := u.save(attempt); err != nil {
		return err
	}
	installErr := u.install(filepath.Join(staging, primaryBundleDirectory), job.Release.Version)
	version := u.version(ctx)
	attempt.State = primaryUpdateOutcome(version, attempt, installErr != nil)
	return errors.Join(installErr, u.finish(ctx, attempt, version))
}

func (u primaryUpdater) download(ctx context.Context, job protocol.PrimaryUpdateJob, target string) (err error) {
	res, err := u.request(ctx, http.MethodGet, protocol.PrimaryUpdateRoute+"/"+job.ID+"/package", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	hash := sha256.New()
	length, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(res.Body, job.Release.Size+1))
	if err != nil {
		return err
	}
	if length != job.Release.Size || hex.EncodeToString(hash.Sum(nil)) != job.Release.Digest {
		return errors.New("primary Hub package digest mismatch")
	}
	return nil
}

func unpackPrimaryBundle(filename, directory string) error {
	archive, err := zip.OpenReader(filename)
	if err != nil {
		return err
	}
	defer archive.Close()
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	if len(archive.File) > 4096 {
		return errors.New("primary Hub package contains too many files")
	}
	remaining := uint64(256 << 20)
	for _, entry := range archive.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if (name != primaryBundleDirectory && !strings.HasPrefix(name, primaryBundleDirectory+"/")) ||
			path.Clean(name) != name || !filepath.IsLocal(filepath.FromSlash(name)) ||
			strings.ContainsAny(name, "\\:") || entry.UncompressedSize64 > remaining {
			return errors.New("invalid path or size in primary Hub package")
		}
		if entry.FileInfo().IsDir() {
			if err := root.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return errors.New("non-regular file in primary Hub package")
		}
		remaining -= entry.UncompressedSize64
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		if err := unpackPrimaryFile(root, name, entry); err != nil {
			return err
		}
	}
	installer, err := root.Stat(primaryBundleDirectory + "/scripts/install-primary-hub.ps1")
	if err != nil || !installer.Mode().IsRegular() {
		return errors.New("primary Hub package is missing its installer")
	}
	return nil
}

func unpackPrimaryFile(root *os.Root, name string, entry *zip.File) error {
	input, err := entry.Open()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(output, io.LimitReader(input, int64(entry.UncompressedSize64)+1))
	if copyErr == nil && n != int64(entry.UncompressedSize64) {
		copyErr = errors.New("incorrect primary Hub archive entry size")
	}
	return errors.Join(copyErr, output.Close())
}
