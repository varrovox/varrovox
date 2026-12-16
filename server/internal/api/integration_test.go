package api_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func seedSyntheticHistoriesBook(t *testing.T, booksDir string) string {
	t.Helper()
	bookDir := filepath.Join(booksDir, "the-histories")
	for _, p := range []string{
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(`title = "The Histories"
author = "Herodotus"
year = 2014
voice = "bm_lewis"
lang = "b"
speed = 1.0
lexicons = ["greek"]

[[chapters]]
title = "Marathon"
file = "01-marathon.md"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(bookDir, "script", "01-marathon.md"),
		[]byte("<!-- source: ch1.xhtml -->\n\n# [p001-s0001] Marathon.\n\n[p001-s0002] Herodotus recorded the battle.\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	return bookDir
}

func TestRealServerWithWarmLocalWorkerAndEmbeddedSPA(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pythonBin := filepath.Join(root, ".venv", "bin", "python")

	tmpDir := t.TempDir()
	booksDir := filepath.Join(tmpDir, "books")
	sampleBook := seedSyntheticHistoriesBook(t, booksDir)

	tmpDB := filepath.Join(tmpDir, "varrovox-int.db")
	database, err := db.Open(tmpDB)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		RootDir:           root,
		BooksDir:          booksDir,
		LexiconsDir:       filepath.Join(root, "lexicons"),
		CacheDir:          filepath.Join(root, "cache"),
		DBPath:            tmpDB,
		PythonBin:         pythonBin,
		WorkerIdleTimeout: 2 * time.Second,
	}
	lib := &library.Service{BooksDir: cfg.BooksDir, LexiconsDir: cfg.LexiconsDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := jobs.NewHub()
	w := worker.NewLocalWorker(cfg.PythonBin, cfg.RootDir, cfg.BooksDir, cfg.LexiconsDir, cfg.CacheDir, cfg.WorkerIdleTimeout)
	defer w.Close()
	prepSvc := &prep.Service{Cfg: cfg, Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, w, prepSvc, hub)
	defer jm.Close()

	h := api.New(cfg, database, lib, w, jm, prepSvc, hub).Handler()

	// 1. Embedded Svelte SPA served cleanly
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/assets/") {
		t.Fatalf("expected embedded Svelte index.html, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(pythonBin); err != nil {
		t.Skip("local .venv python not present; skipping warm Kokoro worker checks")
	}

	// 2. Real warm Python Kokoro worker: two consecutive /say calls (2nd should be fast & warm)
	var prevFile1, prevFile2 string
	for i, text := range []string{"Herodotus wrote of Marathon.", "Miltiades led the Athenians."} {
		t0 := time.Now()
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-histories/say",
			strings.NewReader(`{"text":"`+text+`"}`)))
		elapsed := time.Since(t0)
		if rec.Code != 200 {
			t.Fatalf("say #%d failed (%d): %s", i+1, rec.Code, rec.Body.String())
		}
		var res struct {
			Phonemes   string `json:"phonemes"`
			AudioURL   string `json:"audio_url"`
			DurationMS int64  `json:"duration_ms"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		t.Logf("say #%d (%s): phonemes=%q dur=%dms", i+1, elapsed.Round(time.Millisecond), res.Phonemes, res.DurationMS)

		// Fetch generated preview WAV and clean it up
		recWav := httptest.NewRecorder()
		h.ServeHTTP(recWav, httptest.NewRequest("GET", res.AudioURL, nil))
		if recWav.Code != 200 || !bytes.HasPrefix(recWav.Body.Bytes(), []byte("RIFF")) {
			t.Fatalf("preview WAV fetch failed: %d len=%d", recWav.Code, recWav.Body.Len())
		}
		fname := filepath.Base(res.AudioURL)
		if i == 0 {
			prevFile1 = filepath.Join(sampleBook, "out", "previews", fname)
		} else {
			prevFile2 = filepath.Join(sampleBook, "out", "previews", fname)
		}
	}
	_ = os.Remove(prevFile1)
	_ = os.Remove(prevFile2)

	if !w.Status().Running {
		t.Fatalf("expected warm worker to be running immediately after say")
	}

	// 3. Verify automatic idle timeout unloads Python worker cleanly
	time.Sleep(2600 * time.Millisecond)
	if w.Status().Running {
		t.Fatalf("expected warm worker to auto-unload after 2s idle timeout")
	}
	t.Log("warm worker auto-unloaded cleanly after idle timeout")
}
