package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const MaxPendingRequestsPerUser = 50

var ErrTooManyPendingRequests = errors.New("too many pending book requests")

type GutenbergEntry = model.GutenbergEntry
type BookRequestRow = model.BookRequestRow

func (d *DB) CreateOrGetBookRequest(r BookRequestRow) (*BookRequestRow, bool, error) {
	r.UserID = normUserID(r.UserID)
	r.Title = textnorm.TruncateRunes(strings.TrimSpace(r.Title), 300)
	r.Author = textnorm.TruncateRunes(strings.TrimSpace(r.Author), 200)
	r.ISBN = textnorm.NormalizeISBN(r.ISBN)
	r.OLWorkID = textnorm.ParseOLWorkID(r.OLWorkID)
	r.Note = textnorm.TruncateRunes(strings.TrimSpace(r.Note), 280)
	if r.GutenbergID < 0 || r.GutenbergID >= 10_000_000 {
		r.GutenbergID = 0
	}
	if r.Year < 0 || r.Year > 2200 {
		r.Year = 0
	}
	r.NormKey = textnorm.NormalizeBookMatchKey(r.Title, r.Author)
	if r.Status == "" {
		r.Status = "pending"
	}
	now := nowUTC()
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	r.UpdatedAt = now

	tx, err := d.sql.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	row := tx.QueryRow(`
		SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		FROM book_requests
		WHERE user_id = ? AND status = 'pending' AND (
			(? != '' AND ol_work_id = ?) OR
			(? > 0 AND gutenberg_id = ?) OR
			(? != '' AND norm_key = ?)
		)
		LIMIT 1
	`, r.UserID, r.OLWorkID, r.OLWorkID, r.GutenbergID, r.GutenbergID, r.NormKey, r.NormKey)
	if existing, scanErr := scanBookRequest(row); scanErr == nil {
		if r.Note != "" && r.Note != existing.Note {
			if _, err := tx.Exec(`UPDATE book_requests SET note = ?, updated_at = ? WHERE id = ?`, r.Note, now, existing.ID); err != nil {
				return nil, false, err
			}
			existing.Note = r.Note
			existing.UpdatedAt = now
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		return &existing, false, nil
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, false, scanErr
	}

	var pendingCount int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM book_requests WHERE user_id = ? AND status = 'pending'`, r.UserID).Scan(&pendingCount); err != nil {
		return nil, false, err
	}
	if pendingCount >= MaxPendingRequestsPerUser {
		return nil, false, fmt.Errorf("%w (limit %d)", ErrTooManyPendingRequests, MaxPendingRequestsPerUser)
	}

	if _, err := tx.Exec(`
		INSERT INTO book_requests (
			id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, r.ID, r.UserID, r.UserName, r.Title, r.Author, r.Year, r.ISBN, r.OLWorkID,
		r.GutenbergID, r.CoverURL, r.Note, r.Status, r.BookSlug, r.NormKey, r.CreatedAt, r.UpdatedAt); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &r, true, nil
}

func scanBookRequest(scanner interface{ Scan(...any) error }) (BookRequestRow, error) {
	var r BookRequestRow
	err := scanner.Scan(
		&r.ID, &r.UserID, &r.UserName, &r.Title, &r.Author, &r.Year, &r.ISBN, &r.OLWorkID,
		&r.GutenbergID, &r.CoverURL, &r.Note, &r.Status, &r.BookSlug, &r.NormKey, &r.CreatedAt, &r.UpdatedAt,
	)
	return r, err
}

func (d *DB) GetBookRequest(id string) (*BookRequestRow, error) {
	row := d.sql.QueryRow(`
		SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		FROM book_requests WHERE id = ?
	`, id)
	r, err := scanBookRequest(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (d *DB) ListBookRequests(userID string, isAdmin bool) ([]BookRequestRow, error) {
	var rows *sql.Rows
	var err error
	if isAdmin {
		rows, err = d.sql.Query(`
			SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
				gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
			FROM book_requests
			ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'fulfilled' THEN 1 ELSE 2 END ASC, created_at DESC
			LIMIT 200
		`)
	} else {
		rows, err = d.sql.Query(`
			SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
				gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
			FROM book_requests
			WHERE user_id = ?
			ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'fulfilled' THEN 1 ELSE 2 END ASC, created_at DESC
			LIMIT 100
		`, normUserID(userID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRequestRow{}
	for rows.Next() {
		r, err := scanBookRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) ListPendingBookRequests() ([]BookRequestRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, user_id, user_name, title, author, year, isbn, ol_work_id,
			gutenberg_id, cover_url, note, status, book_slug, norm_key, created_at, updated_at
		FROM book_requests
		WHERE status = 'pending'
		ORDER BY created_at DESC
		LIMIT 500
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookRequestRow{}
	for rows.Next() {
		r, err := scanBookRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) CountPendingBookRequests() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM book_requests WHERE status = 'pending'`).Scan(&n)
	return n, err
}

func (d *DB) UpdateBookRequestStatus(id, status, bookSlug string) (*BookRequestRow, error) {
	switch status {
	case "pending", "fulfilled", "dismissed":
	default:
		return nil, fmt.Errorf("invalid request status %q", status)
	}
	now := nowUTC()
	var res sql.Result
	var err error
	if status == "fulfilled" {
		res, err = d.sql.Exec(`
			UPDATE book_requests SET status = ?, book_slug = CASE WHEN ? != '' THEN ? ELSE book_slug END, updated_at = ?
			WHERE id = ?
		`, status, bookSlug, bookSlug, now, id)
	} else {
		// Clear stale book_slug when returning to pending or dismissing
		res, err = d.sql.Exec(`
			UPDATE book_requests SET status = ?, book_slug = '', updated_at = ?
			WHERE id = ?
		`, status, now, id)
	}
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, nil
	}
	return d.GetBookRequest(id)
}

func (d *DB) DeleteBookRequest(id, userID string, isAdmin bool) (bool, error) {
	var res sql.Result
	var err error
	if isAdmin {
		res, err = d.sql.Exec(`DELETE FROM book_requests WHERE id = ?`, id)
	} else {
		res, err = d.sql.Exec(`DELETE FROM book_requests WHERE id = ? AND user_id = ?`, id, normUserID(userID))
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// FulfillMatchingBookRequests marks pending requests fulfilled when a matching book is
// accessible to the requesting user, returning the deduplicated list of affected user IDs.
func (d *DB) FulfillMatchingBookRequests(slug, title, author, isbn string, bookTags []string, gutenbergID int, explicitRequestID string) ([]string, error) {
	if slug == "" {
		return nil, nil
	}
	normKey := textnorm.NormalizeBookMatchKey(title, author)
	normTitle := textnorm.NormalizeTitle(title)
	if len(normTitle) < 6 {
		// Avoid false-positive authorless fulfillment on short/generic titles like "It" or "Home"
		normTitle = ""
	}
	normISBN := textnorm.NormalizeISBN(isbn)
	if explicitRequestID == "" && gutenbergID <= 0 && normKey == "" && normISBN == "" && normTitle == "" {
		return nil, nil
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
		SELECT r.id, r.user_id, COALESCE(u.role, 'reader'), COALESCE(u.allowed_tags_json, '[]')
		FROM book_requests r
		LEFT JOIN users u ON u.id = r.user_id
		WHERE r.status = 'pending' AND (
			(? != '' AND r.id = ?) OR
			(? > 0 AND r.gutenberg_id = ?) OR
			(? != '' AND r.norm_key = ?) OR
			(? != '' AND r.isbn = ?) OR
			(? != '' AND r.author = '' AND r.norm_key = ?)
		)
	`, explicitRequestID, explicitRequestID, gutenbergID, gutenbergID, normKey, normKey, normISBN, normISBN, normTitle, normTitle)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		id     string
		userID string
	}
	var toFulfill []candidate
	for rows.Next() {
		var id, uid, role, tagsRaw string
		if err := rows.Scan(&id, &uid, &role, &tagsRaw); err != nil {
			rows.Close()
			return nil, err
		}
		allowed := decodeStringSlice(tagsRaw)
		if !model.CanAccessTags(role == "admin", allowed, bookTags) {
			// Do not leak a restricted book's slug or give the reader a 403 link before the book is tagged for their shelf.
			continue
		}
		toFulfill = append(toFulfill, candidate{id: id, userID: uid})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(toFulfill) == 0 {
		return nil, nil
	}

	now := nowUTC()
	seenUsers := map[string]bool{}
	affectedUsers := make([]string, 0, len(toFulfill))
	for _, c := range toFulfill {
		if _, err := tx.Exec(`
			UPDATE book_requests SET status = 'fulfilled', book_slug = ?, updated_at = ?
			WHERE id = ? AND status = 'pending'
		`, slug, now, c.id); err != nil {
			return nil, err
		}
		if !seenUsers[c.userID] {
			seenUsers[c.userID] = true
			affectedUsers = append(affectedUsers, c.userID)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return affectedUsers, nil
}
