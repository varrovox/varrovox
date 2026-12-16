package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"github.com/varrovox/varrovox/server/internal/config"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/model"
)

type User struct {
	model.CurrentUserInfo
	Authenticated bool  `json:"-"`
	ExpiresAt     int64 `json:"-"` // optional JWT exp (Unix seconds) for long-lived stream revalidation
}

func (u User) CanAccessTags(bookTags []string) bool {
	if !u.Authenticated {
		return false
	}
	return model.CanAccessTags(u.IsAdmin, u.AllowedTags, bookTags)
}

type ctxKey struct{}

func WithUser(ctx context.Context, u User) context.Context {
	if u.ID != "" {
		u.Authenticated = true
	}
	return context.WithValue(ctx, ctxKey{}, u)
}

func FromContext(ctx context.Context) User {
	if u, ok := ctx.Value(ctxKey{}).(User); ok && u.Authenticated && u.ID != "" {
		return u
	}
	// Fail closed if auth middleware was bypassed: never escalate to admin.
	return User{
		CurrentUserInfo: model.CurrentUserInfo{
			DisplayName: "Unauthenticated",
			Role:        "reader",
			AllowedTags: []string{},
		},
		Authenticated: false,
	}
}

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
	if a == nil {
		return false
	}
	return a.AdminEmails[strings.ToLower(strings.TrimSpace(userID))]
}

func (a *Authenticator) UserFromRow(row *db.UserRow) User {
	if row == nil {
		return User{}
	}
	envAdmin := a.IsEnvAdmin(row.ID)
	isLocalDefault := a != nil && (a.Mode == "" || a.Mode == "none") && row.ID == model.DefaultUserID
	isAdmin := row.Role == "admin" || envAdmin || isLocalDefault
	role := "reader"
	if isAdmin {
		role = "admin"
	}
	tags := row.AllowedTags
	if tags == nil {
		tags = []string{}
	}
	return User{
		CurrentUserInfo: model.CurrentUserInfo{
			ID:          row.ID,
			DisplayName: row.DisplayName,
			Role:        role,
			IsAdmin:     isAdmin,
			AllowedTags: tags,
			CanDiscover: isAdmin || row.CanDiscover,
			EnvAdmin:    envAdmin,
		},
		Authenticated: true,
	}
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
	if tok.UserID == model.DefaultUserID && a.Mode != "" && a.Mode != "none" {
		return User{}, fmt.Errorf("reserved user id %q is not permitted in %s auth mode", model.DefaultUserID, a.Mode)
	}
	row, err := a.DB.GetUser(tok.UserID)
	if err != nil {
		return User{}, fmt.Errorf("load API token user: %w", err)
	}
	if row == nil {
		return User{}, errors.New("API token owner no longer exists")
	}
	u := a.UserFromRow(row)
	u.TokenID = tok.ID
	u.TokenScope = tok.Scope
	a.DB.TouchAPITokenUsed(tok.ID)
	return u, nil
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
		return a.resolveDBUser(model.DefaultUserID, "Local Admin", true)
	case "proxy":
		hdr := a.ProxyUserHeader
		if hdr == "" {
			hdr = "Cf-Access-Authenticated-User-Email"
		}
		// The header is only as trustworthy as whoever set it: accept it solely from the
		// reverse proxy, never from a client that can reach this port directly.
		if !a.PeerTrusted(r.RemoteAddr) {
			return User{}, errors.New("proxy auth header not accepted from this client address (set VARROVOX_TRUSTED_PROXIES to your reverse proxy's IP/CIDR)")
		}
		vals := r.Header.Values(hdr)
		if len(vals) == 0 {
			return User{}, fmt.Errorf("missing authentication header %s", hdr)
		}
		// Fail closed if multiple identity headers or comma-joined values were forwarded.
		if len(vals) > 1 || strings.Contains(vals[0], ",") {
			return User{}, fmt.Errorf("ambiguous authentication header %s", hdr)
		}
		email := strings.ToLower(strings.TrimSpace(vals[0]))
		if email == "" {
			return User{}, fmt.Errorf("missing authentication header %s", hdr)
		}
		if email == model.DefaultUserID {
			return User{}, fmt.Errorf("reserved user id %q", model.DefaultUserID)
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
		email, exp, err := a.CFVerifier.VerifyWithExpiry(token)
		if err != nil {
			return User{}, fmt.Errorf("invalid Cloudflare Access token: %w", err)
		}
		if strings.ToLower(strings.TrimSpace(email)) == model.DefaultUserID {
			return User{}, fmt.Errorf("reserved user id %q", model.DefaultUserID)
		}
		u, err := a.resolveDBUser(email, defaultDisplayName(email), a.IsEnvAdmin(email))
		if err != nil {
			return User{}, err
		}
		u.ExpiresAt = exp
		return u, nil
	default:
		return User{}, fmt.Errorf("unsupported auth mode %q", a.Mode)
	}
}

func (a *Authenticator) PeerTrusted(remoteAddr string) bool {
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
		if envAdmin || id == model.DefaultUserID {
			role = "admin"
		}
		return User{
			CurrentUserInfo: model.CurrentUserInfo{
				ID:          id,
				DisplayName: defaultName,
				Role:        role,
				IsAdmin:     role == "admin",
				AllowedTags: []string{},
				CanDiscover: true,
				EnvAdmin:    envAdmin,
			},
			Authenticated: true,
		}, nil
	}

	// Bootstrap safety: if multi-user mode has no VARROVOX_ADMIN_USERS and no admin in DB yet,
	// promote the very first authenticated user to admin (serialized to prevent TOCTOU races).
	forceAdmin := envAdmin || id == model.DefaultUserID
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
	u := a.UserFromRow(row)
	if forceAdmin {
		u.IsAdmin = true
		u.Role = "admin"
		u.CanDiscover = true
	}
	u.EnvAdmin = envAdmin
	return u, nil
}

func defaultDisplayName(email string) string {
	if email == model.DefaultUserID {
		return "Local Admin"
	}
	if i := strings.Index(email, "@"); i > 0 {
		return email[:i]
	}
	return email
}
