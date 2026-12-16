package main

import (
	"context"
	"flag"
	"fmt"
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

	"github.com/varrovox/varrovox/server/internal/api"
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
	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.BoolVar(&healthcheck, "healthcheck", false, "Probe local /api/health endpoint and exit")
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
