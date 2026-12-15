package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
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

func seedSyntheticHistoriesBook(t *testing.T, booksDir string) string {
	t.Helper()
	bookDir := filepath.Join(booksDir, "the-histories")
	for _, p := range []string{
		filepath.Join(bookDir, "xhtml", "OEBPS"),
		filepath.Join(bookDir, "source"),
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
		filepath.Join(bookDir, "out", "readaloud", "Herodotus", "The Histories (2014)"),
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	chapterStems := []struct {
		stem  string
		title string
	}{
		{"01-marathon", "Marathon"},
		{"02-thermopylae", "Thermopylae"},
		{"03-salamis", "Salamis"},
		{"04-plataea", "Plataea"},
	}

	var epubBuf bytes.Buffer
	zw := zip.NewWriter(&epubBuf)
	mw, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mw.Write([]byte("application/epub+zip"))
	for i, ch := range chapterStems {
		name := fmt.Sprintf("OEBPS/ch%d.xhtml", i+1)
		cw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = cw.Write([]byte(fmt.Sprintf(
			`<html xmlns="http://www.w3.org/1999/xhtml"><body><h1>%s</h1><p>Herodotus recorded the battle.</p></body></html>`,
			ch.title,
		)))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bookDir, "original.epub"), epubBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bookDir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var tomlBuf strings.Builder
	tomlBuf.WriteString(`title = "The Histories"
author = "Herodotus"
year = 2014
voice = "bm_lewis"
lang = "b"
speed = 1.0
lexicons = ["greek"]

[pauses]
heading = 1.0
subheading = 0.8
paragraph = 0.5
section = 1.4
chapter_start = 0.5
chapter_end = 2.0
`)

	audioPayload := bytes.Repeat([]byte("M4AAUDIO"), 512) // 4096 bytes for Range 206 testing
	var alignChapters []string
	for i, ch := range chapterStems {
		idx := i + 1
		xhtmlName := fmt.Sprintf("ch%d.xhtml", idx)
		seg1 := fmt.Sprintf("p%03d-s0001", idx)
		seg2 := fmt.Sprintf("p%03d-s0002", idx)
		_ = os.WriteFile(
			filepath.Join(bookDir, "xhtml", "OEBPS", xhtmlName),
			[]byte(fmt.Sprintf(
				`<html xmlns="http://www.w3.org/1999/xhtml"><body><h1><span id="%s">%s</span></h1><p><span id="%s">Herodotus recorded the battle.</span></p></body></html>`,
				seg1, ch.title, seg2,
			)),
			0o644,
		)
		mdFile := ch.stem + ".md"
		md := fmt.Sprintf("<!-- source: %s -->\n\n# [%s] %s.\n\n[%s] Herodotus recorded the battle.\n", xhtmlName, seg1, ch.title, seg2)
		_ = os.WriteFile(filepath.Join(bookDir, "source", mdFile), []byte(md), 0o644)
		_ = os.WriteFile(filepath.Join(bookDir, "script", mdFile), []byte(md), 0o644)
		_ = os.WriteFile(filepath.Join(bookDir, "out", "audio", ch.stem+".m4a"), audioPayload, 0o644)
		fmt.Fprintf(&tomlBuf, "\n[[chapters]]\ntitle = %q\nfile = %q\n", ch.title, mdFile)
		alignChapters = append(alignChapters, fmt.Sprintf(
			`{"index":%d,"title":%q,"file":%q,"stem":%q,"audio":"audio/%s.m4a","duration_ms":4000,"segments":[{"id":%q,"start_ms":0,"end_ms":1500},{"id":%q,"start_ms":1800,"end_ms":3800}]}`,
			idx, ch.title, mdFile, ch.stem, ch.stem, seg1, seg2,
		))
	}

	if err := os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	alignJSON := fmt.Sprintf(
		`{"version":1,"sample_rate":24000,"voice":"bm_lewis","lang":"b","speed":1.0,"chapters":[%s]}`,
		strings.Join(alignChapters, ","),
	)
	if err := os.WriteFile(filepath.Join(bookDir, "out", "alignment.json"), []byte(alignJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(bookDir, "out", "readaloud", "Herodotus", "The Histories (2014)", "The Histories.epub"),
		epubBuf.Bytes(),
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
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/the-histories/segmented.epub", nil))
	if rec.Code != 200 || rec.Body.Len() < 500 {
		t.Fatalf("expected valid segmented.epub, got %d len=%d", rec.Code, rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/the-histories", nil))
	var detailRes library.BookDetail
	_ = json.Unmarshal(rec.Body.Bytes(), &detailRes)
	if len(detailRes.Chapters) == 0 || len(detailRes.Chapters[0].SpineIndices) == 0 {
		t.Fatalf("expected spine_indices populated on chapters: %+v", detailRes.Chapters)
	}

	// 2. Synced Readaloud book indexed cleanly
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books", nil))
	var listRes struct {
		Books []db.BookRow `json:"books"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listRes)
	foundSample := false
	for _, b := range listRes.Books {
		if b.Slug == "the-histories" && !b.IsLegacy && b.HasReadaloud && b.RenderedChapters >= 4 {
			foundSample = true
		}
	}
	if !foundSample {
		t.Fatalf("expected synced book indexed, got %+v", listRes.Books)
	}

	// 3. HTTP Range 206 streaming on chapter audio
	req := httptest.NewRequest("GET", "/api/books/the-histories/audio/01-marathon.m4a", nil)
	req.Header.Set("Range", "bytes=0-1023")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 1024 {
		t.Fatalf("expected 206 with 1024 bytes, got %d len=%d", rec.Code, rec.Body.Len())
	}

	if _, err := os.Stat(pythonBin); err != nil {
		t.Skip("local .venv python not present; skipping warm Kokoro worker checks")
	}

	// 4. Real warm Python Kokoro worker: two consecutive /say calls (2nd should be fast & warm)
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

	// 5. Verify automatic idle timeout unloads Python worker cleanly
	time.Sleep(2600 * time.Millisecond)
	if w.Status().Running {
		t.Fatalf("expected warm worker to auto-unload after 2s idle timeout")
	}
	t.Log("warm worker auto-unloaded cleanly after idle timeout")
}
