package db

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPITokensLifecycle(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if _, err := database.EnsureUser("alice@example.com", "Alice", "admin", nil, false); err != nil {
		t.Fatal(err)
	}

	// Create valid write token
	row, raw, err := database.CreateAPIToken("alice@example.com", "Mac CLI", "write", "")
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	if !strings.HasPrefix(raw, "vv_") || len(raw) < 32 {
		t.Fatalf("unexpected raw token format: %q (len=%d)", raw, len(raw))
	}
	if row.TokenPrefix == "" || len(row.TokenPrefix) >= len(raw) || !strings.HasPrefix(raw, row.TokenPrefix) {
		t.Fatalf("expected non-empty redacted token prefix of raw token, got prefix=%q raw=%q", row.TokenPrefix, raw)
	}
	if row.Scope != "write" {
		t.Fatalf("expected write scope, got %q", row.Scope)
	}

	// Lookup by raw token
	found, err := database.LookupActiveAPIToken(raw)
	if err != nil || found == nil || found.ID != row.ID {
		t.Fatalf("LookupActiveAPIToken failed: found=%+v err=%v", found, err)
	}
	// Wrong token returns nil
	if wrong, err := database.LookupActiveAPIToken(raw + "x"); err != nil || wrong != nil {
		t.Fatalf("expected nil for tampered token, got %+v err=%v", wrong, err)
	}

	// Touch updates last_used_at synchronously
	database.TouchAPITokenUsed(row.ID)
	list, err := database.ListAPITokens("alice@example.com")
	if err != nil || len(list) != 1 || list[0].LastUsedAt == "" {
		t.Fatalf("expected 1 active token with last_used_at, got %+v err=%v", list, err)
	}

	// Expired token is hidden from list & rejected on lookup
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	expRow, expRaw, err := database.CreateAPIToken("alice@example.com", "Expired", "read", past)
	if err != nil {
		t.Fatalf("CreateAPIToken expired: %v", err)
	}
	if got, err := database.LookupActiveAPIToken(expRaw); err != nil || got != nil {
		t.Fatalf("expected expired token lookup nil, got %+v err=%v", got, err)
	}
	list, _ = database.ListAPITokens("alice@example.com")
	for _, item := range list {
		if item.ID == expRow.ID {
			t.Fatalf("expired token should not appear in active list")
		}
	}

	// Wrong user cannot revoke
	if ok, err := database.RevokeAPIToken("bob@example.com", row.ID); err != nil || ok {
		t.Fatalf("expected bob revoke to fail, got ok=%v err=%v", ok, err)
	}

	// Owner revokes once -> true, second time -> false
	if ok, err := database.RevokeAPIToken("alice@example.com", row.ID); err != nil || !ok {
		t.Fatalf("expected alice revoke to succeed, got ok=%v err=%v", ok, err)
	}
	if ok, err := database.RevokeAPIToken("alice@example.com", row.ID); err != nil || ok {
		t.Fatalf("expected second revoke to return false, got ok=%v err=%v", ok, err)
	}
	if got, err := database.LookupActiveAPIToken(raw); err != nil || got != nil {
		t.Fatalf("revoked token must not resolve, got %+v err=%v", got, err)
	}

	// Validation errors
	if _, _, err := database.CreateAPIToken("alice@example.com", "", "read", ""); !errors.Is(err, ErrInvalidTokenArgs) {
		t.Fatalf("expected ErrInvalidTokenArgs for empty name, got %v", err)
	}
	if _, _, err := database.CreateAPIToken("alice@example.com", "BadScope", "superadmin", ""); !errors.Is(err, ErrInvalidTokenArgs) {
		t.Fatalf("expected ErrInvalidTokenArgs for bad scope, got %v", err)
	}

	// DeleteUser cascades api_tokens
	_, raw2, err := database.CreateAPIToken("alice@example.com", "Temp", "read", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.DeleteUser("alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if got, err := database.LookupActiveAPIToken(raw2); err != nil || got != nil {
		t.Fatalf("expected token deleted on DeleteUser, got %+v err=%v", got, err)
	}
}

// A password reset, password change, or forced sign-out must leave no bearer credential behind:
// API tokens and the e-reader sync token have to die with the sessions.
func TestPasswordResetAndSignOutRevokeTokens(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	const user = "alice@example.com"
	if _, err := database.EnsureUser(user, "Alice", "admin", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := database.SetUserPassword(user, "hash-0", false, ""); err != nil {
		t.Fatal(err)
	}

	mint := func() (apiRaw, syncTok string) {
		t.Helper()
		_, apiRaw, err := database.CreateAPIToken(user, "CLI", "write", "")
		if err != nil {
			t.Fatalf("CreateAPIToken: %v", err)
		}
		syncTok, err = database.EnsureUserSyncToken(user)
		if err != nil {
			t.Fatalf("EnsureUserSyncToken: %v", err)
		}
		return apiRaw, syncTok
	}
	alive := func(apiRaw, syncTok string) (api, sync bool) {
		t.Helper()
		tok, err := database.LookupActiveAPIToken(apiRaw)
		if err != nil {
			t.Fatalf("LookupActiveAPIToken: %v", err)
		}
		u, err := database.GetUserBySyncToken(syncTok)
		if err != nil {
			t.Fatalf("GetUserBySyncToken: %v", err)
		}
		return tok != nil, u != nil
	}

	apiRaw, syncTok := mint()
	if err := database.SetUserPassword(user, "hash-1", false, ""); err != nil {
		t.Fatal(err)
	}
	if api, sync := alive(apiRaw, syncTok); !api || !sync {
		t.Fatalf("SetUserPassword without revoke must keep tokens, got api=%v sync=%v", api, sync)
	}

	cases := []struct {
		name   string
		revoke func() error
	}{
		{"SetUserPassword(revoke)", func() error { return database.SetUserPassword(user, "hash-2", true, "") }},
		{"ChangeUserPassword", func() error { return database.ChangeUserPassword(user, "hash-2", "hash-3", "") }},
		{"RevokeUserSessionsAndInvites", func() error { return database.RevokeUserSessionsAndInvites(user, "") }},
		{"ConsumeAuthInviteAndSetPassword", func() error {
			_, raw, err := database.CreateAuthInvite(user, "reset", user, time.Hour)
			if err != nil {
				return err
			}
			_, err = database.ConsumeAuthInviteAndSetPassword(raw, "hash-4", "")
			return err
		}},
		{"UpsertUserAtomic(password)", func() error {
			_, err := database.UpsertUserAtomic(UserRow{ID: user, DisplayName: "Alice", Role: "admin"}, "hash-5", false, false)
			return err
		}},
	}
	for _, tc := range cases {
		apiRaw, syncTok := mint()
		if err := tc.revoke(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if api, sync := alive(apiRaw, syncTok); api || sync {
			t.Fatalf("%s left credentials alive: api=%v sync=%v", tc.name, api, sync)
		}
	}

	// Revocation is scoped to the one user.
	if _, err := database.EnsureUser("bob@example.com", "Bob", "reader", nil, false); err != nil {
		t.Fatal(err)
	}
	_, bobRaw, err := database.CreateAPIToken("bob@example.com", "CLI", "read", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RevokeUserSessionsAndInvites(user, ""); err != nil {
		t.Fatal(err)
	}
	if tok, err := database.LookupActiveAPIToken(bobRaw); err != nil || tok == nil {
		t.Fatalf("another user's token must survive, got tok=%v err=%v", tok, err)
	}
}
