package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"agenttether/internal/protocol"
)

var errSwitchHub = errors.New("switching to another Hub in the pair")

type savedHubPair struct {
	Hub      string           `json:"hub"`
	DeviceID string           `json:"deviceId"`
	Pair     protocol.HubPair `json:"pair"`
}

func readHubPair(path string, cfg Config) protocol.HubPair {
	var saved savedHubPair
	if readLocalUpdate(path+".hub-pair.json", &saved) != nil || saved.Hub != cfg.Hub || saved.DeviceID != cfg.DeviceID || saved.Pair.Validate(cfg.Hub) != nil {
		return protocol.HubPair{}
	}
	return saved.Pair
}

func rememberHubPair(path string, cfg Config, pair protocol.HubPair) error {
	if err := pair.Validate(cfg.Hub); err != nil {
		return err
	}
	if readHubPair(path, cfg) == pair {
		return nil
	}
	return writeLocalUpdate(path+".hub-pair.json", savedHubPair{Hub: cfg.Hub, DeviceID: cfg.DeviceID, Pair: pair})
}

func officeWorkerAddresses(hub string, e protocol.WorkerEndpoints, pair protocol.HubPair) []workerAddress {
	addresses := workerAddresses(hub, e)
	if pair.OfficeWorker != "" && !slices.ContainsFunc(addresses, func(a workerAddress) bool { return a.origin == pair.OfficeWorker }) {
		addresses = append(addresses, workerAddress{origin: pair.OfficeWorker})
	}
	return addresses
}

func clusterWorkerAddresses(path string, cfg Config, first string) []workerAddress {
	pair := readHubPair(path, cfg)
	office := officeWorkerAddresses(cfg.Hub, readWorkerEndpoints(path, cfg), pair)
	if pair.ID == "" {
		return office
	}
	// Do not add the public home address twice if an existing installation also
	// published it as a fallback route.
	office = slices.DeleteFunc(office, func(a workerAddress) bool { return a.origin == pair.HomeWorker })
	home := workerAddress{origin: pair.HomeWorker}
	if first == protocol.OfficeHub {
		return append(office, home)
	}
	return append([]workerAddress{home}, office...)
}

func (w *taskWorker) acceptHubPair(ready protocol.Message) error {
	previous := readHubPair(w.path, w.identity)
	homeRoute := previous.ID != "" && w.route.origin == previous.HomeWorker
	if ready.HubPair == nil {
		if homeRoute {
			return errors.New("the primary Hub did not confirm the trusted Hub pair")
		}
		return nil
	}
	if err := ready.HubPair.Validate(w.identity.Hub); err != nil {
		return err
	}
	if homeRoute {
		if ready.HubNode != protocol.HomeHub || *ready.HubPair != previous {
			return errors.New("the primary Hub belongs to a different Hub pair")
		}
		return nil
	}
	if ready.HubNode != protocol.OfficeHub {
		return errors.New("expected the standby Hub")
	}
	if err := rememberHubPair(w.path, w.identity, *ready.HubPair); err != nil {
		return err
	}
	if previous != *ready.HubPair {
		w.nextHub = protocol.HomeHub
		return errSwitchHub
	}
	return nil
}

// Probe the standby node without opening a second command connection. The
// Worker closes its active stream before transferring the execution lease.
func (w *taskWorker) watchStandby(ctx context.Context, ready protocol.Message, switchTo chan<- string) {
	pair := ready.HubPair
	if pair == nil {
		return
	}
	router, client, err := newWorkerRouter(w.identity.Hub, w.identity.HubCertificate)
	if err != nil {
		return
	}
	defer router.CloseIdleConnections()
	media := attachmentTransport{client: client, key: w.media.key}
	node := protocol.HomeHub
	addresses := []workerAddress{{origin: pair.HomeWorker}}
	if ready.HubNode == protocol.HomeHub {
		node = protocol.OfficeHub
		addresses = officeWorkerAddresses(w.identity.Hub, readWorkerEndpoints(w.path, w.identity), *pair)
	}
	addresses = slices.DeleteFunc(addresses, func(a workerAddress) bool { return ready.HubNode == protocol.HomeHub && a.origin == pair.HomeWorker })
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var reachableSince time.Time
	for ctx.Err() == nil {
		result := w.checkStandby(ctx, router, media, *pair, node, addresses)
		if result.ID == "" {
			reachableSince = time.Time{}
		} else {
			if reachableSince.IsZero() {
				reachableSince = time.Now()
			}
			if result.Takeover || (node == protocol.HomeHub && time.Since(reachableSince) >= 12*time.Second) {
				select {
				case switchTo <- node:
				default:
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *taskWorker) checkStandby(ctx context.Context, router *workerRouter, media attachmentTransport, pair protocol.HubPair, node string, addresses []workerAddress) protocol.HubStandby {
	for _, address := range addresses {
		if err := router.use(address); err != nil {
			continue
		}
		request, cancel := context.WithTimeout(ctx, 1100*time.Millisecond)
		res, err := media.request(request, w.identity, "hub-standby", http.MethodGet, "/v1/workers/hub-standby?pair="+pair.ID, nil)
		if err != nil {
			cancel()
			continue
		}
		var status protocol.HubStandby
		err = json.NewDecoder(io.LimitReader(res.Body, 2048)).Decode(&status)
		res.Body.Close()
		cancel()
		if res.StatusCode == http.StatusOK && err == nil && status.ID == pair.ID && status.Node == node {
			return status
		}
	}
	return protocol.HubStandby{}
}
