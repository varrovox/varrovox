package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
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
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
)

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func makeStubEPUBBytes() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("OEBPS/ch1.xhtml")
	_, _ = cw.Write([]byte(`<html xmlns="http://www.w3.org/1999/xhtml"><body><p>Test</p></body></html>`))
	_ = zw.Close()
	return buf.Bytes()
}

func setupDiscoverMultiUserServer(t *testing.T) (*api.Server, func()) {
	t.Helper()
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	cacheDir := filepath.Join(root, "cache")
	_ = os.MkdirAll(filepath.Join(booksDir, "demo"), 0o755)
	_ = os.MkdirAll(lexDir, 0o755)
	_ = os.WriteFile(filepath.Join(booksDir, "demo", "book.toml"), []byte("title = \"Pride and Prejudice\"\nauthor = \"Jane Austen\"\n"), 0o644)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		CacheDir:        cacheDir,
		AuthMode:        "proxy",
		ProxyUserHeader: "Cf-Access-Authenticated-User-Email",
		AdminUsers:      []string{"admin@family.test"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	_ = lib.SyncAll()

	hub := jobs.NewHub()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Cfg: cfg, Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	srv := api.New(cfg, database, lib, fw, jm, prepSvc, hub)

	// Seed local Gutenberg catalog with 1 book (#84 Frankenstein)
	if err := srv.Discover.Catalog.ReplaceCatalog(t.Context(), []db.GutenbergEntry{
		{
			GutenbergID: 84,
			Title:       "Frankenstein; Or, The Modern Prometheus",
			Author:      "Mary Shelley",
			Language:    "en",
			Subjects:    "Science fiction; Monsters",
			Bookshelves: "Gothic Fiction",
		},
	}, `"etag-1"`); err != nil {
		t.Fatal(err)
	}

	fakePNG := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0}, 64)...)
	stubEPUB := makeStubEPUBBytes()

	srv.Discover.HTTPClient = &http.Client{
		Transport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			mk := func(code int, ct string, b []byte) *http.Response {
				h := http.Header{}
				if ct != "" {
					h.Set("Content-Type", ct)
				}
				return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(bytes.NewReader(b))}
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/search.json"):
				return mk(http.StatusOK, "application/json", []byte(`{
					"docs": [
						{
							"key": "/works/OL450063W",
							"title": "Frankenstein",
							"author_name": ["Mary Shelley"],
							"first_publish_year": 1818,
							"cover_i": 55501
						},
						{
							"key": "/works/OL24280830W",
							"title": "Project Hail Mary",
							"author_name": ["Andy Weir"],
							"first_publish_year": 2021,
							"cover_i": 55502,
							"isbn": ["9780593135204"]
						}
					]
				}`)), nil
			case strings.HasSuffix(r.URL.Path, "/works/OL450063W.json"):
				return mk(http.StatusOK, "application/json", []byte(`{
					"key": "/works/OL450063W",
					"title": "Frankenstein",
					"description": "Victor Frankenstein creates a living creature."
				}`)), nil
			case r.URL.Path == "/b/id/55501-M.jpg":
				return mk(http.StatusOK, "image/png", fakePNG), nil
			case r.URL.Path == "/cache/epub/84/pg84-images-3.epub":
				return mk(http.StatusOK, "application/epub+zip", stubEPUB), nil
			case r.URL.Path == "/cache/epub/84/pg84.rdf":
				return mk(http.StatusOK, "application/rdf+xml", []byte(`<?xml version="1.0"?><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:pgterms="http://www.gutenberg.org/2009/pgterms/"><pgterms:ebook><pgterms:marc520>Mary Shelley's gothic masterpiece about creation and ambition. (This is an automatically generated summary.)</pgterms:marc520></pgterms:ebook></rdf:RDF>`)), nil
			default:
				return mk(http.StatusNotFound, "text/plain", []byte("404")), nil
			}
		}),
	}

	return srv, func() {
		srv.Discover.Close()
		jm.Close()
		database.Close()
	}
}

func asUser(method, target, email, body string) *http.Request {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Cf-Access-Authenticated-User-Email", email)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestDiscoverPermissionsRequestsAndAutoFulfill(t *testing.T) {
	srv, cleanup := setupDiscoverMultiUserServer(t)
	defer cleanup()
	h := srv.Handler()

	// 1. Admin creates a restricted kid account (shelf = "kids") -> default can_discover = false
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("PUT", "/api/users", "admin@family.test",
		`{"id":"kid@family.test","display_name":"Leo","role":"reader","allowed_tags":["kids"]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("create kid: %d %s", rec.Code, rec.Body.String())
	}
	var kidRow db.UserRow
	_ = json.Unmarshal(rec.Body.Bytes(), &kidRow)
	if kidRow.CanDiscover {
		t.Fatalf("expected restricted kid to default to can_discover=false, got %+v", kidRow)
	}

	// Kid is blocked from /api/discover/search and POST /api/requests
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("GET", "/api/discover/search?q=Frankenstein", "kid@family.test", ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for kid discover search, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/requests", "kid@family.test", `{"title":"Frankenstein"}`))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for kid create request, got %d", rec.Code)
	}

	// Admin explicitly enables discovery for kid -> now allowed!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("PUT", "/api/users", "admin@family.test",
		`{"id":"kid@family.test","display_name":"Leo","role":"reader","allowed_tags":["kids"],"can_discover":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("enable kid discover: %d %s", rec.Code, rec.Body.String())
	}
	// Updating display_name while omitting can_discover preserves the explicit override
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("PUT", "/api/users", "admin@family.test",
		`{"id":"kid@family.test","display_name":"Leo K","role":"reader","allowed_tags":["kids"]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("update kid name: %d %s", rec.Code, rec.Body.String())
	}
	var kidAfter db.UserRow
	_ = json.Unmarshal(rec.Body.Bytes(), &kidAfter)
	if !kidAfter.CanDiscover {
		t.Fatalf("expected omitted can_discover to preserve override=true, got %+v", kidAfter)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("GET", "/api/discover/search?q=Frankenstein", "kid@family.test", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after admin enables kid discovery, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Unrestricted family reader defaults to can_discover=true, searches, and requests Frankenstein
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("GET", "/api/discover/search?q=Frankenstein", "mom@family.test", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("mom discover search: %d %s", rec.Code, rec.Body.String())
	}
	var sRes discover.SearchResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &sRes)
	if len(sRes.Items) != 2 || sRes.Items[0].GutenbergID != 84 || !sRes.Items[0].HasFreeEPUB {
		t.Fatalf("unexpected discover search response: %+v", sRes)
	}

	// Cover proxy works via same-origin path with nosniff + private cache + image/png
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("GET", "/api/discover/cover/ol/55501?size=m", "mom@family.test", ""))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("cover proxy failed: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(rec.Header().Get("Cache-Control"), "private") {
		t.Fatalf("expected Cache-Control: private on authenticated cover proxy, got %q", rec.Header().Get("Cache-Control"))
	}

	// Reader cannot directly import from Gutenberg
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/discover/import", "mom@family.test", `{"gutenberg_id":84}`))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for reader discover import, got %d", rec.Code)
	}

	// Reader creates a request (arbitrary external cover_url is sanitized away!)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/requests", "mom@family.test", `{
		"title":"Frankenstein",
		"author":"Mary Shelley",
		"year":1818,
		"ol_work_id":"OL450063W",
		"gutenberg_id":84,
		"cover_url":"https://evil.example/tracker.png",
		"note":"For October!"
	}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("mom create request: %d %s", rec.Code, rec.Body.String())
	}
	var reqDTO struct {
		db.BookRequestRow
		Links []discover.ExternalLink `json:"links"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reqDTO)
	if reqDTO.CoverURL != "" {
		t.Fatalf("expected external cover_url to be sanitized to empty, got %q", reqDTO.CoverURL)
	}
	if len(reqDTO.Links) == 0 {
		t.Fatalf("expected outbound links attached to request DTO")
	}

	// Another reader cannot see or delete mom's request
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("GET", "/api/requests", "kid@family.test", ""))
	var kidReqs struct{ Requests []db.BookRequestRow }
	_ = json.Unmarshal(rec.Body.Bytes(), &kidReqs)
	if len(kidReqs.Requests) != 0 {
		t.Fatalf("kid should not see mom's requests: %+v", kidReqs.Requests)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("DELETE", "/api/requests/"+reqDTO.ID, "kid@family.test", ""))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 (no oracle) when kid tries to delete mom's request, got %d", rec.Code)
	}

	// Admin sees pending_requests_count == 1 in /api/meta
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("GET", "/api/meta", "admin@family.test", ""))
	var metaRes struct {
		DiscoverEnabled      bool `json:"discover_enabled"`
		PendingRequestsCount int  `json:"pending_requests_count"`
		GutenbergCount       int  `json:"gutenberg_catalog_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &metaRes)
	if !metaRes.DiscoverEnabled || metaRes.PendingRequestsCount != 1 || metaRes.GutenbergCount != 1 {
		t.Fatalf("unexpected admin /api/meta: %+v", metaRes)
	}

	// 3. Admin triggers 1-click Gutenberg import -> job completes -> request auto-fulfills!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/discover/import", "admin@family.test", `{
		"gutenberg_id":84,
		"title":"Frankenstein",
		"author":"Mary Shelley",
		"request_id":"`+reqDTO.ID+`"
	}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("admin discover import: %d %s", rec.Code, rec.Body.String())
	}

	// Wait briefly for fakeWorker extract job to complete and fulfill the request
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r, _ := srv.DB.GetBookRequest(reqDTO.ID)
		if r != nil && r.Status == "fulfilled" && r.BookSlug == "demo" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	updated, err := srv.DB.GetBookRequest(reqDTO.ID)
	if err != nil || updated == nil || updated.Status != "fulfilled" || updated.BookSlug != "demo" {
		t.Fatalf("expected request auto-fulfilled with slug 'demo', got %+v (err=%v)", updated, err)
	}

	// 4. Upload EPUB with explicit request_id also auto-fulfills a modern book request
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/requests", "mom@family.test", `{
		"title":"Project Hail Mary",
		"author":"Andy Weir",
		"year":2021,
		"cover_url":"/api/discover/cover/ol/55502?size=m"
	}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create modern request: %d %s", rec.Code, rec.Body.String())
	}
	var req2 db.BookRequestRow
	_ = json.Unmarshal(rec.Body.Bytes(), &req2)
	if req2.CoverURL != "/api/discover/cover/ol/55502?size=m" {
		t.Fatalf("expected valid relative cover_url preserved, got %q", req2.CoverURL)
	}

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("request_id", req2.ID)
	fw, _ := mw.CreateFormFile("file", "hail-mary.epub")
	_, _ = fw.Write(makeStubEPUBBytes())
	_ = mw.Close()

	upReq := httptest.NewRequest("POST", "/api/books/import", &mp)
	upReq.RemoteAddr = "127.0.0.1:43210"
	upReq.Header.Set("Cf-Access-Authenticated-User-Email", "admin@family.test")
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, upReq)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload EPUB with request_id: %d %s", rec.Code, rec.Body.String())
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r, _ := srv.DB.GetBookRequest(req2.ID)
		if r != nil && r.Status == "fulfilled" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	updated2, _ := srv.DB.GetBookRequest(req2.ID)
	if updated2 == nil || updated2.Status != "fulfilled" {
		t.Fatalf("expected upload with request_id to auto-fulfill, got %+v", updated2)
	}

	// 5. Restricted kid request does NOT auto-fulfill for an untagged book until admin tags it "kids"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/requests", "kid@family.test", `{
		"title":"Pride and Prejudice",
		"author":"Jane Austen"
	}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("kid create request: %d %s", rec.Code, rec.Body.String())
	}
	var kidReq db.BookRequestRow
	_ = json.Unmarshal(rec.Body.Bytes(), &kidReq)

	// Rescan while book "demo" has no "kids" tag -> kid's request remains pending
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/books/sync", "admin@family.test", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("sync books: %d %s", rec.Code, rec.Body.String())
	}
	if cur, _ := srv.DB.GetBookRequest(kidReq.ID); cur == nil || cur.Status != "pending" {
		t.Fatalf("expected restricted kid's request to remain pending before tagging, got %+v", cur)
	}

	// Admin tags "demo" with "kids" -> kid's request auto-fulfills!
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("PATCH", "/api/books/demo/config", "admin@family.test", `{"tags":["kids"]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch book tags: %d %s", rec.Code, rec.Body.String())
	}
	if cur, _ := srv.DB.GetBookRequest(kidReq.ID); cur == nil || cur.Status != "fulfilled" || cur.BookSlug != "demo" {
		t.Fatalf("expected kid's request to auto-fulfill once tagged 'kids', got %+v", cur)
	}

	// 6. Gutenberg import auto-populated book.toml description from pg84.rdf marc520!
	demoDetail, err := srv.Lib.GetBookDetail("demo")
	if err != nil || !strings.Contains(demoDetail.Config.Description, "gothic masterpiece") {
		t.Fatalf("expected Gutenberg import to auto-populate book.toml description, got %+v (err=%v)", demoDetail, err)
	}

	// 7. POST /api/books/{slug}/fetch-summary is admin-only and populates empty descriptions on existing books
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/books/demo/fetch-summary", "mom@family.test", ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for reader fetch-summary, got %d", rec.Code)
	}
	// Clear description and re-fetch via /fetch-summary (matches Gutenberg #84 after changing title)
	emptyDesc := ""
	_, _ = srv.Lib.UpdateBookConfig("demo", library.BookConfigPatch{
		Title:       ptrStr("Frankenstein"),
		Author:      ptrStr("Mary Shelley"),
		Description: &emptyDesc,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, asUser("POST", "/api/books/demo/fetch-summary", "admin@family.test", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin fetch-summary: %d %s", rec.Code, rec.Body.String())
	}
	var fsRes struct {
		Detail library.BookDetail `json:"detail"`
		Source string             `json:"source"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &fsRes)
	if fsRes.Source != "Project Gutenberg" || !strings.Contains(fsRes.Detail.Config.Description, "gothic masterpiece") {
		t.Fatalf("unexpected fetch-summary result: %+v", fsRes)
	}
}

func ptrStr(s string) *string { return &s }

func TestDiscoverImportBlocksDuplicateActiveImport(t *testing.T) {
	srv, cleanup := setupDiscoverMultiUserServer(t)
	defer cleanup()
	h := srv.Handler()

	// 1. In-flight download blocks concurrent duplicate POST /api/discover/import with 409 Conflict
	downloadStarted := make(chan struct{})
	releaseDownload := make(chan struct{})
	origTransport := srv.Discover.HTTPClient.Transport
	srv.Discover.HTTPClient = &http.Client{
		Transport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/cache/epub/84/pg84-images-3.epub" {
				select {
				case <-downloadStarted:
				default:
					close(downloadStarted)
				}
				<-releaseDownload
			}
			return origTransport.RoundTrip(r)
		}),
	}

	firstDone := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, asUser("POST", "/api/discover/import", "admin@family.test", `{"gutenberg_id":84,"title":"Frankenstein"}`))
		firstDone <- rec.Code
	}()

	<-downloadStarted
	dupRec := httptest.NewRecorder()
	h.ServeHTTP(dupRec, asUser("POST", "/api/discover/import", "admin@family.test", `{"gutenberg_id":84,"title":"Frankenstein"}`))
	if dupRec.Code != http.StatusConflict {
		close(releaseDownload)
		t.Fatalf("expected 409 Conflict while download is in-flight, got %d: %s", dupRec.Code, dupRec.Body.String())
	}

	close(releaseDownload)
	if code := <-firstDone; code != http.StatusAccepted {
		t.Fatalf("expected first import to succeed with 202, got %d", code)
	}

	// Wait for the first extract job to finish before testing queued/running DB guard
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		j, _ := srv.DB.FindActiveGutenbergExtractJob(84)
		if j == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 2. An active running extract job in SQLite blocks duplicate import with 409 Conflict
	activeJob := db.JobRow{
		ID:         "job-active-gt-84",
		Kind:       "extract",
		Status:     "running",
		ParamsJSON: `{"gutenberg_id":84,"source_title":"Frankenstein"}`,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if err := srv.DB.CreateJob(activeJob); err != nil {
		t.Fatalf("create active job: %v", err)
	}
	dupRec2 := httptest.NewRecorder()
	h.ServeHTTP(dupRec2, asUser("POST", "/api/discover/import", "admin@family.test", `{"gutenberg_id":84,"title":"Frankenstein"}`))
	if dupRec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict while extract job is running, got %d: %s", dupRec2.Code, dupRec2.Body.String())
	}

	// 3. Once the job fails, re-importing is allowed again
	activeJob.Status = "failed"
	if err := srv.DB.UpdateJob(activeJob); err != nil {
		t.Fatalf("fail job: %v", err)
	}
	retryRec := httptest.NewRecorder()
	h.ServeHTTP(retryRec, asUser("POST", "/api/discover/import", "admin@family.test", `{"gutenberg_id":84,"title":"Frankenstein"}`))
	if retryRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 after failed job, got %d: %s", retryRec.Code, retryRec.Body.String())
	}
}
