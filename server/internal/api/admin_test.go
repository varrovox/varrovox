package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
)

func setupAdminTestServer(t *testing.T) (*Server, *db.DB, http.Handler) {
	t.Helper()
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	_ = os.MkdirAll(booksDir, 0o755)
	_ = os.MkdirAll(lexDir, 0o755)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	cfg := config.Config{
		BooksDir:        booksDir,
		LexiconsDir:     lexDir,
		CacheDir:        filepath.Join(root, "cache"),
		AuthMode:        "proxy",
		ProxyUserHeader: "X-Auth-Email",
		AdminUsers:      []string{"admin@example.com"},
		TrustedProxies:  []string{"192.0.2.0/24"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	hub := events.NewHub()
	t.Cleanup(hub.Close)
	prepSvc := &prep.Service{Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, nil, prepSvc, hub)
	t.Cleanup(jm.Close)
	srv := New(cfg, database, lib, nil, nil, jm, prepSvc, hub)
	t.Cleanup(srv.Close)

	now := time.Now().UTC().Format(time.RFC3339)
	for _, b := range []db.BookRow{
		{
			Slug:          "dune",
			Title:         "Dune",
			Author:        "Frank Herbert",
			HasEPUB:       true,
			EpubExtracted: true,
			HasAlignment:  true,
			ChapterCount:  2,
			ChaptersMeta: []model.BookChapterMeta{
				{File: "01-ch1.md", Title: "Chapter 1", DurationMS: 60000},
				{File: "02-ch2.md", Title: "Chapter 2", DurationMS: 60000},
			},
			TotalDurationMS: 120000,
			Tags:            []string{"family"},
			UpdatedAt:       now,
		},
		{
			Slug:          "hobbit",
			Title:         "The Hobbit",
			Author:        "J.R.R. Tolkien",
			HasEPUB:       true,
			EpubExtracted: true,
			HasAlignment:  false,
			ChapterCount:  1,
			ChaptersMeta: []model.BookChapterMeta{
				{File: "01-ch1.md", Title: "An Unexpected Party", DurationMS: 0},
			},
			Tags:      []string{"family"},
			UpdatedAt: now,
		},
	} {
		if err := database.UpsertBook(b); err != nil {
			t.Fatal(err)
		}
	}

	return srv, database, srv.Handler()
}

func TestAdminDashboardAccessPrivacyAndLiveActivity(t *testing.T) {
	srv, database, handler := setupAdminTestServer(t)

	currentTime := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	srv.nowFunc = func() time.Time { return currentTime }
	srv.liveActivityTTL = 5 * time.Minute

	reqAs := func(email, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("X-Auth-Email", email)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Reader updates reading progress visually on a synced EPUB (position_ms > 0, no listening mode) -> must stay "reading"
	if rec := reqAs("alice@example.com", http.MethodPut, "/api/books/dune/progress", map[string]any{
		"chapter_file": "01-ch1.md",
		"sentence_id":  "p001-s0002",
		"position_ms":  15000,
		"mode":         "reading",
	}); rec.Code != http.StatusOK {
		t.Fatalf("alice visual read progress put failed: %d %s", rec.Code, rec.Body.String())
	}
	if snap := srv.snapshotActiveNow(); len(snap) != 1 || snap[0].Mode != "reading" {
		t.Fatalf("expected visual synced-EPUB reading to report mode=reading, got %+v", snap)
	}

	// Reader actively listens on synced EPUB (explicit mode="listening")
	if rec := reqAs("alice@example.com", http.MethodPut, "/api/books/dune/progress", map[string]any{
		"chapter_file": "01-ch1.md",
		"sentence_id":  "p001-s0002",
		"position_ms":  30000,
		"mode":         "listening",
	}); rec.Code != http.StatusOK {
		t.Fatalf("alice progress put failed: %d %s", rec.Code, rec.Body.String())
	}

	// Reader finishes a second book
	if rec := reqAs("alice@example.com", http.MethodPut, "/api/books/hobbit/progress", map[string]any{
		"chapter_file": "01-ch1.md",
		"finished":     true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("alice finish put failed: %d %s", rec.Code, rec.Body.String())
	}

	// Reader creates a private highlight, a private bookmark, AND a pronunciation flag
	var highlightID, flagCreatedID string
	for _, ann := range []map[string]any{
		{"kind": "highlight", "chapter_file": "01-ch1.md", "sentence_id": "p001-s0001", "quote_text": "SECRET HIGHLIGHT", "note": "private thought"},
		{"kind": "bookmark", "chapter_file": "01-ch1.md", "sentence_id": "p001-s0002", "quote_text": "SECRET BOOKMARK", "note": "private mark"},
		{"kind": "pronunciation_flag", "chapter_file": "01-ch1.md", "sentence_id": "p001-s0003", "quote_text": "Bene Gesserit", "note": "soft G"},
	} {
		rec := reqAs("alice@example.com", http.MethodPost, "/api/books/dune/annotations", ann)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create annotation %v failed: %d %s", ann["kind"], rec.Code, rec.Body.String())
		}
		var created model.AnnotationRow
		_ = json.Unmarshal(rec.Body.Bytes(), &created)
		if created.Kind == "highlight" {
			highlightID = created.ID
		} else if created.Kind == "pronunciation_flag" {
			flagCreatedID = created.ID
		}
	}
	_ = flagCreatedID

	// Deleting a private highlight must NOT publish flags_updated to admins.
	subCh := srv.Hub.Subscribe()
	defer srv.Hub.Unsubscribe(subCh)
	if rec := reqAs("alice@example.com", http.MethodDelete, "/api/books/dune/annotations/"+highlightID, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete highlight failed: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case ev := <-subCh:
		if ev.Type == "flags_updated" {
			t.Fatalf("deleting a private highlight must not publish flags_updated SSE")
		}
	default:
	}

	// 1. Non-admin access control checks
	if rec := reqAs("alice@example.com", http.MethodGet, "/api/admin/dashboard", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin dashboard, got %d", rec.Code)
	}
	if rec := reqAs("alice@example.com", http.MethodGet, "/api/admin/users/alice@example.com/activity", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin user activity, got %d", rec.Code)
	}
	if rec := reqAs("alice@example.com", http.MethodGet, "/api/meta", nil); rec.Code == http.StatusOK {
		var meta map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &meta)
		if got, _ := meta["unresolved_flags_count"].(float64); got != 0 {
			t.Fatalf("expected unresolved_flags_count=0 for non-admin, got %v", got)
		}
	}
	readerUser := auth.User{CurrentUserInfo: model.CurrentUserInfo{ID: "alice@example.com", Role: "reader", IsAdmin: false}}
	adminUser := auth.User{CurrentUserInfo: model.CurrentUserInfo{ID: "admin@example.com", Role: "admin", IsAdmin: true}}
	if srv.canUserSeeEvent(readerUser, events.Event{Type: "admin_activity"}) {
		t.Fatal("non-admin must not see admin_activity SSE events")
	}
	if srv.canUserSeeEvent(readerUser, events.Event{Type: "flags_updated"}) {
		t.Fatal("non-admin must not see flags_updated SSE events")
	}
	if !srv.canUserSeeEvent(adminUser, events.Event{Type: "admin_activity"}) {
		t.Fatal("admin must see admin_activity SSE events")
	}
	if !srv.canUserSeeEvent(adminUser, events.Event{Type: "flags_updated"}) {
		t.Fatal("admin must see flags_updated SSE events")
	}

	// 2. Admin /api/meta reports unresolved flag count
	if rec := reqAs("admin@example.com", http.MethodGet, "/api/meta", nil); rec.Code != http.StatusOK {
		t.Fatalf("admin meta failed: %d", rec.Code)
	} else {
		var meta map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &meta)
		if got, _ := meta["unresolved_flags_count"].(float64); got != 1 {
			t.Fatalf("expected unresolved_flags_count=1 for admin, got %v", got)
		}
	}

	// 3. Admin dashboard returns live active session, recent activity, popular books, ONLY pronunciation flags
	rec := reqAs("admin@example.com", http.MethodGet, "/api/admin/dashboard", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin dashboard failed: %d %s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	if bytes.Contains(rec.Body.Bytes(), []byte("SECRET HIGHLIGHT")) || bytes.Contains(rec.Body.Bytes(), []byte("SECRET BOOKMARK")) {
		t.Fatalf("private highlights/bookmarks leaked into admin dashboard: %s", bodyStr)
	}
	var dash struct {
		ActiveNow            []model.AdminActivityEntry     `json:"active_now"`
		RecentActivity       []model.AdminActivityEntry     `json:"recent_activity"`
		PopularBooks         []model.AdminPopularBook       `json:"popular_books"`
		UnresolvedFlags      []model.AdminPronunciationFlag `json:"unresolved_flags"`
		UnresolvedFlagsCount int                            `json:"unresolved_flags_count"`
		LibraryStats         model.AdminLibraryStats        `json:"library_stats"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatal(err)
	}
	// Finished book ("hobbit") should NOT be in active_now, only "dune".
	if len(dash.ActiveNow) != 1 || dash.ActiveNow[0].BookSlug != "dune" || dash.ActiveNow[0].Mode != "listening" {
		t.Fatalf("unexpected active_now: %+v", dash.ActiveNow)
	}
	if len(dash.RecentActivity) != 2 {
		t.Fatalf("expected 2 recent activity rows, got %d", len(dash.RecentActivity))
	}
	if len(dash.PopularBooks) != 2 {
		t.Fatalf("expected 2 popular books, got %d", len(dash.PopularBooks))
	}
	if dash.UnresolvedFlagsCount != 1 || len(dash.UnresolvedFlags) != 1 || dash.UnresolvedFlags[0].QuoteText != "Bene Gesserit" {
		t.Fatalf("unexpected unresolved_flags: count=%d items=%+v", dash.UnresolvedFlagsCount, dash.UnresolvedFlags)
	}
	if dash.LibraryStats.TotalBooks != 2 || dash.LibraryStats.SyncedBooks != 1 || dash.LibraryStats.EbookOnlyBooks != 1 {
		t.Fatalf("unexpected library_stats: %+v", dash.LibraryStats)
	}

	// 4. GET /api/users includes progress stats, and GET /api/admin/users/{id}/activity returns Alice's books
	usersRec := reqAs("admin@example.com", http.MethodGet, "/api/users", nil)
	if usersRec.Code != http.StatusOK {
		t.Fatalf("list users failed: %d", usersRec.Code)
	}
	var usersResp struct {
		Users []struct {
			ID              string `json:"id"`
			InProgressCount int    `json:"in_progress_count"`
			FinishedCount   int    `json:"finished_count"`
		} `json:"users"`
	}
	if err := json.Unmarshal(usersRec.Body.Bytes(), &usersResp); err != nil {
		t.Fatal(err)
	}
	foundAlice := false
	for _, u := range usersResp.Users {
		if u.ID == "alice@example.com" {
			foundAlice = true
			if u.InProgressCount != 1 || u.FinishedCount != 1 {
				t.Fatalf("expected alice in_progress=1 finished=1, got %+v", u)
			}
		}
	}
	if !foundAlice {
		t.Fatalf("alice not found in /api/users: %+v", usersResp.Users)
	}

	actRec := reqAs("admin@example.com", http.MethodGet, "/api/admin/users/alice@example.com/activity", nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("user activity failed: %d %s", actRec.Code, actRec.Body.String())
	}
	var actResp struct {
		Items []model.AdminActivityEntry `json:"items"`
	}
	if err := json.Unmarshal(actRec.Body.Bytes(), &actResp); err != nil {
		t.Fatal(err)
	}
	if len(actResp.Items) != 2 {
		t.Fatalf("expected 2 activity items for alice, got %d", len(actResp.Items))
	}

	// 5. Live activity expires cleanly past TTL
	currentTime = currentTime.Add(6 * time.Minute)
	if got := srv.snapshotActiveNow(); len(got) != 0 {
		t.Fatalf("expected active_now to expire after TTL, got %+v", got)
	}

	// 6. Resolving flag reduces unresolved count to 0
	flagID := dash.UnresolvedFlags[0].ID
	if rec := reqAs("admin@example.com", http.MethodPatch, "/api/books/dune/annotations/"+flagID, map[string]any{
		"resolved": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("resolve flag failed: %d %s", rec.Code, rec.Body.String())
	}
	if cnt, err := database.CountUnresolvedPronunciationFlags(); err != nil || cnt != 0 {
		t.Fatalf("expected 0 unresolved flags after resolve, got %d (err=%v)", cnt, err)
	}

	// 7. Hiding an active book clears it from active_now, and GetAdminLibraryStats matches shelf buckets
	if rec := reqAs("alice@example.com", http.MethodPut, "/api/books/dune/progress", map[string]any{
		"chapter_file": "01-ch1.md",
		"position_ms":  40000,
		"mode":         "listening",
	}); rec.Code != http.StatusOK {
		t.Fatalf("re-activate dune failed: %d", rec.Code)
	}
	if len(srv.snapshotActiveNow()) != 1 {
		t.Fatalf("expected dune active before hide")
	}
	if rec := reqAs("admin@example.com", http.MethodPost, "/api/books/dune/hide", nil); rec.Code != http.StatusOK {
		t.Fatalf("hide dune failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := srv.snapshotActiveNow(); len(got) != 0 {
		t.Fatalf("expected hidden book cleared from active_now, got %+v", got)
	}
	_ = database.SetBookHidden("dune", false)

	// Add partial TTS book, paired-unsynced book, and legacy audio book to verify format buckets
	nowStr := time.Now().UTC().Format(time.RFC3339)
	_ = database.UpsertBook(db.BookRow{Slug: "partial-tts", Title: "Partial", HasEPUB: true, RenderedChapters: 2, UpdatedAt: nowStr})
	_ = database.UpsertBook(db.BookRow{Slug: "paired-unsynced", Title: "Paired", HasEPUB: true, AudioSource: "imported", UpdatedAt: nowStr})
	_ = database.ReplaceBookAudioTracks("paired-unsynced", []model.BookAudioTrackRow{
		{BookSlug: "paired-unsynced", TrackID: "t001", TrackIndex: 0, SourcePath: "/tmp/a.m4b", Ext: ".m4b", DurationMS: 60000},
	})
	_ = database.UpsertBook(db.BookRow{Slug: "legacy-audio", Title: "Legacy", HasEPUB: true, IsLegacy: true, UpdatedAt: nowStr})

	stats, err := database.GetAdminLibraryStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalBooks != 5 || stats.SyncedBooks != 2 || stats.ReadyToSyncBooks != 1 || stats.EbookOnlyBooks != 1 || stats.AudioOnlyBooks != 1 {
		t.Fatalf("unexpected format stats: %+v", stats)
	}

	// 8. Pronunciation flags are rejected on imported/legacy books; demoting env-pinned admin returns 400;
	// users_count hides legacy default user in proxy mode; historical offline progress doesn't populate active_now.
	if rec := reqAs("alice@example.com", http.MethodPost, "/api/books/paired-unsynced/annotations", map[string]any{
		"kind":        "pronunciation_flag",
		"sentence_id": "p001-s0001",
		"quote_text":  "test",
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for pronunciation_flag on imported book, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := reqAs("admin@example.com", http.MethodPut, "/api/users", map[string]any{
		"id":           "admin@example.com",
		"display_name": "Admin",
		"role":         "reader",
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when demoting env-pinned admin, got %d %s", rec.Code, rec.Body.String())
	}
	_ = database.UpsertUser(db.UserRow{ID: model.DefaultUserID, DisplayName: "Local Admin", Role: "admin"})
	dashRec2 := reqAs("admin@example.com", http.MethodGet, "/api/admin/dashboard", nil)
	if dashRec2.Code != http.StatusOK {
		t.Fatalf("dashboard2: %d", dashRec2.Code)
	}
	var dash2 struct {
		UsersCount int `json:"users_count"`
	}
	if err := json.Unmarshal(dashRec2.Body.Bytes(), &dash2); err != nil {
		t.Fatal(err)
	}
	if dash2.UsersCount != 2 {
		t.Fatalf("expected users_count=2 (excluding hidden default user), got %d", dash2.UsersCount)
	}
	oldTS := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	if rec := reqAs("alice@example.com", http.MethodPut, "/api/books/hobbit/progress", map[string]any{
		"chapter_file":  "01-ch1.md",
		"position_ms":   5000,
		"updated_at":    oldTS,
		"only_if_newer": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("historical progress put failed: %d %s", rec.Code, rec.Body.String())
	}
	if got := srv.snapshotActiveNow(); len(got) != 0 {
		t.Fatalf("expected historical offline progress not to populate active_now, got %+v", got)
	}
}
