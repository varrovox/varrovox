package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/varrovox/varrovox/server/internal/model"
)

const (
	// OWASP Password Storage Cheat Sheet recommended Argon2id baseline (19 MiB, 2 iterations, 1 lane).
	// Keeps memory bounded on low-RAM NAS / single-container hosts while remaining GPU/ASIC resistant.
	argon2MemoryKiB uint32 = 19 * 1024
	argon2Time      uint32 = 2
	argon2Threads   uint8  = 1
	argon2KeyLen    uint32 = 32
	argon2SaltLen          = 16

	// Defensive bounds when parsing stored PHC hashes so malformed rows cannot trigger OOM or CPU DoS.
	maxVerifyMemoryKiB uint32 = 256 * 1024
	maxVerifyTime      uint32 = 10
	maxVerifyThreads   uint8  = 4
	maxVerifyKeyLen    uint32 = 64

	MinPasswordRunes = 8
	MaxPasswordBytes = 1024
	MaxDisplayRunes  = 120

	// Precomputed valid PHC hash matching our exact Argon2id parameters so even the very first
	// unknown-user login spends identical 1x Argon2id work (no lazy init 2x timing spike).
	dummyArgon2Hash = "$argon2id$v=19$m=19456,t=2,p=1$dmFycm92b3hkdW1teXNhbA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
)

var (
	// Bound concurrent Argon2id derivations to prevent memory exhaustion under login floods on small hosts.
	hashSem = make(chan struct{}, 4)

	validUserIDRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._@+-]{0,118}[a-z0-9])?$`)
)

// ValidateUserID normalizes and validates a username or email identifier for built-in local accounts.
func ValidateUserID(raw string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "" {
		return "", errors.New("username or email is required")
	}
	if id == model.DefaultUserID {
		return "", fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	if len(id) < 2 || len(id) > 120 {
		return "", errors.New("username or email must be between 2 and 120 characters")
	}
	if strings.Contains(id, "..") || !validUserIDRe.MatchString(id) {
		return "", errors.New("username or email must start and end with a letter or number and use only letters, numbers, and . _ - + @")
	}
	if strings.Count(id, "@") > 1 {
		return "", errors.New("username or email contains multiple @ characters")
	}
	return id, nil
}

// ValidateExternalUserID normalizes and validates an SSO / proxy-provided user identifier
// without rejecting valid IdP subjects (e.g. OAuth sub values, apostrophe emails, or domain logins).
func ValidateExternalUserID(raw string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "" {
		return "", errors.New("user id is required")
	}
	if id == model.DefaultUserID {
		return "", fmt.Errorf("reserved user id %q", model.DefaultUserID)
	}
	if len(id) > 254 {
		return "", errors.New("user id must be at most 254 bytes")
	}
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", errors.New("user id cannot contain whitespace or control characters")
		}
	}
	return id, nil
}

// ClampDisplayName trims and bounds a user display name to MaxDisplayRunes runes.
func ClampDisplayName(raw string) string {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) <= MaxDisplayRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:MaxDisplayRunes]))
}

// ValidatePassword enforces baseline length rules without restricting passphrases or Unicode.
func ValidatePassword(password string) error {
	if strings.TrimSpace(password) == "" {
		return errors.New("password is required")
	}
	if utf8.RuneCountInString(password) < MinPasswordRunes {
		return fmt.Errorf("password must be at least %d characters", MinPasswordRunes)
	}
	if len(password) > MaxPasswordBytes {
		return fmt.Errorf("password must be at most %d bytes", MaxPasswordBytes)
	}
	return nil
}

func acquireHashSlot(ctx context.Context) error {
	if ctx == nil {
		hashSem <- struct{}{}
		return nil
	}
	select {
	case hashSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// HashPassword derives an Argon2id PHC string for storage in SQLite.
func HashPassword(password string) (string, error) {
	return HashPasswordContext(context.Background(), password)
}

// HashPasswordContext derives an Argon2id PHC string while honoring context cancellation while waiting for a hash slot.
func HashPasswordContext(ctx context.Context, password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	if err := acquireHashSlot(ctx); err != nil {
		return "", err
	}
	defer func() { <-hashSem }()

	key := argon2.IDKey([]byte(password), salt, argon2Time, argon2MemoryKiB, argon2Threads, argon2KeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argon2MemoryKiB,
		argon2Time,
		argon2Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// VerifyPassword checks password against a PHC-encoded Argon2id hash in constant time.
func VerifyPassword(password, encoded string) (bool, error) {
	return VerifyPasswordContext(context.Background(), password, encoded)
}

// VerifyPasswordContext checks password against a PHC-encoded Argon2id hash while honoring ctx cancellation before slot acquisition.
func VerifyPasswordContext(ctx context.Context, password, encoded string) (bool, error) {
	if encoded == "" || len(password) > MaxPasswordBytes {
		return false, nil
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash format")
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false, errors.New("unsupported argon2 version")
	}
	var mem, t uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false, errors.New("malformed argon2 parameters")
		}
		v, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false, errors.New("malformed argon2 parameter value")
		}
		switch pair[0] {
		case "m":
			mem = uint32(v)
		case "t":
			t = uint32(v)
		case "p":
			if v > 255 {
				return false, errors.New("invalid argon2 threads")
			}
			threads = uint8(v)
		default:
			return false, errors.New("unknown argon2 parameter")
		}
	}
	if mem < 1024 || mem > maxVerifyMemoryKiB || t < 1 || t > maxVerifyTime || threads < 1 || threads > maxVerifyThreads {
		return false, errors.New("argon2 parameters out of allowed bounds")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return false, errors.New("invalid argon2 salt")
	}
	wantKey, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(wantKey) < 16 || uint32(len(wantKey)) > maxVerifyKeyLen {
		return false, errors.New("invalid argon2 digest")
	}

	if err := acquireHashSlot(ctx); err != nil {
		return false, err
	}
	defer func() { <-hashSem }()

	gotKey := argon2.IDKey([]byte(password), salt, t, mem, threads, uint32(len(wantKey)))
	return subtle.ConstantTimeCompare(gotKey, wantKey) == 1, nil
}

// DummyVerify performs a real Argon2id verification against a constant dummy hash so unknown-user
// login failures take the same wall-clock time as wrong-password failures.
func DummyVerify(password string) {
	DummyVerifyContext(context.Background(), password)
}

// DummyVerifyContext performs a context-aware constant-time Argon2id verification against a dummy hash.
func DummyVerifyContext(ctx context.Context, password string) {
	_, _ = VerifyPasswordContext(ctx, password, dummyArgon2Hash)
}
