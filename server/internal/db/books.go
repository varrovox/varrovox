package db

import (
	"database/sql"
	"math"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const bookSelectColumns = `slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn,
	COALESCE(description, ''), COALESCE(locked_fields_json, '[]'), voice, lang, speed,
	cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
	hidden, COALESCE(dedup_state, ''), missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at`

const bookSelectColumnsAliased = `b.slug, b.title, b.subtitle, b.author, b.series, b.series_index, b.narrator, b.audio_source, b.origin, b.year, b.genre, b.isbn,
	COALESCE(b.description, ''), COALESCE(b.locked_fields_json, '[]'), b.voice, b.lang, b.speed,
	b.cover_path, b.epub_sha256, b.epub_md5, b.epub_partial_md5, b.has_epub, b.epub_extracted, b.is_legacy, b.has_scan, b.has_alignment, b.has_m4b, b.has_readaloud,
	b.hidden, COALESCE(b.dedup_state, ''), b.missing, b.chapter_count, b.rendered_chapters, b.total_duration_ms, b.scan_unknowns, b.tags_json, b.chapters_json, b.added_at, b.updated_at`

func scanBookRow(sc rowScanner, extraDest ...any) (BookRow, error) {
	var b BookRow
	var hep, eext, leg, hs, ha, hm, hr, hid, miss int
	var tagsRaw, chaptersRaw, locksRaw string
	dest := make([]any, 0, 39+len(extraDest))
	dest = append(dest,
		&b.Slug, &b.Title, &b.Subtitle, &b.Author, &b.Series, &b.SeriesIndex, &b.Narrator, &b.AudioSource, &b.Origin, &b.Year, &b.Genre, &b.ISBN,
		&b.Description, &locksRaw, &b.Voice, &b.Lang, &b.Speed, &b.CoverPath, &b.EpubSHA256, &b.EpubMD5, &b.EpubPartialMD5,
		&hep, &eext, &leg, &hs, &ha, &hm, &hr, &hid, &b.DedupState, &miss,
		&b.ChapterCount, &b.RenderedChapters, &b.TotalDurationMS, &b.ScanUnknowns,
		&tagsRaw, &chaptersRaw, &b.AddedAt, &b.UpdatedAt,
	)
	dest = append(dest, extraDest...)
	if err := sc.Scan(dest...); err != nil {
		return BookRow{}, err
	}
	if math.IsNaN(b.SeriesIndex) || math.IsInf(b.SeriesIndex, 0) || b.SeriesIndex < 0 {
		b.SeriesIndex = 0
	}
	if math.IsNaN(b.Speed) || math.IsInf(b.Speed, 0) || b.Speed < 0 {
		b.Speed = 0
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
	b.Tags = decodeStringSlice(tagsRaw)
	b.LockedFields = decodeStringSlice(locksRaw)
	b.ChaptersMeta = decodeChaptersMeta(chaptersRaw)
	if b.AddedAt == "" {
		b.AddedAt = b.UpdatedAt
	}
	return b, nil
}

func (d *DB) hydrateBookRows(books []BookRow) {
	if len(books) == 0 {
		return
	}
	if trackCounts, err := d.ListBookAudioTrackCounts(); err == nil && len(trackCounts) > 0 {
		for i := range books {
			books[i].HasExternalAudio = trackCounts[books[i].Slug] > 0
		}
	}
	if seriesSlugs, err := d.ListPrimarySeriesSlugs(); err == nil && len(seriesSlugs) > 0 {
		for i := range books {
			books[i].SeriesSlug = seriesSlugs[books[i].Slug]
		}
	}
}

func (d *DB) hydrateBookRow(b *BookRow) {
	if b == nil {
		return
	}
	var trackCount int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM book_audio_tracks WHERE book_slug = ?`, b.Slug).Scan(&trackCount); err == nil {
		b.HasExternalAudio = trackCount > 0
	}
	_ = d.sql.QueryRow(`
		SELECT s.slug FROM book_series bs JOIN series s ON s.id = bs.series_id
		WHERE bs.book_slug = ? AND bs.is_primary = 1 LIMIT 1
	`, b.Slug).Scan(&b.SeriesSlug)
}

// deleteBookCascadeTx deletes a book row and all per-book relational rows within tx.
// When deleteMatches is true, match_suggestions referencing slug are also removed (callers like
// MergeExternalAudioIntoEPUB preserve accepted/rejected match history while clearing pending ones).
func deleteBookCascadeTx(tx *sql.Tx, slug string, deleteWatchSeen, deleteMatches bool) error {
	queries := []string{
		`DELETE FROM books WHERE slug = ?`,
		`DELETE FROM progress WHERE book_slug = ?`,
		`DELETE FROM annotations WHERE book_slug = ?`,
		`DELETE FROM prep_proposals WHERE book_slug = ?`,
		`DELETE FROM jobs WHERE book_slug = ?`,
		`DELETE FROM book_sources WHERE book_slug = ?`,
		`DELETE FROM book_audio_tracks WHERE book_slug = ?`,
		`DELETE FROM published_exports WHERE book_slug = ?`,
		`DELETE FROM book_series WHERE book_slug = ?`,
		`DELETE FROM book_authors WHERE book_slug = ?`,
		`DELETE FROM collection_items WHERE item_type = 'book' AND item_id = ?`,
	}
	if deleteWatchSeen {
		queries = append(queries, `DELETE FROM watch_seen WHERE book_slug = ?`)
	}
	for _, q := range queries {
		if _, err := tx.Exec(q, slug); err != nil {
			return err
		}
	}
	// Preserve Kobo removal tombstones so devices with an older sync token receive IsRemoved=true.
	if _, err := tx.Exec(`UPDATE user_kobo_books SET removed = 1, updated_at = ? WHERE book_slug = ? AND removed = 0`, nowUTCNano(), slug); err != nil {
		return err
	}
	if deleteMatches {
		if _, err := tx.Exec(`DELETE FROM match_suggestions WHERE epub_slug = ? OR audio_slug = ?`, slug, slug); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) DeleteBookData(slug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteBookCascadeTx(tx, slug, true, true); err != nil {
		return err
	}
	if err := pruneEmptyAutoSeriesTx(tx); err != nil {
		return err
	}
	if err := pruneEmptyAuthorsTx(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) UpsertBook(b BookRow) error {
	if math.IsNaN(b.SeriesIndex) || math.IsInf(b.SeriesIndex, 0) || b.SeriesIndex < 0 {
		b.SeriesIndex = 0
	}
	if math.IsNaN(b.Speed) || math.IsInf(b.Speed, 0) || b.Speed < 0 {
		b.Speed = 0
	}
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
	tagsJSON := encodeNormalizedStringSlice(b.Tags)
	chaptersJSON := encodeChaptersMeta(b.ChaptersMeta)
	desc := textnorm.TruncateRunes(strings.TrimSpace(b.Description), 4000)
	hasLocked := b.LockedFields != nil
	locksJSON := encodeNormalizedStringSlice(b.LockedFields)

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
	existingLocks := decodeStringSlice(existingLocksRaw)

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
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	allManaged, err := queryStringsTx(tx, `SELECT slug FROM books WHERE COALESCE(origin, 'managed') = 'managed'`)
	if err != nil {
		return err
	}
	var removed int
	for _, s := range allManaged {
		if keepSlugs[s] {
			continue
		}
		if err := deleteBookCascadeTx(tx, s, true, true); err != nil {
			return err
		}
		removed++
	}
	if removed > 0 {
		if err := pruneEmptyAutoSeriesTx(tx); err != nil {
			return err
		}
		if err := pruneEmptyAuthorsTx(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) listBooksWhere(whereClause string) ([]BookRow, error) {
	rows, err := d.sql.Query(`SELECT ` + bookSelectColumns + ` FROM books WHERE ` + whereClause + ` ORDER BY title COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRow{}
	for rows.Next() {
		b, err := scanBookRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	d.hydrateBookRows(out)
	return out, nil
}

func (d *DB) ListBooks() ([]BookRow, error) {
	return d.listBooksWhere(`COALESCE(hidden, 0) = 0 AND COALESCE(missing, 0) = 0`)
}

func (d *DB) ListHiddenBooks() ([]BookRow, error) {
	return d.listBooksWhere(`COALESCE(hidden, 0) = 1 AND COALESCE(missing, 0) = 0`)
}

func (d *DB) ListMissingBooks() ([]BookRow, error) {
	return d.listBooksWhere(`COALESCE(missing, 0) = 1`)
}

// ListBooksForUser returns all non-hidden books enriched with the given user's reading/listening progress,
// ordered by most recently read/listened first, then most recently added, then title.
func (d *DB) ListBooksForUser(userID string) ([]BookRow, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT `+bookSelectColumnsAliased+`,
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
		var pChapter, pSentence, pUpdated, pFinished string
		var pPos int64
		b, err := scanBookRow(rows, &pChapter, &pSentence, &pPos, &pUpdated, &pFinished)
		if err != nil {
			return nil, err
		}
		b.Progress = buildProgressSummary(b, pChapter, pSentence, pPos, pUpdated, pFinished)
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	d.hydrateBookRows(out)
	return out, nil
}

func (d *DB) GetBook(slug string) (*BookRow, error) {
	row := d.sql.QueryRow(`SELECT `+bookSelectColumns+` FROM books WHERE slug = ?`, slug)
	b, err := scanBookRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.hydrateBookRow(&b)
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
			return nil, err
		}
		for _, t := range decodeStringSlice(raw) {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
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

// BackfillOrganization idempotently ensures every book has normalized series/author relational links.
func (d *DB) BackfillOrganization() error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type rowSeed struct {
		slug      string
		author    string
		series    string
		seriesIdx float64
	}
	rows, err := tx.Query(`SELECT slug, author, series, series_index FROM books`)
	if err != nil {
		return err
	}
	var seeds []rowSeed
	for rows.Next() {
		var s rowSeed
		if err := rows.Scan(&s.slug, &s.author, &s.series, &s.seriesIdx); err != nil {
			rows.Close()
			return err
		}
		seeds = append(seeds, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	hasSeriesList, err := queryStringsTx(tx, `SELECT DISTINCT book_slug FROM book_series`)
	if err != nil {
		return err
	}
	hasSeries := make(map[string]bool, len(hasSeriesList))
	for _, slug := range hasSeriesList {
		hasSeries[slug] = true
	}
	hasAuthorsList, err := queryStringsTx(tx, `SELECT DISTINCT book_slug FROM book_authors`)
	if err != nil {
		return err
	}
	hasAuthors := make(map[string]bool, len(hasAuthorsList))
	for _, slug := range hasAuthorsList {
		hasAuthors[slug] = true
	}

	for _, b := range seeds {
		if b.series != "" && !hasSeries[b.slug] {
			if err := syncBookPrimarySeriesTx(tx, b.slug, b.series, b.seriesIdx, "", "scan", false); err != nil {
				return err
			}
		}
		if b.author != "" && !hasAuthors[b.slug] {
			if err := syncBookAuthorsTx(tx, b.slug, b.author); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (d *DB) UpdateBookMetadataInDB(slug string, upd BookMetadataUpdate) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var title, subtitle, author, narrator, series, genre, isbn, desc, coverPath, tagsRaw, locksRaw string
	var seriesIdx float64
	var year int
	if err := tx.QueryRow(`
		SELECT title, subtitle, author, narrator, series, series_index, year, genre,
		       COALESCE(isbn, ''), COALESCE(description, ''), COALESCE(cover_path, ''),
		       tags_json, COALESCE(locked_fields_json, '[]')
		FROM books WHERE slug = ?
	`, slug).Scan(&title, &subtitle, &author, &narrator, &series, &seriesIdx, &year, &genre, &isbn, &desc, &coverPath, &tagsRaw, &locksRaw); err != nil {
		return err
	}

	var toLock []string
	authorChanged := false
	seriesChanged := false
	clearSeries := upd.ClearSeries

	if upd.Title != nil {
		if v := strings.TrimSpace(*upd.Title); v != "" {
			title = v
			toLock = append(toLock, "title")
		}
	}
	if upd.Subtitle != nil {
		subtitle = strings.TrimSpace(*upd.Subtitle)
		toLock = append(toLock, "subtitle")
	}
	if upd.Author != nil {
		author = strings.TrimSpace(*upd.Author)
		authorChanged = true
		toLock = append(toLock, "author")
	}
	if upd.Narrator != nil {
		narrator = strings.TrimSpace(*upd.Narrator)
		toLock = append(toLock, "narrator")
	}
	if upd.ClearSeries {
		series = ""
		seriesIdx = 0
		seriesChanged = true
		toLock = append(toLock, "series")
	} else {
		if upd.Series != nil {
			v := strings.TrimSpace(*upd.Series)
			series = v
			seriesChanged = true
			if v == "" {
				seriesIdx = 0
				clearSeries = true
			}
			toLock = append(toLock, "series")
		}
		if upd.SeriesIndex != nil {
			seriesIdx = *upd.SeriesIndex
			if seriesIdx < 0 {
				seriesIdx = 0
			}
			seriesChanged = true
			toLock = append(toLock, "series")
		}
	}
	if upd.Year != nil {
		year = *upd.Year
		toLock = append(toLock, "year")
	}
	if upd.Genre != nil {
		genre = strings.TrimSpace(*upd.Genre)
		toLock = append(toLock, "genre")
	}
	if upd.ISBN != nil {
		isbn = textnorm.NormalizeISBN(*upd.ISBN)
		if isbn == "" {
			isbn = strings.TrimSpace(*upd.ISBN)
		}
		toLock = append(toLock, "isbn")
	}
	if upd.Description != nil {
		desc = textnorm.TruncateRunes(strings.TrimSpace(*upd.Description), 4000)
		toLock = append(toLock, "description")
	}
	if upd.CoverPath != nil {
		coverPath = strings.TrimSpace(*upd.CoverPath)
		toLock = append(toLock, "cover")
	}
	if upd.Tags != nil {
		tagsRaw = encodeNormalizedStringSlice(*upd.Tags)
		toLock = append(toLock, "tags")
	}
	if upd.SkipFieldLocks {
		toLock = nil
	}
	nextLocks := mergeLockedFields(decodeStringSlice(locksRaw), toLock, upd.UnlockFields)

	if _, err := tx.Exec(`
		UPDATE books
		SET title = ?, subtitle = ?, author = ?, narrator = ?, series = ?, series_index = ?,
		    year = ?, genre = ?, isbn = ?, description = ?, cover_path = ?, tags_json = ?,
		    locked_fields_json = ?, updated_at = ?
		WHERE slug = ?
	`, title, subtitle, author, narrator, series, seriesIdx, year, genre, isbn, desc, coverPath, tagsRaw, encodeNormalizedStringSlice(nextLocks), nowUTC(), slug); err != nil {
		return err
	}

	if seriesChanged {
		src := "manual"
		if upd.SkipFieldLocks {
			src = "scan"
		}
		if err := syncBookPrimarySeriesTx(tx, slug, series, seriesIdx, "", src, clearSeries); err != nil {
			return err
		}
	}
	if authorChanged {
		if err := syncBookAuthorsTx(tx, slug, author); err != nil {
			return err
		}
	}
	if err := pruneEmptyAutoSeriesTx(tx); err != nil {
		return err
	}
	if err := pruneEmptyAuthorsTx(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) GetMetadataStats() (model.MetadataStats, error) {
	var st model.MetadataStats
	const missingAuthorExpr = `LOWER(TRIM(COALESCE(author, ''))) IN ('', 'artist', 'author', 'unknown', 'unknown author', 'unknown artist', 'various', 'various authors', 'various artists', 'track', 'none', 'anonymous', 'librivox', 'audiobook', 'audiobooks')`
	err := d.sql.QueryRow(`
		SELECT
			COUNT(*) AS total_books,
			COALESCE(SUM(CASE WHEN COALESCE(cover_path, '') = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN ` + missingAuthorExpr + ` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN (audio_source = 'imported' OR has_epub = 0) AND COALESCE(narrator, '') = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN audio_source = 'imported' OR has_epub = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(year, 0) = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(description, '') = '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN COALESCE(cover_path, '') = '' OR ` + missingAuthorExpr + ` OR COALESCE(year, 0) = 0 OR COALESCE(description, '') = '' OR ((audio_source = 'imported' OR has_epub = 0) AND COALESCE(narrator, '') = '') THEN 1 ELSE 0 END), 0)
		FROM books
		WHERE COALESCE(hidden, 0) = 0 AND COALESCE(missing, 0) = 0
	`).Scan(
		&st.TotalBooks,
		&st.MissingCover,
		&st.MissingAuthor,
		&st.MissingNarrator,
		&st.TotalAudiobooks,
		&st.MissingYear,
		&st.MissingDescription,
		&st.MissingAny,
	)
	return st, err
}

func (d *DB) BulkAddRemoveBookTags(bookSlugs []string, addTags, removeTags []string) (int, error) {
	add := textnorm.NormalizeTags(addTags)
	rem := textnorm.NormalizeTags(removeTags)
	if len(bookSlugs) == 0 || (len(add) == 0 && len(rem) == 0) {
		return 0, nil
	}
	remSet := map[string]bool{}
	for _, r := range rem {
		remSet[r] = true
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := nowUTC()
	updated := 0
	for _, slug := range bookSlugs {
		var rawTags, rawLocks string
		if err := tx.QueryRow(`SELECT tags_json, COALESCE(locked_fields_json, '[]') FROM books WHERE slug = ?`, slug).Scan(&rawTags, &rawLocks); err != nil {
			continue
		}
		cur := decodeStringSlice(rawTags)
		set := map[string]bool{}
		for _, t := range cur {
			if !remSet[t] {
				set[t] = true
			}
		}
		for _, t := range add {
			set[t] = true
		}
		next := make([]string, 0, len(set))
		for t := range set {
			next = append(next, t)
		}
		sort.Strings(next)
		nextLocks := mergeLockedFields(decodeStringSlice(rawLocks), []string{"tags"}, nil)
		if _, err := tx.Exec(`UPDATE books SET tags_json = ?, locked_fields_json = ?, updated_at = ? WHERE slug = ?`,
			encodeNormalizedStringSlice(next), encodeNormalizedStringSlice(nextLocks), now, slug); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, tx.Commit()
}
