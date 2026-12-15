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
)

const (
	APITokenRawPrefix         = "vv_"
	APITokenDisplayPrefixLen  = 12
	MaxActiveAPITokensPerUser = 100
)

var (
	ErrTooManyAPITokens = errors.New("maximum number of active API tokens reached")
	ErrInvalidTokenArgs = errors.New("invalid API token parameters")
)

type APITokenRow struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	Name        string `json:"name"`
	TokenPrefix string `json:"token_prefix"`
	TokenHash   string `json:"-"`
	Scope       string `json:"scope"` // "read" | "write"
	CreatedAt   string `json:"created_at"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	RevokedAt   string `json:"-"`
}

func HashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func GenerateAPIToken() (raw, prefix, hash string, err error) {
	buf := make([]byte, 32) // 256 bits of entropy -> 43 base64url chars
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("generate api token: %w", err)
	}
	raw = APITokenRawPrefix + base64.RawURLEncoding.EncodeToString(buf)
	prefix = raw[:APITokenDisplayPrefixLen]
	hash = HashAPIToken(raw)
	return raw, prefix, hash, nil
}

func isAPITokenExpired(expiresAt string, now time.Time) bool {
	expiresAt = strings.TrimSpace(expiresAt)
	if expiresAt == "" {
		return false
	}
	parsed, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		// Fail closed on malformed timestamps.
		return true
	}
	return !now.Before(parsed)
}

// CreateAPIToken mints and persists a new hashed personal API token for userID.
// The raw token secret is returned once and never stored in plaintext.
func (d *DB) CreateAPIToken(userID, name, scope, expiresAt string) (APITokenRow, string, error) {
	userID = normUserID(userID)
	name = strings.TrimSpace(name)
	scope = strings.ToLower(strings.TrimSpace(scope))
	expiresAt = strings.TrimSpace(expiresAt)

	if name == "" || len(name) > 80 {
		return APITokenRow{}, "", fmt.Errorf("%w: name must be 1..80 characters", ErrInvalidTokenArgs)
	}
	if scope != "read" && scope != "write" {
		return APITokenRow{}, "", fmt.Errorf("%w: scope must be 'read' or 'write'", ErrInvalidTokenArgs)
	}
	if expiresAt != "" {
		parsed, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil {
			return APITokenRow{}, "", fmt.Errorf("%w: invalid expires_at", ErrInvalidTokenArgs)
		}
		expiresAt = parsed.UTC().Format(time.RFC3339)
	}

	active, err := d.ListAPITokens(userID)
	if err != nil {
		return APITokenRow{}, "", err
	}
	if len(active) >= MaxActiveAPITokensPerUser {
		return APITokenRow{}, "", ErrTooManyAPITokens
	}

	raw, prefix, hash, err := GenerateAPIToken()
	if err != nil {
		return APITokenRow{}, "", err
	}

	row := APITokenRow{
		ID:          uuid.NewString(),
		UserID:      userID,
		Name:        name,
		TokenPrefix: prefix,
		TokenHash:   hash,
		Scope:       scope,
		CreatedAt:   nowUTC(),
		ExpiresAt:   expiresAt,
	}
	_, err = d.sql.Exec(`
		INSERT INTO api_tokens (id, user_id, name, token_prefix, token_hash, scope, created_at, last_used_at, expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, '')
	`, row.ID, row.UserID, row.Name, row.TokenPrefix, row.TokenHash, row.Scope, row.CreatedAt, row.ExpiresAt)
	if err != nil {
		return APITokenRow{}, "", err
	}
	return row, raw, nil
}

// ListAPITokens returns all active (non-revoked, non-expired) API tokens for userID.
func (d *DB) ListAPITokens(userID string) ([]APITokenRow, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT id, user_id, name, token_prefix, scope, created_at, last_used_at, expires_at
		FROM api_tokens
		WHERE user_id = ? AND revoked_at = ''
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := []APITokenRow{}
	for rows.Next() {
		var r APITokenRow
		if err := rows.Scan(&r.ID, &r.UserID, &r.Name, &r.TokenPrefix, &r.Scope, &r.CreatedAt, &r.LastUsedAt, &r.ExpiresAt); err != nil {
			return nil, err
		}
		if isAPITokenExpired(r.ExpiresAt, now) {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LookupActiveAPIToken hashes raw and returns the matching active, unexpired APITokenRow, or nil.
func (d *DB) LookupActiveAPIToken(raw string) (*APITokenRow, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, APITokenRawPrefix) || len(raw) < APITokenDisplayPrefixLen+16 {
		return nil, nil
	}
	hash := HashAPIToken(raw)
	var r APITokenRow
	err := d.sql.QueryRow(`
		SELECT id, user_id, name, token_prefix, token_hash, scope, created_at, last_used_at, expires_at, revoked_at
		FROM api_tokens
		WHERE token_hash = ? AND revoked_at = ''
	`, hash).Scan(&r.ID, &r.UserID, &r.Name, &r.TokenPrefix, &r.TokenHash, &r.Scope, &r.CreatedAt, &r.LastUsedAt, &r.ExpiresAt, &r.RevokedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.RevokedAt != "" || isAPITokenExpired(r.ExpiresAt, time.Now().UTC()) {
		return nil, nil
	}
	return &r, nil
}

// TouchAPITokenUsed synchronously updates last_used_at at most once per minute per token ID.
func (d *DB) TouchAPITokenUsed(id string) {
	if id == "" {
		return
	}
	now := time.Now()
	d.tokenLastUsedMu.Lock()
	if d.tokenLastUsed == nil {
		d.tokenLastUsed = map[string]time.Time{}
	}
	if prev, ok := d.tokenLastUsed[id]; ok && now.Sub(prev) < time.Minute {
		d.tokenLastUsedMu.Unlock()
		return
	}
	d.tokenLastUsed[id] = now
	d.tokenLastUsedMu.Unlock()

	_, _ = d.sql.Exec(`UPDATE api_tokens SET last_used_at = ? WHERE id = ? AND revoked_at = ''`, now.UTC().Format(time.RFC3339), id)
}

// RevokeAPIToken marks an active token owned by userID as revoked.
func (d *DB) RevokeAPIToken(userID, tokenID string) (bool, error) {
	userID = normUserID(userID)
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return false, nil
	}
	res, err := d.sql.Exec(`
		UPDATE api_tokens SET revoked_at = ?
		WHERE id = ? AND user_id = ? AND revoked_at = ''
	`, nowUTC(), tokenID, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		d.tokenLastUsedMu.Lock()
		delete(d.tokenLastUsed, tokenID)
		d.tokenLastUsedMu.Unlock()
		return true, nil
	}
	return false, nil
}
