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

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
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
