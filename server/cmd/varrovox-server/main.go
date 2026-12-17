package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/scanner"
	"github.com/varrovox/varrovox/server/internal/version"
	"github.com/varrovox/varrovox/server/internal/watch"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func runHealthcheck(addr string) int {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port == "" {
		port = "8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	url := "http://" + net.JoinHostPort(host, port) + "/api/health"
	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck failed (%s): %v\n", url, err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck failed (%s): HTTP %d\n", url, resp.StatusCode)
		return 1
	}
	return 0
}

func main() {
	cfg := config.Load()
	var showVersion bool
	var healthcheck bool
	var resetPasswordUser string
	var createAdminUser string
	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.BoolVar(&healthcheck, "healthcheck", false, "Probe local /api/health endpoint and exit")
	flag.StringVar(&resetPasswordUser, "reset-password", "", "Reset the local login password for an existing user and exit")
	flag.StringVar(&createAdminUser, "create-admin", "", "Create or promote a local admin account with a password and exit")
	flag.StringVar(&cfg.Addr, "addr", cfg.Addr, "HTTP listen address")
	flag.StringVar(&cfg.BooksDir, "books", cfg.BooksDir, "Books directory")
	flag.StringVar(&cfg.LexiconsDir, "lexicons", cfg.LexiconsDir, "Shared lexicons directory")
	flag.StringVar(&cfg.DBPath, "db", cfg.DBPath, "SQLite database path")
	flag.StringVar(&cfg.WatchDir, "watch", cfg.WatchDir, "Optional inbound EPUB watch folder")
	flag.Parse()

	if showVersion {
		fmt.Printf("varrovox-server %s\n", version.Version)
		return
	}
	if healthcheck {
		os.Exit(runHealthcheck(cfg.Addr))
	}
	if strings.TrimSpace(resetPasswordUser) != "" || strings.TrimSpace(createAdminUser) != "" {
		os.Exit(runAccountCLI(cfg.DBPath, strings.TrimSpace(resetPasswordUser), strings.TrimSpace(createAdminUser)))
	}

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	if cfg.AuthMode == "none" && !isLoopbackAddr(cfg.Addr) {
		log.Printf("[varrovox-server] WARNING: auth is disabled (VARROVOX_AUTH_MODE=none) and %s is not loopback-only: every client that can reach this port is admin.", cfg.Addr)
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer database.Close()

	if err := bootstrapInitialLocalAdmin(cfg, database); err != nil {
		log.Fatalf("initial admin setup: %v", err)
	}

	lib := &library.Service{
		BooksDir:     cfg.BooksDir,
		LexiconsDir:  cfg.LexiconsDir,
		CacheDir:     cfg.CacheDir,
		ExportM4BDir: cfg.ExportM4BDir,
		DB:           database,
	}
	if n, err := lib.SeedBundledLexicons(filepath.Join(cfg.RootDir, "lexicons")); err != nil {
		log.Printf("[varrovox-server] bundled lexicon seed warning: %v", err)
	} else if n > 0 {
		log.Printf("[varrovox-server] seeded %d bundled shared lexicon(s) into %s", n, cfg.LexiconsDir)
	}
	if err := lib.SyncAll(); err != nil {
		log.Printf("initial library sync warning: %v", err)
	}
	books, _ := database.ListBooks()
	log.Printf("[varrovox-server] indexed %d book(s) from %s", len(books), cfg.BooksDir)

	hub := events.NewHub()
	localWorker := worker.NewLocalWorker(cfg.PythonBin, cfg.RootDir, cfg.BooksDir, cfg.LexiconsDir, cfg.CacheDir, cfg.WorkerIdleTimeout)
	var w worker.ConversionWorker = localWorker
	var broker *worker.RemoteBroker
	if cfg.WorkerToken != "" {
		broker = worker.NewRemoteBroker(cfg.BooksDir, cfg.LexiconsDir, cfg.WorkerLeaseTimeout)
		broker.SetStartupGrace(worker.DefaultStartupGrace)
		broker.SetOnWorkersChanged(func(ws []worker.RemoteWorkerInfo) {
			hub.Publish("workers_updated", map[string]any{"workers": ws})
		})
		hw := worker.NewHybridWorker(localWorker, broker)
		hw.SetParallelLocalAssist(cfg.ParallelLocalAssist)
		w = hw
	}

	prepSvc := &prep.Service{
		LLM: prep.LLMConfig{
			Provider: cfg.LLMProvider,
			APIKey:   cfg.LLMAPIKey,
			Model:    cfg.LLMModel,
			BaseURL:  cfg.LLMBaseURL,
		},
		Lib:    lib,
		DB:     database,
		Worker: w,
	}
	jm := jobs.NewManager(database, lib, w, prepSvc, hub)
	jm.AutoPublishM4BDefault = cfg.AutoPublishM4B
	jm.ProbeM4BSlug = func(ctx context.Context, path string) (string, error) {
		tr, err := scanner.ProbeAudioFile(ctx, path)
		if err != nil || tr == nil {
			return "", err
		}
		return scanner.ExtractVarrovoxSlugTag(tr.Tags), nil
	}
	jm.OnExport = func(slug string, artifacts map[string]string) {
		dir, err := lib.BookDir(slug)
		if err != nil {
			return
		}
		if m4b, ok := artifacts["m4b"]; ok && cfg.ExportM4BDir != "" {
			if dst, err := fsutil.ExportArtifact(m4b, filepath.Join(dir, "out", "m4b"), cfg.ExportM4BDir); err == nil {
				log.Printf("[export] copied M4B -> %s", dst)
			} else {
				log.Printf("[export] M4B export failed for %s: %v", slug, err)
			}
		}
		if ra, ok := artifacts["readaloud"]; ok && cfg.ExportReadaloudDir != "" {
			if dst, err := fsutil.ExportArtifact(ra, filepath.Join(dir, "out", "readaloud"), cfg.ExportReadaloudDir); err == nil {
				log.Printf("[export] copied Readaloud EPUB -> %s", dst)
			} else {
				log.Printf("[export] Readaloud export failed for %s: %v", slug, err)
			}
		}
	}

	watcher := watch.NewWatcher(cfg.WatchDir, database, jm)
	watcher.Start()

	libScanner := scanner.NewService(database, cfg.BooksDir, cfg.CacheDir, hub, cfg.LibraryScanInterval)
	libScanner.Lib = lib
	libScanner.IsSlugBusy = func(slug string) bool {
		kind, err := database.ActiveJobKindForSlug(slug)
		return err == nil && kind != ""
	}
	if err := libScanner.SeedEnvRoots(cfg.LibraryEbookDirs, cfg.LibraryAudiobookDirs, cfg.LibraryDirs, cfg.AutoPublishM4B, cfg.ExportM4BDir != ""); err != nil {
		log.Printf("[scanner] seed env library roots warning: %v", err)
	}
	libScanner.Start()

	srv := api.New(cfg, database, lib, w, broker, jm, prepSvc, hub)
	srv.SetScanner(libScanner)
	srv.Discover.StartBackgroundSync()
	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			watcher.Close()
			srv.Close()
			libScanner.Close()
			jm.BeginShutdown()
			hub.Close()
			jm.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = httpSrv.Shutdown(ctx)
			_ = w.Close()
		})
	}
	defer shutdown()

	go func() {
		displayAddr := cfg.Addr
		if len(displayAddr) > 0 && displayAddr[0] == ':' {
			displayAddr = "localhost" + displayAddr
		}
		prepMode := prepSvc.Provider()
		if prepMode == "" {
			prepMode = "off"
		}
		remoteMode := "off"
		if cfg.WorkerToken != "" {
			remoteMode = "enabled"
		}
		log.Printf("[varrovox-server] listening on http://%s (auth=%s, prep=%s, remote_worker=%s, idle worker timeout=%s)", displayAddr, cfg.AuthMode, prepMode, remoteMode, cfg.WorkerIdleTimeout)
		if cfg.AuthMode == "local" {
			if setupReq, recReq, serr := srv.Auth.LocalSetupState(); serr == nil {
				if setupReq {
					log.Printf("[varrovox-server] first-run setup required — open http://%s and enter setup code %s to create the admin account", displayAddr, srv.SetupCode())
				} else if recReq {
					log.Printf("[varrovox-server] WARNING: existing accounts have no local password — run 'varrovox-server --reset-password <user>' or '--create-admin <user>' to enable sign-in")
				} else if n, cerr := database.CountCredentialedAdmins(); cerr == nil && n == 0 {
					log.Printf("[varrovox-server] WARNING: no admin account has a local password — run 'varrovox-server --create-admin <user>' or '--reset-password <admin>'")
				}
			}
		}
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Printf("[varrovox-server] shutting down gracefully (pausing active jobs for resume)...")
	shutdown()
}

func resolveInitialAdminPassword(cfg config.Config) (string, error) {
	if cfg.InitialAdminPasswordFile != "" {
		raw, err := fsutil.ReadFileBounded(cfg.InitialAdminPasswordFile, 4096)
		if err != nil {
			return "", fmt.Errorf("read VARROVOX_INITIAL_ADMIN_PASSWORD_FILE: %w", err)
		}
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	return cfg.InitialAdminPassword, nil
}

func bootstrapInitialLocalAdmin(cfg config.Config, database *db.DB) error {
	if cfg.AuthMode != "local" || cfg.InitialAdminUser == "" {
		return nil
	}
	// Skip before reading any password file so removing a one-time secret file after initial
	// bootstrap never breaks container restarts.
	nonDefault, err := database.CountNonDefaultUsers()
	if err != nil {
		return err
	}
	if nonDefault > 0 {
		log.Printf("[varrovox-server] skipping VARROVOX_INITIAL_ADMIN_USER: accounts already exist in database")
		return nil
	}
	id, err := auth.ValidateUserID(cfg.InitialAdminUser)
	if err != nil {
		return fmt.Errorf("VARROVOX_INITIAL_ADMIN_USER: %w", err)
	}
	pw, err := resolveInitialAdminPassword(cfg)
	if err != nil {
		return err
	}
	if err := auth.ValidatePassword(pw); err != nil {
		return fmt.Errorf("VARROVOX_INITIAL_ADMIN_PASSWORD: %w", err)
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	name := auth.ClampDisplayName(cfg.InitialAdminName)
	if name == "" {
		if i := strings.Index(id, "@"); i > 0 {
			name = id[:i]
		} else {
			name = id
		}
	}
	if _, err := database.CreateInitialAdmin(db.UserRow{
		ID:          id,
		DisplayName: name,
		Role:        "admin",
		AllowedTags: []string{},
	}, hash); err != nil {
		return err
	}
	_ = database.MigrateDefaultUserData(id)
	log.Printf("[varrovox-server] seeded initial local admin account %q", id)
	return nil
}

func runAccountCLI(dbPath, resetUser, createAdmin string) int {
	return runAccountCLIWithIO(dbPath, resetUser, createAdmin, os.Stdin, os.Stdout, os.Stderr)
}

func readPasswordFromReader(r io.Reader, stderr io.Writer, prompt string) (string, error) {
	if f, ok := r.(*os.File); ok {
		fd := int(f.Fd())
		if term.IsTerminal(fd) {
			fmt.Fprint(stderr, prompt)
			pw1, err := term.ReadPassword(fd)
			fmt.Fprintln(stderr)
			if err != nil {
				return "", err
			}
			fmt.Fprint(stderr, "Confirm password: ")
			pw2, err := term.ReadPassword(fd)
			fmt.Fprintln(stderr)
			if err != nil {
				return "", err
			}
			if string(pw1) != string(pw2) {
				return "", fmt.Errorf("passwords do not match")
			}
			return string(pw1), nil
		}
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func runAccountCLIWithIO(dbPath, resetUser, createAdmin string, stdin io.Reader, stdout, stderr io.Writer) int {
	if resetUser != "" && createAdmin != "" {
		fmt.Fprintln(stderr, "error: specify only one of --reset-password or --create-admin")
		return 2
	}
	if resetUser != "" && dbPath != ":memory:" {
		if _, err := os.Stat(dbPath); err != nil {
			fmt.Fprintf(stderr, "error: database %q not found: %v\n", dbPath, err)
			return 1
		}
	}
	database, err := db.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: open db: %v\n", err)
		return 1
	}
	defer database.Close()

	if resetUser != "" {
		id, err := auth.ValidateExternalUserID(resetUser)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 2
		}
		existing, err := database.GetUser(id)
		if err != nil {
			fmt.Fprintf(stderr, "error: lookup user: %v\n", err)
			return 1
		}
		if existing == nil {
			fmt.Fprintf(stderr, "error: user %q not found (use --create-admin %q to create a new admin)\n", id, id)
			return 1
		}
		pw, err := readPasswordFromReader(stdin, stderr, fmt.Sprintf("New password for %s: ", id))
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if err := auth.ValidatePassword(pw); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 2
		}
		hash, err := auth.HashPassword(pw)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if err := database.SetUserPassword(id, hash, true, ""); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Password updated for %s (existing sessions, API tokens, and e-reader sync links revoked).\n", id)
		return 0
	}

	id, err := auth.ValidateExternalUserID(createAdmin)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	existing, err := database.GetUser(id)
	if err != nil {
		fmt.Fprintf(stderr, "error: lookup user: %v\n", err)
		return 1
	}
	if existing == nil {
		if id, err = auth.ValidateUserID(createAdmin); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 2
		}
	}
	pw, err := readPasswordFromReader(stdin, stderr, fmt.Sprintf("Password for admin %s: ", id))
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if err := auth.ValidatePassword(pw); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if existing != nil {
		existing.Role = "admin"
		existing.AllowedTags = []string{}
		existing.DiscoverOverride = nil
		if _, err := database.UpsertUserAtomic(*existing, hash, false, false); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Admin account %s updated (existing sessions, API tokens, and e-reader sync links revoked).\n", id)
		return 0
	}

	nonDefault, err := database.CountNonDefaultUsers()
	if err != nil {
		fmt.Fprintf(stderr, "error: count users: %v\n", err)
		return 1
	}
	name := id
	if i := strings.Index(id, "@"); i > 0 {
		name = id[:i]
	}
	if _, err := database.CreateUserWithPassword(db.UserRow{
		ID:          id,
		DisplayName: name,
		Role:        "admin",
		AllowedTags: []string{},
	}, hash); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if nonDefault == 0 {
		_ = database.MigrateDefaultUserData(id)
	}
	fmt.Fprintf(stdout, "Admin account %s created.\n", id)
	return 0
}
