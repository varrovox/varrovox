package discover_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func httpResp(status int, ct string, body []byte) *http.Response {
	h := http.Header{}
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func makeGzippedCatalog(t *testing.T, csvBody string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write([]byte(csvBody)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeMinimalEPUB(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("OEBPS/ch1.xhtml")
	_, _ = cw.Write([]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Hello world.</p></body></html>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const sampleGutenbergCSV = `Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves
1342,Text,1998-06-01,Pride and Prejudice,en,"Austen, Jane, 1775-1817","England -- Fiction; Love stories",PR,"Best Books Ever Listings; Browsing: Literature"
84,Text,1993-10-01,"Frankenstein;
Or, The Modern Prometheus",en,"Shelley, Mary Wollstonecraft, 1797-1851","Science fiction; Monsters -- Fiction",PR,"Gothic Fiction; Science Fiction"
9999,Sound,2005-01-01,Audio Reading of Pride and Prejudice,en,"Austen, Jane, 1775-1817",Fiction,PR,Audio
1727,Text,1999-04-01,The Odyssey,en,"Homer, 750? BCE-650? BCE; Butler, Samuel, 1835-1902 [Translator]","Epic poetry, Greek",PA,Classical Antiquity
`

func TestParseAndSyncGutenbergCatalogAndSearchMerge(t *testing.T) {
	root := t.TempDir()
	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	gzCSV := makeGzippedCatalog(t, sampleGutenbergCSV)
	var catalogHits atomic.Int32
	var olFail atomic.Bool

	cfg := config.Config{
		CacheDir:         filepath.Join(root, "cache"),
		DiscoverLibbyURL: "https://library.example.com",
	}
	svc := discover.New(cfg, database)
	defer svc.Close()
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/pg_catalog.csv.gz"):
				catalogHits.Add(1)
				if r.Header.Get("If-None-Match") == `"v1"` {
					return httpResp(http.StatusNotModified, "", nil), nil
				}
				resp := httpResp(http.StatusOK, "application/gzip", gzCSV)
				resp.Header.Set("ETag", `"v1"`)
				return resp, nil

			case strings.HasSuffix(r.URL.Path, "/search.json"):
				if olFail.Load() {
					return httpResp(http.StatusServiceUnavailable, "text/plain", []byte("down")), nil
				}
				return httpResp(http.StatusOK, "application/json", []byte(`{
					"docs": [
						{
							"key": "/works/OL66554W",
							"title": "Pride and Prejudice",
							"author_name": ["Jane Austen"],
							"first_publish_year": 1813,
							"cover_i": 8231990,
							"isbn": ["9780141439518"],
							"subject": ["Romance", "England", "NYT:bestseller"],
							"number_of_pages_median": 279,
							"language": ["eng"]
						},
						{
							"key": "/works/OL11111W",
							"title": "Demo Book",
							"author_name": ["Author"],
							"first_publish_year": 2024,
							"isbn": ["9780000000001"]
						},
						{
							"key": "/works/OL24280830W",
							"title": "Project Hail Mary",
							"author_name": ["Andy Weir"],
							"first_publish_year": 2021,
							"cover_i": 10722274,
							"isbn": ["9780593135204"],
							"number_of_pages_median": 496
						}
					]
				}`)), nil

			case strings.HasSuffix(r.URL.Path, "/works/OL66554W.json"):
				return httpResp(http.StatusOK, "application/json", []byte(`{
					"key": "/works/OL66554W",
					"title": "Pride and Prejudice",
					"description": {"type": "/type/text", "value": "A witty novel of manners in Regency England."},
					"subjects": ["Social classes", "Courtship"],
					"covers": [8231990]
				}`)), nil

			case strings.HasSuffix(r.URL.Path, "/works/OL24280830W.json"):
				return httpResp(http.StatusOK, "application/json", []byte(`{
					"key": "/works/OL24280830W",
					"title": "Project Hail Mary",
					"description": "A lone astronaut must save Earth.",
					"subjects": ["Science fiction", "Space"],
					"covers": [10722274]
				}`)), nil

			default:
				return httpResp(http.StatusNotFound, "text/plain", []byte("not found")), nil
			}
		}),
	}

	// 1. Initial sync parses Text entries only (skips Sound row 9999)
	n, err := svc.SyncGutenberg(context.Background())
	if err != nil {
		t.Fatalf("SyncGutenberg: %v", err)
	}
	if n != 3 {
		t.Fatalf("expected 3 Text rows indexed, got %d", n)
	}
	// Verify clean author formatting & multiline title cleanup
	frank, err := svc.Catalog.GetByID(84)
	if err != nil || frank == nil {
		t.Fatalf("expected Frankenstein #84, err=%v", err)
	}
	if !strings.Contains(frank.Author, "Mary Wollstonecraft Shelley") {
		t.Fatalf("expected cleaned First Last author, got %q", frank.Author)
	}
	if strings.Contains(frank.Title, "\n") {
		t.Fatalf("expected single-line cleaned title, got %q", frank.Title)
	}
	odyssey, _ := svc.Catalog.GetByID(1727)
	if odyssey == nil || odyssey.Author != "Homer" {
		t.Fatalf("expected primary author Homer (skipping translator), got %+v", odyssey)
	}

	// 2. Second sync respects ETag 304
	n2, err := svc.SyncGutenberg(context.Background())
	if err != nil || n2 != 3 || catalogHits.Load() != 2 {
		t.Fatalf("ETag 304 sync failed: n=%d err=%v hits=%d", n2, err, catalogHits.Load())
	}

	// 3. Search merges Gutenberg #1342 onto Open Library OL66554W and hides library book "Demo Book"
	libBooks := []db.BookRow{{Slug: "demo-book", Title: "Demo Book", Author: "Author", ISBN: "9780000000001"}}
	res, err := svc.SearchWithSource(context.Background(), "Pride", "all", libBooks, "alice@example.com", false)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 merged/deduped items (Pride + Hail Mary, excluding Demo Book), got %d: %+v", len(res.Items), res.Items)
	}
	pride := res.Items[0]
	if pride.OLWorkID != "OL66554W" || pride.GutenbergID != 1342 || !pride.HasFreeEPUB {
		t.Fatalf("expected Open Library + Gutenberg merged card, got %+v", pride)
	}
	if pride.CoverURL != "/api/discover/cover/ol/8231990?size=m" {
		t.Fatalf("unexpected proxied cover URL: %q", pride.CoverURL)
	}
	for _, s := range pride.Subjects {
		if strings.HasPrefix(s, "NYT:") {
			t.Fatalf("expected administrative Open Library tag stripped, got %v", pride.Subjects)
		}
	}

	// 4. Detail lazy-loads description and builds context-aware outbound links
	detail, err := svc.Detail(context.Background(), discover.DetailQuery{
		OLWorkID:    "OL66554W",
		GutenbergID: 1342,
		CoverID:     8231990,
		Title:       "Pride and Prejudice",
		Author:      "Jane Austen",
		Year:        1813,
		ISBN:        "9780141439518",
	}, libBooks, "alice@example.com", false)
	if err != nil {
		t.Fatalf("Detail classic: %v", err)
	}
	if !strings.Contains(detail.Description, "Regency England") {
		t.Fatalf("expected parsed object description, got %q", detail.Description)
	}
	hasSE, hasGT, hasCustomLibby := false, false, false
	for _, lk := range detail.Links {
		if lk.ID == "standardebooks" {
			hasSE = true
		}
		if lk.ID == "gutenberg" && strings.HasSuffix(lk.URL, "/ebooks/1342") {
			hasGT = true
		}
		if lk.ID == "libby" && strings.HasPrefix(lk.URL, "https://library.example.com/search?query=") {
			hasCustomLibby = true
		}
	}
	if !hasSE || !hasGT || !hasCustomLibby {
		t.Fatalf("missing expected links for classic: se=%v gt=%v libby=%v links=%+v", hasSE, hasGT, hasCustomLibby, detail.Links)
	}

	// Modern book detail should NOT link to Standard Ebooks
	modernDetail, err := svc.Detail(context.Background(), discover.DetailQuery{
		OLWorkID: "OL24280830W",
		Title:    "Project Hail Mary",
		Author:   "Andy Weir",
		Year:     2021,
		ISBN:     "9780593135204",
	}, libBooks, "alice@example.com", false)
	if err != nil {
		t.Fatalf("Detail modern: %v", err)
	}
	if !strings.Contains(modernDetail.Description, "lone astronaut") {
		t.Fatalf("expected string description, got %q", modernDetail.Description)
	}
	for _, lk := range modernDetail.Links {
		if lk.ID == "standardebooks" || lk.ID == "gutenberg" {
			t.Fatalf("unexpected public-domain link on modern book: %+v", lk)
		}
	}

	// 5. Graceful degradation when Open Library fails: still returns Gutenberg hits & handles FTS punctuation safely
	olFail.Store(true)
	resDegraded, err := svc.SearchWithSource(context.Background(), `Frankenstein: -OR "Modern"`, "all", libBooks, "alice@example.com", false)
	if err != nil {
		t.Fatalf("degraded Search failed: %v", err)
	}
	if !resDegraded.OpenLibraryFailed || len(resDegraded.Items) != 1 || resDegraded.Items[0].GutenbergID != 84 {
		t.Fatalf("expected Gutenberg fallback hit #84 with OpenLibraryFailed=true, got %+v", resDegraded)
	}
}

func TestCoverCacheAndGutenbergDownload(t *testing.T) {
	root := t.TempDir()
	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Tiny valid PNG header + IHDR bytes so http.DetectContentType identifies image/png
	fakePNG := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0}, 64)...)
	validEPUB := makeMinimalEPUB(t)

	var coverFetches atomic.Int32
	var missingFetches atomic.Int32

	cfg := config.Config{CacheDir: filepath.Join(root, "cache")}
	svc := discover.New(cfg, database)
	defer svc.Close()
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/b/id/12345-M.jpg":
				coverFetches.Add(1)
				return httpResp(http.StatusOK, "image/png", fakePNG), nil
			case "/b/id/99999-M.jpg":
				missingFetches.Add(1)
				return httpResp(http.StatusNotFound, "text/plain", []byte("no cover")), nil
			case "/cache/epub/1342/pg1342-images-3.epub":
				return httpResp(http.StatusNotFound, "text/plain", []byte("404")), nil
			case "/cache/epub/1342/pg1342-images.epub":
				return httpResp(http.StatusOK, "application/epub+zip", validEPUB), nil
			case "/cache/epub/77/pg77-images-3.epub", "/cache/epub/77/pg77-images.epub", "/cache/epub/77/pg77.epub":
				return httpResp(http.StatusOK, "text/html", []byte("<html>not a zip archive at all, just html error page padding padding padding</html>")), nil
			default:
				return httpResp(http.StatusNotFound, "", nil), nil
			}
		}),
	}

	// Cover fetch caches to disk (second call hits cache, 0 upstream requests)
	p1, ct1, err := svc.FetchCover(context.Background(), "ol", "12345", "m")
	if err != nil || p1 == "" || ct1 != "image/png" {
		t.Fatalf("FetchCover 1 failed: path=%q ct=%q err=%v", p1, ct1, err)
	}
	p2, _, err := svc.FetchCover(context.Background(), "ol", "12345", "m")
	if err != nil || p2 != p1 || coverFetches.Load() != 1 {
		t.Fatalf("expected disk cache hit on second FetchCover, fetches=%d err=%v", coverFetches.Load(), err)
	}

	// Negative cache avoids re-hitting 404 covers
	if _, _, err := svc.FetchCover(context.Background(), "ol", "99999", "m"); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist for missing cover, got %v", err)
	}
	if _, _, err := svc.FetchCover(context.Background(), "ol", "99999", "m"); !os.IsNotExist(err) || missingFetches.Load() != 1 {
		t.Fatalf("expected negative cache hit, fetches=%d err=%v", missingFetches.Load(), err)
	}

	// Rejects SSRF / path traversal / bad source
	for _, bad := range [][2]string{{"evil", "123"}, {"ol", "../etc/passwd"}, {"gutenberg", "12a3"}} {
		if _, _, err := svc.FetchCover(context.Background(), bad[0], bad[1], "m"); err == nil {
			t.Fatalf("expected validation error for cover %v", bad)
		}
	}

	// Download falls back from -images-3.epub (404) to -images.epub (200) and verifies ZIP magic
	epubPath, err := svc.DownloadGutenbergEPUB(context.Background(), 1342, filepath.Join(root, "uploads"))
	if err != nil {
		t.Fatalf("DownloadGutenbergEPUB 1342: %v", err)
	}
	if _, err := os.Stat(epubPath); err != nil {
		t.Fatalf("downloaded EPUB missing: %v", err)
	}

	// Rejects non-ZIP HTML responses
	if _, err := svc.DownloadGutenbergEPUB(context.Background(), 77, filepath.Join(root, "uploads")); err == nil {
		t.Fatalf("expected error for non-ZIP download")
	}
}

type failingReader struct {
	prefix []byte
	sent   bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		n := copy(p, f.prefix)
		return n, nil
	}
	return 0, context.DeadlineExceeded
}

func TestStreamErrorSeriesSeparationAndDiacritics(t *testing.T) {
	// 1. ParseGutenbergCatalogCSV must return stream/context errors immediately (no infinite loop)
	fr := &failingReader{prefix: []byte("Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves\n1,Text,2000,Test,en,Author,,,\n")}
	if _, err := discover.ParseGutenbergCatalogCSV(fr); err == nil {
		t.Fatal("expected stream error from ParseGutenbergCatalogCSV, got nil")
	}

	// 2. Series books with shared prefix must NOT collapse into the same NormKey
	k1 := textnorm.NormalizeBookMatchKey("The Lord of the Rings: The Fellowship of the Ring", "J. R. R. Tolkien")
	k2 := textnorm.NormalizeBookMatchKey("The Lord of the Rings: The Two Towers", "J. R. R. Tolkien")
	if k1 == k2 {
		t.Fatalf("series volumes collapsed to same key: %q", k1)
	}

	// 3. Diacritics fold cleanly & multi-author comma lists preserve primary surname
	m1 := textnorm.NormalizeBookMatchKey("Les Misérables", "Victor Hugo")
	m2 := textnorm.NormalizeBookMatchKey("Les Miserables", "Hugo, Victor")
	if m1 != m2 {
		t.Fatalf("expected diacritic-folded match: %q != %q", m1, m2)
	}
	if s := textnorm.NormalizeAuthorSurname("George R. R. Martin, Gardner Dozois"); s != "martin" {
		t.Fatalf("expected primary surname 'martin', got %q", s)
	}

	// 4. Config validates VARROVOX_LIBBY_URL scheme/host
	badCfg := config.Config{AuthMode: "none", DiscoverLibbyURL: "javascript:alert(1)"}
	if err := badCfg.Validate(); err == nil {
		t.Fatal("expected invalid VARROVOX_LIBBY_URL to fail validation")
	}
	goodCfg := config.Config{AuthMode: "none", DiscoverLibbyURL: "https://libbyapp.com/library/example"}
	if err := goodCfg.Validate(); err != nil {
		t.Fatalf("expected valid libbyapp.com URL to pass validation, got %v", err)
	}

	// 5. Noble titles in Gutenberg CSV authors parse cleanly so Tolstoy & Marcus Aurelius match
	titledCSV := `Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves
2600,Text,2001-04-01,War and Peace,en,"Tolstoy, Leo, graf, 1828-1910",Fiction,PG,Russian Literature
2680,Text,2001-06-01,Meditations,en,"Marcus Aurelius, Emperor of Rome, 121-180",Philosophy,B,Philosophy
`
	entries, err := discover.ParseGutenbergCatalogCSV(strings.NewReader(titledCSV))
	if err != nil || len(entries) != 2 {
		t.Fatalf("parse titled CSV: len=%d err=%v", len(entries), err)
	}
	if entries[0].Author != "Leo Tolstoy" || entries[0].NormKey != textnorm.NormalizeBookMatchKey("War and Peace", "Leo Tolstoy") {
		t.Fatalf("unexpected Tolstoy parse: %+v", entries[0])
	}
	if entries[1].Author != "Marcus Aurelius" || entries[1].NormKey != textnorm.NormalizeBookMatchKey("Meditations", "Marcus Aurelius") {
		t.Fatalf("unexpected Marcus Aurelius parse: %+v", entries[1])
	}
}

func TestGutenbergPriorityBudgetAndFastSourceMode(t *testing.T) {
	root := t.TempDir()
	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{CacheDir: filepath.Join(root, "cache")}
	svc := discover.New(cfg, database)
	defer svc.Close()

	if err := svc.Catalog.ReplaceCatalog(context.Background(), []db.GutenbergEntry{
		{GutenbergID: 67138, Title: "The Sun Also Rises", Author: "Ernest Hemingway", Language: "en"},
		{GutenbergID: 75201, Title: "A Farewell to Arms", Author: "Ernest Hemingway", Language: "en"},
		{GutenbergID: 61085, Title: "In Our Time", Author: "Ernest Hemingway", Language: "en"},
	}, `"etag-hem"`); err != nil {
		t.Fatal(err)
	}

	var olCalls atomic.Int32
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			olCalls.Add(1)
			// Return 20 non-Gutenberg Open Library results including a noisy "Title, Author" duplicate
			var docs []string
			docs = append(docs,
				`{"key":"/works/OL1W","title":"The Old Man and the Sea","author_name":["Ernest Hemingway"],"first_publish_year":1952,"cover_i":101}`,
				`{"key":"/works/OL2W","title":"The old man and the sea, Ernest Hemingway","author_name":["Ernest Hemingway"],"first_publish_year":1952,"cover_i":102}`,
			)
			for i := 3; i <= 20; i++ {
				docs = append(docs, `{"key":"/works/OL`+string(rune('0'+i/10))+string(rune('0'+i%10))+`W","title":"Hemingway Study Guide `+string(rune('A'+i-3))+`","author_name":["Critic"],"first_publish_year":2000}`)
			}
			return httpResp(http.StatusOK, "application/json", []byte(`{"docs":[`+strings.Join(docs, ",")+`]}`)), nil
		}),
	}

	// 1. source=gutenberg returns all 3 free books immediately with ZERO Open Library calls
	gtOnly, err := svc.SearchWithSource(context.Background(), "Hemingway", "gutenberg", nil, "admin", true)
	if err != nil {
		t.Fatalf("gutenberg source search: %v", err)
	}
	if olCalls.Load() != 0 || len(gtOnly.Items) != 3 {
		t.Fatalf("expected 3 Gutenberg hits with 0 OL calls, got len=%d olCalls=%d", len(gtOnly.Items), olCalls.Load())
	}

	// 2. source=all puts ALL 3 free Gutenberg books FIRST even when Open Library has 20 other hits,
	//    and deduplicates "The old man and the sea, Ernest Hemingway" against "The Old Man and the Sea".
	merged, err := svc.SearchWithSource(context.Background(), "Hemingway", "all", nil, "admin", true)
	if err != nil {
		t.Fatalf("merged search: %v", err)
	}
	freeCount := 0
	oldManCount := 0
	for i, it := range merged.Items {
		if it.HasFreeEPUB {
			if i >= 3 {
				t.Fatalf("expected all free Gutenberg items sorted before non-free items, got free item at index %d: %+v", i, it)
			}
			freeCount++
		}
		if strings.EqualFold(it.Title, "The Old Man and the Sea") {
			oldManCount++
		}
	}
	if freeCount != 3 {
		t.Fatalf("expected all 3 free Hemingway Gutenberg books preserved (not crowded out by OL), got %d", freeCount)
	}
	if oldManCount != 1 {
		t.Fatalf("expected 'The Old Man and the Sea' deduped to 1 card, got %d", oldManCount)
	}
}

func TestOpenLibraryDedupeStudyGuidesAndGutenbergRanking(t *testing.T) {
	root := t.TempDir()
	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{CacheDir: filepath.Join(root, "cache")}
	svc := discover.New(cfg, database)
	defer svc.Close()

	// 1. Seed Gutenberg with real noisy entries: Linked Index, Memoir, Middle-name author, non-English, and real classics
	csvData := `Text#,Type,Issued,Title,Language,Authors,Subjects,LoCC,Bookshelves
17797,Text,2006-02-01,Memoir of Jane Austen,en,"Austen-Leigh, James Edward, 1798-1874",Biography,PR,Biography
31100,Text,2010-01-01,The Complete Project Gutenberg Works of Jane Austen: A Linked Index of all PG Editions of Jane Austen,en,"Austen, Jane, 1775-1817",Indexes,PR,Indexes
1342,Text,1998-06-01,Pride and Prejudice,en,"Austen, Jane, 1775-1817",Fiction,PR,Best Books Ever
158,Text,1994-08-01,Emma,en,"Austen, Jane, 1775-1817",Fiction,PR,Best Books Ever
50696,Text,2015-12-01,Railway Construction,en,"Mills, William Hemingway",Railroads,TF,Engineering
67138,Text,2022-01-01,The Sun Also Rises,en,"Hemingway, Ernest, 1899-1961",Fiction,PS,Fiction
90001,Text,2020-01-01,Orgueil et Préjugés,fr,"Austen, Jane, 1775-1817",Fiction,PR,French
`
	entries, err := discover.ParseGutenbergCatalogCSV(strings.NewReader(csvData))
	if err != nil {
		t.Fatal(err)
	}
	// Linked Index (#31100) must be filtered out during CSV parse
	for _, e := range entries {
		if e.GutenbergID == 31100 {
			t.Fatalf("expected Linked Index #31100 to be filtered out, got %+v", e)
		}
	}
	if err := svc.Catalog.ReplaceCatalog(context.Background(), entries, `"etag-v3"`); err != nil {
		t.Fatal(err)
	}

	// Author surname query "austen" ranks Emma & Pride and Prejudice before Memoir, and omits French translation
	austenHits, err := svc.SearchWithSource(context.Background(), "austen", "gutenberg", nil, "admin", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(austenHits.Items) < 2 || (austenHits.Items[0].GutenbergID != 158 && austenHits.Items[0].GutenbergID != 1342) {
		t.Fatalf("expected Jane Austen's novels ranked first, got %+v", austenHits.Items)
	}
	for _, it := range austenHits.Items {
		if it.GutenbergID == 90001 {
			t.Fatalf("expected non-English Gutenberg entry omitted when English hits exist: %+v", austenHits.Items)
		}
	}

	// Non-English fallback works when 0 English hits match
	frHits, err := svc.SearchWithSource(context.Background(), "Orgueil", "gutenberg", nil, "admin", true)
	if err != nil || len(frHits.Items) != 1 || frHits.Items[0].GutenbergID != 90001 {
		t.Fatalf("expected French fallback hit #90001, got %+v (err=%v)", frHits, err)
	}

	// Surname query "hemingway" ranks Ernest Hemingway ahead of William Hemingway Mills
	hemHits, err := svc.SearchWithSource(context.Background(), "hemingway", "gutenberg", nil, "admin", true)
	if err != nil || len(hemHits.Items) == 0 || hemHits.Items[0].GutenbergID != 67138 {
		t.Fatalf("expected The Sun Also Rises #67138 before Railway Construction, got %+v (err=%v)", hemHits, err)
	}

	// 2. Open Library duplicate collapse: study guides, author typos, missing authors, [adaptation], foreign editions
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return httpResp(http.StatusOK, "application/json", []byte(`{
				"docs": [
					{"key":"/works/OL2W","title":"The old man and the sea","author_name":["Gerry Brenner"],"first_publish_year":1991,"edition_count":1,"language":["eng"]},
					{"key":"/works/OL1W","title":"The Old Man and the Sea","author_name":["Ernest Hemingway"],"first_publish_year":1952,"cover_i":101,"edition_count":250,"language":["eng"]},
					{"key":"/works/OL3W","title":"The Old Man and the Sea","author_name":["Ernest Hemmingway"],"first_publish_year":2016,"edition_count":2,"language":["eng"]},
					{"key":"/works/OL4W","title":"Ernest Hemingway's The old man and the sea","author_name":["Jim Auer"],"first_publish_year":1984,"edition_count":1,"language":["eng"]},
					{"key":"/works/OL5W","title":"Hemingway The Old Man and the Sea","author_name":["Coles Editorial Board"],"first_publish_year":1944,"edition_count":1,"language":["eng"]},
					{"key":"/works/OL6W","title":"The Old Man and the Sea","edition_count":1,"language":["eng"]},
					{"key":"/works/OL7W","title":"Stařec a moře (The old man and the sea)","author_name":["Jiří Jaroch"],"first_publish_year":1964,"edition_count":2,"language":["cze"]},
					{"key":"/works/OL8W","title":"The Old Man and the Sea [adaptation]","author_name":["Fern Siegel"],"first_publish_year":1997,"edition_count":1,"language":["eng"]},
					{"key":"/works/OL9W","title":"πολιτεία","author_name":["Plato"],"first_publish_year":1554,"edition_count":100,"language":["grc"]},
					{"key":"/works/OL10W","title":"The Power","author_name":["Naomi Alderman"],"first_publish_year":2016,"edition_count":85,"language":["eng"]},
					{"key":"/works/OL11W","title":"The Power","author_name":["Rhonda Byrne"],"first_publish_year":2010,"edition_count":60,"language":["eng"]}
				]
			}`)), nil
		}),
	}

	res, err := svc.SearchWithSource(context.Background(), "Old Man and the Sea", "all", nil, "admin", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 3 {
		t.Fatalf("expected exactly 3 clean deduped items (1 Old Man + 2 distinct major 'The Power' novels), got %d: %+v", len(res.Items), res.Items)
	}
	if res.Items[0].OLWorkID != "OL1W" || res.Items[0].Author != "Ernest Hemingway" {
		t.Fatalf("expected canonical Ernest Hemingway OL1W promoted first, got %+v", res.Items[0])
	}
}

func TestGutenbergRDFSummaryAndLookupSummary(t *testing.T) {
	root := t.TempDir()
	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{CacheDir: filepath.Join(root, "cache")}
	svc := discover.New(cfg, database)
	defer svc.Close()

	if err := svc.Catalog.ReplaceCatalog(context.Background(), []db.GutenbergEntry{
		{GutenbergID: 67138, Title: "The Sun Also Rises", Author: "Ernest Hemingway", Language: "en"},
	}, `"etag-sum"`); err != nil {
		t.Fatal(err)
	}

	const sampleRDF = `<?xml version="1.0" encoding="utf-8"?>
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:pgterms="http://www.gutenberg.org/2009/pgterms/">
  <pgterms:ebook rdf:about="ebooks/67138">
    <pgterms:marc520>"The Sun Also Rises" by Ernest Hemingway follows expatriates traveling from Paris to Pamplona. (This is an automatically generated summary.)</pgterms:marc520>
  </pgterms:ebook>
</rdf:RDF>`

	var rdfHits atomic.Int32
	svc.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/cache/epub/67138/pg67138.rdf":
				rdfHits.Add(1)
				return httpResp(http.StatusOK, "application/rdf+xml", []byte(sampleRDF)), nil
			case "/works/OL62979W.json":
				// Simulate Open Library timeout/503 -> Detail should still return Gutenberg marc520!
				return httpResp(http.StatusServiceUnavailable, "text/plain", []byte("slow")), nil
			case "/search.json":
				return httpResp(http.StatusOK, "application/json", []byte(`{
					"docs": [
						{"key": "/works/OL555W", "title": "Basic Economics", "author_name": ["Thomas Sowell"], "edition_count": 30, "language": ["eng"]}
					]
				}`)), nil
			case "/works/OL555W.json":
				return httpResp(http.StatusOK, "application/json", []byte(`{
					"key": "/works/OL555W",
					"title": "Basic Economics",
					"description": "A citizen's guide to the economy written in plain English."
				}`)), nil
			default:
				return httpResp(http.StatusNotFound, "text/plain", []byte("404")), nil
			}
		}),
	}

	// 1. Detail falls back cleanly to Gutenberg marc520 when Open Library fails, stripping auto-generated boilerplate
	detail, err := svc.Detail(context.Background(), discover.DetailQuery{
		OLWorkID:    "OL62979W",
		GutenbergID: 67138,
		Title:       "The Sun Also Rises",
		Author:      "Ernest Hemingway",
	}, nil, "admin", true)
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if !strings.Contains(detail.Description, "Paris to Pamplona") || strings.Contains(detail.Description, "automatically generated") {
		t.Fatalf("unexpected cleaned Gutenberg summary: %q", detail.Description)
	}

	// 2. Second summary fetch hits cache (0 extra HTTP calls)
	sum2, source2, err := svc.LookupSummary(context.Background(), "The Sun Also Rises", "Ernest Hemingway", "")
	if err != nil || source2 != "Project Gutenberg" || !strings.Contains(sum2, "Paris to Pamplona") || rdfHits.Load() != 1 {
		t.Fatalf("expected cached Gutenberg lookup summary: sum=%q src=%q hits=%d err=%v", sum2, source2, rdfHits.Load(), err)
	}

	// 3. Modern book with edition suffix + "Last, First" author matches Open Library cleanly
	sum3, source3, err := svc.LookupSummary(context.Background(), "Basic Economics 4th Ed", "Sowell, Thomas", "")
	if err != nil || source3 != "Open Library" || !strings.Contains(sum3, "plain English") {
		t.Fatalf("expected Open Library lookup summary: sum=%q src=%q err=%v", sum3, source3, err)
	}
}
