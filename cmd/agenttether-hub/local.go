package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agenttether/internal/protocol"
)

// localConfig initializes a foreground Hub from the extracted release. Publish the
// complete config exclusively so concurrent starts cannot replace the first token.
func localConfig(args []string) (string, error) {
	flags := flag.NewFlagSet("local", flag.ContinueOnError)
	dir := flags.String("dir", filepath.Join(".agenttether", "native"), "private Hub data directory")
	port := flags.Int("port", 19443, "initial loopback HTTPS port")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() != 0 || *dir == "" || *port < 1 || *port > 65535 {
		return "", errors.New("usage: local [-dir DIRECTORY] [-port 1..65535]")
	}
	state, err := filepath.Abs(*dir)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(state, "\r\n") {
		return "", errors.New("invalid Hub data directory")
	}
	config := filepath.Join(state, "hub.env")
	if _, err := os.Stat(config); err == nil {
		// Legacy manual configurations may use paths relative to the setup directory.
		var portSet bool
		flags.Visit(func(f *flag.Flag) { portSet = portSet || f.Name == "port" })
		if portSet {
			if err := loadHubEnv(config); err != nil {
				return "", err
			}
			listen := os.Getenv("AGENTTETHER_LISTEN")
			_, saved, err := net.SplitHostPort(listen)
			if err != nil || saved != strconv.Itoa(*port) {
				return "", fmt.Errorf("existing Hub uses %s; omit -port to keep its address", listen)
			}
		}
		return config, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(state)
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", fmt.Errorf("restore hub.env or choose an empty data directory: %s", state)
	}
	for _, path := range []string{"hub-native/web/index.html", "hub-native/AgentTether-Windows-x64.zip"} {
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("run from the extracted AgentTether-Setup directory: %w", err)
		}
	}
	tmp, err := os.CreateTemp(state, "hub.env.*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = fmt.Fprintf(tmp, "AGENTTETHER_LISTEN=127.0.0.1:%d\nAGENTTETHER_PUBLIC_URL=https://localhost:%d\nAGENTTETHER_ADMIN_TOKEN=%s\nAGENTTETHER_LOCAL_ADMIN_TLS_DIR=%s\nAGENTTETHER_DB=%s\nAGENTTETHER_WEB_DIR=hub-native/web\nAGENTTETHER_WINDOWS_WORKER_ZIP=hub-native/AgentTether-Windows-x64.zip\n",
		*port, *port, protocol.Token(), filepath.Join(state, "admin-tls"), filepath.Join(state, "agenttether.db"))
	closeErr := tmp.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Link(tmp.Name(), config); err != nil {
		return "", err
	}
	return config, nil
}
