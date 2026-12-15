package discover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
)

const (
	defaultOLBaseURL        = "https://openlibrary.org"
	defaultOLCoversBaseURL  = "https://covers.openlibrary.org"
	defaultGutenbergBaseURL = "https://www.gutenberg.org"
	defaultAudibleBaseURL   = "https://api.audible.com"
	defaultAudnexusBaseURL  = "https://api.audnex.us"
	defaultAppleBaseURL     = "https://itunes.apple.com"

	searchCacheTTL      = 10 * time.Minute
	workCacheTTL        = 60 * time.Minute
	missingCoverTTL     = 24 * time.Hour
	catalogRefreshAge   = 7 * 24 * time.Hour
	maxCoverBytes       = 5 << 20   // 5 MB per cover
	maxCoverCacheFiles  = 2000      // LRU file cap on disk
	maxCoverCacheBytes  = 256 << 20 // 256 MB total disk cap
	coverPruneInterval  = 10 * time.Minute
	maxCoverConcurrency = 6
	maxSearchCacheSize  = 100
	maxWorkCacheSize    = 200
)

var (
	validNumericID = regexp.MustCompile(`^[0-9]{1,12}$`)
	yearInStrRe    = regexp.MustCompile(`\b(1[0-9]{3}|20[0-9]{2})\b`)
)

type SearchItem struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Author          string   `json:"author"`
	Year            int      `json:"year,omitempty"`
	ISBN            string   `json:"isbn,omitempty"`
	OLWorkID        string   `json:"ol_work_id,omitempty"`
	CoverID         int      `json:"cover_id,omitempty"`
	GutenbergID     int      `json:"gutenberg_id,omitempty"`
	CoverURL        string   `json:"cover_url,omitempty"`
	HasFreeEPUB     bool     `json:"has_free_epub"`
	Language        string   `json:"language,omitempty"`
	Subjects        []string `json:"subjects,omitempty"`
	Pages           int      `json:"pages,omitempty"`
	RequestedByMe   bool     `json:"requested_by_me,omitempty"`
	MyRequestID     string   `json:"my_request_id,omitempty"`
	PendingRequests int      `json:"pending_requests,omitempty"`
}

type SearchResponse struct {
	Query             string       `json:"query"`
	Items             []SearchItem `json:"items"`
	GutenbergIndexed  int          `json:"gutenberg_indexed"`
	OpenLibraryFailed bool         `json:"openlibrary_failed,omitempty"`
}

type ExternalLink struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // "free" | "borrow" | "buy" | "info"
	URL   string `json:"url"`
}

type BookPreview struct {
	SearchItem
	Description   string         `json:"description,omitempty"`
	Bookshelves   []string       `json:"bookshelves,omitempty"`
	LargeCoverURL string         `json:"large_cover_url,omitempty"`
	InLibrarySlug string         `json:"in_library_slug,omitempty"`
	Links         []ExternalLink `json:"links"`
}

type DetailQuery struct {
	OLWorkID    string
	GutenbergID int
	CoverID     int
	Title       string
	Author      string
	Year        int
	ISBN        string
	Pages       int
}

type olSearchCacheEntry struct {
	docs      []olDoc
	expiresAt time.Time
}

type olWorkCacheEntry struct {
	work      olWorkDetail
	expiresAt time.Time
}

type gtSummaryCacheEntry struct {
	summary   string
	expiresAt time.Time
}

type coverFlight struct {
	done chan struct{}
	path string
	ct   string
	err  error
}

type Service struct {
	Cfg               config.Config
	DB                *db.DB
	Catalog           *db.GutenbergStore
	HTTPClient        *http.Client
	defaultClient     *http.Client
	publicImageClient *http.Client
	OLBaseURL         string
	OLCoversBaseURL   string
	GutenbergBaseURL  string
	AudibleBaseURL    string
	AudnexusBaseURL   string
	AppleBaseURL      string

	syncMu sync.Mutex

	cacheMu        sync.RWMutex
	searchCache    map[string]olSearchCacheEntry
	workCache      map[string]olWorkCacheEntry
	gtSummaryCache map[int]gtSummaryCacheEntry

	coverMu       sync.Mutex
	coverFlights  map[string]*coverFlight
	coverSem      chan struct{}
	lastPruneTime time.Time

	lifeMu     sync.Mutex
	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	lifeWg     sync.WaitGroup
	bgStarted  bool
	closed     bool
}

func isAllowedUpstreamHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, domain := range []string{
		"openlibrary.org",
		"archive.org",
		"gutenberg.org",
		"audible.com",
		"audnex.us",
		"itunes.apple.com",
		"mzstatic.com",
		"m.media-amazon.com",
		"ssl-images-amazon.com",
	} {
		if h == domain || strings.HasSuffix(h, "."+domain) {
			return true
		}
	}
	return false
}

// IsAllowedMetadataCoverHost reports whether host is an allowlisted book-cover CDN
// that may be proxied through /api/metadata/preview-cover.
func IsAllowedMetadataCoverHost(host string) bool {
	return isAllowedUpstreamHost(host)
}

func isPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	return addr.IsGlobalUnicast()
}

func newHardenedHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if !isPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("blocked non-public upstream IP %s for %s", ipAddr.IP, host)
				}
			}
			for _, ipAddr := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				err = dialErr
			}
			if err == nil {
				err = fmt.Errorf("no routable public IP found for %s", host)
			}
			return nil, err
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   6,
	}
	return &http.Client{
		// No global Timeout here so per-operation context.WithTimeout governs long downloads/syncs.
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("blocked redirect to non-HTTPS scheme %q", req.URL.Scheme)
			}
			if !isAllowedUpstreamHost(req.URL.Hostname()) {
				return fmt.Errorf("blocked redirect to disallowed host %q", req.URL.Hostname())
			}
			return nil
		},
	}
}

func New(cfg config.Config, database *db.DB) *Service {
	cacheBase := cfg.CacheDir
	if cacheBase == "" {
		cacheBase = os.TempDir()
	}
	gtPath := filepath.Join(cacheBase, "discover", "gutenberg.db")
	store, err := db.OpenGutenbergStore(gtPath)
	if err != nil {
		log.Printf("[discover] warning: could not open Gutenberg catalog store %s: %v", gtPath, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		Cfg:               cfg,
		DB:                database,
		Catalog:           store,
		defaultClient:     newHardenedHTTPClient(),
		publicImageClient: newPublicImageHTTPClient(),
		OLBaseURL:         defaultOLBaseURL,
		OLCoversBaseURL:   defaultOLCoversBaseURL,
		GutenbergBaseURL:  defaultGutenbergBaseURL,
		AudibleBaseURL:    defaultAudibleBaseURL,
		AudnexusBaseURL:   defaultAudnexusBaseURL,
		AppleBaseURL:      defaultAppleBaseURL,
		searchCache:       map[string]olSearchCacheEntry{},
		workCache:        map[string]olWorkCacheEntry{},
		gtSummaryCache:   map[int]gtSummaryCacheEntry{},
		coverFlights:     map[string]*coverFlight{},
		coverSem:         make(chan struct{}, maxCoverConcurrency),
		lifeCtx:          ctx,
		lifeCancel:       cancel,
	}
}

func (s *Service) httpClient() *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	if s.defaultClient != nil {
		return s.defaultClient
	}
	return newHardenedHTTPClient()
}

func (s *Service) userAgent() string {
	if strings.TrimSpace(s.Cfg.DiscoverUserAgent) != "" {
		return s.Cfg.DiscoverUserAgent
	}
	return "varrovox/1.0 (+https://varrovox.com)"
}

func (s *Service) coversCacheDir() string {
	base := s.Cfg.CacheDir
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "discover", "covers")
}

func (s *Service) CatalogInfo() (count int, syncedAt string, etag string, err error) {
	if s.Catalog == nil {
		return 0, "", "", nil
	}
	return s.Catalog.Info()
}

// StartBackgroundSync schedules an immediate (if empty/stale) and periodic Gutenberg catalog sync.
func (s *Service) StartBackgroundSync() {
	if !s.Cfg.IsDiscoverEnabled() || s.Catalog == nil {
		return
	}
	s.lifeMu.Lock()
	if s.closed || s.bgStarted {
		s.lifeMu.Unlock()
		return
	}
	s.bgStarted = true
	ctx := s.lifeCtx
	s.lifeWg.Add(1)
	s.lifeMu.Unlock()

	go func() {
		defer s.lifeWg.Done()
		s.maybeSyncGutenberg(ctx)
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.maybeSyncGutenberg(ctx)
			}
		}
	}()
}

// TriggerSync starts a coalesced background catalog sync tracked by Service's lifecycle.
// Returns false if a sync is already running or the service is closing.
func (s *Service) TriggerSync() bool {
	if !s.Cfg.IsDiscoverEnabled() || s.Catalog == nil {
		return false
	}
	if !s.syncMu.TryLock() {
		return false
	}
	s.lifeMu.Lock()
	if s.closed {
		s.lifeMu.Unlock()
		s.syncMu.Unlock()
		return false
	}
	ctx := s.lifeCtx
	s.lifeWg.Add(1)
	s.lifeMu.Unlock()

	go func() {
		defer s.lifeWg.Done()
		defer s.syncMu.Unlock()
		syncCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		n, err := s.syncGutenbergLocked(syncCtx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("[discover] manual Project Gutenberg catalog sync failed: %v", err)
			}
			return
		}
		log.Printf("[discover] indexed %d Project Gutenberg text(s)", n)
	}()
	return true
}

func (s *Service) Close() {
	s.lifeMu.Lock()
	if s.closed {
		s.lifeMu.Unlock()
		return
	}
	s.closed = true
	cancel := s.lifeCancel
	s.lifeMu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.lifeWg.Wait()
	if s.Catalog != nil {
		_ = s.Catalog.Close()
	}
}

func (s *Service) maybeSyncGutenberg(ctx context.Context) {
	if s.Catalog == nil {
		return
	}
	count, syncedAt, _, err := s.Catalog.Info()
	if err != nil {
		return
	}
	schemaMatch := s.Catalog.SchemaVersion() == db.GutenbergCatalogSchemaVersion
	if count > 0 && schemaMatch && syncedAt != "" {
		if ts, err := time.Parse(time.RFC3339, syncedAt); err == nil && time.Since(ts) < catalogRefreshAge {
			return
		}
	}
	syncCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	n, err := s.SyncGutenberg(syncCtx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[discover] Project Gutenberg catalog sync warning: %v", err)
		}
		return
	}
	log.Printf("[discover] indexed %d Project Gutenberg text(s)", n)
}

// Open Library JSON payloads

type olSearchPayload struct {
	Docs []olDoc `json:"docs"`
}

type olDoc struct {
	Key                 string   `json:"key"`
	Title               string   `json:"title"`
	AuthorName          []string `json:"author_name"`
	FirstPublishYear    int      `json:"first_publish_year"`
	CoverI              int      `json:"cover_i"`
	ISBN                []string `json:"isbn"`
	Subject             []string `json:"subject"`
	NumberOfPagesMedian int      `json:"number_of_pages_median"`
	EditionCount        int      `json:"edition_count"`
	Language            []string `json:"language"`
}

type olWorkDetail struct {
	Key              string          `json:"key"`
	Title            string          `json:"title"`
	Type             *olTypeRef      `json:"type,omitempty"`
	Location         string          `json:"location,omitempty"`
	DescriptionRaw   json.RawMessage `json:"description"`
	Subjects         []string        `json:"subjects"`
	Covers           []int           `json:"covers"`
	FirstPublishDate string          `json:"first_publish_date"`
}

type olTypeRef struct {
	Key string `json:"key"`
}

func extractOLDescription(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		return cleanDescription(asStr)
	}
	var asObj struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &asObj); err == nil {
		return cleanDescription(asObj.Value)
	}
	return ""
}

func cleanDescription(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "\n----------"); idx > 40 {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.Index(s, "\n[1]: http"); idx > 40 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func pickBestISBN(isbns []string) string {
	var isbn10 string
	for _, raw := range isbns {
		n := db.NormalizeISBN(raw)
		if len(n) == 13 {
			return n
		}
		if len(n) == 10 && isbn10 == "" {
			isbn10 = n
		}
	}
	return isbn10
}

func (s *Service) queryOpenLibrary(ctx context.Context, query string, limit int) ([]olDoc, error) {
	normQ := strings.ToLower(strings.TrimSpace(query))
	cacheKey := fmt.Sprintf("%s|%d", normQ, limit)

	s.cacheMu.RLock()
	if ce, ok := s.searchCache[cacheKey]; ok && time.Now().Before(ce.expiresAt) {
		s.cacheMu.RUnlock()
		return ce.docs, nil
	}
	s.cacheMu.RUnlock()

	qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	u := fmt.Sprintf(
		"%s/search.json?q=%s&limit=%d&fields=key,title,author_name,first_publish_year,cover_i,isbn,subject,number_of_pages_median,edition_count,language",
		strings.TrimRight(s.OLBaseURL, "/"),
		url.QueryEscape(strings.TrimSpace(query)),
		limit,
	)
	req, err := http.NewRequestWithContext(qCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openlibrary search HTTP %d", resp.StatusCode)
	}
	var payload olSearchPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}

	s.cacheMu.Lock()
	if len(s.searchCache) >= maxSearchCacheSize {
		now := time.Now()
		for k, v := range s.searchCache {
			if now.After(v.expiresAt) {
				delete(s.searchCache, k)
			}
		}
		if len(s.searchCache) >= maxSearchCacheSize {
			s.searchCache = map[string]olSearchCacheEntry{}
		}
	}
	s.searchCache[cacheKey] = olSearchCacheEntry{
		docs:      payload.Docs,
		expiresAt: time.Now().Add(searchCacheTTL),
	}
	s.cacheMu.Unlock()

	return payload.Docs, nil
}

func (s *Service) fetchOLWork(ctx context.Context, workID string) (*olWorkDetail, error) {
	return s.fetchOLWorkHop(ctx, workID, 0)
}

func (s *Service) fetchOLWorkHop(ctx context.Context, workID string, depth int) (*olWorkDetail, error) {
	workID = db.ParseOLWorkID(workID)
	if workID == "" {
		return nil, fmt.Errorf("invalid Open Library work ID")
	}

	s.cacheMu.RLock()
	if ce, ok := s.workCache[workID]; ok && time.Now().Before(ce.expiresAt) {
		w := ce.work
		s.cacheMu.RUnlock()
		return &w, nil
	}
	s.cacheMu.RUnlock()

	qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	u := fmt.Sprintf("%s/works/%s.json", strings.TrimRight(s.OLBaseURL, "/"), workID)
	req, err := http.NewRequestWithContext(qCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openlibrary work HTTP %d", resp.StatusCode)
	}
	var work olWorkDetail
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&work); err != nil {
		return nil, err
	}

	// Open Library sometimes returns HTTP 200 with {"type":{"key":"/type/redirect"},"location":"/works/OL...W"}
	if depth == 0 && work.Type != nil && work.Type.Key == "/type/redirect" && work.Location != "" {
		if targetID := db.ParseOLWorkID(work.Location); targetID != "" && targetID != workID {
			if target, err := s.fetchOLWorkHop(ctx, targetID, 1); err == nil && target != nil {
				work = *target
			}
		}
	}

	s.cacheMu.Lock()
	if len(s.workCache) >= maxWorkCacheSize {
		now := time.Now()
		for k, v := range s.workCache {
			if now.After(v.expiresAt) {
				delete(s.workCache, k)
			}
		}
		if len(s.workCache) >= maxWorkCacheSize {
			s.workCache = map[string]olWorkCacheEntry{}
		}
	}
	s.workCache[workID] = olWorkCacheEntry{
		work:      work,
		expiresAt: time.Now().Add(workCacheTTL),
	}
	s.cacheMu.Unlock()

	return &work, nil
}

type libraryIndex struct {
	byNormKey   map[string]string // full norm_key -> slug
	byISBN      map[string]string // isbn -> slug
	byNormTitle map[string]string // authorless exact full title (len >= 6) -> slug
}

func buildLibraryIndex(books []db.BookRow) libraryIndex {
	idx := libraryIndex{
		byNormKey:   map[string]string{},
		byISBN:      map[string]string{},
		byNormTitle: map[string]string{},
	}
	for _, b := range books {
		if nk := db.NormalizeBookMatchKey(b.Title, b.Author); nk != "" {
			idx.byNormKey[nk] = b.Slug
		}
		if isbn := db.NormalizeISBN(b.ISBN); isbn != "" {
			idx.byISBN[isbn] = b.Slug
		}
		if b.Author == "" {
			if nt := db.NormalizeTitle(b.Title); len(nt) >= 6 {
				idx.byNormTitle[nt] = b.Slug
			}
		}
	}
	return idx
}

func (li libraryIndex) matchSlug(title, author, isbn string) string {
	if normISBN := db.NormalizeISBN(isbn); normISBN != "" {
		if slug, ok := li.byISBN[normISBN]; ok {
			return slug
		}
	}
	if nk := db.NormalizeBookMatchKey(title, author); nk != "" {
		if slug, ok := li.byNormKey[nk]; ok {
			return slug
		}
	}
	if nt := db.NormalizeTitle(title); len(nt) >= 6 {
		if slug, ok := li.byNormTitle[nt]; ok {
			return slug
		}
		if author == "" {
			if slug, ok := li.byNormKey[nt]; ok {
				return slug
			}
		}
	}
	return ""
}

func preferGutenbergCandidate(existing, candidate db.GutenbergEntry) db.GutenbergEntry {
	exEn := existing.Language == "en"
	caEn := candidate.Language == "en"
	if caEn && !exEn {
		return candidate
	}
	if exEn && !caEn {
		return existing
	}
	if candidate.GutenbergID < existing.GutenbergID {
		return candidate
	}
	return existing
}

// stripTrailingAuthorFromTitle cleans noisy Open Library duplicate titles like
// "The old man and the sea, Ernest Hemingway" when matching/deduplicating.
func stripTrailingAuthorFromTitle(title, author string) string {
	t := strings.TrimSpace(title)
	a := strings.TrimSpace(author)
	if t == "" || a == "" {
		return t
	}
	lowT := strings.ToLower(t)
	lowA := strings.ToLower(a)
	for _, sep := range []string{", " + lowA, " - " + lowA, " by " + lowA} {
		if strings.HasSuffix(lowT, sep) && len(t) > len(sep)+3 {
			return strings.TrimSpace(t[:len(t)-len(sep)])
		}
	}
	return t
}

func queryIsLatinScript(q string) bool {
	hasLatin := false
	for _, r := range q {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			hasLatin = true
		} else if r > 0x024F {
			// Non-Latin script query (Greek, Cyrillic, CJK, Arabic, etc.)
			return false
		}
	}
	return hasLatin
}

func hasLatinLetters(s string) bool {
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			return true
		}
	}
	return false
}

func isLikelyNonEnglishDoc(d olDoc, latinQuery bool) bool {
	if !latinQuery {
		return false
	}
	if !hasLatinLetters(d.Title) {
		return true
	}
	if len(d.Language) > 0 {
		hasEng := false
		for _, lang := range d.Language {
			l := strings.ToLower(strings.TrimSpace(lang))
			if l == "eng" || l == "en" {
				hasEng = true
				break
			}
		}
		if !hasEng {
			return true
		}
	}
	return false
}

var (
	olJunkBracketRe = regexp.MustCompile(`(?i)\[(?:adaptation|abridged|study guide|summary|audio|sound recording|music|score|braille|large print)\]`)
	olStudyGuideRe  = regexp.MustCompile(`(?i)\b(?:cliffs?\s*notes?|spark\s*notes?|coles\s*notes?|monarch\s*notes?|york\s*notes?|study\s+guide|reading\s+guide|literature\s+guide|teacher'?s\s+guide|student\s+guide|book\s+summary|summary\s*(?:&|and)\s*analysis|quicklet|instaread|bookrags|bloom'?s\s+(?:guides?|modern\s+critical))\b`)
	olJunkAuthorRe  = regexp.MustCompile(`(?i)\b(?:coles\s+editorial|cliffs?\s*notes?|spark\s*notes?|bookcaps|bright\s+summaries|supersummary|litcharts|instaread|hyperink|maxnotes)\b`)
)

func isOpenLibraryNoiseDoc(d olDoc) bool {
	if olJunkBracketRe.MatchString(d.Title) || olStudyGuideRe.MatchString(d.Title) {
		return true
	}
	for _, a := range d.AuthorName {
		if olJunkAuthorRe.MatchString(a) {
			return true
		}
	}
	return false
}

// levenshteinBounded computes Levenshtein edit distance between short ASCII surnames,
// returning maxDist+1 early if the distance exceeds maxDist.
func levenshteinBounded(a, b string, maxDist int) int {
	if a == b {
		return 0
	}
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	if la-lb > maxDist || lb-la > maxDist {
		return maxDist + 1
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		rowMin := curr[0]
		for j := 1; j <= lb; j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			v := del
			if ins < v {
				v = ins
			}
			if sub < v {
				v = sub
			}
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > maxDist {
			return maxDist + 1
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func sameOrTypoAuthor(a, b string) bool {
	sa := db.NormalizeAuthorSurname(a)
	sb := db.NormalizeAuthorSurname(b)
	if sa == "" || sb == "" {
		return true
	}
	if sa == sb {
		return true
	}
	// Catch typos & transliteration variants (e.g. "Hemmingway"/"Hemingway", "Dostoyevsky"/"Dostoevsky")
	maxD := 1
	if len(sa) >= 7 && len(sb) >= 7 {
		maxD = 2
	}
	return levenshteinBounded(sa, sb, maxD) <= maxD
}

type seenTitleInfo struct {
	author       string
	editionCount int
}

// isCommentaryVariantOf checks if a low-edition title like "Ernest Hemingway's The old man and the sea"
// or "Hemingway The Old Man and the Sea" is a commentary/study-guide variant of an already-seen book title.
func isCommentaryVariantOf(normTitle string, editionCount int, seenTitles map[string]seenTitleInfo) bool {
	if editionCount >= 15 || normTitle == "" {
		return false
	}
	for existingTitle, info := range seenTitles {
		if len(existingTitle) < 8 || info.editionCount < 10 {
			continue
		}
		for _, suffix := range []string{" " + existingTitle, " the " + existingTitle, " a " + existingTitle, " an " + existingTitle} {
			if strings.HasSuffix(normTitle, suffix) {
				prefix := strings.TrimSpace(strings.TrimSuffix(normTitle, suffix))
				if prefix != "" && len(strings.Fields(prefix)) <= 4 {
					surname := db.NormalizeAuthorSurname(info.author)
					if surname != "" && strings.Contains(prefix, surname) {
						return true
					}
				}
			}
		}
	}
	return false
}

// canonicalizeOpenLibraryDocs filters obvious noise/foreign duplicates and ensures that when
// multiple Open Library work records share a normalized title, the highest-edition work with a
// cover is processed first (so typos, authorless dupes, and 1-edition study guides collapse cleanly).
func canonicalizeOpenLibraryDocs(docs []olDoc, latinQuery bool) []olDoc {
	filtered := make([]olDoc, 0, len(docs))
	for _, d := range docs {
		if strings.TrimSpace(d.Title) == "" {
			continue
		}
		if db.ParseOLWorkID(d.Key) == "" {
			continue
		}
		if isOpenLibraryNoiseDoc(d) || isLikelyNonEnglishDoc(d, latinQuery) {
			continue
		}
		filtered = append(filtered, d)
	}

	// Preserve Open Library's overall relevance order across *distinct* titles,
	// while promoting the canonical highest-edition record within each identical normalized title.
	type docSlot struct {
		doc        olDoc
		firstIndex int
		normTitle  string
	}
	bestIdx := map[string]int{}
	slots := make([]docSlot, 0, len(filtered))
	for i, d := range filtered {
		primaryAuthor := ""
		if len(d.AuthorName) > 0 {
			primaryAuthor = d.AuthorName[0]
		}
		cleanTitle := stripTrailingAuthorFromTitle(d.Title, primaryAuthor)
		nt := db.NormalizeTitle(cleanTitle)
		first := i
		if prev, ok := bestIdx[nt]; ok {
			first = prev
		} else {
			bestIdx[nt] = i
		}
		slots = append(slots, docSlot{doc: d, firstIndex: first, normTitle: nt})
	}
	sort.SliceStable(slots, func(i, j int) bool {
		if slots[i].firstIndex != slots[j].firstIndex {
			return slots[i].firstIndex < slots[j].firstIndex
		}
		// Same normalized title: prefer higher edition count, then having a cover, then having an author
		di, dj := slots[i].doc, slots[j].doc
		if di.EditionCount != dj.EditionCount {
			return di.EditionCount > dj.EditionCount
		}
		ci, cj := di.CoverI > 0, dj.CoverI > 0
		if ci != cj {
			return ci
		}
		return len(di.AuthorName) > len(dj.AuthorName)
	})

	out := make([]olDoc, len(slots))
	for i, s := range slots {
		out[i] = s.doc
	}
	return out
}

// Search queries Open Library + local Project Gutenberg FTS5 in parallel.
func (s *Service) Search(ctx context.Context, query string, libraryBooks []db.BookRow, userID string, isAdmin bool) (*SearchResponse, error) {
	return s.SearchWithSource(ctx, query, "all", libraryBooks, userID, isAdmin)
}

// SearchWithSource searches Project Gutenberg (fast local FTS5) and optionally Open Library,
// deduplicating noisy Open Library editions/study guides and prioritizing downloadable Gutenberg hits.
func (s *Service) SearchWithSource(ctx context.Context, query, source string, libraryBooks []db.BookRow, userID string, isAdmin bool) (*SearchResponse, error) {
	q := strings.TrimSpace(query)
	source = strings.ToLower(strings.TrimSpace(source))
	if source != "gutenberg" && source != "openlibrary" {
		source = "all"
	}

	gtCount, _, _, _ := s.CatalogInfo()
	res := &SearchResponse{
		Query:            q,
		Items:            []SearchItem{},
		GutenbergIndexed: gtCount,
	}
	if len([]rune(q)) < 2 {
		return res, nil
	}

	var (
		wg     sync.WaitGroup
		olDocs []olDoc
		olErr  error
		gtHits []db.GutenbergEntry
		gtErr  error
	)

	if source == "all" || source == "openlibrary" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			olDocs, olErr = s.queryOpenLibrary(ctx, q, 28)
		}()
	}
	if (source == "all" || source == "gutenberg") && s.Catalog != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gtHits, gtErr = s.Catalog.Search(ctx, q, 40)
		}()
	}
	wg.Wait()

	if olErr != nil && source != "gutenberg" {
		res.OpenLibraryFailed = true
	}
	if gtErr != nil {
		gtHits = nil
	}

	olDocs = canonicalizeOpenLibraryDocs(olDocs, queryIsLatinScript(q))

	// Build Gutenberg lookup maps preferring canonical (English, lowest ID) editions
	gtByFull := map[string]db.GutenbergEntry{}
	gtByBase := map[string]db.GutenbergEntry{}
	addGT := func(g db.GutenbergEntry) {
		nk := g.NormKey
		if nk == "" {
			nk = db.NormalizeBookMatchKey(g.Title, g.Author)
		}
		if nk != "" {
			if prev, ok := gtByFull[nk]; ok {
				gtByFull[nk] = preferGutenbergCandidate(prev, g)
			} else {
				gtByFull[nk] = g
			}
		}
		bnk := g.BaseNormKey
		if bnk == "" {
			bnk = db.NormalizeBaseBookMatchKey(g.Title, g.Author)
		}
		if bnk != "" {
			if prev, ok := gtByBase[bnk]; ok {
				gtByBase[bnk] = preferGutenbergCandidate(prev, g)
			} else {
				gtByBase[bnk] = g
			}
		}
	}
	for _, g := range gtHits {
		addGT(g)
	}

	// Look up exact full & subtitle-base matches across the entire Gutenberg store for Open Library docs
	if s.Catalog != nil && len(olDocs) > 0 {
		fullKeys := make([]string, 0, len(olDocs))
		baseKeys := make([]string, 0, len(olDocs))
		for _, d := range olDocs {
			author := ""
			if len(d.AuthorName) > 0 {
				author = d.AuthorName[0]
			}
			cleanTitle := stripTrailingAuthorFromTitle(d.Title, author)
			nk := db.NormalizeBookMatchKey(cleanTitle, author)
			if nk != "" {
				fullKeys = append(fullKeys, nk)
			}
			bnk := db.NormalizeBaseBookMatchKey(cleanTitle, author)
			if bnk != "" && bnk == nk {
				baseKeys = append(baseKeys, bnk)
			} else if (d.FirstPublishYear == 0 || d.FirstPublishYear <= 1935) && bnk != "" {
				baseKeys = append(baseKeys, bnk)
			}
		}
		if byFull, byBase, err := s.Catalog.FindByNormKeys(fullKeys, baseKeys); err == nil {
			for _, g := range byFull {
				addGT(g)
			}
			for _, g := range byBase {
				addGT(g)
			}
		}
	}

	libIdx := buildLibraryIndex(libraryBooks)
	consumedGT := map[int]bool{}
	seenWorkID := map[string]bool{}
	seenNorm := map[string]bool{}
	seenGTBase := map[string]bool{}
	seenTitles := map[string]seenTitleInfo{}

	freeItems := make([]SearchItem, 0, 12)
	moreItems := make([]SearchItem, 0, 12)

	// 1. Process canonicalized Open Library results: merged Gutenberg classics go into freeItems,
	//    deduplicated non-Gutenberg works go into moreItems.
	for _, d := range olDocs {
		title := strings.TrimSpace(d.Title)
		workID := db.ParseOLWorkID(d.Key)
		if title == "" || workID == "" || seenWorkID[workID] {
			continue
		}
		seenWorkID[workID] = true

		author := ""
		if len(d.AuthorName) > 0 {
			maxA := len(d.AuthorName)
			if maxA > 2 {
				maxA = 2
			}
			author = strings.Join(d.AuthorName[:maxA], ", ")
		}
		primaryAuthor := ""
		if len(d.AuthorName) > 0 {
			primaryAuthor = d.AuthorName[0]
		}
		isbn := pickBestISBN(d.ISBN)

		cleanTitle := stripTrailingAuthorFromTitle(title, primaryAuthor)
		nt := db.NormalizeTitle(cleanTitle)
		nk := db.NormalizeBookMatchKey(cleanTitle, primaryAuthor)
		bnk := db.NormalizeBaseBookMatchKey(cleanTitle, primaryAuthor)

		if libIdx.matchSlug(cleanTitle, primaryAuthor, isbn) != "" {
			if g, ok := gtByFull[nk]; ok {
				consumedGT[g.GutenbergID] = true
			} else if bnk != "" && (bnk == nk || d.FirstPublishYear == 0 || d.FirstPublishYear <= 1935) {
				if g, ok := gtByBase[bnk]; ok {
					consumedGT[g.GutenbergID] = true
				}
			}
			if nk != "" {
				seenNorm[nk] = true
			}
			if nt != "" {
				seenTitles[nt] = seenTitleInfo{author: primaryAuthor, editionCount: max(d.EditionCount, 50)}
			}
			continue
		}

		if nk != "" && seenNorm[nk] {
			continue
		}

		// Collapse same-title duplicates (author typos like "Hemmingway", authorless dupes,
		// low-edition study guides / soundtracks sharing the exact book title).
		if prev, exists := seenTitles[nt]; exists && nt != "" {
			if sameOrTypoAuthor(prev.author, primaryAuthor) || d.EditionCount < 15 {
				continue
			}
		}
		if isCommentaryVariantOf(nt, d.EditionCount, seenTitles) {
			continue
		}

		if nk != "" {
			seenNorm[nk] = true
		}
		if nt != "" {
			if prev, exists := seenTitles[nt]; !exists || d.EditionCount > prev.editionCount {
				seenTitles[nt] = seenTitleInfo{author: primaryAuthor, editionCount: d.EditionCount}
			}
		}

		item := SearchItem{
			ID:       "ol:" + workID,
			Title:    cleanTitle,
			Author:   author,
			Year:     d.FirstPublishYear,
			ISBN:     isbn,
			OLWorkID: workID,
			CoverID:  d.CoverI,
			Pages:    d.NumberOfPagesMedian,
			Subjects: trimSubjects(d.Subject, 6),
		}
		if d.CoverI > 0 {
			item.CoverURL = fmt.Sprintf("/api/discover/cover/ol/%d?size=m", d.CoverI)
		}
		if len(d.Language) > 0 {
			item.Language = d.Language[0]
		}

		if g, ok := gtByFull[nk]; ok {
			item.GutenbergID = g.GutenbergID
			item.HasFreeEPUB = true
			consumedGT[g.GutenbergID] = true
			if g.NormKey != "" {
				seenNorm[g.NormKey] = true
			}
			if g.BaseNormKey != "" {
				seenGTBase[g.BaseNormKey] = true
			}
		} else if bnk != "" && (bnk == nk || d.FirstPublishYear == 0 || d.FirstPublishYear <= 1935) {
			if g, ok := gtByBase[bnk]; ok {
				item.GutenbergID = g.GutenbergID
				item.HasFreeEPUB = true
				consumedGT[g.GutenbergID] = true
				if g.NormKey != "" {
					seenNorm[g.NormKey] = true
				}
				if g.BaseNormKey != "" {
					seenGTBase[g.BaseNormKey] = true
				}
			}
		}

		if item.HasFreeEPUB {
			if item.CoverURL == "" {
				item.CoverURL = fmt.Sprintf("/api/discover/cover/gutenberg/%d?size=m", item.GutenbergID)
			}
			if nt != "" {
				// Boost seenTitle edition weight so Open Library study guides matching this classic are dropped
				seenTitles[nt] = seenTitleInfo{author: primaryAuthor, editionCount: max(d.EditionCount, 50)}
			}
			if len(freeItems) < 12 {
				freeItems = append(freeItems, item)
			}
		} else if len(moreItems) < 12 {
			moreItems = append(moreItems, item)
		}
	}

	// 2. Append remaining unmerged Gutenberg hits into freeItems (deduped by full & base key)
	maxFree := 12
	for _, g := range gtHits {
		if len(freeItems) >= maxFree {
			break
		}
		if consumedGT[g.GutenbergID] {
			continue
		}
		if libIdx.matchSlug(g.Title, g.Author, "") != "" {
			continue
		}
		nk := g.NormKey
		if nk == "" {
			nk = db.NormalizeBookMatchKey(g.Title, g.Author)
		}
		bnk := g.BaseNormKey
		if bnk == "" {
			bnk = db.NormalizeBaseBookMatchKey(g.Title, g.Author)
		}
		if (nk != "" && seenNorm[nk]) || (bnk != "" && seenGTBase[bnk]) {
			continue
		}
		if nk != "" {
			seenNorm[nk] = true
		}
		if bnk != "" {
			seenGTBase[bnk] = true
		}
		freeItems = append(freeItems, SearchItem{
			ID:          fmt.Sprintf("gutenberg:%d", g.GutenbergID),
			Title:       g.Title,
			Author:      g.Author,
			GutenbergID: g.GutenbergID,
			CoverURL:    fmt.Sprintf("/api/discover/cover/gutenberg/%d?size=m", g.GutenbergID),
			HasFreeEPUB: true,
			Language:    g.Language,
			Subjects:    splitAndTrimList(g.Subjects, 5),
		})
	}

	// Ensure no Open Library card in moreItems duplicates a book already shown in freeItems
	if len(freeItems) > 0 && len(moreItems) > 0 {
		freeTitleAuthor := map[string]string{}
		for _, f := range freeItems {
			if nt := db.NormalizeTitle(f.Title); nt != "" {
				freeTitleAuthor[nt] = f.Author
			}
			if bt := db.NormalizeBaseTitle(f.Title); bt != "" {
				if _, ok := freeTitleAuthor[bt]; !ok {
					freeTitleAuthor[bt] = f.Author
				}
			}
		}
		filteredMore := moreItems[:0]
		for _, m := range moreItems {
			nt := db.NormalizeTitle(m.Title)
			if fa, ok := freeTitleAuthor[nt]; ok && sameOrTypoAuthor(fa, m.Author) {
				continue
			}
			filteredMore = append(filteredMore, m)
		}
		moreItems = filteredMore
	}

	items := make([]SearchItem, 0, len(freeItems)+len(moreItems))
	items = append(items, freeItems...)
	items = append(items, moreItems...)

	// 3. Annotate pending request state
	s.annotateRequestState(items, userID, isAdmin)

	res.Items = items
	return res, nil
}

func (s *Service) annotateRequestState(items []SearchItem, userID string, isAdmin bool) {
	if len(items) == 0 || s.DB == nil {
		return
	}
	pending, err := s.DB.ListPendingBookRequests()
	if err != nil || len(pending) == 0 {
		return
	}
	normUID := strings.ToLower(strings.TrimSpace(userID))
	for i := range items {
		it := &items[i]
		nk := db.NormalizeBookMatchKey(it.Title, it.Author)
		count := 0
		for _, r := range pending {
			matched := (it.OLWorkID != "" && r.OLWorkID == it.OLWorkID) ||
				(it.GutenbergID > 0 && r.GutenbergID == it.GutenbergID) ||
				(nk != "" && r.NormKey == nk)
			if !matched {
				continue
			}
			count++
			if strings.EqualFold(r.UserID, normUID) {
				it.RequestedByMe = true
				it.MyRequestID = r.ID
			}
		}
		if isAdmin {
			it.PendingRequests = count
		}
	}
}

// Detail lazy-loads full preview metadata (synopsis, subjects, high-res cover, outbound links).
func (s *Service) Detail(ctx context.Context, dq DetailQuery, libraryBooks []db.BookRow, userID string, isAdmin bool) (*BookPreview, error) {
	workID := db.ParseOLWorkID(dq.OLWorkID)
	gtID := dq.GutenbergID
	if gtID < 0 || gtID >= 10_000_000 {
		gtID = 0
	}
	coverID := dq.CoverID
	if coverID < 0 {
		coverID = 0
	}
	year := dq.Year
	if year < 0 || year > 2200 {
		year = 0
	}
	pages := dq.Pages
	if pages < 0 || pages > 50000 {
		pages = 0
	}
	title := db.TruncateRunes(strings.TrimSpace(dq.Title), 200)
	author := db.TruncateRunes(strings.TrimSpace(dq.Author), 150)

	if workID == "" && gtID == 0 && title == "" {
		return nil, fmt.Errorf("ol_work_id, gutenberg_id, or title is required")
	}

	preview := &BookPreview{
		SearchItem: SearchItem{
			Title:       title,
			Author:      author,
			Year:        year,
			ISBN:        db.NormalizeISBN(dq.ISBN),
			OLWorkID:    workID,
			CoverID:     coverID,
			GutenbergID: gtID,
			HasFreeEPUB: gtID > 0,
			Pages:       pages,
		},
	}

	// Enrich from local Gutenberg catalog if gutenberg_id is present
	if gtID > 0 && s.Catalog != nil {
		if g, err := s.Catalog.GetByID(gtID); err == nil && g != nil {
			if preview.Title == "" {
				preview.Title = g.Title
			}
			if preview.Author == "" {
				preview.Author = g.Author
			}
			if preview.Language == "" {
				preview.Language = g.Language
			}
			preview.Subjects = splitAndTrimList(g.Subjects, 8)
			preview.Bookshelves = splitAndTrimList(g.Bookshelves, 6)
		}
	}

	// If this is a Gutenberg-only card, try a quick Open Library lookup to enrich cover + synopsis + year
	if workID == "" && preview.Title != "" {
		q := preview.Title
		if preview.Author != "" {
			q += " " + preview.Author
		}
		if docs, err := s.queryOpenLibrary(ctx, db.TruncateRunes(q, 180), 5); err == nil {
			targetFull := db.NormalizeBookMatchKey(preview.Title, preview.Author)
			targetBase := db.NormalizeBaseBookMatchKey(preview.Title, preview.Author)
			for _, d := range docs {
				primaryAuthor := ""
				if len(d.AuthorName) > 0 {
					primaryAuthor = d.AuthorName[0]
				}
				docFull := db.NormalizeBookMatchKey(d.Title, primaryAuthor)
				docBase := db.NormalizeBaseBookMatchKey(d.Title, primaryAuthor)
				if (targetFull != "" && docFull == targetFull) || (targetBase != "" && docBase == targetBase) {
					if wid := db.ParseOLWorkID(d.Key); wid != "" {
						workID = wid
						preview.OLWorkID = wid
					}
					if preview.CoverID == 0 && d.CoverI > 0 {
						preview.CoverID = d.CoverI
					}
					if preview.Year == 0 && d.FirstPublishYear > 0 {
						preview.Year = d.FirstPublishYear
					}
					if preview.ISBN == "" {
						preview.ISBN = pickBestISBN(d.ISBN)
					}
					if preview.Pages == 0 && d.NumberOfPagesMedian > 0 {
						preview.Pages = d.NumberOfPagesMedian
					}
					break
				}
			}
		}
	}

	// If no Gutenberg ID yet, check local catalog by full (and for classics, base) norm_key
	if preview.GutenbergID == 0 && preview.Title != "" && s.Catalog != nil {
		nk := db.NormalizeBookMatchKey(preview.Title, preview.Author)
		var baseKeys []string
		bnk := ""
		if preview.Year == 0 || preview.Year <= 1935 {
			bnk = db.NormalizeBaseBookMatchKey(preview.Title, preview.Author)
			if bnk != "" {
				baseKeys = []string{bnk}
			}
		}
		if byFull, byBase, err := s.Catalog.FindByNormKeys([]string{nk}, baseKeys); err == nil {
			if g, ok := byFull[nk]; ok {
				preview.GutenbergID = g.GutenbergID
				preview.HasFreeEPUB = true
				if len(preview.Bookshelves) == 0 {
					preview.Bookshelves = splitAndTrimList(g.Bookshelves, 6)
				}
			} else if bnk != "" {
				if g, ok := byBase[bnk]; ok {
					preview.GutenbergID = g.GutenbergID
					preview.HasFreeEPUB = true
					if len(preview.Bookshelves) == 0 {
						preview.Bookshelves = splitAndTrimList(g.Bookshelves, 6)
					}
				}
			}
		}
	}

	// Fetch Open Library work details and Project Gutenberg RDF summary in parallel
	var (
		olWork *olWorkDetail
		gtDesc string
	)
	var detailWG sync.WaitGroup
	if workID != "" {
		detailWG.Add(1)
		go func() {
			defer detailWG.Done()
			if w, err := s.fetchOLWork(ctx, workID); err == nil && w != nil {
				olWork = w
			}
		}()
	}
	if preview.GutenbergID > 0 {
		detailWG.Add(1)
		go func() {
			defer detailWG.Done()
			if d, err := s.FetchGutenbergSummary(ctx, preview.GutenbergID); err == nil && d != "" {
				gtDesc = d
			}
		}()
	}
	detailWG.Wait()

	if olWork != nil {
		if preview.Title == "" && olWork.Title != "" {
			preview.Title = strings.TrimSpace(olWork.Title)
		}
		preview.Description = extractOLDescription(olWork.DescriptionRaw)
		if len(olWork.Subjects) > 0 {
			preview.Subjects = trimSubjects(olWork.Subjects, 8)
		}
		if preview.CoverID == 0 {
			for _, cid := range olWork.Covers {
				if cid > 0 {
					preview.CoverID = cid
					break
				}
			}
		}
		if preview.Year == 0 && olWork.FirstPublishDate != "" {
			preview.Year = parseYearFromDate(olWork.FirstPublishDate)
		}
	}
	// Use Gutenberg's clean marc520 summary whenever Open Library has no description
	// (or timed out, or returned only a tiny stub shorter than Gutenberg's summary).
	if gtDesc != "" && (preview.Description == "" || (len(preview.Description) < 60 && len(gtDesc) > len(preview.Description))) {
		preview.Description = gtDesc
	}

	// Set canonical ID & cover URLs
	if preview.OLWorkID != "" {
		preview.ID = "ol:" + preview.OLWorkID
	} else if preview.GutenbergID > 0 {
		preview.ID = fmt.Sprintf("gutenberg:%d", preview.GutenbergID)
	}
	if preview.CoverID > 0 {
		preview.CoverURL = fmt.Sprintf("/api/discover/cover/ol/%d?size=m", preview.CoverID)
		preview.LargeCoverURL = fmt.Sprintf("/api/discover/cover/ol/%d?size=l", preview.CoverID)
	} else if preview.GutenbergID > 0 {
		preview.CoverURL = fmt.Sprintf("/api/discover/cover/gutenberg/%d?size=m", preview.GutenbergID)
		preview.LargeCoverURL = fmt.Sprintf("/api/discover/cover/gutenberg/%d?size=m", preview.GutenbergID)
	}

	libIdx := buildLibraryIndex(libraryBooks)
	preview.InLibrarySlug = libIdx.matchSlug(preview.Title, preview.Author, preview.ISBN)

	tmp := []SearchItem{preview.SearchItem}
	s.annotateRequestState(tmp, userID, isAdmin)
	preview.SearchItem = tmp[0]

	preview.Links = s.BuildLinks(preview.Title, preview.Author, preview.Year, preview.ISBN, preview.OLWorkID, preview.GutenbergID)
	return preview, nil
}

var (
	editionNoiseRe = regexp.MustCompile(`(?i)\b(?:\d+(?:st|nd|rd|th)\s+(?:ed(?:ition)?\.?)|(?:revised|expanded|updated|anniversary|illustrated|abridged|unabridged)\s+(?:ed(?:ition)?\.?))\b`)
)

func cleanLookupTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "("); idx >= 4 {
		s = strings.TrimSpace(s[:idx])
	}
	s = editionNoiseRe.ReplaceAllString(s, "")
	return strings.TrimSpace(wsCollapseRe.ReplaceAllString(s, " "))
}

func cleanLookupAuthor(raw string) string {
	return formatSingleGutenbergAuthor(raw)
}

// LookupSummary finds the best available summary for a library book by checking
// Project Gutenberg's local catalog (+ pg<id>.rdf marc520) and Open Library.
func (s *Service) LookupSummary(ctx context.Context, title, author, isbn string) (summary string, source string, err error) {
	cleanTitle := cleanLookupTitle(title)
	cleanAuthor := cleanLookupAuthor(author)
	normISBN := db.NormalizeISBN(isbn)

	// 1. Check local Project Gutenberg catalog by exact/base normalized key first (instant)
	if s.Catalog != nil && cleanTitle != "" {
		nk := db.NormalizeBookMatchKey(cleanTitle, cleanAuthor)
		bnk := db.NormalizeBaseBookMatchKey(cleanTitle, cleanAuthor)
		if byFull, byBase, findErr := s.Catalog.FindByNormKeys([]string{nk}, []string{bnk}); findErr == nil {
			var match *db.GutenbergEntry
			if g, ok := byFull[nk]; ok {
				match = &g
			} else if g, ok := byBase[bnk]; ok {
				match = &g
			}
			if match != nil {
				if desc, gtErr := s.FetchGutenbergSummary(ctx, match.GutenbergID); gtErr == nil && desc != "" {
					return desc, "Project Gutenberg", nil
				}
			}
		}
	}

	// 2. Query Open Library (by ISBN first if available, then by clean title + author)
	tryOLQuery := func(q string) string {
		if strings.TrimSpace(q) == "" {
			return ""
		}
		docs, qErr := s.queryOpenLibrary(ctx, q, 10)
		if qErr != nil || len(docs) == 0 {
			return ""
		}
		docs = canonicalizeOpenLibraryDocs(docs, queryIsLatinScript(q))
		targetFull := db.NormalizeTitle(cleanTitle)
		targetBase := db.NormalizeBaseTitle(cleanTitle)
		tried := 0
		for _, d := range docs {
			wid := db.ParseOLWorkID(d.Key)
			if wid == "" {
				continue
			}
			primaryAuthor := ""
			if len(d.AuthorName) > 0 {
				primaryAuthor = d.AuthorName[0]
			}
			// Require author match when we know both authors (unless matched via exact ISBN)
			if q != normISBN && cleanAuthor != "" && primaryAuthor != "" && !sameOrTypoAuthor(cleanAuthor, primaryAuthor) {
				continue
			}
			docTitle := stripTrailingAuthorFromTitle(d.Title, primaryAuthor)
			dtFull := db.NormalizeTitle(docTitle)
			dtBase := db.NormalizeBaseTitle(docTitle)
			titleMatch := q == normISBN ||
				(targetFull != "" && (dtFull == targetFull || dtBase == targetFull)) ||
				(targetBase != "" && (dtFull == targetBase || dtBase == targetBase))
			if !titleMatch {
				continue
			}
			tried++
			if work, wErr := s.fetchOLWork(ctx, wid); wErr == nil && work != nil {
				if desc := extractOLDescription(work.DescriptionRaw); desc != "" {
					return desc
				}
			}
			if tried >= 3 {
				break
			}
		}
		return ""
	}

	if normISBN != "" {
		if desc := tryOLQuery(normISBN); desc != "" {
			return desc, "Open Library", nil
		}
	}
	if cleanTitle != "" {
		q := cleanTitle
		if cleanAuthor != "" {
			q += " " + cleanAuthor
		}
		if desc := tryOLQuery(q); desc != "" {
			return desc, "Open Library", nil
		}
		// Fallback to title-only if author formatting/translator differed
		if cleanAuthor != "" {
			if desc := tryOLQuery(cleanTitle); desc != "" {
				return desc, "Open Library", nil
			}
		}
	}

	// 3. Final Gutenberg FTS fallback (catches classics with alternate titles like "The Histories" -> "The History of Herodotus")
	if s.Catalog != nil && cleanTitle != "" {
		q := cleanTitle
		if sn := db.NormalizeAuthorSurname(cleanAuthor); sn != "" {
			q += " " + sn
		}
		if hits, sErr := s.Catalog.Search(ctx, q, 6); sErr == nil {
			for _, g := range hits {
				if cleanAuthor != "" && !sameOrTypoAuthor(cleanAuthor, g.Author) {
					continue
				}
				if desc, gtErr := s.FetchGutenbergSummary(ctx, g.GutenbergID); gtErr == nil && desc != "" {
					return desc, "Project Gutenberg", nil
				}
			}
		}
	}

	return "", "", nil
}

// BuildLinks creates clean outbound links ("Where to get it") for any discovered book or request.
func (s *Service) BuildLinks(title, author string, year int, isbn, olWorkID string, gutenbergID int) []ExternalLink {
	query := strings.TrimSpace(title)
	if a := strings.TrimSpace(author); a != "" {
		if query != "" {
			query += " " + a
		} else {
			query = a
		}
	}
	storeQuery := db.NormalizeISBN(isbn)
	if storeQuery == "" {
		storeQuery = query
	}
	if query == "" && storeQuery == "" && olWorkID == "" && gutenbergID <= 0 {
		return []ExternalLink{}
	}

	isClassic := gutenbergID > 0 || (year > 0 && year <= 1930)
	links := make([]ExternalLink, 0, 6)

	if isClassic && query != "" {
		links = append(links, ExternalLink{
			ID:    "standardebooks",
			Label: "Standard Ebooks",
			Kind:  "free",
			URL:   "https://standardebooks.org/ebooks?query=" + url.QueryEscape(query),
		})
	}
	if gutenbergID > 0 && gutenbergID < 10_000_000 {
		links = append(links, ExternalLink{
			ID:    "gutenberg",
			Label: "Project Gutenberg",
			Kind:  "free",
			URL:   fmt.Sprintf("https://www.gutenberg.org/ebooks/%d", gutenbergID),
		})
	}
	if query != "" {
		libbyURL := "https://www.overdrive.com/search?q=" + url.QueryEscape(query)
		if custom := strings.TrimRight(strings.TrimSpace(s.Cfg.DiscoverLibbyURL), "/"); custom != "" {
			if parsed, err := url.Parse(custom); err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" {
				host := strings.ToLower(parsed.Hostname())
				if host == "libbyapp.com" || strings.HasSuffix(host, ".libbyapp.com") {
					libbyURL = custom + "/search/query-" + url.PathEscape(query) + "/page-1"
				} else {
					libbyURL = custom + "/search?query=" + url.QueryEscape(query)
				}
			}
		}
		links = append(links, ExternalLink{
			ID:    "libby",
			Label: "Libby / OverDrive",
			Kind:  "borrow",
			URL:   libbyURL,
		})
	}
	if storeQuery != "" {
		links = append(links,
			ExternalLink{
				ID:    "kobo",
				Label: "Kobo",
				Kind:  "buy",
				URL:   "https://www.kobo.com/us/en/search?query=" + url.QueryEscape(storeQuery),
			},
			ExternalLink{
				ID:    "bookshop",
				Label: "Bookshop.org",
				Kind:  "buy",
				URL:   "https://bookshop.org/search?keywords=" + url.QueryEscape(storeQuery),
			},
		)
	}
	if wid := db.ParseOLWorkID(olWorkID); wid != "" {
		links = append(links, ExternalLink{
			ID:    "openlibrary",
			Label: "Open Library",
			Kind:  "info",
			URL:   "https://openlibrary.org/works/" + wid,
		})
	}
	return links
}

// FetchCover downloads (once, singleflight-deduped, concurrency-limited) and caches cover
// thumbnails on disk under CacheDir/discover/covers with bounded LRU pruning.
func (s *Service) FetchCover(ctx context.Context, source, id, size string) (string, string, error) {
	source = strings.ToLower(strings.TrimSpace(source))
	id = strings.TrimSpace(id)
	size = strings.ToLower(strings.TrimSpace(size))
	if source == "gutenberg" || size != "l" {
		// Gutenberg only provides medium covers; normalize size to avoid duplicate cached files.
		size = "m"
	}
	if (source != "ol" && source != "gutenberg") || !validNumericID.MatchString(id) {
		return "", "", fmt.Errorf("invalid cover reference")
	}

	dir := s.coversCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	baseName := fmt.Sprintf("%s-%s-%s", source, id, size)
	imgPath := filepath.Join(dir, baseName+".jpg")
	missPath := filepath.Join(dir, baseName+".missing")

	if st, err := os.Stat(imgPath); err == nil && st.Size() > 0 {
		return imgPath, "image/jpeg", nil
	}
	if st, err := os.Stat(missPath); err == nil && time.Since(st.ModTime()) < missingCoverTTL {
		return "", "", os.ErrNotExist
	}

	// Singleflight deduplication across concurrent requests for the same cover
	s.coverMu.Lock()
	if fl, ok := s.coverFlights[baseName]; ok {
		s.coverMu.Unlock()
		select {
		case <-fl.done:
			return fl.path, fl.ct, fl.err
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	fl := &coverFlight{done: make(chan struct{})}
	s.coverFlights[baseName] = fl
	s.coverMu.Unlock()

	defer func() {
		s.coverMu.Lock()
		delete(s.coverFlights, baseName)
		s.coverMu.Unlock()
		close(fl.done)
	}()

	// Bound concurrent upstream fetches
	select {
	case s.coverSem <- struct{}{}:
		defer func() { <-s.coverSem }()
	case <-ctx.Done():
		fl.err = ctx.Err()
		return "", "", fl.err
	}

	// Re-check disk after acquiring flight/semaphore
	if st, err := os.Stat(imgPath); err == nil && st.Size() > 0 {
		fl.path, fl.ct = imgPath, "image/jpeg"
		return fl.path, fl.ct, nil
	}

	var upstream string
	switch source {
	case "ol":
		olSize := "M"
		if size == "l" {
			olSize = "L"
		}
		upstream = fmt.Sprintf("%s/b/id/%s-%s.jpg?default=false", strings.TrimRight(s.OLCoversBaseURL, "/"), id, olSize)
	case "gutenberg":
		upstream = fmt.Sprintf("%s/cache/epub/%s/pg%s.cover.medium.jpg", strings.TrimRight(s.GutenbergBaseURL, "/"), id, id)
	}

	cCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cCtx, http.MethodGet, upstream, nil)
	if err != nil {
		fl.err = err
		return "", "", err
	}
	req.Header.Set("User-Agent", s.userAgent())

	resp, err := s.httpClient().Do(req)
	if err != nil {
		fl.err = err
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		_ = os.WriteFile(missPath, []byte("404"), 0o644)
		s.maybePruneCoverCache(dir)
		fl.err = os.ErrNotExist
		return "", "", os.ErrNotExist
	}
	if resp.StatusCode != http.StatusOK {
		fl.err = fmt.Errorf("upstream cover HTTP %d", resp.StatusCode)
		return "", "", fl.err
	}

	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if ct != "" && !strings.HasPrefix(ct, "image/") {
		_ = os.WriteFile(missPath, []byte("not-image"), 0o644)
		fl.err = os.ErrNotExist
		return "", "", os.ErrNotExist
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil {
		fl.err = err
		return "", "", err
	}
	if len(data) == 0 || len(data) > maxCoverBytes {
		fl.err = os.ErrNotExist
		return "", "", os.ErrNotExist
	}
	detectedCT := http.DetectContentType(data)
	if !strings.HasPrefix(detectedCT, "image/") {
		_ = os.WriteFile(missPath, []byte("invalid-image"), 0o644)
		fl.err = os.ErrNotExist
		return "", "", os.ErrNotExist
	}

	tmpFile, err := os.CreateTemp(dir, baseName+".tmp-*")
	if err != nil {
		fl.err = err
		return "", "", err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		fl.err = err
		return "", "", err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		fl.err = err
		return "", "", err
	}
	if err := os.Rename(tmpPath, imgPath); err != nil {
		_ = os.Remove(tmpPath)
		fl.err = err
		return "", "", err
	}
	_ = os.Remove(missPath)
	s.maybePruneCoverCache(dir)

	fl.path = imgPath
	fl.ct = detectedCT
	return imgPath, detectedCT, nil
}

func (s *Service) maybePruneCoverCache(dir string) {
	s.coverMu.Lock()
	if time.Since(s.lastPruneTime) < coverPruneInterval {
		s.coverMu.Unlock()
		return
	}
	s.lastPruneTime = time.Now()
	s.coverMu.Unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		path    string
		size    int64
		modTime time.Time
	}
	var kept []fileInfo
	var totalBytes int64
	now := time.Now()

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			continue
		}
		if strings.HasSuffix(name, ".missing") && now.Sub(info.ModTime()) >= missingCoverTTL {
			_ = os.Remove(full)
			continue
		}
		if strings.Contains(name, ".tmp-") && now.Sub(info.ModTime()) >= time.Hour {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, fileInfo{path: full, size: info.Size(), modTime: info.ModTime()})
		totalBytes += info.Size()
	}

	if len(kept) <= maxCoverCacheFiles && totalBytes <= maxCoverCacheBytes {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		return kept[i].modTime.Before(kept[j].modTime)
	})
	for len(kept) > maxCoverCacheFiles || totalBytes > maxCoverCacheBytes {
		victim := kept[0]
		kept = kept[1:]
		totalBytes -= victim.size
		_ = os.Remove(victim.path)
	}
}

func trimSubjects(in []string, max int) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, max)
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || len(s) > 48 {
			continue
		}
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "nyt:") || strings.HasPrefix(low, "protected daisy") ||
			strings.HasPrefix(low, "in library") || strings.HasPrefix(low, "accessible book") ||
			strings.HasPrefix(low, "lending library") || strings.Contains(low, "open_syllabus") {
			continue
		}
		if seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, s)
		if len(out) >= max {
			break
		}
	}
	sort.Strings(out)
	return out
}

func splitAndTrimList(raw string, max int) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ";")
	return trimSubjects(parts, max)
}

func parseYearFromDate(raw string) int {
	m := yearInStrRe.FindString(raw)
	if m == "" {
		return 0
	}
	y, _ := strconv.Atoi(m)
	return y
}
