package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/varrovox/varrovox/server/internal/model"
)

func generateSyncToken() (string, error) {
	b := make([]byte, 16) // 32 hex chars (128 bits of entropy)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (d *DB) GetUserBySyncToken(token string) (*UserRow, error) {
	token = strings.TrimSpace(token)
	if len(token) < 16 {
		return nil, nil
	}
	u, err := scanUserRow(d.sql.QueryRow(`
		SELECT `+userSelectColumns+`
		FROM users WHERE sync_token = ? AND sync_token != ''
	`, token))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

// EnsureUserSyncToken returns the user's existing sync token or generates and stores one if missing.
// Never auto-creates unknown multi-user accounts (and never escalates a missing user to admin).
func (d *DB) EnsureUserSyncToken(userID string) (string, error) {
	userID = normUserID(userID)
	var tok string
	err := d.sql.QueryRow(`SELECT sync_token FROM users WHERE id = ?`, userID).Scan(&tok)
	if err == sql.ErrNoRows {
		if userID != model.DefaultUserID {
			return "", fmt.Errorf("user %q not found", userID)
		}
		if _, err := d.EnsureUser(userID, "Local Admin", "reader", nil, false); err != nil {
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
		if userID != model.DefaultUserID {
			return "", fmt.Errorf("user %q not found", userID)
		}
		if _, err := d.EnsureUser(userID, "Local Admin", "reader", nil, false); err != nil {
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
		SELECT `+bookSelectColumns+`
		FROM books
		WHERE COALESCE(hidden, 0) = 0 AND COALESCE(missing, 0) = 0
		  AND (lower(epub_partial_md5) = ? OR lower(epub_md5) = ? OR lower(epub_sha256) = ? OR lower(slug) = ?)
		LIMIT 1
	`, hash, hash, hash, hash)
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

type KoboBookState struct {
	Removed   bool
	UpdatedAt string
}

func (d *DB) SetKoboBook(userID, bookSlug string, enabled bool) error {
	userID = normUserID(userID)
	now := nowUTCNano()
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
