package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
)

func generateSyncToken() (string, error) {
	b := make([]byte, 16) // 32 hex chars (128 bits of entropy)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// GetUserBySyncToken looks up a user by their secret per-user sync token.
func (d *DB) GetUserBySyncToken(token string) (*UserRow, error) {
	token = strings.TrimSpace(token)
	if len(token) < 16 {
		return nil, nil
	}
	var u UserRow
	var tagsRaw string
	err := d.sql.QueryRow(`
		SELECT id, display_name, role, allowed_tags_json, sync_token, created_at, last_seen_at
		FROM users WHERE sync_token = ? AND sync_token != ''
	`, token).Scan(&u.ID, &u.DisplayName, &u.Role, &tagsRaw, &u.SyncToken, &u.CreatedAt, &u.LastSeenAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.AllowedTags = decodeTags(tagsRaw)
	return &u, nil
}

// EnsureUserSyncToken returns the user's existing sync token or generates and stores one if missing.
func (d *DB) EnsureUserSyncToken(userID string) (string, error) {
	userID = normUserID(userID)
	var tok string
	err := d.sql.QueryRow(`SELECT sync_token FROM users WHERE id = ?`, userID).Scan(&tok)
	if err == sql.ErrNoRows {
		// Create user row if somehow missing (e.g. local single-user mode)
		if _, err := d.EnsureUser(userID, userID, "admin", nil, false); err != nil {
			return "", err
		}
		tok = ""
	} else if err != nil {
		return "", err
	}
	if tok != "" {
		return tok, nil
	}
	return d.RotateUserSyncToken(userID)
}

// RotateUserSyncToken generates a fresh cryptographically random sync token for the user.
func (d *DB) RotateUserSyncToken(userID string) (string, error) {
	userID = normUserID(userID)
	tok, err := generateSyncToken()
	if err != nil {
		return "", fmt.Errorf("generate sync token: %w", err)
	}
	res, err := d.sql.Exec(`UPDATE users SET sync_token = ? WHERE id = ?`, tok, userID)
	if err != nil {
		return "", err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := d.EnsureUser(userID, userID, "admin", nil, false); err != nil {
			return "", err
		}
		if _, err := d.sql.Exec(`UPDATE users SET sync_token = ? WHERE id = ?`, tok, userID); err != nil {
			return "", err
		}
	}
	return tok, nil
}

// GetBookByHash finds a non-hidden book by KOReader partial MD5, full MD5, SHA256, or slug.
func (d *DB) GetBookByHash(hash string) (*BookRow, error) {
	hash = strings.TrimSpace(strings.ToLower(hash))
	if hash == "" {
		return nil, nil
	}
	row := d.sql.QueryRow(`
		SELECT slug, title, subtitle, author, series, series_index, narrator, audio_source, origin, year, genre, isbn, voice, lang, speed,
			cover_path, epub_sha256, epub_md5, epub_partial_md5, has_epub, epub_extracted, is_legacy, has_scan, has_alignment, has_m4b, has_readaloud,
			hidden, missing, chapter_count, rendered_chapters, total_duration_ms, scan_unknowns, tags_json, chapters_json, added_at, updated_at
		FROM books
		WHERE COALESCE(hidden, 0) = 0 AND COALESCE(missing, 0) = 0
		  AND (lower(epub_partial_md5) = ? OR lower(epub_md5) = ? OR lower(epub_sha256) = ? OR lower(slug) = ?)
		LIMIT 1
	`, hash, hash, hash, hash)
	var b BookRow
	var hep, eext, leg, hs, ha, hm, hr, hid, miss int
	var tagsRaw, chaptersRaw string
	err := row.Scan(
		&b.Slug, &b.Title, &b.Subtitle, &b.Author, &b.Series, &b.SeriesIndex, &b.Narrator, &b.AudioSource, &b.Origin, &b.Year, &b.Genre, &b.ISBN,
		&b.Voice, &b.Lang, &b.Speed, &b.CoverPath, &b.EpubSHA256, &b.EpubMD5, &b.EpubPartialMD5,
		&hep, &eext, &leg, &hs, &ha, &hm, &hr, &hid, &miss,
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
	b.ChaptersMeta = decodeChaptersMeta(chaptersRaw)
	return &b, nil
}

// ProgressToPercentage returns a normalized 0.0..1.0 reading percentage for a book's progress.
func ProgressToPercentage(b *BookRow, p *ProgressRow) float64 {
	if p == nil {
		return 0
	}
	if p.Percentage > 0 && p.Percentage <= 1.0 {
		return p.Percentage
	}
	return ComputeChapterPercentage(b, p.ChapterFile, p.PositionMS)
}

// ComputeChapterPercentage computes a precise 0.0..1.0 reading percentage from a book's chapter metadata
// and a chapter file + audio position_ms, independent of UpdatedAt.
func ComputeChapterPercentage(b *BookRow, chapterFile string, positionMS int64) float64 {
	if b == nil {
		return 0
	}
	chapters := b.ChaptersMeta
	totalChapters := len(chapters)
	if totalChapters == 0 {
		return 0
	}
	idx := -1
	for i, ch := range chapters {
		if ch.File == chapterFile {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0
	}
	allTimed := true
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
	var pct float64
	if allTimed && totalDur > 0 {
		chPos := positionMS
		if chPos < 0 {
			chPos = 0
		}
		if chPos > chapters[idx].DurationMS {
			chPos = chapters[idx].DurationMS
		}
		pct = float64(beforeDur+chPos) / float64(totalDur)
	} else {
		chFrac := 0.0
		if chapters[idx].DurationMS > 0 && positionMS > 0 {
			chFrac = float64(positionMS) / float64(chapters[idx].DurationMS)
			if chFrac > 1.0 {
				chFrac = 1.0
			}
		}
		pct = (float64(idx) + chFrac) / float64(totalChapters)
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	return pct
}

// PercentageToChapterPos maps an overall 0.0..1.0 book percentage back to a Varrovox chapter file and audio position_ms.
func PercentageToChapterPos(b *BookRow, pct float64) (string, int64) {
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	if b == nil || len(b.ChaptersMeta) == 0 {
		return "", 0
	}
	chapters := b.ChaptersMeta
	allTimed := true
	var totalDur int64
	for _, ch := range chapters {
		if ch.DurationMS <= 0 {
			allTimed = false
			break
		}
		totalDur += ch.DurationMS
	}
	if allTimed && totalDur > 0 {
		targetMS := int64(math.Round(pct * float64(totalDur)))
		var acc int64
		for _, ch := range chapters {
			if targetMS <= acc+ch.DurationMS {
				pos := targetMS - acc
				if pos < 0 {
					pos = 0
				}
				return ch.File, pos
			}
			acc += ch.DurationMS
		}
		last := chapters[len(chapters)-1]
		return last.File, last.DurationMS
	}
	// Fallback: uniform chapter spacing
	posF := pct * float64(len(chapters))
	idx := int(math.Floor(posF))
	if idx >= len(chapters) {
		idx = len(chapters) - 1
	}
	if idx < 0 {
		idx = 0
	}
	frac := posF - float64(idx)
	var posMS int64
	if chapters[idx].DurationMS > 0 {
		posMS = int64(math.Round(frac * float64(chapters[idx].DurationMS)))
	}
	return chapters[idx].File, posMS
}

type KoboBookState struct {
	Removed   bool
	UpdatedAt string
}

// SetKoboBook adds or removes a book from a user's selective Kobo sync shelf.
func (d *DB) SetKoboBook(userID, bookSlug string, enabled bool) error {
	userID = normUserID(userID)
	now := nowUTC()
	removed := 0
	if !enabled {
		removed = 1
	}
	_, err := d.sql.Exec(`
		INSERT INTO user_kobo_books (user_id, book_slug, removed, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, book_slug) DO UPDATE SET
			removed=excluded.removed,
			updated_at=excluded.updated_at
	`, userID, bookSlug, removed, now)
	return err
}

// IsKoboBook reports whether a book is currently enabled on the user's Kobo sync shelf.
func (d *DB) IsKoboBook(userID, bookSlug string) (bool, error) {
	userID = normUserID(userID)
	var removed int
	err := d.sql.QueryRow(`
		SELECT removed FROM user_kobo_books WHERE user_id = ? AND book_slug = ?
	`, userID, bookSlug).Scan(&removed)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return removed == 0, nil
}

// ListKoboBooks returns all books the user has ever added/removed from their Kobo sync shelf.
func (d *DB) ListKoboBooks(userID string) (map[string]KoboBookState, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT book_slug, removed, updated_at FROM user_kobo_books WHERE user_id = ?
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]KoboBookState{}
	for rows.Next() {
		var slug, updatedAt string
		var removed int
		if err := rows.Scan(&slug, &removed, &updatedAt); err != nil {
			return nil, err
		}
		out[slug] = KoboBookState{
			Removed:   removed != 0,
			UpdatedAt: updatedAt,
		}
	}
	return out, nil
}
