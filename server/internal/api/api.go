package api

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/scanner"
	"github.com/varrovox/varrovox/server/internal/watch"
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
	Hub          *jobs.Hub
	Auth         *auth.Authenticator
	Discover     *discover.Service
	Mux          *http.ServeMux

	transcode           *transcodeCache
	importMu              sync.Mutex
	inflightGutenberg     map[int]bool
	MetadataEnrichDelay   time.Duration
	MaxChapterUploadBytes int64 // overrides DefaultMaxChapterUploadBytes when > 0 (tests)
}

type VoiceOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Label  string `json:"label"`
	Lang   string `json:"lang"`
	Gender string `json:"gender"`
}

var (
	safeVoiceRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}(?:=[1-9][0-9]{0,3})?(?:,[A-Za-z0-9_-]{1,40}(?:=[1-9][0-9]{0,3})?){0,7}$`)
	safeLangRe  = regexp.MustCompile(`^[a-z]$`)
)

func isValidVoiceSpec(v string) bool {
	return len(v) > 0 && len(v) <= 120 && safeVoiceRe.MatchString(v)
}

var kokoroVoices = []VoiceOption{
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

func New(cfg config.Config, database *db.DB, lib *library.Service, w worker.ConversionWorker, jm *jobs.Manager, p *prep.Service, hub *jobs.Hub) *Server {
	var broker *worker.RemoteBroker
	if hw, ok := w.(*worker.HybridWorker); ok {
		broker = hw.Broker
	}
	if lib != nil && lib.CacheDir == "" && cfg.CacheDir != "" {
		lib.CacheDir = cfg.CacheDir
	}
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
		Discover:          discover.New(cfg, database),
		Mux:               http.NewServeMux(),
		transcode:         newTranscodeCache(cfg.CacheDir, cfg.TranscodeCacheMaxGB),
		inflightGutenberg: map[int]bool{},
	}
	if jm != nil {
		jm.MetadataEnricher = s.enrichMetadataJob
	}
	s.routes()
	return s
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
		"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

	maxJSONBodyBytes             = 8 << 20   // JSON API bodies (scripts, lexicons, annotations)
	DefaultMaxChapterUploadBytes = 512 << 20 // Remote worker chapter M4A + metadata upload
	maxUploadBytes               = 512 << 20 // EPUB upload
	maxChunkBytes                = 90 << 20  // Chunked audiobook upload (safely under Cloudflare's 100 MB cap)
	maxSessionBytes              = 8 << 30   // Max total bytes in one chunked upload session (8 GB)
)

func (s *Server) Handler() http.Handler {
	devOrigin := os.Getenv("VARROVOX_DEV_ORIGIN")
	if devOrigin == "" {
		devOrigin = os.Getenv("E2A_DEV_ORIGIN")
	}
	csrf := http.NewCrossOriginProtection()
	if devOrigin != "" {
		_ = csrf.AddTrustedOrigin(devOrigin)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Body != nil && r.Body != http.NoBody {
			limit := int64(maxJSONBodyBytes)
			if r.URL.Path == "/api/books/import" {
				limit = maxUploadBytes
			} else if strings.HasPrefix(r.URL.Path, "/api/uploads/") && strings.HasSuffix(r.URL.Path, "/chunk") {
				limit = maxChunkBytes
			} else if strings.HasPrefix(r.URL.Path, "/worker/leases/") && strings.HasSuffix(r.URL.Path, "/result") {
				limit = s.MaxChapterUploadBytes
				if limit <= 0 {
					limit = DefaultMaxChapterUploadBytes
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		if devOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", devOrigin)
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
		// Authenticate all /api/* routes except /api/health (used by container healthchecks).
		// Static SPA assets (/, manifest, icons, JS/CSS) stay accessible so iOS PWA icon/manifest
		// fetches (which omit cookies) always succeed while Cloudflare Access gates the domain.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/health" {
			user, err := s.Auth.Authenticate(r)
			if err != nil {
				writeErr(w, http.StatusUnauthorized, err)
				return
			}
			if user.TokenID != "" {
				cleanPath := path.Clean(r.URL.Path)
				isReadMethod := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
				if user.TokenScope == "read" && !isReadMethod {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API token is read-only"))
					return
				}
				if cleanPath == "/api/me/sync" || strings.HasPrefix(cleanPath, "/api/me/sync/") {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot access e-reader sync credentials"))
					return
				}
				if (cleanPath == "/api/me/tokens" || strings.HasPrefix(cleanPath, "/api/me/tokens/")) && !isReadMethod {
					writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot create or revoke API tokens; use an interactive session"))
					return
				}
			}
			r = r.WithContext(auth.WithUser(r.Context(), user))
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

func (s *Server) canAccessSlug(u auth.User, slug string) bool {
	if u.IsAdmin {
		return true
	}
	if slug == "" {
		return false
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		row, err = s.Lib.SyncBook(slug)
		if err != nil || row == nil {
			return false
		}
	}
	if row.Hidden {
		return false
	}
	if len(u.AllowedTags) == 0 {
		return true
	}
	return u.CanAccessTags(row.Tags)
}

func (s *Server) authorizeBook(w http.ResponseWriter, r *http.Request, slug string) (auth.User, bool) {
	u := auth.FromContext(r.Context())
	if u.IsAdmin {
		return u, true
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		row, err = s.Lib.SyncBook(slug)
		if err != nil || row == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("book %q not found", slug))
			return u, false
		}
	}
	if row.Hidden {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book %q not found", slug))
		return u, false
	}
	if len(u.AllowedTags) > 0 && !u.CanAccessTags(row.Tags) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("book %q is not available on your shelf", slug))
		return u, false
	}
	return u, true
}

// ensureExtractableEPUB validates that a book has an EPUB that is either already extracted
// or backed by a reachable external source file (so background jobs can auto-extract seamlessly).
func (s *Server) ensureExtractableEPUB(w http.ResponseWriter, slug string) bool {
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		return true // let downstream return 404 if missing on disk
	}
	if !row.HasEPUB && !row.IsLegacy {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books have no EPUB script for this action"))
		return false
	}
	if row.HasEPUB && !row.EpubExtracted {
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

// requireExtractedEPUB rejects TTS/Prep/Scan/Say/Proof actions on audio-only or not-yet-prepared external EPUBs.
func (s *Server) requireExtractedEPUB(w http.ResponseWriter, slug string) bool {
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		return true // let downstream return 404 if missing on disk
	}
	if !row.HasEPUB && !row.IsLegacy {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books have no EPUB script for this action"))
		return false
	}
	if row.HasEPUB && !row.EpubExtracted {
		writeErr(w, http.StatusConflict, fmt.Errorf("prepare/extract this external EPUB first via POST /api/books/%s/prepare", slug))
		return false
	}
	return true
}

func sanitizeJobForUser(u auth.User, j db.JobRow) db.JobRow {
	if u.IsAdmin {
		return j
	}
	j.ParamsJSON = ""
	j.ResultJSON = ""
	return j
}

func allowsCompatAAC(ext string) bool {
	switch strings.ToLower(ext) {
	case ".ogg", ".oga", ".opus", ".flac", ".wav", ".wma", ".aac":
		return true
	default:
		return false
	}
}

func (s *Server) routes() {
	m := s.Mux
	m.HandleFunc("GET /api/health", s.handleHealth)
	m.HandleFunc("GET /api/meta", s.handleMeta)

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

	// Library Organization: Series, Collections, Authors, Cleanup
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

	// External library roots (Plex / Jellyfin / Audiobookshelf / Calibre mounts)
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

	// External catalog discovery & family book requests
	m.HandleFunc("GET /api/discover/search", s.handleDiscoverSearch)
	m.HandleFunc("GET /api/discover/detail", s.handleDiscoverDetail)
	m.HandleFunc("GET /api/discover/cover/{source}/{id}", s.handleDiscoverCover)
	m.HandleFunc("POST /api/discover/import", s.handleDiscoverImport)
	m.HandleFunc("POST /api/discover/sync-catalog", s.handleDiscoverSyncCatalog)

	m.HandleFunc("GET /api/requests", s.handleListRequests)
	m.HandleFunc("POST /api/requests", s.handleCreateRequest)
	m.HandleFunc("PATCH /api/requests/{id}", s.handleUpdateRequest)
	m.HandleFunc("DELETE /api/requests/{id}", s.handleDeleteRequest)

	// Per-user e-reader sync token management
	m.HandleFunc("GET /api/me/sync", s.handleGetMySync)
	m.HandleFunc("POST /api/me/sync/rotate", s.handleRotateMySync)

	// Per-user scoped personal API tokens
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

	// Embedded Svelte SPA fallback (never catches /api/* or /worker/*)
	m.HandleFunc("/", s.handleSPA)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.Ping(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("database unavailable"))
		return
	}
	st := s.Worker.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"auth_mode": s.Auth.Mode,
		"worker": map[string]any{
			"running": st.Running,
			"mode":    st.Mode,
		},
	})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	var lexs []library.SharedLexiconSummary
	if user.IsAdmin {
		lexs, _ = s.Lib.ListSharedLexicons()
	} else {
		lexs = []library.SharedLexiconSummary{}
	}
	books, _ := s.DB.ListBooks()
	tagSet := map[string]bool{}
	allTags := []string{}
	visibleBooks := make([]db.BookRow, 0, len(books))
	for _, b := range books {
		if !user.CanAccessTags(b.Tags) {
			continue
		}
		visibleBooks = append(visibleBooks, b)
		for _, t := range b.Tags {
			if !tagSet[t] {
				tagSet[t] = true
				allTags = append(allTags, t)
			}
		}
	}
	sort.Strings(allTags)
	allGenres := db.CollectLibraryGenres(visibleBooks)
	pendingRequests := 0
	gutenbergCount := 0
	if user.IsAdmin {
		pendingRequests, _ = s.DB.CountPendingBookRequests()
		gutenbergCount, _, _, _ = s.Discover.CatalogInfo()
	} else if reqs, err := s.DB.ListBookRequests(user.ID, false); err == nil {
		for _, rq := range reqs {
			if rq.Status == "pending" {
				pendingRequests++
			}
		}
	}
	workerStatus := s.Worker.Status()
	externalLibCount := 0
	pendingMatchesCount := 0
	missingBooksCount := 0
	if !user.IsAdmin {
		workerStatus.Remote = nil
	} else {
		if roots, err := s.DB.ListLibraryRoots(); err == nil {
			externalLibCount = len(roots)
		}
		if ms, err := s.DB.ListMatchSuggestions("pending", ""); err == nil {
			pendingMatchesCount = len(ms)
		}
		if mb, err := s.DB.ListMissingBooks(); err == nil {
			missingBooksCount = len(mb)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"voices":                   kokoroVoices,
		"shared_lexicons":          lexs,
		"llm_enabled":              user.IsAdmin && s.Prep.Enabled(),
		"llm_provider":             s.Prep.Provider(),
		"watch_dir_enabled":        user.IsAdmin && s.Cfg.WatchDir != "",
		"export_m4b_enabled":       user.IsAdmin && s.Cfg.ExportM4BDir != "",
		"export_readaloud_enabled": user.IsAdmin && s.Cfg.ExportReadaloudDir != "",
		"external_libraries_count": externalLibCount,
		"pending_matches_count":    pendingMatchesCount,
		"missing_books_count":      missingBooksCount,
		"auto_publish_m4b":         user.IsAdmin && s.Lib.IsAutoPublishM4BEnabled(s.Cfg.AutoPublishM4B),
		"discover_enabled":         s.Cfg.IsDiscoverEnabled() && (user.IsAdmin || user.CanDiscover),
		"pending_requests_count":   pendingRequests,
		"gutenberg_catalog_count":  gutenbergCount,
		"auth_mode":                s.Auth.Mode,
		"current_user":             user,
		"all_tags":                 allTags,
		"all_genres":               allGenres,
		"worker":                   workerStatus,
	})
}

func (s *Server) handleListBooks(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	books, err := s.DB.ListBooksForUser(user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	visible := make([]db.BookRow, 0, len(books))
	for _, b := range books {
		if user.CanAccessTags(b.Tags) {
			visible = append(visible, b)
		}
	}
	if inc := strings.TrimSpace(r.URL.Query().Get("include_missing")); user.IsAdmin && (inc == "1" || strings.EqualFold(inc, "true")) {
		if missingBooks, mErr := s.DB.ListMissingBooks(); mErr == nil {
			visible = append(visible, missingBooks...)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": visible})
}

func (s *Server) handleSyncBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if err := s.Lib.SyncAll(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Scanner != nil {
		go s.Scanner.ScanAll(context.Background())
	}
	books, err := s.DB.ListBooksForUser(user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if pending, _ := s.DB.CountPendingBookRequests(); pending > 0 {
		notified := map[string]bool{}
		for _, b := range books {
			if b.Hidden || b.Missing {
				continue
			}
			users, _ := s.DB.FulfillMatchingBookRequests(b.Slug, b.Title, b.Author, b.ISBN, b.Tags, 0, "")
			for _, uid := range users {
				if !notified[uid] {
					notified[uid] = true
					s.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": b.Slug})
				}
			}
		}
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

func (s *Server) handleImportBook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	// 16 MB in memory; larger parts spill to temp files. Total size is capped in Handler.
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, fmt.Errorf("parse upload: %w", err))
		return
	}
	slug := strings.TrimSpace(r.FormValue("slug"))
	if slug != "" {
		if err := library.ValidateSlug(slug); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if existing, err := s.DB.GetBook(slug); err == nil && existing != nil && existing.Origin == "external" {
			writeErr(w, http.StatusConflict, fmt.Errorf("slug %q belongs to an external library book; choose another slug", slug))
			return
		}
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing 'file' form field: %w", err))
		return
	}
	defer file.Close()
	if !library.IsUploadEbookExt(hdr.Filename) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported ebook format; accepted formats: %s", library.SupportedUploadEbookHint))
		return
	}

	uploadDir := filepath.Join(s.Cfg.CacheDir, "uploads")
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	dstPath := filepath.Join(uploadDir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(hdr.Filename)))
	dst, err := os.Create(dstPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := io.Copy(dst, file); err != nil {
		if err := dst.Close(); err != nil {
		os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
		os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := dst.Close(); err != nil {
		os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	force := r.FormValue("force") == "true"
	params := map[string]any{
		"epub":           dstPath,
		"slug":           slug,
		"force":          force,
		"cleanup_upload": true,
	}
	if srcTitle := strings.TrimSpace(strings.TrimSuffix(filepath.Base(hdr.Filename), filepath.Ext(hdr.Filename))); srcTitle != "" {
		params["source_title"] = srcTitle
	}
	if reqID := strings.TrimSpace(r.FormValue("request_id")); reqID != "" {
		params["request_id"] = reqID
	}
	job, err := s.Jobs.Enqueue(slug, "extract", params)
	if err != nil {
		os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleGetBook(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	detail, err := s.Lib.GetBookDetail(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	detail.Progress, _ = s.DB.GetProgress(user.ID, slug)
	s.enrichBookDetailOrganization(user, detail)
	if !user.IsAdmin {
		detail.Config.SourceEPUB = ""
		detail.Sources = nil
		detail.PublishedM4BPath = ""
		if detail.M4BPath != "" {
			detail.M4BPath = filepath.Base(detail.M4BPath)
		}
		if detail.ReadaloudPath != "" {
			detail.ReadaloudPath = filepath.Base(detail.ReadaloudPath)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, detail)
}

func (s *Server) handleDeleteBook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if kind := s.hasActiveWorkOnSlug(slug); kind != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, slug))
		return
	}
	if s.Jobs != nil {
		s.Jobs.CancelRepublishTimer(slug)
	}
	if err := s.Lib.DeleteBook(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.Scanner != nil {
		s.Scanner.DedupeExternalAgainstManaged()
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePatchBookConfig(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	var patch library.BookConfigPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if patch.Voice != nil {
		v := strings.TrimSpace(*patch.Voice)
		patch.Voice = &v
		if v != "" && !isValidVoiceSpec(v) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid voice %q", v))
			return
		}
	}
	if patch.Lang != nil {
		l := strings.TrimSpace(*patch.Lang)
		patch.Lang = &l
		if l != "" && !safeLangRe.MatchString(l) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid lang %q", l))
			return
		}
	}
	if patch.Speed != nil && *patch.Speed != 0 {
		sp := *patch.Speed
		if math.IsNaN(sp) || math.IsInf(sp, 0) || sp < 0.5 || sp > 2.0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("speed must be between 0.5 and 2.0"))
			return
		}
	}
	detail, err := s.Lib.UpdateBookConfig(slug, patch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if patch.Title != nil || patch.Author != nil || patch.Year != nil || patch.Subtitle != nil || patch.Genre != nil || patch.Description != nil || patch.Series != nil || patch.SeriesIndex != nil || patch.ClearSeries {
		if pub, _ := s.DB.GetPublishedExport(slug, "m4b"); pub != nil && s.Lib.IsPathInsidePublishDir(pub.DestPath) {
			if s.Jobs != nil {
				s.Jobs.BumpPublishGen(slug)
			}
			_ = s.DB.MarkPublishedExportStale(slug, "m4b", true)
			detail.PublishedM4BStale = true
		}
	}
	s.enrichBookDetailOrganization(user, detail)
	if patch.Tags != nil || patch.Title != nil || patch.Author != nil {
		if pending, _ := s.DB.CountPendingBookRequests(); pending > 0 {
			b := detail.Summary
			if !b.Hidden && !b.Missing {
				if users, _ := s.DB.FulfillMatchingBookRequests(b.Slug, b.Title, b.Author, b.ISBN, b.Tags, 0, ""); len(users) > 0 {
					for _, uid := range users {
						s.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": b.Slug})
					}
				}
			}
		}
	}
	detail.Progress, _ = s.DB.GetProgress(user.ID, slug)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}

func coverCacheVersion(coverPath, updatedAt string) string {
	updated := strings.TrimSpace(updatedAt)
	norm := strings.ReplaceAll(strings.TrimSpace(coverPath), "\\", "/")
	base := path.Base(norm)
	if norm == "" || base == "." || base == "/" || base == ".." {
		base = ""
	}
	if updated != "" && base != "" {
		return updated + "|" + base
	}
	if updated != "" {
		return updated
	}
	return base
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil || row.CoverPath == "" {
		http.NotFound(w, r)
		return
	}
	coverFile, err := s.Lib.ResolveCoverPath(slug, row.CoverPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(coverFile)
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	etagSum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", row.CoverPath, st.Size(), st.ModTime().UnixNano())))
	w.Header().Set("ETag", `"`+hex.EncodeToString(etagSum[:8])+`"`)
	v := r.URL.Query().Get("v")
	if v != "" && row.UpdatedAt != "" && v == coverCacheVersion(row.CoverPath, row.UpdatedAt) {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	http.ServeFile(w, r, coverFile)
}

func (s *Server) handleGetScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	dir, err := s.Lib.BookDir(r.PathValue("slug"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "scan.json"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"exists": false})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	writeMaybeGzip(w, r, http.StatusOK, raw)
}

func (s *Server) handleRunScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !s.ensureExtractableEPUB(w, slug) {
		return
	}
	job, err := s.Jobs.Enqueue(slug, "scan", map[string]any{})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleGetBookLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	doc, err := s.Lib.ReadBookLexicon(r.PathValue("slug"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handlePutBookLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	var doc library.LexiconDoc
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Lib.WriteBookLexicon(slug, doc); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListLexicons(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	list, err := s.Lib.ListSharedLexicons()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lexicons": list})
}

func (s *Server) handleRecommendedLexicons(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	recs, err := s.Lib.RecommendSharedLexicons(slug)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"recommendations": []library.SharedLexiconRecommendation{}})
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recommendations": recs})
}

func (s *Server) handleGetSharedLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	doc, err := s.Lib.ReadSharedLexicon(r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handlePutSharedLexicon(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	name := r.PathValue("name")
	var doc library.LexiconDoc
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Lib.WriteSharedLexicon(name, doc); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetScript(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	view, err := s.Lib.ReadChapterScript(r.PathValue("slug"), r.PathValue("file"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handlePatchScript(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var patch library.SentencePatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	view, err := s.Lib.PatchChapterScript(r.PathValue("slug"), r.PathValue("file"), patch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSay(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if row, _ := s.DB.GetBook(slug); row != nil {
		if !row.HasEPUB && !row.IsLegacy {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books have no EPUB script for this action"))
			return
		}
		if row.HasEPUB && !row.EpubExtracted {
			if err := s.Lib.EnsureBookToml(slug); err != nil {
				writeErr(w, http.StatusConflict, fmt.Errorf("prepare/extract this external EPUB first via POST /api/books/%s/prepare", slug))
				return
			}
		}
	}
	var req struct {
		Text     string              `json:"text"`
		Raw      bool                `json:"raw"`
		Voice    string              `json:"voice"`
		Lang     string              `json:"lang"`
		Speed    float64             `json:"speed"`
		Override *worker.SayOverride `json:"override,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("non-empty 'text' is required"))
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if utf8.RuneCountInString(req.Text) > 1000 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("preview text must be 1000 characters or fewer"))
		return
	}
	req.Voice = strings.TrimSpace(req.Voice)
	if req.Voice != "" && !isValidVoiceSpec(req.Voice) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid voice %q", req.Voice))
		return
	}
	req.Lang = strings.TrimSpace(req.Lang)
	if req.Lang != "" && !safeLangRe.MatchString(req.Lang) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid lang %q", req.Lang))
		return
	}
	if req.Speed != 0 && (math.IsNaN(req.Speed) || math.IsInf(req.Speed, 0) || req.Speed < 0.5 || req.Speed > 2.0) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("speed must be between 0.5 and 2.0"))
		return
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%v|%s|%s|%.2f|%d", req.Text, req.Raw, req.Voice, req.Lang, req.Speed, time.Now().UnixNano())))
	fname := "say-" + hex.EncodeToString(sum[:8]) + ".wav"
	previewsDir := filepath.Join(dir, "out", "previews")
	outPath := filepath.Join(previewsDir, fname)
	res, err := s.Worker.Say(r.Context(), slug, req.Text, req.Raw, req.Voice, req.Lang, req.Speed, outPath, req.Override)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	prunePreviewDir(previewsDir, fname, 40)
	writeJSON(w, http.StatusOK, map[string]any{
		"phonemes":    res.Phonemes,
		"duration_ms": res.DurationMS,
		"audio_url":   fmt.Sprintf("/api/books/%s/preview/%s", slug, fname),
	})
}

func (s *Server) handleProof(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !s.requireExtractedEPUB(w, slug) {
		return
	}
	compare := r.URL.Query().Get("compare") != "false"
	fname := fmt.Sprintf("proof-%d.wav", time.Now().UnixNano())
	previewsDir := filepath.Join(dir, "out", "previews")
	outPath := filepath.Join(previewsDir, fname)
	res, err := s.Worker.Proof(r.Context(), slug, compare, outPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	prunePreviewDir(previewsDir, fname, 40)
	writeJSON(w, http.StatusOK, map[string]any{
		"duration_ms": res.DurationMS,
		"entries":     res.Entries,
		"audio_url":   fmt.Sprintf("/api/books/%s/preview/%s", slug, fname),
	})
}

func prunePreviewDir(dir, keepName string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	type wavFile struct {
		name string
		path string
		mod  time.Time
	}
	wavs := make([]wavFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".wav") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		wavs = append(wavs, wavFile{name: e.Name(), path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
	}
	if len(wavs) <= keep {
		return
	}
	sort.Slice(wavs, func(i, j int) bool {
		if wavs[i].name == keepName {
			return true
		}
		if wavs[j].name == keepName {
			return false
		}
		return wavs[i].mod.After(wavs[j].mod)
	})
	for _, w := range wavs[keep:] {
		_ = os.Remove(w.path)
	}
}

func (s *Server) handlePreviewAudio(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	name := r.PathValue("name")
	if err := library.ValidateSlug(name); err != nil || !strings.HasSuffix(name, ".wav") {
		http.NotFound(w, r)
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(dir, "out", "previews", name)
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func (s *Server) handleStartPrep(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !s.ensureExtractableEPUB(w, slug) {
		return
	}
	if !s.Prep.Enabled() {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("Auto-Prep is not enabled (attach local worker or set VARROVOX_LLM_API_KEY)"))
		return
	}
	job, err := s.Jobs.Enqueue(slug, "prep_ai", map[string]any{})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleListProposals(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	props, err := s.DB.ListProposals(r.PathValue("slug"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposals": props})
}

func (s *Server) handleApplyProposal(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	id := r.PathValue("id")
	var req struct {
		Action string `json:"action"` // accept | reject
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Action == "" {
		req.Action = "accept"
	}
	if err := s.Prep.ApplyProposal(slug, id, req.Action); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleApplyAllProposals(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Action string `json:"action"` // accept | reject
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	if req.Action == "" {
		req.Action = "accept"
	}
	applied, failed, err := s.Prep.ApplyAllPendingProposals(slug, req.Action)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	props, _ := s.DB.ListProposals(slug)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"applied":   applied,
		"failed":    failed,
		"proposals": props,
	})
}

func (s *Server) handleStartRender(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	if row, _ := s.DB.GetBook(slug); row != nil {
		if row.AudioSource == "imported" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("this book uses an imported audiobook; TTS generation is disabled to protect its audio"))
			return
		}
		if !row.HasEPUB {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("audio-only books cannot be synthesized with TTS"))
			return
		}
		if !row.EpubExtracted {
			epubPath, epErr := s.Lib.ResolveSourceEbook(slug)
			if epErr != nil || epubPath == "" {
				writeErr(w, http.StatusConflict, fmt.Errorf("source ebook unavailable (external volume may be offline)"))
				return
			}
			if _, stErr := os.Stat(epubPath); stErr != nil {
				writeErr(w, http.StatusConflict, fmt.Errorf("source ebook unavailable (external volume may be offline)"))
				return
			}
		}
	}
	var req struct {
		Only     []int `json:"only"`
		Priority bool  `json:"priority"`
		AutoPrep bool  `json:"auto_prep"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	for _, idx := range req.Only {
		if idx <= 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid chapter index %d", idx))
			return
		}
	}
	if !user.IsAdmin && !(len(req.Only) == 1 && req.Priority) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("only admins can queue bulk book renders"))
		return
	}
	params := map[string]any{}
	if len(req.Only) > 0 {
		params["only"] = req.Only
	}
	if req.AutoPrep && user.IsAdmin {
		params["auto_prep"] = true
	}
	job, err := s.Jobs.EnqueueWithPriority(slug, "render", params, req.Priority)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleHotfix(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if row, _ := s.DB.GetBook(slug); row != nil && row.AudioSource == "imported" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("pronunciation hot-fixing is only available for TTS books"))
		return
	}
	var req struct {
		Mode         string                `json:"mode"` // lexicon | sentence | skip
		ChapterFile  string                `json:"chapter_file"`
		ChapterIndex int                   `json:"chapter_index"`
		SegID        string                `json:"seg_id"`
		Text         string                `json:"text"`
		LexiconEntry *library.LexiconEntry `json:"lexicon_entry"`
		Rerender     *bool                 `json:"rerender"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	switch req.Mode {
	case "lexicon":
		if req.LexiconEntry == nil || strings.TrimSpace(req.LexiconEntry.Word) == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("lexicon_entry with word is required"))
			return
		}
		if err := s.Lib.UpsertBookLexiconEntry(slug, *req.LexiconEntry); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	case "sentence":
		if req.ChapterFile == "" || req.SegID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("chapter_file and seg_id are required"))
			return
		}
		if _, err := s.Lib.PatchChapterScript(slug, req.ChapterFile, library.SentencePatch{
			SegID: req.SegID,
			Text:  req.Text,
		}); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	case "skip":
		if req.ChapterFile == "" || req.SegID == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("chapter_file and seg_id are required"))
			return
		}
		if _, err := s.Lib.PatchChapterScript(slug, req.ChapterFile, library.SentencePatch{
			SegID: req.SegID,
			Skip:  true,
		}); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("mode must be 'lexicon', 'sentence', or 'skip'"))
		return
	}

	if req.SegID != "" {
		_ = s.DB.ResolveFlagsForSentence(slug, req.SegID)
	}

	wantRender := req.Rerender == nil || *req.Rerender
	if wantRender && req.ChapterIndex > 0 {
		if s.Jobs != nil {
			s.Jobs.CancelRepublishTimer(slug)
		}
		if pub, _ := s.DB.GetPublishedExport(slug, "m4b"); pub != nil && s.Lib.IsPathInsidePublishDir(pub.DestPath) {
			if s.Jobs != nil {
				s.Jobs.BumpPublishGen(slug)
			}
			_ = s.DB.MarkPublishedExportStale(slug, "m4b", true)
			if s.Hub != nil {
				s.Hub.Publish("library_updated", map[string]string{"slug": slug})
			}
		}
	}

	var job *db.JobRow
	if wantRender && req.ChapterIndex > 0 {
		var err error
		job, err = s.Jobs.EnqueueWithPriority(slug, "render", map[string]any{
			"only":   []int{req.ChapterIndex},
			"hotfix": true,
		}, true)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":  true,
		"job": job,
	})
}

func (s *Server) handleSegmentedEPUB(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	epubPath, err := s.Lib.EnsureSegmentedEPUB(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "application/epub+zip")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, epubPath)
}

func (s *Server) handleEPUBManifest(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	manifest, err := s.Lib.BuildEPUBManifest(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSONCompressed(w, r, http.StatusOK, manifest)
}

func (s *Server) handleEPUBFile(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	entryPath := r.URL.Query().Get("path")
	data, version, err := s.Lib.ReadEPUBEntry(slug, entryPath)
	if err != nil {
		if errors.Is(err, library.ErrInvalidEPUBPath) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		writeErr(w, http.StatusNotFound, err)
		return
	}
	// Raw EPUB entries are fetched by foliate-js as bytes/text and wrapped in blob: URLs.
	// Force octet-stream + sandbox CSP so direct browser navigation can never run EPUB script
	// or access origin cookies.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if v := r.URL.Query().Get("v"); v != "" && v == version {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	if isCompressibleEPUBEntry(entryPath) {
		writeMaybeGzip(w, r, http.StatusOK, data)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleGetSegments(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "segments.json"))
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("segments.json not found"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	writeMaybeGzip(w, r, http.StatusOK, raw)
}

func (s *Server) handleStartPackage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := library.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	bookRow, _ := s.DB.GetBook(slug)
	if bookRow != nil {
		if bookRow.Origin == "external" && !bookRow.EpubExtracted && bookRow.HasEPUB {
			writeErr(w, http.StatusConflict, fmt.Errorf("prepare/extract this external EPUB first via POST /api/books/%s/prepare", slug))
			return
		}
		if bookRow.Origin == "external" && !bookRow.HasEPUB {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("external audio-only books are streamed directly and do not need repackaging"))
			return
		}
	}
	var req struct {
		M4B        *bool `json:"m4b"`
		MP3        bool  `json:"mp3"`
		Readaloud  *bool `json:"readaloud"`
		AutoExport bool  `json:"auto_export"`
		Publish    *bool `json:"publish"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	isZeroCopyExt := bookRow != nil && bookRow.HasExternalAudio
	m4bVal := !isZeroCopyExt
	if req.M4B != nil {
		m4bVal = *req.M4B
	}
	if isZeroCopyExt && (m4bVal || req.MP3) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("zero-copy external audiobooks already exist on disk; build Readaloud EPUB3 instead"))
		return
	}
	raVal := true
	if req.Readaloud != nil {
		raVal = *req.Readaloud
	} else if bookRow != nil && !bookRow.HasEPUB {
		raVal = false
	}
	publishVal := true
	if req.Publish != nil {
		publishVal = *req.Publish
	}
	job, err := s.Jobs.Enqueue(slug, "package", map[string]any{
		"m4b":         m4bVal,
		"mp3":         req.MP3,
		"readaloud":   raVal,
		"auto_export": req.AutoExport,
		"publish":     publishVal,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleGetAlignment(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out", "alignment.json"))
	if err != nil {
		// Only synthesize track-level external alignment for audio-only external books (never for unaligned paired EPUBs).
		if row, _ := s.DB.GetBook(slug); row == nil || !row.HasEPUB {
			if extAl, extErr := s.Lib.BuildExternalAlignment(slug); extErr == nil && extAl != nil {
				if encoded, mErr := json.Marshal(extAl); mErr == nil {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Cache-Control", "no-cache")
					writeMaybeGzip(w, r, http.StatusOK, encoded)
					return
				}
			}
		}
		writeErr(w, http.StatusNotFound, fmt.Errorf("alignment.json not found (render chapters first)"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	writeMaybeGzip(w, r, http.StatusOK, raw)
}

func (s *Server) handleServeAudio(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	file := r.PathValue("file")
	if err := library.ValidateSlug(file); err != nil {
		http.NotFound(w, r)
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(dir, "out", "audio", file)
	serveName := file
	f, err := os.Open(p)
	if err != nil {
		// Fall back to zero-copy external audio track verified inside an enabled library root
		track, tErr := s.DB.GetBookAudioTrackByFile(slug, file)
		if tErr != nil || track == nil {
			http.NotFound(w, r)
			return
		}
		allowed, cErr := s.Lib.IsPathInsideEnabledRoot(track.SourcePath)
		if cErr != nil || !allowed {
			http.NotFound(w, r)
			return
		}
		servePath := track.SourcePath
		serveName = track.TrackID + track.Ext
		wantCompat := strings.EqualFold(r.URL.Query().Get("compat"), "aac") && allowsCompatAAC(track.Ext)
		if track.NeedsTranscode || wantCompat {
			aacPath, trErr := s.transcode.EnsureAAC(r.Context(), track.SourcePath, track.FastFingerprint, track.BitRate, track.Channels)
			if trErr != nil {
				writeErr(w, http.StatusInternalServerError, fmt.Errorf("audio transcode failed: %w", trErr))
				return
			}
			servePath = aacPath
			serveName = track.TrackID + ".m4a"
		}
		f, err = os.Open(servePath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	switch strings.ToLower(filepath.Ext(serveName)) {
	case ".m4a", ".m4b", ".mp4":
		w.Header().Set("Content-Type", "audio/mp4")
	case ".aac":
		w.Header().Set("Content-Type", "audio/aac")
	case ".mp3":
		w.Header().Set("Content-Type", "audio/mpeg")
	case ".opus", ".ogg", ".oga":
		w.Header().Set("Content-Type", "audio/ogg")
	case ".flac":
		w.Header().Set("Content-Type", "audio/flac")
	case ".wav":
		w.Header().Set("Content-Type", "audio/wav")
	}
	http.ServeContent(w, r, serveName, st.ModTime(), f)
}

func (s *Server) handleDownloadExport(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	format := r.PathValue("format")
	m4bPath, raPath, mp3Dir, err := s.Lib.FindExportPaths(slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	dir, _ := s.Lib.BookDir(slug)
	if format == "mp3" {
		if mp3Dir == "" {
			http.NotFound(w, r)
			return
		}
		entries, err := os.ReadDir(mp3Dir)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		var files []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".mp3") {
				files = append(files, e.Name())
			}
		}
		if len(files) == 0 {
			http.NotFound(w, r)
			return
		}
		sort.Strings(files)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": slug + "-mp3.zip"}))
		zw := zip.NewWriter(w)
		for _, name := range files {
			f, err := os.Open(filepath.Join(mp3Dir, name))
			if err != nil {
				continue
			}
			hdr := &zip.FileHeader{Name: name, Method: zip.Store}
			if st, err := f.Stat(); err == nil {
				hdr.Modified = st.ModTime()
			}
			if fw, err := zw.CreateHeader(hdr); err == nil {
				_, _ = io.Copy(fw, f)
			}
			f.Close()
		}
		_ = zw.Close()
		return
	}
	var target string
	switch format {
	case "m4b":
		target = m4bPath
	case "readaloud":
		target = raPath
	case "original":
		if resolved, rErr := s.Lib.ResolveOriginalEPUB(slug); rErr == nil {
			target = resolved
		} else if resolved, rErr := s.Lib.ResolveSourceEbook(slug); rErr == nil {
			target = resolved
		} else {
			target = filepath.Join(dir, "original.epub")
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
		return
	}
	if target == "" {
		http.NotFound(w, r)
		return
	}
	if _, err := os.Stat(target); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(target)}))
	http.ServeFile(w, r, target)
}

func (s *Server) handleExportToDir(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	var req struct {
		Format string `json:"format"` // m4b | readaloud
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	detail, err := s.Lib.GetBookDetail(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	dir, _ := s.Lib.BookDir(slug)
	var dst string
	switch req.Format {
	case "m4b":
		if detail.M4BPath == "" {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no M4B packaged yet"))
			return
		}
		if detail.PublishedM4B && s.Cfg.ExportM4BDir != "" {
			if expRes, rErr := filepath.EvalSymlinks(s.Cfg.ExportM4BDir); rErr == nil {
				if mRes, mErr := filepath.EvalSymlinks(detail.M4BPath); mErr == nil {
					if rel, relErr := filepath.Rel(expRes, mRes); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
						dst = detail.M4BPath
						break
					}
				}
			}
		}
		srcRoot := filepath.Join(dir, "out", "m4b")
		if detail.PublishedM4B {
			if matchedRoot := s.Lib.PublishRootForPath(detail.M4BPath); matchedRoot != "" {
				srcRoot = matchedRoot
			} else {
				srcRoot = filepath.Dir(detail.M4BPath)
			}
		}
		dst, err = watch.ExportArtifact(detail.M4BPath, srcRoot, s.Cfg.ExportM4BDir)
	case "readaloud":
		if detail.ReadaloudPath == "" {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no Readaloud EPUB packaged yet"))
			return
		}
		dst, err = watch.ExportArtifact(detail.ReadaloudPath, filepath.Join(dir, "out", "readaloud"), s.Cfg.ExportReadaloudDir)
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("format must be 'm4b' or 'readaloud'"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"exported_to": dst})
}

func (s *Server) handleGetProgress(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	p, err := s.DB.GetProgress(user.ID, slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"progress": p})
}

func (s *Server) handlePutProgress(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	var req struct {
		ChapterFile string `json:"chapter_file"`
		SentenceID  string `json:"sentence_id"`
		PositionMS  int64  `json:"position_ms"`
		Finished    bool   `json:"finished"`
		FinishedAt  string `json:"finished_at"`
		UpdatedAt   string `json:"updated_at"`
		OnlyIfNewer bool   `json:"only_if_newer"`
		ClientID    string `json:"client_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	finishedAt := strings.TrimSpace(req.FinishedAt)
	if req.Finished && finishedAt == "" {
		finishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	p := db.ProgressRow{
		UserID:      user.ID,
		BookSlug:    slug,
		ChapterFile: req.ChapterFile,
		SentenceID:  req.SentenceID,
		PositionMS:  req.PositionMS,
		Device:      "varrovox",
		FinishedAt:  finishedAt,
		UpdatedAt:   req.UpdatedAt,
	}
	if book, err := s.DB.GetBook(slug); err == nil && book != nil {
		if p.FinishedAt != "" {
			if p.ChapterFile == "" && len(book.ChaptersMeta) > 0 {
				last := book.ChaptersMeta[len(book.ChaptersMeta)-1]
				p.ChapterFile = last.File
				p.PositionMS = last.DurationMS
			}
			p.Percentage = 1.0
		} else {
			p.Percentage = db.ComputeChapterPercentage(book, p.ChapterFile, p.PositionMS)
		}
	} else if p.FinishedAt != "" {
		p.Percentage = 1.0
	}
	if req.OnlyIfNewer {
		updated, cur, err := s.DB.UpsertProgressIfNewer(p)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if updated && cur != nil && s.Hub != nil {
			s.Hub.Publish("progress_updated", map[string]any{
				"user_id":   user.ID,
				"slug":      slug,
				"client_id": req.ClientID,
				"progress":  cur,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"skipped":  !updated,
			"progress": cur,
		})
		return
	}
	if err := s.DB.UpsertProgress(p); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	cur, _ := s.DB.GetProgress(user.ID, slug)
	if cur != nil && s.Hub != nil {
		s.Hub.Publish("progress_updated", map[string]any{
			"user_id":   user.ID,
			"slug":      slug,
			"client_id": req.ClientID,
			"progress":  cur,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "progress": cur})
}

func (s *Server) handleDeleteProgress(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	if err := s.DB.DeleteProgress(user.ID, slug); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Hub != nil {
		s.Hub.Publish("progress_updated", map[string]any{
			"user_id":   user.ID,
			"slug":      slug,
			"client_id": strings.TrimSpace(r.URL.Query().Get("client_id")),
			"progress":  nil,
			"reset":     true,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "progress": nil})
}

func (s *Server) handleListAnnotations(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	items, err := s.DB.ListAnnotations(slug, user.ID, user.IsAdmin)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"annotations": items})
}

func (s *Server) handleCreateAnnotation(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	var req struct {
		Kind        string `json:"kind"`
		ChapterFile string `json:"chapter_file"`
		SentenceID  string `json:"sentence_id"`
		QuoteText   string `json:"quote_text"`
		Note        string `json:"note"`
		Color       string `json:"color"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Kind != "highlight" && req.Kind != "bookmark" && req.Kind != "pronunciation_flag" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid annotation kind %q", req.Kind))
		return
	}
	if strings.TrimSpace(req.SentenceID) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("sentence_id is required"))
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	color := strings.TrimSpace(req.Color)
	if color == "" {
		color = "amber"
	}
	row := db.AnnotationRow{
		ID:          uuid.NewString(),
		UserID:      user.ID,
		BookSlug:    slug,
		Kind:        req.Kind,
		ChapterFile: req.ChapterFile,
		SentenceID:  req.SentenceID,
		QuoteText:   req.QuoteText,
		Note:        req.Note,
		Color:       color,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.DB.CreateAnnotation(row); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, row)
}

func (s *Server) handleUpdateAnnotation(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Note     *string `json:"note"`
		Color    *string `json:"color"`
		Resolved *bool   `json:"resolved"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	updated, err := s.DB.UpdateAnnotation(slug, id, user.ID, user.IsAdmin, req.Note, req.Color, req.Resolved)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if updated == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("annotation not found"))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteAnnotation(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	if err := s.DB.DeleteAnnotation(slug, r.PathValue("id"), user.ID, user.IsAdmin); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleExportAnnotationsMD(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	detail, err := s.Lib.GetBookDetail(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	items, err := s.DB.ListAnnotations(slug, user.ID, user.IsAdmin)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	chTitle := map[string]string{}
	for _, ch := range detail.Chapters {
		chTitle[ch.File] = ch.Title
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — Highlights & Notes\n\n", detail.Summary.Title)
	if detail.Summary.Author != "" {
		fmt.Fprintf(&b, "*by %s*\n\n", detail.Summary.Author)
	}
	for _, kind := range []struct {
		key   string
		title string
	}{
		{"highlight", "Highlights"},
		{"bookmark", "Audio Bookmarks"},
		{"pronunciation_flag", "Pronunciation Flags"},
	} {
		var group []db.AnnotationRow
		for _, it := range items {
			if it.Kind == kind.key {
				group = append(group, it)
			}
		}
		if len(group) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s\n\n", kind.title)
		for _, it := range group {
			loc := chTitle[it.ChapterFile]
			if loc == "" {
				loc = it.ChapterFile
			}
			status := ""
			if it.Kind == "pronunciation_flag" {
				if it.Resolved {
					status = " *(resolved)*"
				} else {
					status = " *(open)*"
				}
			}
			fmt.Fprintf(&b, "- **%s** (`%s`)%s\n", loc, it.SentenceID, status)
			if it.QuoteText != "" {
				fmt.Fprintf(&b, "  > %s\n", strings.ReplaceAll(it.QuoteText, "\n", "\n  > "))
			}
			if it.Note != "" {
				fmt.Fprintf(&b, "  \n  %s\n", it.Note)
			}
			b.WriteString("\n")
		}
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": slug + "-notes.md"}))
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	limit := 50
	explicitLimit := false
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
			explicitLimit = true
		}
	}
	if limit > 200 {
		limit = 200
	}
	fetchLimit := limit
	if !user.IsAdmin {
		fetchLimit = limit * 5
		if fetchLimit < 250 {
			fetchLimit = 250
		}
	}
	var (
		list []db.JobRow
		err  error
	)
	if explicitLimit {
		list, err = s.DB.ListJobs(fetchLimit)
	} else {
		list, err = s.DB.ListJobsWithRecent(fetchLimit)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !user.IsAdmin {
		filtered := make([]db.JobRow, 0, len(list))
		finishedSeen := 0
		for _, j := range list {
			if j.BookSlug == "" || !s.canAccessSlug(user, j.BookSlug) {
				continue
			}
			isActive := j.Status == "running" || j.Status == "queued"
			if !isActive {
				if explicitLimit && len(filtered) >= limit {
					continue
				}
				if finishedSeen >= limit {
					continue
				}
				finishedSeen++
			}
			// Avoid leaking server filesystem paths in params_json/result_json to non-admins.
			j.ParamsJSON = ""
			j.ResultJSON = ""
			filtered = append(filtered, j)
		}
		list = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("job not found"))
		return
	}
	j, err := s.DB.GetJob(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if j == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
		return
	}
	if !user.IsAdmin {
		if j.BookSlug == "" || !s.canAccessSlug(user, j.BookSlug) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("job %q not found", id))
			return
		}
		sanitized := sanitizeJobForUser(user, *j)
		writeJSON(w, http.StatusOK, sanitized)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	j, err := s.Jobs.Retry(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusAccepted, j)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if err := s.Jobs.Cancel(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRemoveJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if err := s.Jobs.Remove(r.PathValue("id")); err != nil {
		switch {
		case errors.Is(err, jobs.ErrJobNotFound):
			writeErr(w, http.StatusNotFound, err)
		case errors.Is(err, jobs.ErrJobActive):
			writeErr(w, http.StatusConflict, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClearJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var statuses []string
	for _, raw := range r.URL.Query()["status"] {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				statuses = append(statuses, trimmed)
			}
		}
	}
	removed, err := s.Jobs.Clear(statuses)
	if err != nil {
		if errors.Is(err, jobs.ErrInvalidClearStatus) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

func (s *Server) handleCancelQueuedJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	cancelled, err := s.Jobs.CancelQueued()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": cancelled})
}

func (s *Server) canUserSeeEvent(u auth.User, ev jobs.Event) bool {
	if ev.Type == "progress_updated" {
		if d, ok := ev.Data.(map[string]any); ok {
			uid, _ := d["user_id"].(string)
			return uid != "" && strings.EqualFold(uid, u.ID)
		}
		return false
	}
	if ev.Type == "workers_updated" || ev.Type == "library_scan_progress" {
		return u.IsAdmin
	}
	if ev.Type == "jobs_cleared" {
		return true
	}
	if ev.Type == "requests_updated" {
		if u.IsAdmin {
			return true
		}
		if d, ok := ev.Data.(map[string]any); ok {
			if uid, _ := d["user_id"].(string); uid != "" {
				return strings.EqualFold(uid, u.ID)
			}
		}
		return false
	}
	if u.IsAdmin || len(u.AllowedTags) == 0 {
		return true
	}
	switch d := ev.Data.(type) {
	case db.JobRow:
		return d.BookSlug != "" && s.canAccessSlug(u, d.BookSlug)
	case map[string]any:
		if slug, ok := d["slug"].(string); ok {
			if slug == "*" && ev.Type == "library_updated" {
				return true
			}
			return slug != "" && s.canAccessSlug(u, slug)
		}
	case map[string]string:
		if slug := d["slug"]; slug != "" {
			if slug == "*" && ev.Type == "library_updated" {
				return true
			}
			return s.canAccessSlug(u, slug)
		}
	}
	return false
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	user := auth.FromContext(r.Context())
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.Hub.Subscribe()
	defer s.Hub.Unsubscribe(ch)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !s.canUserSeeEvent(user, ev) {
				continue
			}
			payload := ev.Data
			if !user.IsAdmin {
				if j, ok := payload.(db.JobRow); ok {
					payload = sanitizeJobForUser(user, j)
				} else if ev.Type == "jobs_cleared" {
					// Trigger client job-list refresh without leaking admin job IDs or counts.
					payload = map[string]any{}
				}
			}
			b, err := json.Marshal(payload)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(b))
			flusher.Flush()
		}
	}
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users, err := s.DB.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	allTags, _ := s.DB.ListAllBookTags()
	type userDTO struct {
		db.UserRow
		EnvAdmin bool `json:"env_admin"`
	}
	out := make([]userDTO, 0, len(users))
	for _, u := range users {
		out = append(out, userDTO{
			UserRow:  u,
			EnvAdmin: s.Auth.IsEnvAdmin(u.ID) || u.ID == auth.DefaultUserID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":     out,
		"all_tags":  allTags,
		"auth_mode": s.Auth.Mode,
	})
}

type optionalNullableBool struct {
	Set   bool
	Value *bool
}

func (o *optionalNullableBool) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err != nil {
		return err
	}
	o.Value = &b
	return nil
}

func (s *Server) handleUpsertUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		ID          string               `json:"id"`
		DisplayName string               `json:"display_name"`
		Role        string               `json:"role"`
		AllowedTags []string             `json:"allowed_tags"`
		CanDiscover optionalNullableBool `json:"can_discover"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := strings.ToLower(strings.TrimSpace(req.ID))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("user id (email) is required"))
		return
	}
	role := req.Role
	if role != "admin" {
		role = "reader"
	}
	if s.Auth.IsEnvAdmin(id) || id == auth.DefaultUserID {
		role = "admin"
	}
	if id == actor.ID && role != "admin" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("cannot demote your own admin account"))
		return
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" {
		if i := strings.Index(id, "@"); i > 0 {
			name = id[:i]
		} else {
			name = id
		}
	}
	tags := req.AllowedTags
	var discoverOverride *bool
	if role == "admin" {
		tags = []string{}
		discoverOverride = nil
	} else if req.CanDiscover.Set {
		discoverOverride = req.CanDiscover.Value
	} else if existing, err := s.DB.GetUser(id); err == nil && existing != nil {
		// Preserve existing override when caller omits the can_discover field
		discoverOverride = existing.DiscoverOverride
	}
	row := db.UserRow{
		ID:               id,
		DisplayName:      name,
		Role:             role,
		AllowedTags:      tags,
		DiscoverOverride: discoverOverride,
	}
	if err := s.DB.UpsertUser(row); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	saved, _ := s.DB.GetUser(id)
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("user id is required"))
		return
	}
	if id == actor.ID || id == auth.DefaultUserID || s.Auth.IsEnvAdmin(id) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("cannot delete current user or env-pinned admin"))
		return
	}
	if err := s.DB.DeleteUser(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("requests_updated", map[string]any{"user_id": id, "status": "deleted"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/worker/") || r.URL.Path == "/worker" {
		http.NotFound(w, r)
		return
	}
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		http.Error(w, "embedded web assets unavailable", http.StatusInternalServerError)
		return
	}
	cleanPath := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
	if cleanPath == "" || cleanPath == "." {
		cleanPath = "index.html"
	}
	if f, err := sub.Open(cleanPath); err == nil {
		st, _ := f.Stat()
		f.Close()
		if st != nil && !st.IsDir() {
			if cleanPath == "sw.js" || cleanPath == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			} else if cleanPath == "manifest.webmanifest" {
				w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
			} else if strings.HasPrefix(cleanPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.FileServer(http.FS(sub)).ServeHTTP(w, r)
			return
		}
	}
	// Client-side SPA fallback -> index.html
	raw, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(raw)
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
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
