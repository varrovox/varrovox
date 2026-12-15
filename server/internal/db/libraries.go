package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
)

type ScanSummary struct {
	EPUBsIndexed      int            `json:"epubs_indexed"`
	AudiobooksIndexed int            `json:"audiobooks_indexed"`
	PairedIndexed     int            `json:"paired_indexed"`
	UnchangedSkipped  int            `json:"unchanged_skipped"`
	MovedRelocated    int            `json:"moved_relocated"`
	MissingMarked      int            `json:"missing_marked"`
	PublishedSkipped   int            `json:"published_skipped"`
	AutoMerged         int            `json:"auto_merged,omitempty"`
	SuggestionsCreated int            `json:"suggestions_created,omitempty"`
	Errors             int            `json:"errors"`
	SkippedByExt      map[string]int `json:"skipped_by_ext,omitempty"`
	DurationMS        int64          `json:"duration_ms"`
}

type LibraryRootRow struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Path            string      `json:"path"`
	Kind            string      `json:"kind"` // "ebooks" | "audiobooks" | "mixed"
	FromEnv         bool        `json:"from_env"`
	Enabled         bool        `json:"enabled"`
	Writable        bool        `json:"writable"`
	PublishTarget   bool        `json:"publish_target"`
	ExcludeGlobs    []string    `json:"exclude_globs"`
	Status          string      `json:"status"` // "idle" | "scanning" | "ok" | "offline" | "error"
	LastError       string      `json:"last_error,omitempty"`
	LastScanAt      string      `json:"last_scan_at,omitempty"`
	LastScanSummary ScanSummary `json:"last_scan_summary"`
}

type BookSourceRow struct {
	ID              string `json:"id"`
	BookSlug        string `json:"book_slug"`
	RootID          string `json:"root_id"`
	MediaKind       string `json:"media_kind"` // "epub" | "audiobook"
	SourcePath      string `json:"source_path"`
	FastFingerprint string `json:"fast_fingerprint"`
	SizeBytes       int64  `json:"size_bytes"`
	MtimeNS         int64  `json:"mtime_ns"`
	ManualLink      bool   `json:"manual_link"`
	Missing         bool   `json:"missing"`
	ScannedAt       string `json:"scanned_at"`
}

type EmbeddedChapterMeta struct {
	Title   string `json:"title"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
}

type BookAudioTrackRow struct {
	BookSlug        string                `json:"book_slug"`
	TrackID         string                `json:"track_id"` // e.g. "t000"
	TrackIndex      int                   `json:"track_index"`
	SourcePath      string                `json:"source_path"`
	Ext             string                `json:"ext"` // e.g. ".mp3", ".m4b"
	Codec           string                `json:"codec"`
	SampleRate      int                   `json:"sample_rate"`
	Channels        int                   `json:"channels"`
	BitRate         int                   `json:"bit_rate"`
	DurationMS      int64                 `json:"duration_ms"`
	TimelineStartMS int64                 `json:"timeline_start_ms"`
	TimelineEndMS   int64                 `json:"timeline_end_ms"`
	Chapters        []EmbeddedChapterMeta `json:"chapters,omitempty"`
	FastFingerprint string                `json:"fast_fingerprint"`
	SizeBytes       int64                 `json:"size_bytes"`
	MtimeNS         int64                 `json:"mtime_ns"`
	NeedsTranscode  bool                  `json:"needs_transcode"`
}

type MatchSuggestionRow struct {
	ID        string  `json:"id"`
	EPUBSlug  string  `json:"epub_slug"`
	AudioSlug string  `json:"audio_slug"`
	Score     float64 `json:"score"`
	Reason    string  `json:"reason"`
	Status    string  `json:"status"` // "pending" | "accepted" | "rejected"
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

type PublishedExportRow struct {
	BookSlug        string `json:"book_slug"`
	Format          string `json:"format"` // "m4b" | "readaloud"
	DestPath        string `json:"dest_path"`
	FastFingerprint string `json:"fast_fingerprint"`
	Stale           bool   `json:"stale"`
	PublishedAt     string `json:"published_at"`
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

func encodeScanSummary(s ScanSummary) string {
	b, err := json.Marshal(s)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func decodeScanSummary(raw string) ScanSummary {
	var s ScanSummary
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &s)
	}
	return s
}

func encodeEmbeddedChapters(ch []EmbeddedChapterMeta) string {
	if len(ch) == 0 {
		return "[]"
	}
	b, err := json.Marshal(ch)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeEmbeddedChapters(raw string) []EmbeddedChapterMeta {
	var out []EmbeddedChapterMeta
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// --- Library Roots ---

func (d *DB) UpsertLibraryRoot(r LibraryRootRow) error {
	if r.Status == "" {
		r.Status = "idle"
	}
	_, err := d.sql.Exec(`
		INSERT INTO library_roots (
			id, name, path, kind, from_env, enabled, writable, publish_target,
			exclude_globs_json, status, last_error, last_scan_at, last_scan_summary_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			name=CASE WHEN excluded.name != '' THEN excluded.name ELSE library_roots.name END,
			kind=excluded.kind,
			from_env=excluded.from_env,
			enabled=excluded.enabled,
			writable=excluded.writable,
			publish_target=excluded.publish_target,
			exclude_globs_json=excluded.exclude_globs_json
	`,
		r.ID, r.Name, r.Path, r.Kind, boolToInt(r.FromEnv), boolToInt(r.Enabled),
		boolToInt(r.Writable), boolToInt(r.PublishTarget),
		encodeStringSlice(r.ExcludeGlobs), r.Status, r.LastError, r.LastScanAt,
		encodeScanSummary(r.LastScanSummary),
	)
	return err
}

func (d *DB) UpdateLibraryRoot(r LibraryRootRow) error {
	_, err := d.sql.Exec(`
		UPDATE library_roots
		SET name = ?, kind = ?, enabled = ?, writable = ?, publish_target = ?, exclude_globs_json = ?
		WHERE id = ?
	`, r.Name, r.Kind, boolToInt(r.Enabled), boolToInt(r.Writable), boolToInt(r.PublishTarget), encodeStringSlice(r.ExcludeGlobs), r.ID)
	return err
}

func (d *DB) SetLibraryRootStatus(id, status, lastErr string, writable *bool, summary *ScanSummary) error {
	cur, err := d.GetLibraryRoot(id)
	if err != nil || cur == nil {
		return err
	}
	w := cur.Writable
	if writable != nil {
		w = *writable
	}
	lastScanAt := cur.LastScanAt
	sum := cur.LastScanSummary
	if summary != nil {
		sum = *summary
		lastScanAt = nowUTC()
	}
	_, err = d.sql.Exec(`
		UPDATE library_roots
		SET status = ?, last_error = ?, writable = ?, last_scan_at = ?, last_scan_summary_json = ?
		WHERE id = ?
	`, status, lastErr, boolToInt(w), lastScanAt, encodeScanSummary(sum), id)
	return err
}

func (d *DB) ClearOtherPublishTargets(keepID string) error {
	_, err := d.sql.Exec(`UPDATE library_roots SET publish_target = 0 WHERE id != ?`, keepID)
	return err
}

func scanLibraryRootRow(scanner interface{ Scan(...any) error }) (*LibraryRootRow, error) {
	var r LibraryRootRow
	var fromEnv, enabled, writable, pub int
	var exclRaw, sumRaw string
	if err := scanner.Scan(
		&r.ID, &r.Name, &r.Path, &r.Kind, &fromEnv, &enabled, &writable, &pub,
		&exclRaw, &r.Status, &r.LastError, &r.LastScanAt, &sumRaw,
	); err != nil {
		return nil, err
	}
	r.FromEnv = fromEnv != 0
	r.Enabled = enabled != 0
	r.Writable = writable != 0
	r.PublishTarget = pub != 0
	r.ExcludeGlobs = decodeStringSlice(exclRaw)
	r.LastScanSummary = decodeScanSummary(sumRaw)
	return &r, nil
}

func (d *DB) GetLibraryRoot(id string) (*LibraryRootRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, name, path, kind, from_env, enabled, writable, publish_target,
			exclude_globs_json, status, last_error, last_scan_at, last_scan_summary_json
		FROM library_roots WHERE id = ?
	`, id)
	r, err := scanLibraryRootRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

func (d *DB) GetLibraryRootByPath(path string) (*LibraryRootRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, name, path, kind, from_env, enabled, writable, publish_target,
			exclude_globs_json, status, last_error, last_scan_at, last_scan_summary_json
		FROM library_roots WHERE path = ?
	`, path)
	r, err := scanLibraryRootRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return r, err
}

func (d *DB) ListLibraryRoots() ([]LibraryRootRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, name, path, kind, from_env, enabled, writable, publish_target,
			exclude_globs_json, status, last_error, last_scan_at, last_scan_summary_json
		FROM library_roots
		ORDER BY kind ASC, name COLLATE NOCASE ASC, path ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LibraryRootRow{}
	for rows.Next() {
		r, err := scanLibraryRootRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, nil
}

func (d *DB) DeleteLibraryRoot(id string) (orphaned []string, surviving []string, err error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	// Find slugs whose sources live under this root before removing those sources.
	rows, err := tx.Query(`SELECT DISTINCT book_slug FROM book_sources WHERE root_id = ?`, id)
	if err != nil {
		return nil, nil, err
	}
	var slugs []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err == nil {
			slugs = append(slugs, s)
		}
	}
	rows.Close()

	if _, err := tx.Exec(`DELETE FROM book_sources WHERE root_id = ?`, id); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(`DELETE FROM library_roots WHERE id = ?`, id); err != nil {
		return nil, nil, err
	}

	// Clean up external books that no longer have any remaining sources (never deleting managed books).
	for _, slug := range slugs {
		var rem int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM book_sources WHERE book_slug = ?`, slug).Scan(&rem)
		if rem == 0 {
			var origin string
			_ = tx.QueryRow(`SELECT COALESCE(origin, 'managed') FROM books WHERE slug = ?`, slug).Scan(&origin)
			if origin == "external" {
				for _, q := range []string{
					`DELETE FROM books WHERE slug = ?`,
					`DELETE FROM progress WHERE book_slug = ?`,
					`DELETE FROM annotations WHERE book_slug = ?`,
					`DELETE FROM prep_proposals WHERE book_slug = ?`,
					`DELETE FROM jobs WHERE book_slug = ?`,
					`DELETE FROM user_kobo_books WHERE book_slug = ?`,
					`DELETE FROM book_audio_tracks WHERE book_slug = ?`,
					`DELETE FROM published_exports WHERE book_slug = ?`,
					`DELETE FROM book_series WHERE book_slug = ?`,
					`DELETE FROM book_authors WHERE book_slug = ?`,
					`DELETE FROM collection_items WHERE item_type = 'book' AND item_id = ?`,
				} {
					_, _ = tx.Exec(q, slug)
				}
				_, _ = tx.Exec(`DELETE FROM match_suggestions WHERE epub_slug = ? OR audio_slug = ?`, slug, slug)
				orphaned = append(orphaned, slug)
			} else {
				// Managed EPUB that had a linked external audiobook from this deleted root:
				// remove its external tracks and mark it surviving so disk alignment/book.toml reconcile cleanly.
				_, _ = tx.Exec(`DELETE FROM book_audio_tracks WHERE book_slug = ?`, slug)
				surviving = append(surviving, slug)
			}
		} else {
			// If audio source was removed, drop its tracks too.
			var hasAudioSrc int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM book_sources WHERE book_slug = ? AND media_kind = 'audiobook'`, slug).Scan(&hasAudioSrc)
			if hasAudioSrc == 0 {
				_, _ = tx.Exec(`DELETE FROM book_audio_tracks WHERE book_slug = ?`, slug)
			}
			surviving = append(surviving, slug)
		}
	}
	if len(orphaned) > 0 {
		pruneEmptyAutoSeriesTx(tx)
		pruneEmptyAuthorsTx(tx)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return orphaned, surviving, nil
}

// --- Book Sources ---

func (d *DB) UpsertBookSource(s BookSourceRow) error {
	if s.ScannedAt == "" {
		s.ScannedAt = nowUTC()
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Clear any conflicting row on `source_path` or `id` belonging to a different (book_slug, media_kind)
	// so paired upgrades or path reassignments never trip SQLite's secondary UNIQUE constraints.
	if _, err := tx.Exec(
		`DELETE FROM book_sources WHERE (source_path = ? OR id = ?) AND NOT (book_slug = ? AND media_kind = ?)`,
		s.SourcePath, s.ID, s.BookSlug, s.MediaKind,
	); err != nil {
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO book_sources (
			id, book_slug, root_id, media_kind, source_path, fast_fingerprint,
			size_bytes, mtime_ns, manual_link, missing, scanned_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(book_slug, media_kind) DO UPDATE SET
			root_id=excluded.root_id,
			source_path=excluded.source_path,
			fast_fingerprint=excluded.fast_fingerprint,
			size_bytes=excluded.size_bytes,
			mtime_ns=excluded.mtime_ns,
			manual_link=CASE WHEN book_sources.manual_link = 1 THEN 1 ELSE excluded.manual_link END,
			missing=excluded.missing,
			scanned_at=excluded.scanned_at
	`,
		s.ID, s.BookSlug, s.RootID, s.MediaKind, s.SourcePath, s.FastFingerprint,
		s.SizeBytes, s.MtimeNS, boolToInt(s.ManualLink), boolToInt(s.Missing), s.ScannedAt,
	)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func scanBookSourceRow(scanner interface{ Scan(...any) error }) (*BookSourceRow, error) {
	var s BookSourceRow
	var manual, missing int
	if err := scanner.Scan(
		&s.ID, &s.BookSlug, &s.RootID, &s.MediaKind, &s.SourcePath, &s.FastFingerprint,
		&s.SizeBytes, &s.MtimeNS, &manual, &missing, &s.ScannedAt,
	); err != nil {
		return nil, err
	}
	s.ManualLink = manual != 0
	s.Missing = missing != 0
	return &s, nil
}

func (d *DB) GetBookSourceByPath(sourcePath string) (*BookSourceRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, book_slug, root_id, media_kind, source_path, fast_fingerprint,
			size_bytes, mtime_ns, manual_link, missing, scanned_at
		FROM book_sources WHERE source_path = ?
	`, sourcePath)
	s, err := scanBookSourceRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (d *DB) GetBookSource(bookSlug, mediaKind string) (*BookSourceRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, book_slug, root_id, media_kind, source_path, fast_fingerprint,
			size_bytes, mtime_ns, manual_link, missing, scanned_at
		FROM book_sources WHERE book_slug = ? AND media_kind = ?
	`, bookSlug, mediaKind)
	s, err := scanBookSourceRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (d *DB) ListBookSourcesForBook(bookSlug string) ([]BookSourceRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, book_slug, root_id, media_kind, source_path, fast_fingerprint,
			size_bytes, mtime_ns, manual_link, missing, scanned_at
		FROM book_sources WHERE book_slug = ?
		ORDER BY media_kind ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookSourceRow{}
	for rows.Next() {
		s, err := scanBookSourceRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, nil
}

func (d *DB) ListBookSourcesForRoot(rootID string) ([]BookSourceRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, book_slug, root_id, media_kind, source_path, fast_fingerprint,
			size_bytes, mtime_ns, manual_link, missing, scanned_at
		FROM book_sources WHERE root_id = ?
	`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookSourceRow{}
	for rows.Next() {
		s, err := scanBookSourceRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, nil
}

func (d *DB) RelocateBookSource(id, newRootID, newPath string, sizeBytes, mtimeNS int64) error {
	_, err := d.sql.Exec(`
		UPDATE book_sources
		SET root_id = ?, source_path = ?, size_bytes = ?, mtime_ns = ?, missing = 0, scanned_at = ?
		WHERE id = ?
	`, newRootID, newPath, sizeBytes, mtimeNS, nowUTC(), id)
	return err
}

func (d *DB) SetBookSourceMissing(id string, missing bool) error {
	_, err := d.sql.Exec(`UPDATE book_sources SET missing = ?, scanned_at = ? WHERE id = ?`, boolToInt(missing), nowUTC(), id)
	return err
}

func (d *DB) SetBookMissing(slug string, missing bool) error {
	_, err := d.sql.Exec(`UPDATE books SET missing = ?, updated_at = ? WHERE slug = ?`, boolToInt(missing), nowUTC(), slug)
	return err
}

func (d *DB) SetBookHidden(slug string, hidden bool) error {
	dedupState := ""
	if !hidden {
		// Explicit admin Restore exempts this external book from being re-auto-hidden on future scans.
		dedupState = "user_kept"
	}
	if _, err := d.sql.Exec(`UPDATE books SET hidden = ?, dedup_state = ?, updated_at = ? WHERE slug = ?`, boolToInt(hidden), dedupState, nowUTC(), slug); err != nil {
		return err
	}
	if hidden {
		_ = d.PruneStalePendingMatchSuggestions()
	}
	return nil
}

// SetBookAutoHiddenDuplicate auto-hides or auto-restores an external duplicate of a managed book
// without overriding manual hides (dedup_state="") or manual restores (dedup_state="user_kept").
func (d *DB) SetBookAutoHiddenDuplicate(slug string, hidden bool) (bool, error) {
	if hidden {
		res, err := d.sql.Exec(`
			UPDATE books
			SET hidden = 1, dedup_state = 'auto_hidden', updated_at = ?
			WHERE slug = ? AND COALESCE(hidden, 0) = 0 AND COALESCE(dedup_state, '') != 'user_kept'
		`, nowUTC(), slug)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		return n > 0, nil
	}
	res, err := d.sql.Exec(`
		UPDATE books
		SET hidden = 0, dedup_state = '', updated_at = ?
		WHERE slug = ? AND COALESCE(hidden, 0) = 1 AND COALESCE(dedup_state, '') = 'auto_hidden'
	`, nowUTC(), slug)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (d *DB) SetBookEpubSHA256(slug, sha256Hex string) error {
	if slug == "" || sha256Hex == "" {
		return nil
	}
	_, err := d.sql.Exec(`UPDATE books SET epub_sha256 = ? WHERE slug = ? AND COALESCE(epub_sha256, '') = ''`, sha256Hex, slug)
	return err
}

func (d *DB) ClearBookEPUBHashes(slug string) error {
	if slug == "" {
		return nil
	}
	_, err := d.sql.Exec(`UPDATE books SET epub_sha256 = '', epub_md5 = '', epub_partial_md5 = '' WHERE slug = ?`, slug)
	return err
}

func (d *DB) BookHasUserData(slug string) (bool, error) {
	var has int
	err := d.sql.QueryRow(`
		SELECT CASE WHEN
			EXISTS(SELECT 1 FROM progress WHERE book_slug = ?) OR
			EXISTS(SELECT 1 FROM annotations WHERE book_slug = ?)
		THEN 1 ELSE 0 END
	`, slug, slug).Scan(&has)
	return has != 0, err
}

func (d *DB) listBooksWhere(whereClause string) ([]BookRow, error) {
	rows, err := d.sql.Query(`
		SELECT slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn, voice, lang, speed,
			cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
			hidden, COALESCE(dedup_state, ''), missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at
		FROM books
		WHERE ` + whereClause + `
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
		var tagsRaw, chaptersRaw string
		if err := rows.Scan(
			&b.Slug, &b.Title, &b.Subtitle, &b.Author, &b.Series, &b.SeriesIndex, &b.Narrator, &b.AudioSource, &b.Origin, &b.Year, &b.Genre, &b.ISBN,
			&b.Voice, &b.Lang, &b.Speed, &b.CoverPath, &b.EpubSHA256, &b.EpubMD5, &b.EpubPartialMD5,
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
		b.ChaptersMeta = decodeChaptersMeta(chaptersRaw)
		out = append(out, b)
	}
	if trackCounts, err := d.ListBookAudioTrackCounts(); err == nil && len(trackCounts) > 0 {
		for i := range out {
			out[i].HasExternalAudio = trackCounts[out[i].Slug] > 0
		}
	}
	return out, nil
}

func (d *DB) ListHiddenBooks() ([]BookRow, error) {
	return d.listBooksWhere(`COALESCE(hidden, 0) = 1 AND COALESCE(missing, 0) = 0`)
}

func (d *DB) ListMissingBooks() ([]BookRow, error) {
	return d.listBooksWhere(`COALESCE(missing, 0) = 1`)
}

// --- Book Audio Tracks ---

func (d *DB) ReplaceBookAudioTracks(bookSlug string, tracks []BookAudioTrackRow) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM book_audio_tracks WHERE book_slug = ?`, bookSlug); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO book_audio_tracks (
			book_slug, track_id, track_index, source_path, ext, codec, sample_rate, channels,
			bit_rate, duration_ms, timeline_start_ms, timeline_end_ms, chapters_json,
			fast_fingerprint, size_bytes, mtime_ns, needs_transcode
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, t := range tracks {
		if _, err := stmt.Exec(
			bookSlug, t.TrackID, t.TrackIndex, t.SourcePath, t.Ext, t.Codec, t.SampleRate, t.Channels,
			t.BitRate, t.DurationMS, t.TimelineStartMS, t.TimelineEndMS, encodeEmbeddedChapters(t.Chapters),
			t.FastFingerprint, t.SizeBytes, t.MtimeNS, boolToInt(t.NeedsTranscode),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scanBookAudioTrackRow(scanner interface{ Scan(...any) error }) (*BookAudioTrackRow, error) {
	var t BookAudioTrackRow
	var chRaw string
	var trans int
	if err := scanner.Scan(
		&t.BookSlug, &t.TrackID, &t.TrackIndex, &t.SourcePath, &t.Ext, &t.Codec,
		&t.SampleRate, &t.Channels, &t.BitRate, &t.DurationMS, &t.TimelineStartMS, &t.TimelineEndMS,
		&chRaw, &t.FastFingerprint, &t.SizeBytes, &t.MtimeNS, &trans,
	); err != nil {
		return nil, err
	}
	t.Chapters = decodeEmbeddedChapters(chRaw)
	t.NeedsTranscode = trans != 0
	return &t, nil
}

func (d *DB) ListBookAudioTracks(bookSlug string) ([]BookAudioTrackRow, error) {
	rows, err := d.sql.Query(`
		SELECT book_slug, track_id, track_index, source_path, ext, codec, sample_rate, channels,
			bit_rate, duration_ms, timeline_start_ms, timeline_end_ms, chapters_json,
			fast_fingerprint, size_bytes, mtime_ns, needs_transcode
		FROM book_audio_tracks
		WHERE book_slug = ?
		ORDER BY track_index ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookAudioTrackRow{}
	for rows.Next() {
		t, err := scanBookAudioTrackRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, nil
}

// GetBookAudioTrackByFile resolves a virtual track filename (e.g. "t000.mp3" or "t000") for a book.
func (d *DB) GetBookAudioTrackByFile(bookSlug, file string) (*BookAudioTrackRow, error) {
	trackID := file
	if dot := strings.LastIndexByte(file, '.'); dot > 0 {
		trackID = file[:dot]
	}
	row := d.sql.QueryRow(`
		SELECT book_slug, track_id, track_index, source_path, ext, codec, sample_rate, channels,
			bit_rate, duration_ms, timeline_start_ms, timeline_end_ms, chapters_json,
			fast_fingerprint, size_bytes, mtime_ns, needs_transcode
		FROM book_audio_tracks
		WHERE book_slug = ? AND track_id = ?
	`, bookSlug, trackID)
	t, err := scanBookAudioTrackRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return t, err
}

// --- Published Exports ---

func (d *DB) UpsertPublishedExport(e PublishedExportRow) error {
	if e.PublishedAt == "" {
		e.PublishedAt = nowUTC()
	}
	_, err := d.sql.Exec(`
		INSERT INTO published_exports (book_slug, format, dest_path, fast_fingerprint, stale, published_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(book_slug, format) DO UPDATE SET
			dest_path=excluded.dest_path,
			fast_fingerprint=excluded.fast_fingerprint,
			stale=excluded.stale,
			published_at=excluded.published_at
	`, e.BookSlug, e.Format, e.DestPath, e.FastFingerprint, boolToInt(e.Stale), e.PublishedAt)
	return err
}

func (d *DB) GetPublishedExport(bookSlug, format string) (*PublishedExportRow, error) {
	row := d.sql.QueryRow(`
		SELECT book_slug, format, dest_path, fast_fingerprint, stale, published_at
		FROM published_exports WHERE book_slug = ? AND format = ?
	`, bookSlug, format)
	var e PublishedExportRow
	var stale int
	err := row.Scan(&e.BookSlug, &e.Format, &e.DestPath, &e.FastFingerprint, &stale, &e.PublishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.Stale = stale != 0
	return &e, nil
}

func (d *DB) GetPublishedExportByPath(destPath string) (*PublishedExportRow, error) {
	row := d.sql.QueryRow(`
		SELECT book_slug, format, dest_path, fast_fingerprint, stale, published_at
		FROM published_exports WHERE dest_path = ?
	`, destPath)
	var e PublishedExportRow
	var stale int
	err := row.Scan(&e.BookSlug, &e.Format, &e.DestPath, &e.FastFingerprint, &stale, &e.PublishedAt)
	if err == sql.ErrNoRows {
		// Case-insensitive fallback for APFS/SMB volumes (caller/scanner verifies same file if needed).
		row2 := d.sql.QueryRow(`
			SELECT book_slug, format, dest_path, fast_fingerprint, stale, published_at
			FROM published_exports WHERE dest_path = ? COLLATE NOCASE
		`, destPath)
		if err2 := row2.Scan(&e.BookSlug, &e.Format, &e.DestPath, &e.FastFingerprint, &stale, &e.PublishedAt); err2 == nil {
			if stA, errA := os.Stat(destPath); errA == nil {
				if stB, errB := os.Stat(e.DestPath); errB == nil && os.SameFile(stA, stB) {
					e.Stale = stale != 0
					return &e, nil
				}
			}
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.Stale = stale != 0
	return &e, nil
}

func (d *DB) ListPublishedExports(format string) ([]PublishedExportRow, error) {
	var rows *sql.Rows
	var err error
	if format != "" {
		rows, err = d.sql.Query(`
			SELECT book_slug, format, dest_path, fast_fingerprint, stale, published_at
			FROM published_exports WHERE format = ?
		`, format)
	} else {
		rows, err = d.sql.Query(`
			SELECT book_slug, format, dest_path, fast_fingerprint, stale, published_at
			FROM published_exports
		`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublishedExportRow{}
	for rows.Next() {
		var e PublishedExportRow
		var stale int
		if err := rows.Scan(&e.BookSlug, &e.Format, &e.DestPath, &e.FastFingerprint, &stale, &e.PublishedAt); err != nil {
			return nil, err
		}
		e.Stale = stale != 0
		out = append(out, e)
	}
	return out, nil
}

func (d *DB) MarkPublishedExportStale(bookSlug, format string, stale bool) error {
	_, err := d.sql.Exec(`UPDATE published_exports SET stale = ? WHERE book_slug = ? AND format = ?`, boolToInt(stale), bookSlug, format)
	return err
}

func (d *DB) DeletePublishedExport(bookSlug, format string) error {
	_, err := d.sql.Exec(`DELETE FROM published_exports WHERE book_slug = ? AND format = ?`, bookSlug, format)
	return err
}

// --- App Settings ---

func (d *DB) GetAppSetting(key string) (string, bool, error) {
	var val string
	err := d.sql.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (d *DB) SetAppSetting(key, value string) error {
	_, err := d.sql.Exec(`
		INSERT INTO app_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
	`, key, value, nowUTC())
	return err
}

// --- Match Suggestions ---

func (d *DB) UpsertMatchSuggestion(m MatchSuggestionRow) error {
	now := nowUTC()
	if m.CreatedAt == "" {
		m.CreatedAt = now
	}
	if m.UpdatedAt == "" {
		m.UpdatedAt = now
	}
	if m.Status == "" {
		m.Status = "pending"
	}
	_, err := d.sql.Exec(`
		INSERT INTO match_suggestions (id, epub_slug, audio_slug, score, reason, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(epub_slug, audio_slug) DO UPDATE SET
			score=excluded.score,
			reason=excluded.reason,
			status=CASE WHEN match_suggestions.status = 'rejected' THEN 'rejected' ELSE excluded.status END,
			updated_at=excluded.updated_at
	`, m.ID, m.EPUBSlug, m.AudioSlug, m.Score, m.Reason, m.Status, m.CreatedAt, m.UpdatedAt)
	return err
}

func (d *DB) IsMatchRejected(epubSlug, audioSlug string) (bool, error) {
	var st string
	err := d.sql.QueryRow(`SELECT status FROM match_suggestions WHERE epub_slug = ? AND audio_slug = ?`, epubSlug, audioSlug).Scan(&st)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return st == "rejected", nil
}

func (d *DB) GetMatchSuggestion(id string) (*MatchSuggestionRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, epub_slug, audio_slug, score, reason, status, created_at, updated_at
		FROM match_suggestions WHERE id = ?
	`, id)
	var m MatchSuggestionRow
	err := row.Scan(&m.ID, &m.EPUBSlug, &m.AudioSlug, &m.Score, &m.Reason, &m.Status, &m.CreatedAt, &m.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (d *DB) ListMatchSuggestions(status, slug string) ([]MatchSuggestionRow, error) {
	var where []string
	var args []any
	if status != "" {
		where = append(where, "status = ?")
		args = append(args, status)
	}
	if slug != "" {
		where = append(where, "(epub_slug = ? OR audio_slug = ?)")
		args = append(args, slug, slug)
	}
	q := `SELECT id, epub_slug, audio_slug, score, reason, status, created_at, updated_at FROM match_suggestions`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY score DESC, updated_at DESC"
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MatchSuggestionRow{}
	for rows.Next() {
		var m MatchSuggestionRow
		if err := rows.Scan(&m.ID, &m.EPUBSlug, &m.AudioSlug, &m.Score, &m.Reason, &m.Status, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (d *DB) UpdateMatchSuggestionStatus(id, status string) error {
	_, err := d.sql.Exec(`UPDATE match_suggestions SET status = ?, updated_at = ? WHERE id = ?`, status, nowUTC(), id)
	return err
}

func (d *DB) ListRejectedMatchPairs() (map[[2]string]bool, error) {
	rows, err := d.sql.Query(`SELECT epub_slug, audio_slug FROM match_suggestions WHERE status = 'rejected'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string]bool{}
	for rows.Next() {
		var e, a string
		if err := rows.Scan(&e, &a); err == nil {
			out[[2]string{e, a}] = true
		}
	}
	return out, nil
}

func (d *DB) GetAcceptedAudioSlugForEPUB(epubSlug string) (string, error) {
	var audioSlug string
	err := d.sql.QueryRow(`
		SELECT audio_slug FROM match_suggestions
		WHERE epub_slug = ? AND status = 'accepted'
		ORDER BY updated_at DESC LIMIT 1
	`, epubSlug).Scan(&audioSlug)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return audioSlug, err
}

func (d *DB) PruneStalePendingMatchSuggestions() error {
	_, err := d.sql.Exec(`
		DELETE FROM match_suggestions
		WHERE status = 'pending' AND (
			NOT EXISTS (SELECT 1 FROM books b WHERE b.slug = match_suggestions.epub_slug AND b.has_epub = 1 AND COALESCE(b.hidden, 0) = 0 AND COALESCE(b.missing, 0) = 0)
			OR NOT EXISTS (SELECT 1 FROM books b WHERE b.slug = match_suggestions.audio_slug AND b.has_epub = 0 AND COALESCE(b.hidden, 0) = 0 AND COALESCE(b.missing, 0) = 0)
			OR EXISTS (SELECT 1 FROM book_sources s WHERE s.book_slug = match_suggestions.epub_slug AND s.media_kind = 'audiobook')
		)
	`)
	return err
}

func (d *DB) ListBookAudioTrackCounts() (map[string]int, error) {
	rows, err := d.sql.Query(`SELECT book_slug, COUNT(*) FROM book_audio_tracks GROUP BY book_slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var slug string
		var cnt int
		if err := rows.Scan(&slug, &cnt); err == nil {
			out[slug] = cnt
		}
	}
	return out, nil
}

// MergeExternalAudioIntoEPUB atomically merges a standalone external audiobook into an EPUB book,
// transferring its audiobook book_source and book_audio_tracks onto epubSlug and removing the redundant audio-only row.
func (d *DB) MergeExternalAudioIntoEPUB(epubSlug, audioSlug string, manualLink bool, suggestionID string, score float64, reason string) error {
	if epubSlug == "" || audioSlug == "" || epubSlug == audioSlug {
		return fmt.Errorf("invalid merge slugs (%q, %q)", epubSlug, audioSlug)
	}
	now := nowUTC()
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var epHasEPUB int
	var epNarrator, epCover, epSeries string
	var epSeriesIdx float64
	var epYear int
	var epTotalDur int64
	if err := tx.QueryRow(`
		SELECT has_epub, narrator, cover_path, series, series_index, year, total_duration_ms
		FROM books WHERE slug = ?
	`, epubSlug).Scan(&epHasEPUB, &epNarrator, &epCover, &epSeries, &epSeriesIdx, &epYear, &epTotalDur); err != nil {
		return fmt.Errorf("epub book %q not found: %w", epubSlug, err)
	}
	if epHasEPUB == 0 {
		return fmt.Errorf("book %q does not have an EPUB", epubSlug)
	}

	var auHasEPUB int
	var auOrigin, auNarrator, auCover, auSeries string
	var auSeriesIdx float64
	var auYear int
	var auTotalDur int64
	if err := tx.QueryRow(`
		SELECT has_epub, COALESCE(origin, 'managed'), narrator, cover_path, series, series_index, year, total_duration_ms
		FROM books WHERE slug = ?
	`, audioSlug).Scan(&auHasEPUB, &auOrigin, &auNarrator, &auCover, &auSeries, &auSeriesIdx, &auYear, &auTotalDur); err != nil {
		return fmt.Errorf("audiobook %q not found: %w", audioSlug, err)
	}
	if auHasEPUB != 0 {
		return fmt.Errorf("book %q already has an EPUB", audioSlug)
	}
	if auOrigin != "external" {
		return fmt.Errorf("book %q is not an external audiobook", audioSlug)
	}

	var existingAudioSrc int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM book_sources WHERE book_slug = ? AND media_kind = 'audiobook'`, epubSlug).Scan(&existingAudioSrc); err != nil {
		return err
	}
	if existingAudioSrc > 0 {
		return fmt.Errorf("book %q already has a linked external audiobook; unlink it first", epubSlug)
	}

	var trackCnt int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM book_audio_tracks WHERE book_slug = ?`, audioSlug).Scan(&trackCnt); err != nil {
		return err
	}
	if trackCnt == 0 {
		return fmt.Errorf("audiobook %q has no external audio tracks", audioSlug)
	}

	// Move audiobook source and tracks onto epubSlug.
	if _, err := tx.Exec(`
		UPDATE book_sources
		SET book_slug = ?, manual_link = CASE WHEN ? = 1 THEN 1 ELSE manual_link END
		WHERE book_slug = ? AND media_kind = 'audiobook'
	`, epubSlug, boolToInt(manualLink), audioSlug); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM book_audio_tracks WHERE book_slug = ?`, epubSlug); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE book_audio_tracks SET book_slug = ? WHERE book_slug = ?`, epubSlug, audioSlug); err != nil {
		return err
	}

	// Merge missing metadata onto epubSlug and switch audio_source to 'imported' (ready to sync; has_alignment stays 0).
	if epNarrator == "" {
		epNarrator = auNarrator
	}
	if epCover == "" {
		epCover = auCover
	}
	if epSeries == "" && auSeries != "" {
		epSeries = auSeries
		epSeriesIdx = auSeriesIdx
	}
	if epYear == 0 && auYear > 0 {
		epYear = auYear
	}
	if epTotalDur == 0 && auTotalDur > 0 {
		epTotalDur = auTotalDur
	}
	if _, err := tx.Exec(`
		UPDATE books
		SET audio_source = 'imported',
			narrator = ?,
			cover_path = ?,
			series = ?,
			series_index = ?,
			year = ?,
			has_alignment = 0,
			rendered_chapters = 0,
			total_duration_ms = ?,
			updated_at = ?
		WHERE slug = ?
	`, epNarrator, epCover, epSeries, epSeriesIdx, epYear, epTotalDur, now, epubSlug); err != nil {
		return err
	}

	// Preserve any user progress from the audio-only book if they had none on the EPUB book.
	_, _ = tx.Exec(`
		INSERT OR IGNORE INTO progress (user_id, book_slug, chapter_file, sentence_id, position_ms, percentage, external_progress, device, updated_at, finished_at)
		SELECT user_id, ?, chapter_file, sentence_id, position_ms, percentage, external_progress, device, updated_at, finished_at
		FROM progress WHERE book_slug = ?
	`, epubSlug, audioSlug)
	// Repoint any fulfilled book requests referencing the merged audio-only slug so links stay valid.
	_, _ = tx.Exec(`UPDATE book_requests SET book_slug = ?, updated_at = ? WHERE book_slug = ?`, epubSlug, now, audioSlug)

	// Record accepted suggestion & clear competing pending suggestions.
	if suggestionID == "" {
		suggestionID = "match-" + uuid.NewString()[:12]
	}
	if _, err := tx.Exec(`
		INSERT INTO match_suggestions (id, epub_slug, audio_slug, score, reason, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'accepted', ?, ?)
		ON CONFLICT(epub_slug, audio_slug) DO UPDATE SET
			score = excluded.score,
			reason = excluded.reason,
			status = 'accepted',
			updated_at = excluded.updated_at
	`, suggestionID, epubSlug, audioSlug, score, reason, now, now); err != nil {
		return err
	}
	_, _ = tx.Exec(`
		DELETE FROM match_suggestions
		WHERE status = 'pending' AND (epub_slug = ? OR audio_slug = ? OR epub_slug = ? OR audio_slug = ?)
	`, epubSlug, epubSlug, audioSlug, audioSlug)

	// Preserve any series links & collection memberships from the audio-only book onto the EPUB book.
	if epSeries != "" {
		_ = syncBookPrimarySeriesTx(tx, epubSlug, epSeries, epSeriesIdx, "", "scan", false)
	}
	_, _ = tx.Exec(`
		INSERT OR IGNORE INTO collection_items (collection_id, item_type, item_id, position, added_at)
		SELECT collection_id, 'book', ?, position, added_at FROM collection_items
		WHERE item_type = 'book' AND item_id = ?
	`, epubSlug, audioSlug)

	// Delete redundant standalone audio book row and its per-book tables, plus any stale TTS published_exports on epubSlug.
	_, _ = tx.Exec(`DELETE FROM published_exports WHERE book_slug = ?`, epubSlug)
	for _, q := range []string{
		`DELETE FROM books WHERE slug = ?`,
		`DELETE FROM progress WHERE book_slug = ?`,
		`DELETE FROM annotations WHERE book_slug = ?`,
		`DELETE FROM prep_proposals WHERE book_slug = ?`,
		`DELETE FROM user_kobo_books WHERE book_slug = ?`,
		`DELETE FROM jobs WHERE book_slug = ?`,
		`DELETE FROM published_exports WHERE book_slug = ?`,
		`DELETE FROM book_series WHERE book_slug = ?`,
		`DELETE FROM book_authors WHERE book_slug = ?`,
		`DELETE FROM collection_items WHERE item_type = 'book' AND item_id = ?`,
	} {
		_, _ = tx.Exec(q, audioSlug)
	}
	pruneEmptyAutoSeriesTx(tx)
	pruneEmptyAuthorsTx(tx)

	return tx.Commit()
}

// UnlinkExternalAudioFromEPUB atomically splits a linked external audiobook off epubSlug into a
// standalone external audio-only book (newAudioSlug) and permanently rejects the pair in match_suggestions.
func (d *DB) UnlinkExternalAudioFromEPUB(epubSlug, newAudioSlug string, audioRow BookRow, rejectionID string) error {
	if epubSlug == "" || newAudioSlug == "" || epubSlug == newAudioSlug {
		return fmt.Errorf("invalid unlink slugs (%q, %q)", epubSlug, newAudioSlug)
	}
	now := nowUTC()
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var audioSrcCnt int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM book_sources WHERE book_slug = ? AND media_kind = 'audiobook'`, epubSlug).Scan(&audioSrcCnt); err != nil {
		return err
	}
	if audioSrcCnt == 0 {
		return fmt.Errorf("book %q has no linked external audiobook", epubSlug)
	}
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM books WHERE slug = ?`, newAudioSlug).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return fmt.Errorf("target audiobook slug %q already exists", newAudioSlug)
	}

	audioRow.Slug = newAudioSlug
	audioRow.Origin = "external"
	audioRow.HasEPUB = false
	audioRow.EpubExtracted = false
	audioRow.AudioSource = "imported"
	if audioRow.AddedAt == "" {
		audioRow.AddedAt = now
	}
	audioRow.UpdatedAt = now
	if _, err := tx.Exec(`
		INSERT INTO books (
			slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn, voice, lang, speed,
			cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
			hidden, missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		audioRow.Slug, audioRow.Title, audioRow.Subtitle, audioRow.Author, audioRow.Series, audioRow.SeriesIndex, audioRow.Narrator, audioRow.AudioSource, audioRow.Origin, audioRow.Year, audioRow.Genre, audioRow.ISBN, audioRow.Voice, audioRow.Lang, audioRow.Speed,
		audioRow.CoverPath, audioRow.EpubSHA256, audioRow.EpubMD5, audioRow.EpubPartialMD5, 0, 0, 0, 0, boolToInt(audioRow.HasAlignment), 0, 0,
		0, 0, audioRow.ChapterCount, audioRow.RenderedChapters, audioRow.TotalDurationMS, 0,
		encodeTags(audioRow.Tags), encodeChaptersMeta(audioRow.ChaptersMeta), audioRow.AddedAt, audioRow.UpdatedAt,
	); err != nil {
		return err
	}

	if _, err := tx.Exec(`UPDATE book_sources SET book_slug = ?, manual_link = 0 WHERE book_slug = ? AND media_kind = 'audiobook'`, newAudioSlug, epubSlug); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE book_audio_tracks SET book_slug = ? WHERE book_slug = ?`, newAudioSlug, epubSlug); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE books
		SET audio_source = 'tts', narrator = '', has_alignment = 0, rendered_chapters = 0, total_duration_ms = 0, updated_at = ?
		WHERE slug = ?
	`, now, epubSlug); err != nil {
		return err
	}

	// Mark any previous accepted match for this EPUB as rejected and record permanent rejection for (epubSlug, newAudioSlug).
	_, _ = tx.Exec(`UPDATE match_suggestions SET status = 'rejected', reason = 'Unlinked by admin', updated_at = ? WHERE epub_slug = ? AND status = 'accepted'`, now, epubSlug)
	if rejectionID == "" {
		rejectionID = "rej-" + uuid.NewString()[:12]
	}
	if _, err := tx.Exec(`
		INSERT INTO match_suggestions (id, epub_slug, audio_slug, score, reason, status, created_at, updated_at)
		VALUES (?, ?, ?, 0, 'Unlinked by admin', 'rejected', ?, ?)
		ON CONFLICT(epub_slug, audio_slug) DO UPDATE SET
			status = 'rejected',
			reason = 'Unlinked by admin',
			updated_at = excluded.updated_at
	`, rejectionID, epubSlug, newAudioSlug, now, now); err != nil {
		return err
	}
	if err := syncBookAuthorsTx(tx, newAudioSlug, audioRow.Author); err != nil {
		return err
	}
	if audioRow.Series != "" {
		if err := syncBookPrimarySeriesTx(tx, newAudioSlug, audioRow.Series, audioRow.SeriesIndex, "", "scan", false); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// --- Active Job Helpers for Coalescing & Rate Limiting ---

func (d *DB) FindActiveJob(bookSlug, kind string) (*JobRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, book_slug, kind, status, params_json, progress_pct, progress_msg,
			result_json, error, priority, attempts, created_at, started_at, finished_at
		FROM jobs
		WHERE book_slug = ? AND kind = ? AND status IN ('queued', 'running')
		ORDER BY created_at DESC LIMIT 1
	`, bookSlug, kind)
	var j JobRow
	var prio int
	err := row.Scan(
		&j.ID, &j.BookSlug, &j.Kind, &j.Status, &j.ParamsJSON, &j.ProgressPct, &j.ProgressMsg,
		&j.ResultJSON, &j.Error, &prio, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.Priority = prio != 0
	return &j, nil
}

func (d *DB) CountActiveJobsByKind(kind string) (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ? AND status IN ('queued', 'running')`, kind).Scan(&n)
	return n, err
}
