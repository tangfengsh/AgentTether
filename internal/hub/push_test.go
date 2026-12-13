package hub

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agenttether/internal/protocol"
)

func TestHarmonyPushUsesV3AndSignedClickIntent(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "account.json")
	key := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	content, err := json.Marshal(map[string]string{"key_id": "fixture-key", "sub_account": "fixture-account", "private_key": key})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigurePush(PushOptions{HarmonyProject: "project123", HarmonyCategory: "MARKETING",
		HarmonyServiceAccount: file, HarmonyTest: true}); err != nil {
		t.Fatal(err)
	}
	h.push.client.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://push-api.cloud.huawei.com/v3/project123/messages:send" || r.Header.Get("push-type") != "0" {
			t.Fatalf("incorrect HarmonyOS endpoint or message type")
		}
		jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		parts := strings.Split(jwt, ".")
		if !ok || len(parts) != 3 {
			t.Fatal("missing service-account assertion")
		}
		signature, err := protocol.Decode(parts[2])
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPSS(&private.PublicKey, crypto.SHA256, sum[:], signature,
			&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Payload struct {
				Notification struct {
					ClickAction struct {
						ActionType int
						Data       pushRoute
					}
				}
			}
			PushOptions struct{ TestMessage bool }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Payload.Notification.ClickAction.ActionType != 0 ||
			body.Payload.Notification.ClickAction.Data != (pushRoute{SessionID: "t-compile", ApprovalID: "approval-1"}) || !body.PushOptions.TestMessage {
			t.Fatalf("invalid notification intent: %+v", body)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"80000000"}`))}, nil
	})
	if result := h.push.send(context.Background(), registration{Provider: "harmony", Address: strings.Repeat("a", 64)},
		pushMessage{Title: "AgentTether", Body: "审批", Data: pushRoute{SessionID: "t-compile", ApprovalID: "approval-1"}}); result != pushSent {
		t.Fatalf("HarmonyOS push was not accepted: %d", result)
	}
}

func TestWebPushRejectsUnknownDestinations(t *testing.T) {
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://example.test", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	private, public, err := GenerateWebPushKeys()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ConfigurePush(PushOptions{WebPublic: public, WebPrivate: private, WebContact: "mailto:admin@example.test"}); err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	input := registration{Provider: "web", Address: "https://fcm.googleapis.com/send/fixture", Key: protocol.Encode(key.PublicKey().Bytes()), Auth: protocol.Encode(make([]byte, 16))}
	if !validRegistration(input, "web") {
		t.Fatal("valid subscription rejected")
	}
	for _, address := range []string{"https://127.0.0.1:9443/admin", "https://fcm.googleapis.com.example.test/send", "http://fcm.googleapis.com/send", "https://admin@fcm.googleapis.com/send"} {
		input.Address = address
		if validRegistration(input, "web") {
			t.Fatalf("unexpected push target accepted: %s", address)
		}
	}
}
