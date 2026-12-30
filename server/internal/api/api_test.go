package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type fakeSayCall struct {
	Slug     string
	Text     string
	Raw      bool
	Voice    string
	Lang     string
	Speed    float64
	Override *model.LexiconEntry
}

type fakeWorker struct {
	mu        sync.Mutex
	lastSay   fakeSayCall
	onExtract func(epubPath, slug string) (*worker.ExtractResult, error)
}

func (f *fakeWorker) Extract(ctx context.Context, epubPath, slug string, force bool) (*worker.ExtractResult, error) {
	f.mu.Lock()
	hook := f.onExtract
	f.mu.Unlock()
	if hook != nil {
		return hook(epubPath, slug)
	}
	return &worker.ExtractResult{Slug: "demo", BookDir: "/tmp/demo"}, nil
}
func (f *fakeWorker) ExtractWithOpts(ctx context.Context, opts worker.ExtractOpts) (*worker.ExtractResult, error) {
	return f.Extract(ctx, opts.EPUB, opts.Slug, opts.Force)
}
func (f *fakeWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	return map[string]any{"unknown": 1}, nil
}
func (f *fakeWorker) Prep(ctx context.Context, slug string, onProgress worker.ProgressFunc) (json.RawMessage, error) {
	return json.RawMessage(`{"lexicon":[],"sentence_edits":[],"sentence_skips":[]}`), nil
}
func (f *fakeWorker) Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *model.LexiconEntry) (*worker.SayResult, error) {
	f.mu.Lock()
	f.lastSay = fakeSayCall{Slug: slug, Text: text, Raw: raw, Voice: voice, Lang: lang, Speed: speed, Override: override}
	f.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
	_ = os.WriteFile(outPath, []byte("RIFF0000WAVEfake"), 0o644)
	return &worker.SayResult{Phonemes: "tˈɛst", AudioPath: outPath, DurationMS: 450}, nil
}
func (f *fakeWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*worker.ProofResult, error) {
	_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
	_ = os.WriteFile(outPath, []byte("RIFF0000WAVEproof"), 0o644)
	return &worker.ProofResult{AudioPath: outPath, DurationMS: 1200}, nil
}
func (f *fakeWorker) Render(ctx context.Context, slug string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
	if onProgress != nil {
		onProgress(map[string]any{"event": "chapter_start", "progress": float64(1), "total": float64(1), "title": "Ch 1"})
		onProgress(map[string]any{"event": "chapter_done", "chapter": float64(1)})
	}
	return map[string]any{"chapters": 1}, nil
}
func (f *fakeWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{Artifacts: map[string]string{}}, nil
}
func (f *fakeWorker) PackageWithOpts(ctx context.Context, slug string, opts worker.PackageOpts, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return f.Package(ctx, slug, opts.M4B, opts.MP3, opts.Readaloud, onProgress)
}
func (f *fakeWorker) ImportAudio(ctx context.Context, opts worker.ImportAudioOpts, onProgress worker.ProgressFunc) (*worker.ExtractResult, error) {
	slug := opts.Slug
	if slug == "" {
		slug = "imported-audio"
	}
	return &worker.ExtractResult{Slug: slug}, nil
}
func (f *fakeWorker) Align(ctx context.Context, opts worker.AlignOpts, onProgress worker.ProgressFunc) (map[string]any, error) {
	slug := opts.Book
	if slug == "" {
		slug = opts.Slug
	}
	if slug == "" {
		slug = "aligned-book"
	}
	return map[string]any{"slug": slug, "aligned_chapters": 1}, nil
}
func (f *fakeWorker) Status() worker.WorkerStatus { return worker.WorkerStatus{Mode: "fake"} }
func (f *fakeWorker) Close() error                { return nil }

func pollUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, desc)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForJobStatus(t *testing.T, database *db.DB, jobID, want string) *db.JobRow {
	t.Helper()
	if jobID == "" {
		t.Fatal("waitForJobStatus called with empty jobID")
	}
	var got *db.JobRow
	pollUntil(t, 5*time.Second, "job "+jobID+" to reach status "+want, func() bool {
		cur, err := database.GetJob(jobID)
		if err != nil || cur == nil {
			return false
		}
		got = cur
		return cur.Status == want || cur.Status == "failed" || cur.Status == "cancelled"
	})
	if got == nil || got.Status != want {
		t.Fatalf("job %s reached %+v, want status %q", jobID, got, want)
	}
	return got
}

func waitForAllJobsIdle(t *testing.T, database *db.DB) {
	t.Helper()
	pollUntil(t, 5*time.Second, "all jobs to finish", func() bool {
		jobsList, err := database.ListJobs(200)
		if err != nil {
			return false
		}
		for _, j := range jobsList {
			if j.Status == "queued" || j.Status == "running" {
				return false
			}
		}
		return true
	})
}

func setupTestServer(t *testing.T) (*api.Server, string, func()) {
	t.Helper()
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	exportDir := filepath.Join(root, "exports")
	bookDir := filepath.Join(booksDir, "demo-book")
	for _, p := range []string{
		filepath.Join(bookDir, "source"),
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
		filepath.Join(bookDir, "out", "readaloud", "Author", "Demo (2024)"),
		lexDir,
		exportDir,
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Write a minimal valid original.epub + pre-segmented xhtml so EnsureSegmentedEPUB can be tested
	var epubBuf bytes.Buffer
	zw := zip.NewWriter(&epubBuf)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("OEBPS/ch1.xhtml")
	_, _ = cw.Write([]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Original</p></body></html>`))
	_ = zw.Close()
	_ = os.WriteFile(filepath.Join(bookDir, "original.epub"), epubBuf.Bytes(), 0o644)
	_ = os.MkdirAll(filepath.Join(bookDir, "xhtml", "OEBPS"), 0o755)
	_ = os.WriteFile(filepath.Join(bookDir, "xhtml", "OEBPS", "ch1.xhtml"),
		[]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p><span id="p001-s0001">Segmented</span></p></body></html>`), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(`
title = "Demo Book"
author = "Author"
year = 2024
voice = "bm_lewis"
lang = "b"
speed = 1.0
lexicons = ["golf"]

[pauses]
heading = 1.0
subheading = 0.8
paragraph = 0.5
section = 1.4
chapter_start = 0.5
chapter_end = 2.0

[[chapters]]
title = "Chapter 1"
file = "01-ch1.md"
`), 0o644)

	chMD := "<!-- source: ch1.xhtml -->\n\n# [p001-s0001] Chapter One.\n\n[p001-s0002] When you read a putt, stay calm.\n[p001-s0003] Jack Nicklaus agreed.\n"
	_ = os.WriteFile(filepath.Join(bookDir, "source", "01-ch1.md"), []byte(chMD), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "script", "01-ch1.md"), []byte(chMD), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "out", "audio", "01-ch1.m4a"), []byte("0123456789abcdefghij"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "out", "alignment.json"), []byte(`{
		"version": 1, "sample_rate": 24000, "voice": "bm_lewis", "lang": "b", "speed": 1.0,
		"chapters": [{"index":1,"title":"Chapter 1","file":"01-ch1.md","stem":"01-ch1","audio":"audio/01-ch1.m4a","duration_ms":5000,"segments":[]}]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "out", "readaloud", "Author", "Demo (2024)", "Demo.epub"), []byte("PKreadaloud"), 0o644)
	_ = os.WriteFile(filepath.Join(lexDir, "golf.toml"), []byte("lang = \"b\"\n\n[putting]\nph = \"pˈʌtɪŋ\"\n"), 0o644)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		BooksDir:           booksDir,
		LexiconsDir:        lexDir,
		CacheDir:           filepath.Join(root, "cache"),
		ExportReadaloudDir: exportDir,
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)

	return srv, exportDir, func() {
		srv.Close()
		jm.Close()
		hub.Close()
		database.Close()
	}
}

func TestBooksAndConfigAndLexiconAndScriptPatching(t *testing.T) {
	srv, exportDir, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// 1. List books
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/books: %d %s", rec.Code, rec.Body.String())
	}
	var listRes struct{ Books []db.BookRow }
	_ = json.Unmarshal(rec.Body.Bytes(), &listRes)
	if len(listRes.Books) != 1 || listRes.Books[0].Slug != "demo-book" || listRes.Books[0].IsLegacy {
		t.Fatalf("unexpected books: %+v", listRes.Books)
	}

	// 2. Patch sentence in script + skip + restore
	body := `{"seg_id":"p001-s0002","text":"When you [read](/ɹˈiːd/) a putt, stay calm."}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/books/demo-book/chapters/01-ch1.md/script", strings.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("PATCH script failed: %d %s", rec.Code, rec.Body.String())
	}
	var sv library.ChapterScriptView
	_ = json.Unmarshal(rec.Body.Bytes(), &sv)
	if !sv.Sentences[1].Modified || !strings.Contains(sv.Sentences[1].ScriptText, "[read](/ɹˈiːd/)") {
		t.Fatalf("expected modified sentence, got %+v", sv.Sentences[1])
	}

	// Skip then restore
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/books/demo-book/chapters/01-ch1.md/script", strings.NewReader(`{"seg_id":"p001-s0003","skip":true}`)))
	if rec.Code != 200 {
		t.Fatalf("skip failed: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sv)
	if !sv.Sentences[2].Skipped {
		t.Fatalf("expected p001-s0003 skipped")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PATCH", "/api/books/demo-book/chapters/01-ch1.md/script", strings.NewReader(`{"seg_id":"p001-s0003","restore":true}`)))
	_ = json.Unmarshal(rec.Body.Bytes(), &sv)
	if sv.Sentences[2].Skipped {
		t.Fatalf("expected p001-s0003 restored")
	}

	// 3. Write & read back book lexicon with dialect-keyed IPA
	lexPayload := `{"lang":"b","entries":[{"word":"Nicklaus","ipa":{"b":"ˈnɪkləs","a":"ˈnɪkləs"},"respell":"NICK-lus","example":"Jack Nicklaus."}]}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/books/demo-book/lexicon", strings.NewReader(lexPayload)))
	if rec.Code != 200 {
		t.Fatalf("PUT lexicon: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/lexicon", nil))
	var lexDoc library.LexiconDoc
	_ = json.Unmarshal(rec.Body.Bytes(), &lexDoc)
	if len(lexDoc.Entries) != 1 || lexDoc.Entries[0].IPA["b"] != "ˈnɪkləs" {
		t.Fatalf("unexpected lexicon roundtrip: %+v", lexDoc)
	}

	// 4. HTTP Range request on chapter audio
	req := httptest.NewRequest("GET", "/api/books/demo-book/audio/01-ch1.m4a", nil)
	req.Header.Set("Range", "bytes=0-4")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "01234" {
		t.Fatalf("Range streaming failed: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 5. Export Readaloud EPUB to configured export directory
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/export-dir", strings.NewReader(`{"format":"readaloud"}`)))
	if rec.Code != 200 {
		t.Fatalf("export-dir failed: %d %s", rec.Code, rec.Body.String())
	}
	exported := filepath.Join(exportDir, "Author", "Demo (2024)", "Demo.epub")
	rawExported, err := os.ReadFile(exported)
	if err != nil || string(rawExported) != "PKreadaloud" {
		t.Fatalf("expected exported file at %s with matching bytes: err=%v got=%q", exported, err, string(rawExported))
	}

	// 6. Render job executes via queue and finishes
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/render", strings.NewReader(`{"only":[1]}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST render: %d %s", rec.Code, rec.Body.String())
	}
	var job db.JobRow
	_ = json.Unmarshal(rec.Body.Bytes(), &job)
	waitForJobStatus(t, srv.DB, job.ID, "done")

	// 7. Segmented EPUB3 builder merges original.epub + pre-segmented xhtml/
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/segmented.epub", nil))
	if rec.Code != 200 {
		t.Fatalf("GET segmented.epub: %d %s", rec.Code, rec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil || len(zr.File) < 2 || zr.File[0].Name != "mimetype" {
		t.Fatalf("invalid segmented.epub zip: %v", err)
	}
	foundSeg := false
	for _, f := range zr.File {
		if f.Name == "OEBPS/ch1.xhtml" {
			rc, _ := f.Open()
			var b bytes.Buffer
			_, _ = b.ReadFrom(rc)
			rc.Close()
			if strings.Contains(b.String(), `id="p001-s0001"`) {
				foundSeg = true
			}
		}
	}
	if !foundSeg {
		t.Fatalf("segmented.epub did not include pre-segmented xhtml span ID")
	}

	// 10. Annotations CRUD + Markdown export + Hotfix auto-resolving pronunciation flag
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/annotations",
		strings.NewReader(`{"kind":"highlight","chapter_file":"01-ch1.md","sentence_id":"p001-s0002","quote_text":"When you read a putt","note":"Key takeaway"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST highlight: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/annotations",
		strings.NewReader(`{"kind":"pronunciation_flag","chapter_file":"01-ch1.md","sentence_id":"p001-s0003","quote_text":"Jack Nicklaus agreed."}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST flag: %d %s", rec.Code, rec.Body.String())
	}

	// Markdown export includes highlight and note
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/annotations.md", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Key takeaway") {
		t.Fatalf("GET annotations.md failed: %d %s", rec.Code, rec.Body.String())
	}

	// Hotfix on p001-s0003 updates lexicon, resolves flag, and queues priority render
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/hotfix",
		strings.NewReader(`{"mode":"lexicon","chapter_file":"01-ch1.md","chapter_index":1,"seg_id":"p001-s0003","lexicon_entry":{"word":"Nicklaus","ipa":{"b":"ˈnɪkləs"}}}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST hotfix failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/annotations", nil))
	var annRes struct {
		Annotations []db.AnnotationRow `json:"annotations"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &annRes)
	for _, a := range annRes.Annotations {
		if a.Kind == "pronunciation_flag" && !a.Resolved {
			t.Fatalf("expected pronunciation_flag on p001-s0003 to be auto-resolved by hotfix")
		}
	}
}

func TestVoicePreviewValidationMetadataAndPruning(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()
	fw := srv.Worker.(*fakeWorker)

	// 1. /api/meta returns enriched voice metadata (name + gender)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/meta", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/meta: %d %s", rec.Code, rec.Body.String())
	}
	var metaRes struct {
		Voices []model.VoiceOption `json:"voices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metaRes); err != nil {
		t.Fatal(err)
	}
	if len(metaRes.Voices) == 0 {
		t.Fatalf("expected non-empty voices catalog in /api/meta")
	}
	for _, v := range metaRes.Voices {
		if v.ID == "" || v.Name == "" || v.Gender == "" {
			t.Fatalf("voice option missing required fields in /api/meta: %+v", v)
		}
	}

	// 2. Book detail includes clean sample_text and sample_source extracted from script
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/books/demo-book: %d", rec.Code)
	}
	var detail library.BookDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.SampleSource != "Chapter 1" || !strings.Contains(detail.SampleText, "When you read a putt") {
		t.Fatalf("unexpected book sample: source=%q text=%q", detail.SampleSource, detail.SampleText)
	}

	// 3. Voice preview override passes voice/lang/speed/raw cleanly to worker
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/say",
		strings.NewReader(`{"text":"Sample voice audition.","voice":"am_michael","lang":"a","speed":1.15,"raw":true}`)))
	if rec.Code != 200 {
		t.Fatalf("POST /say voice override failed: %d %s", rec.Code, rec.Body.String())
	}
	fw.mu.Lock()
	gotSay := fw.lastSay
	fw.mu.Unlock()
	if gotSay.Voice != "am_michael" || gotSay.Lang != "a" || gotSay.Speed != 1.15 || !gotSay.Raw {
		t.Fatalf("worker did not receive voice overrides: %+v", gotSay)
	}

	// 3b. Weighted blend voice spec passes cleanly to worker
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/say",
		strings.NewReader(`{"text":"Sample blend audition.","voice":"bm_george=60,am_onyx=40","lang":"b","speed":1.0,"raw":true}`)))
	if rec.Code != 200 {
		t.Fatalf("POST /say weighted blend failed: %d %s", rec.Code, rec.Body.String())
	}
	fw.mu.Lock()
	gotBlend := fw.lastSay
	fw.mu.Unlock()
	if gotBlend.Voice != "bm_george=60,am_onyx=40" || gotBlend.Lang != "b" {
		t.Fatalf("worker did not receive weighted blend voice: %+v", gotBlend)
	}

	// 4. Defensive validation rejects invalid voice/lang/speed/text length
	for _, tc := range []struct {
		name string
		body string
	}{
		{"traversal voice", `{"text":"Hello","voice":"../../etc/passwd"}`},
		{"zero weight blend", `{"text":"Hello","voice":"bm_george=0,am_onyx=100"}`},
		{"trailing comma blend", `{"text":"Hello","voice":"bm_george,"}`},
		{"invalid lang", `{"text":"Hello","lang":"english"}`},
		{"too slow speed", `{"text":"Hello","speed":0.2}`},
		{"too fast speed", `{"text":"Hello","speed":3.0}`},
		{"oversized text", `{"text":"` + strings.Repeat("a", 1001) + `"}`},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/say", strings.NewReader(tc.body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %q: expected 400, got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 5. Preview directory pruning keeps at most 40 WAVs and preserves the newly generated WAV
	var lastURL string
	for i := 0; i < 45; i++ {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/say",
			strings.NewReader(`{"text":"Audition clip","voice":"bm_george","lang":"b","speed":1.0}`)))
		if rec.Code != 200 {
			t.Fatalf("say #%d failed: %d", i, rec.Code)
		}
		var out struct {
			AudioURL string `json:"audio_url"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		lastURL = out.AudioURL
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", lastURL, nil))
	if rec.Code != 200 || !bytes.HasPrefix(rec.Body.Bytes(), []byte("RIFF")) {
		t.Fatalf("expected newest preview WAV %s to survive pruning, got %d", lastURL, rec.Code)
	}
	dir, _ := srv.Lib.BookDir("demo-book")
	entries, err := os.ReadDir(filepath.Join(dir, "out", "previews"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 40 {
		t.Fatalf("expected previews directory pruned to <= 40 files, got %d", len(entries))
	}
}

func TestOfflineProgressConflictAndConditionalAudio(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// 1. Seed current server progress via normal PUT (timestamp = now)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/books/demo-book/progress",
		strings.NewReader(`{"chapter_file":"01-ch1.md","sentence_id":"p001-s0003","position_ms":4200}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT progress: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Replaying an older offline update with only_if_newer=true must NOT overwrite newer server state
	olderTS := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339Nano)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/books/demo-book/progress",
		strings.NewReader(`{"chapter_file":"01-ch1.md","sentence_id":"p001-s0001","position_ms":500,"updated_at":"`+olderTS+`","only_if_newer":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT stale offline progress: %d %s", rec.Code, rec.Body.String())
	}
	var staleRes struct {
		OK       bool            `json:"ok"`
		Skipped  bool            `json:"skipped"`
		Progress *db.ProgressRow `json:"progress"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &staleRes)
	if !staleRes.OK || !staleRes.Skipped || staleRes.Progress == nil || staleRes.Progress.PositionMS != 4200 {
		t.Fatalf("expected stale offline update to be skipped and preserve 4200ms, got %+v", staleRes)
	}

	// 3. Replaying a newer offline update with only_if_newer=true MUST update server progress
	newerTS := time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339Nano)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/books/demo-book/progress",
		strings.NewReader(`{"chapter_file":"01-ch1.md","sentence_id":"p001-s0003","position_ms":4800,"updated_at":"`+newerTS+`","only_if_newer":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT newer offline progress: %d %s", rec.Code, rec.Body.String())
	}
	var newerRes struct {
		OK       bool            `json:"ok"`
		Skipped  bool            `json:"skipped"`
		Progress *db.ProgressRow `json:"progress"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &newerRes)
	if !newerRes.OK || newerRes.Skipped || newerRes.Progress == nil || newerRes.Progress.PositionMS != 4800 {
		t.Fatalf("expected newer offline update to apply 4800ms, got %+v", newerRes)
	}

	// 4. Conditional GET with If-Modified-Since returns 304 Not Modified for unchanged audio chapter
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/audio/01-ch1.m4a", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET audio: %d", rec.Code)
	}
	lastMod := rec.Header().Get("Last-Modified")
	if lastMod == "" {
		t.Fatalf("expected Last-Modified header on chapter audio")
	}
	req304 := httptest.NewRequest("GET", "/api/books/demo-book/audio/01-ch1.m4a", nil)
	req304.Header.Set("If-Modified-Since", lastMod)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req304)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on unchanged audio, got %d", rec.Code)
	}

	// 5. PWA static asset headers preserved (and unbuilt dist fails clearly with 503)
	srv.DistFS = fstest.MapFS{
		"index.html":           &fstest.MapFile{Data: []byte(`<!doctype html><script type="module" src="/assets/app.js"></script>`)},
		"assets/app.js":        &fstest.MapFile{Data: []byte(`console.log("ok");`)},
		"sw.js":                &fstest.MapFile{Data: []byte(`self.addEventListener('fetch', () => {});`)},
		"manifest.webmanifest": &fstest.MapFile{Data: []byte(`{"name":"Varrovox"}`)},
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/sw.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("unexpected /sw.js headers: code=%d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "application/manifest+json") {
		t.Fatalf("unexpected /manifest.webmanifest headers: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	srv.DistFS = fstest.MapFS{".gitkeep": &fstest.MapFile{Data: nil}}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "make build") {
		t.Fatalf("expected 503 diagnostic when SPA assets are not built, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRecommendedLexiconsEndpoint(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// Seed an unenabled shared lexicon that matches demo-book's script when updated
	if err := os.WriteFile(filepath.Join(srv.Cfg.LexiconsDir, "greek.toml"), []byte(`lang = "b"
Darius = { ph = "dəɹˈIəs" }
Xerxes = { ph = "zˈɜːksiːz" }
Cleomenes = { ph = "kliːˈɒmɪniːz" }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srv.Cfg.BooksDir, "demo-book", "script", "01-ch1.md"), []byte(
		"# [p001-s0001] Chapter One.\n\n[p001-s0002] Darius, Xerxes, and Cleomenes marched.\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/recommended-lexicons", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET recommended-lexicons: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Recommendations []library.SharedLexiconRecommendation `json:"recommendations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Recommendations) != 1 || out.Recommendations[0].Name != "greek" || out.Recommendations[0].MatchCount != 3 {
		t.Fatalf("unexpected recommendations: %+v", out.Recommendations)
	}
}

func TestImportAcceptsConvertibleFormatsAndRejectsUnsupported(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	upload := func(filename string, content []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(content)
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/api/books/import", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, name := range []string{"book.azw3", "book.mobi", "book.fb2", "doc.docx", "essay.md", "notes.txt", "article.html", "memo.rtf", "brief.pdf"} {
		rec := upload(name, []byte("payload"))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("POST /api/books/import %s: expected 202, got %d (%s)", name, rec.Code, rec.Body.String())
		}
	}

	for _, bad := range []string{"comic.cbz", "archive.zip", "app.exe"} {
		rec := upload(bad, []byte("bad"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /api/books/import %s: expected 400, got %d (%s)", bad, rec.Code, rec.Body.String())
		}
	}
}

func TestOPDSLazyConvertsExternalAZW3ViaJobQueue(t *testing.T) {
	srv, tmp, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// Seed an enabled external root with an unconverted .azw3 source
	extRoot := filepath.Join(tmp, "ext-ebooks")
	if err := os.MkdirAll(extRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	azwPath := filepath.Join(extRoot, "KindleNovel.azw3")
	if err := os.WriteFile(azwPath, []byte("mock-azw3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.UpsertLibraryRoot(db.LibraryRootRow{
		ID:      "root-ext",
		Name:    "External",
		Path:    extRoot,
		Kind:    "ebooks",
		Enabled: true,
		Status:  "ok",
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.UpsertBook(db.BookRow{
		Slug:          "kindle-novel",
		Title:         "Kindle Novel",
		Author:        "Author",
		Origin:        "external",
		AudioSource:   "tts",
		HasEPUB:       true,
		EpubExtracted: false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.UpsertBookSource(db.BookSourceRow{
		ID:         "src-azw",
		BookSlug:   "kindle-novel",
		RootID:     "root-ext",
		MediaKind:  "epub",
		SourcePath: azwPath,
	}); err != nil {
		t.Fatal(err)
	}

	// Wire fakeWorker to materialize a converted original.epub inside books/kindle-novel/
	fw := srv.Worker.(*fakeWorker)
	fw.mu.Lock()
	fw.onExtract = func(srcPath, slug string) (*worker.ExtractResult, error) {
		if !strings.HasSuffix(srcPath, "KindleNovel.azw3") {
			t.Errorf("expected KindleNovel.azw3 passed to worker, got %q", srcPath)
		}
		dir := filepath.Join(srv.Cfg.BooksDir, slug)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "original.epub"), []byte("PK\x03\x04converted-epub"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "book.toml"), []byte("title = \"Kindle Novel\"\nsource_format = \"azw3\"\n"), 0o644)
		return &worker.ExtractResult{Slug: slug, BookDir: dir, SourceFormat: "azw3"}, nil
	}
	fw.mu.Unlock()

	tok, err := srv.DB.EnsureUserSyncToken("default")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/opds/"+tok+"/books/kindle-novel/download", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("OPDS download lazy convert: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "application/epub+zip" {
		t.Fatalf("unexpected content-type: %q", rec.Header().Get("Content-Type"))
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte("PK\x03\x04converted-epub")) {
		t.Fatalf("expected converted EPUB body, got %q", rec.Body.String())
	}
}

func TestRemoveAndClearJobsAPI(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	for _, j := range []db.JobRow{
		{ID: "j-done", BookSlug: "book-a", Kind: "scan", Status: "done", ProgressPct: 100},
		{ID: "j-fail-1", BookSlug: "book-a", Kind: "align", Status: "failed", Error: "missing epub"},
		{ID: "j-fail-2", BookSlug: "book-b", Kind: "render", Status: "failed", Error: "oops"},
		{ID: "j-cancel", BookSlug: "book-b", Kind: "package", Status: "cancelled"},
		{ID: "j-active", BookSlug: "book-c", Kind: "render", Status: "running", ProgressPct: 40},
	} {
		if err := srv.DB.CreateJob(j); err != nil {
			t.Fatalf("seed %s: %v", j.ID, err)
		}
	}

	// Removing an active job returns 409 Conflict.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/jobs/j-active/remove", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 removing active job, got %d %s", rec.Code, rec.Body.String())
	}

	// Removing an unknown job returns 404 Not Found.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/jobs/does-not-exist/remove", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 removing missing job, got %d %s", rec.Code, rec.Body.String())
	}

	// Removing a single failed job succeeds.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/jobs/j-fail-1/remove", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 removing failed job, got %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := srv.DB.GetJob("j-fail-1"); got != nil {
		t.Fatal("j-fail-1 should be deleted")
	}

	// Clearing invalid status returns 400 Bad Request.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/jobs?status=running", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for status=running, got %d %s", rec.Code, rec.Body.String())
	}

	// Clearing status=failed removes remaining failed job only.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/jobs?status=failed", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing failed jobs, got %d %s", rec.Code, rec.Body.String())
	}
	var clearResp struct {
		OK      bool  `json:"ok"`
		Removed int64 `json:"removed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clearResp); err != nil || !clearResp.OK || clearResp.Removed != 1 {
		t.Fatalf("unexpected clear failed response: %s (err=%v)", rec.Body.String(), err)
	}
	if got, _ := srv.DB.GetJob("j-fail-2"); got != nil {
		t.Fatal("j-fail-2 should be deleted")
	}
	if got, _ := srv.DB.GetJob("j-done"); got == nil {
		t.Fatal("j-done should remain after clearing failed")
	}

	// Clearing all finished removes done + cancelled while keeping running.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/jobs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing all finished jobs, got %d %s", rec.Code, rec.Body.String())
	}
	clearResp = struct {
		OK      bool  `json:"ok"`
		Removed int64 `json:"removed"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &clearResp); err != nil || !clearResp.OK || clearResp.Removed != 2 {
		t.Fatalf("unexpected clear all response: %s (err=%v)", rec.Body.String(), err)
	}
	if got, _ := srv.DB.GetJob("j-active"); got == nil {
		t.Fatal("running job must remain after clearing all finished")
	}
	list, err := srv.DB.ListJobs(50)
	if err != nil || len(list) != 1 || list[0].ID != "j-active" {
		t.Fatalf("expected only j-active left, got %+v err=%v", list, err)
	}
}

func TestOriginalEPUBDownloadFilenamesAndLazyConvert(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	seedEPUB := func(slug, title, author string, body []byte) {
		t.Helper()
		dir := filepath.Join(srv.Cfg.BooksDir, slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "original.epub"), body, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := srv.DB.UpsertBook(db.BookRow{
			Slug:    slug,
			Title:   title,
			Author:  author,
			HasEPUB: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	assertDownload := func(slug, wantFilename string, wantASCIIFallback bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books/"+slug+"/exports/original", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d (%s)", slug, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/epub+zip" {
			t.Fatalf("%s: expected application/epub+zip, got %q", slug, ct)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
			t.Fatalf("%s: expected sandbox CSP, got %q", slug, csp)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("%s: expected no-store Cache-Control, got %q", slug, cc)
		}
		cd := rec.Header().Get("Content-Disposition")
		if wantASCIIFallback && !strings.Contains(cd, "filename="+slug+".epub") && !strings.Contains(cd, `filename="`+slug+`.epub"`) {
			t.Fatalf("%s: expected ASCII fallback filename in Content-Disposition %q", slug, cd)
		}
		disp, params, err := mime.ParseMediaType(cd)
		if err != nil {
			t.Fatalf("%s: parse Content-Disposition %q: %v", slug, cd, err)
		}
		if disp != "attachment" || params["filename"] != wantFilename {
			t.Fatalf("%s: got disposition=%q filename=%q, want attachment %q (raw=%q)", slug, disp, params["filename"], wantFilename, cd)
		}
	}

	// 1. Standard ASCII Title + Author (with colon normalized and never "original.epub")
	seedEPUB("dune-messiah", "Dune: Messiah", "Frank Herbert", []byte("PK\x03\x04dune"))
	assertDownload("dune-messiah", "Dune - Messiah - Frank Herbert.epub", false)

	// 2. Non-ASCII Unicode title emits both ASCII fallback and RFC 5987 UTF-8 filename*
	seedEPUB("les-miserables", "Les Misérables", "Victor Hugo", []byte("PK\x03\x04hugo"))
	assertDownload("les-miserables", "Les Misérables - Victor Hugo.epub", true)

	// 3. Unknown author, duplicate .epub suffix, unsafe characters, Windows reserved name, and long title
	seedEPUB("hobbit", "The Hobbit.epub", "Unknown", []byte("PK\x03\x04hobbit"))
	assertDownload("hobbit", "The Hobbit.epub", false)

	seedEPUB("unsafe-chars", "  ../Who: Goes? \"There\"*\r\n", "A/B", []byte("PK\x03\x04unsafe"))
	assertDownload("unsafe-chars", "Who - Goes There - A-B.epub", false)

	seedEPUB("reserved-book", "CON", "", []byte("PK\x03\x04con"))
	assertDownload("reserved-book", "reserved-book.epub", false)

	longTitle := strings.Repeat("Chronicle ", 30)
	seedEPUB("very-long", longTitle, "Jane Doe", []byte("PK\x03\x04long"))
	recLong := httptest.NewRecorder()
	h.ServeHTTP(recLong, httptest.NewRequest(http.MethodGet, "/api/books/very-long/exports/original", nil))
	if recLong.Code != http.StatusOK {
		t.Fatalf("very-long: expected 200, got %d", recLong.Code)
	}
	_, longParams, err := mime.ParseMediaType(recLong.Header().Get("Content-Disposition"))
	if err != nil {
		t.Fatalf("very-long: parse Content-Disposition: %v", err)
	}
	if !strings.HasSuffix(longParams["filename"], " - Jane Doe.epub") || len(longParams["filename"]) > 190 {
		t.Fatalf("very-long: expected bounded filename preserving author, got %q (len=%d)", longParams["filename"], len(longParams["filename"]))
	}

	// 4. External unconverted .azw3 lazily converts to clean-named .epub on /exports/original
	extRoot := filepath.Join(t.TempDir(), "ebooks")
	if err := os.MkdirAll(extRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	azwPath := filepath.Join(extRoot, "KindleExport.azw3")
	if err := os.WriteFile(azwPath, []byte("TPZ3-fake-azw3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.UpsertLibraryRoot(db.LibraryRootRow{
		ID:      "root-kindle-export",
		Name:    "Ebooks",
		Path:    extRoot,
		Kind:    "ebooks",
		Enabled: true,
		Status:  "ok",
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.UpsertBook(db.BookRow{
		Slug:          "kindle-export",
		Title:         "Kindle Export",
		Author:        "Jane Doe",
		Origin:        "external",
		AudioSource:   "tts",
		HasEPUB:       true,
		EpubExtracted: false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.DB.UpsertBookSource(db.BookSourceRow{
		ID:         "src-kindle-export",
		BookSlug:   "kindle-export",
		RootID:     "root-kindle-export",
		MediaKind:  "epub",
		SourcePath: azwPath,
	}); err != nil {
		t.Fatal(err)
	}
	fw := srv.Worker.(*fakeWorker)
	fw.mu.Lock()
	fw.onExtract = func(srcPath, slug string) (*worker.ExtractResult, error) {
		dir := filepath.Join(srv.Cfg.BooksDir, slug)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "original.epub"), []byte("PK\x03\x04converted-azw3"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "book.toml"), []byte("title = \"Kindle Export\"\nauthor = \"Jane Doe\"\nsource_format = \"azw3\"\n"), 0o644)
		return &worker.ExtractResult{Slug: slug, BookDir: dir, SourceFormat: "azw3"}, nil
	}
	fw.mu.Unlock()

	recAZW := httptest.NewRecorder()
	h.ServeHTTP(recAZW, httptest.NewRequest(http.MethodGet, "/api/books/kindle-export/exports/original", nil))
	if recAZW.Code != http.StatusOK {
		t.Fatalf("kindle-export lazy convert: expected 200, got %d (%s)", recAZW.Code, recAZW.Body.String())
	}
	if !bytes.Equal(recAZW.Body.Bytes(), []byte("PK\x03\x04converted-azw3")) {
		t.Fatalf("kindle-export: expected converted EPUB bytes, got %q", recAZW.Body.String())
	}
	_, azwParams, err := mime.ParseMediaType(recAZW.Header().Get("Content-Disposition"))
	if err != nil || azwParams["filename"] != "Kindle Export - Jane Doe.epub" {
		t.Fatalf("kindle-export: unexpected Content-Disposition %q (err=%v)", recAZW.Header().Get("Content-Disposition"), err)
	}

	// 5. Legacy/audio-only book returns 404
	if err := srv.DB.UpsertBook(db.BookRow{
		Slug:     "legacy-audio",
		Title:    "Legacy Audio",
		IsLegacy: true,
		HasEPUB:  false,
	}); err != nil {
		t.Fatal(err)
	}
	recLegacy := httptest.NewRecorder()
	h.ServeHTTP(recLegacy, httptest.NewRequest(http.MethodGet, "/api/books/legacy-audio/exports/original", nil))
	if recLegacy.Code != http.StatusNotFound {
		t.Fatalf("legacy-audio: expected 404, got %d", recLegacy.Code)
	}
}
