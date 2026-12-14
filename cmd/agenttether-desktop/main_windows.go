package main

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"agenttether/internal/protocol"
	"golang.org/x/sys/windows"
)

const settingsFile = "hub-url.txt"

// The packaging script supplies the release version and optional trusted key.
var desktopVersion = "0.1.4"
var desktopReleaseKey string
var desktopRepair = "false"

func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println(desktopVersion)
		return
	}
	if desktopRepair == "true" {
		if err := repairDesktop(); err != nil {
			repairMessage(err.Error(), windows.MB_OK|windows.MB_ICONERROR)
			os.Exit(1)
		}
		return
	}
	var check *os.File
	if len(args) == 2 && args[0] == "--check" {
		file, err := os.OpenFile(args[1], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(1)
		}
		check = file
		_, _ = fmt.Fprintln(check, "WEBVIEW2_CHECK started")
		args = nil
	}
	if err := launch(args, check); err != nil {
		if check != nil {
			_, _ = fmt.Fprintln(check, err)
			_ = check.Close()
		} else {
			message, _ := windows.UTF16PtrFromString(err.Error())
			title, _ := windows.UTF16PtrFromString("AgentTether")
			_, _ = windows.MessageBox(0, message, title, windows.MB_OK|windows.MB_ICONERROR)
		}
		os.Exit(1)
	}
	if check != nil {
		_ = check.Close()
	}
}

func launch(args []string, check *os.File) error {
	if len(args) > 1 {
		return errors.New("Usage: AgentTether.exe [https://hub.example.com]")
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("Find the AgentTether folder: %w", err)
	}
	origin, pinned, err := desktopConnection(filepath.Dir(executable), args)
	if err != nil {
		return err
	}
	return showHub(origin, pinned, check)
}

func desktopConnection(folder string, args []string) (string, *x509.Certificate, error) {
	var rawURL string
	if len(args) == 1 {
		rawURL = args[0]
	} else {
		settings, err := os.ReadFile(filepath.Join(folder, settingsFile))
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, errors.New("Place hub-url.txt next to AgentTether.exe and put the Hub HTTPS address in it.")
		}
		if err != nil {
			return "", nil, fmt.Errorf("Read hub-url.txt: %w", err)
		}
		rawURL = strings.TrimPrefix(string(settings), "\uFEFF")
	}
	origin, err := protocol.Origin(strings.TrimSpace(rawURL))
	if err != nil {
		return "", nil, errors.New("Enter one Hub HTTPS address in hub-url.txt, for example https://hub.example.com:8443.")
	}
	var pinned *x509.Certificate
	if len(args) == 0 {
		certificate, err := os.ReadFile(filepath.Join(folder, "hub-cert.pem"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", nil, fmt.Errorf("Read hub-cert.pem: %w", err)
		}
		if err == nil {
			pinned, err = parseHubCertificate(origin, certificate)
			if err != nil {
				return "", nil, fmt.Errorf("Verify hub-cert.pem for %s: %w", origin, err)
			}
		}
	}
	return origin, pinned, nil
}

func parseHubCertificate(origin string, certificate []byte) (*x509.Certificate, error) {
	block, rest := pem.Decode(certificate)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("hub-cert.pem must contain one server certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	address, err := url.Parse(origin)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	if _, err = leaf.Verify(x509.VerifyOptions{DNSName: address.Hostname(), Roots: roots}); err != nil {
		return nil, err
	}
	return leaf, nil
}
