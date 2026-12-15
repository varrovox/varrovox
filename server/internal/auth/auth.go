package auth

import (
	"context"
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
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
)

const DefaultUserID = "default"

type User struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Role        string   `json:"role"` // "admin" | "reader"
	IsAdmin     bool     `json:"is_admin"`
	AllowedTags []string `json:"allowed_tags"` // empty means all books are visible
	CanDiscover bool     `json:"can_discover"`
	EnvAdmin    bool     `json:"env_admin,omitempty"`
	TokenID     string   `json:"token_id,omitempty"`
	TokenScope  string   `json:"token_scope,omitempty"` // "" (interactive) | "read" | "write"
}

func (u User) CanAccessTags(bookTags []string) bool {
	if u.IsAdmin || len(u.AllowedTags) == 0 {
		return true
	}
	allowed := map[string]bool{}
	for _, t := range u.AllowedTags {
		if norm := strings.ToLower(strings.TrimSpace(t)); norm != "" {
			allowed[norm] = true
		}
	}
	if len(allowed) == 0 {
		return true
	}
	for _, bt := range bookTags {
		if allowed[strings.ToLower(strings.TrimSpace(bt))] {
			return true
		}
	}
	return false
}

type ctxKey struct{}

func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

func FromContext(ctx context.Context) User {
	if u, ok := ctx.Value(ctxKey{}).(User); ok && u.ID != "" {
		return u
	}
	// Fail closed if auth middleware was bypassed: never escalate to admin.
	return User{
		ID:          "",
		DisplayName: "Unauthenticated",
		Role:        "reader",
		IsAdmin:     false,
		AllowedTags: []string{"__unauthenticated__"},
	}
}

// Authenticator resolves the authenticated User for each HTTP request.
type Authenticator struct {
	Mode              string // "none" | "cloudflare" | "proxy"
	ProxyUserHeader   string
	AdminEmails       map[string]bool
	DefaultReaderTags []string
	DB                *db.DB
	CFVerifier        *CFJWTVerifier
	// TrustedProxies are the peer networks allowed to assert identity via ProxyUserHeader.
	// Loopback peers are always trusted.
	TrustedProxies []netip.Prefix

	bootstrapMu sync.Mutex
}

func NewAuthenticator(cfg config.Config, database *db.DB) *Authenticator {
	mode := cfg.AuthMode
	if mode == "" {
		mode = "none"
	}
	admins := map[string]bool{}
	for _, e := range cfg.AdminUsers {
		admins[strings.ToLower(strings.TrimSpace(e))] = true
	}
	a := &Authenticator{
		Mode:              mode,
		ProxyUserHeader:   cfg.ProxyUserHeader,
		AdminEmails:       admins,
		DefaultReaderTags: append([]string(nil), cfg.DefaultReaderTags...),
		DB:                database,
	}
	for _, raw := range cfg.TrustedProxies {
		if p, err := config.ParseProxyPrefix(raw); err == nil {
			a.TrustedProxies = append(a.TrustedProxies, p)
		}
	}
	if mode == "cloudflare" {
		a.CFVerifier = NewCFJWTVerifier(cfg.CFAccessTeamDomain, cfg.CFAccessAUD, nil)
	}
	return a
}

func (a *Authenticator) IsEnvAdmin(userID string) bool {
	return a.AdminEmails[strings.ToLower(strings.TrimSpace(userID))]
}

func parseBearerAuth(header string) (token string, present bool, err error) {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return "", false, nil
	}
	parts := strings.Fields(trimmed)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", true, errors.New("invalid Authorization header; expected 'Bearer <token>'")
	}
	return parts[1], true, nil
}

func (a *Authenticator) authenticateBearer(rawToken string) (User, error) {
	if a.DB == nil {
		return User{}, errors.New("API token authentication unavailable")
	}
	tok, err := a.DB.LookupActiveAPIToken(rawToken)
	if err != nil {
		return User{}, fmt.Errorf("verify API token: %w", err)
	}
	if tok == nil {
		return User{}, errors.New("invalid or expired API token")
	}
	if tok.UserID == DefaultUserID && a.Mode != "" && a.Mode != "none" {
		return User{}, fmt.Errorf("reserved user id %q is not permitted in %s auth mode", DefaultUserID, a.Mode)
	}
	row, err := a.DB.GetUser(tok.UserID)
	if err != nil {
		return User{}, fmt.Errorf("load API token user: %w", err)
	}
	if row == nil {
		return User{}, errors.New("API token owner no longer exists")
	}
	envAdmin := a.IsEnvAdmin(row.ID)
	isLocalDefault := (a.Mode == "" || a.Mode == "none") && row.ID == DefaultUserID
	isAdmin := row.Role == "admin" || envAdmin || isLocalDefault
	role := "reader"
	if isAdmin {
		role = "admin"
	}
	tags := row.AllowedTags
	if tags == nil {
		tags = []string{}
	}
	canDiscover := isAdmin || row.CanDiscover
	a.DB.TouchAPITokenUsed(tok.ID)
	return User{
		ID:          row.ID,
		DisplayName: row.DisplayName,
		Role:        role,
		IsAdmin:     isAdmin,
		AllowedTags: tags,
		CanDiscover: canDiscover,
		EnvAdmin:    envAdmin,
		TokenID:     tok.ID,
		TokenScope:  tok.Scope,
	}, nil
}

func (a *Authenticator) Authenticate(r *http.Request) (User, error) {
	if rawToken, present, err := parseBearerAuth(r.Header.Get("Authorization")); present {
		if err != nil {
			return User{}, err
		}
		return a.authenticateBearer(rawToken)
	}
	switch a.Mode {
	case "none", "":
		return a.resolveDBUser(DefaultUserID, "Local Admin", true)
	case "proxy":
		hdr := a.ProxyUserHeader
		if hdr == "" {
			hdr = "Cf-Access-Authenticated-User-Email"
		}
		// The header is only as trustworthy as whoever set it: accept it solely from the
		// reverse proxy, never from a client that can reach this port directly.
		if !a.peerTrusted(r.RemoteAddr) {
			return User{}, errors.New("proxy auth header not accepted from this client address (set VARROVOX_TRUSTED_PROXIES to your reverse proxy's IP/CIDR)")
		}
		email := strings.ToLower(strings.TrimSpace(r.Header.Get(hdr)))
		if email == "" {
			return User{}, fmt.Errorf("missing authentication header %s", hdr)
		}
		if email == DefaultUserID {
			return User{}, fmt.Errorf("reserved user id %q", DefaultUserID)
		}
		return a.resolveDBUser(email, defaultDisplayName(email), a.IsEnvAdmin(email))
	case "cloudflare":
		if a.CFVerifier == nil {
			return User{}, errors.New("cloudflare verifier not configured")
		}
		token := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion"))
		if token == "" {
			if c, err := r.Cookie("CF_Authorization"); err == nil {
				token = strings.TrimSpace(c.Value)
			}
		}
		if token == "" {
			return User{}, errors.New("missing Cloudflare Access JWT")
		}
		email, err := a.CFVerifier.Verify(token)
		if err != nil {
			return User{}, fmt.Errorf("invalid Cloudflare Access token: %w", err)
		}
		if strings.ToLower(strings.TrimSpace(email)) == DefaultUserID {
			return User{}, fmt.Errorf("reserved user id %q", DefaultUserID)
		}
		return a.resolveDBUser(email, defaultDisplayName(email), a.IsEnvAdmin(email))
	default:
		return User{}, fmt.Errorf("unsupported auth mode %q", a.Mode)
	}
}

func (a *Authenticator) peerTrusted(remoteAddr string) bool {
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	addr := ap.Addr().Unmap()
	if addr.IsLoopback() {
		return true
	}
	for _, p := range a.TrustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (a *Authenticator) resolveDBUser(id, defaultName string, envAdmin bool) (User, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if a.DB == nil {
		role := "reader"
		if envAdmin || id == DefaultUserID {
			role = "admin"
		}
		return User{
			ID:          id,
			DisplayName: defaultName,
			Role:        role,
			IsAdmin:     role == "admin",
			AllowedTags: []string{},
			CanDiscover: true,
			EnvAdmin:    envAdmin,
		}, nil
	}

	// Bootstrap safety: if multi-user mode has no VARROVOX_ADMIN_USERS and no admin in DB yet,
	// promote the very first authenticated user to admin (serialized to prevent TOCTOU races).
	forceAdmin := envAdmin || id == DefaultUserID
	defaultRole := "reader"
	var row *db.UserRow
	var err error
	if forceAdmin {
		defaultRole = "admin"
		row, err = a.DB.EnsureUser(id, defaultName, defaultRole, a.DefaultReaderTags, forceAdmin)
	} else if len(a.AdminEmails) == 0 {
		a.bootstrapMu.Lock()
		if hasAdmin, checkErr := a.DB.HasAnyAdmin(); checkErr == nil && !hasAdmin {
			defaultRole = "admin"
		}
		row, err = a.DB.EnsureUser(id, defaultName, defaultRole, a.DefaultReaderTags, forceAdmin)
		a.bootstrapMu.Unlock()
	} else {
		row, err = a.DB.EnsureUser(id, defaultName, defaultRole, a.DefaultReaderTags, forceAdmin)
	}
	if err != nil {
		return User{}, err
	}
	isAdmin := row.Role == "admin" || forceAdmin
	role := row.Role
	if isAdmin {
		role = "admin"
	}
	tags := row.AllowedTags
	if tags == nil {
		tags = []string{}
	}
	canDiscover := isAdmin || row.CanDiscover
	return User{
		ID:          row.ID,
		DisplayName: row.DisplayName,
		Role:        role,
		IsAdmin:     isAdmin,
		AllowedTags: tags,
		CanDiscover: canDiscover,
		EnvAdmin:    envAdmin,
	}, nil
}

func defaultDisplayName(email string) string {
	if email == DefaultUserID {
		return "Local Admin"
	}
	if i := strings.Index(email, "@"); i > 0 {
		return email[:i]
	}
	return email
}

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
		client = &http.Client{Timeout: 8 * time.Second}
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

// SetStaticKeys injects public keys directly (useful for unit tests).
func (v *CFJWTVerifier) SetStaticKeys(keys map[string]*rsa.PublicKey) {
	v.mu.Lock()
	v.keys = keys
	v.lastFetched = v.Now()
	v.mu.Unlock()
}

func (v *CFJWTVerifier) Verify(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed JWT")
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", fmt.Errorf("decode JWT header: %w", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return "", fmt.Errorf("parse JWT header: %w", err)
	}
	if hdr.Alg != "RS256" {
		return "", fmt.Errorf("unsupported JWT alg %q", hdr.Alg)
	}
	if hdr.Kid == "" {
		return "", errors.New("missing JWT kid")
	}

	pub, err := v.getKey(hdr.Kid)
	if err != nil {
		return "", err
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", fmt.Errorf("decode JWT signature: %w", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sigBytes); err != nil {
		return "", errors.New("JWT signature verification failed")
	}

	payBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode JWT payload: %w", err)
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
		return "", fmt.Errorf("parse JWT claims: %w", err)
	}

	now := v.Now().Unix()
	const skew = 30
	if claims.Exp <= 0 || now > claims.Exp+skew {
		return "", errors.New("JWT expired")
	}
	if claims.Nbf > 0 && now+skew < claims.Nbf {
		return "", errors.New("JWT not yet valid")
	}
	if v.TeamDomain != "" {
		wantIss := "https://" + v.TeamDomain
		if strings.TrimSuffix(claims.Iss, "/") != wantIss {
			return "", fmt.Errorf("unexpected JWT issuer %q", claims.Iss)
		}
	}
	if v.Audience != "" && !matchesAudience(claims.Aud, v.Audience) {
		return "", errors.New("JWT audience mismatch")
	}
	if strings.TrimSpace(claims.CommonName) != "" {
		return "", errors.New("Cloudflare service token requires an API bearer token")
	}

	ident := strings.ToLower(strings.TrimSpace(claims.Email))
	if ident == "" {
		ident = strings.ToLower(strings.TrimSpace(claims.Sub))
	}
	if ident == "" {
		return "", errors.New("JWT missing email and sub")
	}
	return ident, nil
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

func (v *CFJWTVerifier) getKey(kid string) (*rsa.PublicKey, error) {
	now := v.Now()
	v.mu.RLock()
	k := v.keys[kid]
	fresh := !v.lastFetched.IsZero() && now.Sub(v.lastFetched) < 30*time.Minute
	recentlyTried := !v.lastAttempt.IsZero() && now.Sub(v.lastAttempt) < 30*time.Second
	v.mu.RUnlock()
	if k != nil && fresh {
		return k, nil
	}
	if recentlyTried {
		if k != nil {
			return k, nil
		}
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}
	if v.CertsURL == "" {
		if k != nil {
			return k, nil
		}
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}

	// Coalesce concurrent refreshes and enforce unknown-kid cooldown to prevent outbound JWKS amplification.
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	now = v.Now()
	v.mu.RLock()
	k = v.keys[kid]
	fresh = !v.lastFetched.IsZero() && now.Sub(v.lastFetched) < 30*time.Minute
	recentlyTried = !v.lastAttempt.IsZero() && now.Sub(v.lastAttempt) < 30*time.Second
	v.mu.RUnlock()
	if k != nil && fresh {
		return k, nil
	}
	if recentlyTried {
		if k != nil {
			return k, nil
		}
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}

	if err := v.refreshKeys(); err != nil {
		// Fall back to cached key if transient fetch failed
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
		if err != nil {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil {
			continue
		}
		eVal := 0
		for _, b := range eb {
			eVal = (eVal << 8) | int(b)
		}
		if eVal <= 0 {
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
