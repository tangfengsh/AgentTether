package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// loadHubEnv reads literal settings for the native Hub.
func loadHubEnv(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !strings.HasPrefix(key, "AGENTTETHER_") {
			return fmt.Errorf("%s:%d: expected an AgentTether setting", path, lineNumber)
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("%s:%d: invalid setting", path, lineNumber)
		}
	}
	return scanner.Err()
}
