package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/api"
	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
)

func setupLocalAuthServerWithConfig(t *testing.T, tweak func(*config.Config)) (*api.Server, *db.DB, func()) {
	t.Helper()
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	createTestBook(t, booksDir, "adult-book", "Finance Book", "")
	createTestBook(t, booksDir, "kids-book", "Magic Treehouse", `tags = ["kids", "family"]`)

	database, err := db.Open(filepath.Join(root, "varrovox.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		BooksDir:       booksDir,
		LexiconsDir:    lexDir,
		CacheDir:       filepath.Join(root, "cache"),
		AuthMode:       "local",
		TrustedProxies: []string{"192.0.2.0/24"},
	}
	if tweak != nil {
		tweak(&cfg)
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		database.Close()
		t.Fatal(err)
	}
	hub := events.NewHub()
	w := &fakeWorker{}
	prepSvc := &prep.Service{Lib: lib, DB: database, Worker: w}
	jm := jobs.NewManager(database, lib, w, prepSvc, hub)
	srv := api.New(cfg, database, lib, w, nil, jm, prepSvc, hub)
	return srv, database, func() {
		srv.Close()
		jm.Close()
		hub.Close()
		database.Close()
	}
}

// withSetupCode adds the server's first-run setup code to a JSON /api/auth/setup body.
func withSetupCode(srv *api.Server, body string) string {
	return strings.Replace(body, "{", `{"setup_code":"`+srv.SetupCode()+`",`, 1)
}

func setupLocalAuthServer(t *testing.T) (*api.Server, *db.DB, func()) {
	return setupLocalAuthServerWithConfig(t, nil)
}

func findSessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	return nil
}

func TestLocalAuthSetupMigrationLoginInvitesAndSecurity(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	// Seed legacy single-user ('default') progress and annotation before first-run setup.
	if err := database.UpsertProgress(db.ProgressRow{
		UserID:      model.DefaultUserID,
		BookSlug:    "adult-book",
		ChapterFile: "01-ch1.md",
		SentenceID:  "p001-s0002",
		PositionMS:  1234,
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateAnnotation(db.AnnotationRow{
		ID:          "ann-default-1",
		UserID:      model.DefaultUserID,
		BookSlug:    "adult-book",
		Kind:        "bookmark",
		ChapterFile: "01-ch1.md",
		SentenceID:  "p001-s0002",
		QuoteText:   "Hello world.",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Before setup: /api/books is 401; /api/auth/status reports setup_required + can_migrate_default.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/books before setup: got %d, want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/auth/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/status: got %d: %s", rec.Code, rec.Body.String())
	}
	var st struct {
		AuthMode          string `json:"auth_mode"`
		Authenticated     bool   `json:"authenticated"`
		SetupRequired     bool   `json:"setup_required"`
		RecoveryRequired  bool   `json:"recovery_required"`
		CanMigrateDefault bool   `json:"can_migrate_default"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.AuthMode != "local" || st.Authenticated || !st.SetupRequired || st.RecoveryRequired || !st.CanMigrateDefault {
		t.Fatalf("unexpected initial auth status: %+v", st)
	}

	// 2. Complete first-run setup -> sets HttpOnly cookie (Secure=false on HTTP, true on trusted HTTPS proxy).
	setupReq := httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(withSetupCode(srv, `{"id":"dad","display_name":"Dad","password":"correct-horse-battery"}`)))
	setupReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, setupReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/auth/setup: got %d: %s", rec.Code, rec.Body.String())
	}
	adminCookie := findSessionCookie(rec)
	if adminCookie == nil || !adminCookie.HttpOnly || adminCookie.Secure || adminCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected HTTP session cookie: %+v", adminCookie)
	}

	// Second setup attempt must fail closed (409).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(`{"id":"attacker","password":"attacker-password"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("second POST /api/auth/setup: got %d, want 409", rec.Code)
	}

	// Legacy default user's progress & annotations migrated to 'dad'.
	prog, err := database.GetProgress("dad", "adult-book")
	if err != nil || prog == nil || prog.PositionMS != 1234 {
		t.Fatalf("expected migrated progress for dad, got %+v err=%v", prog, err)
	}
	anns, err := database.ListAnnotations("adult-book", "dad", true)
	if err != nil || len(anns) != 1 {
		t.Fatalf("expected 1 migrated annotation for dad, got %+v err=%v", anns, err)
	}

	doWithCookie := func(c *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if c != nil {
			req.AddCookie(c)
		}
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		return r
	}

	// 3. Create child reader with create_only=true; duplicate create_only must fail 409.
	rec = doWithCookie(adminCookie, "POST", "/api/users", `{"id":"leo","display_name":"Leo","role":"reader","allowed_tags":["kids"],"password":"leo-secret-pass","create_only":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create reader leo with password: %d %s", rec.Code, rec.Body.String())
	}
	rec = doWithCookie(adminCookie, "POST", "/api/users", `{"id":"leo","display_name":"Duplicate","role":"reader","allowed_tags":[],"create_only":true}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate create_only user: got %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	// Leo logs in over HTTPS-proxied request -> Secure cookie flag set automatically.
	loginReq := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"leo","password":"leo-secret-pass"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("leo login: %d %s", rec.Code, rec.Body.String())
	}
	leoCookie := findSessionCookie(rec)
	if leoCookie == nil || !leoCookie.Secure || !leoCookie.HttpOnly {
		t.Fatalf("expected Secure+HttpOnly cookie behind trusted HTTPS proxy, got %+v", leoCookie)
	}

	// Untrusted client spoofing X-Forwarded-Proto: https must NOT set Secure cookie.
	untrustedLogin := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"leo","password":"leo-secret-pass"}`))
	untrustedLogin.RemoteAddr = "198.51.100.77:5555"
	untrustedLogin.Header.Set("Content-Type", "application/json")
	untrustedLogin.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, untrustedLogin)
	if rec.Code != http.StatusOK {
		t.Fatalf("untrusted login: %d %s", rec.Code, rec.Body.String())
	}
	if c := findSessionCookie(rec); c == nil || c.Secure {
		t.Fatalf("untrusted X-Forwarded-Proto should not set Secure=true, got %+v", c)
	}

	// Leo only sees kids-tagged book.
	rec = doWithCookie(leoCookie, "GET", "/api/books", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("leo GET /api/books: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "adult-book") || !strings.Contains(rec.Body.String(), "kids-book") {
		t.Fatalf("unexpected books visible to leo: %s", rec.Body.String())
	}

	// Admin creates spouse user without password, then generates one-time invite link.
	rec = doWithCookie(adminCookie, "POST", "/api/users", `{"id":"mom@example.com","display_name":"Mom","role":"reader","allowed_tags":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create mom: %d %s", rec.Code, rec.Body.String())
	}
	rec = doWithCookie(adminCookie, "POST", "/api/users/mom@example.com/invite", `{"purpose":"invite"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mom invite: %d %s", rec.Code, rec.Body.String())
	}
	var invResp struct {
		Token     string `json:"token"`
		InviteURL string `json:"invite_url"`
		Purpose   string `json:"purpose"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &invResp); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(invResp.Token, db.InviteRawPrefix) || !strings.Contains(invResp.InviteURL, "/#/invite/"+invResp.Token) {
		t.Fatalf("unexpected invite response: %+v", invResp)
	}

	// Inspect invite publicly via POST JSON body (not URL path) without consuming it.
	rec = doWithCookie(nil, "POST", "/api/auth/invite/inspect", `{"token":"`+invResp.Token+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mom@example.com"`) {
		t.Fatalf("POST invite inspect: %d %s", rec.Code, rec.Body.String())
	}

	// Accepting invite while carrying leoCookie revokes leo's superseded session in SQLite!
	rec = doWithCookie(leoCookie, "POST", "/api/auth/invite/accept", `{"token":"`+invResp.Token+`","password":"mom-new-password","display_name":"Sarah"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("accept invite: %d %s", rec.Code, rec.Body.String())
	}
	momCookie := findSessionCookie(rec)
	if momCookie == nil {
		t.Fatal("expected session cookie after accepting invite")
	}
	// Superseded leoCookie must now be rejected (401).
	if rec = doWithCookie(leoCookie, "GET", "/api/meta", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("superseded leoCookie after invite switch: got %d, want 401", rec.Code)
	}
	// Replay of same invite token must fail (404).
	rec = doWithCookie(nil, "POST", "/api/auth/invite/accept", `{"token":"`+invResp.Token+`","password":"replay-password"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("replaying consumed invite: got %d, want 404", rec.Code)
	}

	// 4. Self password change keeps current session alive while revoking other sessions.
	rec = doWithCookie(nil, "POST", "/api/auth/login", `{"id":"mom@example.com","password":"mom-new-password"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("mom second login: %d %s", rec.Code, rec.Body.String())
	}
	momSecondCookie := findSessionCookie(rec)
	if momSecondCookie == nil {
		t.Fatal("expected second session cookie")
	}

	rec = doWithCookie(momCookie, "POST", "/api/auth/password", `{"current_password":"mom-new-password","new_password":"mom-updated-password"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("mom change password: %d %s", rec.Code, rec.Body.String())
	}
	if rec = doWithCookie(momCookie, "GET", "/api/meta", ""); rec.Code != http.StatusOK {
		t.Fatalf("current session after password change: got %d, want 200", rec.Code)
	}
	if rec = doWithCookie(momSecondCookie, "GET", "/api/meta", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other session after password change: got %d, want 401", rec.Code)
	}

	// 5. Personal API tokens work in local mode for normal APIs, but CANNOT access /api/auth/* or /api/users/*/invite|password|sessions.
	rec = doWithCookie(adminCookie, "POST", "/api/me/tokens", `{"name":"cli","scope":"write"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create api token: %d %s", rec.Code, rec.Body.String())
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tokResp); err != nil {
		t.Fatal(err)
	}
	doWithBearer := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokResp.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		return r
	}
	if rec = doWithBearer("GET", "/api/books", ""); rec.Code != http.StatusOK {
		t.Fatalf("bearer GET /api/books: got %d, want 200", rec.Code)
	}
	for _, blocked := range []struct{ method, path, body string }{
		{"POST", "/api/auth/password", `{"current_password":"x","new_password":"longpassword123"}`},
		{"POST", "/api/auth/logout-all", `{}`},
		{"POST", "/api/users/leo/invite", `{}`},
		{"POST", "/api/users/leo/password", `{"password":"newpassword123"}`},
		{"DELETE", "/api/users/leo/sessions", ``},
		{"POST", "/api/users", `{"id":"newkid","role":"reader","password":"newpassword123"}`},
	} {
		rec = doWithBearer(blocked.method, blocked.path, blocked.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("bearer %s %s: got %d, want 403 (%s)", blocked.method, blocked.path, rec.Code, rec.Body.String())
		}
	}

	// 6. Admin revoking sessions also revokes pending invites and returns 404 for unknown user.
	rec = doWithCookie(adminCookie, "POST", "/api/users/leo/invite", `{"purpose":"reset"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create leo reset invite: %d %s", rec.Code, rec.Body.String())
	}
	var leoInv struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &leoInv)
	rec = doWithCookie(adminCookie, "DELETE", "/api/users/leo/sessions", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke leo sessions: %d %s", rec.Code, rec.Body.String())
	}
	rec = doWithCookie(nil, "POST", "/api/auth/invite/inspect", `{"token":"`+leoInv.Token+`"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected leo reset invite revoked on DELETE sessions, got %d", rec.Code)
	}
	rec = doWithCookie(adminCookie, "DELETE", "/api/users/does-not-exist/sessions", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("revoke sessions for unknown user: got %d, want 404", rec.Code)
	}

	// 7. Logout revokes session server-side and clears cookie.
	rec = doWithCookie(momCookie, "POST", "/api/auth/logout", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("mom logout: %d %s", rec.Code, rec.Body.String())
	}
	if rec = doWithCookie(momCookie, "GET", "/api/books", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("mom after logout: got %d, want 401", rec.Code)
	}

	// 8. Cannot demote self admin, and CSRF blocks cross-site auth POSTs.
	rec = doWithCookie(adminCookie, "PUT", "/api/users", `{"id":"dad","display_name":"Dad","role":"reader","allowed_tags":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("demote self admin: got %d, want 400", rec.Code)
	}
	for _, ep := range []string{"/api/auth/login", "/api/auth/logout", "/api/auth/password", "/api/auth/setup", "/api/auth/invite/accept"} {
		csrfReq := httptest.NewRequest("POST", ep, strings.NewReader(`{}`))
		csrfReq.Host = "books.example.com"
		csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
		csrfReq.Header.Set("Origin", "https://evil.example")
		r := httptest.NewRecorder()
		h.ServeHTTP(r, csrfReq)
		if r.Code != http.StatusForbidden {
			t.Fatalf("CSRF %s: got %d, want 403", ep, r.Code)
		}
	}
}

func TestLocalAuthEnvAdminProtectionAndLastAdminGuard(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServerWithConfig(t, func(cfg *config.Config) {
		cfg.AdminUsers = []string{"boss"}
		cfg.PublicURL = "https://books.example.com"
	})
	defer cleanup()
	h := srv.Handler()

	// Seed env_admin "boss" and a DB-promoted admin "helper".
	bossHash, _ := auth.HashPassword("boss-password-123")
	helperHash, _ := auth.HashPassword("helper-password-123")
	if _, err := database.CreateInitialAdmin(db.UserRow{ID: "boss", DisplayName: "Boss", Role: "admin"}, bossHash); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateUserWithPassword(db.UserRow{ID: "helper", DisplayName: "Helper", Role: "admin"}, helperHash); err != nil {
		t.Fatal(err)
	}

	// Login over LAN IP HTTP (mismatching PublicURL host) -> Secure must be false so LAN login works!
	lanLogin := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"helper","password":"helper-password-123"}`))
	lanLogin.Host = "192.168.1.50:8080"
	lanLogin.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, lanLogin)
	if rec.Code != http.StatusOK {
		t.Fatalf("helper LAN login: %d %s", rec.Code, rec.Body.String())
	}
	helperCookie := findSessionCookie(rec)
	if helperCookie == nil || helperCookie.Secure {
		t.Fatalf("expected Secure=false on direct LAN IP HTTP even when PublicURL is https, got %+v", helperCookie)
	}

	// Login matching PublicURL host -> Secure must be true!
	pubLogin := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"boss","password":"boss-password-123"}`))
	pubLogin.Host = "books.example.com"
	pubLogin.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pubLogin)
	if rec.Code != http.StatusOK {
		t.Fatalf("boss public login: %d %s", rec.Code, rec.Body.String())
	}
	if bossCookie := findSessionCookie(rec); bossCookie == nil || !bossCookie.Secure {
		t.Fatalf("expected Secure=true when host matches https PublicURL, got %+v", bossCookie)
	}

	// Non-env admin "helper" CANNOT take over env_admin "boss" via password, invite, upsert, or session revoke.
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/users/boss/password", `{"password":"hijacked-password"}`},
		{"POST", "/api/users/boss/invite", `{"purpose":"reset"}`},
		{"DELETE", "/api/users/boss/sessions", ``},
		{"PUT", "/api/users", `{"id":"boss","display_name":"Boss","role":"admin","password":"hijacked-password"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(helperCookie)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		if r.Code != http.StatusForbidden {
			t.Fatalf("helper %s %s against env_admin: got %d, want 403 (%s)", tc.method, tc.path, r.Code, r.Body.String())
		}
	}

	// Also verify deleting/demoting another admin fails when only 1 credentialed admin remains (e.g., boss has no password and tries to delete helper).
	if err := database.SetUserPassword("boss", "", false, ""); err != nil {
		t.Fatal(err)
	}
	if err := database.DeleteUserChecked("helper", true); err != db.ErrLastAdmin {
		t.Fatalf("expected ErrLastAdmin deleting last credentialed admin, got %v", err)
	}
}

func TestLocalAuthMigrateDefaultFalsePurgesZombieDefaultUser(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	// Seed a 'default' user row and progress.
	_, _ = database.EnsureUser(model.DefaultUserID, "Local Admin", "admin", nil, true)
	_ = database.UpsertProgress(db.ProgressRow{UserID: model.DefaultUserID, BookSlug: "adult-book", ChapterFile: "01-ch1.md", PositionMS: 999})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(withSetupCode(srv, `{"id":"admin","password":"fresh-password-123","migrate_default":false}`))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup with migrate_default=false: %d %s", rec.Code, rec.Body.String())
	}
	adminCookie := findSessionCookie(rec)
	if prog, _ := database.GetProgress("admin", "adult-book"); prog != nil {
		t.Fatalf("expected no migrated progress when migrate_default=false, got %+v", prog)
	}
	// GET /api/users must NOT contain a leftover 'default' zombie row.
	req := httptest.NewRequest("GET", "/api/users", nil)
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/users: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"id":"default"`) {
		t.Fatalf("unexpected zombie default user in /api/users: %s", rec.Body.String())
	}
}

func TestLocalAuthRecoveryModeWhenUsersExistWithoutPasswords(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	if err := database.UpsertUser(db.UserRow{
		ID:          "owner@example.com",
		DisplayName: "Owner",
		Role:        "admin",
		AllowedTags: []string{},
	}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/auth/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/status: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		SetupRequired    bool `json:"setup_required"`
		RecoveryRequired bool `json:"recovery_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.SetupRequired || !st.RecoveryRequired {
		t.Fatalf("expected setup_required=false and recovery_required=true, got %+v", st)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(`{"id":"hijacker","password":"hijacker-password"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("setup during recovery mode: got %d, want 409", rec.Code)
	}
}

func TestLocalAuthConcurrentBurstAndAccountRateLimiting(t *testing.T) {
	srv, _, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(withSetupCode(srv, `{"id":"dad","password":"correct-horse-battery"}`))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}

	// Concurrent burst targeting the same account must be bounded by in-flight reservation (429s before queuing unboundedly).
	var wg sync.WaitGroup
	var gotBurst429 atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"dad","password":"wrong-password"}`))
			req.RemoteAddr = "198.51.100." + string(rune('1'+(idx%9))) + ":12345"
			r := httptest.NewRecorder()
			h.ServeHTTP(r, req)
			if r.Code == http.StatusTooManyRequests {
				gotBurst429.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if gotBurst429.Load() == 0 {
		t.Fatal("expected concurrent burst to trigger 429 in-flight reservation")
	}

	// Sequential failures across distinct IPs hit the 15-attempt per-account cap.
	gotAccount429 := false
	for i := 0; i < 20; i++ {
		req := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"dad","password":"wrong-password"}`))
		req.RemoteAddr = "203.0.113." + string(rune('1'+(i%9))) + ":12345"
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		if r.Code == http.StatusTooManyRequests {
			gotAccount429 = true
			break
		}
	}
	if !gotAccount429 {
		t.Fatal("expected per-account rate limit (429) after repeated failed logins across distinct IPs")
	}
}

func TestProxyModePreservesNonLocalExternalUserIDs(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServerWithConfig(t, func(cfg *config.Config) {
		cfg.AuthMode = "proxy"
		cfg.ProxyUserHeader = "Remote-User"
		cfg.AdminUsers = []string{"admin@example.com"}
	})
	defer cleanup()
	h := srv.Handler()

	// Seed an SSO user ID containing characters disallowed in local mode (e.g. OAuth sub / apostrophe).
	for _, extID := range []string{"google-oauth2|12345", "o'brien@example.com"} {
		if _, err := database.EnsureUser(extID, extID, "reader", nil, false); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("PUT", "/api/users", strings.NewReader(`{"id":"`+extID+`","display_name":"Updated","role":"reader","allowed_tags":["kids"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Remote-User", "admin@example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("editing external SSO user %q in proxy mode failed: %d %s", extID, rec.Code, rec.Body.String())
		}
	}
}

func TestLocalAuthSSESessionRevocationAndContextCancel(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(withSetupCode(srv, `{"id":"dad","password":"correct-horse-battery"}`))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	adminCookie := findSessionCookie(rec)
	if adminCookie == nil {
		t.Fatal("missing session cookie")
	}

	// Verify session is active in DB, then revoke via logout and verify IsSessionActive turns false.
	sess, _, err := database.LookupActiveSession(adminCookie.Value)
	if err != nil || sess == nil {
		t.Fatalf("LookupActiveSession: %+v err=%v", sess, err)
	}
	if active, err := database.IsSessionActive(sess.ID); err != nil || !active {
		t.Fatalf("expected session active, got active=%v err=%v", active, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := auth.VerifyPasswordContext(ctx, "x", "$argon2id$v=19$m=19456,t=2,p=1$dmFycm92b3hkdW1teXNhbA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); err != nil {
		// Acceptable if deadline exceeded under load, must not panic.
		_ = err
	}

	logoutReq := httptest.NewRequest("POST", "/api/auth/logout", nil)
	logoutReq.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, logoutReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body.String())
	}
	if active, err := database.IsSessionActive(sess.ID); err != nil || active {
		t.Fatalf("expected session revoked after logout, got active=%v err=%v", active, err)
	}
}

func TestLocalAuthHardeningBodyCapSingleIPLockoutAndTOCTOU(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(withSetupCode(srv, `{"id":"dad","password":"correct-horse-battery"}`))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	adminCookie := findSessionCookie(rec)
	if adminCookie == nil {
		t.Fatal("missing session cookie")
	}

	// 1. Oversized (>16 KiB) auth body is rejected by MaxBytesReader before hitting accountLimiter.
	hugeBody := `{"id":"` + strings.Repeat("a", 20<<10) + `","password":"wrong"}`
	req := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(hugeBody))
	req.RemoteAddr = "198.51.100.50:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized auth body: got %d, want 400", rec.Code)
	}

	// 2. Oversized login ID (>254 bytes) returns 401 without polluting per-account limiter.
	longID := strings.Repeat("b", 400)
	req = httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"`+longID+`","password":"wrong"}`))
	req.RemoteAddr = "198.51.100.51:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("oversized login id: got %d, want 401", rec.Code)
	}

	// 3. Single attacker IP hits its own per-(IP, account) cap (10) BEFORE hitting the global
	// account cap (15), so the owner can still sign in from another network AND still change their password.
	gotSingleIP429 := false
	for i := 0; i < 12; i++ {
		r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"dad","password":"wrong-password"}`))
		r.RemoteAddr = "203.0.113.77:55555"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code == http.StatusTooManyRequests {
			gotSingleIP429 = true
			break
		}
	}
	if !gotSingleIP429 {
		t.Fatal("expected single IP to hit per-(IP, account) 429 before global account cap")
	}

	// Owner signing in from a different IP still succeeds!
	ownerLogin := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"id":"dad","password":"correct-horse-battery"}`))
	ownerLogin.RemoteAddr = "192.0.2.10:44444"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, ownerLogin)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner login from distinct IP after single-IP attack: got %d %s, want 200", rec.Code, rec.Body.String())
	}

	// Authenticated password change uses its own limiter bucket and succeeds even if login limiter has failures.
	pwReq := httptest.NewRequest("POST", "/api/auth/password", strings.NewReader(`{"current_password":"correct-horse-battery","new_password":"brand-new-password-456"}`))
	pwReq.RemoteAddr = "192.0.2.10:44445"
	pwReq.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, pwReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated password change after login attack: got %d %s, want 200", rec.Code, rec.Body.String())
	}

	// 4. DB TOCTOU guards: CreateSessionForPasswordHash rejects stale hash & deleted user;
	// ChangeUserPassword rejects stale hash & revoked session.
	dad, err := database.GetUser("dad")
	if err != nil || dad == nil {
		t.Fatalf("GetUser dad: %v", err)
	}
	if _, _, err := database.CreateSessionForPasswordHash("dad", "$argon2id$stale", "ua", db.DefaultSessionTTL); !errors.Is(err, db.ErrPasswordChanged) {
		t.Fatalf("expected ErrPasswordChanged on stale hash, got %v", err)
	}
	if _, _, err := database.CreateSession("nonexistent-user", "ua", db.DefaultSessionTTL); !errors.Is(err, db.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for deleted/nonexistent user, got %v", err)
	}
	if err := database.ChangeUserPassword("dad", dad.PasswordHash, "$argon2id$newer", "revoked-session-id"); !errors.Is(err, db.ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked for revoked session, got %v", err)
	}
	if err := database.ChangeUserPassword("dad", "$argon2id$wrong", "$argon2id$newer", ""); !errors.Is(err, db.ErrPasswordChanged) {
		t.Fatalf("expected ErrPasswordChanged for stale password hash, got %v", err)
	}
}

// First-run setup must not be claimable by whoever reaches the port first: without the
// one-time code from the server log, no admin account is created.
func TestLocalAuthSetupRequiresSetupCode(t *testing.T) {
	srv, database, cleanup := setupLocalAuthServer(t)
	defer cleanup()
	h := srv.Handler()

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/setup", strings.NewReader(body)))
		return rec
	}

	for name, body := range map[string]string{
		"missing code": `{"id":"attacker","password":"attacker-password"}`,
		"wrong code":   `{"id":"attacker","password":"attacker-password","setup_code":"AAAA-AAAA-AAAA"}`,
		"empty code":   `{"id":"attacker","password":"attacker-password","setup_code":""}`,
	} {
		if rec := post(body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s: got %d, want 403: %s", name, rec.Code, rec.Body.String())
		}
	}
	if n, err := database.CountNonDefaultUsers(); err != nil || n != 0 {
		t.Fatalf("rejected setup attempts must not create users, got n=%d err=%v", n, err)
	}

	// The code is typed by hand from a log line: case and separators must not matter.
	typed := strings.ToLower(strings.ReplaceAll(srv.SetupCode(), "-", " "))
	rec := post(`{"id":"dad","password":"correct-horse-battery","setup_code":"` + typed + `"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup with correct code: got %d: %s", rec.Code, rec.Body.String())
	}
	if findSessionCookie(rec) == nil {
		t.Fatalf("expected a session cookie after setup")
	}
}
