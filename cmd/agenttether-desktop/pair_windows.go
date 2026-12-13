package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"agenttether/internal/protocol"
)

type desktopPair struct {
	Management string `json:"management"`
	ID         string `json:"id"`
	Home       string `json:"home"`
	Office     string `json:"office"`
	Ready      string `json:"ready,omitempty"`
}

func (p desktopPair) valid() bool {
	id, err := protocol.Decode(p.ID)
	if err != nil || len(id) != 32 || protocol.Encode(id) != p.ID || p.Home == p.Office {
		return false
	}
	for _, address := range []string{p.Home, p.Office} {
		origin, err := protocol.Origin(address)
		if err != nil || origin != address {
			return false
		}
	}
	return true
}

func readDesktopPair(path, management string) desktopPair {
	var pair desktopPair
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &pair) != nil || pair.Management != management || !pair.valid() ||
		(pair.Ready != pair.Home && pair.Ready != pair.Office) {
		return desktopPair{}
	}
	return pair
}

func writeDesktopPair(path string, pair desktopPair) error {
	data, err := json.Marshal(pair)
	if err != nil {
		return err
	}
	return writeDesktopPreference(path, data)
}

func writeDesktopPreference(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".desktop-settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (p desktopPair) launchOrigin() string {
	// Enter through the public standby once its cookie is installed. It can
	// hand off to the primary, including when the primary has a fresh cookie jar.
	client := http.Client{Timeout: 1600 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	reachable := func(origin, node string) bool {
		response, err := client.Get(origin + "/v1/app/hub-pair/status")
		if err != nil {
			return false
		}
		defer response.Body.Close()
		var status protocol.HubProfile
		return response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&status) == nil &&
			status.ID == p.ID && status.Home == p.Home && status.Office == p.Office && status.Node == node
	}
	if p.Ready == p.Home && reachable(p.Home, protocol.HomeHub) {
		return p.Home
	}
	if reachable(p.Office, protocol.OfficeHub) {
		return p.Office
	}
	return p.Home
}
