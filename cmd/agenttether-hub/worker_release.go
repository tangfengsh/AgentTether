package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agenttether/internal/protocol"
)

func binaryReleaseCommand(command string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: agenttether-hub %s <keygen|public-key|publish>", command)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	keyPath := flags.String("key", "", "private release signing key file")
	switch args[0] {
	case "keygen":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *keyPath == "" || flags.NArg() != 0 {
			return errors.New("specify -key for the new signing key file")
		}
		pub, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		file, err := os.OpenFile(*keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(file, protocol.Encode(private.Seed()))
		if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
			return err
		}
		fmt.Println(protocol.Encode(pub))
		return nil
	case "public-key":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *keyPath == "" || flags.NArg() != 0 {
			return errors.New("specify -key for the release signing key")
		}
		private, err := readReleaseKey(*keyPath)
		if err != nil {
			return err
		}
		fmt.Println(protocol.Encode(private.Public().(ed25519.PublicKey)))
		return nil
	case "publish":
		version := flags.String("version", "", "version compiled into the executable")
		binary := flags.String("binary", "", "built executable")
		directory := flags.String("dir", "", "release output directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *keyPath == "" || *binary == "" || *directory == "" || flags.NArg() != 0 {
			return errors.New("specify -key, -version, -binary and -dir")
		}
		return publishBinaryRelease(*keyPath, *version, *binary, *directory, command == "desktop-release")
	default:
		return fmt.Errorf("usage: agenttether-hub %s <keygen|public-key|publish>", command)
	}
}

func readReleaseKey(keyPath string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	seed, err := protocol.Decode(strings.TrimSpace(string(data)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid Worker release signing key")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func publishBinaryRelease(keyPath, version, binaryPath, directory string, desktop bool) error {
	private, err := readReleaseKey(keyPath)
	if err != nil {
		return err
	}
	build, err := buildinfo.ReadFile(binaryPath)
	if err != nil {
		return err
	}
	product := "Worker"
	if desktop {
		product = "Desktop"
		if build.Path != "agenttether/cmd/agenttether-desktop" &&
			!(strings.HasPrefix(build.Path, "agenttether/dist/.windows-desktop.") && strings.HasSuffix(build.Path, "/launcher")) {
			return errors.New("expected a compiled AgentTether Desktop executable")
		}
	} else if build.Path != "agenttether/cmd/agenttether-worker" {
		return errors.New("expected a compiled AgentTether Worker")
	}
	release := protocol.WorkerRelease{Version: version}
	for _, setting := range build.Settings {
		switch setting.Key {
		case "GOOS":
			release.Platform = setting.Value
		case "GOARCH":
			release.Arch = setting.Value
		}
	}
	if err := os.MkdirAll(directory, 0755); err != nil {
		return err
	}
	file, err := os.Open(binaryPath)
	if err != nil {
		return err
	}
	defer file.Close()
	binary, err := os.CreateTemp(directory, ".worker-release-*")
	if err != nil {
		return err
	}
	defer binary.Close()
	defer os.Remove(binary.Name())
	hash := sha256.New()
	release.Size, err = io.Copy(io.MultiWriter(binary, hash), io.LimitReader(file, protocol.MaxWorkerBinary+1))
	if err != nil {
		return err
	}
	release.Digest = hex.EncodeToString(hash.Sum(nil))
	var metadata any
	if desktop {
		item := protocol.DesktopRelease(release)
		if err := item.Sign(private); err != nil {
			return err
		}
		metadata = item
	} else {
		if err := release.Sign(private); err != nil {
			return err
		}
		metadata = release
	}
	if err := commitReleaseFile(binary, filepath.Join(directory, release.BinaryName())); err != nil {
		return err
	}
	manifest, err := os.CreateTemp(directory, ".release-manifest-*")
	if err != nil {
		return err
	}
	defer manifest.Close()
	defer os.Remove(manifest.Name())
	if err := json.NewEncoder(manifest).Encode(metadata); err != nil {
		return err
	}
	if err := commitReleaseFile(manifest, filepath.Join(directory, release.ManifestName())); err != nil {
		return err
	}
	fmt.Printf("Published %s %s for %s/%s\n", product, release.Version, release.Platform, release.Arch)
	return nil
}

func commitReleaseFile(file *os.File, target string) error {
	if err := file.Chmod(0644); err != nil {
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}
