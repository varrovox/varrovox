package db

import (
	"database/sql"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const userSelectColumns = `id, display_name, role, allowed_tags_json, can_discover, sync_token, created_at, last_seen_at`

func computeCanDiscover(role string, allowedTags []string, override *bool) bool {
	if role == "admin" {
		return true
	}
	if override != nil {
		return *override
	}
	return len(allowedTags) == 0
}

func decodeDiscoverOverride(val int) *bool {
	switch val {
	case 0:
		b := false
		return &b
	case 1:
		b := true
		return &b
	default:
		return nil
	}
}

func encodeDiscoverOverride(role string, override *bool) int {
	if role == "admin" || override == nil {
		return -1
	}
	if *override {
		return 1
	}
	return 0
}

func scanUserRow(sc rowScanner) (*UserRow, error) {
	var u UserRow
	var tagsRaw string
	var canDisc int
	if err := sc.Scan(&u.ID, &u.DisplayName, &u.Role, &tagsRaw, &canDisc, &u.SyncToken, &u.CreatedAt, &u.LastSeenAt); err != nil {
		return nil, err
	}
	u.AllowedTags = decodeStringSlice(tagsRaw)
	u.DiscoverOverride = decodeDiscoverOverride(canDisc)
	u.CanDiscover = computeCanDiscover(u.Role, u.AllowedTags, u.DiscoverOverride)
	return &u, nil
}

func (d *DB) HasAnyAdmin() (bool, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM users WHERE role = 'admin' AND id != 'default'`).Scan(&n)
	return n > 0, err
}

func (d *DB) GetUser(id string) (*UserRow, error) {
	id = normUserID(id)
	u, err := scanUserRow(d.sql.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func (d *DB) EnsureUser(id, defaultName, defaultRole string, defaultTags []string, forceAdmin bool) (*UserRow, error) {
	id = normUserID(id)
	now := nowUTC()
	existing, err := d.GetUser(id)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if forceAdmin && existing.Role != "admin" {
			existing.Role = "admin"
			existing.CanDiscover = true
			existing.DiscoverOverride = nil
			_, _ = d.sql.Exec(`UPDATE users SET role='admin', can_discover=-1, last_seen_at=? WHERE id=?`, now, id)
			existing.LastSeenAt = now
			d.markSeen(id)
		} else if d.shouldTouchSeen(id) {
			_, _ = d.sql.Exec(`UPDATE users SET last_seen_at=? WHERE id=?`, now, id)
			existing.LastSeenAt = now
		}
		return existing, nil
	}
	role := defaultRole
	if role != "admin" {
		role = "reader"
	}
	if forceAdmin {
		role = "admin"
	}
	tags := textnorm.NormalizeTags(defaultTags)
	if role == "admin" {
		tags = []string{}
	}
	u := UserRow{
		ID:          id,
		DisplayName: defaultName,
		Role:        role,
		AllowedTags: tags,
		CanDiscover: computeCanDiscover(role, tags, nil),
		CreatedAt:   now,
		LastSeenAt:  now,
	}
	// INSERT OR IGNORE avoids clobbering concurrent admin UpsertUser calls on first sign-in.
	if _, err := d.sql.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, -1, ?, ?)
		ON CONFLICT(id) DO NOTHING
	`, u.ID, strings.TrimSpace(u.DisplayName), u.Role, encodeNormalizedStringSlice(u.AllowedTags), u.CreatedAt, u.LastSeenAt); err != nil {
		return nil, err
	}
	d.markSeen(id)
	saved, err := d.GetUser(id)
	if err != nil {
		return nil, err
	}
	if saved != nil {
		if forceAdmin && saved.Role != "admin" {
			saved.Role = "admin"
			saved.CanDiscover = true
			saved.DiscoverOverride = nil
			_, _ = d.sql.Exec(`UPDATE users SET role='admin', can_discover=-1, last_seen_at=? WHERE id=?`, now, id)
		}
		return saved, nil
	}
	return &u, nil
}

func (d *DB) shouldTouchSeen(id string) bool {
	d.lastSeenMu.Lock()
	defer d.lastSeenMu.Unlock()
	if d.lastSeen == nil {
		d.lastSeen = map[string]time.Time{}
	}
	now := time.Now()
	if prev, ok := d.lastSeen[id]; ok && now.Sub(prev) < 5*time.Minute {
		return false
	}
	d.lastSeen[id] = now
	return true
}

func (d *DB) markSeen(id string) {
	d.lastSeenMu.Lock()
	defer d.lastSeenMu.Unlock()
	if d.lastSeen == nil {
		d.lastSeen = map[string]time.Time{}
	}
	d.lastSeen[id] = time.Now()
}

func (d *DB) ListUsers() ([]UserRow, error) {
	rows, err := d.sql.Query(`SELECT ` + userSelectColumns + ` FROM users ORDER BY role ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserRow{}
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) UpsertUser(u UserRow) error {
	u.ID = normUserID(u.ID)
	if u.Role != "admin" {
		u.Role = "reader"
	}
	now := nowUTC()
	if u.CreatedAt == "" {
		u.CreatedAt = now
	}
	if u.LastSeenAt == "" {
		u.LastSeenAt = now
	}
	canDisc := encodeDiscoverOverride(u.Role, u.DiscoverOverride)
	_, err := d.sql.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			display_name=excluded.display_name,
			role=excluded.role,
			allowed_tags_json=excluded.allowed_tags_json,
			can_discover=excluded.can_discover
	`, u.ID, strings.TrimSpace(u.DisplayName), u.Role, encodeNormalizedStringSlice(u.AllowedTags), canDisc, u.CreatedAt, u.LastSeenAt)
	return err
}

func (d *DB) DeleteUser(id string) error {
	id = normUserID(id)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	tokenIDs, err := queryStringsTx(tx, `SELECT id FROM api_tokens WHERE user_id = ?`, id)
	if err != nil {
		return err
	}
	ownedCollections, err := queryStringsTx(tx, `SELECT id FROM collections WHERE owner_user_id = ?`, id)
	if err != nil {
		return err
	}
	for _, cid := range ownedCollections {
		if _, err := tx.Exec(`DELETE FROM collection_items WHERE collection_id = ?`, cid); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM collections WHERE owner_user_id = ?`,
		`DELETE FROM user_kobo_books WHERE user_id = ?`,
		`DELETE FROM users WHERE id = ?`,
		`DELETE FROM progress WHERE user_id = ?`,
		`DELETE FROM annotations WHERE user_id = ?`,
		`DELETE FROM book_requests WHERE user_id = ?`,
		`DELETE FROM api_tokens WHERE user_id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.lastSeenMu.Lock()
	delete(d.lastSeen, id)
	d.lastSeenMu.Unlock()
	if len(tokenIDs) > 0 {
		d.tokenLastUsedMu.Lock()
		for _, tid := range tokenIDs {
			delete(d.tokenLastUsed, tid)
		}
		d.tokenLastUsedMu.Unlock()
	}
	return nil
}
