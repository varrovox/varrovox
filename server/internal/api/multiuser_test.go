package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
)

func createTestBook(t *testing.T, booksDir, slug, title string, tagsTOML string) {
	t.Helper()
	bookDir := filepath.Join(booksDir, slug)
	for _, p := range []string{
		filepath.Join(bookDir, "source"),
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
		filepath.Join(bookDir, "xhtml", "OEBPS"),
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var epubBuf bytes.Buffer
	zw := zip.NewWriter(&epubBuf)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("OEBPS/ch1.xhtml")
	_, _ = cw.Write([]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello</p></body></html>`))
	_ = zw.Close()
	_ = os.WriteFile(filepath.Join(bookDir, "original.epub"), epubBuf.Bytes(), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "xhtml", "OEBPS", "ch1.xhtml"),
		[]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p><span id="p001-s0001">Hello</span></p></body></html>`), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "segments.json"), []byte(`{"version":1,"segments":[]}`), 0o644)

	tomlBody := `title = "` + title + `"
author = "Author"
voice = "bm_lewis"
lang = "b"
speed = 1.0
` + tagsTOML + `
[[chapters]]
title = "Chapter 1"
file = "01-ch1.md"
`
	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBody), 0o644)
	chMD := "# [p001-s0001] Chapter One.\n\n[p001-s0002] Hello world.\n"
	_ = os.WriteFile(filepath.Join(bookDir, "source", "01-ch1.md"), []byte(chMD), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "script", "01-ch1.md"), []byte(chMD), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "out", "audio", "01-ch1.m4a"), []byte("0123456789"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "out", "alignment.json"), []byte(`{
		"version": 1, "sample_rate": 24000, "voice": "bm_lewis", "lang": "b", "speed": 1.0,
		"chapters": [{"index":1,"title":"Chapter 1","file":"01-ch1.md","stem":"01-ch1","audio":"audio/01-ch1.m4a","duration_ms":3000,"segments":[]}]
	}`), 0o644)
}

func TestMultiUserRolesShelvesProgressAndAnnotations(t *testing.T) {
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)

	createTestBook(t, booksDir, "adult-book", "Finance Book", "")
	createTestBook(t, booksDir, "kids-book", "Magic Treehouse", `tags = ["kids", "family"]`)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		CacheDir:        filepath.Join(root, "cache"),
		AuthMode:        "proxy",
		ProxyUserHeader: "Cf-Access-Authenticated-User-Email",
		AdminUsers:      []string{"dad@family.test"},
		TrustedProxies:  []string{"192.0.2.0/24"}, // httptest.NewRequest peers are 192.0.2.1
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	defer hub.Close()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	defer jm.Close()
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	defer srv.Close()
	h := srv.Handler()

	doReq := func(user, method, path, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		if user != "" {
			r.Header.Set("Cf-Access-Authenticated-User-Email", user)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// 0. The identity header is only honoured from the trusted proxy, and the reserved
	// local-admin id can never be asserted through it.
	spoof := httptest.NewRequest("GET", "/api/users", nil)
	spoof.RemoteAddr = "203.0.113.9:5555"
	spoof.Header.Set("Cf-Access-Authenticated-User-Email", "dad@family.test")
	spoofRec := httptest.NewRecorder()
	h.ServeHTTP(spoofRec, spoof)
	if spoofRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for proxy header from untrusted peer, got %d", spoofRec.Code)
	}
	if rec := doReq("default", "GET", "/api/users", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for reserved id %q via proxy header, got %d", "default", rec.Code)
	}

	// 1. Unauthenticated /api/books fails closed (401), /api/health succeeds (200)
	if rec := doReq("", "GET", "/api/books", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without header, got %d", rec.Code)
	}
	if rec := doReq("", "GET", "/api/health", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/health, got %d", rec.Code)
	}

	// 2. Admin pre-configures kid with allowed_tags=["kids"] and mom as unrestricted reader
	rec := doReq("dad@family.test", "PUT", "/api/users", `{"id":"kid@family.test","display_name":"Leo","role":"reader","allowed_tags":["kids"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/users kid: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq("dad@family.test", "PUT", "/api/users", `{"id":"mom@family.test","display_name":"Sarah","role":"reader","allowed_tags":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/users mom: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Shelf visibility filtering on GET /api/books
	listSlugs := func(user string) []string {
		res := doReq(user, "GET", "/api/books", "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET /api/books as %s: %d %s", user, res.Code, res.Body.String())
		}
		var out struct {
			Books []db.BookRow `json:"books"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		slugs := make([]string, len(out.Books))
		for i, b := range out.Books {
			slugs[i] = b.Slug
		}
		return slugs
	}
	if got := listSlugs("dad@family.test"); len(got) != 2 {
		t.Fatalf("dad should see 2 books, got %v", got)
	}
	if got := listSlugs("mom@family.test"); len(got) != 2 {
		t.Fatalf("mom should see 2 books, got %v", got)
	}
	if got := listSlugs("kid@family.test"); len(got) != 1 || got[0] != "kids-book" {
		t.Fatalf("kid should see ONLY kids-book, got %v", got)
	}

	// 4. Direct access to restricted book endpoints returns 404 for kid (no existence oracle)
	for _, p := range []string{
		"/api/books/adult-book",
		"/api/books/adult-book/audio/01-ch1.m4a",
		"/api/books/adult-book/segmented.epub",
		"/api/books/adult-book/exports/original",
		"/api/books/adult-book/alignment",
	} {
		if rec := doReq("kid@family.test", "GET", p, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for kid on %s, got %d", p, rec.Code)
		}
	}
	if rec := doReq("kid@family.test", "GET", "/api/books/kids-book", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for kid on kids-book, got %d", rec.Code)
	}
	if rec := doReq("kid@family.test", "GET", "/api/books/kids-book/exports/original", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for kid downloading permitted kids-book EPUB, got %d %s", rec.Code, rec.Body.String())
	} else if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "Magic Treehouse - Author.epub") {
		t.Fatalf("expected clean filename on kids-book EPUB download, got %q", cd)
	}
	if rec := doReq("mom@family.test", "GET", "/api/books/adult-book/exports/original", ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for unrestricted reader downloading adult-book EPUB, got %d", rec.Code)
	}
	if rec := doReq("", "GET", "/api/books/kids-book/exports/original", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated EPUB download, got %d", rec.Code)
	}

	// 5. Role enforcement: readers blocked from admin routes & bulk renders, allowed single-chapter priority render
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/users", ""},
		{"PATCH", "/api/books/kids-book/config", `{"tags":["all"]}`},
		{"POST", "/api/books/kids-book/hotfix", `{"mode":"skip","chapter_file":"01-ch1.md","seg_id":"p001-s0002"}`},
		{"POST", "/api/books/kids-book/render", `{}`},
		{"POST", "/api/books/kids-book/render", `{"only":[1,2],"priority":true}`},
	} {
		if rec := doReq("kid@family.test", tc.method, tc.path, tc.body); rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for kid on %s %s, got %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if rec := doReq("kid@family.test", "POST", "/api/books/kids-book/render", `{"only":[1],"priority":true}`); rec.Code != http.StatusAccepted {
		t.Fatalf("expected kid single-chapter priority render to succeed (202), got %d %s", rec.Code, rec.Body.String())
	}

	// 6. Per-user progress isolation (both per-book endpoint and GET /api/books enrichment/ordering)
	if rec := doReq("dad@family.test", "PUT", "/api/books/kids-book/progress", `{"chapter_file":"01-ch1.md","sentence_id":"p001-s0001","position_ms":1111}`); rec.Code != 200 {
		t.Fatalf("dad PUT progress: %d", rec.Code)
	}
	if rec := doReq("kid@family.test", "PUT", "/api/books/kids-book/progress", `{"chapter_file":"01-ch1.md","sentence_id":"p001-s0002","position_ms":2400}`); rec.Code != 200 {
		t.Fatalf("kid PUT progress: %d", rec.Code)
	}
	dadProg := doReq("dad@family.test", "GET", "/api/books/kids-book/progress", "").Body.String()
	kidProg := doReq("kid@family.test", "GET", "/api/books/kids-book/progress", "").Body.String()
	if !strings.Contains(dadProg, `"position_ms":1111`) || !strings.Contains(kidProg, `"position_ms":2400`) {
		t.Fatalf("progress leaked across users: dad=%s kid=%s", dadProg, kidProg)
	}

	// GET /api/books returns per-user progress & puts recently-read book first for dad,
	// while mom (who has no progress) sees nil progress and alphabetical/added order.
	listBooks := func(user string) []db.BookRow {
		res := doReq(user, "GET", "/api/books", "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET /api/books as %s: %d %s", user, res.Code, res.Body.String())
		}
		var out struct {
			Books []db.BookRow `json:"books"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal books: %v", err)
		}
		return out.Books
	}
	dadBooks := listBooks("dad@family.test")
	if len(dadBooks) != 2 || dadBooks[0].Slug != "kids-book" {
		t.Fatalf("expected kids-book first (most recently read) for dad, got %+v", dadBooks)
	}
	if dadBooks[0].Progress == nil || dadBooks[0].Progress.ChapterIndex != 1 || dadBooks[0].Progress.ChapterTitle != "Chapter 1" || dadBooks[0].Progress.Percent != 37 {
		t.Fatalf("unexpected dad book progress summary: %+v", dadBooks[0].Progress)
	}
	if dadBooks[1].Progress != nil {
		t.Fatalf("expected nil progress on unread book for dad, got %+v", dadBooks[1].Progress)
	}
	if dadBooks[0].AddedAt == "" {
		t.Fatalf("expected added_at populated on book summary")
	}
	origAddedAt := dadBooks[0].AddedAt
	if err := lib.SyncAll(); err != nil {
		t.Fatalf("SyncAll failed: %v", err)
	}
	dadBooksAfterSync := listBooks("dad@family.test")
	if dadBooksAfterSync[0].AddedAt != origAddedAt {
		t.Fatalf("expected added_at preserved across SyncAll: before=%q after=%q", origAddedAt, dadBooksAfterSync[0].AddedAt)
	}
	momBooks := listBooks("mom@family.test")
	for _, mb := range momBooks {
		if mb.Progress != nil {
			t.Fatalf("dad progress leaked into mom GET /api/books: %+v", mb.Progress)
		}
	}

	// 7. Per-user highlights + shared family pronunciation flags visible to admins
	doReq("dad@family.test", "POST", "/api/books/kids-book/annotations",
		`{"kind":"highlight","chapter_file":"01-ch1.md","sentence_id":"p001-s0001","quote_text":"Dad private note"}`)
	doReq("kid@family.test", "POST", "/api/books/kids-book/annotations",
		`{"kind":"highlight","chapter_file":"01-ch1.md","sentence_id":"p001-s0002","quote_text":"Kid private note"}`)
	doReq("kid@family.test", "POST", "/api/books/kids-book/annotations",
		`{"kind":"pronunciation_flag","chapter_file":"01-ch1.md","sentence_id":"p001-s0002","quote_text":"Weird word"}`)

	kidAnns := doReq("kid@family.test", "GET", "/api/books/kids-book/annotations", "").Body.String()
	if strings.Contains(kidAnns, "Dad private note") || !strings.Contains(kidAnns, "Kid private note") || !strings.Contains(kidAnns, "Weird word") {
		t.Fatalf("unexpected kid annotations: %s", kidAnns)
	}
	dadAnns := doReq("dad@family.test", "GET", "/api/books/kids-book/annotations", "").Body.String()
	if !strings.Contains(dadAnns, "Dad private note") || strings.Contains(dadAnns, "Kid private note") || !strings.Contains(dadAnns, "Weird word") {
		t.Fatalf("expected dad to see own highlight + kid's pronunciation flag (not kid's highlight), got: %s", dadAnns)
	}

	// 8. Admin updates adult-book tags -> persists to book.toml and immediately unlocks for kid
	rec = doReq("dad@family.test", "PATCH", "/api/books/adult-book/config", `{"tags":["kids"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH tags failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := listSlugs("kid@family.test"); len(got) != 2 {
		t.Fatalf("expected kid to now see 2 books after tagging adult-book with 'kids', got %v", got)
	}
}

func TestLegacyProgressTableLosslessMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	rawConn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawConn.Exec(`
		CREATE TABLE progress (
			book_slug TEXT PRIMARY KEY,
			chapter_file TEXT NOT NULL,
			sentence_id TEXT NOT NULL DEFAULT '',
			position_ms INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		);
		INSERT INTO progress (book_slug, chapter_file, sentence_id, position_ms, updated_at)
		VALUES ('golf-book', '02.md', 'p002-s0005', 42000, '2026-01-01T00:00:00Z');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawConn.Close()

	// Open with current db.Open -> must migrate losslessly to (user_id, book_slug)
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("db.Open migration failed: %v", err)
	}
	defer database.Close()

	p, err := database.GetProgress("default", "golf-book")
	if err != nil || p == nil || p.PositionMS != 42000 || p.SentenceID != "p002-s0005" {
		t.Fatalf("expected legacy progress preserved under default user, got %+v err=%v", p, err)
	}
	if err := database.UpsertProgress(db.ProgressRow{
		UserID:      "wife@family.test",
		BookSlug:    "golf-book",
		ChapterFile: "05.md",
		SentenceID:  "p005-s0001",
		PositionMS:  12345,
	}); err != nil {
		t.Fatalf("upsert second user progress failed: %v", err)
	}
	p1, _ := database.GetProgress("default", "golf-book")
	p2, _ := database.GetProgress("wife@family.test", "golf-book")
	if p1.PositionMS != 42000 || p2.PositionMS != 12345 {
		t.Fatalf("multi-user progress conflict after migration: p1=%+v p2=%+v", p1, p2)
	}
}

func TestUntaggedReaderSSEAndOPDSIsolation(t *testing.T) {
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)

	createTestBook(t, booksDir, "visible-book", "Public Tale", `tags = ["kids"]
series = "Public Series"`)
	createTestBook(t, booksDir, "hidden-book", "Secret Manuscript", `series = "Secret Series"`)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		CacheDir:        filepath.Join(root, "cache"),
		AuthMode:        "proxy",
		ProxyUserHeader: "Remote-User",
		AdminUsers:      []string{"admin@example.com"},
		TrustedProxies:  []string{"192.0.2.0/24"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	// Mark hidden-book hidden in SQLite so untagged readers cannot access it.
	if err := database.SetBookHidden("hidden-book", true); err != nil {
		t.Fatal(err)
	}
	// Set a distinct author on hidden-book so its author has 0 visible books for non-admins.
	if b, _ := database.GetBook("hidden-book"); b != nil {
		b.Author = "Secret Author"
		if err := database.UpsertBook(*b); err != nil {
			t.Fatal(err)
		}
		_ = database.BackfillOrganization()
	}
	// Create an untagged reader and a tag-restricted kid reader.
	if err := database.UpsertUser(db.UserRow{ID: "reader@example.com", Role: "reader"}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertUser(db.UserRow{ID: "kid@example.com", Role: "reader", AllowedTags: []string{"kids"}}); err != nil {
		t.Fatal(err)
	}
	kidTok, err := database.EnsureUserSyncToken("kid@example.com")
	if err != nil {
		t.Fatal(err)
	}

	hub := events.NewHub()
	defer hub.Close()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	defer jm.Close()
	srv := api.New(cfg, database, lib, fw, nil, jm, prepSvc, hub)
	defer srv.Close()
	h := srv.Handler()

	// 1. OPDS series & author endpoints must return 404 when a non-admin has 0 visible EPUBs.
	for _, p := range []string{
		"/opds/" + kidTok + "/series/secret-series",
		"/opds/" + kidTok + "/authors/secret-author",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s: expected 404 for restricted series/author, got %d: %s", p, rec.Code, rec.Body.String())
		}
	}

	// 2. Untagged reader SSE stream must NOT receive events for hidden books or global admin jobs.
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)
	req.Header.Set("Remote-User", "reader@example.com")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(rec, req)
	}()

	time.Sleep(40 * time.Millisecond)
	hub.Publish("job_updated", db.JobRow{ID: "j-hidden", BookSlug: "hidden-book", Kind: "render", Status: "running"})
	hub.Publish("job_updated", db.JobRow{ID: "j-global", BookSlug: "", Kind: "enrich_metadata", Status: "running"})
	hub.Publish("job_updated", db.JobRow{ID: "j-visible", BookSlug: "visible-book", Kind: "render", Status: "running"})
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	body := rec.Body.String()
	if strings.Contains(body, "j-hidden") || strings.Contains(body, "hidden-book") {
		t.Fatalf("untagged reader SSE leaked hidden book event: %s", body)
	}
	if strings.Contains(body, "j-global") {
		t.Fatalf("untagged reader SSE leaked global/admin job event: %s", body)
	}
	if !strings.Contains(body, "j-visible") {
		t.Fatalf("expected untagged reader SSE to receive visible book event, got: %s", body)
	}
}
