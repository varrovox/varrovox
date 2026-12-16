package api_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func TestSecurityHeadersBodyCapAndImportSlug(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// EPUB script is only blocked by CSP: script-src must allow 'self' and nothing else.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	var scriptSrc string
	for _, d := range strings.Split(csp, ";") {
		if d = strings.TrimSpace(d); strings.HasPrefix(d, "script-src ") {
			scriptSrc = d
		}
	}
	if scriptSrc != "script-src 'self'" {
		t.Fatalf("script-src must be exactly 'self', got %q (full CSP: %q)", scriptSrc, csp)
	}
	if !strings.Contains(csp, "form-action 'none'") || !strings.Contains(csp, "base-uri 'none'") {
		t.Fatalf("CSP must block EPUB forms and base-uri hijacking, got %q", csp)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected Referrer-Policy: no-referrer, got %q", rec.Header().Get("Referrer-Policy"))
	}

	// JSON bodies are capped, so a reader cannot post an arbitrarily large annotation.
	huge := `{"kind":"note","note":"` + strings.Repeat("a", 9<<20) + `"}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/annotations", strings.NewReader(huge)))
	if rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("expected 4xx for oversized JSON body, got %d", rec.Code)
	}

	// Import slug is validated before it reaches the worker (which builds a path from it).
	for _, slug := range []string{"../../escape", "a/b", ".."} {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("slug", slug)
		fw, _ := mw.CreateFormFile("file", "book.epub")
		_, _ = fw.Write([]byte("not really an epub"))
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/api/books/import", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("slug %q: expected 400, got %d: %s", slug, rec.Code, rec.Body.String())
		}
	}
}

func TestCrossOriginProtectionBlocksCSRF(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	req := httptest.NewRequest("POST", "/api/books/demo-book/annotations", strings.NewReader(`{"kind":"bookmark","chapter_file":"01-ch1.md","sentence_id":"p001-s0002"}`))
	req.Host = "varrovox.com"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site POST, got %d: %s", rec.Code, rec.Body.String())
	}

	// Same-origin POST succeeds.
	okReq := httptest.NewRequest("POST", "/api/books/demo-book/annotations", strings.NewReader(`{"kind":"bookmark","chapter_file":"01-ch1.md","sentence_id":"p001-s0002"}`))
	okReq.Host = "varrovox.com"
	okReq.Header.Set("Sec-Fetch-Site", "same-origin")
	okReq.Header.Set("Origin", "https://varrovox.com")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for same-origin POST, got %d: %s", okRec.Code, okRec.Body.String())
	}
}

func TestCreateAnnotationReturnsTimestampsAndColor(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/annotations",
		strings.NewReader(`{"kind":"highlight","chapter_file":"01-ch1.md","sentence_id":"p001-s0002","quote_text":"Stay calm."}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var row db.AnnotationRow
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if row.CreatedAt == "" || row.UpdatedAt == "" {
		t.Fatalf("expected non-empty created_at and updated_at, got %+v", row)
	}
	if row.Color != "amber" {
		t.Fatalf("expected default color=amber, got %q", row.Color)
	}
}

func TestSayForwardsUnsavedOverride(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	payload := `{
		"text": "Adeimantus spoke.",
		"override": {
			"word": "Adeimantus",
			"ipa": {"b": "ˌadɪmˈantəs"},
			"case": true
		}
	}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/books/demo-book/say", strings.NewReader(payload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /say, got %d: %s", rec.Code, rec.Body.String())
	}

	fw, ok := srv.Worker.(*fakeWorker)
	if !ok {
		t.Fatal("expected *fakeWorker")
	}
	fw.mu.Lock()
	got := fw.lastSay
	fw.mu.Unlock()
	if got.Override == nil {
		t.Fatal("expected override to be forwarded to worker.Say")
	}
	if got.Override.Word != "Adeimantus" || got.Override.IPA["b"] != "ˌadɪmˈantəs" || !got.Override.Case {
		t.Fatalf("unexpected override forwarded: %+v", got.Override)
	}
}

func TestDeleteBookAndMP3ZipExport(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// Seed exported MP3 chapter files for demo-book.
	dir, err := srv.Lib.BookDir("demo-book")
	if err != nil {
		t.Fatal(err)
	}
	mp3Dir := filepath.Join(dir, "out", "mp3", "Author", "Demo (2024)")
	if err := os.MkdirAll(mp3Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(mp3Dir, "01-Chapter-1.mp3"), []byte("ID3fake-mp3-ch1"), 0o644)
	_ = os.WriteFile(filepath.Join(mp3Dir, "02-Chapter-2.mp3"), []byte("ID3fake-mp3-ch2"), 0o644)

	// 1. Download MP3 export returns a valid zip containing both MP3 files.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/exports/mp3", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /exports/mp3: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/zip") {
		t.Fatalf("expected application/zip Content-Type, got %q", ct)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("invalid zip returned: %v", err)
	}
	if len(zr.File) != 2 || zr.File[0].Name != "01-Chapter-1.mp3" || zr.File[1].Name != "02-Chapter-2.mp3" {
		t.Fatalf("unexpected zip entries: %+v", zr.File)
	}

	// 2. Delete book removes both the directory on disk and the DB row.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/books/demo-book", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/books/demo-book: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected book dir %s to be deleted, stat err=%v", dir, err)
	}
	if row, _ := srv.DB.GetBook("demo-book"); row != nil {
		t.Fatalf("expected DB row to be deleted, got %+v", row)
	}
}

func TestLazyEPUBEndpointsSecurityAndGzip(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	// Replace demo-book's original.epub with a realistic container + OPF + NCX + chapter + JPEG.
	dir, err := srv.Lib.BookDir("demo-book")
	if err != nil {
		t.Fatal(err)
	}
	var epubBuf bytes.Buffer
	zw := zip.NewWriter(&epubBuf)
	add := func(name string, method uint16, data []byte) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("mimetype", zip.Store, []byte("application/epub+zip"))
	add("META-INF/container.xml", zip.Deflate, []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`))
	add("OPS/book.opf", zip.Deflate, []byte(`<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="pic" href="images/photo.jpg" media-type="image/jpeg"/>
  </manifest>
  <spine toc="ncx"><itemref idref="ch1"/></spine>
</package>`))
	add("OPS/toc.ncx", zip.Deflate, []byte(`<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap/></ncx>`))
	add("OPS/ch1.xhtml", zip.Deflate, []byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Original</p></body></html>`))
	fakeJPG := bytes.Repeat([]byte{0xff, 0xd8, 0xff, 0xe0, 0x12, 0x34, 0x56, 0x78}, 256)
	add("OPS/images/photo.jpg", zip.Store, fakeJPG)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "original.epub"), epubBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "xhtml", "OPS"), 0o755); err != nil {
		t.Fatal(err)
	}
	largeXHTML := `<html xmlns="http://www.w3.org/1999/xhtml"><body><p><span id="p001-s0001">` +
		strings.Repeat("Segmented sentence text for compression test. ", 60) + `</span></p></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "xhtml", "OPS", "ch1.xhtml"), []byte(largeXHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "out", "segmented.epub"))

	// 1. Manifest returns sizes + inlined bootstrap XMLs (container, OPF, NCX) without inlining chapters/images.
	req := httptest.NewRequest("GET", "/api/books/demo-book/epub/manifest", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET epub/manifest: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var manifestRaw []byte
	if rec.Header().Get("Content-Encoding") == "gzip" {
		gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("gunzip manifest: %v", err)
		}
		manifestRaw, err = io.ReadAll(gr)
		gr.Close()
		if err != nil {
			t.Fatalf("read gunzipped manifest: %v", err)
		}
	} else {
		manifestRaw = rec.Body.Bytes()
	}
	var manifest struct {
		Version string            `json:"version"`
		Sizes   map[string]uint64 `json:"sizes"`
		Inline  map[string]string `json:"inline"`
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Version == "" {
		t.Fatal("expected non-empty manifest version")
	}
	for _, want := range []string{"META-INF/container.xml", "OPS/book.opf", "OPS/toc.ncx"} {
		if manifest.Inline[want] == "" {
			t.Fatalf("expected %q to be inlined in manifest", want)
		}
	}
	if _, ok := manifest.Inline["OPS/ch1.xhtml"]; ok {
		t.Fatal("chapter XHTML should be fetched lazily, not inlined in manifest")
	}
	if _, ok := manifest.Inline["OPS/images/photo.jpg"]; ok {
		t.Fatal("images should not be inlined in manifest")
	}
	if manifest.Sizes["OPS/ch1.xhtml"] != uint64(len(largeXHTML)) {
		t.Fatalf("unexpected chapter size in manifest: got %d want %d", manifest.Sizes["OPS/ch1.xhtml"], len(largeXHTML))
	}

	// 2. Fetching segmented XHTML sets sandbox CSP, octet-stream, immutable cache (matching v), and gzip.
	fileURL := "/api/books/demo-book/epub/file?path=" + url.QueryEscape("OPS/ch1.xhtml") + "&v=" + url.QueryEscape(manifest.Version)
	req = httptest.NewRequest("GET", fileURL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET epub/file ch1.xhtml: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("expected application/octet-stream, got %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("expected sandbox CSP on raw epub entry, got %q", csp)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control when v matches, got %q", cc)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip encoding for large XHTML entry, got %q", rec.Header().Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gunzip epub/file: %v", err)
	}
	unzipped, err := io.ReadAll(gr)
	gr.Close()
	if err != nil || !strings.Contains(string(unzipped), `id="p001-s0001"`) {
		t.Fatalf("expected segmented XHTML content, err=%v body=%q", err, string(unzipped))
	}

	// 3. Stale/missing version falls back to private, no-cache; JPEG images are NOT gzipped.
	jpgURL := "/api/books/demo-book/epub/file?path=" + url.QueryEscape("OPS/images/photo.jpg")
	req = httptest.NewRequest("GET", jpgURL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET epub/file photo.jpg: expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("JPEG should not be gzipped, got %q", rec.Header().Get("Content-Encoding"))
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("expected private, no-cache without matching v, got %q", cc)
	}
	if !bytes.Equal(rec.Body.Bytes(), fakeJPG) {
		t.Fatal("JPEG bytes mismatch")
	}

	// 4. Traversal and malformed entry paths are rejected with 400; absent entries return 404.
	for _, bad := range []string{"", "../book.toml", "OPS/../../etc/passwd", "/OPS/ch1.xhtml", `OPS\ch1.xhtml`} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/epub/file?path="+url.QueryEscape(bad), nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("path %q: expected 400, got %d", bad, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/epub/file?path=OPS/does-not-exist.xml", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing entry: expected 404, got %d", rec.Code)
	}

	// 5. Alignment endpoint gzips large JSON responses when requested.
	bigAlign := `{"version":1,"sample_rate":24000,"voice":"bm_lewis","lang":"b","speed":1.0,"chapters":[{"index":1,"title":"Ch 1","file":"01-ch1.md","stem":"01-ch1","audio":"audio/01-ch1.m4a","duration_ms":5000,"segments":[` +
		strings.TrimSuffix(strings.Repeat(`{"id":"p001-s0001","kind":"para","start_ms":0,"end_ms":1000},`, 40), ",") + `]}]}`
	if err := os.WriteFile(filepath.Join(dir, "out", "alignment.json"), []byte(bigAlign), 0o644); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("GET", "/api/books/demo-book/alignment", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected 200 gzipped alignment, got code=%d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	gr, err = gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gunzip alignment: %v", err)
	}
	alignOut, err := io.ReadAll(gr)
	gr.Close()
	if err != nil || string(alignOut) != bigAlign {
		t.Fatalf("gunzipped alignment mismatch: err=%v len=%d want=%d", err, len(alignOut), len(bigAlign))
	}
}

func TestCoverEndpointRejectsNonRasterAndSandboxesCSP(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	h := srv.Handler()

	dir, err := srv.Lib.BookDir("demo-book")
	if err != nil {
		t.Fatal(err)
	}

	// 1. A .js cover written into the book folder + DB must never be served.
	if err := os.WriteFile(filepath.Join(dir, "cover.js"), []byte("alert(1);"), 0o644); err != nil {
		t.Fatal(err)
	}
	row, _ := srv.DB.GetBook("demo-book")
	row.CoverPath = "cover.js"
	if err := srv.DB.UpsertBook(*row); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/cover", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for .js cover, got %d (ct=%q)", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 2. Non-image bytes disguised with a .jpg extension must also be rejected.
	if err := os.WriteFile(filepath.Join(dir, "cover.jpg"), []byte("<script>alert(1)</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	row.CoverPath = "cover.jpg"
	if err := srv.DB.UpsertBook(*row); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/cover", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for non-raster bytes in cover.jpg, got %d", rec.Code)
	}

	// 3. Valid PNG cover is served with explicit image/png MIME and sandbox CSP.
	validPNG := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0}, 64)...)
	if err := os.WriteFile(filepath.Join(dir, "cover.png"), validPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	row.CoverPath = "cover.png"
	if err := srv.DB.UpsertBook(*row); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/demo-book/cover", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid PNG cover, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("expected Content-Type image/png, got %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != "sandbox; default-src 'none'" {
		t.Fatalf("expected sandbox CSP on cover, got %q", csp)
	}
}

func TestLegacyDefaultSyncTokenBlockedInMultiUserMode(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// Mint sync token for legacy default user (single-user mode).
	tok, err := srv.DB.EnsureUserSyncToken(model.DefaultUserID)
	if err != nil || tok == "" {
		t.Fatalf("EnsureUserSyncToken: %v", err)
	}

	// Re-mount server with multi-user proxy auth enabled on the same DB.
	cfg := srv.Cfg
	cfg.AuthMode = "proxy"
	cfg.ProxyUserHeader = "Remote-User"
	cfg.AdminUsers = []string{"admin@example.com"}
	muSrv := api.New(cfg, srv.DB, srv.Lib, srv.Worker, nil, srv.Jobs, srv.Prep, srv.Hub)
	defer muSrv.Close()
	h := muSrv.Handler()

	for _, path := range []string{
		"/opds/" + tok,
		"/kosync/" + tok + "/users/auth",
		"/kobo/" + tok + "/v1/initialization",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s with legacy default sync token in multi-user mode: expected 401, got %d", path, rec.Code)
		}
	}
}

func TestReaderPriorityRenderDeduplicationAndCap(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)
	createTestBook(t, booksDir, "demo-book", "Demo Book", `tags = ["family"]
[[chapters]]
file = "02-ch2.md"
title = "Ch 2"
enabled = true
[[chapters]]
file = "03-ch3.md"
title = "Ch 3"
enabled = true
[[chapters]]
file = "04-ch4.md"
title = "Ch 4"
enabled = true
[[chapters]]
file = "05-ch5.md"
title = "Ch 5"
enabled = true`)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	defer hub.Close()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database, Worker: fw}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	// Stop workers from immediately draining queued jobs so active-job cap & dedup are deterministic.
	jm.BeginShutdown()
	defer jm.Close()

	cfg := config.Config{
		BooksDir:          booksDir,
		LexiconsDir:       lexDir,
		AuthMode:          "proxy",
		ProxyUserHeader:   "Remote-User",
		AdminUsers:        []string{"admin@example.com"},
		DefaultReaderTags: []string{"family"},
	}
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	defer srv.Close()
	h := srv.Handler()

	postRender := func(ch int) *httptest.ResponseRecorder {
		body := `{"only":[` + string(rune('0'+ch)) + `],"priority":true}`
		req := httptest.NewRequest("POST", "/api/books/demo-book/render", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Remote-User", "reader@example.com")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Duplicate priority render for chapter 1 returns the exact same job ID.
	r1 := postRender(1)
	r2 := postRender(1)
	if r1.Code != http.StatusAccepted || r2.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d and %d (%s)", r1.Code, r2.Code, r1.Body.String())
	}
	var j1, j2 db.JobRow
	_ = json.Unmarshal(r1.Body.Bytes(), &j1)
	_ = json.Unmarshal(r2.Body.Bytes(), &j2)
	if j1.ID == "" || j1.ID != j2.ID {
		t.Fatalf("expected deduplicated job ID, got %q vs %q", j1.ID, j2.ID)
	}
	if j1.ParamsJSON != "" || j2.ParamsJSON != "" || j1.ResultJSON != "" || j2.ResultJSON != "" {
		t.Fatalf("expected sanitized render job for non-admin, got j1=%+v j2=%+v", j1, j2)
	}

	// Enqueue chapters 2, 3, 4 (total 4 active); chapter 5 must be capped with 429.
	for _, ch := range []int{2, 3, 4} {
		if r := postRender(ch); r.Code != http.StatusAccepted {
			t.Fatalf("ch %d: expected 202, got %d: %s", ch, r.Code, r.Body.String())
		}
	}
	r5 := postRender(5)
	if r5.Code != http.StatusTooManyRequests {
		t.Fatalf("ch 5: expected 429 Too Many Requests, got %d: %s", r5.Code, r5.Body.String())
	}
	// Out-of-bounds chapter index must be rejected with 400.
	if rBad := postRender(9); rBad.Code != http.StatusBadRequest {
		t.Fatalf("ch 9: expected 400 Bad Request, got %d: %s", rBad.Code, rBad.Body.String())
	}
}

func TestDevOriginVaryAndBrowseNoProbeAndUploadPruning(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()

	// Valid DevOrigin emits Access-Control-Allow-Origin + Vary: Origin.
	srv.Cfg.DevOrigin = "http://localhost:5173"
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("expected ACAO header, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
		t.Fatalf("expected Vary: Origin when ACAO is set, got %q", rec.Header().Get("Vary"))
	}

	// Invalid DevOrigin (wildcard) is ignored rather than reflected.
	srv.Cfg.DevOrigin = "*"
	hBad := srv.Handler()
	rec = httptest.NewRecorder()
	hBad.ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("expected invalid DevOrigin ignored, got ACAO=%q", acao)
	}

	// GET /api/libraries/browse must not write probe files or alter directory mtime.
	srv.Cfg.DevOrigin = ""
	h = srv.Handler()
	browseDir := t.TempDir()
	srv.Cfg.MediaRoot = browseDir
	oldTime := os.FileMode(0o755)
	_ = os.Chmod(browseDir, oldTime)
	beforeInfo, err := os.Stat(browseDir)
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/libraries/browse?path="+url.QueryEscape(browseDir), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("browse failed: %d %s", rec.Code, rec.Body.String())
	}
	afterInfo, err := os.Stat(browseDir)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("GET /api/libraries/browse mutated directory mtime: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
	var browseResp struct {
		Writable bool `json:"writable"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &browseResp); err != nil || !browseResp.Writable {
		t.Fatalf("expected writable=true for temp dir, got %s", rec.Body.String())
	}

	// Abandoned upload session older than 24h is pruned on POST /api/uploads/init.
	staleDir := filepath.Join(srv.Cfg.CacheDir, "uploads", "sess-00000000-0000-0000-0000-000000000001")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleTime := beforeInfo.ModTime().Add(-48 * 60 * 60 * 1e9)
	_ = os.Chtimes(staleDir, staleTime, staleTime)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/uploads/init", nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload init failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale upload session %s to be pruned, stat err=%v", staleDir, err)
	}
}

func TestPreLaunchSecurityPass2(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)
	createTestBook(t, booksDir, "family-book", "Family Book", `tags = ["family"]`)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, CacheDir: filepath.Join(tmp, "cache"), DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	defer hub.Close()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database, Worker: fw}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	jm.BeginShutdown()
	defer jm.Close()

	cfg := config.Config{
		BooksDir:          booksDir,
		LexiconsDir:       lexDir,
		CacheDir:          filepath.Join(tmp, "cache"),
		AuthMode:          "proxy",
		ProxyUserHeader:   "Remote-User",
		AdminUsers:        []string{"admin@example.com"},
		DefaultReaderTags: []string{"family"},
	}
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	defer srv.Close()
	h := srv.Handler()

	doAs := func(user, method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Remote-User", user)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Missing static assets under /assets/* must return 404 (never 200 index.html).
	rec := doAs("admin@example.com", "GET", "/assets/nonexistent-hash.js", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing /assets/*.js expected 404, got %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 2. Non-admin /api/meta masks llm_provider while admin sees it.
	adminMeta := doAs("admin@example.com", "GET", "/api/meta", "")
	if !strings.Contains(adminMeta.Body.String(), `"llm_provider":"local"`) {
		t.Fatalf("expected admin meta to include llm_provider=local, got %s", adminMeta.Body.String())
	}
	readerMeta := doAs("reader@example.com", "GET", "/api/meta", "")
	if !strings.Contains(readerMeta.Body.String(), `"llm_provider":""`) {
		t.Fatalf("expected reader meta to mask llm_provider, got %s", readerMeta.Body.String())
	}

	// 3. Lean-mode LocalWorker with nonexistent Python binary disables local Auto-Prep.
	missingPyWorker := worker.NewLocalWorker("/nonexistent/varrovox-python-missing", tmp, booksDir, lexDir, filepath.Join(tmp, "cache"), 0)
	defer missingPyWorker.Close()
	leanPrep := &prep.Service{Lib: lib, DB: database, Worker: missingPyWorker}
	if leanPrep.Enabled() || leanPrep.Provider() != "" {
		t.Fatalf("expected lean prep disabled when python binary is missing, got provider=%q", leanPrep.Provider())
	}

	// 4. Non-admin jobs endpoint hides admin-only job kinds and sanitizes error text.
	_ = database.CreateJob(db.JobRow{
		ID: "job-admin-scan", BookSlug: "family-book", Kind: model.JobKindScan,
		Status: model.JobStatusFailed, Error: "/secret/host/path traceback",
	})
	_ = database.CreateJob(db.JobRow{
		ID: "job-reader-render", BookSlug: "family-book", Kind: model.JobKindRender,
		Status: model.JobStatusFailed, Error: "/secret/host/path traceback",
	})
	recJobs := doAs("reader@example.com", "GET", "/api/jobs", "")
	if recJobs.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs: %d", recJobs.Code)
	}
	if strings.Contains(recJobs.Body.String(), "job-admin-scan") {
		t.Fatalf("non-admin must not see scan job: %s", recJobs.Body.String())
	}
	if strings.Contains(recJobs.Body.String(), "/secret/host/path") {
		t.Fatalf("non-admin must not see raw job error: %s", recJobs.Body.String())
	}
	if recAdminJob := doAs("reader@example.com", "GET", "/api/jobs/job-admin-scan", ""); recAdminJob.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for non-admin GET on scan job, got %d", recAdminJob.Code)
	}

	// 5. Private collections owned by another user return 404 (not 403) on PATCH/DELETE/items.
	cRec := doAs("reader@example.com", "POST", "/api/collections", `{"name":"Reader Private"}`)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create collection: %d %s", cRec.Code, cRec.Body.String())
	}
	var createdCol db.CollectionRow
	_ = json.Unmarshal(cRec.Body.Bytes(), &createdCol)
	if pRec := doAs("other@example.com", "PATCH", "/api/collections/"+createdCol.Slug, `{"name":"Stolen"}`); pRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for other user PATCHing private collection, got %d", pRec.Code)
	}
	if dRec := doAs("other@example.com", "DELETE", "/api/collections/"+createdCol.Slug, ""); dRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for other user DELETEing private collection, got %d", dRec.Code)
	}

	// 6. OPDS, Kobo, and KoSync responses carry Cache-Control: private, no-store and ignore untrusted private-IP X-Forwarded-Host.
	tok, err := database.EnsureUserSyncToken("reader@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"/opds/" + tok,
		"/kobo/" + tok + "/v1/initialization",
		"/kosync/" + tok + "/users/auth",
	} {
		req := httptest.NewRequest("GET", target, nil)
		req.Host = "books.internal:8080"
		req.RemoteAddr = "192.168.1.99:55555" // private LAN IP NOT in VARROVOX_TRUSTED_PROXIES
		req.Header.Set("X-Forwarded-Host", "evil.attacker.test")
		req.Header.Set("X-Forwarded-Proto", "https")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d %s", target, rr.Code, rr.Body.String())
		}
		if cc := rr.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("%s: expected Cache-Control no-store, got %q", target, cc)
		}
		if strings.Contains(rr.Body.String(), "evil.attacker.test") {
			t.Fatalf("%s: untrusted private IP spoofed X-Forwarded-Host: %s", target, rr.Body.String())
		}
	}

	// 7. OPDS cover/download token-in-URL routes must also carry Cache-Control: private, no-store.
	for _, opdsPath := range []string{
		"/opds/" + tok + "/books/family-book/download",
		"/opds/" + tok + "/books/family-book/cover",
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", opdsPath, nil))
		if cc := rr.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("%s: expected Cache-Control no-store, got %q (code=%d)", opdsPath, cc, rr.Code)
		}
	}

	// 8. Admin bulk organize cannot mutate another user's private collection.
	bulkRec := doAs("admin@example.com", "POST", "/api/books/bulk",
		`{"slugs":["family-book"],"action":"add_collection","collection_slug":"`+createdCol.Slug+`"}`)
	if bulkRec.Code != http.StatusBadRequest && bulkRec.Code != http.StatusForbidden {
		t.Fatalf("expected admin bulk add_collection on another user's private collection to fail, got %d %s", bulkRec.Code, bulkRec.Body.String())
	}

	// 9. Private collection slugs include an opaque suffix so identical names across users never reveal existence.
	cRec2 := doAs("other@example.com", "POST", "/api/collections", `{"name":"Reader Private"}`)
	if cRec2.Code != http.StatusCreated {
		t.Fatalf("other user create same-named private collection: %d %s", cRec2.Code, cRec2.Body.String())
	}
	var createdCol2 db.CollectionRow
	_ = json.Unmarshal(cRec2.Body.Bytes(), &createdCol2)
	if createdCol2.Slug == "reader-private-2" || createdCol.Slug == "reader-private" {
		t.Fatalf("expected opaque suffixed private collection slugs, got %q and %q", createdCol.Slug, createdCol2.Slug)
	}

	// 10. Kobo PUT state caps ReadingStates batch size (<= 100).
	states := make([]string, 101)
	for i := range states {
		states[i] = `{"EntitlementId":"x","CurrentBookmark":{"ProgressPercent":10}}`
	}
	koboReq := httptest.NewRequest("PUT", "/kobo/"+tok+"/v1/library/family-book/state",
		strings.NewReader(`{"ReadingStates":[`+strings.Join(states, ",")+`]}`))
	koboRec := httptest.NewRecorder()
	h.ServeHTTP(koboRec, koboReq)
	if koboRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >100 Kobo ReadingStates, got %d %s", koboRec.Code, koboRec.Body.String())
	}

	// 11. Annotation fields are bounded in length.
	longNote := strings.Repeat("a", 5000)
	annRec := doAs("reader@example.com", "POST", "/api/books/family-book/annotations",
		`{"kind":"highlight","sentence_id":"p001-s0001","quote_text":"`+longNote+`","note":"`+longNote+`"}`)
	if annRec.Code != http.StatusCreated {
		t.Fatalf("create bounded annotation: %d %s", annRec.Code, annRec.Body.String())
	}
	var savedAnn db.AnnotationRow
	_ = json.Unmarshal(annRec.Body.Bytes(), &savedAnn)
	if len(savedAnn.QuoteText) > 4000 || len(savedAnn.Note) > 4000 {
		t.Fatalf("expected annotation fields truncated to <=4000, got quote=%d note=%d", len(savedAnn.QuoteText), len(savedAnn.Note))
	}
}

func TestLibraryRootRejectsSystemAndInternalDirs(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	lexDir := filepath.Join(tmp, "lexicons")
	mediaDir := filepath.Join(tmp, "media")
	for _, d := range []string{booksDir, cacheDir, lexDir, mediaDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(filepath.Join(tmp, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		BooksDir:    booksDir,
		CacheDir:    cacheDir,
		LexiconsDir: lexDir,
		DBPath:      filepath.Join(tmp, "varrovox.db"),
		AuthMode:    "none",
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, CacheDir: cacheDir, DB: database}
	srv := api.New(cfg, database, lib, nil, nil, nil, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	for _, bad := range []string{"/", booksDir, cacheDir, lexDir, tmp} {
		body, _ := json.Marshal(map[string]any{"name": "Bad", "path": bad, "kind": "ebooks", "scan_now": false})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/libraries", strings.NewReader(string(body))))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 rejecting library path %q, got %d %s", bad, rec.Code, rec.Body.String())
		}
	}

	okBody, _ := json.Marshal(map[string]any{"name": "Sibling Media", "path": mediaDir, "kind": "ebooks", "scan_now": false})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/libraries", strings.NewReader(string(okBody))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected sibling media dir %q allowed, got %d %s", mediaDir, rec.Code, rec.Body.String())
	}
}

func TestAuthFailureRateLimiting(t *testing.T) {
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "rl.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	broker := worker.NewRemoteBroker(booksDir, lexDir, time.Minute)
	defer broker.Close()

	cfg := config.Config{
		BooksDir:    booksDir,
		LexiconsDir: lexDir,
		AuthMode:    "none",
		WorkerToken: "correct-secret-token",
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	srv := api.New(cfg, database, lib, nil, broker, nil, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	for i := 0; i < 30; i++ {
		req := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{}`))
		req.RemoteAddr = "203.0.113.10:44444"
		req.Header.Set("Authorization", "Bearer wrong-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
	}

	// 31st attempt from the same IP is rate-limited (429) with Retry-After.
	req := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{}`))
	req.RemoteAddr = "203.0.113.10:44445"
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after 30 failed attempts, got %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 response")
	}

	// A different client IP is unaffected (and spoofing X-Forwarded-For from the blocked IP doesn't bypass).
	spoofReq := httptest.NewRequest("POST", "/worker/claim", strings.NewReader(`{}`))
	spoofReq.RemoteAddr = "203.0.113.10:44446"
	spoofReq.Header.Set("X-Forwarded-For", "198.51.100.99")
	spoofReq.Header.Set("Authorization", "Bearer wrong-token")
	spoofRec := httptest.NewRecorder()
	h.ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected spoofed X-Forwarded-For from untrusted peer to stay 429, got %d", spoofRec.Code)
	}
}

func TestRateLimiterCaseInsensitiveBearerAndCFHeaderGating(t *testing.T) {
	// 1. Lowercase "bearer " and tab-separated "Bearer\t" must be rate-limited on /api/*,
	//    and spoofed CF-Connecting-IP must be ignored when AuthMode != "cloudflare".
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "rl2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		AuthMode:        "proxy",
		ProxyUserHeader: "Remote-User",
		TrustedProxies:  []string{"10.0.0.1"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	srv := api.New(cfg, database, lib, nil, nil, nil, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	// Send 30 invalid lowercase bearer attempts from trusted proxy with rotating spoofed CF-Connecting-IP
	// but the SAME X-Forwarded-For client IP — must still accumulate into the same rate-limit bucket.
	for i := 0; i < 30; i++ {
		req := httptest.NewRequest("GET", "/api/books", nil)
		req.RemoteAddr = "10.0.0.1:50000"
		req.Header.Set("X-Forwarded-For", "198.51.100.77")
		req.Header.Set("CF-Connecting-IP", fmt.Sprintf("203.0.113.%d", i+1))
		if i%2 == 0 {
			req.Header.Set("Authorization", "bearer vv_invalid_token")
		} else {
			req.Header.Set("Authorization", "Bearer\tvv_invalid_token")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
	}

	req := httptest.NewRequest("GET", "/api/books", nil)
	req.RemoteAddr = "10.0.0.1:50001"
	req.Header.Set("X-Forwarded-For", "198.51.100.77")
	req.Header.Set("CF-Connecting-IP", "203.0.113.250")
	req.Header.Set("Authorization", "bearer vv_invalid_token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for lowercase bearer with spoofed CF-Connecting-IP in proxy mode, got %d", rec.Code)
	}
}

func TestRequestOriginRightMostProxyAndPublicURLAndLegalRoutes(t *testing.T) {
	tmp := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp, "LICENSE"), []byte("GNU AFFERO GENERAL PUBLIC LICENSE\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "THIRD_PARTY_NOTICES.md"), []byte("# Third-Party Notices\n"), 0o644)
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	database, err := db.Open(filepath.Join(tmp, "origin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		RootDir:     tmp,
		BooksDir:    booksDir,
		LexiconsDir: lexDir,
		AuthMode:    "none",
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	srv := api.New(cfg, database, lib, nil, nil, nil, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	// Right-most X-Forwarded-Host / X-Forwarded-Proto wins over spoofed left-most entry.
	req := httptest.NewRequest("GET", "/api/me/sync", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Forwarded-Proto", "http, https")
	req.Header.Set("X-Forwarded-Host", "evil.example.com, books.example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/me/sync: expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "https://books.example.com/opds/") || strings.Contains(rec.Body.String(), "evil.example.com") {
		t.Fatalf("expected right-most trusted origin, got %s", rec.Body.String())
	}

	// Explicit PublicURL pins origin regardless of forwarded headers.
	srv.Cfg.PublicURL = "https://pinned.example.org"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if !strings.Contains(rec2.Body.String(), "https://pinned.example.org/opds/") {
		t.Fatalf("expected pinned PublicURL origin, got %s", rec2.Body.String())
	}

	// Offline legal routes serve text/plain with sandbox CSP.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/legal/license", "GNU AFFERO GENERAL PUBLIC LICENSE"},
		{"/legal/notices", "Third-Party Notices"},
	} {
		lrec := httptest.NewRecorder()
		h.ServeHTTP(lrec, httptest.NewRequest("GET", tc.path, nil))
		if lrec.Code != http.StatusOK || !strings.Contains(lrec.Body.String(), tc.want) {
			t.Fatalf("%s: status=%d body=%q", tc.path, lrec.Code, lrec.Body.String())
		}
		if got := lrec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") {
			t.Fatalf("%s: expected sandbox CSP, got %q", tc.path, got)
		}
	}
}

func TestNonAdminRenderRejectsUnextractedBookAndProgressValidation(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	database, err := db.Open(filepath.Join(tmp, "unext.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Insert an unextracted external EPUB (ChapterCount = 0, EpubExtracted = false).
	if err := database.UpsertBook(db.BookRow{
		Slug:          "unextracted-book",
		Title:         "Unextracted Book",
		Origin:        "external",
		HasEPUB:       true,
		EpubExtracted: false,
		ChapterCount:  0,
		Tags:          []string{"family"},
	}); err != nil {
		t.Fatal(err)
	}

	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	cfg := config.Config{
		BooksDir:          booksDir,
		LexiconsDir:       lexDir,
		AuthMode:          "proxy",
		ProxyUserHeader:   "Remote-User",
		AdminUsers:        []string{"admin@example.com"},
		DefaultReaderTags: []string{"family"},
	}
	srv := api.New(cfg, database, lib, nil, nil, nil, nil, nil)
	defer srv.Close()
	h := srv.Handler()

	// Non-admin cannot bypass handlePrepareBook via POST /render with out-of-range chapter on unextracted book.
	req := httptest.NewRequest("POST", "/api/books/unextracted-book/render", strings.NewReader(`{"only":[999999],"priority":true}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Remote-User", "reader@example.com")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for non-admin render on unextracted book, got %d %s", rec.Code, rec.Body.String())
	}

	// Malformed finished_at on PUT /progress returns 400; oversized strings are safely truncated.
	badProg := httptest.NewRequest("PUT", "/api/books/unextracted-book/progress", strings.NewReader(`{"finished_at":"not-a-timestamp"}`))
	badProg.RemoteAddr = "127.0.0.1:12345"
	badProg.Header.Set("Remote-User", "reader@example.com")
	badProg.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badProg)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid finished_at, got %d %s", badRec.Code, badRec.Body.String())
	}

	longVal := strings.Repeat("a", 2000)
	okProg := httptest.NewRequest("PUT", "/api/books/unextracted-book/progress", strings.NewReader(
		fmt.Sprintf(`{"chapter_file":%q,"sentence_id":%q,"position_ms":1000}`, longVal, longVal),
	))
	okProg.RemoteAddr = "127.0.0.1:12345"
	okProg.Header.Set("Remote-User", "reader@example.com")
	okProg.Header.Set("Content-Type", "application/json")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okProg)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for bounded progress, got %d %s", okRec.Code, okRec.Body.String())
	}
	saved, _ := database.GetProgress("reader@example.com", "unextracted-book")
	if saved == nil || len(saved.ChapterFile) > 512 || len(saved.SentenceID) > 512 {
		t.Fatalf("expected progress fields truncated to <= 512 runes, got ch=%d seg=%d", len(saved.ChapterFile), len(saved.SentenceID))
	}
}

func TestMultiLineForwardedHeadersCollectionCapsAndSSERevalidation(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	database, err := db.Open(filepath.Join(tmp, "pass6.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	hub := events.NewHub()
	defer hub.Close()
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		AuthMode:        "proxy",
		ProxyUserHeader: "Remote-User",
		AdminUsers:      []string{"admin@example.com"},
		TrustedProxies:  []string{"10.0.0.1/32"},
	}
	srv := api.New(cfg, database, lib, nil, nil, nil, nil, hub)
	defer srv.Close()
	h := srv.Handler()

	// 1. Separate X-Forwarded-Proto / X-Forwarded-Host header lines (RFC 9110 §5.3): right-most line must win.
	reqOrigin := httptest.NewRequest("GET", "/api/me/sync", nil)
	reqOrigin.RemoteAddr = "10.0.0.1:44444"
	reqOrigin.Header.Set("Remote-User", "admin@example.com")
	reqOrigin.Header.Add("X-Forwarded-Proto", "http")
	reqOrigin.Header.Add("X-Forwarded-Proto", "https")
	reqOrigin.Header.Add("X-Forwarded-Host", "evil.example.com")
	reqOrigin.Header.Add("X-Forwarded-Host", "books.example.com")
	recOrigin := httptest.NewRecorder()
	h.ServeHTTP(recOrigin, reqOrigin)
	if recOrigin.Code != http.StatusOK {
		t.Fatalf("/api/me/sync: expected 200, got %d %s", recOrigin.Code, recOrigin.Body.String())
	}
	if !strings.Contains(recOrigin.Body.String(), "https://books.example.com/opds/") || strings.Contains(recOrigin.Body.String(), "evil.example.com") {
		t.Fatalf("expected right-most multi-line X-Forwarded-Host to win, got %s", recOrigin.Body.String())
	}

	// 2. Separate X-Forwarded-For lines: rotating client-injected first line cannot bypass rate limit.
	for i := 0; i < 30; i++ {
		req := httptest.NewRequest("GET", "/api/books", nil)
		req.RemoteAddr = "10.0.0.1:50000"
		req.Header.Add("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1)) // client-injected first line
		req.Header.Add("X-Forwarded-For", "198.51.100.88")                  // proxy-appended second line
		req.Header.Set("Authorization", "Bearer vv_invalid_token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
	}
	reqBlocked := httptest.NewRequest("GET", "/api/books", nil)
	reqBlocked.RemoteAddr = "10.0.0.1:50001"
	reqBlocked.Header.Add("X-Forwarded-For", "203.0.113.250")
	reqBlocked.Header.Add("X-Forwarded-For", "198.51.100.88")
	reqBlocked.Header.Set("Authorization", "Bearer vv_invalid_token")
	recBlocked := httptest.NewRecorder()
	h.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on multi-line XFF rate limit, got %d", recBlocked.Code)
	}

	// 3. Collection creation rejects oversized book_slugs arrays cleanly (400).
	many := make([]string, 501)
	for i := range many {
		many[i] = fmt.Sprintf("book-%d", i)
	}
	colBody, _ := json.Marshal(map[string]any{"name": "Huge", "book_slugs": many})
	reqCol := httptest.NewRequest("POST", "/api/collections", bytes.NewReader(colBody))
	reqCol.RemoteAddr = "127.0.0.1:12345"
	reqCol.Header.Set("Remote-User", "reader@example.com")
	reqCol.Header.Set("Content-Type", "application/json")
	recCol := httptest.NewRecorder()
	h.ServeHTTP(recCol, reqCol)
	if recCol.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >500 collection books, got %d %s", recCol.Code, recCol.Body.String())
	}

	// 4. Long-lived SSE stream terminates immediately when its API token is revoked.
	if _, err := database.EnsureUser("sse-user@example.com", "SSE User", "admin", nil, false); err != nil {
		t.Fatal(err)
	}
	tokRow, rawTok, err := database.CreateAPIToken("sse-user@example.com", "sse-test", "read", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sseReq := httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)
	sseReq.RemoteAddr = "127.0.0.1:12345"
	sseReq.Header.Set("Authorization", "Bearer "+rawTok)
	sseRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(sseRec, sseReq)
	}()
	// Wait briefly for subscription, then revoke token and publish an admin event.
	time.Sleep(50 * time.Millisecond)
	if ok, err := database.RevokeAPIToken("sse-user@example.com", tokRow.ID); err != nil || !ok {
		t.Fatalf("revoke token: ok=%v err=%v", ok, err)
	}
	hub.Publish("workers_updated", map[string]any{"workers": []string{"secret-worker"}})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("expected SSE stream to terminate after API token revocation")
	}
	if strings.Contains(sseRec.Body.String(), "secret-worker") {
		t.Fatalf("revoked SSE stream leaked post-revocation event: %s", sseRec.Body.String())
	}
}

func TestPass7HardeningOraclesSlugsTokensAndOrgSync(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	mediaRoot := filepath.Join(tmp, "media")
	outsideDir := filepath.Join(tmp, "outside-dir")
	outsideFile := filepath.Join(tmp, "outside-file.txt")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	_ = os.MkdirAll(mediaRoot, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)
	_ = os.WriteFile(outsideFile, []byte("secret"), 0o600)

	database, err := db.Open(filepath.Join(tmp, "pass7.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	hub := events.NewHub()
	defer hub.Close()
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		MediaRoot:       mediaRoot,
		SourceURL:       "https://git.example.com/custom/varrovox",
		AuthMode:        "proxy",
		ProxyUserHeader: "Remote-User",
		AdminUsers:      []string{"admin@example.com"},
		TrustedProxies:  []string{"10.0.0.1/32"},
	}
	srv := api.New(cfg, database, lib, nil, nil, nil, nil, hub)
	defer srv.Close()
	h := srv.Handler()

	// 1. ValidateSlug rejects leading '.', '_', '-' and '..' so SyncAll can never prune imported slugs.
	for _, bad := range []string{".hidden", "_draft", "-dash", "a..b"} {
		if err := fsutil.ValidateSlug(bad); err == nil {
			t.Fatalf("expected ValidateSlug(%q) to fail", bad)
		}
	}

	// 2. VARROVOX_MEDIA_ROOT browse returns identical error for nonexistent, file, and dir outside root.
	browse := func(p string) (int, string) {
		req := httptest.NewRequest("GET", "/api/libraries/browse?path="+url.QueryEscape(p), nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Remote-User", "admin@example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	c1, b1 := browse(filepath.Join(tmp, "does-not-exist"))
	c2, b2 := browse(outsideFile)
	c3, b3 := browse(outsideDir)
	if c1 != http.StatusBadRequest || b1 != b2 || b2 != b3 {
		t.Fatalf("expected uniform out-of-root error (no existence oracle), got (%d,%q) (%d,%q) (%d,%q)", c1, b1, c2, b2, c3, b3)
	}

	// 3. Hidden shared collection slug returns 404 (not 403) on PATCH/DELETE/items for shelf-restricted reader.
	if _, err := database.EnsureUser("kid@example.com", "Kid", "reader", []string{"kids"}, false); err != nil {
		t.Fatal(err)
	}
	_ = database.UpsertBook(db.BookRow{Slug: "adult-book", Title: "Adult Book", Author: "Auth", Tags: []string{"adults"}})
	_ = database.UpsertBook(db.BookRow{Slug: "kid-book", Title: "Kid Book", Author: "Auth", Tags: []string{"kids"}})
	col, err := database.CreateCollection("Adults Only", "", "playlist", false, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if col.Kind != "playlist" {
		t.Fatalf("expected collection kind 'playlist' preserved, got %q", col.Kind)
	}
	if err := database.AddCollectionItems(col.ID, []string{"adult-book"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		req := httptest.NewRequest(method, "/api/collections/"+col.Slug, strings.NewReader(`{"name":"X"}`))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Remote-User", "kid@example.com")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s hidden shared collection: expected 404, got %d %s", method, rec.Code, rec.Body.String())
		}
	}

	// 4. PUT /progress with only_if_newer:true rejects missing/malformed updated_at (400).
	for _, body := range []string{
		`{"chapter_file":"01.md","position_ms":100,"only_if_newer":true}`,
		`{"chapter_file":"01.md","position_ms":100,"only_if_newer":true,"updated_at":"not-a-timestamp"}`,
	} {
		req := httptest.NewRequest("PUT", "/api/books/kid-book/progress", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Remote-User", "kid@example.com")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid only_if_newer updated_at, got %d %s", rec.Code, rec.Body.String())
		}
	}

	// 5. Non-admin error on missing book EPUB does not leak internal filesystem paths.
	epubReq := httptest.NewRequest("GET", "/api/books/kid-book/epub", nil)
	epubReq.RemoteAddr = "127.0.0.1:12345"
	epubReq.Header.Set("Remote-User", "kid@example.com")
	epubRec := httptest.NewRecorder()
	h.ServeHTTP(epubRec, epubReq)
	if strings.Contains(epubRec.Body.String(), booksDir) {
		t.Fatalf("non-admin /epub error leaked server path: %s", epubRec.Body.String())
	}

	// 6. Exact /api and unmatched /opds/, /kosync/, /kobo/ return 404 instead of SPA HTML.
	for _, p := range []string{"/api", "/opds/unknown/extra", "/kosync/unknown", "/kobo/unknown"} {
		req := httptest.NewRequest("GET", p, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Remote-User", "admin@example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unmatched %s, got %d", p, rec.Code)
		}
	}

	// 7. GET /api/meta returns configured source_url for AGPLv3 §13 deployments.
	metaReq := httptest.NewRequest("GET", "/api/meta", nil)
	metaReq.RemoteAddr = "127.0.0.1:12345"
	metaReq.Header.Set("Remote-User", "kid@example.com")
	metaRec := httptest.NewRecorder()
	h.ServeHTTP(metaRec, metaReq)
	if metaRec.Code != http.StatusOK || !strings.Contains(metaRec.Body.String(), "https://git.example.com/custom/varrovox") {
		t.Fatalf("expected /api/meta to include custom source_url, got %d %s", metaRec.Code, metaRec.Body.String())
	}

	// 8. Revoked API tokens are pruned on subsequent CreateAPIToken calls.
	for i := 0; i < 3; i++ {
		tok, _, err := database.CreateAPIToken("admin@example.com", fmt.Sprintf("t%d", i), "read", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.RevokeAPIToken("admin@example.com", tok.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := database.CreateAPIToken("admin@example.com", "active", "read", ""); err != nil {
		t.Fatal(err)
	}
	if pruned, err := database.PruneInactiveAPITokens("admin@example.com"); err != nil || pruned != 0 {
		t.Fatalf("expected revoked tokens already pruned on CreateAPIToken, got pruned=%d err=%v", pruned, err)
	}
}
