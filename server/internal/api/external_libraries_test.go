package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/scanner"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type extStubWorker struct {
	booksDir      string
	mu            sync.Mutex
	lastAlignOpts *worker.AlignOpts
	alignCalled   chan struct{}
	lastPkgOpts   *worker.PackageOpts
	pkgCount      int
	pkgCalled     chan string
	onExtract     func(slug string)
	onRender      func(slug string, only []int)
	prepJSON      string
}

func (f *extStubWorker) Extract(_ context.Context, _, slug string, _ bool) (*worker.ExtractResult, error) {
	if slug == "" {
		slug = "ext-epub"
	}
	f.mu.Lock()
	cb := f.onExtract
	f.mu.Unlock()
	if cb != nil {
		cb(slug)
	}
	return &worker.ExtractResult{Slug: slug, BookDir: filepath.Join(f.booksDir, slug)}, nil
}
func (f *extStubWorker) ExtractWithOpts(ctx context.Context, opts worker.ExtractOpts) (*worker.ExtractResult, error) {
	return f.Extract(ctx, opts.EPUB, opts.Slug, opts.Force)
}
func (f *extStubWorker) ImportAudio(_ context.Context, _ worker.ImportAudioOpts, _ worker.ProgressFunc) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{}, nil
}
func (f *extStubWorker) Align(_ context.Context, opts worker.AlignOpts, _ worker.ProgressFunc) (map[string]any, error) {
	f.mu.Lock()
	cp := opts
	f.lastAlignOpts = &cp
	ch := f.alignCalled
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	slug := opts.Slug
	if slug == "" {
		slug = opts.Book
	}
	return map[string]any{"slug": slug}, nil
}
func (f *extStubWorker) Scan(_ context.Context, _ string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (f *extStubWorker) Prep(_ context.Context, _ string, _ worker.ProgressFunc) (json.RawMessage, error) {
	f.mu.Lock()
	raw := f.prepJSON
	f.mu.Unlock()
	if raw != "" {
		return json.RawMessage(raw), nil
	}
	return json.RawMessage(`{}`), nil
}
func (f *extStubWorker) Say(_ context.Context, _, _ string, _ bool, _, _ string, _ float64, _ string, _ *model.LexiconEntry) (*worker.SayResult, error) {
	return &worker.SayResult{}, nil
}
func (f *extStubWorker) Proof(_ context.Context, _ string, _ bool, _ string) (*worker.ProofResult, error) {
	return &worker.ProofResult{}, nil
}
func (f *extStubWorker) Render(_ context.Context, slug string, only []int, _ worker.ProgressFunc) (map[string]any, error) {
	f.mu.Lock()
	cb := f.onRender
	f.mu.Unlock()
	if cb != nil {
		cb(slug, only)
	}
	return map[string]any{}, nil
}
func (f *extStubWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return f.PackageWithOpts(ctx, slug, worker.PackageOpts{M4B: m4b, MP3: mp3, Readaloud: readaloud}, onProgress)
}
func (f *extStubWorker) PackageWithOpts(_ context.Context, slug string, opts worker.PackageOpts, _ worker.ProgressFunc) (*worker.PackageResult, error) {
	f.mu.Lock()
	cp := opts
	f.lastPkgOpts = &cp
	f.pkgCount++
	n := f.pkgCount
	ch := f.pkgCalled
	f.mu.Unlock()

	artifacts := map[string]string{}
	if opts.M4B {
		dest := opts.M4BOutPath
		if dest == "" {
			dest = filepath.Join(f.booksDir, slug, "out", "m4b", slug+".m4b")
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dest, []byte(fmt.Sprintf("VARROVOX-M4B-BUILD-%d", n)), 0o644); err != nil {
			return nil, err
		}
		artifacts["m4b"] = dest
	}
	if ch != nil {
		select {
		case ch <- artifacts["m4b"]:
		default:
		}
	}
	return &worker.PackageResult{Artifacts: artifacts}, nil
}
func (f *extStubWorker) Status() worker.WorkerStatus { return worker.WorkerStatus{Mode: "stub"} }
func (f *extStubWorker) Close() error                { return nil }

func newExternalTestServer(t *testing.T, mediaRoot string) (*api.Server, *scanner.Service, string) {
	t.Helper()
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)

	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, CacheDir: cacheDir, DB: database}
	hub := events.NewHub()
	t.Cleanup(hub.Close)
	fw := &extStubWorker{booksDir: booksDir}
	cfg := config.Config{
		BooksDir:            booksDir,
		LexiconsDir:         lexDir,
		CacheDir:            cacheDir,
		MediaRoot:           mediaRoot,
		AuthMode:            "none",
		TranscodeCacheMaxGB: 1,
	}
	prepSvc := &prep.Service{Lib: lib, DB: database, Worker: fw}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	t.Cleanup(jm.Close)

	sc := scanner.NewService(database, booksDir, cacheDir, hub, 0)
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	t.Cleanup(srv.Close)
	srv.SetScanner(sc)
	return srv, sc, tmp
}

func TestExternalZeroCopyStreamingTranscodeAndSymlinkSecurity(t *testing.T) {
	outer := t.TempDir()
	mediaRoot := filepath.Join(outer, "media")
	audioRoot := filepath.Join(mediaRoot, "audiobooks")
	bookFolder := filepath.Join(audioRoot, "Author", "Range Book")
	if err := os.MkdirAll(bookFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	mp3Path := filepath.Join(bookFolder, "01.mp3")
	wmaPath := filepath.Join(bookFolder, "02.wma")
	mp3Payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(mp3Path, mp3Payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wmaPath, []byte("fake-wma-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Secret file OUTSIDE the library root to verify symlink escape is blocked!
	secretFile := filepath.Join(outer, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkTrack := filepath.Join(bookFolder, "escape.mp3")
	if err := os.Symlink(secretFile, symlinkTrack); err != nil {
		t.Fatal(err)
	}

	srv, sc, _ := newExternalTestServer(t, mediaRoot)
	var transcodeCalls atomic.Int32
	transcodeStarted := make(chan struct{})
	transcodeRelease := make(chan struct{})
	var startOnce sync.Once
	srv.Transcode.RunFn = func(_ context.Context, _ string, dstTmp string, _, _ int) error {
		transcodeCalls.Add(1)
		startOnce.Do(func() { close(transcodeStarted) })
		<-transcodeRelease
		return os.WriteFile(dstTmp, []byte("FAKE-TRANSCODED-M4A"), 0o644)
	}

	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := srv.DB.ListLibraryRoots()
	rootID := roots[0].ID

	// Register an external audiobook with 3 tracks: mp3, wma (needs_transcode), and symlink escape
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "range-book", Title: "Range Book", Author: "Author", AudioSource: "imported", Origin: "external",
		HasEPUB: false, HasAlignment: true, ChapterCount: 3, RenderedChapters: 3, TotalDurationMS: 90000,
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-1", BookSlug: "range-book", RootID: rootID, MediaKind: "audiobook", SourcePath: bookFolder,
	})
	_ = srv.DB.ReplaceBookAudioTracks("range-book", []db.BookAudioTrackRow{
		{
			BookSlug: "range-book", TrackID: "t000", TrackIndex: 0, SourcePath: mp3Path, Ext: ".mp3",
			Codec: "mp3", DurationMS: 30000, FastFingerprint: "fp-mp3",
			Chapters: []db.EmbeddedChapterMeta{
				{Title: "Part A", StartMS: 0, EndMS: 15000},
				{Title: "Part B", StartMS: 15000, EndMS: 30000},
			},
		},
		{
			BookSlug: "range-book", TrackID: "t001", TrackIndex: 1, SourcePath: wmaPath, Ext: ".wma",
			Codec: "wmav2", DurationMS: 30000, FastFingerprint: "fp-wma", NeedsTranscode: true,
		},
		{
			BookSlug: "range-book", TrackID: "t002", TrackIndex: 2, SourcePath: symlinkTrack, Ext: ".mp3",
			Codec: "mp3", DurationMS: 30000, FastFingerprint: "fp-esc",
		},
	})

	h := srv.Handler()

	// 1. Dynamic alignment v2 returned without books/range-book/out/alignment.json on disk
	req := httptest.NewRequest("GET", "/api/books/range-book/alignment", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET alignment = %d: %s", rec.Code, rec.Body.String())
	}
	var al library.AlignmentFile
	if err := json.Unmarshal(rec.Body.Bytes(), &al); err != nil {
		t.Fatal(err)
	}
	if al.Version != 2 || len(al.Tracks) != 3 || len(al.Chapters) < 2 {
		t.Fatalf("unexpected alignment v2: %+v", al)
	}

	// 2. Direct zero-copy HTTP Range 206 streaming of t000.mp3
	req = httptest.NewRequest("GET", "/api/books/range-book/audio/t000.mp3", nil)
	req.Header.Set("Range", "bytes=0-9")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("Range status = %d, want 206", rec.Code)
	}
	if rec.Body.String() != "0123456789" {
		t.Fatalf("Range body = %q, want 0123456789", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "audio/mpeg" {
		t.Fatalf("Content-Type = %q, want audio/mpeg", ct)
	}

	// 3. Concurrent requests to .wma trigger single-flight transcode ONCE and serve audio/mp4
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest("GET", "/api/books/range-book/audio/t001.wma", nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusOK || w.Body.String() != "FAKE-TRANSCODED-M4A" {
				t.Errorf("transcode response = %d %q", w.Code, w.Body.String())
			}
			if w.Header().Get("Content-Type") != "audio/mp4" {
				t.Errorf("transcode Content-Type = %q, want audio/mp4", w.Header().Get("Content-Type"))
			}
		}()
	}
	select {
	case <-transcodeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for single-flight transcode to start")
	}
	pollUntil(t, 3*time.Second, "3 concurrent callers to coalesce behind single-flight transcode", func() bool {
		return srv.Transcode.InflightWaiters() == 3
	})
	close(transcodeRelease)
	wg.Wait()
	if got := transcodeCalls.Load(); got != 1 {
		t.Fatalf("single-flight transcode ran %d times, want 1", got)
	}

	// 4. Symlink escaping outside enabled root MUST fail closed (404)
	req = httptest.NewRequest("GET", "/api/books/range-book/audio/t002.mp3", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("symlink escape returned %d (%q), want 404", rec.Code, rec.Body.String())
	}

	// 5. MediaRoot confinement on POST /api/libraries & GET /api/libraries/browse
	body, _ := json.Marshal(map[string]any{"path": outer, "kind": "ebooks"})
	req = httptest.NewRequest("POST", "/api/libraries", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/libraries outside MediaRoot returned %d, want 400", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/libraries/browse?path="+outer, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/libraries/browse outside MediaRoot returned %d, want 400", rec.Code)
	}

	// 6. Non-destructive DELETE/Hide on external book NEVER removes source files on disk and prunes pending matches!
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "range-epub", Title: "Range Book", Author: "Author", Origin: "external", HasEPUB: true,
	})
	_ = srv.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
		ID: "match-range-hide", EPUBSlug: "range-epub", AudioSlug: "range-book", Score: 0.85, Reason: "Test", Status: "pending",
	})
	req = httptest.NewRequest("DELETE", "/api/books/range-book", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE external book = %d: %s", rec.Code, rec.Body.String())
	}
	if suggs, _ := srv.DB.ListMatchSuggestions("pending", ""); len(suggs) != 0 {
		t.Fatalf("expected hiding external book to immediately prune pending match suggestions, got %+v", suggs)
	}
	if _, err := os.Stat(mp3Path); err != nil {
		t.Fatalf("source MP3 was deleted on external book hide: %v", err)
	}
	// Hidden book omitted from GET /api/books
	req = httptest.NewRequest("GET", "/api/books", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), `"range-book"`) {
		t.Fatalf("hidden external book still appeared in GET /api/books")
	}
	// Unhide restores it
	req = httptest.NewRequest("POST", "/api/books/range-book/unhide", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST unhide = %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/books", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"range-book"`) {
		t.Fatalf("unhidden book missing from GET /api/books")
	}
}

func TestExternalEPUBPrepareAndDirectDownload(t *testing.T) {
	outer := t.TempDir()
	ebooksRoot := filepath.Join(outer, "books")
	epubPath := filepath.Join(ebooksRoot, "Author", "Test.epub")
	if err := os.MkdirAll(filepath.Dir(epubPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(epubPath, []byte("PK\x03\x04fake-epub-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, sc, _ := newExternalTestServer(t, outer)
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := srv.DB.ListLibraryRoots()
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "ext-epub", Title: "External EPUB", Author: "Author", Origin: "external",
		HasEPUB: true, EpubExtracted: false, AudioSource: "tts",
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-ep", BookSlug: "ext-epub", RootID: roots[0].ID, MediaKind: "epub", SourcePath: epubPath,
	})

	h := srv.Handler()

	// Original download works immediately without extraction (zero-copy from mount)
	req := httptest.NewRequest("GET", "/api/books/ext-epub/exports/original", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "PK\x03\x04fake-epub-bytes" {
		t.Fatalf("original export failed: %d %q", rec.Code, rec.Body.String())
	}
}

func TestExternalAuthzTranscodeDeleteAndGuards(t *testing.T) {
	outer := t.TempDir()
	mediaRoot := filepath.Join(outer, "media")
	ebooksRoot := filepath.Join(mediaRoot, "ebooks")
	audioRoot := filepath.Join(mediaRoot, "audiobooks")
	epubPath := filepath.Join(ebooksRoot, "Author", "Unextracted.epub")
	mp3Path := filepath.Join(audioRoot, "Author", "Song.mp3")
	wmaPath := filepath.Join(audioRoot, "Author", "Slow.wma")
	_ = os.MkdirAll(filepath.Dir(epubPath), 0o755)
	_ = os.MkdirAll(filepath.Dir(mp3Path), 0o755)
	_ = os.WriteFile(epubPath, []byte("PK\x03\x04epub"), 0o644)
	_ = os.WriteFile(mp3Path, []byte("MP3-RAW-BYTES"), 0o644)
	_ = os.WriteFile(wmaPath, []byte("WMA-RAW-BYTES"), 0o644)

	// Build server in proxy auth mode so we can test admin vs non-admin reader enforcement.
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, CacheDir: cacheDir, DB: database}
	hub := events.NewHub()
	t.Cleanup(hub.Close)
	fw := &extStubWorker{booksDir: booksDir}
	cfg := config.Config{
		BooksDir:            booksDir,
		LexiconsDir:         lexDir,
		CacheDir:            cacheDir,
		MediaRoot:           mediaRoot,
		AuthMode:            "proxy",
		AdminUsers:          []string{"admin@example.com"},
		TranscodeCacheMaxGB: 1,
	}
	prepSvc := &prep.Service{Lib: lib, DB: database, Worker: fw}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	t.Cleanup(jm.Close)
	sc := scanner.NewService(database, booksDir, cacheDir, hub, 0)
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	t.Cleanup(srv.Close)
	srv.SetScanner(sc)

	// Seed audioRoot from env, and add ebooksRoot as a UI-added root (so we test both:
	// env roots reject DELETE with 400, while UI-added roots delete cleanly and prune sidecars).
	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	epubRootID := "root-ui-ebooks"
	if err := database.UpsertLibraryRoot(db.LibraryRootRow{
		ID: epubRootID, Name: "Ebooks", Path: ebooksRoot, Kind: "ebooks", FromEnv: false, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	roots, _ := database.ListLibraryRoots()
	var audioRootID string
	for _, r := range roots {
		if r.Kind == "audiobooks" {
			audioRootID = r.ID
		}
	}

	_ = database.UpsertBook(db.BookRow{
		Slug: "unextracted-book", Title: "Unextracted", Origin: "external",
		HasEPUB: true, EpubExtracted: false, AudioSource: "tts",
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "s-ep", BookSlug: "unextracted-book", RootID: epubRootID, MediaKind: "epub", SourcePath: epubPath,
	})
	// Create a sidecar book.toml so we verify DELETE /api/libraries/{id} deletes it and prevents resurrection.
	sidecarDir := filepath.Join(booksDir, "unextracted-book")
	_ = os.MkdirAll(sidecarDir, 0o755)
	_ = os.WriteFile(filepath.Join(sidecarDir, "book.toml"), []byte("title = \"Unextracted\"\n"), 0o644)

	_ = database.UpsertBook(db.BookRow{
		Slug: "hidden-audio", Title: "Hidden Audio", Origin: "external", Hidden: true,
		HasEPUB: false, HasAlignment: true, AudioSource: "imported", ChapterCount: 1, RenderedChapters: 1,
	})
	_ = database.UpsertBookSource(db.BookSourceRow{
		ID: "s-au", BookSlug: "hidden-audio", RootID: audioRootID, MediaKind: "audiobook", SourcePath: filepath.Dir(mp3Path),
	})
	_ = database.ReplaceBookAudioTracks("hidden-audio", []db.BookAudioTrackRow{
		{BookSlug: "hidden-audio", TrackID: "t000", TrackIndex: 0, SourcePath: mp3Path, Ext: ".mp3", Codec: "mp3", DurationMS: 10000, FastFingerprint: "fp1"},
		{BookSlug: "hidden-audio", TrackID: "t001", TrackIndex: 1, SourcePath: wmaPath, Ext: ".wma", Codec: "wmav2", DurationMS: 10000, FastFingerprint: "fp-c6", NeedsTranscode: true},
	})

	h := srv.Handler()
	asReader := func(req *http.Request) *http.Request {
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Cf-Access-Authenticated-User-Email", "reader@example.com")
		return req
	}
	asAdmin := func(req *http.Request) *http.Request {
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Cf-Access-Authenticated-User-Email", "admin@example.com")
		return req
	}

	// Non-admin reader gets 404 on hidden book detail and audio even with unrestricted tags.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, asReader(httptest.NewRequest("GET", "/api/books/hidden-audio", nil)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("reader GET hidden book = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asReader(httptest.NewRequest("GET", "/api/books/hidden-audio/audio/t000.mp3", nil)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("reader GET hidden audio = %d, want 404", rec.Code)
	}

	// ?compat=aac must NOT trigger transcode for .mp3 tracks.
	var transcodeHits atomic.Int32
	srv.Transcode.RunFn = func(_ context.Context, _ string, dstTmp string, _, _ int) error {
		transcodeHits.Add(1)
		return os.WriteFile(dstTmp, []byte("AAC-DATA"), 0o644)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asAdmin(httptest.NewRequest("GET", "/api/books/hidden-audio/audio/t000.mp3?compat=aac", nil)))
	if rec.Code != http.StatusOK || rec.Body.String() != "MP3-RAW-BYTES" || transcodeHits.Load() != 0 {
		t.Fatalf("?compat=aac on mp3: status=%d body=%q transcodes=%d", rec.Code, rec.Body.String(), transcodeHits.Load())
	}

	// POST /render on unextracted external EPUB whose source is missing/offline returns 409 Conflict;
	// when reachable, POST /render accepts (202) and auto-extracts transparently.
	_ = os.Remove(epubPath)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asAdmin(httptest.NewRequest("POST", "/api/books/unextracted-book/render", strings.NewReader(`{}`))))
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST render on offline unextracted book = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	_ = os.WriteFile(epubPath, []byte("PK\x03\x04epub"), 0o644)

	// Non-admin reader GET /api/books/{slug} must NOT leak host paths in sources, source_epub, m4b_path, or published_m4b_path.
	pubM4B := filepath.Join(audioRoot, "Author", "Unextracted", "Unextracted.m4b")
	_ = os.MkdirAll(filepath.Dir(pubM4B), 0o755)
	_ = os.WriteFile(pubM4B, []byte("M4B-BYTES"), 0o644)
	_ = database.UpsertPublishedExport(db.PublishedExportRow{
		BookSlug: "unextracted-book", Format: "m4b", DestPath: pubM4B, FastFingerprint: "fp-m4b", Stale: false,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asReader(httptest.NewRequest("GET", "/api/books/unextracted-book", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("reader GET unextracted book = %d (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), epubPath) || strings.Contains(rec.Body.String(), audioRoot) {
		t.Fatalf("reader GET book leaked host path: %s", rec.Body.String())
	}
	_ = database.DeletePublishedExport("unextracted-book", "m4b")

	// Non-admin POST /prepare strips server filesystem paths (params_json / result_json).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asReader(httptest.NewRequest("POST", "/api/books/unextracted-book/prepare", nil)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("reader POST prepare = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), epubPath) {
		t.Fatalf("reader prepare response leaked host path %q: %s", epubPath, rec.Body.String())
	}
	var prepResp struct {
		Ready bool      `json:"ready"`
		Job   db.JobRow `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prepResp); err != nil {
		t.Fatalf("decode prepare response: %v (%s)", err, rec.Body.String())
	}
	waitForJobStatus(t, database, prepResp.Job.ID, "done")

	// POST /api/libraries rejects overlapping child root with 409 Conflict.
	childDir := filepath.Join(ebooksRoot, "Author")
	body, _ := json.Marshal(map[string]any{"path": childDir, "kind": "ebooks"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asAdmin(httptest.NewRequest("POST", "/api/libraries", bytes.NewReader(body))))
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST overlapping library root = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	// Single-flight HTTP audio transcode survives first caller cancelling its request context.
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32
	srv.Transcode.RunFn = func(ctx context.Context, _ string, dstTmp string, _, _ int) error {
		runs.Add(1)
		close(started)
		select {
		case <-release:
			return os.WriteFile(dstTmp, []byte("SURVIVED-AAC"), 0o644)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	rec1Ch := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r1 := asAdmin(httptest.NewRequest("GET", "/api/books/hidden-audio/audio/t001.wma", nil).WithContext(ctx1))
		w1 := httptest.NewRecorder()
		h.ServeHTTP(w1, r1)
		rec1Ch <- w1
	}()
	<-started
	rec2Ch := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r2 := asAdmin(httptest.NewRequest("GET", "/api/books/hidden-audio/audio/t001.wma", nil))
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r2)
		rec2Ch <- w2
	}()
	pollUntil(t, 3*time.Second, "caller 2 to coalesce behind single-flight transcode", func() bool {
		return srv.Transcode.InflightWaiters() == 1
	})
	cancel1() // Caller 1 aborts (e.g. Safari Range probe)
	if w1 := <-rec1Ch; w1.Code == http.StatusOK {
		t.Fatalf("expected cancelled caller 1 not to succeed, got 200")
	}
	close(release)
	w2 := <-rec2Ch
	if w2.Code != http.StatusOK || w2.Body.String() != "SURVIVED-AAC" {
		t.Fatalf("caller 2 failed after caller 1 cancelled: status=%d body=%q", w2.Code, w2.Body.String())
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("expected 1 single-flight transcode run, got %d", got)
	}

	// DELETE /api/libraries/{id} rejects env-configured root with 400.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asAdmin(httptest.NewRequest("DELETE", "/api/libraries/"+audioRootID, nil)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE env library root = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	// DELETE /api/libraries/{id} on UI-added root removes orphaned external book sidecar dir so Lib.SyncAll does NOT resurrect it.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asAdmin(httptest.NewRequest("DELETE", "/api/libraries/"+epubRootID, nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE library root = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(sidecarDir); !os.IsNotExist(err) {
		t.Fatalf("orphaned sidecar dir %q was not removed on library root delete", sidecarDir)
	}
	if err := lib.SyncAll(); err != nil {
		t.Fatalf("Lib.SyncAll after delete: %v", err)
	}
	if resurrected, _ := database.GetBook("unextracted-book"); resurrected != nil {
		t.Fatalf("deleted external book resurrected after SyncAll: %+v", resurrected)
	}
}

func TestExternalMatchAcceptLinkUnlinkAndZeroCopyAlign(t *testing.T) {
	outer := t.TempDir()
	mediaRoot := filepath.Join(outer, "media")
	ebooksRoot := filepath.Join(mediaRoot, "ebooks")
	audioRoot := filepath.Join(mediaRoot, "audiobooks")
	epubPath := filepath.Join(ebooksRoot, "Sanderson", "FinalEmpire.epub")
	audioPath := filepath.Join(audioRoot, "Sanderson", "FinalEmpire.m4b")
	_ = os.MkdirAll(filepath.Dir(epubPath), 0o755)
	_ = os.MkdirAll(filepath.Dir(audioPath), 0o755)
	_ = os.WriteFile(epubPath, []byte("PK\x03\x04epub"), 0o644)
	_ = os.WriteFile(audioPath, []byte("M4B-BYTES"), 0o644)

	srv, sc, _ := newExternalTestServer(t, mediaRoot)
	stub := srv.Worker.(*extStubWorker)
	stub.alignCalled = make(chan struct{}, 2)

	if err := sc.SeedEnvRoots([]string{ebooksRoot}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := srv.DB.ListLibraryRoots()
	var epRootID, auRootID string
	for _, r := range roots {
		if r.Kind == "ebooks" {
			epRootID = r.ID
		} else {
			auRootID = r.ID
		}
	}

	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "final-empire", Title: "Mistborn: The Final Empire", Author: "Brandon Sanderson",
		Origin: "external", HasEPUB: true, EpubExtracted: false, AudioSource: "tts",
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-ep-fe", BookSlug: "final-empire", RootID: epRootID, MediaKind: "epub", SourcePath: epubPath,
	})

	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "final-empire-audio", Title: "The Final Empire - Mistborn Book 1", Author: "Brandon Sanderson",
		Narrator: "Michael Kramer", Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported",
		ChapterCount: 1, RenderedChapters: 1, TotalDurationMS: 600000,
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-au-fe", BookSlug: "final-empire-audio", RootID: auRootID, MediaKind: "audiobook", SourcePath: audioPath,
	})
	_ = srv.DB.ReplaceBookAudioTracks("final-empire-audio", []db.BookAudioTrackRow{
		{BookSlug: "final-empire-audio", TrackID: "t000", TrackIndex: 0, SourcePath: audioPath, Ext: ".m4b", Codec: "aac", DurationMS: 600000},
	})

	// Run matcher -> should create 1 pending suggestion for Mistborn
	msum, err := sc.MatchCrossLibrary()
	if err != nil || msum.SuggestionsCreated != 1 {
		t.Fatalf("MatchCrossLibrary = %+v, err=%v", msum, err)
	}

	h := srv.Handler()

	// 1. GET /api/libraries/matches returns the enriched pending suggestion
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/libraries/matches?slug=final-empire", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET matches = %d: %s", rec.Code, rec.Body.String())
	}
	var mResp struct {
		Matches []struct {
			ID        string      `json:"id"`
			EPUBSlug  string      `json:"epub_slug"`
			AudioSlug string      `json:"audio_slug"`
			EPUBBook  *db.BookRow `json:"epub_book"`
			AudioBook *db.BookRow `json:"audio_book"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mResp); err != nil || len(mResp.Matches) != 1 || mResp.Matches[0].AudioBook == nil {
		t.Fatalf("unexpected matches response: %s", rec.Body.String())
	}
	matchID := mResp.Matches[0].ID

	// 2. Accept suggestion -> merges into final-empire
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/libraries/matches/"+matchID+"/accept", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("accept match = %d: %s", rec.Code, rec.Body.String())
	}
	b, _ := srv.DB.GetBook("final-empire")
	if b == nil || !b.HasExternalAudio || b.AudioSource != "imported" || b.HasAlignment {
		t.Fatalf("unexpected merged book: %+v", b)
	}

	// 3. POST /api/books/final-empire/align passes book="", zero_copy=true, copy_epub=false, track_ids=[t000] to worker!
	// GET /api/books/final-empire/alignment on paired-but-unaligned EPUB returns 404 (not audio-only fallback).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/final-empire/alignment", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET alignment on unaligned paired EPUB = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/final-empire/align", strings.NewReader(`{}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST align = %d: %s", rec.Code, rec.Body.String())
	}
	var alignJob db.JobRow
	_ = json.Unmarshal(rec.Body.Bytes(), &alignJob)
	select {
	case <-stub.alignCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Align worker call")
	}
	stub.mu.Lock()
	gotOpts := stub.lastAlignOpts
	stub.mu.Unlock()
	if gotOpts == nil || gotOpts.Book != "" || !gotOpts.ZeroCopy || gotOpts.CopyEPUB == nil || *gotOpts.CopyEPUB != false || len(gotOpts.TrackIDs) != 1 || gotOpts.TrackIDs[0] != "t000" {
		t.Fatalf("unexpected AlignOpts for unextracted external zero-copy book: %+v", gotOpts)
	}

	waitForJobStatus(t, srv.DB, alignJob.ID, "done")

	// 4. POST /api/books/final-empire/unlink splits back into separate EPUB + Audiobook & records rejection
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/final-empire/unlink", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST unlink = %d: %s", rec.Code, rec.Body.String())
	}
	var unlResp struct {
		AudioSlug string `json:"audio_slug"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &unlResp)
	if unlResp.AudioSlug == "" {
		t.Fatalf("missing audio_slug in unlink response: %s", rec.Body.String())
	}
	if restored, _ := srv.DB.GetBook(unlResp.AudioSlug); restored == nil || restored.HasEPUB || !restored.HasExternalAudio {
		t.Fatalf("restored audiobook invalid: %+v", restored)
	}
	if epAfter, _ := srv.DB.GetBook("final-empire"); epAfter == nil || epAfter.HasExternalAudio || epAfter.AudioSource != "tts" {
		t.Fatalf("epub after unlink invalid: %+v", epAfter)
	}

	// Simulate an already-extracted book.toml + segments.json on disk (audio_source="tts") before re-linking;
	// verify linking updates book.toml and subsequent SyncBook keeps audio_source="imported" & has_alignment=false.
	bdir := filepath.Join(srv.Lib.BooksDir, "final-empire")
	_ = os.MkdirAll(bdir, 0o755)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte("title = \"Mistborn: The Final Empire\"\nauthor = \"Brandon Sanderson\"\naudio_source = \"tts\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "segments.json"), []byte(`{"chapters":[]}`), 0o644)

	// 5. Manual POST /api/books/{audioSlug}/link with { epub_slug } re-links cleanly from audiobook side
	linkBody, _ := json.Marshal(map[string]string{"epub_slug": "final-empire"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/"+unlResp.AudioSlug+"/link", bytes.NewReader(linkBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST link = %d: %s", rec.Code, rec.Body.String())
	}
	if relinked, _ := srv.DB.GetBook("final-empire"); relinked == nil || !relinked.HasExternalAudio {
		t.Fatalf("expected final-empire to be re-linked, got %+v", relinked)
	}
	if _, err := srv.Lib.SyncBook("final-empire"); err != nil {
		t.Fatalf("SyncBook after link: %v", err)
	}
	afterSync, _ := srv.DB.GetBook("final-empire")
	if afterSync == nil || afterSync.AudioSource != "imported" || afterSync.HasAlignment || !afterSync.HasExternalAudio {
		t.Fatalf("SyncBook clobbered linked external audio state: %+v", afterSync)
	}

	// POST /api/books/final-empire/package with m4b=true on extracted zero-copy external book returns 400.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/final-empire/package", strings.NewReader(`{"m4b":true,"readaloud":false}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST package m4b on zero-copy external book = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	// POST /api/books/final-empire/align returns 409 Conflict if 1 of 2 external tracks is missing/offline.
	missingAudio := filepath.Join(audioRoot, "Sanderson", "Disc2Missing.m4b")
	_ = srv.DB.ReplaceBookAudioTracks("final-empire", []db.BookAudioTrackRow{
		{BookSlug: "final-empire", TrackID: "t000", TrackIndex: 0, SourcePath: audioPath, Ext: ".m4b", Codec: "aac", DurationMS: 600000},
		{BookSlug: "final-empire", TrackID: "t001", TrackIndex: 1, SourcePath: missingAudio, Ext: ".m4b", Codec: "aac", DurationMS: 600000},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/final-empire/align", strings.NewReader(`{}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST align with 1 offline track = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
}

func TestUnlinkRestoresAudiobookMetadataCoverAndClearsBorrowedSeries(t *testing.T) {
	outer := t.TempDir()
	ebooksRoot := filepath.Join(outer, "ebooks")
	audioRoot := filepath.Join(outer, "audiobooks")
	epubDir := filepath.Join(ebooksRoot, "Homer", "The Odyssey (5)")
	audioDir := filepath.Join(audioRoot, "Homer, Emily Wilson - translator", "The Odyssey")
	_ = os.MkdirAll(epubDir, 0o755)
	_ = os.MkdirAll(audioDir, 0o755)

	// Minimal valid EPUB with NO series in its own OPF metadata (Fagles translation)
	epubPath := filepath.Join(epubDir, "The Odyssey - Homer.epub")
	{
		f, err := os.Create(epubPath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		add := func(name, body string) {
			w, _ := zw.Create(name)
			_, _ = w.Write([]byte(body))
		}
		add("mimetype", "application/epub+zip")
		add("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
		add("content.opf", `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>The Odyssey</dc:title><dc:creator>Homer</dc:creator><dc:subject>Fagles</dc:subject><dc:date>1996</dc:date></metadata><manifest><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`)
		add("ch1.xhtml", `<html><body><p>Sing to me of the man, Muse.</p></body></html>`)
		_ = zw.Close()
		_ = f.Close()
	}

	audioPath := filepath.Join(audioDir, "The Odyssey - Audible Iliad & Odyssey, Book 2.m4b")
	_ = os.WriteFile(audioPath, []byte("fake-m4b-audio-bytes"), 0o644)
	// Valid 1x1 PNG sidecar cover for the audiobook
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde, 0x00, 0x00, 0x00,
		0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00,
		0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	_ = os.WriteFile(filepath.Join(audioDir, "cover.png"), pngBytes, 0o644)

	srv, sc, _ := newExternalTestServer(t, outer)
	sc.ProbeTrack = func(_ context.Context, p string) (*scanner.ProbedTrack, error) {
		return &scanner.ProbedTrack{
			Path:       p,
			Ext:        ".m4b",
			Codec:      "aac",
			DurationMS: 48751710,
			Tags: map[string]string{
				"album":        "The Odyssey",
				"album_artist": "Homer",
				"composer":     "Claire Danes",
				"series":       "Audible Iliad & Odyssey",
				"series-part":  "2",
				"date":         "2018",
				"genre":        "Classics",
				"description":  "Translated by Emily Wilson.",
			},
		}, nil
	}
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := srv.DB.ListLibraryRoots()
	var epRootID, auRootID string
	for _, r := range roots {
		if r.Kind == "ebooks" {
			epRootID = r.ID
		} else {
			auRootID = r.ID
		}
	}

	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "the-odyssey", Title: "The Odyssey", Author: "Homer", Genre: "Fagles", Year: 1996,
		CoverPath: "cover.jpg", Origin: "external", HasEPUB: true, EpubExtracted: true, AudioSource: "tts",
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-od-ep", BookSlug: "the-odyssey", RootID: epRootID, MediaKind: "epub", SourcePath: epubPath,
	})
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "the-odyssey-homer", Title: "The Odyssey", Author: "Homer", Narrator: "Claire Danes",
		Series: "Audible Iliad & Odyssey", SeriesIndex: 2, Genre: "Classics", Year: 2018,
		Origin: "external", HasEPUB: false, HasAlignment: true, AudioSource: "imported",
		ChapterCount: 28, RenderedChapters: 28, TotalDurationMS: 48751710,
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-od-au", BookSlug: "the-odyssey-homer", RootID: auRootID, MediaKind: "audiobook", SourcePath: audioPath, FastFingerprint: "fp-odyssey-wilson",
	})
	_ = srv.DB.ReplaceBookAudioTracks("the-odyssey-homer", []db.BookAudioTrackRow{
		{BookSlug: "the-odyssey-homer", TrackID: "t000", TrackIndex: 0, SourcePath: audioPath, Ext: ".m4b", Codec: "aac", DurationMS: 48751710},
	})

	// Merge them (copies audiobook series "Audible Iliad & Odyssey" onto the-odyssey EPUB)
	if err := srv.DB.MergeExternalAudioIntoEPUB("the-odyssey", "the-odyssey-homer", false, "match-od", 0.98, "Exact author & title match"); err != nil {
		t.Fatalf("MergeExternalAudioIntoEPUB: %v", err)
	}
	// Simulate extracted book.toml carrying the borrowed series
	bdir := filepath.Join(srv.Lib.BooksDir, "the-odyssey")
	_ = os.MkdirAll(bdir, 0o755)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte("title = \"The Odyssey\"\nauthor = \"Homer\"\nseries = \"Audible Iliad & Odyssey\"\nnarrator = \"Claire Danes\"\naudio_source = \"imported\"\n"), 0o644)

	// Unlink via API
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-odyssey/unlink", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST unlink = %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		AudioSlug string `json:"audio_slug"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.AudioSlug != "the-odyssey-homer" {
		t.Fatalf("audio_slug = %q, want the-odyssey-homer", resp.AudioSlug)
	}

	// Restored audiobook must have its own re-probed metadata & thumbnail (NOT Fagles / 1996 / blank cover!)
	au, _ := srv.DB.GetBook("the-odyssey-homer")
	if au == nil {
		t.Fatal("missing restored audiobook")
	}
	if au.Genre != "Classics" || au.Year != 2018 || au.Narrator != "Claire Danes" || au.Series != "Audible Iliad & Odyssey" {
		t.Fatalf("restored audiobook did not re-probe own metadata: genre=%q year=%d narrator=%q series=%q", au.Genre, au.Year, au.Narrator, au.Series)
	}
	if !strings.HasPrefix(au.CoverPath, "@cache/covers/") {
		t.Fatalf("expected restored audiobook to recover cached cover thumbnail, got %q", au.CoverPath)
	}
	if !strings.Contains(au.Description, "Emily Wilson") {
		t.Fatalf("expected restored audiobook description from tags, got %q", au.Description)
	}

	// Unlinked EPUB must have the audiobook-borrowed "Audible Iliad & Odyssey" series cleared!
	ep, _ := srv.DB.GetBook("the-odyssey")
	if ep == nil || ep.Series != "" {
		t.Fatalf("expected borrowed series cleared from unlinked EPUB, got %+v", ep)
	}
	if links, _ := srv.DB.ListBookSeriesLinksForBook("the-odyssey"); len(links) != 0 {
		t.Fatalf("expected no remaining series links on unlinked EPUB, got %+v", links)
	}
}

func TestSafeM4BPublishingAutoPublishAndHotfixDebounce(t *testing.T) {
	outer := t.TempDir()
	mediaRoot := filepath.Join(outer, "media")
	audioRoot := filepath.Join(mediaRoot, "audiobooks")
	if err := os.MkdirAll(audioRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Pre-place an unrelated human-narrated M4B at the exact default path to prove non-clobber disambiguation!
	humanPath := filepath.Join(audioRoot, "J.R.R. Tolkien", "The Hobbit (1937)", "The Hobbit.m4b")
	if err := os.MkdirAll(filepath.Dir(humanPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(humanPath, []byte("HUMAN-NARRATED-DO-NOT-CLOBBER"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, sc, _ := newExternalTestServer(t, mediaRoot)
	srv.Jobs.HotfixPublishDebounce = 80 * time.Millisecond
	srv.Jobs.ProbeM4BSlug = func(_ context.Context, path string) (string, error) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(string(raw), "VARROVOX-M4B-BUILD-") {
			return "the-hobbit", nil
		}
		return "", nil
	}

	stub := srv.Worker.(*extStubWorker)
	stub.pkgCalled = make(chan string, 4)

	if err := sc.SeedEnvRoots(nil, []string{audioRoot}, nil, true, false); err != nil {
		t.Fatal(err)
	}

	// Create a managed TTS book with 1 chapter ready to render
	bdir := filepath.Join(srv.Lib.BooksDir, "the-hobbit")
	_ = os.MkdirAll(filepath.Join(bdir, "script"), 0o755)
	_ = os.MkdirAll(filepath.Join(bdir, "out", "audio"), 0o755)
	_ = os.WriteFile(filepath.Join(bdir, "original.epub"), []byte("PK\x03\x04epub"), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(
		"title = \"The Hobbit\"\n"+
			"author = \"J.R.R. Tolkien\"\n"+
			"year = 1937\n"+
			"voice = \"bm_lewis\"\n"+
			"lang = \"b\"\n"+
			"speed = 1.0\n\n"+
			"[[chapters]]\n"+
			"title = \"Chapter 1\"\n"+
			"file = \"01.md\"\n",
	), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "segments.json"), []byte(`{"chapters":[{"file":"01.md","segments":[{"id":"p1-s1","text":"In a hole in the ground."}]}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(bdir, "script", "01.md"), []byte("[p1-s1] In a hole in the ground.\n"), 0o644)

	// Stub render creates alignment.json with chapter 1 rendered so SyncBook reports 1/1 rendered!
	stub.onRender = func(slug string, _ []int) {
		alPath := filepath.Join(srv.Lib.BooksDir, slug, "out", "alignment.json")
		_ = os.WriteFile(alPath, []byte(`{"version":1,"chapters":[{"index":1,"title":"Chapter 1","file":"01.md","stem":"01","audio":"audio/01.m4a","duration_ms":5000,"segments":[]}]}`), 0o644)
	}
	if _, err := srv.Lib.SyncBook("the-hobbit"); err != nil {
		t.Fatal(err)
	}

	h := srv.Handler()

	// 1. Toggle auto_publish_m4b via PATCH /api/libraries/settings and confirm GET /api/libraries reflects it
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/libraries/settings", strings.NewReader(`{"auto_publish_m4b":true}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auto_publish_m4b":true`) {
		t.Fatalf("PATCH /api/libraries/settings = %d: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/libraries", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auto_publish_m4b":true`) || !strings.Contains(rec.Body.String(), `"active_publish_dir":`) {
		t.Fatalf("GET /api/libraries missing publish info: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Trigger full render -> should auto-publish M4B to disambiguated path without clobbering humanPath!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-hobbit/render", strings.NewReader(`{}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST render = %d: %s", rec.Code, rec.Body.String())
	}

	var firstPublished string
	select {
	case firstPublished = <-stub.pkgCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto-publish package job after full render")
	}
	resolvedAudioRoot, _ := filepath.EvalSymlinks(audioRoot)
	if resolvedAudioRoot == "" {
		resolvedAudioRoot = audioRoot
	}
	wantDisambig := filepath.Join(resolvedAudioRoot, "J.R.R. Tolkien", "The Hobbit (1937)", "The Hobbit (Varrovox - Lewis).m4b")
	if filepath.Clean(firstPublished) != filepath.Clean(wantDisambig) {
		t.Fatalf("expected non-clobber disambiguated path %q, got %q", wantDisambig, firstPublished)
	}
	// Human M4B MUST remain 100% untouched!
	humanBytes, _ := os.ReadFile(humanPath)
	if string(humanBytes) != "HUMAN-NARRATED-DO-NOT-CLOBBER" {
		t.Fatalf("HUMAN M4B WAS CLOBBERED! got %q", string(humanBytes))
	}
	// Zero double-copy: books/the-hobbit/out/m4b/ must not contain an M4B!
	if entries, _ := os.ReadDir(filepath.Join(bdir, "out", "m4b")); len(entries) > 0 {
		t.Fatalf("expected zero double-copy in out/m4b, found %d entries", len(entries))
	}

	// Wait for package job to persist published_exports & finish
	pollUntil(t, 3*time.Second, "published_exports persisted and fresh", func() bool {
		pub, _ := srv.DB.GetPublishedExport("the-hobbit", "m4b")
		return pub != nil && !pub.Stale
	})
	waitForAllJobsIdle(t, srv.DB)

	// 3. GET /api/books/the-hobbit/exports/m4b serves directly from published_exports.dest_path!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/the-hobbit/exports/m4b", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "VARROVOX-M4B-BUILD-1" {
		t.Fatalf("GET exports/m4b = %d %q, want 200 VARROVOX-M4B-BUILD-1", rec.Code, rec.Body.String())
	}

	// 4. Trigger pronunciation hot-fix -> marks published_exports stale and debounces an atomic republish
	//    to the SAME disambiguated path (NOT creating "(Varrovox - Lewis 2).m4b")!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-hobbit/hotfix", strings.NewReader(
		`{"mode":"lexicon","chapter_index":1,"lexicon_entry":{"word":"Smaug","say":"Smowg"}}`,
	)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST hotfix = %d: %s", rec.Code, rec.Body.String())
	}
	if pub, _ := srv.DB.GetPublishedExport("the-hobbit", "m4b"); pub == nil || !pub.Stale {
		t.Fatalf("expected published_exports.stale=true immediately after hotfix, got %+v", pub)
	}

	var secondPublished string
	select {
	case secondPublished = <-stub.pkgCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for hotfix debounced republish")
	}
	if filepath.Clean(secondPublished) != filepath.Clean(wantDisambig) {
		t.Fatalf("hotfix republish changed destination path: got %q, want %q", secondPublished, wantDisambig)
	}
	// Wait for republish job to clear stale flag
	pollUntil(t, 3*time.Second, "republish job to clear stale flag", func() bool {
		pub, _ := srv.DB.GetPublishedExport("the-hobbit", "m4b")
		return pub != nil && !pub.Stale
	})
	waitForAllJobsIdle(t, srv.DB)
	if got, _ := os.ReadFile(wantDisambig); string(got) != "VARROVOX-M4B-BUILD-2" {
		t.Fatalf("expected atomically replaced M4B contents BUILD-2, got %q", string(got))
	}

	// Read-only POST /scan MUST NOT mark published_exports stale or schedule an unsolicited republish!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-hobbit/scan", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST scan = %d: %s", rec.Code, rec.Body.String())
	}
	var scanJob db.JobRow
	_ = json.Unmarshal(rec.Body.Bytes(), &scanJob)
	waitForJobStatus(t, srv.DB, scanJob.ID, "done")
	if pub, _ := srv.DB.GetPublishedExport("the-hobbit", "m4b"); pub == nil || pub.Stale {
		t.Fatalf("read-only scan marked published M4B stale! pub=%+v", pub)
	}
	if srv.Jobs.HasScheduledRepublish("the-hobbit") {
		t.Fatalf("read-only scan scheduled an unexpected M4B republish timer")
	}
	if activePkg, _ := srv.DB.HasActiveJobKindForSlug("the-hobbit", model.JobKindPackage); activePkg {
		t.Fatalf("read-only scan enqueued an unexpected package job")
	}
	select {
	case extra := <-stub.pkgCalled:
		t.Fatalf("read-only scan triggered unexpected republish to %q!", extra)
	default:
	}

	// PATCH /config renaming Title marks published_exports stale; republish writes new path
	// AND cleans up the superseded old Varrovox-owned M4B so zero duplicates remain!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/books/the-hobbit/config", strings.NewReader(`{"title":"The Hobbit Revised"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH config rename = %d: %s", rec.Code, rec.Body.String())
	}
	if pub, _ := srv.DB.GetPublishedExport("the-hobbit", "m4b"); pub == nil || !pub.Stale {
		t.Fatalf("title rename did not mark published_exports stale: %+v", pub)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-hobbit/package", strings.NewReader(`{"m4b":true,"readaloud":false,"publish":true}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST package after rename = %d: %s", rec.Code, rec.Body.String())
	}
	var renamePkgJob db.JobRow
	_ = json.Unmarshal(rec.Body.Bytes(), &renamePkgJob)
	var renamedPath string
	select {
	case renamedPath = <-stub.pkgCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for renamed M4B publish")
	}
	wantRenamed := filepath.Join(resolvedAudioRoot, "J.R.R. Tolkien", "The Hobbit Revised (1937)", "The Hobbit Revised.m4b")
	if filepath.Clean(renamedPath) != filepath.Clean(wantRenamed) {
		t.Fatalf("renamed M4B path = %q, want %q", renamedPath, wantRenamed)
	}
	waitForJobStatus(t, srv.DB, renamePkgJob.ID, "done")
	if _, err := os.Stat(wantDisambig); !os.IsNotExist(err) {
		t.Fatalf("superseded old published M4B %q was NOT cleaned up after rename", wantDisambig)
	}
	// Human M4B must STILL be untouched!
	if hb, _ := os.ReadFile(humanPath); string(hb) != "HUMAN-NARRATED-DO-NOT-CLOBBER" {
		t.Fatalf("HUMAN M4B touched during superseded cleanup: %q", string(hb))
	}

	// Deleting the published M4B from disk + rendering with auto_publish_m4b OFF prunes
	// the dead published_exports row and does NOT silently resurrect the deleted M4B!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/libraries/settings", strings.NewReader(`{"auto_publish_m4b":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("disable auto_publish_m4b = %d", rec.Code)
	}
	if err := os.Remove(wantRenamed); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/the-hobbit/render", strings.NewReader(`{"only":[1]}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST render after manual M4B delete = %d", rec.Code)
	}
	var postDeleteRenderJob db.JobRow
	_ = json.Unmarshal(rec.Body.Bytes(), &postDeleteRenderJob)
	waitForJobStatus(t, srv.DB, postDeleteRenderJob.ID, "done")
	if pub, _ := srv.DB.GetPublishedExport("the-hobbit", "m4b"); pub != nil {
		t.Fatalf("dead published_exports row was not pruned after manual delete: %+v", pub)
	}
	if srv.Jobs.HasScheduledRepublish("the-hobbit") {
		t.Fatalf("render after manual M4B delete scheduled an unexpected republish timer")
	}
	if activePkg, _ := srv.DB.HasActiveJobKindForSlug("the-hobbit", model.JobKindPackage); activePkg {
		t.Fatalf("render after manual M4B delete enqueued an unexpected package job")
	}
	select {
	case resurrected := <-stub.pkgCalled:
		t.Fatalf("deleted M4B was resurrected at %q despite auto_publish_m4b=false!", resurrected)
	default:
	}

	// Kokoro comma-blend voice formats cleanly in disambiguated filename (no raw "=60,am_onyx=40").
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "blend-book", Title: "The Hobbit", Author: "J.R.R. Tolkien", Year: 1937,
		Voice: "bm_george=60,am_onyx=40", Origin: "managed", HasEPUB: true,
	})
	blendDest, _, err := srv.Lib.ResolveM4BPublishDest("blend-book", nil)
	if err != nil {
		t.Fatalf("ResolveM4BPublishDest blend-book: %v", err)
	}
	wantBlend := filepath.Join(resolvedAudioRoot, "J.R.R. Tolkien", "The Hobbit (1937)", "The Hobbit (Varrovox - George + Onyx).m4b")
	if filepath.Clean(blendDest) != filepath.Clean(wantBlend) {
		t.Fatalf("blend voice disambig = %q, want %q", blendDest, wantBlend)
	}

	// Disabling a library root clears publish_target=false, and changing kind on a from_env root returns 400.
	rootsList, _ := srv.DB.ListLibraryRoots()
	auRootID := rootsList[0].ID
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/libraries/"+auRootID, strings.NewReader(`{"kind":"mixed"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH kind on from_env root = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/libraries/"+auRootID, strings.NewReader(`{"enabled":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH disable root = %d: %s", rec.Code, rec.Body.String())
	}
	if rAfter, _ := srv.DB.GetLibraryRoot(auRootID); rAfter == nil || rAfter.PublishTarget {
		t.Fatalf("disabling root kept publish_target=true: %+v", rAfter)
	}
	// Re-enable before symlink escape check
	_ = srv.DB.UpdateLibraryRoot(db.LibraryRootRow{
		ID: auRootID, Name: rootsList[0].Name, Path: rootsList[0].Path, Kind: "audiobooks",
		FromEnv: true, Enabled: true, Writable: true, PublishTarget: true,
	})

	// 5. Symlink escape defense: ResolveM4BPublishDest rejects a symlinked author folder pointing outside publish root!
	outsideDir := t.TempDir()
	evilLink := filepath.Join(audioRoot, "Evil Author")
	if err := os.Symlink(outsideDir, evilLink); err == nil {
		_ = srv.DB.UpsertBook(db.BookRow{Slug: "evil-book", Title: "Evil Book", Author: "Evil Author", Origin: "managed", HasEPUB: true})
		if dest, _, err := srv.Lib.ResolveM4BPublishDest("evil-book", nil); err == nil {
			t.Fatalf("expected ResolveM4BPublishDest to reject symlink escape, got dest=%q", dest)
		}
	}
}

func TestAcceptAllSafeMatchesSkipsAmbiguousAndEditionFlagged(t *testing.T) {
	outer := t.TempDir()
	srv, _, _ := newExternalTestServer(t, outer)
	h := srv.Handler()

	addPair := func(epSlug, auSlug, title, author string) {
		_ = srv.DB.UpsertBook(db.BookRow{
			Slug: epSlug, Title: title, Author: author, Origin: "external", HasEPUB: true, AudioSource: "tts",
		})
		_ = srv.DB.UpsertBook(db.BookRow{
			Slug: auSlug, Title: title, Author: author, Origin: "external", HasEPUB: false, AudioSource: "imported", HasAlignment: true,
		})
		_ = srv.DB.UpsertBookSource(db.BookSourceRow{
			ID: "src-ep-" + epSlug, BookSlug: epSlug, RootID: "r-ep", MediaKind: "epub", SourcePath: "/media/books/" + epSlug + ".epub",
		})
		_ = srv.DB.UpsertBookSource(db.BookSourceRow{
			ID: "src-au-" + auSlug, BookSlug: auSlug, RootID: "r-au", MediaKind: "audiobook", SourcePath: "/media/audio/" + auSlug + ".m4b",
		})
		_ = srv.DB.ReplaceBookAudioTracks(auSlug, []db.BookAudioTrackRow{
			{BookSlug: auSlug, TrackID: "t000", TrackIndex: 0, SourcePath: "/media/audio/" + auSlug + ".m4b", Ext: ".m4b", Codec: "aac", DurationMS: 60000, FastFingerprint: "fp-" + auSlug},
		})
	}

	// 1. Two clean unambiguous matches -> MUST be merged!
	addPair("hp1-ep", "hp1-au", "Harry Potter 1", "J.K. Rowling")
	addPair("disc1-ep", "disc1-au", "Book 01 - The Colour of Magic", "Terry Pratchett")
	_ = srv.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
		ID: "m-hp1", EPUBSlug: "hp1-ep", AudioSlug: "hp1-au", Score: 0.82, Reason: "Same author & similar title", Status: "pending",
	})
	_ = srv.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
		ID: "m-disc1", EPUBSlug: "disc1-ep", AudioSlug: "disc1-au", Score: 0.88, Reason: "Same author & matching title tokens", Status: "pending",
	})

	// 2. Ambiguous multi-candidate match (two Good Omens EPUBs competing for one audio) -> MUST be skipped!
	addPair("go-gaiman", "go-au", "Good Omens", "Neil Gaiman")
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "go-pratchett", Title: "Good Omens", Author: "Terry Pratchett", Origin: "external", HasEPUB: true, AudioSource: "tts",
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-ep-go-pratchett", BookSlug: "go-pratchett", RootID: "r-ep", MediaKind: "epub", SourcePath: "/media/books/go-pratchett.epub",
	})
	_ = srv.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
		ID: "m-go1", EPUBSlug: "go-gaiman", AudioSlug: "go-au", Score: 0.98, Reason: "Exact author & title match (multiple candidates)", Status: "pending",
	})
	_ = srv.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
		ID: "m-go2", EPUBSlug: "go-pratchett", AudioSlug: "go-au", Score: 0.98, Reason: "Exact author & title match (multiple candidates)", Status: "pending",
	})

	// 3. Edition-flagged dramatized match -> MUST be skipped!
	addPair("ag-ep", "ag-au", "American Gods", "Neil Gaiman")
	_ = srv.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
		ID: "m-ag", EPUBSlug: "ag-ep", AudioSlug: "ag-au", Score: 0.76, Reason: "Same author & similar title (Dramatized)", Status: "pending",
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/libraries/matches/accept-all", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST accept-all = %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK        bool `json:"ok"`
		Merged    int  `json:"merged"`
		Skipped   int  `json:"skipped"`
		Remaining []struct {
			ID string `json:"id"`
		} `json:"remaining"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode accept-all: %v", err)
	}
	if resp.Merged != 2 || resp.Skipped != 3 || len(resp.Remaining) != 3 {
		t.Fatalf("expected merged=2 skipped=3 remaining=3, got %+v", resp)
	}
	// Verify clean matches merged onto EPUB slugs and audio-only rows were removed
	for _, slug := range []string{"hp1-ep", "disc1-ep"} {
		b, _ := srv.DB.GetBook(slug)
		if b == nil || !b.HasExternalAudio || b.AudioSource != "imported" {
			t.Fatalf("expected %s to be merged with external audio, got %+v", slug, b)
		}
	}
	// Verify ambiguous and dramatized books were NOT merged
	for _, slug := range []string{"go-gaiman", "go-pratchett", "ag-ep"} {
		b, _ := srv.DB.GetBook(slug)
		if b == nil || b.HasExternalAudio {
			t.Fatalf("expected %s NOT to be bulk-merged, got %+v", slug, b)
		}
	}
}

func TestMissingExternalBooksHiddenFromLibraryAndPrunable(t *testing.T) {
	outer := t.TempDir()
	srv, _, _ := newExternalTestServer(t, outer)
	h := srv.Handler()

	// Seed one live external audiobook, one missing external audiobook, and one hidden live external book.
	livePath := filepath.Join(outer, "live.m4b")
	if err := os.WriteFile(livePath, []byte("LIVE-M4B"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "live-book", Title: "Live Book", Author: "Author A", Origin: "external",
		AudioSource: "imported", HasEPUB: false, HasAlignment: true, ChapterCount: 10, Missing: false,
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-live", BookSlug: "live-book", RootID: "r-au", MediaKind: "audiobook", SourcePath: livePath, Missing: false,
	})

	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "stale-missing", Title: "Stale Missing", Author: "Author A", Origin: "external",
		AudioSource: "imported", HasEPUB: false, HasAlignment: true, ChapterCount: 50, Missing: true,
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-missing", BookSlug: "stale-missing", RootID: "r-au", MediaKind: "audiobook",
		SourcePath: filepath.Join(outer, "deleted.mp3"), Missing: true,
	})
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "stale-missing-2", Title: "Stale Missing Two", Author: "Author B", Origin: "external",
		AudioSource: "imported", HasEPUB: false, HasAlignment: true, ChapterCount: 12, Missing: true,
	})
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "hidden-live", Title: "Hidden Live", Author: "Author C", Origin: "external",
		AudioSource: "imported", HasEPUB: false, Hidden: true, Missing: false,
	})

	// 1. GET /api/books excludes missing and hidden books by default.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/books = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Books []db.BookRow `json:"books"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Books) != 1 || listResp.Books[0].Slug != "live-book" {
		t.Fatalf("expected only live-book in default GET /api/books, got %+v", listResp.Books)
	}

	// 2. GET /api/books?include_missing=1 includes missing books for admin (supports vv books list --missing).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books?include_missing=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/books?include_missing=1 = %d", rec.Code)
	}
	listResp.Books = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Books) != 3 {
		t.Fatalf("expected 3 books (1 live + 2 missing) with include_missing=1, got %d", len(listResp.Books))
	}

	// 3. GET /api/libraries reports missing_count=2 and GET /api/libraries/missing lists both; /hidden lists only live hidden.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/libraries", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/libraries = %d", rec.Code)
	}
	var libsResp struct {
		HiddenCount  int `json:"hidden_count"`
		MissingCount int `json:"missing_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &libsResp)
	if libsResp.MissingCount != 2 || libsResp.HiddenCount != 1 {
		t.Fatalf("expected missing_count=2 hidden_count=1, got %+v", libsResp)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/libraries/missing", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/libraries/missing = %d", rec.Code)
	}
	listResp.Books = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Books) != 2 {
		t.Fatalf("expected 2 missing books, got %+v", listResp.Books)
	}

	// 4. POST /api/libraries/missing/prune refuses to prune a live external book and prunes a specific missing slug.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/libraries/missing/prune", strings.NewReader(`{"slugs":["live-book","stale-missing"]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST prune = %d: %s", rec.Code, rec.Body.String())
	}
	var pruneResp struct {
		OK        bool         `json:"ok"`
		Removed   int          `json:"removed"`
		Skipped   int          `json:"skipped"`
		Remaining []db.BookRow `json:"remaining"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pruneResp)
	if pruneResp.Removed != 1 || pruneResp.Skipped != 1 || len(pruneResp.Remaining) != 1 || pruneResp.Remaining[0].Slug != "stale-missing-2" {
		t.Fatalf("unexpected prune response: %+v", pruneResp)
	}
	if b, _ := srv.DB.GetBook("live-book"); b == nil {
		t.Fatalf("live-book must NOT be deleted by prune")
	}
	if b, _ := srv.DB.GetBook("stale-missing"); b != nil {
		t.Fatalf("stale-missing should have been permanently purged, still found: %+v", b)
	}

	// 5. DELETE /api/books/{slug} on an already-missing external book permanently deletes its DB row (doesn't just hide it).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/books/stale-missing-2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE missing external book = %d: %s", rec.Code, rec.Body.String())
	}
	if b, _ := srv.DB.GetBook("stale-missing-2"); b != nil {
		t.Fatalf("expected DELETE on missing external book to purge row, got %+v", b)
	}
	if _, err := os.Stat(livePath); err != nil {
		t.Fatalf("live external media file must remain untouched on disk: %v", err)
	}
}

func TestStreamlinedFlow_AutoExtractAutoPrepApplyAllAndLinkSync(t *testing.T) {
	outer := t.TempDir()
	ebooksRoot := filepath.Join(outer, "ebooks")
	audioRoot := filepath.Join(outer, "audiobooks")
	epubPath := filepath.Join(ebooksRoot, "Author", "AutoBook.epub")
	m4bPath := filepath.Join(audioRoot, "Author", "PairBook.m4b")
	pairEpubPath := filepath.Join(ebooksRoot, "Author", "PairBook.epub")
	for _, p := range []string{epubPath, m4bPath, pairEpubPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("FAKE-BYTES"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	srv, sc, _ := newExternalTestServer(t, outer)
	stub := srv.Worker.(*extStubWorker)
	stub.alignCalled = make(chan struct{}, 4)
	if err := sc.SeedEnvRoots([]string{ebooksRoot}, []string{audioRoot}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	roots, _ := srv.DB.ListLibraryRoots()
	var epubRootID, audioRootID string
	for _, r := range roots {
		if r.Kind == "ebooks" {
			epubRootID = r.ID
		} else {
			audioRootID = r.ID
		}
	}

	// 1. Auto-extract + Auto-Prep during POST /render with auto_prep=true on an unextracted external EPUB
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "auto-book", Title: "Auto Book", Author: "Author", Origin: "external",
		HasEPUB: true, EpubExtracted: false, AudioSource: "tts",
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-auto-ep", BookSlug: "auto-book", RootID: epubRootID, MediaKind: "epub", SourcePath: epubPath,
	})

	extracted := atomic.Bool{}
	rendered := make(chan struct{}, 1)
	stub.onExtract = func(slug string) {
		extracted.Store(true)
		bdir := filepath.Join(srv.Lib.BooksDir, slug)
		_ = os.MkdirAll(bdir, 0o755)
		_ = os.WriteFile(filepath.Join(bdir, "book.toml"), []byte(
			"title = \"Auto Book\"\nauthor = \"Author\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n\n[[chapters]]\nfile = \"01.md\"\ntitle = \"Chapter 1\"\n",
		), 0o644)
		_ = os.WriteFile(filepath.Join(bdir, "segments.json"), []byte(`{"chapters":[]}`), 0o644)
	}
	stub.prepJSON = `{"lexicon":[{"word":"Kelsier","respell":"KEL-see-er","rationale":"Proper noun"}]}`
	stub.onRender = func(slug string, _ []int) {
		if slug == "auto-book" {
			select {
			case rendered <- struct{}{}:
			default:
			}
		}
	}

	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/auto-book/render", strings.NewReader(`{"auto_prep":true}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST render auto_prep = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-rendered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto-extract + auto-prep + render")
	}
	if !extracted.Load() {
		t.Fatal("expected unextracted book to auto-extract before render")
	}
	lex, err := srv.Lib.ReadBookLexicon("auto-book")
	if err != nil || len(lex.Entries) != 1 || lex.Entries[0].Word != "Kelsier" {
		t.Fatalf("expected auto_prep to apply Kelsier lexicon fix, got err=%v lex=%+v", err, lex)
	}

	// 2. Bulk POST /proposals/apply-all applies pending proposals in one request
	_ = srv.DB.ReplacePendingProposals("auto-book", []db.ProposalRow{
		{ID: "p1", BookSlug: "auto-book", Kind: "lexicon", Target: "Vin", PayloadJSON: `{"word":"Vin","say":"Vinn"}`, Status: "pending"},
		{ID: "p2", BookSlug: "auto-book", Kind: "lexicon", Target: "Sazed", PayloadJSON: `{"word":"Sazed","respell":"SAY-zed"}`, Status: "pending"},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/auto-book/proposals/apply-all", strings.NewReader(`{"action":"accept"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST proposals/apply-all = %d: %s", rec.Code, rec.Body.String())
	}
	var applyResp struct {
		OK      bool `json:"ok"`
		Applied int  `json:"applied"`
		Failed  int  `json:"failed"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &applyResp)
	if !applyResp.OK || applyResp.Applied != 2 || applyResp.Failed != 0 {
		t.Fatalf("unexpected apply-all response: %+v", applyResp)
	}

	// 3. POST /api/books/{slug}/link with { audio_slug, sync: true } links AND enqueues align
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "pair-epub", Title: "Pair Book", Author: "Author", Origin: "external",
		HasEPUB: true, EpubExtracted: false, AudioSource: "tts",
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-pair-ep", BookSlug: "pair-epub", RootID: epubRootID, MediaKind: "epub", SourcePath: pairEpubPath,
	})
	_ = srv.DB.UpsertBook(db.BookRow{
		Slug: "pair-audio", Title: "Pair Book", Author: "Author", Narrator: "Reader", Origin: "external",
		HasEPUB: false, EpubExtracted: false, AudioSource: "imported", HasExternalAudio: true,
	})
	_ = srv.DB.UpsertBookSource(db.BookSourceRow{
		ID: "src-pair-au", BookSlug: "pair-audio", RootID: audioRootID, MediaKind: "audiobook", SourcePath: m4bPath,
	})
	_ = srv.DB.ReplaceBookAudioTracks("pair-audio", []db.BookAudioTrackRow{
		{BookSlug: "pair-audio", TrackID: "t000", TrackIndex: 0, SourcePath: m4bPath, Ext: ".m4b", Codec: "aac", DurationMS: 60000},
	})

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/pair-epub/link", strings.NewReader(`{"audio_slug":"pair-audio","sync":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST link with sync=true = %d: %s", rec.Code, rec.Body.String())
	}
	var linkResp struct {
		OK  bool       `json:"ok"`
		Job *db.JobRow `json:"job"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &linkResp)
	if !linkResp.OK || linkResp.Job == nil || linkResp.Job.Kind != "align" {
		t.Fatalf("expected link with sync=true to return align job, got %+v (%s)", linkResp, rec.Body.String())
	}
	select {
	case <-stub.alignCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Align worker call from link+sync")
	}
	waitForJobStatus(t, srv.DB, linkResp.Job.ID, "done")
}
