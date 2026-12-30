package db

import (
	"database/sql"
	"math"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
)

func displayNameFallback(displayName, userID string) string {
	if name := strings.TrimSpace(displayName); name != "" {
		return name
	}
	if i := strings.Index(userID, "@"); i > 0 {
		return userID[:i]
	}
	return userID
}

func resolveProgressPercent(b BookRow, chapterFile, sentenceID string, positionMS int64, storedPct float64, updatedAt, finishedAt string) (int, int, string) {
	ps := buildProgressSummary(b, chapterFile, sentenceID, positionMS, updatedAt, finishedAt)
	if ps == nil {
		return 0, 0, ""
	}
	pct := ps.Percent
	if pct == 0 && finishedAt == "" && storedPct > 0 {
		pct = int(math.Round(storedPct * 100.0))
		if pct < 1 {
			pct = 1
		}
		if pct > 100 {
			pct = 100
		}
	}
	return pct, ps.ChapterIndex, ps.ChapterTitle
}

// ListAdminRecentActivity returns recent reading/listening progress across users (or for one user
// when userID is non-empty). It reads strictly from `progress` joined with `books` and `users`
// and never queries private highlights or bookmarks.
func (d *DB) ListAdminRecentActivity(userID string, limit int) ([]model.AdminActivityEntry, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}
	var (
		rows *sql.Rows
		err  error
	)
	const baseSelect = `
		SELECT
			p.user_id,
			COALESCE(u.display_name, ''),
			p.book_slug,
			b.title,
			b.subtitle,
			b.series,
			b.author,
			b.cover_path,
			b.updated_at,
			b.chapters_json,
			p.chapter_file,
			p.sentence_id,
			p.position_ms,
			p.percentage,
			COALESCE(p.device, ''),
			COALESCE(p.finished_at, ''),
			p.updated_at
		FROM progress p
		JOIN books b ON b.slug = p.book_slug
		LEFT JOIN users u ON u.id = p.user_id
	`
	uid := strings.ToLower(strings.TrimSpace(userID))
	if uid != "" {
		rows, err = d.sql.Query(baseSelect+` WHERE p.user_id = ? ORDER BY p.updated_at DESC LIMIT ?`, uid, limit)
	} else {
		rows, err = d.sql.Query(baseSelect+` ORDER BY p.updated_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.AdminActivityEntry{}
	for rows.Next() {
		var (
			e            model.AdminActivityEntry
			rawUserName  string
			chaptersJSON string
			sentenceID   string
			storedPct    float64
		)
		if err := rows.Scan(
			&e.UserID,
			&rawUserName,
			&e.BookSlug,
			&e.BookTitle,
			&e.BookSubtitle,
			&e.BookSeries,
			&e.BookAuthor,
			&e.CoverPath,
			&e.BookUpdatedAt,
			&chaptersJSON,
			&e.ChapterFile,
			&sentenceID,
			&e.PositionMS,
			&storedPct,
			&e.Device,
			&e.FinishedAt,
			&e.UpdatedAt,
		); err != nil {
			return nil, err
		}
		e.UserName = displayNameFallback(rawUserName, e.UserID)
		bookMeta := BookRow{ChaptersMeta: decodeChaptersMeta(chaptersJSON)}
		e.Percent, e.ChapterIndex, e.ChapterTitle = resolveProgressPercent(
			bookMeta,
			e.ChapterFile,
			sentenceID,
			e.PositionMS,
			storedPct,
			e.UpdatedAt,
			e.FinishedAt,
		)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAdminPopularBooks returns visible books ordered by distinct household readers and recency.
func (d *DB) ListAdminPopularBooks(limit int) ([]model.AdminPopularBook, error) {
	if limit <= 0 {
		limit = 12
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := d.sql.Query(`
		SELECT
			b.slug,
			b.title,
			b.subtitle,
			b.series,
			b.author,
			b.cover_path,
			b.updated_at,
			SUM(CASE WHEN COALESCE(p.finished_at, '') = '' THEN 1 ELSE 0 END) AS active_readers,
			SUM(CASE WHEN COALESCE(p.finished_at, '') != '' THEN 1 ELSE 0 END) AS finished_readers,
			COUNT(*) AS total_readers,
			MAX(p.updated_at) AS last_activity_at
		FROM progress p
		JOIN books b ON b.slug = p.book_slug
		WHERE b.hidden = 0 AND b.missing = 0
		GROUP BY b.slug
		ORDER BY total_readers DESC, last_activity_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.AdminPopularBook{}
	for rows.Next() {
		var b model.AdminPopularBook
		if err := rows.Scan(
			&b.BookSlug,
			&b.Title,
			&b.Subtitle,
			&b.Series,
			&b.Author,
			&b.CoverPath,
			&b.UpdatedAt,
			&b.ActiveReaders,
			&b.FinishedReaders,
			&b.TotalReaders,
			&b.LastActivityAt,
		); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAdminUserProgressStats returns per-user reading/finished counts from `progress`.
func (d *DB) ListAdminUserProgressStats() (map[string]model.AdminUserProgressStats, error) {
	rows, err := d.sql.Query(`
		SELECT
			p.user_id,
			SUM(CASE WHEN COALESCE(p.finished_at, '') = '' THEN 1 ELSE 0 END) AS in_progress_count,
			SUM(CASE WHEN COALESCE(p.finished_at, '') != '' THEN 1 ELSE 0 END) AS finished_count,
			MAX(p.updated_at) AS last_activity_at
		FROM progress p
		JOIN books b ON b.slug = p.book_slug
		GROUP BY p.user_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]model.AdminUserProgressStats{}
	for rows.Next() {
		var st model.AdminUserProgressStats
		if err := rows.Scan(&st.UserID, &st.InProgress, &st.Finished, &st.LastActivityAt); err != nil {
			return nil, err
		}
		out[st.UserID] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListUnresolvedPronunciationFlags returns open reader pronunciation flags across all books.
// Strictly scoped to kind = 'pronunciation_flag' (never returns private highlights or bookmarks).
func (d *DB) ListUnresolvedPronunciationFlags(limit int) ([]model.AdminPronunciationFlag, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := d.sql.Query(`
		SELECT
			a.id,
			a.book_slug,
			b.title,
			b.subtitle,
			b.series,
			b.chapters_json,
			a.user_id,
			COALESCE(u.display_name, ''),
			a.chapter_file,
			a.sentence_id,
			a.quote_text,
			a.note,
			a.created_at
		FROM annotations a
		JOIN books b ON b.slug = a.book_slug
		LEFT JOIN users u ON u.id = a.user_id
		WHERE a.kind = 'pronunciation_flag' AND a.resolved = 0
		ORDER BY a.created_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.AdminPronunciationFlag{}
	for rows.Next() {
		var (
			f            model.AdminPronunciationFlag
			chaptersJSON string
			rawUserName  string
		)
		if err := rows.Scan(
			&f.ID,
			&f.BookSlug,
			&f.BookTitle,
			&f.BookSubtitle,
			&f.BookSeries,
			&chaptersJSON,
			&f.UserID,
			&rawUserName,
			&f.ChapterFile,
			&f.SentenceID,
			&f.QuoteText,
			&f.Note,
			&f.CreatedAt,
		); err != nil {
			return nil, err
		}
		f.UserName = displayNameFallback(rawUserName, f.UserID)
		for _, ch := range decodeChaptersMeta(chaptersJSON) {
			if ch.File == f.ChapterFile {
				f.ChapterTitle = ch.Title
				break
			}
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CountUnresolvedPronunciationFlags counts open pronunciation flags on existing books.
func (d *DB) CountUnresolvedPronunciationFlags() (int, error) {
	var n int
	err := d.sql.QueryRow(`
		SELECT COUNT(*)
		FROM annotations a
		JOIN books b ON b.slug = a.book_slug
		WHERE a.kind = 'pronunciation_flag' AND a.resolved = 0
	`).Scan(&n)
	return n, err
}

// GetAdminLibraryStats returns aggregate counts across the library for the Admin overview,
// matching the shelf's format classification rules (synced, paired-unsynced, ebook-only, audio-only).
func (d *DB) GetAdminLibraryStats() (model.AdminLibraryStats, error) {
	var st model.AdminLibraryStats
	err := d.sql.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN hidden = 0 AND missing = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN hidden = 0 AND missing = 0 AND has_epub = 1 AND is_legacy = 0 AND (has_alignment = 1 OR rendered_chapters > 0) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN hidden = 0 AND missing = 0 AND has_epub = 1 AND is_legacy = 0 AND has_alignment = 0 AND rendered_chapters = 0 AND EXISTS (SELECT 1 FROM book_audio_tracks t WHERE t.book_slug = books.slug) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN hidden = 0 AND missing = 0 AND has_epub = 1 AND is_legacy = 0 AND has_alignment = 0 AND rendered_chapters = 0 AND NOT EXISTS (SELECT 1 FROM book_audio_tracks t WHERE t.book_slug = books.slug) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN hidden = 0 AND missing = 0 AND (is_legacy = 1 OR has_epub = 0) THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN missing = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN hidden = 1 AND missing = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN hidden = 0 AND missing = 0 THEN total_duration_ms ELSE 0 END), 0)
		FROM books
	`).Scan(
		&st.TotalBooks,
		&st.SyncedBooks,
		&st.ReadyToSyncBooks,
		&st.EbookOnlyBooks,
		&st.AudioOnlyBooks,
		&st.MissingBooks,
		&st.HiddenBooks,
		&st.TotalDurationMS,
	)
	if err != nil {
		return st, err
	}
	_ = d.sql.QueryRow(`SELECT COUNT(*) FROM series`).Scan(&st.SeriesCount)
	_ = d.sql.QueryRow(`SELECT COUNT(*) FROM authors`).Scan(&st.AuthorsCount)
	_ = d.sql.QueryRow(`SELECT COUNT(*) FROM collections WHERE owner_user_id = ''`).Scan(&st.CollectionsCount)
	return st, nil
}
