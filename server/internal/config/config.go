package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr               string
	RootDir            string
	BooksDir           string
	LexiconsDir        string
	CacheDir           string
	DBPath             string
	WatchDir           string
	ExportM4BDir       string
	ExportReadaloudDir   string
	LibraryEbookDirs     []string
	LibraryAudiobookDirs []string
	LibraryDirs          []string
	MediaRoot            string
	LibraryScanInterval  time.Duration
	AutoPublishM4B       bool
	TranscodeCacheMaxGB  int
	PythonBin            string
	WorkerIdleTimeout  time.Duration
	WorkerToken         string
	WorkerLeaseTimeout  time.Duration
	ParallelLocalAssist bool
	DevOrigin           string
	PublicURL           string // optional canonical http(s) origin for OPDS/Kobo/sync links (VARROVOX_PUBLIC_URL)
	SourceURL           string // optional http(s) URL to Corresponding Source (VARROVOX_SOURCE_URL, AGPLv3 §13)

	LLMProvider string
	LLMAPIKey   string
	LLMModel    string
	LLMBaseURL  string

	AuthMode                 string   // "local" | "none" | "cloudflare" | "proxy"
	CFAccessTeamDomain       string   // e.g. "myteam.cloudflareaccess.com"
	CFAccessAUD              string   // Cloudflare Access Application Audience tag
	ProxyUserHeader          string   // e.g. "Cf-Access-Authenticated-User-Email" or "Remote-User"
	AdminUsers               []string // lowercased emails/usernames always granted admin role
	DefaultReaderTags        []string // default allowed shelf tags for newly seen non-admin users (empty = all)
	TrustedProxies           []string // CIDRs/IPs allowed to assert identity via ProxyUserHeader (loopback is always trusted)
	InitialAdminUser         string   // optional one-time local admin bootstrap username/email (VARROVOX_INITIAL_ADMIN_USER)
	InitialAdminPassword     string   // optional one-time local admin bootstrap password (VARROVOX_INITIAL_ADMIN_PASSWORD)
	InitialAdminPasswordFile string   // optional file holding initial local admin password (VARROVOX_INITIAL_ADMIN_PASSWORD_FILE)
	InitialAdminName         string   // optional display name for seeded local admin (VARROVOX_INITIAL_ADMIN_NAME)

	DiscoverDisabled  bool   // set via VARROVOX_DISCOVER_ENABLED=false to turn off external discovery
	DiscoverLibbyURL  string // optional OverDrive/Libby library base URL (VARROVOX_LIBBY_URL)
	DiscoverUserAgent string // polite User-Agent for Open Library / Gutenberg requests
}

func (c Config) IsDiscoverEnabled() bool {
	return !c.DiscoverDisabled
}

func Load() Config {
	root := envOr("ROOT", detectRoot())
	dataDir := getEnv("DATA_DIR")
	defaultBooksDir := filepath.Join(root, "books")
	defaultLexiconsDir := filepath.Join(root, "lexicons")
	defaultCacheDir := filepath.Join(root, "cache")
	defaultDBPath := filepath.Join(root, "data", "varrovox.db")
	if dataDir != "" {
		defaultBooksDir = filepath.Join(dataDir, "books")
		defaultLexiconsDir = filepath.Join(dataDir, "lexicons")
		defaultCacheDir = filepath.Join(dataDir, "cache")
		defaultDBPath = filepath.Join(dataDir, "varrovox.db")
	}
	dbPath := envOr("DB_PATH", defaultDBPath)
	if filepath.Base(dbPath) == "varrovox.db" {
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			legacyDB := filepath.Join(filepath.Dir(dbPath), "e2a.db")
			if _, lerr := os.Stat(legacyDB); lerr == nil {
				dbPath = legacyDB
			}
		}
	}
	cfg := Config{
		Addr:               envOr("ADDR", "127.0.0.1:8080"),
		RootDir:            root,
		BooksDir:           envOr("BOOKS_DIR", defaultBooksDir),
		LexiconsDir:        envOr("LEXICONS_DIR", defaultLexiconsDir),
		CacheDir:           envOr("CACHE_DIR", defaultCacheDir),
		DBPath:             dbPath,
		WatchDir:             getEnv("WATCH_DIR"),
		ExportM4BDir:         getEnv("EXPORT_M4B_DIR"),
		ExportReadaloudDir:   getEnv("EXPORT_READALOUD_DIR"),
		LibraryEbookDirs:     splitDirList(getEnv("LIBRARY_EBOOK_DIRS")),
		LibraryAudiobookDirs: splitDirList(getEnv("LIBRARY_AUDIOBOOK_DIRS")),
		LibraryDirs:          splitDirList(getEnv("LIBRARY_DIRS")),
		MediaRoot:            cleanOptionalDir(getEnv("MEDIA_ROOT")),
		LibraryScanInterval:  15 * time.Minute,
		AutoPublishM4B:       parseBoolEnv(getEnv("AUTO_PUBLISH_M4B"), false),
		TranscodeCacheMaxGB:  5,
		PythonBin:            envOr("PYTHON", detectPython(root)),
		WorkerIdleTimeout:    5 * time.Minute,
		WorkerToken:          strings.TrimSpace(getEnv("WORKER_TOKEN")),
		WorkerLeaseTimeout:   60 * time.Second,
		ParallelLocalAssist:  parseBoolEnv(getEnv("PARALLEL_LOCAL_ASSIST"), true),
		DevOrigin:            strings.TrimSpace(getEnv("DEV_ORIGIN")),
		PublicURL:            strings.TrimRight(strings.TrimSpace(getEnv("PUBLIC_URL")), "/"),
		SourceURL:            strings.TrimSpace(getEnv("SOURCE_URL")),
		LLMProvider:          getEnv("LLM_PROVIDER"),
		LLMAPIKey:          getEnv("LLM_API_KEY"),
		LLMModel:           getEnv("LLM_MODEL"),
		LLMBaseURL:         getEnv("LLM_BASE_URL"),

		AuthMode:                 strings.ToLower(strings.TrimSpace(getEnv("AUTH_MODE"))),
		CFAccessTeamDomain:       normalizeTeamDomain(getEnv("CF_ACCESS_TEAM_DOMAIN")),
		CFAccessAUD:              strings.TrimSpace(getEnv("CF_ACCESS_AUD")),
		ProxyUserHeader:          strings.TrimSpace(getEnv("TRUST_PROXY_USER_HEADER")),
		AdminUsers:               splitCSVLower(getEnv("ADMIN_USERS")),
		DefaultReaderTags:        splitCSVLower(getEnv("DEFAULT_READER_TAGS")),
		TrustedProxies:           splitCSVLower(getEnv("TRUSTED_PROXIES")),
		InitialAdminUser:         strings.ToLower(strings.TrimSpace(getEnv("INITIAL_ADMIN_USER"))),
		InitialAdminPassword:     getEnv("INITIAL_ADMIN_PASSWORD"),
		InitialAdminPasswordFile: strings.TrimSpace(getEnv("INITIAL_ADMIN_PASSWORD_FILE")),
		InitialAdminName:         strings.TrimSpace(getEnv("INITIAL_ADMIN_NAME")),

		DiscoverDisabled:  !parseBoolEnv(getEnv("DISCOVER_ENABLED"), true),
		DiscoverLibbyURL:  strings.TrimRight(strings.TrimSpace(getEnv("LIBBY_URL")), "/"),
		DiscoverUserAgent: envOr("DISCOVER_USER_AGENT", "varrovox/1.0 (+https://varrovox.com)"),
	}

	if cfg.AuthMode == "" || cfg.AuthMode == "auto" {
		switch {
		case cfg.CFAccessTeamDomain != "" && cfg.CFAccessAUD != "":
			cfg.AuthMode = "cloudflare"
		case cfg.ProxyUserHeader != "":
			cfg.AuthMode = "proxy"
		default:
			cfg.AuthMode = "local"
		}
	}
	if cfg.AuthMode == "proxy" && cfg.ProxyUserHeader == "" {
		cfg.ProxyUserHeader = "Cf-Access-Authenticated-User-Email"
	}

	if d := getEnv("WORKER_IDLE"); d != "" {
		if parsed, err := time.ParseDuration(d); err == nil && parsed > 0 {
			cfg.WorkerIdleTimeout = parsed
		}
	}
	if d := getEnv("WORKER_LEASE_TIMEOUT"); d != "" {
		if parsed, err := time.ParseDuration(d); err == nil && parsed > 0 {
			cfg.WorkerLeaseTimeout = parsed
		}
	}
	if raw := strings.TrimSpace(getEnv("LIBRARY_SCAN_INTERVAL")); raw != "" {
		if !parseBoolEnv(raw, true) || raw == "0s" {
			cfg.LibraryScanInterval = 0
		} else if parsed, err := time.ParseDuration(raw); err == nil && parsed >= 0 {
			cfg.LibraryScanInterval = parsed
		}
	}
	if raw := strings.TrimSpace(getEnv("TRANSCODE_CACHE_MAX_GB")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			cfg.TranscodeCacheMaxGB = n
		}
	}

	// Convenience fallback to standard provider API keys only when the user explicitly opts into
	// that cloud provider via VARROVOX_LLM_PROVIDER (so ambient developer keys never trigger silent
	// external API calls when Auto-Prep is left at its default "local" mode).
	if cfg.LLMAPIKey == "" {
		switch cfg.LLMProvider {
		case "anthropic":
			if k := os.Getenv("ANTHROPIC_API_KEY"); k != "" {
				cfg.LLMAPIKey = k
			}
		case "openai":
			if k := os.Getenv("OPENAI_API_KEY"); k != "" {
				cfg.LLMAPIKey = k
			}
		}
	}
	if cfg.LLMProvider == "" && cfg.LLMAPIKey != "" {
		cfg.LLMProvider = "anthropic"
	}

	return cfg
}

// Validate rejects auth configurations that would otherwise silently fall back to a
// weaker mode (e.g. half-configured Cloudflare Access degrading to "none", where every
// visitor is admin). Call it on the result of Load before serving.
func (c Config) Validate() error {
	if (c.CFAccessTeamDomain == "") != (c.CFAccessAUD == "") {
		return errors.New("VARROVOX_CF_ACCESS_TEAM_DOMAIN and VARROVOX_CF_ACCESS_AUD must be set together")
	}
	switch c.AuthMode {
	case "local", "none", "proxy":
	case "cloudflare":
		if c.CFAccessTeamDomain == "" {
			return errors.New("VARROVOX_AUTH_MODE=cloudflare requires VARROVOX_CF_ACCESS_TEAM_DOMAIN and VARROVOX_CF_ACCESS_AUD")
		}
	default:
		return fmt.Errorf("unsupported VARROVOX_AUTH_MODE %q (want local, none, proxy, cloudflare, or auto)", c.AuthMode)
	}
	if c.InitialAdminPassword != "" && c.InitialAdminPasswordFile != "" {
		return errors.New("set either VARROVOX_INITIAL_ADMIN_PASSWORD or VARROVOX_INITIAL_ADMIN_PASSWORD_FILE, not both")
	}
	hasInitPass := c.InitialAdminPassword != "" || c.InitialAdminPasswordFile != ""
	if (c.InitialAdminUser != "") != hasInitPass {
		return errors.New("VARROVOX_INITIAL_ADMIN_USER and VARROVOX_INITIAL_ADMIN_PASSWORD (or VARROVOX_INITIAL_ADMIN_PASSWORD_FILE) must be set together")
	}
	for _, p := range c.TrustedProxies {
		if _, err := ParseProxyPrefix(p); err != nil {
			return fmt.Errorf("VARROVOX_TRUSTED_PROXIES: %w", err)
		}
	}
	if c.DiscoverLibbyURL != "" {
		u, err := url.Parse(c.DiscoverLibbyURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("VARROVOX_LIBBY_URL must be a valid http(s) URL, got %q", c.DiscoverLibbyURL)
		}
	}
	if c.DevOrigin != "" {
		u, err := url.Parse(c.DevOrigin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
			strings.Contains(u.Host, "*") {
			return fmt.Errorf("VARROVOX_DEV_ORIGIN must be an exact http(s) origin (e.g. http://localhost:5173), got %q", c.DevOrigin)
		}
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
			strings.Contains(u.Host, "*") {
			return fmt.Errorf("VARROVOX_PUBLIC_URL must be an exact http(s) origin (e.g. https://books.example.com), got %q", c.PublicURL)
		}
	}
	if c.SourceURL != "" {
		u, err := url.Parse(c.SourceURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return fmt.Errorf("VARROVOX_SOURCE_URL must be a valid http(s) URL, got %q", c.SourceURL)
		}
	}
	return nil
}

// ParseProxyPrefix accepts a CIDR ("172.18.0.0/16") or a bare IP ("172.18.0.1").
func ParseProxyPrefix(s string) (netip.Prefix, error) {
	if p, err := netip.ParsePrefix(s); err == nil {
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked(), nil
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid CIDR or IP %q", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// getEnv reads VARROVOX_<suffix>, falling back to legacy E2A_<suffix> for seamless upgrades.
func getEnv(suffix string) string {
	if v := os.Getenv("VARROVOX_" + suffix); v != "" {
		return v
	}
	return os.Getenv("E2A_" + suffix)
}

func envOr(suffix, fallback string) string {
	if v := getEnv(suffix); v != "" {
		return v
	}
	return fallback
}

func parseBoolEnv(raw string, defaultVal bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return defaultVal
	}
}

func cleanOptionalDir(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

// splitDirList parses path-list- or comma-separated absolute directory paths (e.g. "/media/books:/media/more"
// or "/media/books,/media/more"), deduplicating cleaned paths while preserving order.
// If the raw string itself exists as a directory (e.g. a single path containing a comma), it is kept intact.
func splitDirList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if cleaned := filepath.Clean(raw); filepath.IsAbs(cleaned) {
		if st, err := os.Stat(cleaned); err == nil && st.IsDir() {
			return []string{cleaned}
		}
	}
	sep := string(os.PathListSeparator)
	var parts []string
	if strings.Contains(raw, sep) {
		parts = filepath.SplitList(raw)
	} else {
		parts = strings.Split(raw, ",")
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if !filepath.IsAbs(p) {
			continue
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func detectRoot() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	// If launched from server/, step up to repo root
	if _, err := os.Stat(filepath.Join(wd, "varrovox")); err == nil {
		return wd
	}
	parent := filepath.Dir(wd)
	if _, err := os.Stat(filepath.Join(parent, "varrovox")); err == nil {
		return parent
	}
	return wd
}

func detectPython(root string) string {
	venv := filepath.Join(root, ".venv", "bin", "python")
	if _, err := os.Stat(venv); err == nil {
		return venv
	}
	return "python3"
}

func splitCSVLower(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		v := strings.ToLower(strings.TrimSpace(part))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func normalizeTeamDomain(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimSuffix(s, "/")
	if s != "" && !strings.Contains(s, ".") {
		s += ".cloudflareaccess.com"
	}
	return s
}
