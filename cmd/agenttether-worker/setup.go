package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"agenttether/internal/protocol"
	"agenttether/internal/worker"
	"golang.org/x/term"
)

var commandInvite = regexp.MustCompile(`at-worker-v[12]\.[A-Za-z0-9_-]+`)

func setupWorker(ctx context.Context, path, expectedHub string) error {
	command, err := readSetupCommand()
	if err != nil {
		return err
	}
	if command != "" {
		code := commandInvite.FindString(command)
		if code == "" {
			return errors.New("paste the installation command from Devices > Add computer in the Hub console")
		}
		invite, err := protocol.ParseWorkerInvite(code, time.Now().Unix())
		if err != nil {
			return err
		}
		if expectedHub != "" && invite.Hub != expectedHub {
			return errors.New("the invitation belongs to a different Hub")
		}
		expectedHub = invite.Hub
		hostname, _ := os.Hostname()
		if err := worker.PairWithInvite(ctx, path, hostname, code); err != nil {
			return err
		}
		if slices.Contains(strings.Fields(command), "-observe-agents") {
			if err := saveAgentObservation(path); err != nil {
				return err
			}
		}
	}
	if expectedHub == "" {
		cfg, err := worker.Load(path)
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("generate an installation command in Devices > Add computer to pair this Worker")
		}
		if err != nil {
			return err
		}
		expectedHub = cfg.Hub
	}
	if err := worker.InstallForHub(ctx, expectedHub); err != nil {
		return err
	}
	fmt.Println("Worker installed. Open Devices in the Hub console to check its connection.")
	return nil
}

func readSetupCommand() (string, error) {
	const prompt = "Paste the Worker installation command (Enter to reuse existing pairing): "
	const limit = protocol.MaxWorkerInvite + 1024
	fd := int(os.Stdin.Fd())
	if runtime.GOOS == "windows" || !term.IsTerminal(fd) {
		return readSecret(prompt, limit)
	}
	// A pasted invitation can exceed the terminal's canonical line limit.
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = term.Restore(fd, state)
		fmt.Fprintln(os.Stderr)
	}()
	fmt.Fprint(os.Stderr, prompt)
	var line []byte
	tooLong := false
	input := bufio.NewReader(os.Stdin)
	for {
		key, err := input.ReadByte()
		if err != nil {
			return "", err
		}
		switch key {
		case '\r', '\n':
			if tooLong {
				return "", errors.New("Worker installation command is too long")
			}
			return strings.TrimSpace(string(line)), nil
		case 3, 4: // Ctrl+C or Ctrl+D
			return "", errors.New("Worker setup canceled")
		case '\b', 127:
			if len(line) > 0 {
				line = line[:len(line)-1]
			}
		default:
			if len(line) < limit {
				line = append(line, key)
			} else {
				tooLong = true
			}
		}
	}
}
