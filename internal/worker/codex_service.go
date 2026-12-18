package worker

import (
	"context"
	"log"
	"path/filepath"
	"runtime"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
)

type codexServiceCheck struct {
	state protocol.CodexService
	at    time.Time
}

func desktopSocket(home string) string {
	return filepath.Join(home, "app-server-control", "app-server-control.sock")
}

func (w *taskWorker) codexEndpoint(home string) codex.DesktopEndpoint {
	socket := desktopSocket(home)
	if local := w.localCodex.Load(); local.Serves(home) {
		return local.Endpoint().WithDesktopSocket(socket)
	}
	return codex.ControlSocket(socket)
}

func (w *taskWorker) codexServiceState() protocol.CodexService {
	check := w.codexService.Load()
	if check == nil {
		return protocol.CodexServiceChecking
	}
	if time.Since(check.at) > 35*time.Second {
		return protocol.CodexServiceUnavailable
	}
	return check.state
}

func (w *taskWorker) reportCodexService(state protocol.CodexService) {
	previous := w.codexService.Swap(&codexServiceCheck{state: state, at: time.Now()})
	if previous == nil || previous.state != state {
		w.notify()
	}
}

func (w *taskWorker) refreshCodexService() {
	ticker := time.NewTicker(12 * time.Second)
	defer ticker.Stop()
	defer func() {
		if local := w.localCodex.Swap(nil); local != nil {
			local.Close()
		}
	}()
	var lastError string
	var lastRuntimeCheck, lastModelCheck time.Time
	for w.ctx.Err() == nil {
		state, err := w.checkCodexService()
		w.reportCodexService(state)
		if state == protocol.CodexServiceUnavailable && time.Since(lastModelCheck) >= time.Minute {
			lastModelCheck = time.Now()
			if cfg, loadErr := w.loadConfig(); loadErr == nil && len(cfg.Projects) > 0 {
				if models, ok := codex.CLIModels(w.ctx, cfg.CodexBinary); ok {
					w.models.Store(&models)
					w.notify()
				}
			}
		}
		if err != nil && w.ctx.Err() == nil && err.Error() != lastError {
			lastError = err.Error()
			log.Printf("Codex reply service: %v", err)
		} else if err == nil {
			lastError = ""
		}
		if runtime.GOOS == "windows" && time.Since(lastRuntimeCheck) >= time.Minute {
			lastRuntimeCheck = time.Now()
			w.refreshCodexRuntime()
		}
		select {
		case <-w.ctx.Done():
		case <-ticker.C:
		}
	}
}

func (w *taskWorker) refreshCodexRuntime() {
	cfg, err := w.loadConfig()
	if err != nil || cfg.ObserveSince == 0 || (!cfg.ObserveAllAgentSessions && len(cfg.Projects) == 0) {
		w.codexRuntime.Store(nil)
		return
	}
	home, err := codexHome(cfg.CodexHome)
	if err != nil {
		return
	}
	info := inspectCodexRuntime(w.ctx, cfg.CodexBinary, home)
	if info != nil {
		previous := w.codexRuntime.Swap(info)
		if previous == nil || *previous != *info {
			w.notify()
		}
	}
}

func (w *taskWorker) checkCodexService() (protocol.CodexService, error) {
	cfg, err := w.loadConfig()
	if err != nil || cfg.ObserveSince == 0 || (!cfg.ObserveAllAgentSessions && len(cfg.Projects) == 0) {
		return protocol.CodexServiceUnavailable, err
	}
	home, err := codexHome(cfg.CodexHome)
	if err != nil {
		return protocol.CodexServiceUnavailable, err
	}
	local := w.localCodex.Load()
	if local != nil && !local.Serves(home) && !local.RunningTurns() && !w.replying.Load() {
		w.localCodex.Store(nil)
		local.Close()
		local = nil
	}
	endpoint := w.codexEndpoint(home)
	if err := w.probeCodex(endpoint); err == nil {
		if local.Serves(home) {
			return protocol.CodexServiceWorker, nil
		}
		return protocol.CodexServiceDesktop, nil
	} else if runtime.GOOS != "windows" || local != nil {
		return protocol.CodexServiceUnavailable, err
	}
	w.reportCodexService(protocol.CodexServiceChecking)
	startup, cancel := context.WithTimeout(w.ctx, 12*time.Second)
	defer cancel()
	local, err = codex.StartLocalAppServer(startup, w.ctx, cfg.CodexBinary, home)
	if err != nil {
		return protocol.CodexServiceUnavailable, err
	}
	if err := w.probeCodex(local.Endpoint()); err != nil {
		local.Close()
		return protocol.CodexServiceUnavailable, err
	}
	w.localCodex.Store(local)
	return protocol.CodexServiceWorker, nil
}

func (w *taskWorker) probeCodex(endpoint codex.DesktopEndpoint) error {
	ctx, cancel := context.WithTimeout(w.ctx, 4*time.Second)
	defer cancel()
	models, err := codex.DesktopModels(ctx, endpoint)
	if err != nil {
		return err
	}
	w.models.Store(&models)
	return nil
}
