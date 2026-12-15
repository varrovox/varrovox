package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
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

func TestRealServerWithWarmLocalWorkerAndEmbeddedSPA(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pythonBin := filepath.Join(root, ".venv", "bin", "python")
	sampleBook := filepath.Join(root, "books", "putting-out-of-your-mind-readaloud")
	if _, err := os.Stat(pythonBin); err != nil {
		t.Skip("local .venv python not present")
	}
	if _, err := os.Stat(sampleBook); err != nil {
		t.Skip("sample dogfood book not present")
	}

	tmpDB := filepath.Join(t.TempDir(), "varrovox-int.db")
	database, err := db.Open(tmpDB)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		RootDir:           root,
		BooksDir:          filepath.Join(root, "books"),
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

	// 1. Embedded Svelte SPA + PWA manifest + icon served cleanly
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/assets/") {
		t.Fatalf("expected embedded Svelte index.html, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Varrovox") {
		t.Fatalf("expected embedded manifest.webmanifest, got %d", rec.Code)
	}

	// 1b. Real audio-free segmented.epub + spine_indices on book detail
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/putting-out-of-your-mind-readaloud/segmented.epub", nil))
	if rec.Code != 200 || rec.Body.Len() < 50_000 {
		t.Fatalf("expected valid real segmented.epub, got %d len=%d", rec.Code, rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/putting-out-of-your-mind-readaloud", nil))
	var detailRes library.BookDetail
	_ = json.Unmarshal(rec.Body.Bytes(), &detailRes)
	if len(detailRes.Chapters) == 0 || len(detailRes.Chapters[0].SpineIndices) == 0 {
		t.Fatalf("expected spine_indices populated on real chapters: %+v", detailRes.Chapters)
	}

	// 2. Real books indexed (both synced M1 book and legacy books)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books", nil))
	var listRes struct {
		Books []db.BookRow `json:"books"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listRes)
	foundSample := false
	for _, b := range listRes.Books {
		if b.Slug == "putting-out-of-your-mind-readaloud" && !b.IsLegacy && b.HasReadaloud && b.RenderedChapters >= 4 {
			foundSample = true
		}
	}
	if !foundSample {
		t.Fatalf("expected synced dogfood book indexed, got %+v", listRes.Books)
	}

	// 3. HTTP Range 206 streaming on real chapter audio
	req := httptest.NewRequest("GET", "/api/books/putting-out-of-your-mind-readaloud/audio/01-dedication.m4a", nil)
	req.Header.Set("Range", "bytes=0-1023")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 1024 {
		t.Fatalf("expected 206 with 1024 bytes, got %d len=%d", rec.Code, rec.Body.Len())
	}

	// 4. Real warm Python Kokoro worker: two consecutive /say calls (2nd should be fast & warm)
	var prevFile1, prevFile2 string
	for i, text := range []string{"Jack Nicklaus loved putting.", "Al Geiberger shot fifty-nine at Kiawah."} {
		t0 := time.Now()
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/putting-out-of-your-mind-readaloud/say",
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

	// 5. Verify automatic idle timeout unloads Python worker cleanly
	time.Sleep(2600 * time.Millisecond)
	if w.Status().Running {
		t.Fatalf("expected warm worker to auto-unload after 2s idle timeout")
	}
	t.Log("warm worker auto-unloaded cleanly after idle timeout")
}
