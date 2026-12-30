package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type DB struct {
	sql *sql.DB

	lastSeenMu         sync.Mutex
	lastSeen           map[string]time.Time
	tokenLastUsedMu    sync.Mutex
	tokenLastUsed      map[string]time.Time
	sessionLastTouchMu sync.Mutex
	sessionLastTouch   map[string]time.Time
}

type rowScanner interface {
	Scan(dest ...any) error
}

type (
	BookChapterMeta      = model.BookChapterMeta
	BookRow              = model.BookRow
	UserRow              = model.UserRow
	JobRow               = model.JobRow
	ProposalRow          = model.ProposalRow
	ProgressRow          = model.ProgressRow
	AnnotationRow        = model.AnnotationRow
	SeriesRow            = model.SeriesRow
	BookSeriesLink       = model.BookSeriesLink
	BookSeriesInput      = model.BookSeriesInput
	SeriesBookOrderEntry = model.SeriesBookOrderEntry
	CollectionRow        = model.CollectionRow
	CollectionItemRow    = model.CollectionItemRow
	AuthorRow            = model.AuthorRow
	BookAuthorLink       = model.BookAuthorLink
	BookMetadataUpdate   = model.BookMetadataUpdate
	SessionRow           = model.SessionRow
	AuthInviteRow        = model.AuthInviteRow
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS books (
	slug TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	subtitle TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	series TEXT NOT NULL DEFAULT '',
	series_index REAL NOT NULL DEFAULT 0,
	narrator TEXT NOT NULL DEFAULT '',
	audio_source TEXT NOT NULL DEFAULT 'tts',
	origin TEXT NOT NULL DEFAULT 'managed',
	year INTEGER NOT NULL DEFAULT 0,
	genre TEXT NOT NULL DEFAULT '',
	isbn TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	locked_fields_json TEXT NOT NULL DEFAULT '[]',
	voice TEXT NOT NULL DEFAULT 'bm_lewis',
	lang TEXT NOT NULL DEFAULT 'b',
	speed REAL NOT NULL DEFAULT 1.0,
	cover_path TEXT NOT NULL DEFAULT '',
	epub_sha256 TEXT NOT NULL DEFAULT '',
	epub_md5 TEXT NOT NULL DEFAULT '',
	epub_partial_md5 TEXT NOT NULL DEFAULT '',
	has_epub INTEGER NOT NULL DEFAULT 1,
	epub_extracted INTEGER NOT NULL DEFAULT 1,
	is_legacy INTEGER NOT NULL DEFAULT 0,
	has_scan INTEGER NOT NULL DEFAULT 0,
	has_alignment INTEGER NOT NULL DEFAULT 0,
	has_m4b INTEGER NOT NULL DEFAULT 0,
	has_readaloud INTEGER NOT NULL DEFAULT 0,
	hidden INTEGER NOT NULL DEFAULT 0,
	dedup_state TEXT NOT NULL DEFAULT '',
	missing INTEGER NOT NULL DEFAULT 0,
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
	can_discover INTEGER NOT NULL DEFAULT -1,
	sync_token TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL DEFAULT '',
	password_updated_at TEXT NOT NULL DEFAULT '',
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
	percentage REAL NOT NULL DEFAULT 0,
	external_progress TEXT NOT NULL DEFAULT '',
	device TEXT NOT NULL DEFAULT '',
	finished_at TEXT NOT NULL DEFAULT '',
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

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	user_agent TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	last_seen_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS auth_invites (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	purpose TEXT NOT NULL DEFAULT 'invite',
	token_hash TEXT NOT NULL UNIQUE,
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	used_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_auth_invites_user ON auth_invites(user_id);
`

func openSQLiteConn(path string, foreignKeys bool) (*sql.DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	conn.SetMaxOpenConns(1)
	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
	}
	if foreignKeys {
		pragmas = append(pragmas, "PRAGMA foreign_keys=ON;")
	}
	for _, pragma := range pragmas {
		if _, err := conn.Exec(pragma); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("pragma %s: %w", pragma, err)
		}
	}
	return conn, nil
}

func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	conn, err := openSQLiteConn(path, true)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(schemaSQL); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	// Idempotent column migrations for existing databases created on older versions.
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
		{"users", "password_hash", "ALTER TABLE users ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';"},
		{"users", "password_updated_at", "ALTER TABLE users ADD COLUMN password_updated_at TEXT NOT NULL DEFAULT '';"},
		{"progress", "percentage", "ALTER TABLE progress ADD COLUMN percentage REAL NOT NULL DEFAULT 0;"},
		{"progress", "external_progress", "ALTER TABLE progress ADD COLUMN external_progress TEXT NOT NULL DEFAULT '';"},
		{"progress", "device", "ALTER TABLE progress ADD COLUMN device TEXT NOT NULL DEFAULT '';"},
		{"progress", "finished_at", "ALTER TABLE progress ADD COLUMN finished_at TEXT NOT NULL DEFAULT '';"},
		{"annotations", "user_id", "ALTER TABLE annotations ADD COLUMN user_id TEXT NOT NULL DEFAULT 'default';"},
	} {
		if !tableHasColumn(conn, mig.table, mig.col) {
			if _, err := conn.Exec(mig.sql); err != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("migrate %s.%s: %w", mig.table, mig.col, err)
			}
		}
	}
	for _, idxSQL := range []string{
		"CREATE INDEX IF NOT EXISTS idx_annotations_book_user ON annotations(book_slug, user_id, created_at DESC);",
		"CREATE INDEX IF NOT EXISTS idx_users_sync_token ON users(sync_token);",
		"CREATE INDEX IF NOT EXISTS idx_books_partial_md5 ON books(epub_partial_md5);",
		"CREATE INDEX IF NOT EXISTS idx_books_md5 ON books(epub_md5);",
	} {
		if _, err := conn.Exec(idxSQL); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("create index: %w", err)
		}
	}

	// Losslessly migrate legacy single-user `progress` table (PK: book_slug) -> (PK: user_id, book_slug).
	if !tableHasColumn(conn, "progress", "user_id") {
		tx, err := conn.Begin()
		if err != nil {
			_ = conn.Close()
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
				_ = conn.Close()
				return nil, fmt.Errorf("migrate progress table: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("commit progress migration: %w", err)
		}
	}
	d := &DB{sql: conn, lastSeen: map[string]time.Time{}}
	if err := d.BackfillOrganization(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("backfill organization: %w", err)
	}
	if path != "" && path != ":memory:" {
		// Force a lightweight metadata write so SQLite materializes -wal/-shm sidecars right now,
		// ensuring all database files are tightened to 0600 even on reopened clean-shutdown DBs.
		var userVer int
		if err := conn.QueryRow(`PRAGMA user_version;`).Scan(&userVer); err == nil {
			_, _ = conn.Exec(fmt.Sprintf("PRAGMA user_version = %d;", userVer))
		}
		for _, p := range []string{path, path + "-wal", path + "-shm"} {
			if err := os.Chmod(p, 0o600); err != nil && !os.IsNotExist(err) {
				// Best-effort on sidecar files; surface errors only on the main DB file if needed.
				_ = err
			}
		}
	}
	return d, nil
}

func (d *DB) Ping() error  { return d.sql.Ping() }
func (d *DB) Close() error { return d.sql.Close() }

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

func encodeStringSlice(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func encodeNormalizedStringSlice(items []string) string {
	return encodeStringSlice(textnorm.NormalizeTags(items))
}

func decodeStringSlice(raw string) []string {
	var out []string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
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

func normUserID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return model.DefaultUserID
	}
	return id
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func nowUTCNano() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func HasLockedField(locked []string, field string) bool {
	f := strings.ToLower(strings.TrimSpace(field))
	for _, x := range locked {
		if x == f {
			return true
		}
	}
	return false
}

func mergeLockedFields(existing, add, remove []string) []string {
	set := map[string]bool{}
	for _, f := range existing {
		if v := strings.ToLower(strings.TrimSpace(f)); v != "" {
			set[v] = true
		}
	}
	for _, f := range add {
		if v := strings.ToLower(strings.TrimSpace(f)); v != "" {
			set[v] = true
		}
	}
	for _, f := range remove {
		delete(set, strings.ToLower(strings.TrimSpace(f)))
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func lockBookFieldsTx(tx *sql.Tx, bookSlug string, add, remove []string) error {
	var raw string
	if err := tx.QueryRow(`SELECT COALESCE(locked_fields_json, '[]') FROM books WHERE slug = ?`, bookSlug).Scan(&raw); err != nil {
		return err
	}
	next := mergeLockedFields(decodeStringSlice(raw), add, remove)
	_, err := tx.Exec(`UPDATE books SET locked_fields_json = ? WHERE slug = ?`, encodeNormalizedStringSlice(next), bookSlug)
	return err
}

func allocUniqueSlugTx(tx *sql.Tx, table, baseSlug, excludeID string) string {
	if baseSlug == "" {
		baseSlug = "item"
	}
	check := func(cand string) bool {
		var n int
		var err error
		if excludeID != "" {
			err = tx.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE slug = ? AND id != ?", cand, excludeID).Scan(&n)
		} else {
			err = tx.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE slug = ?", cand).Scan(&n)
		}
		return err == nil && n == 0
	}
	if check(baseSlug) {
		return baseSlug
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", baseSlug, i)
		if check(cand) {
			return cand
		}
	}
	return baseSlug + "-" + uuid.NewString()[:8]
}

func checkNormKeyConflictTx(tx *sql.Tx, table, entityLabel, normKey, excludeID string) error {
	var conflictSlug string
	if err := tx.QueryRow("SELECT slug FROM "+table+" WHERE norm_key = ? AND id != ?", normKey, excludeID).Scan(&conflictSlug); err == nil && conflictSlug != "" {
		return fmt.Errorf("another %s (%q) already uses that name — merge them instead", entityLabel, conflictSlug)
	}
	return nil
}

func queryStringsTx(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
