package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const userSelectColumns = `id, display_name, role, allowed_tags_json, can_discover, sync_token, password_hash, password_updated_at, created_at, last_seen_at`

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
	if err := sc.Scan(&u.ID, &u.DisplayName, &u.Role, &tagsRaw, &canDisc, &u.SyncToken, &u.PasswordHash, &u.PasswordUpdatedAt, &u.CreatedAt, &u.LastSeenAt); err != nil {
		return nil, err
	}
	u.HasPassword = u.PasswordHash != ""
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

func (d *DB) CountNonDefaultUsers() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM users WHERE id != 'default'`).Scan(&n)
	return n, err
}

func (d *DB) CountCredentialedUsers() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM users WHERE id != 'default' AND password_hash != ''`).Scan(&n)
	return n, err
}

func (d *DB) CountCredentialedAdmins() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(1) FROM users WHERE id != 'default' AND role = 'admin' AND password_hash != ''`).Scan(&n)
	return n, err
}

func (d *DB) TouchUserSeen(id string) {
	id = normUserID(id)
	if !d.shouldTouchSeen(id) {
		return
	}
	_, _ = d.sql.Exec(`UPDATE users SET last_seen_at = ? WHERE id = ?`, nowUTC(), id)
}

// CreateInitialAdmin atomically creates the very first non-default admin user inside a single
// SQLite transaction (preventing cross-process races between CLI bootstrap and /api/auth/setup).
// Returns ErrUserExists if any non-default user already exists.
func (d *DB) CreateInitialAdmin(u UserRow, passwordHash string) (*UserRow, error) {
	u.ID = normUserID(u.ID)
	if u.ID == model.DefaultUserID {
		return nil, fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	now := nowUTC()
	pwUpdated := ""
	if passwordHash != "" {
		pwUpdated = now
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var nonDefault int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE id != 'default'`).Scan(&nonDefault); err != nil {
		return nil, err
	}
	if nonDefault > 0 {
		return nil, ErrUserExists
	}
	if _, err := tx.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, password_hash, password_updated_at, created_at, last_seen_at)
		VALUES (?, ?, 'admin', '[]', -1, ?, ?, ?, ?)
	`, u.ID, strings.TrimSpace(u.DisplayName), passwordHash, pwUpdated, now, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetUser(u.ID)
}

// UpsertUserAtomic atomically creates or updates a user row, optionally checking createOnly,
// protecting the last remaining credentialed admin from demotion, and updating password/sessions.
func (d *DB) UpsertUserAtomic(u UserRow, passwordHash string, createOnly, protectLastLocalAdmin bool) (*UserRow, error) {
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
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	existing, err := scanUserRow(tx.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE id = ?`, u.ID))
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if err == sql.ErrNoRows {
		existing = nil
	}
	if createOnly && existing != nil {
		return nil, ErrUserExists
	}
	if protectLastLocalAdmin && existing != nil && existing.Role == "admin" && existing.HasPassword && u.Role != "admin" {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE id != 'default' AND role = 'admin' AND password_hash != ''`).Scan(&n); err != nil {
			return nil, err
		}
		if n <= 1 {
			return nil, ErrLastAdmin
		}
	}

	canDisc := encodeDiscoverOverride(u.Role, u.DiscoverOverride)
	if _, err := tx.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			display_name=excluded.display_name,
			role=excluded.role,
			allowed_tags_json=excluded.allowed_tags_json,
			can_discover=excluded.can_discover
	`, u.ID, strings.TrimSpace(u.DisplayName), u.Role, encodeNormalizedStringSlice(u.AllowedTags), canDisc, u.CreatedAt, u.LastSeenAt); err != nil {
		return nil, err
	}

	var evictedSessIDs, revokedTokenIDs []string
	if passwordHash != "" {
		if _, err := tx.Exec(`UPDATE users SET password_hash = ?, password_updated_at = ? WHERE id = ?`, passwordHash, now, u.ID); err != nil {
			return nil, err
		}
		revokedTokenIDs, err = revokeUserTokensTx(tx, u.ID, now)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM auth_invites WHERE user_id = ?`, u.ID); err != nil {
			return nil, err
		}
		evictedSessIDs, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, u.ID)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, u.ID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	d.forgetSessionTouches(evictedSessIDs)
	d.forgetTokenUses(revokedTokenIDs)
	return d.GetUser(u.ID)
}

// CreateUserWithPassword atomically inserts a new user with an initial password hash.
// Returns ErrUserExists if a user with the same normalized ID already exists.
func (d *DB) CreateUserWithPassword(u UserRow, passwordHash string) (*UserRow, error) {
	u.ID = normUserID(u.ID)
	if u.ID == model.DefaultUserID {
		return nil, fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	if u.Role != "admin" {
		u.Role = "reader"
	}
	now := nowUTC()
	pwUpdated := ""
	if passwordHash != "" {
		pwUpdated = now
	}
	canDisc := encodeDiscoverOverride(u.Role, u.DiscoverOverride)
	res, err := d.sql.Exec(`
		INSERT INTO users (id, display_name, role, allowed_tags_json, can_discover, password_hash, password_updated_at, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING
	`, u.ID, strings.TrimSpace(u.DisplayName), u.Role, encodeNormalizedStringSlice(u.AllowedTags), canDisc, passwordHash, pwUpdated, now, now)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, ErrUserExists
	}
	return d.GetUser(u.ID)
}

// SetUserPassword updates a user's password hash, invalidates pending invites, and optionally revokes
// existing sessions (all sessions when keepSessionID == "", or all other sessions when keepSessionID != "").
// Revoking sessions also revokes the user's API tokens and clears their e-reader sync token.
func (d *DB) SetUserPassword(id, passwordHash string, revokeSessions bool, keepSessionID string) error {
	id = normUserID(id)
	if id == model.DefaultUserID {
		return fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	now := nowUTC()
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		UPDATE users SET password_hash = ?, password_updated_at = ?
		WHERE id = ?
	`, passwordHash, now, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrUserNotFound
	}
	if _, err := tx.Exec(`DELETE FROM auth_invites WHERE user_id = ?`, id); err != nil {
		return err
	}
	var evictedSessIDs, revokedTokenIDs []string
	if revokeSessions {
		revokedTokenIDs, err = revokeUserTokensTx(tx, id, now)
		if err != nil {
			return err
		}
		keepSessionID = strings.TrimSpace(keepSessionID)
		if keepSessionID != "" {
			evictedSessIDs, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ? AND id != ?`, id, keepSessionID)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, id, keepSessionID); err != nil {
				return err
			}
		} else {
			evictedSessIDs, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, id)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.forgetSessionTouches(evictedSessIDs)
	d.forgetTokenUses(revokedTokenIDs)
	return nil
}

// ChangeUserPassword atomically updates a user's password only if both:
//  1. their stored password_hash still matches expectedOldHash, and
//  2. when keepSessionID != "", that session still exists and has not expired.
//
// This prevents a revoked session or stale password from overwriting a concurrent password reset.
// It also signs out every other session, revokes the user's API tokens, and clears their sync token.
func (d *DB) ChangeUserPassword(id, expectedOldHash, newPasswordHash, keepSessionID string) error {
	id = normUserID(id)
	if id == model.DefaultUserID {
		return fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var storedHash string
	if err := tx.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, id).Scan(&storedHash); err != nil {
		if err == sql.ErrNoRows {
			return ErrUserNotFound
		}
		return err
	}
	if storedHash == "" || storedHash != expectedOldHash {
		return ErrPasswordChanged
	}

	keepSessionID = strings.TrimSpace(keepSessionID)
	if keepSessionID != "" {
		var expiresAt string
		if err := tx.QueryRow(`SELECT expires_at FROM sessions WHERE id = ? AND user_id = ?`, keepSessionID, id).Scan(&expiresAt); err != nil {
			if err == sql.ErrNoRows {
				return ErrSessionRevoked
			}
			return err
		}
		exp, ok := parseRFC3339Strict(expiresAt)
		if !ok || !nowTime.Before(exp) {
			return ErrSessionRevoked
		}
	}

	res, err := tx.Exec(`
		UPDATE users SET password_hash = ?, password_updated_at = ?
		WHERE id = ? AND password_hash = ?
	`, newPasswordHash, now, id, expectedOldHash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrPasswordChanged
	}
	if _, err := tx.Exec(`DELETE FROM auth_invites WHERE user_id = ?`, id); err != nil {
		return err
	}
	revokedTokenIDs, err := revokeUserTokensTx(tx, id, now)
	if err != nil {
		return err
	}
	var evictedSessIDs []string
	if keepSessionID != "" {
		evictedSessIDs, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ? AND id != ?`, id, keepSessionID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, id, keepSessionID); err != nil {
			return err
		}
	} else {
		evictedSessIDs, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.forgetSessionTouches(evictedSessIDs)
	d.forgetTokenUses(revokedTokenIDs)
	return nil
}

// HasDefaultUserData reports whether legacy single-user ('default') progress, annotations,
// collections, Kobo selections, or requests exist and can be migrated during first-run setup.
func (d *DB) HasDefaultUserData() (bool, error) {
	queries := []string{
		`SELECT 1 FROM progress WHERE user_id = 'default' LIMIT 1`,
		`SELECT 1 FROM annotations WHERE user_id = 'default' LIMIT 1`,
		`SELECT 1 FROM collections WHERE owner_user_id = 'default' LIMIT 1`,
		`SELECT 1 FROM user_kobo_books WHERE user_id = 'default' LIMIT 1`,
		`SELECT 1 FROM book_requests WHERE user_id = 'default' LIMIT 1`,
	}
	for _, q := range queries {
		var one int
		err := d.sql.QueryRow(q).Scan(&one)
		if err == nil {
			return true, nil
		}
		if err != sql.ErrNoRows {
			return false, err
		}
	}
	return false, nil
}

// MigrateDefaultUserData moves legacy 'default' single-user reading state to targetUserID
// and removes leftover 'default' user/credential rows.
func (d *DB) MigrateDefaultUserData(targetUserID string) error {
	targetUserID = normUserID(targetUserID)
	if targetUserID == model.DefaultUserID {
		return fmt.Errorf("cannot migrate default user data onto %q", model.DefaultUserID)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	defaultTokenIDs, err := queryStringsTx(tx, `SELECT id FROM api_tokens WHERE user_id = ?`, model.DefaultUserID)
	if err != nil {
		return err
	}
	defaultSessIDs, err := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, model.DefaultUserID)
	if err != nil {
		return err
	}

	stmts := []struct {
		sql  string
		args []any
	}{
		{`UPDATE OR IGNORE progress SET user_id = ? WHERE user_id = ?`, []any{targetUserID, model.DefaultUserID}},
		{`DELETE FROM progress WHERE user_id = ?`, []any{model.DefaultUserID}},
		{`UPDATE annotations SET user_id = ? WHERE user_id = ?`, []any{targetUserID, model.DefaultUserID}},
		{`UPDATE collections SET owner_user_id = ? WHERE owner_user_id = ?`, []any{targetUserID, model.DefaultUserID}},
		{`UPDATE OR IGNORE user_kobo_books SET user_id = ? WHERE user_id = ?`, []any{targetUserID, model.DefaultUserID}},
		{`DELETE FROM user_kobo_books WHERE user_id = ?`, []any{model.DefaultUserID}},
		{`UPDATE book_requests SET user_id = ? WHERE user_id = ?`, []any{targetUserID, model.DefaultUserID}},
		{`DELETE FROM api_tokens WHERE user_id = ?`, []any{model.DefaultUserID}},
		{`DELETE FROM sessions WHERE user_id = ?`, []any{model.DefaultUserID}},
		{`DELETE FROM auth_invites WHERE user_id = ?`, []any{model.DefaultUserID}},
		{`DELETE FROM users WHERE id = ?`, []any{model.DefaultUserID}},
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st.sql, st.args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.lastSeenMu.Lock()
	delete(d.lastSeen, model.DefaultUserID)
	d.lastSeenMu.Unlock()
	if len(defaultTokenIDs) > 0 {
		d.tokenLastUsedMu.Lock()
		for _, tid := range defaultTokenIDs {
			delete(d.tokenLastUsed, tid)
		}
		d.tokenLastUsedMu.Unlock()
	}
	d.forgetSessionTouches(defaultSessIDs)
	return nil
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

// PurgeDefaultUser removes the legacy 'default' user row and all its credentials/data without migrating.
func (d *DB) PurgeDefaultUser() error {
	return d.DeleteUser(model.DefaultUserID)
}

func (d *DB) DeleteUser(id string) error {
	return d.DeleteUserChecked(id, false)
}

// DeleteUserChecked atomically deletes a user and all owned data, optionally refusing to delete
// the last remaining credentialed admin in local auth mode.
func (d *DB) DeleteUserChecked(id string, protectLastLocalAdmin bool) error {
	id = normUserID(id)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if protectLastLocalAdmin && id != model.DefaultUserID {
		target, gerr := scanUserRow(tx.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE id = ?`, id))
		if gerr != nil && gerr != sql.ErrNoRows {
			return gerr
		}
		if gerr == nil && target != nil && target.Role == "admin" && target.HasPassword {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE id != 'default' AND role = 'admin' AND password_hash != ''`).Scan(&n); err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
	}

	tokenIDs, err := queryStringsTx(tx, `SELECT id FROM api_tokens WHERE user_id = ?`, id)
	if err != nil {
		return err
	}
	sessIDs, err := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, id)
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
		`DELETE FROM sessions WHERE user_id = ?`,
		`DELETE FROM auth_invites WHERE user_id = ?`,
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
	d.forgetSessionTouches(sessIDs)
	return nil
}
