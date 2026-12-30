package db

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/model"
)

const (
	SessionRawPrefix         = "vvs_"
	InviteRawPrefix          = "vvi_"
	DefaultSessionTTL        = 60 * 24 * time.Hour
	SessionTouchInterval     = time.Hour
	MaxActiveSessionsPerUser = 50
	DefaultInviteTTL         = 7 * 24 * time.Hour
)

var (
	ErrInviteNotFound  = errors.New("invite link is invalid or expired")
	ErrUserNotFound    = errors.New("user not found")
	ErrUserExists      = errors.New("user already exists")
	ErrLastAdmin       = errors.New("cannot remove or demote the last remaining admin account")
	ErrPasswordChanged = errors.New("account credentials changed")
	ErrSessionRevoked  = errors.New("session is no longer active")
)

func hashOpaqueSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateOpaqueSecret(prefix string) (raw, hash string, err error) {
	buf := make([]byte, 32) // 256 bits of entropy
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate secret: %w", err)
	}
	raw = prefix + base64.RawURLEncoding.EncodeToString(buf)
	return raw, hashOpaqueSecret(raw), nil
}

func parseRFC3339Strict(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func trimUserAgent(ua string) string {
	ua = strings.TrimSpace(ua)
	if len(ua) > 256 {
		ua = ua[:256]
	}
	return ua
}

// CreateSession mints a new opaque session token for userID and returns the persisted row and raw cookie secret.
func (d *DB) CreateSession(userID, userAgent string, ttl time.Duration) (SessionRow, string, error) {
	return d.createSession(userID, "", false, userAgent, ttl)
}

// CreateSessionForPasswordHash mints a session only if userID still exists and its stored password_hash
// still equals expectedPasswordHash inside the same SQLite transaction (preventing TOCTOU session
// minting after a concurrent password reset or user deletion during Argon2id verification).
func (d *DB) CreateSessionForPasswordHash(userID, expectedPasswordHash, userAgent string, ttl time.Duration) (SessionRow, string, error) {
	return d.createSession(userID, expectedPasswordHash, true, userAgent, ttl)
}

func (d *DB) createSession(userID, expectedPasswordHash string, checkPasswordHash bool, userAgent string, ttl time.Duration) (SessionRow, string, error) {
	userID = normUserID(userID)
	if userID == model.DefaultUserID {
		return SessionRow{}, "", fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	expStr := now.Add(ttl).Format(time.RFC3339)

	raw, hash, err := generateOpaqueSecret(SessionRawPrefix)
	if err != nil {
		return SessionRow{}, "", err
	}

	row := SessionRow{
		ID:         uuid.NewString(),
		UserID:     userID,
		TokenHash:  hash,
		UserAgent:  trimUserAgent(userAgent),
		CreatedAt:  nowStr,
		LastSeenAt: nowStr,
		ExpiresAt:  expStr,
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return SessionRow{}, "", err
	}
	defer tx.Rollback()

	// Always confirm the user still exists (and, when requested, that their password hash has not
	// changed while verification/hashing was in flight) so deleted users never leave orphaned sessions.
	var storedHash string
	if err := tx.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&storedHash); err != nil {
		if err == sql.ErrNoRows {
			return SessionRow{}, "", ErrUserNotFound
		}
		return SessionRow{}, "", err
	}
	if checkPasswordHash && (storedHash == "" || storedHash != expectedPasswordHash) {
		return SessionRow{}, "", ErrPasswordChanged
	}

	// Prune expired sessions for this user and enforce a bounded active session cap.
	expiredIDs, _ := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ? AND expires_at <= ?`, userID, nowStr)
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND expires_at <= ?`, userID, nowStr); err != nil {
		return SessionRow{}, "", err
	}
	activeIDs, err := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ? ORDER BY last_seen_at DESC, created_at DESC`, userID)
	if err != nil {
		return SessionRow{}, "", err
	}
	var evictedIDs []string
	if len(activeIDs) >= MaxActiveSessionsPerUser {
		evictedIDs = activeIDs[MaxActiveSessionsPerUser-1:]
		for _, sid := range evictedIDs {
			if _, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, sid); err != nil {
				return SessionRow{}, "", err
			}
		}
	}

	if _, err := tx.Exec(`
		INSERT INTO sessions (id, user_id, token_hash, user_agent, created_at, last_seen_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, row.ID, row.UserID, row.TokenHash, row.UserAgent, row.CreatedAt, row.LastSeenAt, row.ExpiresAt); err != nil {
		return SessionRow{}, "", err
	}
	if _, err := tx.Exec(`UPDATE users SET last_seen_at = ? WHERE id = ?`, nowStr, userID); err != nil {
		return SessionRow{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return SessionRow{}, "", err
	}

	d.markSeen(userID)
	d.forgetSessionTouches(expiredIDs)
	d.forgetSessionTouches(evictedIDs)
	d.markSessionTouched(row.ID)
	return row, raw, nil
}

// LookupActiveSession resolves an unexpired session from its raw cookie value.
func (d *DB) LookupActiveSession(rawToken string) (*SessionRow, int64, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, SessionRawPrefix) || len(rawToken) < len(SessionRawPrefix)+24 {
		return nil, 0, nil
	}
	hash := hashOpaqueSecret(rawToken)
	var s SessionRow
	err := d.sql.QueryRow(`
		SELECT id, user_id, token_hash, user_agent, created_at, last_seen_at, expires_at
		FROM sessions
		WHERE token_hash = ?
	`, hash).Scan(&s.ID, &s.UserID, &s.TokenHash, &s.UserAgent, &s.CreatedAt, &s.LastSeenAt, &s.ExpiresAt)
	if err == sql.ErrNoRows {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	exp, ok := parseRFC3339Strict(s.ExpiresAt)
	if !ok || !time.Now().UTC().Before(exp) {
		return nil, 0, nil
	}
	return &s, exp.Unix(), nil
}

// IsSessionActive reports whether a session ID still exists and has not expired.
func (d *DB) IsSessionActive(sessionID string) (bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	var expiresAt string
	err := d.sql.QueryRow(`SELECT expires_at FROM sessions WHERE id = ?`, sessionID).Scan(&expiresAt)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	exp, ok := parseRFC3339Strict(expiresAt)
	if !ok || !time.Now().UTC().Before(exp) {
		return false, nil
	}
	return true, nil
}

// TouchSession throttles sliding expiry and last_seen_at updates to at most once per SessionTouchInterval.
func (d *DB) TouchSession(sessionID, userID string, ttl time.Duration) (int64, bool) {
	if sessionID == "" {
		return 0, false
	}
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	d.TouchUserSeen(userID)

	now := time.Now()
	d.sessionLastTouchMu.Lock()
	if d.sessionLastTouch == nil {
		d.sessionLastTouch = map[string]time.Time{}
	}
	if len(d.sessionLastTouch) > 256 {
		for sid, ts := range d.sessionLastTouch {
			if now.Sub(ts) >= SessionTouchInterval {
				delete(d.sessionLastTouch, sid)
			}
		}
	}
	if prev, ok := d.sessionLastTouch[sessionID]; ok && now.Sub(prev) < SessionTouchInterval {
		d.sessionLastTouchMu.Unlock()
		return 0, false
	}
	d.sessionLastTouch[sessionID] = now
	d.sessionLastTouchMu.Unlock()

	nowUTC := now.UTC()
	nextExp := nowUTC.Add(ttl)
	res, err := d.sql.Exec(`
		UPDATE sessions SET last_seen_at = ?, expires_at = ?
		WHERE id = ? AND expires_at > ?
	`, nowUTC.Format(time.RFC3339), nextExp.Format(time.RFC3339), sessionID, nowUTC.Format(time.RFC3339))
	if err != nil {
		d.forgetSessionTouches([]string{sessionID})
		return 0, false
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		d.forgetSessionTouches([]string{sessionID})
		return 0, false
	}
	return nextExp.Unix(), true
}

func (d *DB) DeleteSessionByID(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	if _, err := d.sql.Exec(`DELETE FROM sessions WHERE id = ?`, sessionID); err != nil {
		return err
	}
	d.forgetSessionTouches([]string{sessionID})
	return nil
}

func (d *DB) DeleteSessionByToken(rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, SessionRawPrefix) || len(rawToken) < len(SessionRawPrefix)+24 {
		return nil
	}
	hash := hashOpaqueSecret(rawToken)
	var id string
	_ = d.sql.QueryRow(`SELECT id FROM sessions WHERE token_hash = ?`, hash).Scan(&id)
	if _, err := d.sql.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hash); err != nil {
		return err
	}
	if id != "" {
		d.forgetSessionTouches([]string{id})
	}
	return nil
}

func (d *DB) DeleteUserSessions(userID string) error {
	userID = normUserID(userID)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.forgetSessionTouches(ids)
	return nil
}

func (d *DB) DeleteOtherUserSessions(userID, keepSessionID string) error {
	userID = normUserID(userID)
	keepSessionID = strings.TrimSpace(keepSessionID)
	if keepSessionID == "" {
		return d.DeleteUserSessions(userID)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.forgetSessionTouches(ids)
	return nil
}

// RevokeUserSessionsAndInvites signs a user out (all sessions, or all but keepSessionID), drops
// pending invites, revokes their API tokens, and clears their e-reader sync token.
func (d *DB) RevokeUserSessionsAndInvites(userID, keepSessionID string) error {
	userID = normUserID(userID)
	keepSessionID = strings.TrimSpace(keepSessionID)
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE id = ?`, userID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrUserNotFound
	}
	var ids []string
	if keepSessionID != "" {
		ids, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID); err != nil {
			return err
		}
	} else {
		ids, err = queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, userID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM auth_invites WHERE user_id = ?`, userID); err != nil {
		return err
	}
	revokedTokenIDs, err := revokeUserTokensTx(tx, userID, nowUTC())
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.forgetSessionTouches(ids)
	d.forgetTokenUses(revokedTokenIDs)
	return nil
}

func (d *DB) markSessionTouched(sessionID string) {
	if sessionID == "" {
		return
	}
	d.sessionLastTouchMu.Lock()
	if d.sessionLastTouch == nil {
		d.sessionLastTouch = map[string]time.Time{}
	}
	d.sessionLastTouch[sessionID] = time.Now()
	d.sessionLastTouchMu.Unlock()
}

func (d *DB) forgetSessionTouches(ids []string) {
	if len(ids) == 0 {
		return
	}
	d.sessionLastTouchMu.Lock()
	for _, id := range ids {
		delete(d.sessionLastTouch, id)
	}
	d.sessionLastTouchMu.Unlock()
}

// CreateAuthInvite mints a single-use invite or password-reset token for an existing user,
// invalidating any older unused invites for that user.
func (d *DB) CreateAuthInvite(userID, purpose, createdBy string, ttl time.Duration) (AuthInviteRow, string, error) {
	userID = normUserID(userID)
	if userID == model.DefaultUserID {
		return AuthInviteRow{}, "", fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	if purpose != "reset" {
		purpose = "invite"
	}
	if ttl <= 0 {
		ttl = DefaultInviteTTL
	}
	raw, hash, err := generateOpaqueSecret(InviteRawPrefix)
	if err != nil {
		return AuthInviteRow{}, "", err
	}
	now := time.Now().UTC()
	row := AuthInviteRow{
		ID:        uuid.NewString(),
		UserID:    userID,
		Purpose:   purpose,
		TokenHash: hash,
		CreatedBy: strings.ToLower(strings.TrimSpace(createdBy)),
		CreatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(ttl).Format(time.RFC3339),
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return AuthInviteRow{}, "", err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE id = ?`, userID).Scan(&exists); err != nil {
		return AuthInviteRow{}, "", err
	}
	if exists == 0 {
		return AuthInviteRow{}, "", ErrUserNotFound
	}
	if _, err := tx.Exec(`DELETE FROM auth_invites WHERE user_id = ?`, userID); err != nil {
		return AuthInviteRow{}, "", err
	}
	if _, err := tx.Exec(`
		INSERT INTO auth_invites (id, user_id, purpose, token_hash, created_by, created_at, expires_at, used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '')
	`, row.ID, row.UserID, row.Purpose, row.TokenHash, row.CreatedBy, row.CreatedAt, row.ExpiresAt); err != nil {
		return AuthInviteRow{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return AuthInviteRow{}, "", err
	}
	return row, raw, nil
}

// LookupActiveAuthInvite checks an invite/reset token without consuming it.
func (d *DB) LookupActiveAuthInvite(rawToken string) (*AuthInviteRow, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, InviteRawPrefix) || len(rawToken) < len(InviteRawPrefix)+24 {
		return nil, nil
	}
	hash := hashOpaqueSecret(rawToken)
	var inv AuthInviteRow
	err := d.sql.QueryRow(`
		SELECT id, user_id, purpose, token_hash, created_by, created_at, expires_at, used_at
		FROM auth_invites
		WHERE token_hash = ? AND used_at = ''
	`, hash).Scan(&inv.ID, &inv.UserID, &inv.Purpose, &inv.TokenHash, &inv.CreatedBy, &inv.CreatedAt, &inv.ExpiresAt, &inv.UsedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	exp, ok := parseRFC3339Strict(inv.ExpiresAt)
	if !ok || !time.Now().UTC().Before(exp) {
		return nil, nil
	}
	return &inv, nil
}

// ConsumeAuthInviteAndSetPassword atomically marks the invite used, sets the user's password hash,
// optionally updates display_name (for initial invites), and revokes all existing sessions for that user.
func (d *DB) ConsumeAuthInviteAndSetPassword(rawToken, passwordHash, displayName string) (*UserRow, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, InviteRawPrefix) || len(rawToken) < len(InviteRawPrefix)+24 {
		return nil, ErrInviteNotFound
	}
	hash := hashOpaqueSecret(rawToken)
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var inv AuthInviteRow
	err = tx.QueryRow(`
		SELECT id, user_id, purpose, token_hash, created_by, created_at, expires_at, used_at
		FROM auth_invites
		WHERE token_hash = ? AND used_at = ''
	`, hash).Scan(&inv.ID, &inv.UserID, &inv.Purpose, &inv.TokenHash, &inv.CreatedBy, &inv.CreatedAt, &inv.ExpiresAt, &inv.UsedAt)
	if err == sql.ErrNoRows {
		return nil, ErrInviteNotFound
	}
	if err != nil {
		return nil, err
	}
	exp, ok := parseRFC3339Strict(inv.ExpiresAt)
	if !ok || !now.Before(exp) || inv.UserID == model.DefaultUserID {
		return nil, ErrInviteNotFound
	}

	res, err := tx.Exec(`UPDATE auth_invites SET used_at = ? WHERE id = ? AND used_at = ''`, nowStr, inv.ID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrInviteNotFound
	}
	if _, err := tx.Exec(`DELETE FROM auth_invites WHERE user_id = ? AND id != ?`, inv.UserID, inv.ID); err != nil {
		return nil, err
	}

	u, err := scanUserRow(tx.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE id = ?`, inv.UserID))
	if err == sql.ErrNoRows {
		return nil, ErrInviteNotFound
	}
	if err != nil {
		return nil, err
	}

	trimmedName := strings.TrimSpace(displayName)
	if trimmedName != "" && inv.Purpose == "invite" {
		u.DisplayName = trimmedName
	}
	if _, err := tx.Exec(`
		UPDATE users SET display_name = ?, password_hash = ?, password_updated_at = ?, last_seen_at = ?
		WHERE id = ?
	`, u.DisplayName, passwordHash, nowStr, nowStr, inv.UserID); err != nil {
		return nil, err
	}

	oldSessIDs, err := queryStringsTx(tx, `SELECT id FROM sessions WHERE user_id = ?`, inv.UserID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, inv.UserID); err != nil {
		return nil, err
	}
	revokedTokenIDs, err := revokeUserTokensTx(tx, inv.UserID, nowStr)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	d.forgetSessionTouches(oldSessIDs)
	d.forgetTokenUses(revokedTokenIDs)
	d.markSeen(inv.UserID)
	u.PasswordHash = passwordHash
	u.PasswordUpdatedAt = nowStr
	u.HasPassword = passwordHash != ""
	u.LastSeenAt = nowStr
	return u, nil
}

// ListPendingInviteUserIDs returns a map of user_id -> expires_at for active unused invites.
func (d *DB) ListPendingInviteUserIDs() (map[string]string, error) {
	rows, err := d.sql.Query(`SELECT user_id, expires_at FROM auth_invites WHERE used_at = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := map[string]string{}
	for rows.Next() {
		var uid, expStr string
		if err := rows.Scan(&uid, &expStr); err != nil {
			return nil, err
		}
		if exp, ok := parseRFC3339Strict(expStr); ok && now.Before(exp) {
			out[uid] = expStr
		}
	}
	return out, rows.Err()
}
