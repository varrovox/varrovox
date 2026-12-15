package api_test

import (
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
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
)

func TestAPITokensScopesAntiEscalationAndJobGet(t *testing.T) {
	root := t.TempDir()
	booksDir := filepath.Join(root, "books")
	lexDir := filepath.Join(root, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)

	createTestBook(t, booksDir, "adult-book", "Finance Book", "")
	createTestBook(t, booksDir, "kids-book", "Magic Treehouse", `tags = ["kids"]`)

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
		TrustedProxies:  []string{"192.0.2.0/24"},
	}
	lib := &library.Service{BooksDir: booksDir, LexiconsDir: lexDir, DB: database}
	if err := lib.SyncAll(); err != nil {
		t.Fatal(err)
	}
	hub := jobs.NewHub()
	fw := &fakeWorker{}
	prepSvc := &prep.Service{Cfg: cfg, Lib: lib, DB: database}
	jm := jobs.NewManager(database, lib, fw, prepSvc, hub)
	defer jm.Close()
	srv := api.New(cfg, database, lib, fw, jm, prepSvc, hub)
	h := srv.Handler()

	// Seed users
	if _, err := database.EnsureUser("dad@family.test", "Dad", "admin", nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := database.EnsureUser("kid@family.test", "Leo", "reader", []string{"kids"}, false); err != nil {
		t.Fatal(err)
	}

	doProxy := func(email, method, p, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, p, strings.NewReader(body))
		r.Header.Set("Cf-Access-Authenticated-User-Email", email)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	doBearer := func(tok, method, p, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, p, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// 1. Dad creates a read token and a write token via interactive session
	rec := doProxy("dad@family.test", http.MethodPost, "/api/me/tokens", `{"name":"Audit Bot","scope":"read","expires_in_days":30}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create read token: got %d %s", rec.Code, rec.Body.String())
	}
	if gotCC := rec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", gotCC)
	}
	var readCreated struct {
		ID    string `json:"id"`
		Token string `json:"token"`
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &readCreated); err != nil || !strings.HasPrefix(readCreated.Token, "vv_") {
		t.Fatalf("unexpected create response: %s", rec.Body.String())
	}

	rec = doProxy("dad@family.test", http.MethodPost, "/api/me/tokens", `{"name":"Organizer CLI","scope":"write"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create write token: got %d %s", rec.Code, rec.Body.String())
	}
	var writeCreated struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &writeCreated)

	// Kid creates a write token (still constrained to reader + kids shelf)
	rec = doProxy("kid@family.test", http.MethodPost, "/api/me/tokens", `{"name":"Kid CLI","scope":"write"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create kid token: got %d %s", rec.Code, rec.Body.String())
	}
	var kidCreated struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &kidCreated)

	// 2. Read token can GET /api/meta (includes token_id & token_scope) and GET /api/books, but CANNOT mutate
	rec = doBearer(readCreated.Token, http.MethodGet, "/api/meta", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"token_scope":"read"`) {
		t.Fatalf("GET /api/meta with read token failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doBearer(readCreated.Token, http.MethodPost, "/api/series", `{"name":"Cradle"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read token must get 403 on POST /api/series, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Anti-escalation: BOTH read and write tokens blocked from /api/me/sync (including GET!) and /api/me/tokens mutations
	for _, tok := range []string{readCreated.Token, writeCreated.Token} {
		if r := doBearer(tok, http.MethodGet, "/api/me/sync", ""); r.Code != http.StatusForbidden {
			t.Fatalf("API token must get 403 on GET /api/me/sync, got %d %s", r.Code, r.Body.String())
		}
		if r := doBearer(tok, http.MethodPost, "/api/me/sync/rotate", ""); r.Code != http.StatusForbidden {
			t.Fatalf("API token must get 403 on POST /api/me/sync/rotate, got %d %s", r.Code, r.Body.String())
		}
		if r := doBearer(tok, http.MethodPost, "/api/me/tokens", `{"name":"Escalated","scope":"write"}`); r.Code != http.StatusForbidden {
			t.Fatalf("API token must get 403 on POST /api/me/tokens, got %d %s", r.Code, r.Body.String())
		}
		if r := doBearer(tok, http.MethodDelete, "/api/me/tokens/"+readCreated.ID, ""); r.Code != http.StatusForbidden {
			t.Fatalf("API token must get 403 on DELETE /api/me/tokens/{id}, got %d %s", r.Code, r.Body.String())
		}
		// Path traversal / double slash variant must also be blocked
		if r := doBearer(tok, http.MethodGet, "/api/me//sync", ""); r.Code != http.StatusForbidden {
			t.Fatalf("API token must get 403 on /api/me//sync, got %d %s", r.Code, r.Body.String())
		}
	}

	// 4. Write token CAN create series
	rec = doBearer(writeCreated.Token, http.MethodPost, "/api/series", `{"name":"Cradle"}`)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("write token POST /api/series failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Kid write token sees only kids-book and cannot call admin routes
	rec = doBearer(kidCreated.Token, http.MethodGet, "/api/books", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "adult-book") || !strings.Contains(rec.Body.String(), "kids-book") {
		t.Fatalf("kid token shelf isolation failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doBearer(kidCreated.Token, http.MethodPost, "/api/series", `{"name":"NoAdmin"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("kid write token must get 403 on admin POST /api/series, got %d", rec.Code)
	}

	// 6. GET /api/jobs/{id} & ?limit= access control and sanitization
	_ = database.CreateJob(db.JobRow{ID: "job-adult", BookSlug: "adult-book", Kind: "render", Status: "done", ParamsJSON: `{"secret":"/srv/path"}`})
	_ = database.CreateJob(db.JobRow{ID: "job-kids", BookSlug: "kids-book", Kind: "render", Status: "done", ParamsJSON: `{"secret":"/srv/path"}`})
	_ = database.CreateJob(db.JobRow{ID: "job-empty", BookSlug: "", Kind: "extract", Status: "running", ParamsJSON: `{"epub_path":"/tmp/x"}`})

	if r := doBearer(writeCreated.Token, http.MethodGet, "/api/jobs/job-adult", ""); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "/srv/path") {
		t.Fatalf("admin GET /api/jobs/{id} failed: %d %s", r.Code, r.Body.String())
	}
	if r := doBearer(kidCreated.Token, http.MethodGet, "/api/jobs/job-adult", ""); r.Code != http.StatusNotFound {
		t.Fatalf("kid must get 404 for adult job, got %d", r.Code)
	}
	if r := doBearer(kidCreated.Token, http.MethodGet, "/api/jobs/job-empty", ""); r.Code != http.StatusNotFound {
		t.Fatalf("kid must get 404 for empty-slug job, got %d", r.Code)
	}
	if r := doBearer(kidCreated.Token, http.MethodGet, "/api/jobs/job-kids", ""); r.Code != http.StatusOK || strings.Contains(r.Body.String(), "/srv/path") {
		t.Fatalf("kid GET /api/jobs/job-kids must succeed sanitized: %d %s", r.Code, r.Body.String())
	}
	if r := doBearer(writeCreated.Token, http.MethodGet, "/api/jobs?limit=2", ""); r.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs?limit=2 failed: %d", r.Code)
	} else {
		var jl struct {
			Jobs []db.JobRow `json:"jobs"`
		}
		_ = json.Unmarshal(r.Body.Bytes(), &jl)
		if len(jl.Jobs) != 2 {
			t.Fatalf("expected 2 jobs with limit=2, got %d", len(jl.Jobs))
		}
	}

	// 6b. Job removal and clearing require admin + write scope
	if r := doBearer(readCreated.Token, http.MethodPost, "/api/jobs/job-adult/remove", ""); r.Code != http.StatusForbidden {
		t.Fatalf("read token must get 403 on POST /api/jobs/{id}/remove, got %d", r.Code)
	}
	if r := doBearer(readCreated.Token, http.MethodDelete, "/api/jobs", ""); r.Code != http.StatusForbidden {
		t.Fatalf("read token must get 403 on DELETE /api/jobs, got %d", r.Code)
	}
	if r := doBearer(kidCreated.Token, http.MethodPost, "/api/jobs/job-kids/remove", ""); r.Code != http.StatusForbidden {
		t.Fatalf("kid write token must get 403 on POST /api/jobs/{id}/remove, got %d", r.Code)
	}
	if r := doBearer(kidCreated.Token, http.MethodDelete, "/api/jobs", ""); r.Code != http.StatusForbidden {
		t.Fatalf("kid write token must get 403 on DELETE /api/jobs, got %d", r.Code)
	}
	if r := doBearer(readCreated.Token, http.MethodPost, "/api/jobs/cancel-queued", ""); r.Code != http.StatusForbidden {
		t.Fatalf("read token must get 403 on POST /api/jobs/cancel-queued, got %d", r.Code)
	}
	if r := doBearer(kidCreated.Token, http.MethodPost, "/api/jobs/cancel-queued", ""); r.Code != http.StatusForbidden {
		t.Fatalf("kid write token must get 403 on POST /api/jobs/cancel-queued, got %d", r.Code)
	}
	if r := doBearer(readCreated.Token, http.MethodPost, "/api/books/align-bulk", `{"all_ready":true}`); r.Code != http.StatusForbidden {
		t.Fatalf("read token must get 403 on POST /api/books/align-bulk, got %d", r.Code)
	}
	if r := doBearer(kidCreated.Token, http.MethodPost, "/api/books/align-bulk", `{"all_ready":true}`); r.Code != http.StatusForbidden {
		t.Fatalf("kid write token must get 403 on POST /api/books/align-bulk, got %d", r.Code)
	}
	if r := doBearer(writeCreated.Token, http.MethodPost, "/api/jobs/job-adult/remove", ""); r.Code != http.StatusOK {
		t.Fatalf("admin write token POST /api/jobs/{id}/remove failed: %d %s", r.Code, r.Body.String())
	}
	if r := doBearer(writeCreated.Token, http.MethodDelete, "/api/jobs", ""); r.Code != http.StatusOK {
		t.Fatalf("admin write token DELETE /api/jobs failed: %d %s", r.Code, r.Body.String())
	}

	// 7. Interactive revoke invalidates token immediately
	rec = doProxy("dad@family.test", http.MethodDelete, "/api/me/tokens/"+readCreated.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("interactive revoke failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doBearer(readCreated.Token, http.MethodGet, "/api/books", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token must get 401, got %d", rec.Code)
	}
}
