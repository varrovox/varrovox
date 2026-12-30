package db

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const seriesSelectColumns = `id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at`

func scanSeriesRow(sc rowScanner) (*SeriesRow, error) {
	var s SeriesRow
	var auto int
	if err := sc.Scan(&s.ID, &s.Slug, &s.Name, &s.SortName, &s.NormKey, &s.Description, &s.CoverPath, &auto, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, err
	}
	s.AutoCreated = auto != 0
	return &s, nil
}

func ensureSeriesTx(tx *sql.Tx, name string, autoCreated bool) (*SeriesRow, error) {
	name = textnorm.CleanWhitespace(name)
	normKey := textnorm.NormalizeSeriesKey(name)
	if name == "" || normKey == "" {
		return nil, nil
	}
	s, err := scanSeriesRow(tx.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE norm_key = ?`, normKey))
	if err == nil {
		return s, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	now := nowUTC()
	created := SeriesRow{
		ID:          "ser-" + uuid.NewString()[:12],
		Slug:        allocUniqueSlugTx(tx, "series", textnorm.OrgSlug(name), ""),
		Name:        name,
		SortName:    textnorm.SeriesSortName(name),
		NormKey:     normKey,
		AutoCreated: autoCreated,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if _, err := tx.Exec(`
		INSERT INTO series (id, slug, name, sort_name, norm_key, description, cover_path, auto_created, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '', '', ?, ?, ?)
	`, created.ID, created.Slug, created.Name, created.SortName, created.NormKey, boolToInt(created.AutoCreated), created.CreatedAt, created.UpdatedAt); err != nil {
		return nil, err
	}
	return &created, nil
}

func syncBookPrimarySeriesTx(tx *sql.Tx, bookSlug, seriesName string, sequence float64, seqLabel, source string, clearPrimary bool) error {
	seriesName = textnorm.CleanWhitespace(seriesName)
	if seriesName == "" {
		if !clearPrimary {
			return nil
		}
		if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND is_primary = 1`, bookSlug); err != nil {
			return err
		}
		var nextID, nextName string
		var nextSeq float64
		err := tx.QueryRow(`
			SELECT bs.series_id, s.name, bs.sequence
			FROM book_series bs JOIN series s ON s.id = bs.series_id
			WHERE bs.book_slug = ?
			ORDER BY bs.rowid ASC LIMIT 1
		`, bookSlug).Scan(&nextID, &nextName, &nextSeq)
		if err == nil && nextID != "" {
			if _, err := tx.Exec(`UPDATE book_series SET is_primary = 1 WHERE book_slug = ? AND series_id = ?`, bookSlug, nextID); err != nil {
				return err
			}
			_, err = tx.Exec(`UPDATE books SET series = ?, series_index = ? WHERE slug = ?`, nextName, nextSeq, bookSlug)
			return err
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		_, err = tx.Exec(`UPDATE books SET series = '', series_index = 0 WHERE slug = ?`, bookSlug)
		return err
	}

	ser, err := ensureSeriesTx(tx, seriesName, source != "manual")
	if err != nil || ser == nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND is_primary = 1 AND series_id != ?`, bookSlug, ser.ID); err != nil {
		return err
	}
	if source == "" {
		source = "scan"
	}
	if _, err := tx.Exec(`
		INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
		VALUES (?, ?, ?, ?, 1, ?)
		ON CONFLICT(book_slug, series_id) DO UPDATE SET
			sequence = excluded.sequence,
			sequence_label = CASE WHEN excluded.sequence_label != '' THEN excluded.sequence_label ELSE book_series.sequence_label END,
			is_primary = 1,
			source = excluded.source
	`, bookSlug, ser.ID, sequence, strings.TrimSpace(seqLabel), source); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE books SET series = ?, series_index = ? WHERE slug = ?`, ser.Name, sequence, bookSlug)
	return err
}

func pruneEmptyAutoSeriesTx(tx *sql.Tx) error {
	_, err := tx.Exec(`
		DELETE FROM series
		WHERE auto_created = 1
		  AND description = ''
		  AND cover_path = ''
		  AND NOT EXISTS (SELECT 1 FROM book_series bs WHERE bs.series_id = series.id)
		  AND NOT EXISTS (SELECT 1 FROM collection_items ci WHERE ci.item_type = 'series' AND ci.item_id = series.id)
	`)
	return err
}

func (d *DB) ListPrimarySeriesSlugs() (map[string]string, error) {
	rows, err := d.sql.Query(`
		SELECT bs.book_slug, s.slug
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		WHERE bs.is_primary = 1
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var bSlug, sSlug string
		if err := rows.Scan(&bSlug, &sSlug); err != nil {
			return nil, err
		}
		out[bSlug] = sSlug
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) ListSeries() ([]SeriesRow, error) {
	rows, err := d.sql.Query(`SELECT ` + seriesSelectColumns + ` FROM series ORDER BY sort_name COLLATE NOCASE ASC, name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesRow{}
	for rows.Next() {
		s, err := scanSeriesRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) GetSeriesBySlug(slug string) (*SeriesRow, error) {
	s, err := scanSeriesRow(d.sql.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE slug = ?`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (d *DB) GetSeriesByID(id string) (*SeriesRow, error) {
	s, err := scanSeriesRow(d.sql.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (d *DB) CreateSeries(name, description string) (*SeriesRow, error) {
	name = textnorm.CleanWhitespace(name)
	normKey := textnorm.NormalizeSeriesKey(name)
	if name == "" || normKey == "" {
		return nil, fmt.Errorf("series name is required")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s, err := ensureSeriesTx(tx, name, false)
	if err != nil {
		return nil, err
	}
	now := nowUTC()
	desc := textnorm.TruncateRunes(strings.TrimSpace(description), 4000)
	sortName := textnorm.SeriesSortName(name)
	if _, err := tx.Exec(`
		UPDATE series SET name = ?, sort_name = ?, description = CASE WHEN ? != '' THEN ? ELSE description END,
		       auto_created = 0, updated_at = ?
		WHERE id = ?
	`, name, sortName, desc, desc, now, s.ID); err != nil {
		return nil, err
	}
	s.Name = name
	s.SortName = sortName
	if desc != "" {
		s.Description = desc
	}
	s.AutoCreated = false
	s.UpdatedAt = now
	return s, tx.Commit()
}

func (d *DB) UpdateSeries(slug string, name, description, coverPath *string) (*SeriesRow, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := scanSeriesRow(tx.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE slug = ?`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	nameChanged := false
	if name != nil {
		v := textnorm.CleanWhitespace(*name)
		if v == "" {
			return nil, fmt.Errorf("series name cannot be empty")
		}
		nk := textnorm.NormalizeSeriesKey(v)
		if nk == "" {
			return nil, fmt.Errorf("invalid series name")
		}
		if err := checkNormKeyConflictTx(tx, "series", "series", nk, cur.ID); err != nil {
			return nil, err
		}
		cur.Name = v
		cur.SortName = textnorm.SeriesSortName(v)
		cur.NormKey = nk
		cur.Slug = allocUniqueSlugTx(tx, "series", textnorm.OrgSlug(v), cur.ID)
		nameChanged = true
	}
	if description != nil {
		cur.Description = textnorm.TruncateRunes(strings.TrimSpace(*description), 4000)
	}
	if coverPath != nil {
		cur.CoverPath = strings.TrimSpace(*coverPath)
	}
	cur.AutoCreated = false
	cur.UpdatedAt = nowUTC()

	if _, err := tx.Exec(`
		UPDATE series SET slug = ?, name = ?, sort_name = ?, norm_key = ?, description = ?, cover_path = ?, auto_created = 0, updated_at = ?
		WHERE id = ?
	`, cur.Slug, cur.Name, cur.SortName, cur.NormKey, cur.Description, cur.CoverPath, cur.UpdatedAt, cur.ID); err != nil {
		return nil, err
	}

	if nameChanged {
		bSlugs, err := queryStringsTx(tx, `SELECT book_slug FROM book_series WHERE series_id = ? AND is_primary = 1`, cur.ID)
		if err != nil {
			return nil, err
		}
		for _, bs := range bSlugs {
			if _, err := tx.Exec(`UPDATE books SET series = ?, updated_at = ? WHERE slug = ?`, cur.Name, cur.UpdatedAt, bs); err != nil {
				return nil, err
			}
			if err := lockBookFieldsTx(tx, bs, []string{"series"}, nil); err != nil {
				return nil, err
			}
		}
	}
	return cur, tx.Commit()
}

func (d *DB) DeleteSeries(slug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id string
	if err := tx.QueryRow(`SELECT id FROM series WHERE slug = ?`, slug).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}

	primaryBooks, err := queryStringsTx(tx, `SELECT book_slug FROM book_series WHERE series_id = ? AND is_primary = 1`, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM book_series WHERE series_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collection_items WHERE item_type = 'series' AND item_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series WHERE id = ?`, id); err != nil {
		return err
	}
	for _, bs := range primaryBooks {
		if err := syncBookPrimarySeriesTx(tx, bs, "", 0, "", "manual", true); err != nil {
			return err
		}
		if err := lockBookFieldsTx(tx, bs, []string{"series"}, nil); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) MergeSeries(targetSlug, sourceSlug string) (*SeriesRow, error) {
	if targetSlug == "" || sourceSlug == "" || targetSlug == sourceSlug {
		return nil, fmt.Errorf("invalid merge slugs")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	target, err := scanSeriesRow(tx.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE slug = ?`, targetSlug))
	if err != nil {
		return nil, fmt.Errorf("target series %q not found", targetSlug)
	}
	source, err := scanSeriesRow(tx.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE slug = ?`, sourceSlug))
	if err != nil {
		return nil, fmt.Errorf("source series %q not found", sourceSlug)
	}

	rows, err := tx.Query(`SELECT book_slug, sequence, sequence_label, is_primary FROM book_series WHERE series_id = ?`, source.ID)
	if err != nil {
		return nil, err
	}
	type linkRow struct {
		bookSlug  string
		seq       float64
		label     string
		isPrimary int
	}
	var links []linkRow
	for rows.Next() {
		var l linkRow
		if err := rows.Scan(&l.bookSlug, &l.seq, &l.label, &l.isPrimary); err != nil {
			rows.Close()
			return nil, err
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	now := nowUTC()
	for _, l := range links {
		if _, err := tx.Exec(`
			INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
			VALUES (?, ?, ?, ?, ?, 'manual')
			ON CONFLICT(book_slug, series_id) DO UPDATE SET
				sequence = CASE WHEN book_series.sequence <= 0 THEN excluded.sequence ELSE book_series.sequence END,
				sequence_label = CASE WHEN book_series.sequence_label = '' THEN excluded.sequence_label ELSE book_series.sequence_label END,
				is_primary = CASE WHEN book_series.is_primary = 1 OR excluded.is_primary = 1 THEN 1 ELSE 0 END,
				source = 'manual'
		`, l.bookSlug, target.ID, l.seq, l.label, l.isPrimary); err != nil {
			return nil, err
		}
		if l.isPrimary != 0 {
			if _, err := tx.Exec(`UPDATE books SET series = ?, updated_at = ? WHERE slug = ?`, target.Name, now, l.bookSlug); err != nil {
				return nil, err
			}
			if err := lockBookFieldsTx(tx, l.bookSlug, []string{"series"}, nil); err != nil {
				return nil, err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM book_series WHERE series_id = ?`, source.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO collection_items (collection_id, item_type, item_id, position, added_at)
		SELECT collection_id, 'series', ?, position, added_at FROM collection_items
		WHERE item_type = 'series' AND item_id = ?
	`, target.ID, source.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM collection_items WHERE item_type = 'series' AND item_id = ?`, source.ID); err != nil {
		return nil, err
	}

	if target.Description == "" && source.Description != "" {
		target.Description = source.Description
	}
	if target.CoverPath == "" && source.CoverPath != "" {
		target.CoverPath = source.CoverPath
	}
	target.AutoCreated = false
	target.UpdatedAt = now
	if _, err := tx.Exec(`UPDATE series SET description = ?, cover_path = ?, auto_created = 0, updated_at = ? WHERE id = ?`,
		target.Description, target.CoverPath, target.UpdatedAt, target.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM series WHERE id = ?`, source.ID); err != nil {
		return nil, err
	}

	return target, tx.Commit()
}

func (d *DB) SetSeriesBooks(seriesSlug string, entries []SeriesBookOrderEntry, replaceAll bool) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	ser, err := scanSeriesRow(tx.QueryRow(`SELECT `+seriesSelectColumns+` FROM series WHERE slug = ?`, seriesSlug))
	if err != nil {
		return fmt.Errorf("series %q not found", seriesSlug)
	}

	now := nowUTC()
	keep := map[string]bool{}
	for _, e := range entries {
		if e.BookSlug == "" {
			continue
		}
		keep[e.BookSlug] = true
		seq := e.Sequence
		if seq < 0 {
			seq = 0
		}
		var otherPrimary int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM book_series WHERE book_slug = ? AND is_primary = 1 AND series_id != ?`, e.BookSlug, ser.ID).Scan(&otherPrimary); err != nil {
			return err
		}
		isPrim := 1
		if otherPrimary > 0 {
			var alreadySecondary int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM book_series WHERE book_slug = ? AND series_id = ? AND is_primary = 0`, e.BookSlug, ser.ID).Scan(&alreadySecondary); err != nil {
				return err
			}
			if alreadySecondary > 0 {
				isPrim = 0
			} else if _, err := tx.Exec(`UPDATE book_series SET is_primary = 0 WHERE book_slug = ? AND series_id != ?`, e.BookSlug, ser.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`
			INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
			VALUES (?, ?, ?, ?, ?, 'manual')
			ON CONFLICT(book_slug, series_id) DO UPDATE SET
				sequence = excluded.sequence,
				sequence_label = excluded.sequence_label,
				is_primary = excluded.is_primary,
				source = 'manual'
		`, e.BookSlug, ser.ID, seq, strings.TrimSpace(e.SequenceLabel), isPrim); err != nil {
			return err
		}
		if isPrim == 1 {
			if _, err := tx.Exec(`UPDATE books SET series = ?, series_index = ?, updated_at = ? WHERE slug = ?`, ser.Name, seq, now, e.BookSlug); err != nil {
				return err
			}
		}
		locks := []string{"series"}
		if e.Year != nil && *e.Year >= 1000 && *e.Year <= 2100 {
			if _, err := tx.Exec(`UPDATE books SET year = ?, updated_at = ? WHERE slug = ?`, *e.Year, now, e.BookSlug); err != nil {
				return err
			}
			locks = append(locks, "year")
		}
		if err := lockBookFieldsTx(tx, e.BookSlug, locks, nil); err != nil {
			return err
		}
	}

	if replaceAll {
		rows, err := tx.Query(`SELECT book_slug, is_primary FROM book_series WHERE series_id = ?`, ser.ID)
		if err != nil {
			return err
		}
		var removedPrimary, removedAll []string
		for rows.Next() {
			var bs string
			var ip int
			if err := rows.Scan(&bs, &ip); err != nil {
				rows.Close()
				return err
			}
			if !keep[bs] {
				removedAll = append(removedAll, bs)
				if ip != 0 {
					removedPrimary = append(removedPrimary, bs)
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, bs := range removedAll {
			if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND series_id = ?`, bs, ser.ID); err != nil {
				return err
			}
			if err := lockBookFieldsTx(tx, bs, []string{"series"}, nil); err != nil {
				return err
			}
		}
		for _, bs := range removedPrimary {
			if err := syncBookPrimarySeriesTx(tx, bs, "", 0, "", "manual", true); err != nil {
				return err
			}
		}
	}

	if _, err := tx.Exec(`UPDATE series SET auto_created = 0, updated_at = ? WHERE id = ?`, now, ser.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) SetBookSeriesMemberships(bookSlug string, inputs []BookSeriesInput) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ?`, bookSlug); err != nil {
		return err
	}

	primaryName := ""
	var primarySeq float64
	hasPrimary := false
	for _, in := range inputs {
		if in.IsPrimary {
			hasPrimary = true
			break
		}
	}

	for i, in := range inputs {
		name := strings.TrimSpace(in.SeriesName)
		if name == "" && in.SeriesSlug != "" {
			_ = tx.QueryRow(`SELECT name FROM series WHERE slug = ?`, in.SeriesSlug).Scan(&name)
		}
		if name == "" {
			continue
		}
		ser, err := ensureSeriesTx(tx, name, false)
		if err != nil || ser == nil {
			return err
		}
		isPrim := in.IsPrimary || (!hasPrimary && i == 0)
		if isPrim && primaryName != "" {
			isPrim = false
		}
		seq := in.Sequence
		if seq < 0 {
			seq = 0
		}
		if _, err := tx.Exec(`
			INSERT INTO book_series (book_slug, series_id, sequence, sequence_label, is_primary, source)
			VALUES (?, ?, ?, ?, ?, 'manual')
			ON CONFLICT(book_slug, series_id) DO UPDATE SET
				sequence = excluded.sequence,
				sequence_label = excluded.sequence_label,
				is_primary = excluded.is_primary,
				source = 'manual'
		`, bookSlug, ser.ID, seq, strings.TrimSpace(in.SequenceLabel), boolToInt(isPrim)); err != nil {
			return err
		}
		if isPrim {
			primaryName = ser.Name
			primarySeq = seq
		}
	}

	if _, err := tx.Exec(`UPDATE books SET series = ?, series_index = ?, updated_at = ? WHERE slug = ?`,
		primaryName, primarySeq, nowUTC(), bookSlug); err != nil {
		return err
	}
	if err := lockBookFieldsTx(tx, bookSlug, []string{"series"}, nil); err != nil {
		return err
	}
	if err := pruneEmptyAutoSeriesTx(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearBookScanSeries removes non-manual (scan-derived) series memberships from a book without
// locking the "series" field, updates books.series/series_index to any remaining manual series
// (or empty), and prunes any auto-created series left empty.
func (d *DB) ClearBookScanSeries(bookSlug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM book_series WHERE book_slug = ? AND source != 'manual'`, bookSlug); err != nil {
		return err
	}
	var primaryName string
	var primarySeq float64
	err = tx.QueryRow(`
		SELECT s.name, bs.sequence
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		WHERE bs.book_slug = ?
		ORDER BY bs.is_primary DESC, s.sort_name COLLATE NOCASE ASC
		LIMIT 1
	`, bookSlug).Scan(&primaryName, &primarySeq)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if _, err := tx.Exec(`UPDATE books SET series = ?, series_index = ?, updated_at = ? WHERE slug = ?`,
		primaryName, primarySeq, nowUTC(), bookSlug); err != nil {
		return err
	}
	if err := pruneEmptyAutoSeriesTx(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func scanBookSeriesLinks(rows *sql.Rows) ([]BookSeriesLink, error) {
	out := []BookSeriesLink{}
	for rows.Next() {
		var l BookSeriesLink
		var ip int
		if err := rows.Scan(&l.BookSlug, &l.SeriesID, &l.SeriesSlug, &l.SeriesName, &l.Sequence, &l.SequenceLabel, &ip, &l.Source); err != nil {
			return nil, err
		}
		l.IsPrimary = ip != 0
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) ListBookSeriesLinksForBook(bookSlug string) ([]BookSeriesLink, error) {
	rows, err := d.sql.Query(`
		SELECT bs.book_slug, bs.series_id, s.slug, s.name, bs.sequence, bs.sequence_label, bs.is_primary, bs.source
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		WHERE bs.book_slug = ?
		ORDER BY bs.is_primary DESC, s.sort_name COLLATE NOCASE ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBookSeriesLinks(rows)
}

func (d *DB) ListAllBookSeriesLinks() ([]BookSeriesLink, error) {
	rows, err := d.sql.Query(`
		SELECT bs.book_slug, bs.series_id, s.slug, s.name, bs.sequence, bs.sequence_label, bs.is_primary, bs.source
		FROM book_series bs
		JOIN series s ON s.id = bs.series_id
		ORDER BY bs.series_id ASC,
		         CASE WHEN bs.sequence > 0 THEN 0 ELSE 1 END ASC,
		         bs.sequence ASC,
		         bs.book_slug ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBookSeriesLinks(rows)
}
