package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jwksClientForKey(kid string, pub *rsa.PublicKey) *http.Client {
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	jwksBody, _ := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kid": kid,
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	})
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(jwksBody)),
				Header:     make(http.Header),
			}, nil
		}),
	}
}

func signTestJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"})
	pay, _ := json.Marshal(claims)
	seg1 := base64.RawURLEncoding.EncodeToString(hdr)
	seg2 := base64.RawURLEncoding.EncodeToString(pay)
	signingInput := seg1 + "." + seg2
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCFJWTVerifier_JWKSAndValidation(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	client := jwksClientForKey("k1", &priv.PublicKey)

	verifier := NewCFJWTVerifier("family.cloudflareaccess.com", "aud-123", client)

	now := time.Now().Unix()

	// 1. Valid JWT (array audience)
	tok := signTestJWT(t, priv, "k1", map[string]any{
		"aud":   []string{"aud-123"},
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   now + 3600,
		"nbf":   now - 10,
		"email": "Reader@Example.com",
	})
	email, err := verifier.Verify(tok)
	if err != nil || email != "reader@example.com" {
		t.Fatalf("expected valid reader@example.com, got %q err=%v", email, err)
	}

	// 2. Wrong signature
	badSig := signTestJWT(t, otherPriv, "k1", map[string]any{
		"aud":   "aud-123",
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   now + 3600,
		"email": "reader@example.com",
	})
	if _, err := verifier.Verify(badSig); err == nil {
		t.Fatal("expected tampered signature to fail")
	}

	// 3. Expired token
	expired := signTestJWT(t, priv, "k1", map[string]any{
		"aud":   "aud-123",
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   now - 120,
		"email": "reader@example.com",
	})
	if _, err := verifier.Verify(expired); err == nil {
		t.Fatal("expected expired JWT to fail")
	}

	// 4. Audience mismatch
	wrongAud := signTestJWT(t, priv, "k1", map[string]any{
		"aud":   []string{"different-app"},
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   now + 3600,
		"email": "reader@example.com",
	})
	if _, err := verifier.Verify(wrongAud); err == nil {
		t.Fatal("expected wrong audience to fail")
	}

	// 5. Issuer mismatch
	wrongIss := signTestJWT(t, priv, "k1", map[string]any{
		"aud":   "aud-123",
		"iss":   "https://evil.cloudflareaccess.com",
		"exp":   now + 3600,
		"email": "reader@example.com",
	})
	if _, err := verifier.Verify(wrongIss); err == nil {
		t.Fatal("expected wrong issuer to fail")
	}
}

func TestAuthenticator_CloudflareCookieAndBootstrapAdmin(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.Config{
		AuthMode:           "cloudflare",
		CFAccessTeamDomain: "family.cloudflareaccess.com",
		CFAccessAUD:        "aud-xyz",
		DefaultReaderTags:  []string{"kids"},
	}
	a := NewAuthenticator(cfg, database)
	a.CFVerifier.HTTPClient = jwksClientForKey("k1", &priv.PublicKey)

	now := time.Now().Unix()

	// First user (no VARROVOX_ADMIN_USERS set) bootstraps as admin via CF_Authorization cookie
	tok1 := signTestJWT(t, priv, "k1", map[string]any{
		"aud":   []string{"aud-xyz"},
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   now + 3600,
		"email": "dad@family.test",
	})
	req1 := httptest.NewRequest("GET", "/api/books", nil)
	req1.AddCookie(&http.Cookie{Name: "CF_Authorization", Value: tok1})
	u1, err := a.Authenticate(req1)
	if err != nil || !u1.IsAdmin || u1.ID != "dad@family.test" {
		t.Fatalf("expected bootstrap admin dad, got %+v err=%v", u1, err)
	}

	// Second user starts as reader with DefaultReaderTags=["kids"]
	tok2 := signTestJWT(t, priv, "k1", map[string]any{
		"aud":   []string{"aud-xyz"},
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   now + 3600,
		"email": "kid@family.test",
	})
	req2 := httptest.NewRequest("GET", "/api/books", nil)
	req2.Header.Set("Cf-Access-Jwt-Assertion", tok2)
	u2, err := a.Authenticate(req2)
	if err != nil || u2.IsAdmin || u2.ID != "kid@family.test" {
		t.Fatalf("expected reader kid, got %+v err=%v", u2, err)
	}
	if !u2.CanAccessTags([]string{"Kids", "Adventure"}) {
		t.Fatal("expected kid to access 'kids'-tagged book")
	}
	if u2.CanAccessTags([]string{"finance"}) || u2.CanAccessTags(nil) {
		t.Fatal("expected kid NOT to access untagged or 'finance' book")
	}
}

func TestFromContextFailsClosed(t *testing.T) {
	u := FromContext(context.Background())
	if u.IsAdmin {
		t.Fatalf("expected empty context to fail closed (not admin), got %+v", u)
	}
	if u.ID != "" {
		t.Fatalf("expected empty user ID for unauthenticated context, got %q", u.ID)
	}
	if u.CanAccessTags(nil) || u.CanAccessTags([]string{"public"}) {
		t.Fatalf("expected unauthenticated fallback user to have no tag access, got %+v", u)
	}
}

func TestCFJWTUnknownKidCooldownPreventsAmplification(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	eBytes := big.NewInt(int64(priv.PublicKey.E)).Bytes()
	jwksBody, _ := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kid": "known-k1",
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	})

	var fetches atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			fetches.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(jwksBody)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	curTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	verifier := NewCFJWTVerifier("family.cloudflareaccess.com", "aud-123", client)
	verifier.Now = func() time.Time { return curTime }

	// Repeated tokens with forged unknown kids must hit JWKS at most once per 30s cooldown.
	for i := 0; i < 5; i++ {
		tok := signTestJWT(t, priv, "forged-kid-"+string(rune('a'+i)), map[string]any{
			"aud":   "aud-123",
			"iss":   "https://family.cloudflareaccess.com",
			"exp":   curTime.Unix() + 3600,
			"email": "attacker@example.com",
		})
		if _, err := verifier.Verify(tok); err == nil {
			t.Fatal("expected unknown kid to fail verification")
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("expected cooldown to cap JWKS fetches to 1, got %d", got)
	}

	// Advancing past the 30s cooldown allows a fresh JWKS fetch.
	curTime = curTime.Add(31 * time.Second)
	tok := signTestJWT(t, priv, "another-unknown", map[string]any{
		"aud":   "aud-123",
		"iss":   "https://family.cloudflareaccess.com",
		"exp":   curTime.Unix() + 3600,
		"email": "attacker@example.com",
	})
	if _, err := verifier.Verify(tok); err == nil {
		t.Fatal("expected unknown kid to still fail")
	}
	if got := fetches.Load(); got != 2 {
		t.Fatalf("expected second JWKS fetch after 31s cooldown, got %d", got)
	}
}

func TestProxyAuthRejectsDuplicateOrCommaJoinedIdentityHeaders(t *testing.T) {
	a := NewAuthenticator(config.Config{
		AuthMode:        "proxy",
		ProxyUserHeader: "Remote-User",
		AdminUsers:      []string{"admin@example.com"},
	}, nil)

	reqMulti := httptest.NewRequest("GET", "/api/books", nil)
	reqMulti.RemoteAddr = "127.0.0.1:44444"
	reqMulti.Header.Add("Remote-User", "admin@example.com")
	reqMulti.Header.Add("Remote-User", "reader@example.com")
	if _, err := a.Authenticate(reqMulti); err == nil {
		t.Fatal("expected Authenticate to reject duplicate proxy identity headers")
	}

	reqComma := httptest.NewRequest("GET", "/api/books", nil)
	reqComma.RemoteAddr = "127.0.0.1:44444"
	reqComma.Header.Set("Remote-User", "admin@example.com, reader@example.com")
	if _, err := a.Authenticate(reqComma); err == nil {
		t.Fatal("expected Authenticate to reject comma-joined proxy identity header")
	}
}
