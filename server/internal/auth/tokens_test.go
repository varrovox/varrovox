package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/model"
)

func TestAuthenticator_BearerTokensAndCFServiceTokenGuard(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if _, err := database.EnsureUser(model.DefaultUserID, "Local Admin", "admin", nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := database.EnsureUser("dad@family.test", "Dad", "admin", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := database.EnsureUser("kid@family.test", "Leo", "reader", []string{"kids"}, false); err != nil {
		t.Fatal(err)
	}

	_, defaultRaw, err := database.CreateAPIToken(model.DefaultUserID, "Local CLI", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	dadRow, dadRaw, err := database.CreateAPIToken("dad@family.test", "Dad CLI", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	_, kidRaw, err := database.CreateAPIToken("kid@family.test", "Kid Read", "read", "")
	if err != nil {
		t.Fatal(err)
	}

	// 1. In "none" mode, valid bearer works and invalid/malformed Authorization fails closed (never falls through to Local Admin).
	noneAuth := NewAuthenticator(config.Config{AuthMode: "none"}, database)
	req := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	req.Header.Set("Authorization", "Bearer "+defaultRaw)
	u, err := noneAuth.Authenticate(req)
	if err != nil || !u.IsAdmin || u.ID != model.DefaultUserID || u.TokenScope != "write" {
		t.Fatalf("none mode valid bearer failed: u=%+v err=%v", u, err)
	}
	for _, badHdr := range []string{"Bearer", "Bearer invalid", "Basic abc", "Bearer a b"} {
		badReq := httptest.NewRequest(http.MethodGet, "/api/books", nil)
		badReq.Header.Set("Authorization", badHdr)
		if _, err := noneAuth.Authenticate(badReq); err == nil {
			t.Fatalf("none mode must fail closed on Authorization=%q", badHdr)
		}
	}

	// 2. In "cloudflare" mode, dad & kid bearer tokens work, while "default" token is rejected!
	cfAuth := NewAuthenticator(config.Config{
		AuthMode:           "cloudflare",
		CFAccessTeamDomain: "family.cloudflareaccess.com",
		CFAccessAUD:        "aud-123",
	}, database)
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfAuth.CFVerifier.HTTPClient = jwksClientForKey("k1", &priv.PublicKey)

	// DefaultUserID token rejected in cloudflare mode
	reqDef := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqDef.Header.Set("Authorization", "Bearer "+defaultRaw)
	if _, err := cfAuth.Authenticate(reqDef); err == nil {
		t.Fatal("default user token must be rejected in cloudflare mode")
	}

	// Dad write token works even when CF Service Token JWT is also present
	svcJWT := signTestJWT(t, priv, "k1", map[string]any{
		"aud":         []string{"aud-123"},
		"iss":         "https://family.cloudflareaccess.com",
		"exp":         time.Now().Unix() + 3600,
		"common_name": "cf-service-client-id",
		"sub":         "service-sub-123",
	})
	reqDad := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqDad.Header.Set("Cf-Access-Jwt-Assertion", svcJWT)
	reqDad.Header.Set("Authorization", "Bearer "+dadRaw)
	u, err = cfAuth.Authenticate(reqDad)
	if err != nil || !u.IsAdmin || u.ID != "dad@family.test" || u.TokenID != dadRow.ID || u.TokenScope != "write" {
		t.Fatalf("cloudflare mode dad bearer failed: u=%+v err=%v", u, err)
	}

	// CF Service Token JWT ALONE (without vv_ bearer token) MUST be rejected!
	reqSvcOnly := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqSvcOnly.Header.Set("Cf-Access-Jwt-Assertion", svcJWT)
	if _, err := cfAuth.Authenticate(reqSvcOnly); err == nil {
		t.Fatal("Cloudflare service token JWT alone must be rejected")
	}

	// Kid read token inherits AllowedTags and reader role
	reqKid := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqKid.Header.Set("Authorization", "Bearer "+kidRaw)
	u, err = cfAuth.Authenticate(reqKid)
	if err != nil || u.IsAdmin || u.TokenScope != "read" || len(u.AllowedTags) != 1 || u.AllowedTags[0] != "kids" {
		t.Fatalf("kid bearer mismatch: u=%+v err=%v", u, err)
	}

	// Deleting user immediately invalidates bearer token without recreating user
	if err := database.DeleteUser("kid@family.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := cfAuth.Authenticate(reqKid); err == nil {
		t.Fatal("deleted user's bearer token must fail")
	}
	if row, _ := database.GetUser("kid@family.test"); row != nil {
		t.Fatal("deleted user must not be auto-recreated by bearer auth")
	}
}
