package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agenttether/internal/hub"
	"agenttether/internal/protocol"
)

func main() {
	if command := nativeBootCommand(os.Args[1:]); command != nil {
		if err := command(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) >= 2 {
		var command func([]string) error
		switch os.Args[1] {
		case "dispatch":
			command = dispatch
		case "pair-join":
			command = pairJoin
		case "primary-release":
			command = primaryReleaseCommand
		case "primary-updater":
			command = primaryUpdaterCommand
		case "pair-status":
			command = pairStatus
		}
		if command != nil {
			if err := command(os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
				log.Fatal(err)
			}
			return
		}
	}
	if len(os.Args) >= 2 && (os.Args[1] == "worker-release" || os.Args[1] == "desktop-release") {
		if err := binaryReleaseCommand(os.Args[1], os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--supports-primary-updater" {
		if supportedPrimaryUpdater() {
			fmt.Println("yes")
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(protocol.ReleaseVersion)
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--supports-shared-public-url" || os.Args[1] == "--supports-hub-roles" || os.Args[1] == "--supports-online-hub-pairing") {
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "token" {
		fmt.Println(protocol.Token())
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "webpush-keys" {
		private, public, err := hub.GenerateWebPushKeys()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("AGENTTETHER_WEB_PUSH_PUBLIC=%s\nAGENTTETHER_WEB_PUSH_PRIVATE=%s\n", public, private)
		return
	}
	var config string
	switch {
	case len(os.Args) >= 2 && os.Args[1] == "local":
		var err error
		config, err = localConfig(os.Args[2:])
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Fprintf(os.Stderr, "Using Hub settings and administrator token in %s\n", config)
	case len(os.Args) == 3 && os.Args[1] == "--env-file":
		config = os.Args[2]
		if config == "" {
			log.Fatal("expected a settings path after --env-file")
		}
	case len(os.Args) != 1:
		log.Fatal("usage: agenttether-hub [local [-dir DIRECTORY] [-port PORT]|--env-file FILE|token|webpush-keys|worker-release]")
	}
	if err := runConfiguredHub(config); err != nil {
		log.Fatal(err)
	}
}

func runConfiguredHub(config string) error {
	if config != "" {
		if err := loadHubEnv(config); err != nil {
			return err
		}
		if path := os.Getenv("AGENTTETHER_LOG_FILE"); path != "" {
			output, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			previous := log.Writer()
			log.SetOutput(output)
			defer func() {
				log.SetOutput(previous)
				output.Close()
			}()
			if err := run(); err != nil {
				log.Print(err)
				return err
			}
			return nil
		}
	}
	return run()
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func clusterOptions() (hub.ClusterOptions, error) {
	role := env("AGENTTETHER_CLUSTER_ROLE", os.Getenv("AGENTTETHER_CLUSTER_NODE"))
	switch role {
	case "primary":
		role = protocol.HomeHub
	case "standby":
		role = protocol.OfficeHub
	}
	primaryURL := env("AGENTTETHER_CLUSTER_PRIMARY_HUB_URL", os.Getenv("AGENTTETHER_CLUSTER_HOME_WORKER"))
	standbyURL := env("AGENTTETHER_CLUSTER_STANDBY_HUB_URL", os.Getenv("AGENTTETHER_CLUSTER_OFFICE_WORKER"))
	options := hub.ClusterOptions{
		Node: role, Key: os.Getenv("AGENTTETHER_CLUSTER_KEY"),
		WorkerIdentity: env("AGENTTETHER_CLUSTER_HUB_IDENTITY", os.Getenv("AGENTTETHER_CLUSTER_WORKER_IDENTITY")),
		HomeWorker:     primaryURL, OfficeWorker: standbyURL,
		HomeWeb:   env("AGENTTETHER_CLUSTER_PRIMARY_WEB_URL", env("AGENTTETHER_CLUSTER_HOME_WEB", primaryURL)),
		OfficeWeb: env("AGENTTETHER_CLUSTER_STANDBY_WEB_URL", env("AGENTTETHER_CLUSTER_OFFICE_WEB", standbyURL)),
		OfficeLAN: env("AGENTTETHER_CLUSTER_STANDBY_LAN_URL", os.Getenv("AGENTTETHER_CLUSTER_OFFICE_LAN")),
	}
	if path := os.Getenv("AGENTTETHER_CLUSTER_PEER_CA"); path != "" {
		certificate, err := os.ReadFile(path)
		if err != nil {
			return options, fmt.Errorf("read Hub pair CA: %w", err)
		}
		options.PeerCA = certificate
	}
	certificate, err := base64.StdEncoding.DecodeString(env("AGENTTETHER_CLUSTER_STANDBY_CERT_BASE64", os.Getenv("AGENTTETHER_CLUSTER_OFFICE_CERT_BASE64")))
	if err != nil {
		return options, fmt.Errorf("read standby Hub certificate: %w", err)
	}
	options.OfficeCertificate = string(certificate)
	return options, nil
}

func run() error {
	adminOrigin := os.Getenv("AGENTTETHER_PUBLIC_URL")
	database := env("AGENTTETHER_DB", "agenttether.db")
	if id := os.Getenv("AGENTTETHER_PRIMARY_DB_PIN"); id != "" {
		release, err := guardPrimaryDatabase(database, id)
		if err != nil {
			return err
		}
		defer release()
	}
	s, err := hub.New(database, adminOrigin, os.Getenv("AGENTTETHER_ADMIN_TOKEN"))
	if err != nil {
		return err
	}
	defer s.Close()
	if os.Getenv("AGENTTETHER_COMPUTER_FOLDERS") == "1" {
		s.EnableComputerFolders()
	}
	if err := s.ServeWeb(os.Getenv("AGENTTETHER_WEB_DIR")); err != nil {
		return fmt.Errorf("serve Web: %w", err)
	}
	if err := s.SetWindowsWorkerPackage(os.Getenv("AGENTTETHER_WINDOWS_WORKER_ZIP")); err != nil {
		return fmt.Errorf("configure Windows Worker package: %w", err)
	}
	workerDir, workerKey := os.Getenv("AGENTTETHER_WORKER_RELEASE_DIR"), os.Getenv("AGENTTETHER_WORKER_RELEASE_PUBLIC_KEY")
	// A signed native Hub bundle can carry updates for the local Workers.
	// Explicit publisher configuration always takes precedence.
	if web := os.Getenv("AGENTTETHER_WEB_DIR"); web != "" && workerDir == "" && workerKey == "" && protocol.WorkerReleaseKey != "" {
		bundled := filepath.Join(web, ".worker-releases")
		if info, err := os.Stat(bundled); err == nil && info.IsDir() {
			workerDir, workerKey = bundled, protocol.WorkerReleaseKey
		}
	}
	if err := s.SetWorkerReleases(workerDir, workerKey); err != nil {
		return fmt.Errorf("configure Worker releases: %w", err)
	}
	if err := s.SetHarmonyReleases(os.Getenv("AGENTTETHER_HARMONY_RELEASE_DIR")); err != nil {
		return fmt.Errorf("configure HarmonyOS releases: %w", err)
	}
	if err := s.ConfigurePush(hub.PushOptions{
		Expo: os.Getenv("AGENTTETHER_EXPO_PUSH") == "1", ExpoAccessToken: os.Getenv("AGENTTETHER_EXPO_PUSH_ACCESS_TOKEN"),
		WebPublic: os.Getenv("AGENTTETHER_WEB_PUSH_PUBLIC"), WebPrivate: os.Getenv("AGENTTETHER_WEB_PUSH_PRIVATE"), WebContact: os.Getenv("AGENTTETHER_WEB_PUSH_CONTACT"),
		HarmonyProject: os.Getenv("AGENTTETHER_HARMONY_PROJECT"), HarmonyServiceAccount: os.Getenv("AGENTTETHER_HARMONY_ACCOUNT_FILE"),
		HarmonyCategory: os.Getenv("AGENTTETHER_HARMONY_CATEGORY"), HarmonyTest: os.Getenv("AGENTTETHER_HARMONY_TEST") == "1",
	}); err != nil {
		return fmt.Errorf("configure notifications: %w", err)
	}
	cert, key := os.Getenv("AGENTTETHER_TLS_CERT"), os.Getenv("AGENTTETHER_TLS_KEY")
	if (cert == "") != (key == "") {
		return errors.New("set both AGENTTETHER_TLS_CERT and AGENTTETHER_TLS_KEY for direct TLS")
	}
	adminTLS := &tls.Config{MinVersion: tls.VersionTLS12}
	var inviteCertificate []byte
	if dir := os.Getenv("AGENTTETHER_LOCAL_ADMIN_TLS_DIR"); dir != "" {
		if cert != "" {
			return errors.New("choose a local admin CA or a supplied TLS certificate")
		}
		adminTLS.GetCertificate, inviteCertificate, err = localAdminTLS(adminOrigin, dir)
		if err != nil {
			return fmt.Errorf("configure private admin HTTPS: %w", err)
		}
	}
	if path := env("AGENTTETHER_WORKER_INVITE_CERT", cert); path != "" {
		inviteCertificate, err = os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read the Worker invitation certificate: %w", err)
		}
	}
	endpoints := protocol.WorkerEndpoints{
		LAN: os.Getenv("AGENTTETHER_WORKER_LAN_URL"), Tunnel: os.Getenv("AGENTTETHER_WORKER_TUNNEL_URL"),
	}
	if err := s.ConfigureWorkerNetwork(endpoints, inviteCertificate); err != nil {
		return fmt.Errorf("configure Worker network: %w", err)
	}
	pair, err := clusterOptions()
	if err != nil {
		return err
	}
	if err := s.ConfigureCluster(context.Background(), pair); err != nil {
		return err
	}
	if err := s.ConfigurePrimaryUpdates(os.Getenv("AGENTTETHER_PRIMARY_RELEASE_DIR"), protocol.PrimaryReleaseKey); err != nil {
		return fmt.Errorf("configure primary Hub updates: %w", err)
	}
	server := newHTTPServer(s.Handler())
	server.Addr = env("AGENTTETHER_LISTEN", "127.0.0.1:8080")
	server.TLSConfig = adminTLS
	var mobileServer *http.Server
	var socket net.Listener
	sharedPublic := false
	if origin := os.Getenv("AGENTTETHER_MOBILE_WEB_URL"); origin != "" {
		handler, err := s.EnableMobileWeb(origin)
		if err != nil {
			return fmt.Errorf("configure mobile Web: %w", err)
		}
		socket, err = listenProxy(os.Getenv("AGENTTETHER_MOBILE_WEB_LISTEN"), os.Getenv("AGENTTETHER_MOBILE_WEB_SOCKET"))
		if err != nil {
			return fmt.Errorf("listen for mobile Web: %w", err)
		}
		defer socket.Close()
		mobileServer = newHTTPServer(handler)
		mobileOrigin, _ := protocol.Origin(origin) // EnableMobileWeb validated the URL.
		sharedPublic = mobileOrigin == endpoints.Tunnel
		if sharedPublic {
			configureWorkerTimeouts(mobileServer, pair.Node != "")
		}
	}
	var workerTunnel *http.Server
	var workerSocket net.Listener
	if endpoints.Tunnel != "" && !sharedPublic {
		workerSocket, err = listenProxy(os.Getenv("AGENTTETHER_WORKER_TUNNEL_LISTEN"), os.Getenv("AGENTTETHER_WORKER_TUNNEL_SOCKET"))
		if err != nil {
			return fmt.Errorf("listen for Worker tunnel: %w", err)
		}
		defer workerSocket.Close()
		workerTunnel = newHTTPServer(s.WorkerHandler())
		configureWorkerTimeouts(workerTunnel, pair.Node != "")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go s.RunCheckpoints(ctx)
	go s.RunPush(ctx)
	go s.RunCluster(ctx)
	errs := make(chan error, 3)
	if mobileServer != nil {
		go func() {
			log.Printf("Mobile Web listening at %s", socket.Addr())
			errs <- mobileServer.Serve(socket)
		}()
	}
	if workerTunnel != nil {
		go func() {
			log.Printf("Worker tunnel listening at %s", workerSocket.Addr())
			errs <- workerTunnel.Serve(workerSocket)
		}()
	}
	go func() {
		log.Printf("Hub listening at %s", server.Addr)
		if cert != "" || adminTLS.GetCertificate != nil {
			errs <- server.ListenAndServeTLS(cert, key)
			return
		}
		errs <- server.ListenAndServe()
	}()
	var serveErr error
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if mobileServer != nil {
		serveErr = errors.Join(serveErr, mobileServer.Shutdown(shutdown))
	}
	if workerTunnel != nil {
		serveErr = errors.Join(serveErr, workerTunnel.Shutdown(shutdown))
	}
	return errors.Join(serveErr, server.Shutdown(shutdown))
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
	}
}

func configureWorkerTimeouts(server *http.Server, clustered bool) {
	// Worker downloads and Hub exchanges can exceed the Web request deadlines.
	server.WriteTimeout = 2 * time.Minute
	if clustered {
		server.ReadTimeout = 30 * time.Second
	}
}

func listenProxy(address, socket string) (net.Listener, error) {
	if address == "" {
		return listenUnixSocket(socket)
	}
	if socket != "" {
		return nil, errors.New("choose a TCP listener or a Unix socket for the proxy")
	}
	return net.Listen("tcp", address)
}

func listenUnixSocket(path string) (net.Listener, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("expected an absolute socket path")
	}
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("socket path is already occupied")
		}
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			_ = conn.Close()
			return nil, errors.New("socket is already listening")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	socket, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		_ = socket.Close()
		return nil, err
	}
	return socket, nil
}
