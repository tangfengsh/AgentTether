package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

func Install(ctx context.Context) error {
	return InstallForHub(ctx, "")
}

// InstallForHub reuses a local installation when it belongs to the requested Hub.
func InstallForHub(ctx context.Context, expectedHub string) error {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return errors.New("installation is supported on Windows and macOS")
	}
	config, err := ConfigPath()
	if err != nil {
		return err
	}
	cfg, err := Load(config)
	if err != nil {
		return fmt.Errorf("load the paired worker configuration: %w", err)
	}
	if expectedHub != "" && cfg.Hub != expectedHub {
		return fmt.Errorf("this Worker is already paired to %s", cfg.Hub)
	}
	source, err := os.Executable()
	if err != nil {
		return err
	}
	binDir := filepath.Join(filepath.Dir(config), "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return err
	}
	target := filepath.Join(binDir, workerBinaryName())
	existing, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		if err := copyExecutable(source, target); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !existing.Mode().IsRegular() {
		return errors.New("existing Worker binary is not a regular file")
	} else if source != target && expectedHub == "" {
		return errors.New("a Worker binary is already installed; run install-service from that binary")
	}
	return registerService(ctx, target)
}

func copyExecutable(source, target string) error {
	return copyExecutableContext(context.Background(), source, target)
}

func copyExecutableContext(ctx context.Context, source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".worker-binary-*")
	if err != nil {
		return err
	}
	defer tmp.Close()
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, input); err != nil {
		return err
	}
	if err := tmp.Chmod(0700); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceExecutable(ctx, tmp.Name(), target)
}
