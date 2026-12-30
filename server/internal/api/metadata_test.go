package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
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
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeTestJPEG() []byte {
	buf := make([]byte, 1024)
	copy(buf, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01})
	buf[len(buf)-2] = 0xFF
	buf[len(buf)-1] = 0xD9
	return buf
}

func setupMetadataTestServer(t *testing.T) (*api.Server, *db.DB, string) {
	t.Helper()
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	cfg := config.Config{
		BooksDir:       booksDir,
		CacheDir:       cacheDir,
		AuthMode:        "proxy",
		ProxyUserHeader: "X-User",
		AdminUsers:      []string{"admin@test"},
		TrustedProxies:  []string{"192.0.2.0/24"},
	}
	lib := &library.Service{BooksDir: booksDir, CacheDir: cacheDir, DB: database}
	hub := events.NewHub()
	t.Cleanup(hub.Close)
	w := &fakeWorker{}
	p := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, w, p, hub)
	t.Cleanup(func() { jm.Close() })

	srv := api.New(cfg, database, lib, w, nil, jm, p, hub)
	t.Cleanup(srv.Close)
	jpeg := makeTestJPEG()
	srv.Discover.HTTPClient = &http.Client{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.audible.com"):
				q := strings.ToLower(r.URL.Query().Get("keywords"))
				if strings.Contains(q, "dragon") {
					return &http.Response{
						StatusCode: 200,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body: io.NopCloser(strings.NewReader(`{"products":[{
							"asin":"B002V8L67S",
							"title":"A Hero's Guide to Deadly Dragons",
							"authors":[{"name":"Cressida Cowell"}],
							"narrators":[{"name":"David Tennant"}],
							"series":[{"title":"How to Train Your Dragon","sequence":"6"}],
							"release_date":"2008-05-01",
							"product_images":{"1000":"https://m.media-amazon.com/images/I/dragon._SL1000_.jpg"},
							"merchandising_summary":"Hiccup's daring quest."
						}]}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(strings.NewReader(`{"products":[{
						"asin":"B0764LBS4B",
						"title":"Horus Rising",
						"authors":[{"name":"Dan Abnett"}],
						"narrators":[{"name":"Toby Longworth"}],
						"series":[{"title":"The Horus Heresy","sequence":"1"}],
						"release_date":"2017-01-01",
						"product_images":{"1000":"https://m.media-amazon.com/images/I/horus._SL1000_.jpg"},
						"merchandising_summary":"Short blurb."
					}]}`)),
				}, nil
			case strings.Contains(r.URL.Host, "api.audnex.us"):
				if strings.Contains(r.URL.Path, "B002V8L67S") {
					return &http.Response{
						StatusCode: 200,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"asin":"B002V8L67S","title":"A Hero's Guide to Deadly Dragons","copyright":2008,"isbn":"9780316085274","summary":"<p>Full dragon adventure.</p>"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"asin":"B0764LBS4B","title":"Horus Rising","copyright":2006,"isbn":"9781782514602","summary":"<p>Full 31st millennium synopsis.</p>"}`)),
				}, nil
			case strings.Contains(r.URL.Host, "m.media-amazon.com") || strings.Contains(r.URL.Host, "covers.example.org"):
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
					Body:       io.NopCloser(bytes.NewReader(jpeg)),
				}, nil
			default:
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"results":[],"docs":[]}`)),
				}, nil
			}
		}),
	}
	return srv, database, booksDir
}

func reqAs(method, path string, body io.Reader, user string) *http.Request {
	r := httptest.NewRequest(method, path, body)
	r.RemoteAddr = "192.0.2.10:12345"
	if user != "" {
		r.Header.Set("X-User", user)
	}
	return r
}

func TestMetadataSearchApplyCoverUploadAndBulkEnrich(t *testing.T) {
	srv, database, booksDir := setupMetadataTestServer(t)
	h := srv.Handler()

	// Seed external audiobooks (no local books/<slug>/ directory!)
	for _, b := range []db.BookRow{
		{Slug: "horus-rising", Title: "Horus Rising", Origin: "external", AudioSource: "imported", HasEPUB: false},
		{Slug: "deadly-dragons", Title: "A Hero's Guide to Deadly Dragons", Author: "David Tennant", Origin: "external", AudioSource: "imported", HasEPUB: false},
		{Slug: "radio-episode", Title: "Late Night Radio Show 9/23/2023", Author: "Radio Archive", Origin: "external", AudioSource: "imported", HasEPUB: false},
	} {
		if err := database.UpsertBook(b); err != nil {
			t.Fatalf("UpsertBook %s: %v", b.Slug, err)
		}
	}

	// 1. Reader forbidden on metadata search & enrich
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/horus-rising/metadata/search", nil, "kid@test"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rec.Code)
	}

	// 2. Admin search returns Audible candidate with proxied preview_url
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/horus-rising/metadata/search?provider=audible", nil, "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("metadata search failed: %d %s", rec.Code, rec.Body.String())
	}
	var searchRes struct {
		Candidates []model.MetadataCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &searchRes); err != nil || len(searchRes.Candidates) == 0 {
		t.Fatalf("expected candidates, got err=%v body=%s", err, rec.Body.String())
	}
	cand := searchRes.Candidates[0]
	if cand.Author != "Dan Abnett" || cand.Narrator != "Toby Longworth" {
		t.Fatalf("unexpected candidate: %+v", cand)
	}

	// 3. Preview cover endpoint allows allowlisted CDN and blocks evil host
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", cand.PreviewURL, nil, "admin@test"))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("expected 200 image/jpeg from preview-cover, got %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/metadata/preview-cover?url=https://evil.example/a.jpg", nil, "admin@test"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed preview host, got %d", rec.Code)
	}

	// 4. Candidate detail enrichment fetches Audnexus copyright year & synopsis
	candJSON, _ := json.Marshal(cand)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("POST", "/api/metadata/candidate-detail", bytes.NewReader(candJSON), "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("candidate-detail failed: %d %s", rec.Code, rec.Body.String())
	}
	var detRes struct {
		Candidate model.MetadataCandidate `json:"candidate"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detRes)
	if detRes.Candidate.Year != 2006 || detRes.Candidate.ISBN != "9781782514602" {
		t.Fatalf("expected Audnexus enrichment, got %+v", detRes.Candidate)
	}

	// 5. Apply metadata + cover to external book without creating empty books/<slug>/ directory
	applyBody := `{"author":"Dan Abnett","narrator":"Toby Longworth","series":"The Horus Heresy","series_index":1,"year":2006,"isbn":"9781782514602","description":"Full 31st millennium synopsis.","cover_url":"https://m.media-amazon.com/images/I/horus._SL1000_.jpg"}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("POST", "/api/books/horus-rising/metadata/apply", strings.NewReader(applyBody), "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("metadata apply failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(booksDir, "horus-rising")); !os.IsNotExist(err) {
		t.Fatalf("expected no sidecar books/horus-rising directory for external book metadata apply")
	}
	// Cover now served cleanly from /api/books/horus-rising/cover (unversioned revalidates, versioned is immutable)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/horus-rising/cover", nil, "admin@test"))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-cache" || rec.Header().Get("ETag") == "" {
		t.Fatalf("expected 200 cover with private, no-cache and ETag, got %d cc=%q etag=%q", rec.Code, rec.Header().Get("Cache-Control"), rec.Header().Get("ETag"))
	}

	// 6. Custom multipart cover upload + bad non-image rejection
	var mb bytes.Buffer
	mw := multipart.NewWriter(&mb)
	fw, _ := mw.CreateFormFile("file", "custom.jpg")
	_, _ = fw.Write(makeTestJPEG())
	_ = mw.Close()
	upReq := reqAs("POST", "/api/books/radio-episode/cover", &mb, "admin@test")
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, upReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("custom cover upload failed: %d %s", rec.Code, rec.Body.String())
	}
	// Reject non-image upload
	var badMB bytes.Buffer
	badMW := multipart.NewWriter(&badMB)
	bfw, _ := badMW.CreateFormFile("file", "evil.svg")
	_, _ = bfw.Write([]byte("<svg><script>alert(1)</script></svg>"))
	_ = badMW.Close()
	badReq := reqAs("POST", "/api/books/radio-episode/cover", &badMB, "admin@test")
	badReq.Header.Set("Content-Type", badMW.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for SVG upload, got %d", rec.Code)
	}

	// 7. Stats endpoint reports accurate counts before bulk enrich
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/metadata/stats", nil, "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("stats failed: %d", rec.Code)
	}
	var st model.MetadataStats
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st.TotalBooks != 3 || st.MissingCover != 1 {
		t.Fatalf("expected 3 total, 1 missing cover (deadly-dragons), got %+v", st)
	}

	// 8. Background bulk enrich job fixes deadly-dragons (author->narrator swap + cover + series) and skips radio-episode
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("POST", "/api/metadata/enrich", strings.NewReader(`{"scope":"missing_any"}`), "admin@test"))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for enrich job, got %d %s", rec.Code, rec.Body.String())
	}
	var job db.JobRow
	_ = json.Unmarshal(rec.Body.Bytes(), &job)
	waitForJobStatus(t, database, job.ID, "done")

	dd, _ := database.GetBook("deadly-dragons")
	if dd == nil || dd.Author != "Cressida Cowell" || dd.Narrator != "David Tennant" || dd.CoverPath == "" || dd.Series != "How to Train Your Dragon" || dd.SeriesIndex != 6 {
		t.Fatalf("expected deadly-dragons enriched cleanly, got %+v", dd)
	}
	re, _ := database.GetBook("radio-episode")
	if re == nil || re.Author != "Radio Archive" {
		t.Fatalf("expected radio-episode untouched, got %+v", re)
	}
}

func TestSeriesSyncOrderAndYearSaveLock(t *testing.T) {
	srv, database, _ := setupMetadataTestServer(t)
	srv.Discover.HTTPClient = &http.Client{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			q := strings.ToLower(r.URL.Query().Get("keywords") + " " + r.URL.Query().Get("q"))
			switch {
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "redwall"):
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"products":[{"asin":"B0BM1MPRXD","title":"Redwall","authors":[{"name":"Brian Jacques"}],"series":[{"title":"Redwall","sequence":"1"}],"release_date":"2022-12-06"}]}`)),
				}, nil
			case strings.Contains(r.URL.Host, "api.audible.com") && strings.Contains(q, "brocktree"):
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"products":[{"asin":"B0BDSJWFNF","title":"Lord Brocktree","authors":[{"name":"Brian Jacques"}],"series":[{"title":"Redwall","sequence":"13"}],"release_date":"2022-12-01"}]}`)),
				}, nil
			case strings.Contains(r.URL.Host, "openlibrary.org") && strings.Contains(q, "redwall"):
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"docs":[{"key":"/works/OL1W","title":"Redwall","author_name":["Brian Jacques"],"first_publish_year":1986}]}`)),
				}, nil
			case strings.Contains(r.URL.Host, "openlibrary.org") && strings.Contains(q, "brocktree"):
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"docs":[{"key":"/works/OL2W","title":"Lord Brocktree","author_name":["Brian Jacques"],"first_publish_year":2000}]}`)),
				}, nil
			default:
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"products":[],"docs":[]}`)),
				}, nil
			}
		}),
	}
	h := srv.Handler()

	for _, b := range []db.BookRow{
		{Slug: "lord-brocktree", Title: "Lord Brocktree", Author: "Brian Jacques", Series: "Redwall", SeriesIndex: 1, Year: 2000, Origin: "external", HasEPUB: true},
		{Slug: "redwall", Title: "Redwall", Author: "Brian Jacques", Series: "Redwall", SeriesIndex: 9, Year: 2025, Origin: "external", HasEPUB: true},
	} {
		if err := database.UpsertBook(b); err != nil {
			t.Fatalf("UpsertBook %s: %v", b.Slug, err)
		}
	}

	// Non-admin reader is forbidden
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("POST", "/api/series/redwall/sync-order", nil, "reader@test"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for reader sync-order, got %d", rec.Code)
	}

	// Admin gets non-destructive preview
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("POST", "/api/series/redwall/sync-order", nil, "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for sync-order, got %d %s", rec.Code, rec.Body.String())
	}
	var prev model.SeriesOrderPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if prev.ChangedSeqCount != 2 || prev.ChangedYearCount != 1 || len(prev.Items) != 2 {
		t.Fatalf("unexpected preview: %+v", prev)
	}
	if prev.Items[0].BookSlug != "redwall" || prev.Items[0].SuggestedSequence != 1 || prev.Items[0].SuggestedYear != 1986 {
		t.Fatalf("expected Redwall first (#1, 1986), got %+v", prev.Items[0])
	}
	// DB must NOT have been mutated by preview
	rwBefore, _ := database.GetBook("redwall")
	if rwBefore.SeriesIndex != 9 || rwBefore.Year != 2025 {
		t.Fatalf("sync-order preview should not mutate DB, got seq=%v yr=%d", rwBefore.SeriesIndex, rwBefore.Year)
	}

	// Applying via PUT /api/series/redwall/books persists sequences + years and locks both fields
	payload := `{"replace_all":true,"books":[{"book_slug":"redwall","sequence":1,"year":1986},{"book_slug":"lord-brocktree","sequence":13,"year":2000}]}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("PUT", "/api/series/redwall/books", strings.NewReader(payload), "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for set series books, got %d %s", rec.Code, rec.Body.String())
	}
	rwAfter, _ := database.GetBook("redwall")
	if rwAfter.SeriesIndex != 1 || rwAfter.Year != 1986 || !db.HasLockedField(rwAfter.LockedFields, "series") || !db.HasLockedField(rwAfter.LockedFields, "year") {
		t.Fatalf("expected Redwall updated to #1 / 1986 with locked series & year, got %+v", rwAfter)
	}
	lbAfter, _ := database.GetBook("lord-brocktree")
	if lbAfter.SeriesIndex != 13 || lbAfter.Year != 2000 {
		t.Fatalf("expected Lord Brocktree updated to #13 / 2000, got %+v", lbAfter)
	}
}

func TestCoverCachingAndVersionStability(t *testing.T) {
	srv, database, booksDir := setupMetadataTestServer(t)
	h := srv.Handler()

	// Create a managed book on disk with book.toml + cover.jpg
	slug := "dune-managed"
	bookDir := filepath.Join(booksDir, slug)
	if err := os.MkdirAll(bookDir, 0o755); err != nil {
		t.Fatalf("mkdir book: %v", err)
	}
	coverPath := filepath.Join(bookDir, "cover.jpg")
	if err := os.WriteFile(coverPath, makeTestJPEG(), 0o644); err != nil {
		t.Fatalf("write cover: %v", err)
	}
	tomlBody := "title = \"Dune\"\nauthor = \"Frank Herbert\"\ncover = \"cover.jpg\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n"
	if err := os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBody), 0o644); err != nil {
		t.Fatalf("write book.toml: %v", err)
	}

	synced, err := srv.Lib.SyncBook(slug)
	if err != nil {
		t.Fatalf("SyncBook: %v", err)
	}
	if synced.UpdatedAt == "" {
		t.Fatal("expected SyncBook to populate UpdatedAt")
	}

	// Backdate updated_at and cover mtime so any accidental bump on read is immediately detectable.
	oldTS := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	oldTStr := oldTS.Format(time.RFC3339)
	if err := os.Chtimes(coverPath, oldTS, oldTS); err != nil {
		t.Fatalf("chtimes cover: %v", err)
	}
	stored, err := database.GetBook(slug)
	if err != nil || stored == nil {
		t.Fatalf("GetBook: %v", err)
	}
	stored.UpdatedAt = oldTStr
	if err := database.UpsertBook(*stored); err != nil {
		t.Fatalf("UpsertBook backdated: %v", err)
	}

	// 1. Viewing the book via GET /api/books/{slug} must NOT mutate updated_at and must return it.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/"+slug, nil, "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET book detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail library.BookDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Summary.UpdatedAt != oldTStr {
		t.Fatalf("expected GET book detail to preserve updated_at=%q, got %q", oldTStr, detail.Summary.UpdatedAt)
	}
	afterRead, _ := database.GetBook(slug)
	if afterRead == nil || afterRead.UpdatedAt != oldTStr {
		t.Fatalf("expected DB updated_at preserved across read, got %+v", afterRead)
	}

	// 2. Versioned cover request matching updated_at|basename returns private immutable caching + ETag.
	vParam := url.QueryEscape(oldTStr + "|" + path.Base(detail.Summary.CoverPath))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/"+slug+"/cover?v="+vParam, nil, "admin@test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET versioned cover: %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Fatalf("expected immutable private Cache-Control for matching v, got %q", cc)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on cover response")
	}

	// 3. Conditional request with matching ETag returns 304 Not Modified.
	condReq := reqAs("GET", "/api/books/"+slug+"/cover", nil, "admin@test")
	condReq.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, condReq)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified for matching ETag, got %d", rec.Code)
	}

	// 4. Stale version falls back to private, no-cache.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/"+slug+"/cover?v=stale", nil, "admin@test"))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("expected 200 private, no-cache for stale v, got %d cc=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// 5. Replacing cover.jpg on disk with a newer mtime + SyncBook advances updated_at so old v becomes stale.
	newMtime := time.Now().UTC().Truncate(time.Second)
	if err := os.Chtimes(coverPath, newMtime, newMtime); err != nil {
		t.Fatalf("chtimes cover newer: %v", err)
	}
	resynced, err := srv.Lib.SyncBook(slug)
	if err != nil {
		t.Fatalf("SyncBook after cover mtime bump: %v", err)
	}
	if resynced.UpdatedAt == oldTStr {
		t.Fatalf("expected SyncBook to bump updated_at after cover file modification, still %q", resynced.UpdatedAt)
	}

	// 6. Two custom cover uploads in the same second produce distinct cover_path versions.
	uploadCover := func(payload []byte) library.BookDetail {
		var mb bytes.Buffer
		mw := multipart.NewWriter(&mb)
		fw, _ := mw.CreateFormFile("file", "custom.jpg")
		_, _ = fw.Write(payload)
		_ = mw.Close()
		upReq := reqAs("POST", "/api/books/"+slug+"/cover", &mb, "admin@test")
		upReq.Header.Set("Content-Type", mw.FormDataContentType())
		upRec := httptest.NewRecorder()
		h.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusOK {
			t.Fatalf("upload cover failed: %d %s", upRec.Code, upRec.Body.String())
		}
		var out library.BookDetail
		if err := json.Unmarshal(upRec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode upload response: %v", err)
		}
		return out
	}

	imgA := makeTestJPEG()
	imgA[100] = 0x11
	detA := uploadCover(imgA)
	imgB := makeTestJPEG()
	imgB[100] = 0x22
	detB := uploadCover(imgB)
	if detA.Summary.CoverPath == detB.Summary.CoverPath {
		t.Fatalf("expected distinct content-hashed cover paths, both %q", detA.Summary.CoverPath)
	}
	oldVer := url.QueryEscape(detA.Summary.UpdatedAt + "|" + path.Base(detA.Summary.CoverPath))
	newVer := url.QueryEscape(detB.Summary.UpdatedAt + "|" + path.Base(detB.Summary.CoverPath))
	if oldVer == newVer {
		t.Fatalf("expected distinct cover cache versions across same-second uploads, both %q", oldVer)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/"+slug+"/cover?v="+oldVer, nil, "admin@test"))
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("expected previous cover version to fall back to private, no-cache, got %q", cc)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqAs("GET", "/api/books/"+slug+"/cover?v="+newVer, nil, "admin@test"))
	if cc := rec.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Fatalf("expected latest cover version to be immutable, got %q", cc)
	}
}

func TestDiscoverDisabledBlocksOutboundMetadataEndpoints(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		BooksDir:         booksDir,
		CacheDir:         cacheDir,
		AuthMode:         "proxy",
		ProxyUserHeader:  "X-User",
		AdminUsers:       []string{"admin@test"},
		TrustedProxies:   []string{"192.0.2.0/24"},
		DiscoverDisabled: true,
	}
	lib := &library.Service{BooksDir: booksDir, CacheDir: cacheDir, DB: database}
	hub := events.NewHub()
	defer hub.Close()
	w := &fakeWorker{}
	p := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, w, p, hub)
	defer jm.Close()
	srv := api.New(cfg, database, lib, w, nil, jm, p, hub)
	defer srv.Close()
	h := srv.Handler()

	slug := "offline-book"
	_ = os.MkdirAll(filepath.Join(booksDir, slug), 0o755)
	_ = os.WriteFile(filepath.Join(booksDir, slug, "book.toml"), []byte("title = \"Offline Book\"\nauthor = \"A\"\nvoice = \"bm_lewis\"\nlang = \"b\"\n"), 0o644)
	if _, err := lib.SyncBook(slug); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateSeries("Offline Series", ""); err != nil {
		t.Fatal(err)
	}

	reqAs := func(method, target string, body io.Reader) *http.Request {
		r := httptest.NewRequest(method, target, body)
		r.RemoteAddr = "192.0.2.10:1234"
		r.Header.Set("X-User", "admin@test")
		return r
	}

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/api/books/" + slug + "/metadata/search?q=test", ""},
		{"POST", "/api/metadata/candidate-detail", `{"source":"audible","asin":"B000000001"}`},
		{"GET", "/api/metadata/preview-cover?url=https://covers.openlibrary.org/b/id/1-L.jpg", ""},
		{"POST", "/api/books/" + slug + "/metadata/apply", `{"cover_url":"https://covers.openlibrary.org/b/id/1-L.jpg"}`},
		{"POST", "/api/books/" + slug + "/cover", `{"url":"https://example.com/cover.jpg"}`},
		{"POST", "/api/metadata/enrich", `{"scope":"missing_any"}`},
		{"POST", "/api/series/offline-series/sync-order", `{}`},
	}
	for _, tc := range cases {
		var body io.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		rec := httptest.NewRecorder()
		r := reqAs(tc.method, tc.path, body)
		if tc.body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s with DiscoverDisabled=true: expected 404, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Local multipart cover upload must still succeed when DiscoverDisabled=true.
	var mb bytes.Buffer
	mw := multipart.NewWriter(&mb)
	fw, _ := mw.CreateFormFile("file", "local.jpg")
	_, _ = fw.Write(makeTestJPEG())
	_ = mw.Close()
	upReq := reqAs("POST", "/api/books/"+slug+"/cover", &mb)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, upReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected local multipart cover upload to succeed when DiscoverDisabled=true, got %d %s", rec.Code, rec.Body.String())
	}
}
