package codex

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNativeLocalCodexAppServer(t *testing.T) {
	binary := os.Getenv("AGENTTETHER_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set AGENTTETHER_TEST_CODEX_BINARY to verify authenticated loopback against Codex")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	server, err := StartLocalAppServer(ctx, ctx, binary, home)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if conn, _, err := websocket.Dial(ctx, "ws://"+server.address, nil); err == nil {
		_ = conn.CloseNow()
		t.Fatal("the local service accepted a connection without its capability token")
	}
	if err := ProbeDesktop(ctx, server.Endpoint()); err != nil {
		t.Fatalf("could not initialize an authenticated connection: %v", err)
	}
}
