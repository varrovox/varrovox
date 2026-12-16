package auth

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CFJWTVerifier validates Cloudflare Access RS256 JWTs against the team's public JWKS endpoint.
type CFJWTVerifier struct {
	TeamDomain string
	Audience   string
	CertsURL   string
	HTTPClient *http.Client
	Now        func() time.Time

	mu          sync.RWMutex
	refreshMu   sync.Mutex
	keys        map[string]*rsa.PublicKey
	lastFetched time.Time
	lastAttempt time.Time
}

func NewCFJWTVerifier(teamDomain, aud string, client *http.Client) *CFJWTVerifier {
	if client == nil {
		client = &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("unexpected redirect fetching Cloudflare JWKS")
			},
		}
	}
	certsURL := ""
	if teamDomain != "" {
		certsURL = "https://" + teamDomain + "/cdn-cgi/access/certs"
	}
	return &CFJWTVerifier{
		TeamDomain: teamDomain,
		Audience:   aud,
		CertsURL:   certsURL,
		HTTPClient: client,
		Now:        time.Now,
		keys:       map[string]*rsa.PublicKey{},
	}
}

func (v *CFJWTVerifier) Verify(token string) (string, error) {
	ident, _, err := v.VerifyWithExpiry(token)
	return ident, err
}

func (v *CFJWTVerifier) VerifyWithExpiry(token string) (string, int64, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", 0, errors.New("malformed JWT")
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", 0, fmt.Errorf("decode JWT header: %w", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return "", 0, fmt.Errorf("parse JWT header: %w", err)
	}
	if hdr.Alg != "RS256" {
		return "", 0, fmt.Errorf("unsupported JWT alg %q", hdr.Alg)
	}
	if hdr.Kid == "" {
		return "", 0, errors.New("missing JWT kid")
	}

	pub, err := v.getKey(hdr.Kid)
	if err != nil {
		return "", 0, err
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", 0, fmt.Errorf("decode JWT signature: %w", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sigBytes); err != nil {
		return "", 0, errors.New("JWT signature verification failed")
	}

	payBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", 0, fmt.Errorf("decode JWT payload: %w", err)
	}
	var claims struct {
		Aud        any    `json:"aud"`
		Iss        string `json:"iss"`
		Exp        int64  `json:"exp"`
		Nbf        int64  `json:"nbf"`
		Email      string `json:"email"`
		Sub        string `json:"sub"`
		CommonName string `json:"common_name"`
	}
	if err := json.Unmarshal(payBytes, &claims); err != nil {
		return "", 0, fmt.Errorf("parse JWT claims: %w", err)
	}

	now := v.Now().Unix()
	const skew = 30
	if claims.Exp <= 0 || now > claims.Exp+skew {
		return "", 0, errors.New("JWT expired")
	}
	if claims.Nbf > 0 && now+skew < claims.Nbf {
		return "", 0, errors.New("JWT not yet valid")
	}
	if v.TeamDomain != "" {
		wantIss := "https://" + v.TeamDomain
		if strings.TrimSuffix(claims.Iss, "/") != wantIss {
			return "", 0, fmt.Errorf("unexpected JWT issuer %q", claims.Iss)
		}
	}
	if v.Audience != "" && !matchesAudience(claims.Aud, v.Audience) {
		return "", 0, errors.New("JWT audience mismatch")
	}
	if strings.TrimSpace(claims.CommonName) != "" {
		return "", 0, errors.New("Cloudflare service token requires an API bearer token")
	}

	ident := strings.ToLower(strings.TrimSpace(claims.Email))
	if ident == "" {
		ident = strings.ToLower(strings.TrimSpace(claims.Sub))
	}
	if ident == "" {
		return "", 0, errors.New("JWT missing email and sub")
	}
	return ident, claims.Exp, nil
}

func matchesAudience(raw any, want string) bool {
	switch x := raw.(type) {
	case string:
		return x == want
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

func (v *CFJWTVerifier) cachedKey(kid string) (key *rsa.PublicKey, resolved bool, err error) {
	now := v.Now()
	v.mu.RLock()
	k := v.keys[kid]
	fresh := !v.lastFetched.IsZero() && now.Sub(v.lastFetched) < 30*time.Minute
	recentlyTried := !v.lastAttempt.IsZero() && now.Sub(v.lastAttempt) < 30*time.Second
	v.mu.RUnlock()
	if k != nil && fresh {
		return k, true, nil
	}
	if recentlyTried || v.CertsURL == "" {
		if k != nil {
			return k, true, nil
		}
		return nil, true, fmt.Errorf("unknown signing key %q", kid)
	}
	return k, false, nil
}

func (v *CFJWTVerifier) getKey(kid string) (*rsa.PublicKey, error) {
	if k, resolved, err := v.cachedKey(kid); resolved {
		return k, err
	}

	// Coalesce concurrent refreshes and enforce unknown-kid cooldown to prevent outbound JWKS amplification.
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	k, resolved, err := v.cachedKey(kid)
	if resolved {
		return k, err
	}

	if err := v.refreshKeys(); err != nil {
		if k != nil {
			return k, nil
		}
		return nil, err
	}
	v.mu.RLock()
	k = v.keys[kid]
	v.mu.RUnlock()
	if k == nil {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	return k, nil
}

func (v *CFJWTVerifier) refreshKeys() error {
	v.mu.Lock()
	v.lastAttempt = v.Now()
	v.mu.Unlock()

	resp, err := v.HTTPClient.Get(v.CertsURL)
	if err != nil {
		return fmt.Errorf("fetch Cloudflare certs: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch Cloudflare certs: HTTP %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("decode Cloudflare JWKS: %w", err)
	}
	next := map[string]*rsa.PublicKey{}
	for _, jwk := range doc.Keys {
		if jwk.Kty != "RSA" || jwk.Kid == "" || jwk.N == "" || jwk.E == "" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil || len(nb) < 256 {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil || len(eb) == 0 || len(eb) > 4 {
			continue
		}
		eVal := 0
		for _, b := range eb {
			eVal = (eVal << 8) | int(b)
		}
		if eVal < 3 || eVal%2 == 0 {
			continue
		}
		next[jwk.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nb),
			E: eVal,
		}
	}
	if len(next) == 0 {
		return errors.New("no valid RSA keys in Cloudflare JWKS")
	}
	v.mu.Lock()
	v.keys = next
	v.lastFetched = v.Now()
	v.mu.Unlock()
	return nil
}
