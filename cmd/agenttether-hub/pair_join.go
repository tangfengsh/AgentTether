package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"agenttether/internal/protocol"
	"golang.org/x/crypto/nacl/box"
)

func pairJoin(args []string) error {
	var request protocol.HubJoinRequest
	flags := flag.NewFlagSet("pair-join", flag.ContinueOnError)
	originFlag := flags.String("primary", "", "primary Hub HTTPS URL")
	output := flags.String("output", "", "new private file for the received settings")
	flags.StringVar(&request.Name, "name", "", "standby display name")
	flags.StringVar(&request.Identity, "identity", "", "existing standby identity")
	flags.StringVar(&request.Web, "web", "", "standby mobile URL")
	flags.StringVar(&request.Worker, "worker", "", "standby Worker URL")
	flags.StringVar(&request.LAN, "lan", "", "standby LAN URL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	origin, err := protocol.Origin(*originFlag)
	if err != nil || *output == "" || request.Name == "" || flags.NArg() != 0 {
		return errors.New("provide the primary Hub HTTPS URL, the standby settings and a new output path")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

	grant, err := joinPrimary(ctx, client, origin, request, os.Stderr)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(file, "AGENTTETHER_CLUSTER_KEY=%s\nAGENTTETHER_CLUSTER_HUB_IDENTITY=%s\nAGENTTETHER_CLUSTER_PRIMARY_HUB_URL=%s\nAGENTTETHER_CLUSTER_PRIMARY_WEB_URL=%s\nAGENTTETHER_CLUSTER_STANDBY_HUB_URL=%s\nAGENTTETHER_CLUSTER_STANDBY_WEB_URL=%s\n",
		grant.Key, grant.Identity, grant.PrimaryWorker, grant.PrimaryWeb, grant.Worker, grant.Web)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(*output)
	}
	return err
}

func joinPrimary(ctx context.Context, client *http.Client, origin string, request protocol.HubJoinRequest, status io.Writer) (protocol.HubJoinGrant, error) {
	var grant protocol.HubJoinGrant
	public, private, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return grant, err
	}
	request.PublicKey = protocol.Encode(public[:])
	var challenge protocol.HubJoinChallenge
	if _, err := joinPost(ctx, client, origin+protocol.HubJoinRequestRoute, request, &challenge); err != nil {
		return grant, err
	}
	if !joinSecret(challenge.ID) || len(challenge.Code) != 6 || strings.ContainsFunc(challenge.Code, func(r rune) bool { return r < '0' || r > '9' }) {
		return grant, errors.New("invalid primary Hub enrollment response")
	}
	proof, err := openJoinCiphertext(challenge.Challenge, public, private)
	if err != nil || !joinSecret(string(proof)) {
		return grant, errors.New("the primary Hub did not return a valid enrollment challenge")
	}
	expiry := time.UnixMilli(challenge.ExpiresAt)
	if remaining := time.Until(expiry); remaining <= 0 || remaining > 11*time.Minute {
		return grant, errors.New("the Hub pair request has expired or the two clocks differ")
	}
	fmt.Fprintf(status, "Pairing code: %s\nIn the primary Hub management console, approve this standby with the same code.\n", challenge.Code)
	ctx, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	claim := protocol.HubJoinClaim{ID: challenge.ID, Proof: string(proof)}
	for {
		var response struct{ Grant string }
		code, err := joinPost(ctx, client, origin+protocol.HubJoinClaimRoute, claim, &response)
		if err != nil && (code != 0 && code < 500 || ctx.Err() != nil) {
			return grant, err
		}
		if err == nil && code == http.StatusOK {
			clear, err := openJoinCiphertext(response.Grant, public, private)
			if err != nil {
				return grant, err
			}
			if json.Unmarshal(clear, &grant) != nil || grant.HubJoinNode != request.HubJoinNode || !joinSecret(grant.Key) {
				return grant, errors.New("the authorized Hub settings do not match this standby")
			}
			web, webErr := protocol.Origin(grant.PrimaryWeb)
			worker, workerErr := protocol.Origin(grant.PrimaryWorker)
			if webErr != nil || workerErr != nil || web != grant.PrimaryWeb || worker != grant.PrimaryWorker || (origin != web && origin != worker) {
				return grant, errors.New("the primary Hub reported unexpected HTTPS addresses")
			}
			return grant, nil
		}
		select {
		case <-ctx.Done():
			return grant, errors.New("the Hub pair request expired before approval")
		case <-time.After(2 * time.Second):
		}
	}
}

func joinSecret(secret string) bool {
	raw, err := protocol.Decode(secret)
	return err == nil && len(raw) == 32 && protocol.Encode(raw) == secret
}

func openJoinCiphertext(value string, public, private *[32]byte) ([]byte, error) {
	raw, err := protocol.Decode(value)
	if err != nil {
		return nil, errors.New("invalid enrollment ciphertext")
	}
	plain, ok := box.OpenAnonymous(nil, raw, public, private)
	if !ok {
		return nil, errors.New("the enrollment ciphertext was not encrypted for this standby")
	}
	return plain, nil
}

func joinPost(ctx context.Context, client *http.Client, url string, input, output any) (int, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusAccepted:
		return resp.StatusCode, nil
	case http.StatusOK, http.StatusCreated:
		return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, 12<<10)).Decode(output)
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return resp.StatusCode, errors.New("online pairing is unavailable at this address; check the primary Hub version and HTTPS proxy")
	case http.StatusGone:
		return resp.StatusCode, errors.New("open a pairing window in the primary Hub's private management console, then retry")
	default:
		var problem struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&problem)
		return resp.StatusCode, fmt.Errorf("primary Hub enrollment HTTP %d %s", resp.StatusCode, problem.Error)
	}
}

func pairStatus(args []string) error {
	if len(args) != 3 {
		return errors.New("usage: pair-status PRIMARY_WEB STANDBY_WEB PRIVATE_SETTINGS")
	}
	settings, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}
	var expectedID string
	for _, line := range strings.Split(string(settings), "\n") {
		if secret, ok := strings.CutPrefix(line, "AGENTTETHER_CLUSTER_KEY="); ok && joinSecret(secret) {
			raw, _ := protocol.Decode(secret)
			digest := sha256.Sum256(raw)
			expectedID = protocol.Encode(digest[:])
		}
	}
	if expectedID == "" {
		return errors.New("missing Hub pair identity")
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	for {
		primary, standby := readJoinProfile(ctx, client, args[0]), readJoinProfile(ctx, client, args[1])
		if primary.ID == expectedID && standby.ID == expectedID && primary.Home == args[0] && standby.Home == args[0] &&
			primary.Office == args[1] && standby.Office == args[1] && primary.Node == protocol.HomeHub &&
			standby.Node == protocol.OfficeHub && primary.LastSyncAt > time.Now().Add(-time.Minute).UnixMilli() {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("both Hub roles and the first sync have not been verified yet")
		case <-time.After(time.Second):
		}
	}
}

type joinProfile struct {
	protocol.HubProfile
	LastSyncAt int64
}

func readJoinProfile(ctx context.Context, client *http.Client, address string) joinProfile {
	var profile joinProfile
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/v1/app/hub-pair/status", nil)
	if err != nil {
		return profile
	}
	resp, err := client.Do(req)
	if err != nil {
		return profile
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&profile)
	}
	return profile
}
