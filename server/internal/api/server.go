package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/scanner"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type Server struct {
	Cfg          config.Config
	DB           *db.DB
	Lib          *library.Service
	Scanner      *scanner.Service
	Worker       worker.ConversionWorker
	RemoteBroker *worker.RemoteBroker
	Jobs         *jobs.Manager
	Prep         *prep.Service
	Hub          *events.Hub
	Auth         *auth.Authenticator
	Discover     *discover.Service
	Transcode    *library.TranscodeCache
	Mux          *http.ServeMux
	DistFS       fs.FS // optional override for embedded web assets (tests)

	importMu          sync.Mutex
	renderMu          sync.Mutex
	sseMu             sync.Mutex
	sseTotal          int
	sseByUser         map[string]int
	convertWaitMu     sync.Mutex
	convertWaitTotal  int
	convertWaitByUser map[string]int
	uploadMu          sync.Mutex
	uploadLocks       map[string]*sync.Mutex
	enrichMu          sync.Mutex
	inflightGutenberg map[int]bool
	bgCtx               context.Context
	bgCancel            context.CancelFunc
	bgWg                sync.WaitGroup
	setupMu               sync.Mutex
	setupCode             string
	authLimiter           *authFailureLimiter
	ipAccountLimiter      *authFailureLimiter
	accountLimiter        *authFailureLimiter
	passwordChangeLimiter *authFailureLimiter
	liveActivityMu      sync.Mutex
	liveActivity        map[string]liveActivityEntry
	liveActivityLastPub map[string]time.Time
	liveActivityTTL     time.Duration
	nowFunc             func() time.Time
}

var (
	safeVoiceRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}(?:=[1-9][0-9]{0,3})?(?:,[A-Za-z0-9_-]{1,40}(?:=[1-9][0-9]{0,3})?){0,7}$`)
	safeLangRe  = regexp.MustCompile(`^[a-z]$`)
)

func isValidVoiceSpec(v string) bool {
	return len(v) > 0 && len(v) <= 120 && safeVoiceRe.MatchString(v)
}

func validateVoiceConfig(voice, lang string, speed float64) (string, string, error) {
	v := strings.TrimSpace(voice)
	if v != "" && !isValidVoiceSpec(v) {
		return "", "", fmt.Errorf("invalid voice %q", v)
	}
	l := strings.TrimSpace(lang)
	if l != "" && !safeLangRe.MatchString(l) {
		return "", "", fmt.Errorf("invalid lang %q", l)
	}
	if speed != 0 && (math.IsNaN(speed) || math.IsInf(speed, 0) || speed < 0.5 || speed > 2.0) {
		return "", "", fmt.Errorf("speed must be between 0.5 and 2.0")
	}
	return v, l, nil
}

var kokoroVoices = []model.VoiceOption{
	{ID: "bm_lewis", Name: "Lewis", Label: "Lewis (British Male)", Lang: "b", Gender: "male"},
	{ID: "bm_george", Name: "George", Label: "George (British Male)", Lang: "b", Gender: "male"},
	{ID: "bm_daniel", Name: "Daniel", Label: "Daniel (British Male)", Lang: "b", Gender: "male"},
	{ID: "bm_fable", Name: "Fable", Label: "Fable (British Male)", Lang: "b", Gender: "male"},
	{ID: "bf_emma", Name: "Emma", Label: "Emma (British Female)", Lang: "b", Gender: "female"},
	{ID: "bf_alice", Name: "Alice", Label: "Alice (British Female)", Lang: "b", Gender: "female"},
	{ID: "bf_isabella", Name: "Isabella", Label: "Isabella (British Female)", Lang: "b", Gender: "female"},
	{ID: "bf_lily", Name: "Lily", Label: "Lily (British Female)", Lang: "b", Gender: "female"},
	{ID: "am_michael", Name: "Michael", Label: "Michael (American Male)", Lang: "a", Gender: "male"},
	{ID: "am_fenrir", Name: "Fenrir", Label: "Fenrir (American Male)", Lang: "a", Gender: "male"},
	{ID: "am_puck", Name: "Puck", Label: "Puck (American Male)", Lang: "a", Gender: "male"},
	{ID: "am_eric", Name: "Eric", Label: "Eric (American Male)", Lang: "a", Gender: "male"},
	{ID: "am_liam", Name: "Liam", Label: "Liam (American Male)", Lang: "a", Gender: "male"},
	{ID: "am_onyx", Name: "Onyx", Label: "Onyx (American Male)", Lang: "a", Gender: "male"},
	{ID: "am_adam", Name: "Adam", Label: "Adam (American Male)", Lang: "a", Gender: "male"},
	{ID: "af_heart", Name: "Heart", Label: "Heart (American Female)", Lang: "a", Gender: "female"},
	{ID: "af_bella", Name: "Bella", Label: "Bella (American Female)", Lang: "a", Gender: "female"},
	{ID: "af_nova", Name: "Nova", Label: "Nova (American Female)", Lang: "a", Gender: "female"},
	{ID: "af_sarah", Name: "Sarah", Label: "Sarah (American Female)", Lang: "a", Gender: "female"},
	{ID: "af_sky", Name: "Sky", Label: "Sky (American Female)", Lang: "a", Gender: "female"},
	{ID: "af_river", Name: "River", Label: "River (American Female)", Lang: "a", Gender: "female"},
}

func New(cfg config.Config, database *db.DB, lib *library.Service, w worker.ConversionWorker, broker *worker.RemoteBroker, jm *jobs.Manager, p *prep.Service, hub *events.Hub) *Server {
	bgCtx, bgCancel := context.WithCancel(context.Background())
	s := &Server{
		Cfg:               cfg,
		DB:                database,
		Lib:               lib,
		Worker:            w,
		RemoteBroker:      broker,
		Jobs:              jm,
		Prep:              p,
		Hub:               hub,
		Auth:              auth.NewAuthenticator(cfg, database),
		setupCode:         newSetupCode(),
		Discover:          discover.New(cfg, database),
		Transcode:         library.NewTranscodeCache(cfg.CacheDir, cfg.TranscodeCacheMaxGB),
		Mux:               http.NewServeMux(),
		sseByUser:         map[string]int{},
		convertWaitByUser: map[string]int{},
		uploadLocks:       map[string]*sync.Mutex{},
		inflightGutenberg: map[int]bool{},
		bgCtx:             bgCtx,
		bgCancel:          bgCancel,
		authLimiter:           newAuthFailureLimiter(),
		ipAccountLimiter:      newAuthFailureLimiterWithLimit(authFailureWindow, ipAccountFailureMaxAttempts),
		accountLimiter:        newAuthFailureLimiterWithLimit(authFailureWindow, accountFailureMaxAttempts),
		passwordChangeLimiter: newAuthFailureLimiterWithLimit(authFailureWindow, passwordChangeFailureMaxAttempts),
	}
	if jm != nil {
		jm.MetadataEnricher = func(ctx context.Context, params map[string]any, updateProgress func(int, string)) (any, error) {
			res, err := s.Discover.EnrichMetadataJob(ctx, s.Lib, s.Hub, params, updateProgress)
			if er, ok := res.(discover.EnrichMetadataResult); ok {
				for _, slug := range er.UpdatedSlugs {
					s.markPublishedM4BStale(slug)
				}
			}
			return res, err
		}
	}
	s.routes()
	if s.Cfg.CacheDir != "" {
		pruneStaleUploadSessions(filepath.Join(s.Cfg.CacheDir, "uploads"), uploadSessionTTL)
	}
	return s
}

func (s *Server) Close() {
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bgWg.Wait()
	if s.Discover != nil {
		s.Discover.Close()
	}
}

func (s *Server) goBackground(fn func(context.Context)) {
	ctx := s.bgCtx
	if ctx == nil {
		ctx = context.Background()
	}
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		fn(ctx)
	}()
}

func (s *Server) SetScanner(sc *scanner.Service) {
	s.Scanner = sc
}

const (
	// EPUBs can carry script, and foliate-js renders them in same-origin blob: iframes
	// (its sandbox must allow scripts for WebKit), so CSP is the only thing stopping a
	// book from running JS as the signed-in user. script-src must stay 'self' only:
	// never add 'unsafe-inline' or blob: to it. blob:/data: elsewhere are for EPUB
	// stylesheets, images, fonts, and offline audio.
	contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline' blob:; " +
		"img-src 'self' blob: data:; font-src 'self' blob: data:; media-src 'self' blob: data:; " +
		"connect-src 'self' blob: data:; frame-src 'self' blob:; worker-src 'self'; " +
		"object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

	maxAuthBodyBytes      = 16 << 10  // Auth & credential JSON bodies (login, setup, invites, passwords)
	maxJSONBodyBytes      = 8 << 20   // JSON API bodies (scripts, lexicons, annotations)
	maxChapterUploadBytes = 512 << 20 // Remote worker chapter M4A + metadata upload
	maxUploadBytes        = 512 << 20 // EPUB upload
	maxChunkBytes         = 90 << 20  // Chunked audiobook upload (safely under Cloudflare's 100 MB cap)
	maxSessionBytes       = 8 << 30   // Max total bytes in one chunked upload session (8 GB)
)

func (s *Server) Handler() http.Handler {
	devOrigin := strings.TrimSpace(s.Cfg.DevOrigin)
	csrf := http.NewCrossOriginProtection()
	if devOrigin != "" {
		if err := csrf.AddTrustedOrigin(devOrigin); err != nil {
			log.Printf("ignoring invalid VARROVOX_DEV_ORIGIN %q: %v", devOrigin, err)
			devOrigin = ""
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		cleanAPIPath := path.Clean(r.URL.Path)
		if r.Body != nil && r.Body != http.NoBody {
			limit := int64(maxJSONBodyBytes)
			if strings.HasPrefix(cleanAPIPath, "/api/auth/") ||
				(strings.HasPrefix(cleanAPIPath, "/api/users/") && (strings.HasSuffix(cleanAPIPath, "/password") || strings.HasSuffix(cleanAPIPath, "/invite"))) {
				limit = maxAuthBodyBytes
			} else if cleanAPIPath == "/api/books/import" {
				limit = maxUploadBytes
			} else if strings.HasPrefix(cleanAPIPath, "/api/uploads/") && strings.HasSuffix(cleanAPIPath, "/chunk") {
				limit = maxChunkBytes
			} else if strings.HasPrefix(cleanAPIPath, "/worker/leases/") && strings.HasSuffix(cleanAPIPath, "/result") {
				limit = maxChapterUploadBytes
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		if devOrigin != "" {
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Origin", devOrigin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Cf-Access-Jwt-Assertion, Cf-Access-Authenticated-User-Email")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if err := csrf.Check(r); err != nil {
			writeErr(w, http.StatusForbidden, fmt.Errorf("cross-origin request blocked: %w", err))
			return
		}
		// Authenticate all /api/* routes except public auth/health endpoints (/api/health,
		// /api/auth/status, /api/auth/setup, /api/auth/login, /api/auth/logout, /api/auth/invite/*).
		// Static SPA assets (/, manifest, icons, JS/CSS) stay accessible so the login UI renders
		// and iOS PWA icon/manifest fetches (which omit cookies) always succeed.
		if strings.HasPrefix(cleanAPIPath, "/api/") && !isPublicAuthAPIPath(cleanAPIPath) {
			rateLimitAuth := s.shouldRateLimitAuth(r)
			if rateLimitAuth && !s.checkAuthRateLimit(w, r) {
				return
			}
			user, err := s.Auth.Authenticate(r)
			if err != nil {
				if rateLimitAuth {
					s.recordAuthFailure(r)
				}
				writeErr(w, http.StatusUnauthorized, err)
				return
			}
			if user.SessionRefreshed {
				if c, cerr := r.Cookie(auth.SessionCookieName); cerr == nil && strings.TrimSpace(c.Value) != "" {
					w.Header().Set("Cache-Control", "private, no-store")
					s.setSessionCookie(w, r, c.Value, db.DefaultSessionTTL)
				}
			}
			if user.TokenID != "" {
				isReadMethod := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
				if user.TokenScope != "write" && !isReadMethod {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API token is read-only"))
					return
				}
				if cleanAPIPath == "/api/me/sync" || strings.HasPrefix(cleanAPIPath, "/api/me/sync/") {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot access e-reader sync credentials"))
					return
				}
				if (cleanAPIPath == "/api/me/tokens" || strings.HasPrefix(cleanAPIPath, "/api/me/tokens/")) && !isReadMethod {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot create or revoke API tokens; use an interactive session"))
					return
				}
				if strings.HasPrefix(cleanAPIPath, "/api/auth/") {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot manage login credentials or sessions; use an interactive session"))
					return
				}
				if strings.HasPrefix(cleanAPIPath, "/api/users/") && (strings.HasSuffix(cleanAPIPath, "/invite") || strings.HasSuffix(cleanAPIPath, "/password") || strings.HasSuffix(cleanAPIPath, "/sessions")) {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot manage user credentials or sessions; use an interactive session"))
					return
				}
			}
			r = r.WithContext(auth.WithUser(r.Context(), user))
		}
		// KOReader's Spore client concatenates custom_server + "/syncs/progress", so a trailing
		// slash in custom_server yields "/kosync/<token>//syncs/progress". Go's ServeMux answers
		// "//" with 307 Temporary Redirect, which KOReader rejects (expected_status: 200/202/401).
		// Collapse consecutive slashes in-place for /kosync/* without altering ".." segments.
		if strings.HasPrefix(r.URL.Path, "/kosync/") && strings.Contains(r.URL.Path, "//") && !strings.Contains(r.URL.Path, "/..") {
			u := *r.URL
			for strings.Contains(u.Path, "//") {
				u.Path = strings.ReplaceAll(u.Path, "//", "/")
			}
			if u.RawPath != "" && !strings.Contains(strings.ToLower(u.RawPath), "%2f") {
				u.RawPath = ""
			}
			r2 := *r
			r2.URL = &u
			r = &r2
		}
		s.Mux.ServeHTTP(w, r)
	})
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	u := auth.FromContext(r.Context())
	if !u.IsAdmin {
		writeErr(w, http.StatusForbidden, fmt.Errorf("admin access required"))
		return u, false
	}
	return u, true
}

func (s *Server) resolveBookForAccess(slug string) (*db.BookRow, bool) {
	if err := fsutil.ValidateSlug(slug); err != nil {
		return nil, false
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		row, err = s.Lib.SyncBook(slug)
		if err != nil || row == nil {
			return nil, false
		}
	}
	return row, true
}

func (s *Server) canAccessSlug(u auth.User, slug string) bool {
	if err := fsutil.ValidateSlug(slug); err != nil {
		return false
	}
	if u.IsAdmin {
		return true
	}
	row, ok := s.resolveBookForAccess(slug)
	if !ok || row.Hidden {
		return false
	}
	if len(u.AllowedTags) == 0 {
		return true
	}
	return u.CanAccessTags(row.Tags)
}

func (s *Server) authorizeBook(w http.ResponseWriter, r *http.Request, slug string) (auth.User, bool) {
	u := auth.FromContext(r.Context())
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return u, false
	}
	if u.IsAdmin {
		return u, true
	}
	row, ok := s.resolveBookForAccess(slug)
	if !ok || row.Hidden || (len(u.AllowedTags) > 0 && !u.CanAccessTags(row.Tags)) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book %q not found", slug))
		return u, false
	}
	return u, true
}

func (s *Server) visibleBooksForUser(u auth.User) ([]db.BookRow, error) {
	books, err := s.DB.ListBooksForUser(u.ID)
	if err != nil {
		return nil, err
	}
	if u.IsAdmin || len(u.AllowedTags) == 0 {
		return books, nil
	}
	filtered := make([]db.BookRow, 0, len(books))
	for _, b := range books {
		if u.CanAccessTags(b.Tags) {
			filtered = append(filtered, b)
		}
	}
	return filtered, nil
}

func (s *Server) checkEPUBReady(w http.ResponseWriter, slug string, requireExtracted bool) bool {
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		return true // let downstream return 404 if missing on disk
	}
	if !row.HasEPUB && !row.IsLegacy {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books have no EPUB script for this action"))
		return false
	}
	if row.HasEPUB && !row.EpubExtracted {
		if requireExtracted {
			writeErr(w, http.StatusConflict, fmt.Errorf("prepare/extract this external EPUB first via POST /api/books/%s/prepare", slug))
			return false
		}
		epubPath, epErr := s.Lib.ResolveSourceEbook(slug)
		if epErr != nil || epubPath == "" {
			writeErr(w, http.StatusConflict, fmt.Errorf("source ebook unavailable (external volume may be offline)"))
			return false
		}
		if _, stErr := os.Stat(epubPath); stErr != nil {
			writeErr(w, http.StatusConflict, fmt.Errorf("source ebook unavailable (external volume may be offline)"))
			return false
		}
	}
	return true
}

func (s *Server) ensureExtractableEPUB(w http.ResponseWriter, slug string) bool {
	return s.checkEPUBReady(w, slug, false)
}

func (s *Server) requireExtractedEPUB(w http.ResponseWriter, slug string) bool {
	return s.checkEPUBReady(w, slug, true)
}

func (s *Server) markPublishedM4BStale(slug string) bool {
	if s.DB == nil || s.Lib == nil {
		return false
	}
	pub, _ := s.DB.GetPublishedExport(slug, "m4b")
	if pub == nil || !s.Lib.IsPathInsidePublishDir(pub.DestPath) {
		return false
	}
	if s.Jobs != nil {
		s.Jobs.BumpPublishGen(slug)
	}
	_ = s.DB.MarkPublishedExportStale(slug, "m4b", true)
	return true
}

func isReaderVisibleJobKind(kind string) bool {
	return kind == model.JobKindRender || kind == model.JobKindExtract
}

func sanitizeJobForUser(u auth.User, j db.JobRow) db.JobRow {
	if u.IsAdmin {
		return j
	}
	j.ParamsJSON = ""
	j.ResultJSON = ""
	if j.Error != "" {
		j.Error = "Operation failed"
	}
	return j
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func (s *Server) routes() {
	m := s.Mux
	m.HandleFunc("GET /api/health", s.handleHealth)
	m.HandleFunc("GET /api/meta", s.handleMeta)

	// Built-in local authentication, first-run setup, session lifecycle, and one-time invites
	m.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	m.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	m.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	m.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	m.HandleFunc("POST /api/auth/logout-all", s.handleAuthLogoutAll)
	m.HandleFunc("POST /api/auth/password", s.handleAuthChangePassword)
	m.HandleFunc("POST /api/auth/invite/inspect", s.handleInspectAuthInvite)
	m.HandleFunc("POST /api/auth/invite/accept", s.handleAcceptAuthInvite)

	m.HandleFunc("GET /api/books", s.handleListBooks)
	m.HandleFunc("POST /api/books/sync", s.handleSyncBooks)
	m.HandleFunc("POST /api/books/bulk", s.handleBulkBooksOrganize)
	m.HandleFunc("POST /api/books/align-bulk", s.handleBulkAlign)
	m.HandleFunc("POST /api/books/import", s.handleImportBook)
	m.HandleFunc("POST /api/books/import-audio", s.handleImportAudio)
	m.HandleFunc("POST /api/uploads/init", s.handleUploadInit)
	m.HandleFunc("POST /api/uploads/{id}/chunk", s.handleUploadChunk)
	m.HandleFunc("DELETE /api/uploads/{id}", s.handleUploadDelete)
	m.HandleFunc("GET /api/books/{slug}", s.handleGetBook)
	m.HandleFunc("DELETE /api/books/{slug}", s.handleDeleteBook)
	m.HandleFunc("POST /api/books/{slug}/prepare", s.handlePrepareBook)
	m.HandleFunc("POST /api/books/{slug}/hide", s.handleHideBook)
	m.HandleFunc("POST /api/books/{slug}/unhide", s.handleUnhideBook)
	m.HandleFunc("POST /api/books/{slug}/reset-state", s.handleResetExternalBookState)
	m.HandleFunc("POST /api/books/{slug}/link", s.handleLinkBook)
	m.HandleFunc("POST /api/books/{slug}/unlink", s.handleUnlinkBook)
	m.HandleFunc("PATCH /api/books/{slug}/config", s.handlePatchBookConfig)
	m.HandleFunc("PUT /api/books/{slug}/series", s.handleSetBookSeries)

	m.HandleFunc("GET /api/series", s.handleListSeries)
	m.HandleFunc("POST /api/series", s.handleCreateSeries)
	m.HandleFunc("GET /api/series/{slug}", s.handleGetSeries)
	m.HandleFunc("PATCH /api/series/{slug}", s.handleUpdateSeries)
	m.HandleFunc("DELETE /api/series/{slug}", s.handleDeleteSeries)
	m.HandleFunc("POST /api/series/{slug}/merge", s.handleMergeSeries)
	m.HandleFunc("PUT /api/series/{slug}/books", s.handleSetSeriesBooks)
	m.HandleFunc("POST /api/series/{slug}/sync-order", s.handleSyncSeriesOrder)
	m.HandleFunc("POST /api/series/{slug}/tags", s.handleBulkTagSeries)

	m.HandleFunc("GET /api/collections", s.handleListCollections)
	m.HandleFunc("POST /api/collections", s.handleCreateCollection)
	m.HandleFunc("GET /api/collections/{slug}", s.handleGetCollection)
	m.HandleFunc("PATCH /api/collections/{slug}", s.handleUpdateCollection)
	m.HandleFunc("DELETE /api/collections/{slug}", s.handleDeleteCollection)
	m.HandleFunc("POST /api/collections/{slug}/items", s.handleModifyCollectionItems)
	m.HandleFunc("DELETE /api/collections/{slug}/items", s.handleModifyCollectionItems)
	m.HandleFunc("POST /api/collections/{slug}/tags", s.handleBulkTagCollection)

	m.HandleFunc("GET /api/authors", s.handleListAuthors)
	m.HandleFunc("GET /api/authors/{slug}", s.handleGetAuthor)
	m.HandleFunc("PATCH /api/authors/{slug}", s.handleUpdateAuthor)
	m.HandleFunc("POST /api/authors/{slug}/merge", s.handleMergeAuthor)
	m.HandleFunc("POST /api/authors/{slug}/swap-narrator", s.handleSwapAuthorToNarrator)

	m.HandleFunc("GET /api/libraries", s.handleListLibraries)
	m.HandleFunc("PATCH /api/libraries/settings", s.handleUpdateLibrarySettings)
	m.HandleFunc("POST /api/libraries", s.handleCreateLibrary)
	m.HandleFunc("PATCH /api/libraries/{id}", s.handleUpdateLibrary)
	m.HandleFunc("DELETE /api/libraries/{id}", s.handleDeleteLibrary)
	m.HandleFunc("POST /api/libraries/scan", s.handleScanLibraries)
	m.HandleFunc("POST /api/libraries/reorganize", s.handleReorganizeLibraries)
	m.HandleFunc("GET /api/libraries/cleanup", s.handleCleanupSuggestions)
	m.HandleFunc("GET /api/libraries/browse", s.handleBrowseLibraryDirs)
	m.HandleFunc("GET /api/libraries/hidden", s.handleListHiddenBooks)
	m.HandleFunc("GET /api/libraries/missing", s.handleListMissingBooks)
	m.HandleFunc("POST /api/libraries/missing/prune", s.handlePruneMissingBooks)
	m.HandleFunc("GET /api/libraries/matches", s.handleListMatchSuggestions)
	m.HandleFunc("POST /api/libraries/matches/accept-all", s.handleAcceptAllMatchSuggestions)
	m.HandleFunc("POST /api/libraries/matches/{id}/accept", s.handleAcceptMatchSuggestion)
	m.HandleFunc("POST /api/libraries/matches/{id}/dismiss", s.handleDismissMatchSuggestion)
	m.HandleFunc("POST /api/books/{slug}/fetch-summary", s.handleFetchBookSummary)
	m.HandleFunc("GET /api/books/{slug}/metadata/search", s.handleSearchBookMetadata)
	m.HandleFunc("POST /api/books/{slug}/metadata/apply", s.handleApplyBookMetadata)
	m.HandleFunc("POST /api/metadata/candidate-detail", s.handleEnrichMetadataCandidate)
	m.HandleFunc("GET /api/metadata/preview-cover", s.handleMetadataPreviewCover)
	m.HandleFunc("GET /api/metadata/stats", s.handleMetadataStats)
	m.HandleFunc("POST /api/metadata/enrich", s.handleStartMetadataEnrich)
	m.HandleFunc("GET /api/books/{slug}/cover", s.handleCover)
	m.HandleFunc("POST /api/books/{slug}/cover", s.handleUploadBookCover)

	m.HandleFunc("GET /api/books/{slug}/scan", s.handleGetScan)
	m.HandleFunc("POST /api/books/{slug}/scan", s.handleRunScan)

	m.HandleFunc("GET /api/books/{slug}/lexicon", s.handleGetBookLexicon)
	m.HandleFunc("PUT /api/books/{slug}/lexicon", s.handlePutBookLexicon)
	m.HandleFunc("GET /api/books/{slug}/recommended-lexicons", s.handleRecommendedLexicons)
	m.HandleFunc("GET /api/lexicons", s.handleListLexicons)
	m.HandleFunc("GET /api/lexicons/{name}", s.handleGetSharedLexicon)
	m.HandleFunc("PUT /api/lexicons/{name}", s.handlePutSharedLexicon)

	m.HandleFunc("GET /api/books/{slug}/chapters/{file}/script", s.handleGetScript)
	m.HandleFunc("PATCH /api/books/{slug}/chapters/{file}/script", s.handlePatchScript)

	m.HandleFunc("POST /api/books/{slug}/say", s.handleSay)
	m.HandleFunc("POST /api/books/{slug}/proof", s.handleProof)
	m.HandleFunc("GET /api/books/{slug}/preview/{name}", s.handlePreviewAudio)

	m.HandleFunc("POST /api/books/{slug}/prep", s.handleStartPrep)
	m.HandleFunc("GET /api/books/{slug}/proposals", s.handleListProposals)
	m.HandleFunc("POST /api/books/{slug}/proposals/apply-all", s.handleApplyAllProposals)
	m.HandleFunc("POST /api/books/{slug}/proposals/{id}/apply", s.handleApplyProposal)

	m.HandleFunc("POST /api/books/{slug}/render", s.handleStartRender)
	m.HandleFunc("POST /api/books/{slug}/align", s.handleStartAlign)
	m.HandleFunc("POST /api/books/{slug}/revert-tts", s.handleRevertToTTS)
	m.HandleFunc("POST /api/books/{slug}/hotfix", s.handleHotfix)
	m.HandleFunc("POST /api/books/{slug}/package", s.handleStartPackage)

	m.HandleFunc("GET /api/books/{slug}/segmented.epub", s.handleSegmentedEPUB)
	m.HandleFunc("GET /api/books/{slug}/epub/manifest", s.handleEPUBManifest)
	m.HandleFunc("GET /api/books/{slug}/epub/file", s.handleEPUBFile)
	m.HandleFunc("GET /api/books/{slug}/segments", s.handleGetSegments)
	m.HandleFunc("GET /api/books/{slug}/alignment", s.handleGetAlignment)
	m.HandleFunc("GET /api/books/{slug}/audio/{file}", s.handleServeAudio)
	m.HandleFunc("GET /api/books/{slug}/exports/{format}", s.handleDownloadExport)
	m.HandleFunc("POST /api/books/{slug}/export-dir", s.handleExportToDir)

	m.HandleFunc("GET /api/books/{slug}/progress", s.handleGetProgress)
	m.HandleFunc("PUT /api/books/{slug}/progress", s.handlePutProgress)
	m.HandleFunc("DELETE /api/books/{slug}/progress", s.handleDeleteProgress)
	m.HandleFunc("GET /api/books/{slug}/kobo", s.handleGetBookKobo)
	m.HandleFunc("PUT /api/books/{slug}/kobo", s.handlePutBookKobo)

	m.HandleFunc("GET /api/books/{slug}/annotations", s.handleListAnnotations)
	m.HandleFunc("POST /api/books/{slug}/annotations", s.handleCreateAnnotation)
	m.HandleFunc("PATCH /api/books/{slug}/annotations/{id}", s.handleUpdateAnnotation)
	m.HandleFunc("DELETE /api/books/{slug}/annotations/{id}", s.handleDeleteAnnotation)
	m.HandleFunc("GET /api/books/{slug}/annotations.md", s.handleExportAnnotationsMD)

	m.HandleFunc("GET /api/jobs", s.handleListJobs)
	m.HandleFunc("DELETE /api/jobs", s.handleClearJobs)
	m.HandleFunc("POST /api/jobs/cancel-queued", s.handleCancelQueuedJobs)
	m.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	m.HandleFunc("POST /api/jobs/{id}/retry", s.handleRetryJob)
	m.HandleFunc("POST /api/jobs/{id}/remove", s.handleRemoveJob)
	m.HandleFunc("DELETE /api/jobs/{id}", s.handleCancelJob)
	m.HandleFunc("GET /api/events", s.handleSSE)

	m.HandleFunc("GET /api/users", s.handleListUsers)
	m.HandleFunc("POST /api/users", s.handleUpsertUser)
	m.HandleFunc("PUT /api/users", s.handleUpsertUser)
	m.HandleFunc("DELETE /api/users/{id}", s.handleDeleteUser)
	m.HandleFunc("POST /api/users/{id}/invite", s.handleCreateUserInvite)
	m.HandleFunc("POST /api/users/{id}/password", s.handleAdminSetUserPassword)
	m.HandleFunc("DELETE /api/users/{id}/sessions", s.handleAdminRevokeUserSessions)
	m.HandleFunc("GET /api/admin/dashboard", s.handleAdminDashboard)
	m.HandleFunc("GET /api/admin/users/{id}/activity", s.handleAdminUserActivity)

	m.HandleFunc("GET /api/discover/search", s.handleDiscoverSearch)
	m.HandleFunc("GET /api/discover/detail", s.handleDiscoverDetail)
	m.HandleFunc("GET /api/discover/cover/{source}/{id}", s.handleDiscoverCover)
	m.HandleFunc("POST /api/discover/import", s.handleDiscoverImport)
	m.HandleFunc("POST /api/discover/sync-catalog", s.handleDiscoverSyncCatalog)

	m.HandleFunc("GET /api/requests", s.handleListRequests)
	m.HandleFunc("POST /api/requests", s.handleCreateRequest)
	m.HandleFunc("PATCH /api/requests/{id}", s.handleUpdateRequest)
	m.HandleFunc("DELETE /api/requests/{id}", s.handleDeleteRequest)

	m.HandleFunc("GET /api/me/sync", s.handleGetMySync)
	m.HandleFunc("POST /api/me/sync/rotate", s.handleRotateMySync)

	m.HandleFunc("GET /api/me/tokens", s.handleListMyTokens)
	m.HandleFunc("POST /api/me/tokens", s.handleCreateMyToken)
	m.HandleFunc("DELETE /api/me/tokens/{id}", s.handleRevokeMyToken)

	// OPDS 1.2 catalog (token-in-path or HTTP Basic Auth)
	m.HandleFunc("GET /opds", s.handleOPDSFeed)
	m.HandleFunc("GET /opds/{token}", s.handleOPDSFeed)
	m.HandleFunc("GET /opds/{token}/series", s.handleOPDSSeriesList)
	m.HandleFunc("GET /opds/{token}/series/{slug}", s.handleOPDSSeriesBooks)
	m.HandleFunc("GET /opds/{token}/authors", s.handleOPDSAuthorsList)
	m.HandleFunc("GET /opds/{token}/authors/{slug}", s.handleOPDSAuthorBooks)
	m.HandleFunc("GET /opds/{token}/collections", s.handleOPDSCollectionsList)
	m.HandleFunc("GET /opds/{token}/collections/{slug}", s.handleOPDSCollectionBooks)
	m.HandleFunc("GET /opds/{token}/books/{slug}/download", s.handleOPDSDownload)
	m.HandleFunc("GET /opds/{token}/books/{slug}/cover", s.handleOPDSCover)

	// KOReader KoSync progress sync API (token-in-path or x-auth-key header)
	m.HandleFunc("POST /kosync/users/create", s.handleKoSyncUsersCreate)
	m.HandleFunc("GET /kosync/users/auth", s.handleKoSyncUsersAuth)
	m.HandleFunc("PUT /kosync/syncs/progress", s.handleKoSyncPutProgress)
	m.HandleFunc("GET /kosync/syncs/progress/{document}", s.handleKoSyncGetProgress)
	m.HandleFunc("POST /kosync/{token}/users/create", s.handleKoSyncUsersCreate)
	m.HandleFunc("GET /kosync/{token}/users/auth", s.handleKoSyncUsersAuth)
	m.HandleFunc("PUT /kosync/{token}/syncs/progress", s.handleKoSyncPutProgress)
	m.HandleFunc("GET /kosync/{token}/syncs/progress/{document}", s.handleKoSyncGetProgress)

	// Kobo native sync API (api_endpoint = https://host/kobo/{token})
	m.HandleFunc("GET /kobo/{token}/v1/initialization", s.handleKoboInit)
	m.HandleFunc("GET /kobo/{token}/v1/library/sync", s.handleKoboLibrarySync)
	m.HandleFunc("GET /kobo/{token}/v1/library/{bookID}/metadata", s.handleKoboMetadata)
	m.HandleFunc("GET /kobo/{token}/v1/library/{bookID}/state", s.handleKoboGetState)
	m.HandleFunc("PUT /kobo/{token}/v1/library/{bookID}/state", s.handleKoboPutState)
	m.HandleFunc("GET /kobo/{token}/download/{slug}", s.handleKoboDownload)
	m.HandleFunc("GET /kobo/{token}/cover/{slug}", s.handleKoboCover)
	m.HandleFunc("GET /kobo/{token}/cover/{slug}/{rest...}", s.handleKoboCover)
	m.HandleFunc("GET /kobo/{token}/v1/{rest...}", s.handleKoboNoop)
	m.HandleFunc("POST /kobo/{token}/v1/{rest...}", s.handleKoboNoop)

	// Pull-based remote render worker API (fail-closed when VARROVOX_WORKER_TOKEN is unset)
	m.HandleFunc("POST /worker/claim", s.handleWorkerClaim)
	m.HandleFunc("GET /worker/leases/{id}/bundle", s.handleWorkerBundle)
	m.HandleFunc("POST /worker/leases/{id}/heartbeat", s.handleWorkerHeartbeat)
	m.HandleFunc("POST /worker/leases/{id}/result", s.handleWorkerResult)
	m.HandleFunc("POST /worker/leases/{id}/fail", s.handleWorkerFail)

	// Offline-accessible license & third-party notices (served locally for air-gapped/LAN deployments)
	m.HandleFunc("GET /legal/license", s.handleLegalLicense)
	m.HandleFunc("GET /legal/notices", s.handleLegalNotices)

	// Embedded Svelte SPA fallback (never catches /api/* or /worker/*)
	m.HandleFunc("/", s.handleSPA)
}

func hasNonEmptyCookie(r *http.Request, name string) bool {
	c, err := r.Cookie(name)
	return err == nil && strings.TrimSpace(c.Value) != ""
}

func acceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segs := strings.Split(part, ";")
		coding := strings.ToLower(strings.TrimSpace(segs[0]))
		if coding != "gzip" {
			continue
		}
		allowed := true
		for _, param := range segs[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				if q, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64); err == nil && q <= 0 {
					allowed = false
				}
			}
		}
		if allowed {
			return true
		}
	}
	return false
}

func isCompressibleEPUBEntry(entryPath string) bool {
	switch strings.ToLower(path.Ext(entryPath)) {
	case ".xml", ".xhtml", ".html", ".htm", ".css", ".svg", ".opf", ".ncx", ".smil", ".json", ".txt", ".js", ".ttf", ".otf":
		return true
	default:
		return false
	}
}

func writeMaybeGzip(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.Header().Add("Vary", "Accept-Encoding")
	if len(body) >= 1024 && acceptsGzip(r) {
		var buf bytes.Buffer
		gw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err == nil {
			_, werr := gw.Write(body)
			cerr := gw.Close()
			if werr == nil && cerr == nil && buf.Len() < len(body) {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
				w.WriteHeader(status)
				_, _ = w.Write(buf.Bytes())
				return
			}
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeJSONCompressed(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	raw = append(raw, '\n')
	w.Header().Set("Content-Type", "application/json")
	writeMaybeGzip(w, r, status, raw)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode response"}` + "\n"))
		return
	}
	raw = append(raw, '\n')
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// writeSafeErr logs internal errors server-side and returns a sanitized message to non-admin users
// so host filesystem paths or SQLite internals are never exposed to readers.
func writeSafeErr(w http.ResponseWriter, status int, u auth.User, err error, publicMsg string) {
	if err == nil {
		return
	}
	if status >= 500 || !u.IsAdmin {
		log.Printf("[api] status=%d user=%s err=%v", status, u.ID, err)
	}
	if u.IsAdmin {
		writeErr(w, status, err)
		return
	}
	if publicMsg == "" {
		publicMsg = http.StatusText(status)
	}
	writeErr(w, status, errors.New(publicMsg))
}
