package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"

	_ "modernc.org/sqlite"
)

const GutenbergCatalogSchemaVersion = "3"

const gutenbergSchemaSQL = `
CREATE TABLE IF NOT EXISTS catalog_gutenberg (
	gutenberg_id INTEGER PRIMARY KEY,
	title TEXT NOT NULL,
	author TEXT NOT NULL DEFAULT '',
	language TEXT NOT NULL DEFAULT 'en',
	issued TEXT NOT NULL DEFAULT '',
	subjects TEXT NOT NULL DEFAULT '',
	bookshelves TEXT NOT NULL DEFAULT '',
	norm_key TEXT NOT NULL DEFAULT '',
	base_norm_key TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_catalog_gutenberg_norm ON catalog_gutenberg(norm_key);
CREATE INDEX IF NOT EXISTS idx_catalog_gutenberg_base_norm ON catalog_gutenberg(base_norm_key);

CREATE VIRTUAL TABLE IF NOT EXISTS catalog_gutenberg_fts USING fts5(
	title, author, subjects, bookshelves,
	content='catalog_gutenberg', content_rowid='gutenberg_id'
);

CREATE TABLE IF NOT EXISTS catalog_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);
`

// GutenbergStore holds the Project Gutenberg catalog in a dedicated SQLite database
// under CacheDir so 75k-row catalog rebuilds never lock or bloat the primary varrovox.db.
type GutenbergStore struct {
	path string
	mu   sync.RWMutex
	sql  *sql.DB
}

func OpenGutenbergStore(path string) (*GutenbergStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create gutenberg db dir: %w", err)
	}
	conn, err := openGutenbergConn(path)
	if err != nil {
		return nil, err
	}
	return &GutenbergStore{path: path, sql: conn}, nil
}

func openGutenbergConn(path string) (*sql.DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open gutenberg sqlite: %w", err)
	}
	conn.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
	} {
		if _, err := conn.Exec(pragma); err != nil {
			conn.Close()
			return nil, fmt.Errorf("gutenberg pragma %s: %w", pragma, err)
		}
	}
	if _, err := conn.Exec(gutenbergSchemaSQL); err != nil {
		conn.Close()
		return nil, fmt.Errorf("gutenberg schema: %w", err)
	}
	if !tableHasColumn(conn, "catalog_gutenberg", "base_norm_key") {
		if _, err := conn.Exec("ALTER TABLE catalog_gutenberg ADD COLUMN base_norm_key TEXT NOT NULL DEFAULT '';"); err != nil {
			conn.Close()
			return nil, fmt.Errorf("migrate catalog_gutenberg.base_norm_key: %w", err)
		}
		_, _ = conn.Exec("CREATE INDEX IF NOT EXISTS idx_catalog_gutenberg_base_norm ON catalog_gutenberg(base_norm_key);")
	}
	return conn, nil
}

func (s *GutenbergStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sql != nil {
		err := s.sql.Close()
		s.sql = nil
		return err
	}
	return nil
}

// ReplaceCatalog builds a brand-new SQLite database in a temporary file and atomically
// swaps it in, keeping concurrent searches unblocked and cancellation responsive.
func (s *GutenbergStore) ReplaceCatalog(ctx context.Context, entries []GutenbergEntry, etag string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, "gutenberg-*.db.tmp")
	if err != nil {
		return fmt.Errorf("create temp gutenberg db: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	cleanupTmp := func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}

	tmpConn, err := sql.Open("sqlite", tmpPath)
	if err != nil {
		cleanupTmp()
		return fmt.Errorf("open temp gutenberg db: %w", err)
	}
	tmpConn.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=OFF;",
		"PRAGMA synchronous=OFF;",
		"PRAGMA temp_store=MEMORY;",
	} {
		if _, err := tmpConn.ExecContext(ctx, pragma); err != nil {
			_ = tmpConn.Close()
			cleanupTmp()
			return err
		}
	}
	if _, err := tmpConn.ExecContext(ctx, gutenbergSchemaSQL); err != nil {
		_ = tmpConn.Close()
		cleanupTmp()
		return fmt.Errorf("init temp gutenberg schema: %w", err)
	}

	tx, err := tmpConn.BeginTx(ctx, nil)
	if err != nil {
		_ = tmpConn.Close()
		cleanupTmp()
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR REPLACE INTO catalog_gutenberg
			(gutenberg_id, title, author, language, issued, subjects, bookshelves, norm_key, base_norm_key)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		_ = tx.Rollback()
		_ = tmpConn.Close()
		cleanupTmp()
		return err
	}

	for i, e := range entries {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				_ = tmpConn.Close()
				cleanupTmp()
				return err
			}
		}
		nk := e.NormKey
		if nk == "" {
			nk = NormalizeBookMatchKey(e.Title, e.Author)
		}
		bnk := e.BaseNormKey
		if bnk == "" {
			bnk = NormalizeBaseBookMatchKey(e.Title, e.Author)
		}
		if _, err := stmt.ExecContext(ctx, e.GutenbergID, e.Title, e.Author, e.Language, e.Issued, e.Subjects, e.Bookshelves, nk, bnk); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			_ = tmpConn.Close()
			cleanupTmp()
			return fmt.Errorf("insert gutenberg %d: %w", e.GutenbergID, err)
		}
	}
	_ = stmt.Close()

	if err := ctx.Err(); err != nil {
		_ = tx.Rollback()
		_ = tmpConn.Close()
		cleanupTmp()
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_gutenberg_fts(catalog_gutenberg_fts) VALUES('rebuild')`); err != nil {
		_ = tx.Rollback()
		_ = tmpConn.Close()
		cleanupTmp()
		return fmt.Errorf("rebuild gutenberg fts: %w", err)
	}

	now := nowUTC()
	for k, v := range map[string]string{
		"gutenberg_synced_at":  now,
		"gutenberg_count":      strconv.Itoa(len(entries)),
		"gutenberg_etag":       etag,
		"gutenberg_schema_ver": GutenbergCatalogSchemaVersion,
	} {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO catalog_meta (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
		`, k, v, now); err != nil {
			_ = tx.Rollback()
			_ = tmpConn.Close()
			cleanupTmp()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		_ = tmpConn.Close()
		cleanupTmp()
		return err
	}
	if err := tmpConn.Close(); err != nil {
		cleanupTmp()
		return err
	}

	// Atomically swap into place under write lock
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sql != nil {
		_ = s.sql.Close()
		s.sql = nil
	}
	_ = os.Remove(s.path + "-wal")
	_ = os.Remove(s.path + "-shm")
	if err := os.Rename(tmpPath, s.path); err != nil {
		cleanupTmp()
		// Reopen old file if still present
		s.sql, _ = openGutenbergConn(s.path)
		return fmt.Errorf("swap gutenberg db: %w", err)
	}
	conn, err := openGutenbergConn(s.path)
	if err != nil {
		return err
	}
	s.sql = conn
	return nil
}

func (s *GutenbergStore) TouchSyncTime() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sql == nil {
		return nil
	}
	now := nowUTC()
	_, err := s.sql.Exec(`
		INSERT INTO catalog_meta (key, value, updated_at) VALUES ('gutenberg_synced_at', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
	`, now, now)
	return err
}

func (s *GutenbergStore) SchemaVersion() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sql == nil {
		return ""
	}
	var v string
	_ = s.sql.QueryRow(`SELECT value FROM catalog_meta WHERE key = 'gutenberg_schema_ver'`).Scan(&v)
	return v
}

func (s *GutenbergStore) Info() (count int, syncedAt string, etag string, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sql == nil {
		return 0, "", "", nil
	}
	rows, err := s.sql.Query(`SELECT key, value FROM catalog_meta WHERE key IN ('gutenberg_count', 'gutenberg_synced_at', 'gutenberg_etag')`)
	if err != nil {
		return 0, "", "", err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return 0, "", "", err
		}
		switch k {
		case "gutenberg_count":
			count, _ = strconv.Atoi(v)
		case "gutenberg_synced_at":
			syncedAt = v
		case "gutenberg_etag":
			etag = v
		}
	}
	return count, syncedAt, etag, rows.Err()
}

func (s *GutenbergStore) GetByID(id int) (*GutenbergEntry, error) {
	if id <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sql == nil {
		return nil, nil
	}
	var e GutenbergEntry
	err := s.sql.QueryRow(`
		SELECT gutenberg_id, title, author, language, issued, subjects, bookshelves, norm_key, base_norm_key
		FROM catalog_gutenberg WHERE gutenberg_id = ?
	`, id).Scan(&e.GutenbergID, &e.Title, &e.Author, &e.Language, &e.Issued, &e.Subjects, &e.Bookshelves, &e.NormKey, &e.BaseNormKey)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// FindByNormKeys returns canonical (English-preferred, lowest-ID) Gutenberg entries
// matching exact full norm_key first, falling back to subtitle-stripped base_norm_key.
func (s *GutenbergStore) FindByNormKeys(fullKeys, baseKeys []string) (byFull map[string]GutenbergEntry, byBase map[string]GutenbergEntry, err error) {
	byFull = map[string]GutenbergEntry{}
	byBase = map[string]GutenbergEntry{}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sql == nil {
		return byFull, byBase, nil
	}

	dedupe := func(in []string) []string {
		seen := map[string]bool{}
		out := make([]string, 0, len(in))
		for _, k := range in {
			if k != "" && !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
		return out
	}

	queryCol := func(col string, keys []string, dst map[string]GutenbergEntry) error {
		uniq := dedupe(keys)
		if len(uniq) == 0 {
			return nil
		}
		ph := make([]string, len(uniq))
		args := make([]any, len(uniq))
		for i, k := range uniq {
			ph[i] = "?"
			args[i] = k
		}
		q := fmt.Sprintf(`
			SELECT gutenberg_id, title, author, language, issued, subjects, bookshelves, norm_key, base_norm_key
			FROM catalog_gutenberg
			WHERE %s IN (%s)
			ORDER BY CASE WHEN language = 'en' THEN 0 ELSE 1 END ASC, gutenberg_id ASC
		`, col, strings.Join(ph, ","))
		rows, err := s.sql.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e GutenbergEntry
			if err := rows.Scan(&e.GutenbergID, &e.Title, &e.Author, &e.Language, &e.Issued, &e.Subjects, &e.Bookshelves, &e.NormKey, &e.BaseNormKey); err != nil {
				return err
			}
			k := e.NormKey
			if col == "base_norm_key" {
				k = e.BaseNormKey
			}
			if _, exists := dst[k]; !exists {
				dst[k] = e
			}
		}
		return rows.Err()
	}

	if err := queryCol("norm_key", fullKeys, byFull); err != nil {
		return nil, nil, err
	}
	if err := queryCol("base_norm_key", baseKeys, byBase); err != nil {
		return nil, nil, err
	}
	return byFull, byBase, nil
}

func buildSafeFTSQuery(raw string) string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tok := cur.String()
			cur.Reset()
			if len([]rune(tok)) >= 2 {
				tokens = append(tokens, `"`+tok+`"*`)
			} else {
				// Avoid expensive single-character FTS5 prefix wildcard expansion
				tokens = append(tokens, `"`+tok+`"`)
			}
		}
	}
	for _, r := range strings.ToLower(raw) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteString(foldLatinRune(r))
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) > 8 {
		tokens = tokens[:8]
	}
	return strings.Join(tokens, " ")
}

func (s *GutenbergStore) Search(ctx context.Context, query string, limit int) ([]GutenbergEntry, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []GutenbergEntry{}, nil
	}
	if limit <= 0 || limit > 60 {
		limit = 25
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sql == nil {
		return []GutenbergEntry{}, nil
	}

	out := []GutenbergEntry{}
	seenID := map[int]bool{}

	if id, err := strconv.Atoi(q); err == nil && id > 0 {
		var e GutenbergEntry
		err := s.sql.QueryRowContext(ctx, `
			SELECT gutenberg_id, title, author, language, issued, subjects, bookshelves, norm_key, base_norm_key
			FROM catalog_gutenberg WHERE gutenberg_id = ?
		`, id).Scan(&e.GutenbergID, &e.Title, &e.Author, &e.Language, &e.Issued, &e.Subjects, &e.Bookshelves, &e.NormKey, &e.BaseNormKey)
		if err == nil {
			out = append(out, e)
			seenID[e.GutenbergID] = true
		}
	}

	ftsExpr := buildSafeFTSQuery(q)
	if ftsExpr == "" {
		return out, nil
	}

	normQ := NormalizeTitle(q)
	lowerQ := strings.NewReplacer("%", "", "_", "").Replace(strings.ToLower(q))
	// For single-word queries (e.g. "austen", "homer", "plato", "hemingway"), boost exact author surname matches
	surnameQ := ""
	if len(strings.Fields(q)) == 1 {
		surnameQ = cleanAlphaNum(q)
	}

	runQuery := func(englishOnly bool) ([]GutenbergEntry, error) {
		langClause := ""
		if englishOnly {
			langClause = "AND g.language = 'en'"
		}
		sqlStr := fmt.Sprintf(`
			SELECT g.gutenberg_id, g.title, g.author, g.language, g.issued, g.subjects, g.bookshelves, g.norm_key, g.base_norm_key
			FROM catalog_gutenberg_fts f
			JOIN catalog_gutenberg g ON g.gutenberg_id = f.rowid
			WHERE catalog_gutenberg_fts MATCH ? %s
			ORDER BY
				CASE
					WHEN ? != '' AND (g.base_norm_key LIKE ? OR g.norm_key LIKE ?) THEN 0
					WHEN ? != '' AND g.norm_key LIKE ? THEN 1
					WHEN LOWER(g.title) LIKE ? OR LOWER(g.title) LIKE ? THEN 2
					ELSE 3
				END ASC,
				CASE
					WHEN LOWER(g.title) LIKE 'studies on %%'
					  OR LOWER(g.title) LIKE 'memoir of %%'
					  OR LOWER(g.title) LIKE 'the letters of %%'
					  OR LOWER(g.title) LIKE 'letters of %%'
					  OR LOWER(g.title) LIKE '%%life and letters%%'
					  OR LOWER(g.title) LIKE 'the world of %%'
					  OR LOWER(g.title) LIKE 'fragment of %%'
					  OR LOWER(g.title) LIKE 'duologues %%'
					  OR LOWER(g.title) LIKE 'notes on %%'
					  OR LOWER(g.title) LIKE 'commentary on %%'
					  OR LOWER(g.title) LIKE 'the works of %%'
					  OR LOWER(g.title) LIKE '%%vol. %%'
					  OR LOWER(g.title) LIKE '%%(vol.%%'
					  OR LOWER(g.title) LIKE '%%volume %%'
					  OR LENGTH(g.title) > 75 THEN 1
					ELSE 0
				END ASC,
				CASE
					WHEN g.gutenberg_id <= 5000 THEN 0
					WHEN g.gutenberg_id <= 15000 THEN 1
					WHEN g.gutenberg_id <= 35000 THEN 2
					ELSE 3
				END ASC,
				bm25(catalog_gutenberg_fts, 3.0, 4.0, 0.5, 0.5) ASC,
				g.gutenberg_id ASC
			LIMIT ?
		`, langClause)
		rows, err := s.sql.QueryContext(ctx, sqlStr,
			ftsExpr,
			normQ, normQ+"|%", normQ+"|%",
			surnameQ, "%|"+surnameQ,
			lowerQ+"%", "the "+lowerQ+"%",
			limit,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var list []GutenbergEntry
		for rows.Next() {
			var e GutenbergEntry
			if err := rows.Scan(&e.GutenbergID, &e.Title, &e.Author, &e.Language, &e.Issued, &e.Subjects, &e.Bookshelves, &e.NormKey, &e.BaseNormKey); err != nil {
				return nil, err
			}
			list = append(list, e)
		}
		return list, rows.Err()
	}

	// Default to English results so classic searches aren't crowded by foreign translations;
	// fall back to all languages if no English results match.
	hits, err := runQuery(true)
	if err != nil {
		return out, err
	}
	if len(hits) == 0 {
		hits, err = runQuery(false)
		if err != nil {
			return out, err
		}
	}
	for _, e := range hits {
		if !seenID[e.GutenbergID] {
			seenID[e.GutenbergID] = true
			out = append(out, e)
		}
	}
	return out, nil
}
