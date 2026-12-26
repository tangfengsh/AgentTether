package worker

import (
	"context"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"agenttether/internal/protocol"
	"github.com/aymanbagabas/go-pty"
)

type toolKey struct{ login, project, task, thread, agent, cwd, handle string }
type workspaceTools struct {
	mu       sync.Mutex
	shells   map[toolKey]*remoteShell
	browsers map[toolKey]*previewBrowser
}

func (t *workspaceTools) busy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.shells) > 0 || len(t.browsers) > 0
}

type remoteShell struct {
	mu        sync.Mutex
	device    pty.Pty
	cancel    context.CancelFunc
	lastInput time.Time
	next      int64
	output    []byte
	exited    bool
}

func (s *remoteShell) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.output = append(s.output, p...)
	if len(s.output) > 65536 {
		s.output = append([]byte(nil), s.output[len(s.output)-65536:]...)
	}
	return len(p), nil
}

func startShell(parent context.Context, cwd string) (*remoteShell, error) {
	device, err := pty.New()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	_ = device.Resize(100, 32)
	shell, args := "/bin/sh", []string{"-i"}
	if runtime.GOOS == "windows" {
		shell = os.Getenv("COMSPEC")
		if shell == "" {
			shell = "cmd.exe"
		}
		args = []string{"/D", "/Q"}
	}
	cmd := device.CommandContext(ctx, shell, args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "TERM=dumb", "NO_COLOR=1")
	if err := cmd.Start(); err != nil {
		cancel()
		device.Close()
		return nil, err
	}
	s := &remoteShell{device: device, cancel: cancel, lastInput: time.Now()}
	go func() { _, _ = io.Copy(s, device) }()
	go func() {
		_ = cmd.Wait()
		s.mu.Lock()
		s.exited = true
		s.mu.Unlock()
		_ = device.Close()
		cancel()
	}()
	return s, nil
}

func (t *workspaceTools) watchShell(w *taskWorker, k toolKey, s *remoteShell) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			cfg, err := w.loadConfig()
			p, ok := cfg.workspace(k.project)
			_, valid := cfg.ResolveProject(k.project)
			s.mu.Lock()
			idle := time.Since(s.lastInput)
			keep := idle < 10*time.Minute && (!s.exited || idle < time.Minute)
			s.mu.Unlock()
			if err == nil && valid == nil && ok && p.Terminal && keep {
				t.mu.Lock()
				present := t.shells[k] == s
				t.mu.Unlock()
				if present {
					continue
				}
			}
		case <-w.ctx.Done():
		}
		t.mu.Lock()
		if t.shells[k] == s {
			delete(t.shells, k)
		}
		t.mu.Unlock()
		s.cancel()
		return
	}
}

func (t *workspaceTools) terminal(ctx context.Context, w *taskWorker, k toolKey, r protocol.WorkspaceRequest) (*protocol.WorkspaceResult, string) {
	t.mu.Lock()
	if t.shells == nil {
		t.shells = make(map[toolKey]*remoteShell)
	}
	s := t.shells[k]
	if r.Kind == "terminal-close" {
		if s != nil {
			delete(t.shells, k)
			s.cancel()
		}
		t.mu.Unlock()
		return &protocol.WorkspaceResult{Exited: true}, ""
	}
	if s == nil && r.Kind == "terminal-open" {
		if len(t.shells) >= 3 {
			t.mu.Unlock()
			return nil, "workspace_busy"
		}
		var err error
		s, err = startShell(w.ctx, k.cwd)
		if err != nil {
			t.mu.Unlock()
			return nil, "terminal_start"
		}
		t.shells[k] = s
		w.executions.Go(func() { t.watchShell(w, k, s) })
	}
	t.mu.Unlock()
	if s == nil {
		return nil, "terminal_closed"
	}
	if r.Kind == "terminal-input" {
		s.mu.Lock()
		if s.exited || r.Sequence != s.next+1 {
			s.mu.Unlock()
			return nil, "workspace_sequence"
		}
		s.next = r.Sequence
		s.lastInput = time.Now()
		s.mu.Unlock()
		written := make(chan error, 1)
		go func() { _, err := io.WriteString(s.device, r.Input); written <- err }()
		select {
		case err := <-written:
			if err != nil {
				return nil, "terminal_closed"
			}
		case <-ctx.Done():
			s.cancel()
			return nil, "terminal_closed"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &protocol.WorkspaceResult{Text: strings.ToValidUTF8(string(s.output), "�"), Sequence: s.next, Exited: s.exited}, ""
}
