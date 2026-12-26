package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"agenttether/internal/protocol"
)

// dispatch submits the standard task JSON and takes the source thread from
// Codex's shell environment when the caller does not supply either origin.
func dispatch(args []string) error {
	flags := flag.NewFlagSet("dispatch", flag.ContinueOnError)
	endpoint := flags.String("hub", os.Getenv("AGENTTETHER_HUB_URL"), "private Hub HTTPS origin")
	ca := flags.String("ca-file", "", "optional private Hub CA certificate")
	role := flags.String("role", "", "optional Bot role bound by the target project or computer")
	if err := flags.Parse(args); err != nil {
		return err
	}
	origin, err := protocol.Origin(*endpoint)
	if err != nil || flags.NArg() != 0 {
		return errors.New("provide the private Hub HTTPS origin with -hub")
	}
	token := os.Getenv("AGENTTETHER_ADMIN_TOKEN")
	if credential, err := protocol.Decode(token); err != nil || len(credential) != 32 {
		return errors.New("set AGENTTETHER_ADMIN_TOKEN")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, (64<<10)+1))
	if err != nil {
		return err
	}
	var task map[string]json.RawMessage
	if len(data) > 64<<10 || json.Unmarshal(data, &task) != nil || task == nil {
		return errors.New("expected a task JSON object on stdin")
	}
	if *role != "" {
		if !protocol.ValidID(*role) || task["bot"] != nil {
			return errors.New("provide a valid role once, using either -role or the task bot field")
		}
		task["bot"], _ = json.Marshal(map[string]string{"mode": "role", "role": *role})
	}
	if task["originSessionId"] == nil && task["originThreadId"] == nil {
		thread := os.Getenv("CODEX_THREAD_ID")
		if !protocol.ValidID(thread) {
			return errors.New("provide originSessionId or run dispatch from a synchronized Codex conversation")
		}
		task["originThreadId"], _ = json.Marshal(thread)
	}
	data, err = json.Marshal(task)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	if *ca != "" {
		pem, err := os.ReadFile(*ca)
		if err != nil {
			return err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return errors.New("invalid Hub CA certificate")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		client.Transport = transport
	}
	req, err := http.NewRequest(http.MethodPost, origin+"/v1/admin/tasks", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
		if err != nil {
			return err
		}
		return fmt.Errorf("Hub returned HTTP %d: %s", res.StatusCode, bytes.TrimSpace(body))
	}
	_, err = io.Copy(os.Stdout, res.Body)
	return err
}
