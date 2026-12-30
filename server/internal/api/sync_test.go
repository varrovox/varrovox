package api_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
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
	"github.com/varrovox/varrovox/server/internal/prep"
)

func TestSyncTokenOPDSKoSyncAndKobo(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	booksDir := srv.Lib.BooksDir
	h := srv.Handler()

	// Create a fake book with original.epub and two chapters
	slug := "sync-test-book"
	bookDir := filepath.Join(booksDir, slug)
	if err := os.MkdirAll(bookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	epubBytes := bytes.Repeat([]byte("PK\x03\x04dummy-epub-content-"), 300)
	epubPath := filepath.Join(bookDir, "original.epub")
	if err := os.WriteFile(epubPath, epubBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	partialMD5, err := library.KOReaderPartialMD5(epubPath)
	if err != nil || partialMD5 == "" {
		t.Fatalf("KOReaderPartialMD5 failed: %v", err)
	}
	fullMD5, err := library.FileMD5(epubPath)
	if err != nil || fullMD5 == "" {
		t.Fatalf("FileMD5 failed: %v", err)
	}

	if err := srv.DB.UpsertBook(db.BookRow{
		Slug:           slug,
		Title:          "Sync Test Book",
		Author:         "Jane Doe",
		Year:           2025,
		EpubMD5:        fullMD5,
		EpubPartialMD5: partialMD5,
		ChapterCount:   2,
		ChaptersMeta: []db.BookChapterMeta{
			{File: "01_ch1.txt", Title: "Chapter 1", DurationMS: 100000},
			{File: "02_ch2.txt", Title: "Chapter 2", DurationMS: 100000},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Fetch per-user sync token
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/me/sync", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/me/sync: %d %s", rec.Code, rec.Body.String())
	}
	var syncCfg struct {
		SyncToken    string `json:"sync_token"`
		OPDSURL      string `json:"opds_url"`
		KoSyncURL    string `json:"kosync_url"`
		KoboEndpoint string `json:"kobo_endpoint"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncCfg); err != nil {
		t.Fatal(err)
	}
	if len(syncCfg.SyncToken) < 16 {
		t.Fatalf("expected sync token, got %q", syncCfg.SyncToken)
	}
	tok := syncCfg.SyncToken

	// 2. OPDS feed & download
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/opds/"+tok, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /opds/%s: %d %s", tok, rec.Code, rec.Body.String())
	}
	var feed struct {
		Title   string `xml:"title"`
		Entries []struct {
			Title string `xml:"title"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &feed); err != nil {
		t.Fatalf("invalid OPDS XML: %v", err)
	}
	foundOPDS := false
	for _, e := range feed.Entries {
		if e.Title == "Sync Test Book" {
			foundOPDS = true
		}
	}
	if !foundOPDS {
		t.Fatalf("Sync Test Book not found in OPDS entries: %+v", feed.Entries)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/opds/"+tok+"/books/"+slug+"/download", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), epubBytes) {
		t.Fatalf("OPDS download mismatch: code=%d len=%d", rec.Code, rec.Body.Len())
	}

	// 3. KoSync auth + PUT progress (75% -> Chapter 2, 50000ms) + GET progress
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kosync/"+tok+"/users/auth", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("KoSync auth failed: %d", rec.Code)
	}

	// Trailing slash in KOReader custom_server produces "//" paths; must succeed without 307 redirect.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kosync/"+tok+"//users/auth", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("KoSync double-slash auth expected 200 (no redirect), got %d %s", rec.Code, rec.Body.String())
	}

	subCh := srv.Hub.Subscribe()
	defer srv.Hub.Unsubscribe(subCh)

	koBody, _ := json.Marshal(map[string]any{
		"document":   partialMD5,
		"progress":   "/body/DocFragment[2]/body/p[4]",
		"percentage": 0.75,
		"device":     "Kobo Clara (KOReader)",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/kosync/"+tok+"/syncs/progress", bytes.NewReader(koBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("KoSync PUT progress: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case ev := <-subCh:
		if ev.Type != "progress_updated" {
			t.Fatalf("expected progress_updated SSE event, got %q", ev.Type)
		}
		data, _ := ev.Data.(map[string]any)
		if data["slug"] != slug || data["user_id"] != "default" {
			t.Fatalf("unexpected progress_updated payload: %+v", data)
		}
	default:
		t.Fatalf("expected progress_updated SSE event after KoSync PUT")
	}

	// Double-slash PUT with float timestamp and double-slash GET also succeed without redirect.
	koFloatTS := `{"document":"` + partialMD5 + `","progress":"/body/DocFragment[2]/body/p[4]","percentage":0.75,"device":"Kindle","timestamp":1000.0}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/kosync/"+tok+"//syncs/progress", strings.NewReader(koFloatTS)))
	if rec.Code != http.StatusOK {
		t.Fatalf("KoSync double-slash PUT progress expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kosync/"+tok+"//syncs/progress/"+partialMD5, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("KoSync double-slash GET progress expected 200, got %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kosync/"+tok+"/syncs/progress/"+partialMD5, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("KoSync GET progress: %d %s", rec.Code, rec.Body.String())
	}
	var koResp struct {
		Percentage float64 `json:"percentage"`
		Progress   string  `json:"progress"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &koResp)
	if koResp.Percentage != 0.75 || koResp.Progress != "/body/DocFragment[2]/body/p[4]" {
		t.Fatalf("unexpected KoSync GET response: %+v", koResp)
	}

	// Verify Varrovox's own progress endpoint reflects Chapter 2 @ 50000ms
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books/"+slug+"/progress", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/books/%s/progress: %d", slug, rec.Code)
	}
	var progResp struct {
		Progress *db.ProgressRow `json:"progress"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &progResp)
	if progResp.Progress == nil || progResp.Progress.ChapterFile != "02_ch2.txt" || progResp.Progress.PositionMS != 50000 {
		t.Fatalf("expected 02_ch2.txt @ 50000ms, got %+v (body=%s)", progResp.Progress, rec.Body.String())
	}

	// 4. Kobo init + selective library sync (empty until toggled on) + PUT state + GET state
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kobo/"+tok+"/v1/initialization", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "library_sync") {
		t.Fatalf("Kobo init failed: %d %s", rec.Code, rec.Body.String())
	}

	// Before toggling on, Kobo library sync should be empty
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kobo/"+tok+"/v1/library/sync", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected empty Kobo sync before selection, got %d %s", rec.Code, rec.Body.String())
	}

	// Toggle book onto user's Kobo shelf
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/books/"+slug+"/kobo", strings.NewReader(`{"on_kobo":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/books/%s/kobo failed: %d %s", slug, rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kobo/"+tok+"/v1/library/sync", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("Kobo library sync failed: %d %s", rec.Code, rec.Body.String())
	}
	var syncItems []struct {
		NewEntitlement struct {
			BookEntitlement struct {
				ID string `json:"Id"`
			} `json:"BookEntitlement"`
			BookMetadata struct {
				Title string `json:"Title"`
			} `json:"BookMetadata"`
		} `json:"NewEntitlement"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncItems); err != nil {
		t.Fatalf("unexpected Kobo sync items: err=%v", err)
	}
	var koboID string
	for _, it := range syncItems {
		if it.NewEntitlement.BookMetadata.Title == "Sync Test Book" {
			koboID = it.NewEntitlement.BookEntitlement.ID
			break
		}
	}
	if koboID == "" {
		t.Fatalf("Sync Test Book not found in Kobo sync items: %+v", syncItems)
	}

	koboPut, _ := json.Marshal(map[string]any{
		"ReadingStates": []map[string]any{
			{
				"EntitlementId": koboID,
				"CurrentBookmark": map[string]any{
					"ProgressPercent": 90,
					"Location":        map[string]any{"Value": "kobo.12.3", "Type": "KoboSpan", "Source": "ch2.xhtml"},
				},
				"StatusInfo": map[string]any{"Status": "Reading"},
			},
		},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/kobo/"+tok+"/v1/library/"+koboID+"/state", bytes.NewReader(koboPut)))
	if rec.Code != http.StatusOK {
		t.Fatalf("Kobo PUT state failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kobo/"+tok+"/v1/library/"+koboID+"/state", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ProgressPercent":90`) {
		t.Fatalf("Kobo GET state mismatch: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Rotate token and verify old token is rejected
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/me/sync/rotate", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/me/sync/rotate: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/opds/"+tok, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for rotated token, got %d", rec.Code)
	}
}

func TestKoboIncrementalRevocationAndBatchedState(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	cacheDir := filepath.Join(tmp, "cache")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)

	database, err := db.Open(filepath.Join(tmp, "kobo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		BooksDir:        booksDir,
		CacheDir:        cacheDir,
		AuthMode:        "proxy",
		ProxyUserHeader: "X-User",
		AdminUsers:      []string{"admin@test"},
		TrustedProxies:  []string{"192.0.2.0/24"},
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

	// Create 3 books: book-a & book-b tagged "kids", book-c untagged
	for _, spec := range []struct {
		slug, title string
		tags        []string
	}{
		{"book-a", "Kids Book A", []string{"kids"}},
		{"book-b", "Kids Book B", []string{"kids"}},
		{"book-c", "Adults Only C", nil},
	} {
		_ = os.MkdirAll(filepath.Join(booksDir, spec.slug), 0o755)
		_ = os.WriteFile(filepath.Join(booksDir, spec.slug, "original.epub"), []byte("PK\x03\x04epub"), 0o644)
		if err := database.UpsertBook(db.BookRow{
			Slug:         spec.slug,
			Title:        spec.title,
			Author:       "Author",
			HasEPUB:      true,
			Tags:         spec.tags,
			ChapterCount: 2,
			ChaptersMeta: []db.BookChapterMeta{
				{File: "01.md", Title: "Ch 1", DurationMS: 10000},
				{File: "02.md", Title: "Ch 2", DurationMS: 10000},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := database.EnsureUser("kid@test", "Kid", "reader", []string{"kids"}, false); err != nil {
		t.Fatal(err)
	}
	kidTok, err := database.EnsureUserSyncToken("kid@test")
	if err != nil {
		t.Fatal(err)
	}
	// Enable book-a and book-b on kid's Kobo shelf
	if err := database.SetKoboBook("kid@test", "book-a", true); err != nil {
		t.Fatal(err)
	}
	if err := database.SetKoboBook("kid@test", "book-b", true); err != nil {
		t.Fatal(err)
	}

	// 1. Initial sync returns book-a and book-b, captures sync token & IDs
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kobo/"+kidTok+"/v1/library/sync", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("initial kobo sync failed: %d %s", rec.Code, rec.Body.String())
	}
	syncToken := rec.Header().Get("x-kobo-synctoken")
	if syncToken == "" {
		t.Fatal("expected x-kobo-synctoken header")
	}
	var initItems []struct {
		NewEntitlement struct {
			BookEntitlement struct {
				ID string `json:"Id"`
			} `json:"BookEntitlement"`
			BookMetadata struct {
				Title string `json:"Title"`
			} `json:"BookMetadata"`
		} `json:"NewEntitlement"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initItems); err != nil {
		t.Fatal(err)
	}
	idByTitle := map[string]string{}
	for _, it := range initItems {
		idByTitle[it.NewEntitlement.BookMetadata.Title] = it.NewEntitlement.BookEntitlement.ID
	}
	idA := idByTitle["Kids Book A"]
	idB := idByTitle["Kids Book B"]
	if idA == "" || idB == "" {
		t.Fatalf("expected both kids books in initial sync, got %+v", idByTitle)
	}

	// 2. Batched PUT /state on book-a's URL with entries for book-a, book-b, and unknown/restricted book-c
	batchBody, _ := json.Marshal(map[string]any{
		"ReadingStates": []map[string]any{
			{
				"EntitlementId":   idA,
				"CurrentBookmark": map[string]any{"ProgressPercent": 25},
				"StatusInfo":      map[string]any{"Status": "Reading"},
			},
			{
				"EntitlementId":   idB,
				"CurrentBookmark": map[string]any{"ProgressPercent": 80},
				"StatusInfo":      map[string]any{"Status": "Reading"},
			},
			{
				"EntitlementId":   "book-c",
				"CurrentBookmark": map[string]any{"ProgressPercent": 50},
				"StatusInfo":      map[string]any{"Status": "Reading"},
			},
		},
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("PUT", "/kobo/"+kidTok+"/v1/library/"+idA+"/state", bytes.NewReader(batchBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("batched PUT state failed: %d %s", rec.Code, rec.Body.String())
	}
	progA, _ := database.GetProgress("kid@test", "book-a")
	progB, _ := database.GetProgress("kid@test", "book-b")
	progC, _ := database.GetProgress("kid@test", "book-c")
	if progA == nil || progA.Percentage != 0.25 {
		t.Fatalf("expected book-a progress 0.25, got %+v", progA)
	}
	if progB == nil || progB.Percentage != 0.80 {
		t.Fatalf("expected book-b progress 0.80, got %+v", progB)
	}
	if progC != nil {
		t.Fatalf("expected restricted book-c to receive no progress, got %+v", progC)
	}

	// 3. Revoke visibility: remove "kids" tag from book-a, and delete book-b completely
	rowA, _ := database.GetBook("book-a")
	rowA.Tags = nil
	if err := database.UpsertBook(*rowA); err != nil {
		t.Fatal(err)
	}
	if err := database.DeleteBookData("book-b"); err != nil {
		t.Fatal(err)
	}

	// Incremental sync with previous token must emit IsRemoved=true for BOTH book-a and book-b
	req := httptest.NewRequest("GET", "/kobo/"+kidTok+"/v1/library/sync", nil)
	req.Header.Set("x-kobo-synctoken", syncToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("incremental kobo sync failed: %d %s", rec.Code, rec.Body.String())
	}
	nextSyncToken := rec.Header().Get("x-kobo-synctoken")
	var deltaItems []struct {
		ChangedEntitlement struct {
			BookEntitlement struct {
				ID        string `json:"Id"`
				IsRemoved bool   `json:"IsRemoved"`
			} `json:"BookEntitlement"`
		} `json:"ChangedEntitlement"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &deltaItems); err != nil {
		t.Fatal(err)
	}
	removedIDs := map[string]bool{}
	for _, it := range deltaItems {
		if it.ChangedEntitlement.BookEntitlement.IsRemoved {
			removedIDs[it.ChangedEntitlement.BookEntitlement.ID] = true
		}
	}
	if !removedIDs[idA] || !removedIDs[idB] {
		t.Fatalf("expected IsRemoved=true for both tag-revoked book-a (%s) and deleted book-b (%s), got %s", idA, idB, rec.Body.String())
	}

	// 4. Subsequent sync with nextSyncToken should be empty (no repeated removal spam)
	req = httptest.NewRequest("GET", "/kobo/"+kidTok+"/v1/library/sync", nil)
	req.Header.Set("x-kobo-synctoken", nextSyncToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected empty sync after revocation acknowledged, got %d %s", rec.Code, rec.Body.String())
	}
}
