package auth

import (
	"strings"
	"testing"
)

func TestValidateUserID(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"Alex", "alex"},
		{"  mom@Example.com ", "mom@example.com"},
		{"user+books@sub.example.co.uk", "user+books@sub.example.co.uk"},
		{"kid_1-reader", "kid_1-reader"},
		{"al", "al"},
	}
	for _, tc := range valid {
		got, err := ValidateUserID(tc.in)
		if err != nil {
			t.Fatalf("ValidateUserID(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateUserID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"a",
		"default",
		"DEFAULT",
		"bad user",
		"bad/user",
		"user..name",
		".leadingdot",
		"trailingdot.",
		"two@@at.com",
		strings.Repeat("a", 121),
	}
	for _, raw := range invalid {
		if got, err := ValidateUserID(raw); err == nil {
			t.Fatalf("ValidateUserID(%q) succeeded with %q, want error", raw, got)
		}
	}
}

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") {
		t.Fatalf("unexpected PHC hash prefix: %q", hash)
	}
	ok, err := VerifyPassword("correct horse battery staple", hash)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword valid = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = VerifyPassword("wrong password", hash)
	if err != nil || ok {
		t.Fatalf("VerifyPassword wrong = (%v, %v), want (false, nil)", ok, err)
	}

	// Short/blank passwords rejected.
	for _, bad := range []string{"", "       ", "short", "1234567"} {
		if _, err := HashPassword(bad); err == nil {
			t.Fatalf("HashPassword(%q) succeeded, want error", bad)
		}
	}

	// Malformed or excessive-memory PHC strings fail closed.
	for _, badHash := range []string{
		"$bcrypt$...",
		"$argon2id$v=19$m=999999999,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"$argon2id$v=19$m=19456,t=99,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	} {
		if ok, err := VerifyPassword("anything", badHash); ok || err == nil {
			t.Fatalf("VerifyPassword(%q) = (%v, %v), want error", badHash, ok, err)
		}
	}
}
