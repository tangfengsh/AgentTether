package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"agenttether/internal/desktophubs"
	"agenttether/internal/protocol"
)

func TestDesktopSharedHubSurvivesPairHistory(t *testing.T) {
	for _, tc := range []struct {
		name, role      string
		paired, grouped bool
	}{
		{"same owner", "所有者", true, true},
		{"shared login", "fanson", true, false},
		{"no longer paired", "所有者", false, false},
		{"former standby now shared", "fanson", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pair := desktopPair{Management: "https://local.test:8443", ID: protocol.Token()}
			node := func(role string) *httptest.Server {
				return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Path != "/v1/app/hub-pair/status" {
						t.Error("unexpected pair probe")
					}
					if role == protocol.OfficeHub && !tc.paired {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(protocol.HubProfile{ID: pair.ID, Home: pair.Home, Office: pair.Office, Node: role})
				}))
			}
			home, office := node(protocol.HomeHub), node(protocol.OfficeHub)
			defer home.Close()
			defer office.Close()
			pair.Home, pair.Office, pair.Ready = home.URL, office.URL, home.URL
			origin, verified := pair.launchOrigin(home.Client())
			if origin != home.URL || verified != tc.paired {
				t.Fatalf("launch=%s verified=%t", origin, verified)
			}
			s := hubSwitcher{directory: desktophubs.Load(pair.Management, nil), verifiedPair: verified}
			s.directory.Visit(home.URL, []desktophubs.Hub{{Origin: home.URL, Role: "所有者"}})
			s.directory.Visit(office.URL, []desktophubs.Hub{{Origin: office.URL, Name: "Mac mini", Role: tc.role}})
			display := s.displayPair(pair)
			rows := s.directory.Choices(home.URL, display.Home, display.Office, display.Ready)
			if tc.grouped {
				if len(rows) != 2 || rows[1].Origin != home.URL {
					t.Fatal(rows)
				}
			} else if len(rows) != 3 || rows[2].Origin != office.URL || rows[2].Role != tc.role || display.ID != "" {
				t.Fatal(rows)
			}
		})
	}
}
