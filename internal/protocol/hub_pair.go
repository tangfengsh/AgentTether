package protocol

import "errors"

const (
	OfficeHub = "office"
	HomeHub   = "home"
)

// HubPair is sent in a home enrollment invitation and over authenticated
// Worker connections. Both nodes use the original Hub as the signature audience.
type HubPair struct {
	ID           string `json:"id"`
	HomeWorker   string `json:"homeWorker"`
	OfficeWorker string `json:"officeWorker,omitempty"`
}

func (p HubPair) Validate(audience string) error {
	if !ValidDeviceID(p.ID) || p.HomeWorker == "" || p.HomeWorker == audience || p.HomeWorker == p.OfficeWorker {
		return errors.New("invalid Hub pair")
	}
	for _, route := range []string{p.HomeWorker, p.OfficeWorker} {
		if route == "" {
			continue
		}
		canonical, err := Origin(route)
		if err != nil || canonical != route || len(route) > 512 {
			return errors.New("Hub pair requires canonical HTTPS Worker addresses")
		}
	}
	return nil
}

func ValidHubNode(node string) bool { return node == HomeHub || node == OfficeHub }

type HubProfile struct {
	ID           string `json:"id"`
	Home         string `json:"home"`
	Office       string `json:"office"`
	Node         string `json:"node"`
	BrowserReady bool   `json:"browserReady,omitempty"`
}

type HubStandby struct {
	ID       string `json:"id"`
	Node     string `json:"node"`
	Takeover bool   `json:"takeover,omitempty"`
}

// TaskReceipt keeps the destination and durable execution state portable
// across the two authenticated Hub connections.
type TaskReceipt struct {
	BundleAvailable bool     `json:"bundleAvailable,omitempty"`
	Dispatch        Dispatch `json:"dispatch"`
	State           string   `json:"state"`
	UpdatedAt       int64    `json:"updatedAt"`
	Detail          string   `json:"detail,omitempty"`
}
