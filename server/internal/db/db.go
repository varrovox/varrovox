package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	sql *sql.DB

	lastSeenMu      sync.Mutex
	lastSeen        map[string]time.Time
	tokenLastUsedMu sync.Mutex
	tokenLastUsed   map[string]time.Time
}

type BookChapterMeta struct {
	File       string `json:"file"`
	Title      string `json:"title"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

type BookProgressSummary struct {
	ChapterFile  string `json:"chapter_file"`
	ChapterIndex int    `json:"chapter_index"`
	ChapterTitle string `json:"chapter_title"`
	SentenceID   string `json:"sentence_id,omitempty"`
	PositionMS   int64  `json:"position_ms"`
	Percent      int    `json:"percent"`
	FinishedAt   string `json:"finished_at,omitempty"`
	UpdatedAt    string `json:"updated_at"`
}

type BookRow struct {
	Slug             string               `json:"slug"`
	Title            string               `json:"title"`
	Subtitle         string               `json:"subtitle"`
	Author           string               `json:"author"`
	Series           string               `json:"series,omitempty"`
	SeriesSlug       string               `json:"series_slug,omitempty"`
	SeriesIndex      float64              `json:"series_index,omitempty"`
	Narrator         string               `json:"narrator"`
	AudioSource      string               `json:"audio_source"`
	Origin           string               `json:"origin,omitempty"`
	Year             int                  `json:"year"`
	Genre            string               `json:"genre"`
	ISBN             string               `json:"isbn"`
	Description      string               `json:"-"`
	LockedFields     []string             `json:"locked_fields,omitempty"`
	Voice            string               `json:"voice"`
	Lang             string               `json:"lang"`
	Speed            float64              `json:"speed"`
	CoverPath        string               `json:"cover_path"`
	EpubSHA256       string               `json:"epub_sha256"`
	EpubMD5          string               `json:"epub_md5,omitempty"`
	EpubPartialMD5   string               `json:"epub_partial_md5,omitempty"`
	HasEPUB          bool                 `json:"has_epub"`
	EpubExtracted    bool                 `json:"epub_extracted"`
	HasExternalAudio bool                 `json:"has_external_audio,omitempty"`
	IsLegacy         bool                 `json:"is_legacy"`
	HasScan          bool                 `json:"has_scan"`
	HasAlignment     bool                 `json:"has_alignment"`
	HasM4B           bool                 `json:"has_m4b"`
	HasReadaloud     bool                 `json:"has_readaloud"`
	Hidden           bool                 `json:"hidden,omitempty"`
	DedupState       string               `json:"dedup_state,omitempty"`
	Missing          bool                 `json:"missing,omitempty"`
	ChapterCount     int                  `json:"chapter_count"`
	RenderedChapters int                  `json:"rendered_chapters"`
	TotalDurationMS  int64                `json:"total_duration_ms"`
	ScanUnknowns     int                  `json:"scan_unknowns"`
	Tags             []string             `json:"tags"`
	ChaptersMeta     []BookChapterMeta    `json:"-"`
	AddedAt          string               `json:"added_at"`
	UpdatedAt        string               `json:"updated_at"`
	Progress         *BookProgressSummary `json:"progress,omitempty"`
}

type UserRow struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"display_name"`
	Role             string   `json:"role"` // "admin" | "reader"
	AllowedTags      []string `json:"allowed_tags"`
	CanDiscover      bool     `json:"can_discover"`
	DiscoverOverride *bool    `json:"discover_override,omitempty"`
	SyncToken        string   `json:"-"`
	CreatedAt        string   `json:"created_at"`
	LastSeenAt       string   `json:"last_seen_at"`
}

func computeCanDiscover(role string, allowedTags []string, override *bool) bool {
	if role == "admin" {
		return true
	}
	if override != nil {
		return *override
	}
	return len(allowedTags) == 0
}

func decodeDiscoverOverride(val int) *bool {
	switch val {
	case 0:
		b := false
		return &b
	case 1:
		b := true
		return &b
	default:
		return nil
	}
}

func encodeDiscoverOverride(role string, override *bool) int {
	if role == "admin" || override == nil {
		return -1
	}
	if *override {
		return 1
	}
	return 0
}

type JobRow struct {
	ID          string `json:"id"`
	BookSlug    string `json:"book_slug"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	ParamsJSON  string `json:"params_json"`
	ProgressPct int    `json:"progress_pct"`
	ProgressMsg string `json:"progress_msg"`
	ResultJSON  string `json:"result_json"`
	Error       string `json:"error"`
	Priority    bool   `json:"priority"`
	Attempts    int    `json:"attempts"`
	CreatedAt   string `json:"created_at"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at"`
}

type ProposalRow struct {
	ID          string `json:"id"`
	BookSlug    string `json:"book_slug"`
	Kind        string `json:"kind"` // lexicon | sentence_edit | sentence_skip
	Target      string `json:"target"`
	PayloadJSON string `json:"payload_json"`
	Rationale   string `json:"rationale"`
	Status      string `json:"status"` // pending | accepted | rejected
	CreatedAt   string `json:"created_at"`
}

type ProgressRow struct {
	UserID           string  `json:"user_id"`
	BookSlug         string  `json:"book_slug"`
	ChapterFile      string  `json:"chapter_file"`
	SentenceID       string  `json:"sentence_id"`
	PositionMS       int64   `json:"position_ms"`
	Percentage       float64 `json:"percentage,omitempty"`
	ExternalProgress string  `json:"external_progress,omitempty"`
	Device           string  `json:"device,omitempty"`
	FinishedAt       string  `json:"finished_at,omitempty"`
	UpdatedAt        string  `json:"updated_at"`
}

type AnnotationRow struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	BookSlug    string `json:"book_slug"`
	Kind        string `json:"kind"` // highlight | bookmark | pronunciation_flag
	ChapterFile string `json:"chapter_file"`
	SentenceID  string `json:"sentence_id"`
	QuoteText   string `json:"quote_text"`
	Note        string `json:"note"`
	Color       string `json:"color"`
	Resolved    bool   `json:"resolved"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS books (
	slug TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	subtitle TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	narrator TEXT NOT NULL DEFAULT '',
	audio_source TEXT NOT NULL DEFAULT 'tts',
	year INTEGER NOT NULL DEFAULT 0,
	genre TEXT NOT NULL DEFAULT '',
	isbn TEXT NOT NULL DEFAULT '',
	voice TEXT NOT NULL DEFAULT 'bm_lewis',
	lang TEXT NOT NULL DEFAULT 'b',
	speed REAL NOT NULL DEFAULT 1.0,
	cover_path TEXT NOT NULL DEFAULT '',
	epub_sha256 TEXT NOT NULL DEFAULT '',
	has_epub INTEGER NOT NULL DEFAULT 1,
	is_legacy INTEGER NOT NULL DEFAULT 0,
	has_scan INTEGER NOT NULL DEFAULT 0,
	has_alignment INTEGER NOT NULL DEFAULT 0,
	has_m4b INTEGER NOT NULL DEFAULT 0,
	has_readaloud INTEGER NOT NULL DEFAULT 0,
	chapter_count INTEGER NOT NULL DEFAULT 0,
	rendered_chapters INTEGER NOT NULL DEFAULT 0,
	total_duration_ms INTEGER NOT NULL DEFAULT 0,
	scan_unknowns INTEGER NOT NULL DEFAULT 0,
	tags_json TEXT NOT NULL DEFAULT '[]',
	chapters_json TEXT NOT NULL DEFAULT '[]',
	added_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	display_name TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'reader',
	allowed_tags_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	last_seen_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS jobs (
	id TEXT PRIMARY KEY,
	book_slug TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	status TEXT NOT NULL,
	params_json TEXT NOT NULL DEFAULT '{}',
	progress_pct INTEGER NOT NULL DEFAULT 0,
	progress_msg TEXT NOT NULL DEFAULT '',
	result_json TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	priority INTEGER NOT NULL DEFAULT 0,
	attempts INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	started_at TEXT NOT NULL DEFAULT '',
	finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_jobs_created ON jobs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_status_slug ON jobs(status, book_slug);

CREATE TABLE IF NOT EXISTS prep_proposals (
	id TEXT PRIMARY KEY,
	book_slug TEXT NOT NULL,
	kind TEXT NOT NULL,
	target TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	rationale TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_proposals_book ON prep_proposals(book_slug, status);

CREATE TABLE IF NOT EXISTS progress (
	user_id TEXT NOT NULL DEFAULT 'default',
	book_slug TEXT NOT NULL,
	chapter_file TEXT NOT NULL,
	sentence_id TEXT NOT NULL DEFAULT '',
	position_ms INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (user_id, book_slug)
);

CREATE TABLE IF NOT EXISTS watch_seen (
	sha256 TEXT PRIMARY KEY,
	filename TEXT NOT NULL,
	book_slug TEXT NOT NULL DEFAULT '',
	imported_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS annotations (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL DEFAULT 'default',
	book_slug TEXT NOT NULL,
	kind TEXT NOT NULL,
	chapter_file TEXT NOT NULL DEFAULT '',
	sentence_id TEXT NOT NULL,
	quote_text TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	color TEXT NOT NULL DEFAULT 'amber',
	resolved INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_annotations_book ON annotations(book_slug, created_at DESC);

CREATE TABLE IF NOT EXISTS user_kobo_books (
	user_id TEXT NOT NULL,
	book_slug TEXT NOT NULL,
	removed INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (user_id, book_slug)
);

CREATE TABLE IF NOT EXISTS book_requests (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	user_name TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	author TEXT NOT NULL DEFAULT '',
	year INTEGER NOT NULL DEFAULT 0,
	isbn TEXT NOT NULL DEFAULT '',
	ol_work_id TEXT NOT NULL DEFAULT '',
	gutenberg_id INTEGER NOT NULL DEFAULT 0,
	cover_url TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	book_slug TEXT NOT NULL DEFAULT '',
	norm_key TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_requests_status ON book_requests(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_book_requests_user ON book_requests(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_book_requests_norm ON book_requests(norm_key);

CREATE TABLE IF NOT EXISTS library_roots (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	path TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	from_env INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	writable INTEGER NOT NULL DEFAULT 0,
	publish_target INTEGER NOT NULL DEFAULT 0,
	exclude_globs_json TEXT NOT NULL DEFAULT '[]',
	status TEXT NOT NULL DEFAULT 'idle',
	last_error TEXT NOT NULL DEFAULT '',
	last_scan_at TEXT NOT NULL DEFAULT '',
	last_scan_summary_json TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS book_sources (
	id TEXT PRIMARY KEY,
	book_slug TEXT NOT NULL,
	root_id TEXT NOT NULL,
	media_kind TEXT NOT NULL,
	source_path TEXT NOT NULL UNIQUE,
	fast_fingerprint TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	mtime_ns INTEGER NOT NULL DEFAULT 0,
	manual_link INTEGER NOT NULL DEFAULT 0,
	missing INTEGER NOT NULL DEFAULT 0,
	scanned_at TEXT NOT NULL DEFAULT '',
	UNIQUE(book_slug, media_kind)
);
CREATE INDEX IF NOT EXISTS idx_book_sources_slug ON book_sources(book_slug);
CREATE INDEX IF NOT EXISTS idx_book_sources_root ON book_sources(root_id);
CREATE INDEX IF NOT EXISTS idx_book_sources_fp ON book_sources(fast_fingerprint);

CREATE TABLE IF NOT EXISTS book_audio_tracks (
	book_slug TEXT NOT NULL,
	track_id TEXT NOT NULL,
	track_index INTEGER NOT NULL,
	source_path TEXT NOT NULL,
	ext TEXT NOT NULL,
	codec TEXT NOT NULL DEFAULT '',
	sample_rate INTEGER NOT NULL DEFAULT 0,
	channels INTEGER NOT NULL DEFAULT 1,
	bit_rate INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	timeline_start_ms INTEGER NOT NULL DEFAULT 0,
	timeline_end_ms INTEGER NOT NULL DEFAULT 0,
	chapters_json TEXT NOT NULL DEFAULT '[]',
	fast_fingerprint TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	mtime_ns INTEGER NOT NULL DEFAULT 0,
	needs_transcode INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (book_slug, track_id)
);
CREATE INDEX IF NOT EXISTS idx_audio_tracks_path ON book_audio_tracks(source_path);

CREATE TABLE IF NOT EXISTS match_suggestions (
	id TEXT PRIMARY KEY,
	epub_slug TEXT NOT NULL,
	audio_slug TEXT NOT NULL,
	score REAL NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(epub_slug, audio_slug)
);

CREATE TABLE IF NOT EXISTS published_exports (
	book_slug TEXT NOT NULL,
	format TEXT NOT NULL,
	dest_path TEXT NOT NULL,
	fast_fingerprint TEXT NOT NULL DEFAULT '',
	stale INTEGER NOT NULL DEFAULT 0,
	published_at TEXT NOT NULL,
	PRIMARY KEY (book_slug, format)
);
CREATE INDEX IF NOT EXISTS idx_published_exports_path ON published_exports(dest_path);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS series (
	id TEXT PRIMARY KEY,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	sort_name TEXT NOT NULL DEFAULT '',
	norm_key TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	cover_path TEXT NOT NULL DEFAULT '',
	auto_created INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_series_sort ON series(sort_name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS book_series (
	book_slug TEXT NOT NULL,
	series_id TEXT NOT NULL,
	sequence REAL NOT NULL DEFAULT 0,
	sequence_label TEXT NOT NULL DEFAULT '',
	is_primary INTEGER NOT NULL DEFAULT 1,
	source TEXT NOT NULL DEFAULT 'scan',
	PRIMARY KEY (book_slug, series_id)
);
CREATE INDEX IF NOT EXISTS idx_book_series_series ON book_series(series_id, sequence);

CREATE TABLE IF NOT EXISTS collections (
	id TEXT PRIMARY KEY,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	sort_name TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	cover_path TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'manual',
	collapse_on_shelf INTEGER NOT NULL DEFAULT 0,
	owner_user_id TEXT NOT NULL DEFAULT '',
	auto_created INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collections_owner ON collections(owner_user_id, sort_name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS collection_items (
	collection_id TEXT NOT NULL,
	item_type TEXT NOT NULL,
	item_id TEXT NOT NULL,
	position INTEGER NOT NULL DEFAULT 0,
	added_at TEXT NOT NULL,
	PRIMARY KEY (collection_id, item_type, item_id)
);
CREATE INDEX IF NOT EXISTS idx_collection_items_target ON collection_items(item_type, item_id);

CREATE TABLE IF NOT EXISTS authors (
	id TEXT PRIMARY KEY,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	sort_name TEXT NOT NULL DEFAULT '',
	norm_key TEXT NOT NULL UNIQUE,
	bio TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_authors_sort ON authors(sort_name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS book_authors (
	book_slug TEXT NOT NULL,
	author_id TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'author',
	position INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (book_slug, author_id, role)
);
CREATE INDEX IF NOT EXISTS idx_book_authors_author ON book_authors(author_id);

CREATE TABLE IF NOT EXISTS api_tokens (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	name TEXT NOT NULL,
	token_prefix TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	scope TEXT NOT NULL DEFAULT 'read',
	created_at TEXT NOT NULL,
	last_used_at TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL DEFAULT '',
	revoked_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);
`

func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	conn.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := conn.Exec(pragma); err != nil {
			conn.Close()
			return nil, fmt.Errorf("pragma %s: %w", pragma, err)
		}
	}
	if _, err := conn.Exec(schemaSQL); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	// Idempotent column migrations for existing databases
	for _, mig := range []struct {
		table string
		col   string
		sql   string
	}{
		{"jobs", "priority", "ALTER TABLE jobs ADD COLUMN priority INTEGER NOT NULL DEFAULT 0;"},
		{"jobs", "attempts", "ALTER TABLE jobs ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;"},
		{"books", "tags_json", "ALTER TABLE books ADD COLUMN tags_json TEXT NOT NULL DEFAULT '[]';"},
		{"books", "chapters_json", "ALTER TABLE books ADD COLUMN chapters_json TEXT NOT NULL DEFAULT '[]';"},
		{"books", "added_at", "ALTER TABLE books ADD COLUMN added_at TEXT NOT NULL DEFAULT '';"},
		{"books", "epub_md5", "ALTER TABLE books ADD COLUMN epub_md5 TEXT NOT NULL DEFAULT '';"},
		{"books", "epub_partial_md5", "ALTER TABLE books ADD COLUMN epub_partial_md5 TEXT NOT NULL DEFAULT '';"},
		{"books", "narrator", "ALTER TABLE books ADD COLUMN narrator TEXT NOT NULL DEFAULT '';"},
		{"books", "audio_source", "ALTER TABLE books ADD COLUMN audio_source TEXT NOT NULL DEFAULT 'tts';"},
		{"books", "has_epub", "ALTER TABLE books ADD COLUMN has_epub INTEGER NOT NULL DEFAULT 1;"},
		{"books", "series", "ALTER TABLE books ADD COLUMN series TEXT NOT NULL DEFAULT '';"},
		{"books", "series_index", "ALTER TABLE books ADD COLUMN series_index REAL NOT NULL DEFAULT 0;"},
		{"books", "origin", "ALTER TABLE books ADD COLUMN origin TEXT NOT NULL DEFAULT 'managed';"},
		{"books", "epub_extracted", "ALTER TABLE books ADD COLUMN epub_extracted INTEGER NOT NULL DEFAULT 1;"},
		{"books", "hidden", "ALTER TABLE books ADD COLUMN hidden INTEGER NOT NULL DEFAULT 0;"},
		{"books", "dedup_state", "ALTER TABLE books ADD COLUMN dedup_state TEXT NOT NULL DEFAULT '';"},
		{"books", "missing", "ALTER TABLE books ADD COLUMN missing INTEGER NOT NULL DEFAULT 0;"},
		{"books", "description", "ALTER TABLE books ADD COLUMN description TEXT NOT NULL DEFAULT '';"},
		{"books", "locked_fields_json", "ALTER TABLE books ADD COLUMN locked_fields_json TEXT NOT NULL DEFAULT '[]';"},
		{"users", "sync_token", "ALTER TABLE users ADD COLUMN sync_token TEXT NOT NULL DEFAULT '';"},
		{"users", "can_discover", "ALTER TABLE users ADD COLUMN can_discover INTEGER NOT NULL DEFAULT -1;"},
		{"progress", "percentage", "ALTER TABLE progress ADD COLUMN percentage REAL NOT NULL DEFAULT 0;"},
		{"progress", "external_progress", "ALTER TABLE progress ADD COLUMN external_progress TEXT NOT NULL DEFAULT '';"},
		{"progress", "device", "ALTER TABLE progress ADD COLUMN device TEXT NOT NULL DEFAULT '';"},
		{"progress", "finished_at", "ALTER TABLE progress ADD COLUMN finished_at TEXT NOT NULL DEFAULT '';"},
		{"annotations", "user_id", "ALTER TABLE annotations ADD COLUMN user_id TEXT NOT NULL DEFAULT 'default';"},
	} {
		if !tableHasColumn(conn, mig.table, mig.col) {
			if _, err := conn.Exec(mig.sql); err != nil {
				conn.Close()
				return nil, fmt.Errorf("migrate %s.%s: %w", mig.table, mig.col, err)
			}
		}
	}
	_, _ = conn.Exec("CREATE INDEX IF NOT EXISTS idx_annotations_book_user ON annotations(book_slug, user_id, created_at DESC);")
	_, _ = conn.Exec("CREATE INDEX IF NOT EXISTS idx_users_sync_token ON users(sync_token);")
	_, _ = conn.Exec("CREATE INDEX IF NOT EXISTS idx_books_partial_md5 ON books(epub_partial_md5);")
	_, _ = conn.Exec("CREATE INDEX IF NOT EXISTS idx_books_md5 ON books(epub_md5);")

	// Losslessly migrate legacy single-user `progress` table (PK: book_slug) -> (PK: user_id, book_slug)
	if !tableHasColumn(conn, "progress", "user_id") {
		tx, err := conn.Begin()
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("begin progress migration: %w", err)
		}
		for _, stmt := range []string{
			`CREATE TABLE progress_v2 (
				user_id TEXT NOT NULL DEFAULT 'default',
				book_slug TEXT NOT NULL,
				chapter_file TEXT NOT NULL,
				sentence_id TEXT NOT NULL DEFAULT '',
				position_ms INTEGER NOT NULL DEFAULT 0,
				percentage REAL NOT NULL DEFAULT 0,
				external_progress TEXT NOT NULL DEFAULT '',
				device TEXT NOT NULL DEFAULT '',
				finished_at TEXT NOT NULL DEFAULT '',
				updated_at TEXT NOT NULL,
				PRIMARY KEY (user_id, book_slug)
			);`,
			`INSERT INTO progress_v2 (user_id, book_slug, chapter_file, sentence_id, position_ms, updated_at)
			 SELECT 'default', book_slug, chapter_file, sentence_id, position_ms, updated_at FROM progress;`,
			`DROP TABLE progress;`,
			`ALTER TABLE progress_v2 RENAME TO progress;`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				_ = tx.Rollback()
				conn.Close()
				return nil, fmt.Errorf("migrate progress table: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			conn.Close()
			return nil, fmt.Errorf("commit progress migration: %w", err)
		}
	}
	d := &DB{sql: conn, lastSeen: map[string]time.Time{}}
	if err := d.BackfillOrganization(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("backfill organization: %w", err)
	}
	return d, nil
}

func (d *DB) Ping() error {
	return d.sql.Ping()
}

// DeleteBookData removes all SQLite state associated with a deleted book slug.
func (d *DB) DeleteBookData(slug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM books WHERE slug = ?`,
		`DELETE FROM progress WHERE book_slug = ?`,
		`DELETE FROM annotations WHERE book_slug = ?`,
		`DELETE FROM prep_proposals WHERE book_slug = ?`,
		`DELETE FROM jobs WHERE book_slug = ?`,
		`DELETE FROM watch_seen WHERE book_slug = ?`,
		`DELETE FROM user_kobo_books WHERE book_slug = ?`,
		`DELETE FROM book_sources WHERE book_slug = ?`,
		`DELETE FROM book_audio_tracks WHERE book_slug = ?`,
		`DELETE FROM published_exports WHERE book_slug = ?`,
		`DELETE FROM book_series WHERE book_slug = ?`,
		`DELETE FROM book_authors WHERE book_slug = ?`,
		`DELETE FROM collection_items WHERE item_type = 'book' AND item_id = ?`,
		`DELETE FROM match_suggestions WHERE epub_slug = ? OR audio_slug = ?`,
	} {
		var err error
		if strings.Contains(q, "epub_slug") {
			_, err = tx.Exec(q, slug, slug)
		} else {
			_, err = tx.Exec(q, slug)
		}
		if err != nil {
			return err
		}
	}
	pruneEmptyAutoSeriesTx(tx)
	pruneEmptyAuthorsTx(tx)
	return tx.Commit()
}

func tableHasColumn(conn *sql.DB, table, col string) bool {
	rows, err := conn.Query("PRAGMA table_info(" + table + ");")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == col {
			return true
		}
	}
	return false
}

func normalizeTags(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		v := strings.ToLower(strings.TrimSpace(t))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func encodeTags(tags []string) string {
	b, err := json.Marshal(normalizeTags(tags))
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeTags(raw string) []string {
	var out []string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func normUserID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return "default"
	}
	return id
}

func (d *DB) Close() error {
	return d.sql.Close()
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func encodeChaptersMeta(chapters []BookChapterMeta) string {
	if len(chapters) == 0 {
		return "[]"
	}
	b, err := json.Marshal(chapters)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeChaptersMeta(raw string) []BookChapterMeta {
	var out []BookChapterMeta
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func buildProgressSummary(b BookRow, chapterFile, sentenceID string, positionMS int64, updatedAt, finishedAt string) *BookProgressSummary {
	if updatedAt == "" && finishedAt == "" {
		return nil
	}
	ps := &BookProgressSummary{
		ChapterFile: chapterFile,
		SentenceID:  sentenceID,
		PositionMS:  positionMS,
		FinishedAt:  finishedAt,
		UpdatedAt:   updatedAt,
	}
	if ps.UpdatedAt == "" {
		ps.UpdatedAt = finishedAt
	}
	chapters := b.ChaptersMeta
	idx := -1
	for i, ch := range chapters {
		if ch.File == chapterFile {
			idx = i
			ps.ChapterIndex = i + 1
			ps.ChapterTitle = ch.Title
			break
		}
	}
	totalChapters := len(chapters)
	if totalChapters == 0 {
		totalChapters = b.ChapterCount
	}
	if finishedAt != "" {
		ps.Percent = 100
		return ps
	}
	if idx >= 0 && totalChapters > 0 {
		allTimed := len(chapters) > 0
		var totalDur, beforeDur int64
		for i, ch := range chapters {
			if ch.DurationMS <= 0 {
				allTimed = false
				break
			}
			totalDur += ch.DurationMS
			if i < idx {
				beforeDur += ch.DurationMS
			}
		}
		var pct int
		if allTimed && totalDur > 0 {
			chPos := positionMS
			if chPos < 0 {
				chPos = 0
			}
			if chPos > chapters[idx].DurationMS {
				chPos = chapters[idx].DurationMS
			}
			pct = int(math.Round(float64(beforeDur+chPos) * 100.0 / float64(totalDur)))
		} else {
			chFrac := 0.0
			if idx < len(chapters) && chapters[idx].DurationMS > 0 && positionMS > 0 {
				chFrac = float64(positionMS) / float64(chapters[idx].DurationMS)
				if chFrac > 1.0 {
					chFrac = 1.0
				}
			}
			pct = int(math.Round((float64(idx) + chFrac) * 100.0 / float64(totalChapters)))
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		if pct == 0 && (idx > 0 || positionMS > 0 || sentenceID != "") {
			pct = 1
		}
		ps.Percent = pct
	}
	return ps
}

func (d *DB) UpsertBook(b BookRow) error {
	if b.UpdatedAt == "" {
		b.UpdatedAt = nowUTC()
	}
	if b.AddedAt == "" {
		b.AddedAt = b.UpdatedAt
	}
	if b.AudioSource == "" {
		b.AudioSource = "tts"
		b.HasEPUB = !b.IsLegacy
	}
	if b.Origin == "" {
		b.Origin = "managed"
		if b.HasEPUB && !b.EpubExtracted {
			b.EpubExtracted = true
		}
	}
	tagsJSON := encodeTags(b.Tags)
	chaptersJSON := encodeChaptersMeta(b.ChaptersMeta)
	desc := TruncateRunes(strings.TrimSpace(b.Description), 4000)
	hasLocked := b.LockedFields != nil
	locksJSON := encodeLockedFields(b.LockedFields)

	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var existingLocksRaw string
	var existingSeries string
	var existingSeriesIdx float64
	hadExisting := tx.QueryRow(`SELECT COALESCE(locked_fields_json, '[]'), series, series_index FROM books WHERE slug = ?`, b.Slug).
		Scan(&existingLocksRaw, &existingSeries, &existingSeriesIdx) == nil
	existingLocks := decodeLockedFields(existingLocksRaw)

	_, err = tx.Exec(`
		INSERT INTO books (
			slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn, description, locked_fields_json, voice, lang, speed,
			cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
			hidden, missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET
			title=excluded.title, subtitle=excluded.subtitle, author=excluded.author,
			series=CASE WHEN excluded.series != '' THEN excluded.series ELSE books.series END,
			series_index=CASE WHEN excluded.series != '' THEN excluded.series_index ELSE books.series_index END,
			narrator=excluded.narrator, audio_source=excluded.audio_source,
			origin=CASE WHEN books.origin = 'external' THEN 'external' ELSE excluded.origin END,
			year=excluded.year, genre=excluded.genre, isbn=excluded.isbn,
			description=CASE WHEN excluded.description != '' THEN excluded.description ELSE books.description END,
			locked_fields_json=CASE WHEN ? = 1 THEN excluded.locked_fields_json ELSE books.locked_fields_json END,
			voice=excluded.voice, lang=excluded.lang, speed=excluded.speed,
			cover_path=excluded.cover_path,
			epub_sha256=CASE WHEN excluded.epub_sha256 != '' THEN excluded.epub_sha256 ELSE books.epub_sha256 END,
			epub_md5=CASE WHEN excluded.epub_md5 != '' THEN excluded.epub_md5 ELSE books.epub_md5 END,
			epub_partial_md5=CASE WHEN excluded.epub_partial_md5 != '' THEN excluded.epub_partial_md5 ELSE books.epub_partial_md5 END,
			has_epub=excluded.has_epub, epub_extracted=excluded.epub_extracted,
			is_legacy=excluded.is_legacy, has_scan=excluded.has_scan,
			has_alignment=excluded.has_alignment, has_m4b=excluded.has_m4b,
			has_readaloud=excluded.has_readaloud,
			missing=excluded.missing,
			chapter_count=excluded.chapter_count,
			rendered_chapters=excluded.rendered_chapters, total_duration_ms=excluded.total_duration_ms,
			scan_unknowns=excluded.scan_unknowns, tags_json=excluded.tags_json,
			chapters_json=excluded.chapters_json,
			added_at=CASE WHEN books.added_at = '' THEN excluded.added_at ELSE books.added_at END,
			updated_at=excluded.updated_at
	`,
		b.Slug, b.Title, b.Subtitle, b.Author, b.Series, b.SeriesIndex, b.Narrator, b.AudioSource, b.Origin, b.Year, b.Genre, b.ISBN, desc, locksJSON, b.Voice, b.Lang, b.Speed,
		b.CoverPath, b.EpubSHA256, b.EpubMD5, b.EpubPartialMD5, boolToInt(b.HasEPUB), boolToInt(b.EpubExtracted), boolToInt(b.IsLegacy), boolToInt(b.HasScan), boolToInt(b.HasAlignment),
		boolToInt(b.HasM4B), boolToInt(b.HasReadaloud), boolToInt(b.Hidden), boolToInt(b.Missing), b.ChapterCount, b.RenderedChapters,
		b.TotalDurationMS, b.ScanUnknowns, tagsJSON, chaptersJSON, b.AddedAt, b.UpdatedAt,
		boolToInt(hasLocked),
	)
	if err != nil {
		return err
	}

	effSeries := strings.TrimSpace(b.Series)
	effSeriesIdx := b.SeriesIndex
	if effSeries == "" && hadExisting {
		effSeries = existingSeries
		effSeriesIdx = existingSeriesIdx
	}
	if effSeries != "" {
		if !hadExisting || !HasLockedField(existingLocks, "series") {
			if err := syncBookPrimarySeriesTx(tx, b.Slug, effSeries, effSeriesIdx, "", "scan", false); err != nil {
				return err
			}
		}
	}
	if err := syncBookAuthorsTx(tx, b.Slug, b.Author); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) PruneMissingBooks(keepSlugs map[string]bool) error {
	rows, err := d.sql.Query("SELECT slug FROM books WHERE COALESCE(origin, 'managed') = 'managed'")
	if err != nil {
		return err
	}
	defer rows.Close()
	var remove []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		if !keepSlugs[s] {
			remove = append(remove, s)
		}
	}
	for _, s := range remove {
		if _, err := d.sql.Exec("DELETE FROM books WHERE slug = ?", s); err != nil {
			return err
		}
		_, _ = d.sql.Exec("DELETE FROM book_series WHERE book_slug = ?", s)
		_, _ = d.sql.Exec("DELETE FROM book_authors WHERE book_slug = ?", s)
		_, _ = d.sql.Exec("DELETE FROM collection_items WHERE item_type = 'book' AND item_id = ?", s)
	}
	if len(remove) > 0 {
		if tx, err := d.sql.Begin(); err == nil {
			pruneEmptyAutoSeriesTx(tx)
			pruneEmptyAuthorsTx(tx)
			_ = tx.Commit()
		}
	}
	return nil
}

func (d *DB) ListBooks() ([]BookRow, error) {
	rows, err := d.sql.Query(`
		SELECT slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn,
			COALESCE(description, ''), COALESCE(locked_fields_json, '[]'), voice, lang, speed,
			cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
			hidden, COALESCE(dedup_state, ''), missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at
		FROM books
		WHERE COALESCE(hidden, 0) = 0 AND COALESCE(missing, 0) = 0
		ORDER BY title COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRow{}
	for rows.Next() {
		var b BookRow
		var hep, eext, leg, hs, ha, hm, hr, hid, miss int
		var tagsRaw, chaptersRaw, locksRaw string
		if err := rows.Scan(
			&b.Slug, &b.Title, &b.Subtitle, &b.Author, &b.Series, &b.SeriesIndex, &b.Narrator, &b.AudioSource, &b.Origin, &b.Year, &b.Genre, &b.ISBN,
			&b.Description, &locksRaw, &b.Voice, &b.Lang, &b.Speed, &b.CoverPath, &b.EpubSHA256, &b.EpubMD5, &b.EpubPartialMD5,
			&hep, &eext, &leg, &hs, &ha, &hm, &hr, &hid, &b.DedupState, &miss,
			&b.ChapterCount, &b.RenderedChapters, &b.TotalDurationMS, &b.ScanUnknowns,
			&tagsRaw, &chaptersRaw, &b.AddedAt, &b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if b.AudioSource == "" {
			b.AudioSource = "tts"
		}
		if b.Origin == "" {
			b.Origin = "managed"
		}
		b.HasEPUB = hep != 0
		b.EpubExtracted = eext != 0
		b.IsLegacy = leg != 0
		b.HasScan = hs != 0
		b.HasAlignment = ha != 0
		b.HasM4B = hm != 0
		b.HasReadaloud = hr != 0
		b.Hidden = hid != 0
		b.Missing = miss != 0
		b.Tags = decodeTags(tagsRaw)
		b.LockedFields = decodeLockedFields(locksRaw)
		b.ChaptersMeta = decodeChaptersMeta(chaptersRaw)
		if b.AddedAt == "" {
			b.AddedAt = b.UpdatedAt
		}
		out = append(out, b)
	}
	if trackCounts, err := d.ListBookAudioTrackCounts(); err == nil && len(trackCounts) > 0 {
		for i := range out {
			out[i].HasExternalAudio = trackCounts[out[i].Slug] > 0
		}
	}
	if seriesSlugs, err := d.ListPrimarySeriesSlugs(); err == nil && len(seriesSlugs) > 0 {
		for i := range out {
			out[i].SeriesSlug = seriesSlugs[out[i].Slug]
		}
	}
	return out, nil
}

// ListBooksForUser returns all non-hidden books enriched with the given user's reading/listening progress,
// ordered by most recently read/listened first, then most recently added, then title.
func (d *DB) ListBooksForUser(userID string) ([]BookRow, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT b.slug, b.title, b.subtitle, b.author, b.series, b.series_index, b.narrator, b.audio_source, b.origin, b.year, b.genre, b.isbn,
			COALESCE(b.description, ''), COALESCE(b.locked_fields_json, '[]'), b.voice, b.lang, b.speed,
			b.cover_path, b.epub_sha256, b.has_epub, b.epub_extracted, b.is_legacy, b.has_scan, b.has_alignment, b.has_m4b, b.has_readaloud,
			b.hidden, COALESCE(b.dedup_state, ''), b.missing, b.chapter_count, b.rendered_chapters, b.total_duration_ms, b.scan_unknowns,
			b.tags_json, b.chapters_json, b.added_at, b.updated_at,
			COALESCE(p.chapter_file, ''), COALESCE(p.sentence_id, ''), COALESCE(p.position_ms, 0), COALESCE(p.updated_at, ''), COALESCE(p.finished_at, '')
		FROM books b
		LEFT JOIN progress p ON p.book_slug = b.slug AND p.user_id = ?
		WHERE COALESCE(b.hidden, 0) = 0 AND COALESCE(b.missing, 0) = 0
		ORDER BY
			CASE WHEN p.updated_at IS NOT NULL AND p.updated_at != '' AND COALESCE(p.finished_at, '') = '' THEN 0 ELSE 1 END ASC,
			COALESCE(p.updated_at, '') DESC,
			CASE WHEN b.added_at != '' THEN b.added_at ELSE b.updated_at END DESC,
			b.title COLLATE NOCASE ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRow{}
	for rows.Next() {
		var b BookRow
		var hep, eext, leg, hs, ha, hm, hr, hid, miss int
		var tagsRaw, chaptersRaw, locksRaw string
		var pChapter, pSentence, pUpdated, pFinished string
		var pPos int64
		if err := rows.Scan(
			&b.Slug, &b.Title, &b.Subtitle, &b.Author, &b.Series, &b.SeriesIndex, &b.Narrator, &b.AudioSource, &b.Origin, &b.Year, &b.Genre, &b.ISBN,
			&b.Description, &locksRaw, &b.Voice, &b.Lang, &b.Speed, &b.CoverPath, &b.EpubSHA256,
			&hep, &eext, &leg, &hs, &ha, &hm, &hr, &hid, &b.DedupState, &miss,
			&b.ChapterCount, &b.RenderedChapters, &b.TotalDurationMS, &b.ScanUnknowns,
			&tagsRaw, &chaptersRaw, &b.AddedAt, &b.UpdatedAt,
			&pChapter, &pSentence, &pPos, &pUpdated, &pFinished,
		); err != nil {
			return nil, err
		}
		if b.AudioSource == "" {
			b.AudioSource = "tts"
		}
		if b.Origin == "" {
			b.Origin = "managed"
		}
		b.HasEPUB = hep != 0
		b.EpubExtracted = eext != 0
		b.IsLegacy = leg != 0
		b.HasScan = hs != 0
		b.HasAlignment = ha != 0
		b.HasM4B = hm != 0
		b.HasReadaloud = hr != 0
		b.Hidden = hid != 0
		b.Missing = miss != 0
		b.Tags = decodeTags(tagsRaw)
		b.LockedFields = decodeLockedFields(locksRaw)
		b.ChaptersMeta = decodeChaptersMeta(chaptersRaw)
		if b.AddedAt == "" {
			b.AddedAt = b.UpdatedAt
		}
		b.Progress = buildProgressSummary(b, pChapter, pSentence, pPos, pUpdated, pFinished)
		out = append(out, b)
	}
	if trackCounts, err := d.ListBookAudioTrackCounts(); err == nil && len(trackCounts) > 0 {
		for i := range out {
			out[i].HasExternalAudio = trackCounts[out[i].Slug] > 0
		}
	}
	if seriesSlugs, err := d.ListPrimarySeriesSlugs(); err == nil && len(seriesSlugs) > 0 {
		for i := range out {
			out[i].SeriesSlug = seriesSlugs[out[i].Slug]
		}
	}
	return out, nil
}

func (d *DB) GetBook(slug string) (*BookRow, error) {
	row := d.sql.QueryRow(`
		SELECT slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn,
			COALESCE(description, ''), COALESCE(locked_fields_json, '[]'), voice, lang, speed,
			cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
			hidden, COALESCE(dedup_state, ''), missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at
		FROM books WHERE slug = ?
	`, slug)
	var b BookRow
	var hep, eext, leg, hs, ha, hm, hr, hid, miss int
	var tagsRaw, chaptersRaw, locksRaw string
	err := row.Scan(
		&b.Slug, &b.Title, &b.Subtitle, &b.Author, &b.Series, &b.SeriesIndex, &b.Narrator, &b.AudioSource, &b.Origin, &b.Year, &b.Genre, &b.ISBN,
		&b.Description, &locksRaw, &b.Voice, &b.Lang, &b.Speed, &b.CoverPath, &b.EpubSHA256, &b.EpubMD5, &b.EpubPartialMD5,
		&hep, &eext, &leg, &hs, &ha, &hm, &hr, &hid, &b.DedupState, &miss,
		&b.ChapterCount, &b.RenderedChapters, &b.TotalDurationMS, &b.ScanUnknowns,
		&tagsRaw, &chaptersRaw, &b.AddedAt, &b.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b.AudioSource == "" {
		b.AudioSource = "tts"
	}
	if b.Origin == "" {
		b.Origin = "managed"
	}
	b.HasEPUB = hep != 0
	b.EpubExtracted = eext != 0
	b.IsLegacy = leg != 0
	b.HasScan = hs != 0
	b.HasAlignment = ha != 0
	b.HasM4B = hm != 0
	b.HasReadaloud = hr != 0
	b.Hidden = hid != 0
	b.Missing = miss != 0
	b.Tags = decodeTags(tagsRaw)
	b.LockedFields = decodeLockedFields(locksRaw)
	b.ChaptersMeta = decodeChaptersMeta(chaptersRaw)
	var trackCount int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM book_audio_tracks WHERE book_slug = ?`, slug).Scan(&trackCount); err == nil {
		b.HasExternalAudio = trackCount > 0
	}
	_ = d.sql.QueryRow(`
		SELECT s.slug FROM book_series bs JOIN series s ON s.id = bs.series_id
		WHERE bs.book_slug = ? AND bs.is_primary = 1 LIMIT 1
	`, slug).Scan(&b.SeriesSlug)
	return &b, nil
}

func (d *DB) ListAllBookTags() ([]string, error) {
	rows, err := d.sql.Query(`SELECT tags_json FROM books`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := []string{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		for _, t := range decodeTags(raw) {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// Users

func (d *DB) HasAnyAdmin() (bool, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM users WHERE role = 'admin' AND id != 'default'`).Scan(&n)
	return n > 0, err
}

func (d *DB) GetUser(id string) (*UserRow, error) {
	id = normUserID(id)
	var u UserRow
	var tagsRaw string
	var canDisc int
	err := d.sql.QueryRow(`
		SELECT id, display_name, role, allowed_tags_json, can_discover, sync_token, created_at, last_seen_at
		FROM users WHERE id = ?
	`, id).Scan(&u.ID, &u.DisplayName, &u.Role, &tagsRaw, &canDisc, &u.SyncToken, &u.CreatedAt, &u.LastSeenAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.AllowedTags = decodeTags(tagsRaw)
	u.DiscoverOverride = decodeDiscoverOverride(canDisc)
	u.CanDiscover = computeCanDiscover(u.Role, u.AllowedTags, u.DiscoverOverride)
	return &u, nil
}

func (d *DB) EnsureUser(id, defaultName, defaultRole string, defaultTags []string, forceAdmin bool) (*UserRow, error) {
	id = normUserID(id)
	now := nowUTC()
	existing, err := d.GetUser(id)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if forceAdmin && existing.Role != "admin" {
			existing.Role = "admin"
			existing.CanDiscover = true
			existing.DiscoverOverride = nil
			_, _ = d.sql.Exec(`UPDATE users SET role='admin', can_discover=-1, last_seen_at=? WHERE id=?`, now, id)
			existing.LastSeenAt = now
			d.markSeen(id)
		} else if d.shouldTouchSeen(id) {
			_, _ = d.sql.Exec(`UPDATE users SET last_seen_at=? WHERE id=?`, now, id)
			existing.LastSeenAt = now
		}
		return existing, nil
	}
	role := defaultRole
	if role != "admin" {
		role = "reader"
	}
	if forceAdmin {
		role = "admin"
	}
	tags := normalizeTags(defaultTags)
	if role == "admin" {
		tags = []string{}
	}
	u := UserRow{
		ID:          id,
		DisplayName: defaultName,
		Role:        role,
		AllowedTags: tags,
		CanDiscover: computeCanDiscover(role, tags, nil),
		CreatedAt:   now,
		LastSeenAt:  now,
	}
	// INSERT OR IGNORE avoids clobbering concurrent admin UpsertUser calls on first sign-in.
	if _, err := d.sql.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, -1, ?, ?)
		ON CONFLICT(id) DO NOTHING
	`, u.ID, strings.TrimSpace(u.DisplayName), u.Role, encodeTags(u.AllowedTags), u.CreatedAt, u.LastSeenAt); err != nil {
		return nil, err
	}
	d.markSeen(id)
	saved, err := d.GetUser(id)
	if err != nil {
		return nil, err
	}
	if saved != nil {
		if forceAdmin && saved.Role != "admin" {
			saved.Role = "admin"
			saved.CanDiscover = true
			saved.DiscoverOverride = nil
			_, _ = d.sql.Exec(`UPDATE users SET role='admin', can_discover=-1, last_seen_at=? WHERE id=?`, now, id)
		}
		return saved, nil
	}
	return &u, nil
}

func (d *DB) shouldTouchSeen(id string) bool {
	d.lastSeenMu.Lock()
	defer d.lastSeenMu.Unlock()
	if d.lastSeen == nil {
		d.lastSeen = map[string]time.Time{}
	}
	now := time.Now()
	if prev, ok := d.lastSeen[id]; ok && now.Sub(prev) < 5*time.Minute {
		return false
	}
	d.lastSeen[id] = now
	return true
}

func (d *DB) markSeen(id string) {
	d.lastSeenMu.Lock()
	defer d.lastSeenMu.Unlock()
	if d.lastSeen == nil {
		d.lastSeen = map[string]time.Time{}
	}
	d.lastSeen[id] = time.Now()
}

func (d *DB) ListUsers() ([]UserRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, display_name, role, allowed_tags_json, can_discover, created_at, last_seen_at
		FROM users ORDER BY role ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserRow{}
	for rows.Next() {
		var u UserRow
		var tagsRaw string
		var canDisc int
		if err := rows.Scan(&u.ID, &u.DisplayName, &u.Role, &tagsRaw, &canDisc, &u.CreatedAt, &u.LastSeenAt); err != nil {
			return nil, err
		}
		u.AllowedTags = decodeTags(tagsRaw)
		u.DiscoverOverride = decodeDiscoverOverride(canDisc)
		u.CanDiscover = computeCanDiscover(u.Role, u.AllowedTags, u.DiscoverOverride)
		out = append(out, u)
	}
	return out, nil
}

func (d *DB) UpsertUser(u UserRow) error {
	u.ID = normUserID(u.ID)
	if u.Role != "admin" {
		u.Role = "reader"
	}
	now := nowUTC()
	if u.CreatedAt == "" {
		u.CreatedAt = now
	}
	if u.LastSeenAt == "" {
		u.LastSeenAt = now
	}
	canDisc := encodeDiscoverOverride(u.Role, u.DiscoverOverride)
	_, err := d.sql.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			display_name=excluded.display_name,
			role=excluded.role,
			allowed_tags_json=excluded.allowed_tags_json,
			can_discover=excluded.can_discover
	`, u.ID, strings.TrimSpace(u.DisplayName), u.Role, encodeTags(u.AllowedTags), canDisc, u.CreatedAt, u.LastSeenAt)
	return err
}

func (d *DB) DeleteUser(id string) error {
	id = normUserID(id)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var tokenIDs []string
	if rows, qerr := tx.Query(`SELECT id FROM api_tokens WHERE user_id = ?`, id); qerr == nil {
		for rows.Next() {
			var tid string
			if err := rows.Scan(&tid); err == nil {
				tokenIDs = append(tokenIDs, tid)
			}
		}
		rows.Close()
	}
	for _, q := range []string{
		`DELETE FROM users WHERE id = ?`,
		`DELETE FROM progress WHERE user_id = ?`,
		`DELETE FROM annotations WHERE user_id = ?`,
		`DELETE FROM book_requests WHERE user_id = ?`,
		`DELETE FROM api_tokens WHERE user_id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.lastSeenMu.Lock()
	delete(d.lastSeen, id)
	d.lastSeenMu.Unlock()
	if len(tokenIDs) > 0 {
		d.tokenLastUsedMu.Lock()
		for _, tid := range tokenIDs {
			delete(d.tokenLastUsed, tid)
		}
		d.tokenLastUsedMu.Unlock()
	}
	return nil
}

// Jobs

func (d *DB) CreateJob(j JobRow) error {
	if j.CreatedAt == "" {
		j.CreatedAt = nowUTC()
	}
	_, err := d.sql.Exec(`
		INSERT INTO jobs (id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.BookSlug, j.Kind, j.Status, j.ParamsJSON, j.ProgressPct, j.ProgressMsg, j.ResultJSON, j.Error, boolToInt(j.Priority), j.Attempts, j.CreatedAt, j.StartedAt, j.FinishedAt)
	return err
}

func (d *DB) UpdateJob(j JobRow) error {
	_, err := d.sql.Exec(`
		UPDATE jobs SET book_slug=?, status=?, params_json=?, progress_pct=?, progress_msg=?, result_json=?, error=?, priority=?, attempts=?, started_at=?, finished_at=?
		WHERE id=?
	`, j.BookSlug, j.Status, j.ParamsJSON, j.ProgressPct, j.ProgressMsg, j.ResultJSON, j.Error, boolToInt(j.Priority), j.Attempts, j.StartedAt, j.FinishedAt, j.ID)
	return err
}

// RecoverInterruptedJobs resets interrupted running jobs back to queued (up to maxAttempts crash retries)
// and returns all queued jobs ordered by priority DESC, created_at ASC so the manager can auto-resume them.
func (d *DB) RecoverInterruptedJobs(maxAttempts int) ([]JobRow, error) {
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	now := nowUTC()
	if _, err := d.sql.Exec(`
		UPDATE jobs SET status='failed', error='exceeded max resume attempts after unexpected restarts', progress_msg='Failed', finished_at=?
		WHERE status = 'running' AND attempts >= ?
	`, now, maxAttempts); err != nil {
		return nil, err
	}
	if _, err := d.sql.Exec(`
		UPDATE jobs SET status='queued', progress_msg='Resuming after restart', started_at=''
		WHERE status = 'running'
	`); err != nil {
		return nil, err
	}
	rows, err := d.sql.Query(`
		SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at
		FROM jobs WHERE status = 'queued' ORDER BY priority DESC, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JobRow{}
	for rows.Next() {
		var j JobRow
		var prio int
		if err := rows.Scan(&j.ID, &j.BookSlug, &j.Kind, &j.Status, &j.ParamsJSON, &j.ProgressPct, &j.ProgressMsg, &j.ResultJSON, &j.Error, &prio, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		j.Priority = prio != 0
		out = append(out, j)
	}
	return out, nil
}

func scanJobRows(rows *sql.Rows) ([]JobRow, error) {
	out := []JobRow{}
	for rows.Next() {
		var j JobRow
		var prio int
		if err := rows.Scan(&j.ID, &j.BookSlug, &j.Kind, &j.Status, &j.ParamsJSON, &j.ProgressPct, &j.ProgressMsg, &j.ResultJSON, &j.Error, &prio, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		j.Priority = prio != 0
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListJobsWithRecent returns all active (running + queued) jobs ordered for execution
// visibility (running first, then queued in priority/FIFO order), followed by up to
// `recentLimit` most recent finished (done/failed/cancelled) jobs newest-first.
// Executed as a single SQL statement so a job transitioning from running -> done
// can never be duplicated across two queries.
func (d *DB) ListJobsWithRecent(recentLimit int) ([]JobRow, error) {
	if recentLimit <= 0 {
		recentLimit = 50
	}
	rows, err := d.sql.Query(`
		SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at
		FROM (
			SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at,
				0 AS grp,
				CASE status WHEN 'running' THEN 0 ELSE 1 END AS st_ord,
				-priority AS prio_ord,
				created_at AS asc_ts,
				'' AS desc_ts,
				rowid AS asc_rid,
				0 AS desc_rid
			FROM jobs
			WHERE status IN ('running', 'queued')
			UNION ALL
			SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at,
				1 AS grp,
				2 AS st_ord,
				0 AS prio_ord,
				'' AS asc_ts,
				created_at AS desc_ts,
				0 AS asc_rid,
				rowid AS desc_rid
			FROM (
				SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at, rowid
				FROM jobs
				WHERE status NOT IN ('running', 'queued')
				ORDER BY created_at DESC, rowid DESC
				LIMIT ?
			)
		)
		ORDER BY grp ASC, st_ord ASC, prio_ord ASC, asc_ts ASC, asc_rid ASC, desc_ts DESC, desc_rid DESC
	`, recentLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobRows(rows)
}

// ListJobs returns all active (running + queued) jobs followed by enough recent finished
// jobs to reach `limit` total rows (never dropping active jobs even when >limit are queued).
func (d *DB) ListJobs(limit int) ([]JobRow, error) {
	if limit <= 0 {
		limit = 50
	}
	all, err := d.ListJobsWithRecent(limit)
	if err != nil {
		return nil, err
	}
	activeCount := 0
	for _, j := range all {
		if j.Status == "running" || j.Status == "queued" {
			activeCount++
		} else {
			break
		}
	}
	maxLen := limit
	if activeCount > maxLen {
		maxLen = activeCount
	}
	if len(all) > maxLen {
		return all[:maxLen], nil
	}
	return all, nil
}

// ActiveJobKindForSlug returns the kind of any currently running or queued job for slug
// (or "" if none). Uses an indexed query so large job queues never hide active work.
func (d *DB) ActiveJobKindForSlug(slug string) (string, error) {
	if strings.TrimSpace(slug) == "" {
		return "", nil
	}
	var kind string
	err := d.sql.QueryRow(`
		SELECT kind FROM jobs
		WHERE book_slug = ? AND status IN ('running', 'queued')
		ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, created_at ASC, rowid ASC
		LIMIT 1
	`, slug).Scan(&kind)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return kind, nil
}

// HasActiveJobKindForSlug reports whether slug has a running or queued job matching any of kinds.
func (d *DB) HasActiveJobKindForSlug(slug string, kinds ...string) (bool, error) {
	if strings.TrimSpace(slug) == "" || len(kinds) == 0 {
		return false, nil
	}
	placeholders := make([]string, len(kinds))
	args := make([]any, 0, len(kinds)+1)
	args = append(args, slug)
	for i, k := range kinds {
		placeholders[i] = "?"
		args = append(args, k)
	}
	var one int
	err := d.sql.QueryRow(
		`SELECT 1 FROM jobs WHERE book_slug = ? AND status IN ('running', 'queued') AND kind IN (`+strings.Join(placeholders, ",")+`) LIMIT 1`,
		args...,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// HasActiveJobOfKind reports whether any job of the given kind is currently running or queued.
func (d *DB) HasActiveJobOfKind(kind string) (bool, error) {
	if strings.TrimSpace(kind) == "" {
		return false, nil
	}
	var one int
	err := d.sql.QueryRow(
		`SELECT 1 FROM jobs WHERE kind = ? AND status IN ('running', 'queued') LIMIT 1`,
		kind,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// CancelQueuedJobs marks all queued jobs (excluding any IDs in excludeIDs, such as a job
// that has just been popped for execution) as cancelled and returns the affected count.
func (d *DB) CancelQueuedJobs(excludeIDs []string) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	args := []any{now}
	query := `UPDATE jobs SET status = 'cancelled', progress_msg = 'Cancelled', finished_at = ? WHERE status = 'queued'`
	if len(excludeIDs) > 0 {
		placeholders := make([]string, len(excludeIDs))
		for i, id := range excludeIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += ` AND id NOT IN (` + strings.Join(placeholders, ",") + `)`
	}
	res, err := d.sql.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *DB) GetJob(id string) (*JobRow, error) {
	var j JobRow
	var prio int
	err := d.sql.QueryRow(`
		SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at
		FROM jobs WHERE id = ?
	`, id).Scan(&j.ID, &j.BookSlug, &j.Kind, &j.Status, &j.ParamsJSON, &j.ProgressPct, &j.ProgressMsg, &j.ResultJSON, &j.Error, &prio, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.Priority = prio != 0
	return &j, nil
}

// DeleteFinishedJob deletes a single non-active job (done, failed, or cancelled).
// Returns true if a row was removed. Active (queued/running) jobs are never deleted.
func (d *DB) DeleteFinishedJob(id string) (bool, error) {
	res, err := d.sql.Exec(`DELETE FROM jobs WHERE id = ? AND status NOT IN ('queued', 'running')`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteFinishedJobs removes jobs whose status is in the given terminal status set
// (subset of done, failed, cancelled; empty defaults to all three). Active jobs
// (queued/running) are never removed.
func (d *DB) DeleteFinishedJobs(statuses []string) (int64, error) {
	allowed := map[string]bool{"done": true, "failed": true, "cancelled": true}
	args := make([]any, 0, 3)
	seen := map[string]bool{}
	if len(statuses) == 0 {
		args = []any{"done", "failed", "cancelled"}
	} else {
		for _, st := range statuses {
			st = strings.ToLower(strings.TrimSpace(st))
			if allowed[st] && !seen[st] {
				seen[st] = true
				args = append(args, st)
			}
		}
	}
	if len(args) == 0 {
		return 0, nil
	}
	placeholders := strings.Repeat("?,", len(args))
	placeholders = placeholders[:len(placeholders)-1]
	res, err := d.sql.Exec(
		`DELETE FROM jobs WHERE status IN (`+placeholders+`)`,
		args...,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// FindActiveGutenbergExtractJob returns an active (queued or running) extract job
// for the given Project Gutenberg ebook ID, if one exists.
func (d *DB) FindActiveGutenbergExtractJob(gutenbergID int) (*JobRow, error) {
	if gutenbergID <= 0 {
		return nil, nil
	}
	rows, err := d.sql.Query(`
		SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at
		FROM jobs
		WHERE kind = 'extract' AND status IN ('queued', 'running')
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var j JobRow
		var prio int
		if err := rows.Scan(&j.ID, &j.BookSlug, &j.Kind, &j.Status, &j.ParamsJSON, &j.ProgressPct, &j.ProgressMsg, &j.ResultJSON, &j.Error, &prio, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		j.Priority = prio != 0
		var p struct {
			GutenbergID int `json:"gutenberg_id"`
		}
		if j.ParamsJSON != "" && json.Unmarshal([]byte(j.ParamsJSON), &p) == nil && p.GutenbergID == gutenbergID {
			return &j, nil
		}
	}
	return nil, rows.Err()
}

// Proposals

func (d *DB) ReplacePendingProposals(bookSlug string, items []ProposalRow) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM prep_proposals WHERE book_slug = ? AND status = 'pending'`, bookSlug); err != nil {
		return err
	}
	now := nowUTC()
	for _, p := range items {
		if p.CreatedAt == "" {
			p.CreatedAt = now
		}
		if p.Status == "" {
			p.Status = "pending"
		}
		if _, err := tx.Exec(`
			INSERT INTO prep_proposals (id, book_slug, kind, target, payload_json, rationale, status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, p.ID, bookSlug, p.Kind, p.Target, p.PayloadJSON, p.Rationale, p.Status, p.CreatedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) ListProposals(bookSlug string) ([]ProposalRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, book_slug, kind, target, payload_json, rationale, status, created_at
		FROM prep_proposals WHERE book_slug = ? ORDER BY created_at DESC, kind ASC, target ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProposalRow{}
	for rows.Next() {
		var p ProposalRow
		if err := rows.Scan(&p.ID, &p.BookSlug, &p.Kind, &p.Target, &p.PayloadJSON, &p.Rationale, &p.Status, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (d *DB) GetProposal(id string) (*ProposalRow, error) {
	var p ProposalRow
	err := d.sql.QueryRow(`
		SELECT id, book_slug, kind, target, payload_json, rationale, status, created_at
		FROM prep_proposals WHERE id = ?
	`, id).Scan(&p.ID, &p.BookSlug, &p.Kind, &p.Target, &p.PayloadJSON, &p.Rationale, &p.Status, &p.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (d *DB) SetProposalStatus(id, status string) error {
	_, err := d.sql.Exec(`UPDATE prep_proposals SET status = ? WHERE id = ?`, status, id)
	return err
}

// Progress

func (d *DB) GetProgress(userID, bookSlug string) (*ProgressRow, error) {
	userID = normUserID(userID)
	var p ProgressRow
	err := d.sql.QueryRow(`
		SELECT user_id, book_slug, chapter_file, sentence_id, position_ms, percentage, external_progress, device, COALESCE(finished_at, ''), updated_at
		FROM progress WHERE user_id = ? AND book_slug = ?
	`, userID, bookSlug).Scan(&p.UserID, &p.BookSlug, &p.ChapterFile, &p.SentenceID, &p.PositionMS, &p.Percentage, &p.ExternalProgress, &p.Device, &p.FinishedAt, &p.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (d *DB) DeleteProgress(userID, bookSlug string) error {
	userID = normUserID(userID)
	_, err := d.sql.Exec(`DELETE FROM progress WHERE user_id = ? AND book_slug = ?`, userID, bookSlug)
	return err
}

func (d *DB) UpsertProgress(p ProgressRow) error {
	p.UserID = normUserID(p.UserID)
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_, err := d.sql.Exec(`
		INSERT INTO progress (user_id, book_slug, chapter_file, sentence_id, position_ms, percentage, external_progress, device, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, book_slug) DO UPDATE SET
			chapter_file=excluded.chapter_file,
			sentence_id=excluded.sentence_id,
			position_ms=excluded.position_ms,
			percentage=excluded.percentage,
			external_progress=excluded.external_progress,
			device=excluded.device,
			finished_at=excluded.finished_at,
			updated_at=excluded.updated_at
	`, p.UserID, p.BookSlug, p.ChapterFile, p.SentenceID, p.PositionMS, p.Percentage, p.ExternalProgress, p.Device, p.FinishedAt, p.UpdatedAt)
	return err
}

// UpsertProgressIfNewer updates reading progress atomically only when no newer timestamp exists on the server.
// Used when replaying offline progress so stale queued updates never clobber newer progress from another device.
func (d *DB) UpsertProgressIfNewer(p ProgressRow) (bool, *ProgressRow, error) {
	p.UserID = normUserID(p.UserID)
	clientTime, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(p.UpdatedAt))
	if err != nil {
		if err := d.UpsertProgress(p); err != nil {
			return false, nil, err
		}
		cur, err := d.GetProgress(p.UserID, p.BookSlug)
		return true, cur, err
	}
	clientTime = clientTime.UTC()
	now := time.Now().UTC()
	if clientTime.After(now) {
		clientTime = now
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()

	var existing ProgressRow
	err = tx.QueryRow(`
		SELECT user_id, book_slug, chapter_file, sentence_id, position_ms, percentage, external_progress, device, COALESCE(finished_at, ''), updated_at
		FROM progress WHERE user_id = ? AND book_slug = ?
	`, p.UserID, p.BookSlug).Scan(&existing.UserID, &existing.BookSlug, &existing.ChapterFile, &existing.SentenceID, &existing.PositionMS, &existing.Percentage, &existing.ExternalProgress, &existing.Device, &existing.FinishedAt, &existing.UpdatedAt)
	if err != nil && err != sql.ErrNoRows {
		return false, nil, err
	}
	if err == nil && existing.UpdatedAt != "" {
		if existingTime, parseErr := time.Parse(time.RFC3339Nano, existing.UpdatedAt); parseErr == nil {
			if existingTime.UTC().After(clientTime) {
				return false, &existing, nil
			}
		}
	}

	p.UpdatedAt = clientTime.Format(time.RFC3339Nano)
	_, err = tx.Exec(`
		INSERT INTO progress (user_id, book_slug, chapter_file, sentence_id, position_ms, percentage, external_progress, device, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, book_slug) DO UPDATE SET
			chapter_file=excluded.chapter_file,
			sentence_id=excluded.sentence_id,
			position_ms=excluded.position_ms,
			percentage=excluded.percentage,
			external_progress=excluded.external_progress,
			device=excluded.device,
			finished_at=excluded.finished_at,
			updated_at=excluded.updated_at
	`, p.UserID, p.BookSlug, p.ChapterFile, p.SentenceID, p.PositionMS, p.Percentage, p.ExternalProgress, p.Device, p.FinishedAt, p.UpdatedAt)
	if err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return true, &p, nil
}

// Watch deduplication

func (d *DB) IsWatchSeen(sha string) (bool, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM watch_seen WHERE sha256 = ?`, sha).Scan(&n)
	return n > 0, err
}

func (d *DB) MarkWatchSeen(sha, filename, slug string) error {
	_, err := d.sql.Exec(`
		INSERT OR REPLACE INTO watch_seen (sha256, filename, book_slug, imported_at)
		VALUES (?, ?, ?, ?)
	`, sha, filename, slug, nowUTC())
	return err
}

// Annotations (highlights, audio bookmarks, pronunciation flags)

func (d *DB) CreateAnnotation(a AnnotationRow) error {
	a.UserID = normUserID(a.UserID)
	now := nowUTC()
	if a.CreatedAt == "" {
		a.CreatedAt = now
	}
	if a.UpdatedAt == "" {
		a.UpdatedAt = now
	}
	if a.Color == "" {
		a.Color = "amber"
	}
	_, err := d.sql.Exec(`
		INSERT INTO annotations (id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.UserID, a.BookSlug, a.Kind, a.ChapterFile, a.SentenceID, a.QuoteText, a.Note, a.Color, boolToInt(a.Resolved), a.CreatedAt, a.UpdatedAt)
	return err
}

func (d *DB) ListAnnotations(bookSlug, userID string, includeAllFlags bool) ([]AnnotationRow, error) {
	userID = normUserID(userID)
	query := `
		SELECT id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at
		FROM annotations WHERE book_slug = ? AND user_id = ? ORDER BY created_at DESC
	`
	if includeAllFlags {
		query = `
			SELECT id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at
			FROM annotations WHERE book_slug = ? AND (user_id = ? OR kind = 'pronunciation_flag') ORDER BY created_at DESC
		`
	}
	rows, err := d.sql.Query(query, bookSlug, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AnnotationRow{}
	for rows.Next() {
		var a AnnotationRow
		var res int
		if err := rows.Scan(&a.ID, &a.UserID, &a.BookSlug, &a.Kind, &a.ChapterFile, &a.SentenceID, &a.QuoteText, &a.Note, &a.Color, &res, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Resolved = res != 0
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) UpdateAnnotation(bookSlug, id, userID string, isAdmin bool, note *string, color *string, resolved *bool) (*AnnotationRow, error) {
	userID = normUserID(userID)
	var a AnnotationRow
	var res int
	err := d.sql.QueryRow(`
		SELECT id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at
		FROM annotations WHERE id = ? AND book_slug = ?
	`, id, bookSlug).Scan(&a.ID, &a.UserID, &a.BookSlug, &a.Kind, &a.ChapterFile, &a.SentenceID, &a.QuoteText, &a.Note, &a.Color, &res, &a.CreatedAt, &a.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if a.UserID != userID && !(isAdmin && a.Kind == "pronunciation_flag") {
		return nil, nil
	}
	a.Resolved = res != 0
	if note != nil {
		a.Note = *note
	}
	if color != nil && *color != "" {
		a.Color = *color
	}
	if resolved != nil && isAdmin {
		a.Resolved = *resolved
	}
	a.UpdatedAt = nowUTC()
	_, err = d.sql.Exec(`
		UPDATE annotations SET note=?, color=?, resolved=?, updated_at=? WHERE id=? AND book_slug=?
	`, a.Note, a.Color, boolToInt(a.Resolved), a.UpdatedAt, id, bookSlug)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (d *DB) DeleteAnnotation(bookSlug, id, userID string, isAdmin bool) error {
	userID = normUserID(userID)
	if isAdmin {
		_, err := d.sql.Exec(`DELETE FROM annotations WHERE id = ? AND book_slug = ? AND (user_id = ? OR kind = 'pronunciation_flag')`, id, bookSlug, userID)
		return err
	}
	_, err := d.sql.Exec(`DELETE FROM annotations WHERE id = ? AND book_slug = ? AND user_id = ?`, id, bookSlug, userID)
	return err
}

func (d *DB) ResolveFlagsForSentence(bookSlug, sentenceID string) error {
	if sentenceID == "" {
		return nil
	}
	_, err := d.sql.Exec(`
		UPDATE annotations SET resolved = 1, updated_at = ?
		WHERE book_slug = ? AND sentence_id = ? AND kind = 'pronunciation_flag' AND resolved = 0
	`, nowUTC(), bookSlug, sentenceID)
	return err
}
