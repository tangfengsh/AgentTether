package codex

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"strings"
	"sync/atomic"

	"agenttether/internal/agentprocess"
	"agenttether/internal/protocol"
)

// LocalAppServer runs the installed Codex CLI under the Worker account for
// persisted conversations when Desktop doesn't expose its shared socket.
type LocalAppServer struct {
	home    string
	address string
	token   string
	ctx     context.Context
	stop    context.CancelFunc
	done    chan struct{}
	turns   atomic.Int32
}

func StartLocalAppServer(startup, lifetime context.Context, configured, home string) (*LocalAppServer, error) {
	binary, err := BinaryPath(configured)
	if err != nil {
		return nil, err
	}
	token := protocol.Token()
	digest := sha256.Sum256([]byte(token))
	// The port belongs to this child from bind onward. Only the digest is on
	// its command line, and the client never sends its token through a proxy.
	cmd := exec.Command(binary, "app-server", "--listen", "ws://127.0.0.1:0",
		"--ws-auth", "capability-token", "--ws-token-sha256", hex.EncodeToString(digest[:]))
	cmd.Dir = home
	cmd.Env = append(cmd.Environ(), "CODEX_HOME="+home, "CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED=1", "NO_COLOR=1")
	cmd.Stdout = io.Discard
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	agentprocess.Prepare(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	kill, err := agentprocess.Contain(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	ctx, stop := context.WithCancel(lifetime)
	server := &LocalAppServer{home: home, token: token, ctx: ctx, stop: stop, done: make(chan struct{})}
	banner := make(chan string, 1)
	go readAppServerAddress(stderr, banner)
	go func() {
		_ = cmd.Wait()
		close(server.done)
		stop()
	}()
	go func() {
		<-ctx.Done()
		kill()
	}()
	select {
	case server.address = <-banner:
		return server, nil
	case <-server.done:
		return nil, fmt.Errorf("Codex App Server exited during startup (exit %d)", cmd.ProcessState.ExitCode())
	case <-startup.Done():
		server.Close()
		return nil, startup.Err()
	case <-lifetime.Done():
		server.Close()
		return nil, lifetime.Err()
	}
}

func readAppServerAddress(stderr io.Reader, ready chan<- string) {
	lines := bufio.NewScanner(stderr)
	lines.Buffer(make([]byte, 4096), 128<<10)
	for lines.Scan() {
		value, ok := strings.CutPrefix(strings.TrimSpace(lines.Text()), "listening on: ws://")
		if !ok {
			continue
		}
		address, err := netip.ParseAddrPort(value)
		if err == nil && address.Addr() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) && address.Port() != 0 {
			ready <- address.String()
			break
		}
	}
	_, _ = io.Copy(io.Discard, stderr)
}

func (s *LocalAppServer) Endpoint() DesktopEndpoint {
	return DesktopEndpoint{local: s}
}

func (s *LocalAppServer) Serves(home string) bool {
	return s != nil && s.home == home && s.ctx.Err() == nil
}

func (s *LocalAppServer) RunningTurns() bool {
	return s != nil && s.turns.Load() != 0
}

func (s *LocalAppServer) Close() {
	s.stop()
	<-s.done
}

func (f desktopFrame) completedTurn(threadID string) string {
	if f.Method != "turn/completed" {
		return ""
	}
	var data struct {
		ThreadID string
		Turn     struct{ ID string }
	}
	if json.Unmarshal(f.Params, &data) != nil || data.ThreadID != threadID {
		return ""
	}
	return data.Turn.ID
}

func (s *LocalAppServer) followTurn(client *desktopClient, threadID, turnID string) {
	s.turns.Add(1)
	go func() {
		defer s.turns.Add(-1)
		defer client.connection.CloseNow()
		for {
			var event desktopFrame
			if err := client.read(s.ctx, &event); err != nil || event.completedTurn(threadID) == turnID {
				return
			}
		}
	}()
}

func ProbeDesktop(ctx context.Context, endpoint DesktopEndpoint) error {
	client, err := openDesktopClient(ctx, endpoint)
	if err != nil {
		return err
	}
	return client.connection.CloseNow()
}
