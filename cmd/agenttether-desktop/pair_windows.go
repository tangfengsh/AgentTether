package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"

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

// A remembered pair can outlive the deployment. Only collapse the menu when
// both servers still confirm the same pair. Probe concurrently so an offline
// endpoint adds at most one timeout. These requests carry no WebView cookies.
func (p desktopPair) launchOrigin(client *http.Client) (string, bool) {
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
	home := make(chan bool, 1)
	go func() { home <- reachable(p.Home, protocol.HomeHub) }()
	officeOK := reachable(p.Office, protocol.OfficeHub)
	homeOK := <-home
	if officeOK && (!homeOK || p.Ready != p.Home) {
		return p.Office, homeOK
	}
	return p.Home, homeOK && officeOK
}
