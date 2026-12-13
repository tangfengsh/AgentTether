package hub

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agenttether/internal/protocol"
)

func TestExpiredCodeAndConcurrentRedemption(t *testing.T) {
	ctx := context.Background()
	h, err := New(filepath.Join(t.TempDir(), "hub.db"), "https://hub.example.com", protocol.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	now := time.Now().Unix()
	redeem := func(code string) error {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		device := protocol.Device{ID: protocol.DeviceID(pub), Name: "Test", Platform: "windows"}
		return h.enroll(ctx, code, now, device, pub)
	}
	expired, err := h.createCode(ctx, now-100, now-1)
	if err != nil {
		t.Fatal(err)
	}
	if err := redeem(expired); !errors.Is(err, errPairing) {
		t.Fatalf("expired code: %v", err)
	}
	valid, err := h.createCode(ctx, now, now+100)
	if err != nil {
		t.Fatal(err)
	}
	var attempts sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		attempts.Go(func() { results <- redeem(valid) })
	}
	attempts.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, errPairing) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("one code enrolled %d devices", successes)
	}
}
