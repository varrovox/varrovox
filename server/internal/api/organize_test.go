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

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/scanner"
)

func newOrgTestServer(t *testing.T, authMode string) (*api.Server, *db.DB, string) {
	t.Helper()
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)

	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	cfg := config.Config{
		BooksDir:        booksDir,
		CacheDir:        cacheDir,
		LexiconsDir:     lexDir,
		AuthMode:        authMode,
		ProxyUserHeader: "X-Remote-User",
		TrustedProxies:  []string{"192.0.2.0/24"},
		AdminUsers:      []string{"admin@example.com"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, CacheDir: cacheDir, DB: database}
	hub := events.NewHub()
	t.Cleanup(hub.Close)
	w := &fakeWorker{}
	p := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, w, p, hub)
	t.Cleanup(func() { jm.Close() })
	srv := api.New(cfg, database, lib, w, nil, jm, p, hub)
	t.Cleanup(srv.Close)
	srv.SetScanner(scanner.NewService(database, booksDir, cacheDir, hub, 0))
	return srv, database, booksDir
}

func doOrgReq(t *testing.T, h http.Handler, method, path, userEmail string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if userEmail != "" {
		req.Header.Set("X-Remote-User", userEmail)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOrganizeAPIsMultiUserAndOPDS(t *testing.T) {
	srv, database, booksDir := newOrgTestServer(t, "proxy")
	h := srv.Handler()

	// Seed users: admin + restricted kid reader
	if err := database.UpsertUser(db.UserRow{ID: "admin@example.com", DisplayName: "Admin", Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertUser(db.UserRow{ID: "kid@example.com", DisplayName: "Kid", Role: "reader", AllowedTags: []string{"kids"}}); err != nil {
		t.Fatal(err)
	}

	// Seed external books across Horus Heresy (adult) and A to Z Mysteries (kids)
	seed := []db.BookRow{
		{Slug: "horus-rising", Title: "Horus Rising", Author: "Dan Abnett", Series: "The Horus Heresy", SeriesIndex: 1, Origin: "external", HasEPUB: true, EpubExtracted: false, Tags: []string{"scifi"}},
		{Slug: "false-gods", Title: "False Gods", Author: "Graham McNeill", Series: "The Horus Heresy", SeriesIndex: 2, Origin: "external", HasEPUB: true, EpubExtracted: false, Tags: []string{"scifi"}},
		{Slug: "galaxy-in-flames", Title: "Galaxy in Flames", Author: "Ben Counter", Series: "The Horus Heresy", SeriesIndex: 3, Origin: "external", HasEPUB: false, AudioSource: "imported", Tags: []string{"scifi"}},
		{Slug: "absent-author", Title: "The Absent Author", Author: "Ron Roy", Series: "A to Z Mysteries", SeriesIndex: 1, Origin: "external", HasEPUB: true, EpubExtracted: false, Tags: []string{"kids"}},
		{Slug: "bald-bandit", Title: "The Bald Bandit", Author: "Ron Roy", Series: "A to Z Mysteries", SeriesIndex: 2, Origin: "external", HasEPUB: true, EpubExtracted: false, Tags: []string{"kids"}},
	}
	for _, b := range seed {
		if err := database.UpsertBook(b); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Admin sees both series; Kid ONLY sees A to Z Mysteries!
	rec := doOrgReq(t, h, http.MethodGet, "/api/series", "admin@example.com", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/series admin: %d %s", rec.Code, rec.Body.String())
	}
	var adminSeries struct{ Series []model.SeriesSummary `json:"series"` }
	_ = json.Unmarshal(rec.Body.Bytes(), &adminSeries)
	if len(adminSeries.Series) != 2 {
		t.Fatalf("expected 2 series for admin, got %d", len(adminSeries.Series))
	}

	rec = doOrgReq(t, h, http.MethodGet, "/api/series", "kid@example.com", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/series kid: %d %s", rec.Code, rec.Body.String())
	}
	var kidSeries struct{ Series []model.SeriesSummary `json:"series"` }
	_ = json.Unmarshal(rec.Body.Bytes(), &kidSeries)
	if len(kidSeries.Series) != 1 || kidSeries.Series[0].Slug != "a-to-z-mysteries" {
		t.Fatalf("kid saw restricted series: %+v", kidSeries.Series)
	}
	// Kid direct access to adult series must 404!
	rec = doOrgReq(t, h, http.MethodGet, "/api/series/the-horus-heresy", "kid@example.com", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for kid on adult series, got %d", rec.Code)
	}

	// 2. BookDetail includes series_nav with prev/next in sequence order
	rec = doOrgReq(t, h, http.MethodGet, "/api/books/false-gods", "admin@example.com", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/books/false-gods: %d %s", rec.Code, rec.Body.String())
	}
	var bd library.BookDetail
	_ = json.Unmarshal(rec.Body.Bytes(), &bd)
	if bd.SeriesNav == nil || bd.SeriesNav.Position != 2 || bd.SeriesNav.Total != 3 ||
		bd.SeriesNav.PrevBook == nil || bd.SeriesNav.PrevBook.Slug != "horus-rising" ||
		bd.SeriesNav.NextBook == nil || bd.SeriesNav.NextBook.Slug != "galaxy-in-flames" {
		t.Fatalf("unexpected series_nav: %+v", bd.SeriesNav)
	}

	// 3. Editing metadata on an unenriched external book MUST NOT create books/<slug>/ sidecar folder on disk!
	rec = doOrgReq(t, h, http.MethodPatch, "/api/books/horus-rising/config", "admin@example.com", map[string]any{
		"series":       "The Horus Heresy",
		"series_index": 1.5,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH config external: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(booksDir, "horus-rising")); !os.IsNotExist(err) {
		t.Fatalf("metadata-only edit unexpectedly created sidecar directory for external book!")
	}
	hr, _ := database.GetBook("horus-rising")
	if hr.SeriesIndex != 1.5 {
		t.Fatalf("expected series_index 1.5, got %v", hr.SeriesIndex)
	}

	// 4. Create a shared Universe Collection holding The Horus Heresy series (collapsed on shelf)
	rec = doOrgReq(t, h, http.MethodPost, "/api/collections", "admin@example.com", map[string]any{
		"name":              "Warhammer 40,000",
		"kind":              "universe",
		"collapse_on_shelf": true,
		"shared":            true,
		"series_slugs":      []string{"the-horus-heresy"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/collections: %d %s", rec.Code, rec.Body.String())
	}
	// Kid should NOT see an adult-only shared collection!
	rec = doOrgReq(t, h, http.MethodGet, "/api/collections", "kid@example.com", nil)
	var kidCols struct{ Collections []model.CollectionSummary `json:"collections"` }
	_ = json.Unmarshal(rec.Body.Bytes(), &kidCols)
	if len(kidCols.Collections) != 0 {
		t.Fatalf("kid saw adult collection: %+v", kidCols.Collections)
	}
	// Kid CAN create their own personal collection with kids books!
	rec = doOrgReq(t, h, http.MethodPost, "/api/collections", "kid@example.com", map[string]any{
		"name":       "My Favorites",
		"book_slugs": []string{"absent-author", "horus-rising"}, // horus-rising must be silently excluded!
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("kid POST /api/collections: %d %s", rec.Code, rec.Body.String())
	}
	var createdKidCol db.CollectionRow
	_ = json.Unmarshal(rec.Body.Bytes(), &createdKidCol)
	if createdKidCol.Slug == "" || !strings.HasPrefix(createdKidCol.Slug, "my-favorites-") {
		t.Fatalf("expected opaque suffixed private collection slug, got %q", createdKidCol.Slug)
	}
	rec = doOrgReq(t, h, http.MethodGet, "/api/collections/"+createdKidCol.Slug, "kid@example.com", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("kid GET /api/collections/%s: %d %s", createdKidCol.Slug, rec.Code, rec.Body.String())
	}
	var kidFav model.CollectionDetailResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &kidFav)
	if kidFav.Collection.IsShared || kidFav.Collection.BookCount != 1 || kidFav.Books[0].Slug != "absent-author" {
		t.Fatalf("unexpected kid personal collection: %+v", kidFav)
	}

	// 5. Bulk organize: apply 'family' tag to entire A to Z Mysteries series in 1 call
	rec = doOrgReq(t, h, http.MethodPost, "/api/series/a-to-z-mysteries/tags", "admin@example.com", map[string]any{
		"add_tags": []string{"family"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/series/.../tags: %d %s", rec.Code, rec.Body.String())
	}
	aa, _ := database.GetBook("absent-author")
	bb, _ := database.GetBook("bald-bandit")
	if len(aa.Tags) != 2 || len(bb.Tags) != 2 {
		t.Fatalf("expected family tag added to both books, got %v / %v", aa.Tags, bb.Tags)
	}

	// 6. Bulk organize: set_series with auto_number
	rec = doOrgReq(t, h, http.MethodPost, "/api/books/bulk", "admin@example.com", map[string]any{
		"slugs":       []string{"absent-author", "bald-bandit"},
		"action":      "set_series",
		"series_name": "Ron Roy Mysteries",
		"auto_number": true,
		"start_index": 1,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/books/bulk: %d %s", rec.Code, rec.Body.String())
	}
	aa2, _ := database.GetBook("absent-author")
	bb2, _ := database.GetBook("bald-bandit")
	if aa2.Series != "Ron Roy Mysteries" || aa2.SeriesIndex != 1 || bb2.SeriesIndex != 2 {
		t.Fatalf("bulk set_series mismatch: %+v / %+v", aa2, bb2)
	}

	// 7. OPDS /series and /authors navigation feeds respect user tags!
	tok, err := database.EnsureUserSyncToken("admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	rec = doOrgReq(t, h, http.MethodGet, "/opds/"+tok+"/series", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "The Horus Heresy") {
		t.Fatalf("GET /opds/series failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doOrgReq(t, h, http.MethodGet, "/opds/"+tok+"/series/the-horus-heresy", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Horus Rising") || strings.Contains(rec.Body.String(), "Galaxy in Flames") {
		t.Fatalf("GET /opds/series/the-horus-heresy failed (should include EPUBs only): %d %s", rec.Code, rec.Body.String())
	}

	// 8. Bulk organize genres (set_genre, add_genres, remove_genres, clear_genre) + /api/meta all_genres isolation
	rec = doOrgReq(t, h, http.MethodPost, "/api/books/bulk", "admin@example.com", map[string]any{
		"slugs":  []string{"horus-rising", "galaxy-in-flames"},
		"action": "set_genre",
		"genre":  "Science Fiction, Space Opera",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk set_genre failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(booksDir, "horus-rising")); !os.IsNotExist(err) {
		t.Fatalf("bulk set_genre unexpectedly created sidecar directory for external book!")
	}
	hrG, _ := database.GetBook("horus-rising")
	if hrG.Genre != "Science Fiction, Space Opera" || !db.HasLockedField(hrG.LockedFields, "genre") {
		t.Fatalf("expected locked multi-genre on horus-rising, got genre=%q locks=%v", hrG.Genre, hrG.LockedFields)
	}

	rec = doOrgReq(t, h, http.MethodPost, "/api/books/bulk", "admin@example.com", map[string]any{
		"slugs":  []string{"horus-rising", "absent-author"},
		"action": "add_genres",
		"genres": []string{"Military Sci-Fi", "science fiction"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk add_genres failed: %d %s", rec.Code, rec.Body.String())
	}
	hrG, _ = database.GetBook("horus-rising")
	if hrG.Genre != "Science Fiction, Space Opera, Military Sci-Fi" {
		t.Fatalf("unexpected horus-rising genres after add: %q", hrG.Genre)
	}

	// Set Mystery on kids book, then verify /api/meta all_genres respects user.CanAccessTags!
	rec = doOrgReq(t, h, http.MethodPost, "/api/books/bulk", "admin@example.com", map[string]any{
		"slugs":  []string{"absent-author"},
		"action": "set_genre",
		"genre":  "Mystery",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk set_genre mystery failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doOrgReq(t, h, http.MethodGet, "/api/meta", "kid@example.com", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("kid GET /api/meta failed: %d", rec.Code)
	}
	var kidMeta struct {
		AllGenres []string `json:"all_genres"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &kidMeta)
	if len(kidMeta.AllGenres) != 1 || kidMeta.AllGenres[0] != "Mystery" {
		t.Fatalf("kid /api/meta all_genres leaked adult genres: %v", kidMeta.AllGenres)
	}

	rec = doOrgReq(t, h, http.MethodPost, "/api/books/bulk", "admin@example.com", map[string]any{
		"slugs":  []string{"horus-rising"},
		"action": "remove_genres",
		"genres": []string{"space opera"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk remove_genres failed: %d %s", rec.Code, rec.Body.String())
	}
	hrG, _ = database.GetBook("horus-rising")
	if hrG.Genre != "Science Fiction, Military Sci-Fi" {
		t.Fatalf("unexpected horus-rising genres after remove: %q", hrG.Genre)
	}

	rec = doOrgReq(t, h, http.MethodPost, "/api/books/bulk", "admin@example.com", map[string]any{
		"slugs":  []string{"galaxy-in-flames"},
		"action": "clear_genre",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk clear_genre failed: %d %s", rec.Code, rec.Body.String())
	}
	gif, _ := database.GetBook("galaxy-in-flames")
	if gif.Genre != "" {
		t.Fatalf("expected galaxy-in-flames genre cleared, got %q", gif.Genre)
	}

	// OPDS search matches genre cleanly
	rec = doOrgReq(t, h, http.MethodGet, "/opds/"+tok+"?q=military", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Horus Rising") {
		t.Fatalf("OPDS genre search did not match Horus Rising: %d %s", rec.Code, rec.Body.String())
	}
}
