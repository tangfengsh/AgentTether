package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agenttether/internal/protocol"
)

func primaryReleaseCommand(args []string) error {
	if len(args) > 0 && args[0] == "keygen" {
		return binaryReleaseCommand("primary-release", args)
	}
	if len(args) == 0 || args[0] != "publish" {
		return errors.New("usage: primary-release publish -key FILE -package ZIP -version VERSION -dir DIRECTORY")
	}
	flags := flag.NewFlagSet("primary-release publish", flag.ContinueOnError)
	keyPath := flags.String("key", "", "private primary Hub signing key")
	archive := flags.String("package", "", "Windows primary Hub ZIP")
	version := flags.String("version", "", "compiled Hub version")
	dir := flags.String("dir", "", "release directory")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *keyPath == "" || *archive == "" || *dir == "" || flags.NArg() != 0 {
		return errors.New("specify -key, -package, -version and -dir")
	}
	encoded, err := os.ReadFile(*keyPath)
	if err != nil {
		return err
	}
	seed, err := protocol.Decode(strings.TrimSpace(string(encoded)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("invalid primary Hub signing key")
	}
	if err := os.MkdirAll(*dir, 0755); err != nil {
		return err
	}
	input, err := os.Open(*archive)
	if err != nil {
		return err
	}
	defer input.Close()
	packageFile, err := os.CreateTemp(*dir, ".primary-package-")
	if err != nil {
		return err
	}
	defer os.Remove(packageFile.Name())
	defer packageFile.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(packageFile, hash), io.LimitReader(input, protocol.MaxPrimaryPackage+1))
	if err != nil {
		return err
	}
	release := protocol.PrimaryRelease{Version: *version, Size: size, Digest: hex.EncodeToString(hash.Sum(nil))}
	if err := release.Sign(ed25519.NewKeyFromSeed(seed)); err != nil {
		return err
	}
	if err := commitReleaseFile(packageFile, filepath.Join(*dir, release.PackageName())); err != nil {
		return err
	}
	manifest, err := os.CreateTemp(*dir, ".primary-release-")
	if err != nil {
		return err
	}
	defer os.Remove(manifest.Name())
	defer manifest.Close()
	if err := json.NewEncoder(manifest).Encode(release); err != nil {
		return err
	}
	return commitReleaseFile(manifest, filepath.Join(*dir, "release.json"))
}
