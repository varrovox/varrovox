package db

import (
	"database/sql"
	"math"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/model"
)

const upsertProgressSQL = `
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
`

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

// ComputeChapterPercentage computes a 0.0..1.0 reading percentage from a book's chapter metadata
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

// PercentageToChapterPos maps an overall 0.0..1.0 book percentage back to a chapter file and audio position_ms.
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

func buildProgressSummary(b BookRow, chapterFile, sentenceID string, positionMS int64, updatedAt, finishedAt string) *model.BookProgressSummary {
	if updatedAt == "" && finishedAt == "" {
		return nil
	}
	ps := &model.BookProgressSummary{
		ChapterFile: chapterFile,
		SentenceID:  sentenceID,
		PositionMS:  positionMS,
		FinishedAt:  finishedAt,
		UpdatedAt:   updatedAt,
	}
	if ps.UpdatedAt == "" {
		ps.UpdatedAt = finishedAt
	}
	idx := -1
	for i, ch := range b.ChaptersMeta {
		if ch.File == chapterFile {
			idx = i
			ps.ChapterIndex = i + 1
			ps.ChapterTitle = ch.Title
			break
		}
	}
	if finishedAt != "" {
		ps.Percent = 100
		return ps
	}
	if idx >= 0 && len(b.ChaptersMeta) > 0 {
		pct := int(math.Round(ComputeChapterPercentage(&b, chapterFile, positionMS) * 100.0))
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
	_, err := d.sql.Exec(upsertProgressSQL,
		p.UserID, p.BookSlug, p.ChapterFile, p.SentenceID, p.PositionMS, p.Percentage, p.ExternalProgress, p.Device, p.FinishedAt, p.UpdatedAt)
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
	if _, err := tx.Exec(upsertProgressSQL,
		p.UserID, p.BookSlug, p.ChapterFile, p.SentenceID, p.PositionMS, p.Percentage, p.ExternalProgress, p.Device, p.FinishedAt, p.UpdatedAt); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return true, &p, nil
}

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
