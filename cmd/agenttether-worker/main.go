package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agenttether/internal/protocol"
	"agenttether/internal/worker"
	"golang.org/x/term"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

const usage = "usage: agenttether-worker <setup|install|install-service|pair|run|run-service|update-check|project-add|project-remove|project-terminal|report-share|skills-sync|codex-path|observe-agents|observe-codex|claude-hooks|codex-hooks|codex-reply|bot-request>"

func run(ctx context.Context, args []string) error {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "version") {
		fmt.Println(protocol.ReleaseVersion)
		return nil
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "bot-request" {
		flags := flag.NewFlagSet("bot-request", flag.ContinueOnError)
		role := flags.String("role", "", "role requested by the current Agent")
		prompt := flags.String("prompt", "", "request for the Bot (or pass it on stdin)")
		channel := flags.String("channel", os.Getenv("AGENTTETHER_BOT_CHANNEL"), "current task's local request directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *channel == "" || !protocol.ValidID(*role) {
			return errors.New("usage: agenttether-worker bot-request --role review --prompt '...' (inside an authorized task)")
		}
		if *prompt == "" {
			data, err := io.ReadAll(io.LimitReader(os.Stdin, protocol.MaxPrompt+1))
			if err != nil {
				return err
			}
			*prompt = string(data)
		}
		text, err := worker.RequestBot(ctx, *channel, *role, *prompt)
		if err != nil {
			return err
		}
		fmt.Println(text)
		return nil
	}
	path, err := worker.ConfigPath()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	config := flags.String("config", path, "worker configuration file")
	switch args[0] {
	case "setup":
		expectedHub := flags.String("expect-hub", "", "required Hub identity of the paired Worker")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *config != path {
			return errors.New("usage: agenttether-worker setup [-expect-hub URL]")
		}
		return setupWorker(ctx, path, *expectedHub)
	case "install", "pair":
		hostname, _ := os.Hostname()
		hub := flags.String("hub", "", "Hub HTTPS URL")
		invite := flags.String("invite", "", "single-use invitation from the AgentTether console")
		expectedHub := flags.String("expect-hub", "", "required Hub identity in the invitation")
		name := flags.String("name", hostname, "device name")
		certificatePath := flags.String("tls-cert", "", "optional trusted Hub certificate in PEM format")
		project := flags.String("project", "", "optional allowed project directory for install")
		projectID := flags.String("project-id", "", "project ID required with -project")
		observe := flags.Bool("observe-agents", true, "share past and new local Agent sessions with the Hub owner")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || (*project == "") != (*projectID == "") {
			return errors.New("specify both -project and -project-id to authorize a project")
		}
		if args[0] == "install" && *config != path {
			return errors.New("install uses the current user's default config; use pair and run for a custom config")
		}
		if *expectedHub != "" {
			invitation, err := protocol.ParseWorkerInvite(*invite, time.Now().Unix())
			if err != nil {
				return err
			}
			if invitation.Hub != *expectedHub {
				return errors.New("the invitation belongs to a different Hub")
			}
		}
		if *invite != "" {
			if *hub != "" || *certificatePath != "" {
				return errors.New("-invite already provides the Hub and TLS settings")
			}
			if err := worker.PairWithInvite(ctx, *config, *name, *invite); err != nil {
				return err
			}
		} else {
			code, err := readPairingCode()
			if err != nil {
				return err
			}
			var certificate []byte
			if *certificatePath != "" {
				certificate, err = os.ReadFile(*certificatePath)
				if err != nil {
					return err
				}
				if strings.TrimSpace(string(certificate)) == "" {
					return errors.New("Hub certificate file is empty")
				}
			}
			if err := worker.Pair(ctx, *config, *hub, code, *name, string(certificate)); err != nil {
				return err
			}
		}
		if *project != "" {
			if err := authorizeProject(*config, *projectID, *projectID, *project); err != nil {
				return err
			}
		}
		if err := saveAgentObservation(*config, *observe); err != nil {
			return err
		}
		if args[0] == "install" {
			if err := worker.Install(ctx); err != nil {
				return err
			}
		}
		fmt.Println("Paired. Use the Hub device list to check whether the worker is online.")
		return nil
	case "install-service":
		expectedHub := flags.String("expect-hub", "", "required Hub identity of the paired Worker")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *config != path {
			return errors.New("usage: agenttether-worker install-service [-expect-hub URL]")
		}
		return worker.InstallForHub(ctx, *expectedHub)
	case "update-check":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("usage: agenttether-worker update-check")
		}
		fmt.Printf("Worker v%s\n", protocol.ReleaseVersion)
		plan, err := worker.CheckWorkerUpdate(ctx, *config)
		if err != nil {
			return fmt.Errorf("check the Hub for updates: %w", err)
		}
		fmt.Printf("Hub update policy: %s\n", plan.Mode)
		if plan.Release != nil {
			fmt.Printf("Available version: %s\n", plan.Release.Version)
		} else {
			fmt.Println("No newer version published for this computer.")
		}
		fmt.Printf("Checked: %s\n", time.UnixMilli(plan.CheckedAt).Local().Format(time.RFC3339))
		return nil
	case "run", "run-service":
		background := flags.Bool("background", false, "write Worker logs to the configuration directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		start := worker.Run
		if args[0] == "run-service" {
			start = worker.RunService
		}
		if !*background {
			return start(ctx, *config)
		}
		logDir := filepath.Join(filepath.Dir(*config), "logs")
		if err := os.MkdirAll(logDir, 0700); err != nil {
			return err
		}
		file, err := os.OpenFile(filepath.Join(logDir, "worker.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		defer file.Close()
		previousOutput := log.Writer()
		defer log.SetOutput(previousOutput)
		log.SetOutput(file)
		if args[0] == "run-service" {
			worker.HideWorkerServiceConsole()
		}
		err = start(ctx, *config)
		if err != nil {
			log.Print(err)
		}
		return err
	case "observe-agents", "observe-codex":
		disable := flags.Bool("disable", false, "disable manual session observation")
		home := flags.String("home", "", "absolute Codex home directory (defaults to CODEX_HOME or ~/.codex)")
		update := flags.Bool("update-service", false, "update the paired Windows Worker from this executable")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || (*home != "" && !filepath.IsAbs(*home)) {
			return errors.New("Codex home must be an absolute path")
		}
		if *update && (runtime.GOOS != "windows" || *config != path) {
			return errors.New("updating the Windows service uses the standard Worker configuration")
		}
		cfg, err := worker.Load(*config)
		if err != nil {
			return err
		}
		if *disable {
			cfg.ObserveSince = 0
			cfg.ObserveAllAgentSessions = false
		} else if args[0] == "observe-agents" {
			enableAgentObservation(&cfg)
		} else if cfg.ObserveSince == 0 {
			cfg.ObserveSince = time.Now().UnixMilli()
		}
		if *home != "" {
			cfg.CodexHome = *home
		}
		if err := worker.Save(*config, cfg); err != nil {
			return err
		}
		if *update {
			return worker.UpdateWindowsService(ctx)
		}
		return nil
	case "claude-hooks", "claude-question":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("usage: agenttether-worker claude-hooks [-config PATH]")
		}
		if args[0] == "claude-hooks" {
			return worker.WriteClaudeHookConfiguration(os.Stdout, *config)
		}
		// No output leaves the native permission prompt untouched.
		hookCtx, cancel := context.WithTimeout(ctx, protocol.ObservedQuestionWindow)
		defer cancel()
		_ = worker.HandleClaudeQuestionHook(hookCtx, *config, os.Stdin, os.Stdout)
		return nil
	case "codex-hooks":
		if len(args) != 1 {
			return errors.New("usage: agenttether-worker codex-hooks")
		}
		return worker.WriteHookConfiguration(os.Stdout)
	case "codex-hook":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		hookCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		// The hook only reports observations. A local failure must preserve Codex's approval prompt.
		if err := worker.CaptureHook(hookCtx, *config, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, "AgentTether observation unavailable")
		}
		fmt.Println("{}")
		return nil
	case "skills-sync":
		dir := flags.String("path", "", "propose a local directory for review in Skill Center")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || !filepath.IsAbs(*dir) {
			return errors.New("usage: agenttether-worker skills-sync -path ABSOLUTE_PATH")
		}
		return worker.ConfigureSkillDirectory(*config, *dir)
	case "codex-path":
		binary := flags.String("path", "", "absolute path to a native Codex executable")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if !filepath.IsAbs(*binary) || flags.NArg() != 0 {
			return errors.New("specify an absolute Codex path")
		}
		info, err := os.Stat(*binary)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("Codex path must be a regular file")
		}
		cfg, err := worker.Load(*config)
		if err != nil {
			return err
		}
		cfg.CodexBinary = *binary
		return worker.Save(*config, cfg)
	case "project-add":
		id := flags.String("id", "", "project ID")
		name := flags.String("name", "", "project display name (defaults to ID)")
		dir := flags.String("path", "", "absolute path on this computer")
		observeOnly := flags.Bool("observe-only", false, "authorize access to local Codex sessions only")
		includeExisting := flags.Bool("include-existing", false, "import progress from existing Codex sessions in this project")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || (*includeExisting && !*observeOnly) {
			return errors.New("-include-existing requires -observe-only")
		}
		if *name == "" {
			*name = *id
		}
		if *observeOnly {
			cfg, err := worker.Load(*config)
			if err != nil {
				return err
			}
			if err := cfg.AddObservedProject(*id, *name, *dir, *includeExisting); err != nil {
				return err
			}
			return worker.Save(*config, cfg)
		}
		return authorizeProject(*config, *id, *name, *dir)
	case "project-remove":
		id := flags.String("id", "", "project ID")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		cfg, err := worker.Load(*config)
		if err != nil {
			return err
		}
		if !cfg.RemoveProject(*id) {
			return errors.New("project not found")
		}
		return worker.Save(*config, cfg)
	case "project-terminal":
		id := flags.String("id", "", "locally authorized project ID")
		enable := flags.Bool("enable", false, "allow Hub owners to open a full shell under this OS account (not sandboxed)")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *id == "" {
			return errors.New("provide -id")
		}
		cfg, err := worker.Load(*config)
		if err != nil {
			return err
		}
		for i, p := range cfg.Projects {
			if p.ID == *id && !p.ObserveOnly {
				if *enable {
					if _, err := cfg.ResolveProject(*id); err != nil {
						return err
					}
				}
				cfg.Projects[i].Terminal = *enable
				return worker.Save(*config, cfg)
			}
		}
		return errors.New("choose a locally authorized dispatch project")
	case "report-share":
		address := flags.String("url", "", "base URL of a local read-only report, such as http://127.0.0.1:8790/")
		disable := flags.Bool("disable", false, "revoke access to this report source")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *address == "" {
			return errors.New("provide -url")
		}
		cfg, err := worker.Load(*config)
		if err != nil {
			return err
		}
		if err := cfg.ShareLocalReport(*address, !*disable); err != nil {
			return err
		}
		return worker.Save(*config, cfg)
	case "codex-reply":
		project := flags.String("project", "", "locally authorized project ID")
		thread := flags.String("thread", "", "existing Codex thread ID")
		disable := flags.Bool("disable", false, "block remote replies to this thread")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *project == "" {
			return errors.New("provide -project and -thread")
		}
		cfg, err := worker.Load(*config)
		if err != nil {
			return err
		}
		if err := cfg.AllowCodexReply(*project, *thread, !*disable); err != nil {
			return err
		}
		return worker.Save(*config, cfg)
	default:
		return errors.New(usage)
	}
}

func enableAgentObservation(cfg *worker.Config) {
	if cfg.ObserveSince == 0 {
		cfg.ObserveSince = time.Now().UnixMilli()
	}
	cfg.ObserveAllAgentSessions = true
}

func saveAgentObservation(path string, enabled bool) error {
	cfg, err := worker.Load(path)
	if err != nil {
		return err
	}
	if enabled {
		enableAgentObservation(&cfg)
	} else {
		cfg.ObserveSince = 0
		cfg.ObserveAllAgentSessions = false
	}
	return worker.Save(path, cfg)
}

func readPairingCode() (string, error) {
	return readSecret("Pairing code: ", 256)
}

func readSecret(prompt string, limit int64) (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, prompt)
		code, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return strings.TrimSpace(string(code)), err
	}
	code, err := bufio.NewReader(io.LimitReader(os.Stdin, limit)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(code), nil
}

func authorizeProject(configPath, id, name, root string) error {
	cfg, err := worker.Load(configPath)
	if err != nil {
		return err
	}
	if err := cfg.AddProject(id, name, root); err != nil {
		return err
	}
	return worker.Save(configPath, cfg)
}
