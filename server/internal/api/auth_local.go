package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/model"
)

const (
	argon2AttemptTimeout = 10 * time.Second
	maxLoginIDBytes      = 254
)

// setupCodeAlphabet has 32 symbols and omits the ones that are easy to misread in a log line (0/O, 1/I).
const (
	setupCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	setupCodeLen      = 12
)

// newSetupCode returns a random one-time code (60 bits, formatted XXXX-XXXX-XXXX) that gates
// first-run admin creation, so only someone who can read the server log can claim a fresh instance.
func newSetupCode() string {
	var raw [setupCodeLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("generate setup code: %v", err))
	}
	var b strings.Builder
	for i, c := range raw {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(setupCodeAlphabet[int(c)%len(setupCodeAlphabet)])
	}
	return b.String()
}

func normalizeSetupCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		if strings.ContainsRune(setupCodeAlphabet, r) {
			return r
		}
		return -1
	}, code)
}

// SetupCode returns the code required by POST /api/auth/setup. It lives in memory only and
// changes on every start; the server prints it at startup while first-run setup is pending.
func (s *Server) SetupCode() string {
	return s.setupCode
}

func (s *Server) validSetupCode(code string) bool {
	want := normalizeSetupCode(s.setupCode)
	got := normalizeSetupCode(code)
	return len(want) == setupCodeLen && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func handleArgon2ContextErr(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if r.Context().Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		w.Header().Set("Retry-After", "2")
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("authentication service busy; please retry"))
	}
	return true
}

func (s *Server) effectiveRequestHost(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if s.trustForwardedHeaders(r.RemoteAddr) {
		if hostVals := r.Header.Values("X-Forwarded-Host"); len(hostVals) > 0 {
			xfHost := strings.TrimSpace(strings.Join(hostVals, ","))
			if i := strings.LastIndexByte(xfHost, ','); i >= 0 {
				xfHost = strings.TrimSpace(xfHost[i+1:])
			}
			if isValidOriginHost(xfHost) {
				host = xfHost
			}
		}
	}
	return strings.ToLower(host)
}

func (s *Server) isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if s.trustForwardedHeaders(r.RemoteAddr) {
		if protoVals := r.Header.Values("X-Forwarded-Proto"); len(protoVals) > 0 {
			xfProto := strings.TrimSpace(strings.Join(protoVals, ","))
			if i := strings.LastIndexByte(xfProto, ','); i >= 0 {
				xfProto = strings.TrimSpace(xfProto[i+1:])
			}
			if strings.EqualFold(xfProto, "https") {
				return true
			}
		}
	}
	// Only infer HTTPS from VARROVOX_PUBLIC_URL when the request actually arrived for that public host,
	// so direct LAN HTTP access (e.g. http://192.168.1.50:8080) still receives a usable cookie.
	if pub := strings.TrimSpace(s.Cfg.PublicURL); pub != "" {
		if u, err := url.Parse(pub); err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != "" {
			if strings.EqualFold(s.effectiveRequestHost(r), u.Host) {
				return true
			}
		}
	}
	return false
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string, maxAge time.Duration) {
	if maxAge <= 0 {
		maxAge = db.DefaultSessionTTL
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPSRequest(r),
		MaxAge:   int(maxAge / time.Second),
	})
}

func (s *Server) replaceSessionCookie(w http.ResponseWriter, r *http.Request, newRawToken string, maxAge time.Duration) {
	if old, err := r.Cookie(auth.SessionCookieName); err == nil {
		oldVal := strings.TrimSpace(old.Value)
		if oldVal != "" && oldVal != newRawToken && s.DB != nil {
			_ = s.DB.DeleteSessionByToken(oldVal)
		}
	}
	s.setSessionCookie(w, r, newRawToken, maxAge)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isHTTPSRequest(r),
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

func isPublicAuthAPIPath(cleanPath string) bool {
	switch cleanPath {
	case "/api/health",
		"/api/auth/status",
		"/api/auth/setup",
		"/api/auth/login",
		"/api/auth/logout",
		"/api/auth/invite/inspect",
		"/api/auth/invite/accept":
		return true
	default:
		return false
	}
}

func (s *Server) shouldRateLimitAuth(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return true
	}
	return s.Auth != nil && s.Auth.Mode == "cloudflare" &&
		(strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion")) != "" || hasNonEmptyCookie(r, "CF_Authorization"))
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rateLimitAuth := s.shouldRateLimitAuth(r)
	if rateLimitAuth && !s.checkAuthRateLimit(w, r) {
		return
	}

	setupRequired, recoveryRequired, err := s.Auth.LocalSetupState()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to inspect auth state"))
		return
	}

	resp := map[string]any{
		"auth_mode":         s.Auth.Mode,
		"authenticated":     false,
		"setup_required":    setupRequired,
		"recovery_required": recoveryRequired,
	}
	if setupRequired && s.DB != nil {
		if hasDefault, derr := s.DB.HasDefaultUserData(); derr == nil {
			resp["can_migrate_default"] = hasDefault
		}
	}

	user, authErr := s.Auth.Authenticate(r)
	if authErr == nil && user.Authenticated {
		if user.SessionRefreshed {
			if c, cerr := r.Cookie(auth.SessionCookieName); cerr == nil && strings.TrimSpace(c.Value) != "" {
				s.setSessionCookie(w, r, c.Value, db.DefaultSessionTTL)
			}
		}
		resp["authenticated"] = true
		resp["user"] = user.CurrentUserInfo
	} else if rateLimitAuth {
		s.recordAuthFailure(r)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("local authentication is not enabled"))
		return
	}
	finishIP, ok := s.beginAuthAttempt(w, r)
	if !ok {
		return
	}
	ipFailed := false
	defer func() { finishIP(ipFailed) }()

	var req struct {
		ID             string `json:"id"`
		DisplayName    string `json:"display_name"`
		Password       string `json:"password"`
		SetupCode      string `json:"setup_code"`
		MigrateDefault *bool  `json:"migrate_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		ipFailed = true
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}

	// Checked again under setupMu below; this early pass keeps the 409 for finished setups
	// and rejects callers without the code before any other input is examined.
	if pending, _, serr := s.Auth.LocalSetupState(); serr != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to inspect setup state"))
		return
	} else if !pending {
		ipFailed = true
		writeErr(w, http.StatusConflict, fmt.Errorf("initial setup has already been completed"))
		return
	}
	if !s.validSetupCode(req.SetupCode) {
		ipFailed = true
		writeErr(w, http.StatusForbidden, fmt.Errorf("setup code is missing or incorrect — find the current code in the server log (it changes on every restart)"))
		return
	}

	id, err := auth.ValidateUserID(req.ID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	name := auth.ClampDisplayName(req.DisplayName)
	if name == "" {
		if i := strings.Index(id, "@"); i > 0 {
			name = id[:i]
		} else {
			name = id
		}
	}

	s.setupMu.Lock()
	defer s.setupMu.Unlock()

	setupRequired, _, err := s.Auth.LocalSetupState()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to inspect setup state"))
		return
	}
	if !setupRequired {
		ipFailed = true
		writeErr(w, http.StatusConflict, fmt.Errorf("initial setup has already been completed"))
		return
	}

	hashCtx, cancelHash := context.WithTimeout(r.Context(), argon2AttemptTimeout)
	hash, err := auth.HashPasswordContext(hashCtx, req.Password)
	cancelHash()
	if err != nil {
		if handleArgon2ContextErr(w, r, err) {
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to secure password"))
		return
	}

	row, err := s.DB.CreateInitialAdmin(db.UserRow{
		ID:          id,
		DisplayName: name,
		Role:        "admin",
		AllowedTags: []string{},
	}, hash)
	if err != nil {
		if errors.Is(err, db.ErrUserExists) {
			ipFailed = true
			writeErr(w, http.StatusConflict, fmt.Errorf("initial setup has already been completed"))
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to create admin account"))
		return
	}

	migrateDefault := req.MigrateDefault == nil || *req.MigrateDefault
	migrated := false
	if migrateDefault {
		if hasData, herr := s.DB.HasDefaultUserData(); herr == nil && hasData {
			if merr := s.DB.MigrateDefaultUserData(row.ID); merr == nil {
				migrated = true
			}
		} else {
			_ = s.DB.PurgeDefaultUser()
		}
	} else {
		// Still remove the legacy 'default' row/credentials so no undeletable zombie admin remains.
		_ = s.DB.PurgeDefaultUser()
	}

	_, rawSess, err := s.DB.CreateSessionForPasswordHash(row.ID, hash, r.UserAgent(), db.DefaultSessionTTL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to start session"))
		return
	}
	s.replaceSessionCookie(w, r, rawSess, db.DefaultSessionTTL)
	u := s.Auth.UserFromRow(row)
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":               true,
		"user":             u.CurrentUserInfo,
		"migrated_default": migrated,
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("local authentication is not enabled"))
		return
	}
	finishIP, ok := s.beginAuthAttempt(w, r)
	if !ok {
		return
	}
	ipFailed := false
	defer func() { finishIP(ipFailed) }()

	var req struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		ipFailed = true
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	rawID := strings.TrimSpace(req.ID)
	if rawID == "" {
		rawID = strings.TrimSpace(req.Username)
	}
	id := strings.ToLower(rawID)
	if id == "" || req.Password == "" {
		ipFailed = true
		writeErr(w, http.StatusBadRequest, fmt.Errorf("username and password are required"))
		return
	}

	const invalidCredMsg = "invalid username or password"
	if len(id) > maxLoginIDBytes {
		verifyCtx, cancelVerify := context.WithTimeout(r.Context(), argon2AttemptTimeout)
		auth.DummyVerifyContext(verifyCtx, req.Password)
		verifyErr := verifyCtx.Err()
		cancelVerify()
		if handleArgon2ContextErr(w, r, verifyErr) {
			return
		}
		ipFailed = true
		writeErr(w, http.StatusUnauthorized, errors.New(invalidCredMsg))
		return
	}

	// Enforce per-(IP, account) rate limiting BEFORE the global per-account limiter so a single
	// remote IP exhausts its own bucket first and cannot globally lock out another network.
	finishIPAcct, ok := s.beginIPAccountAttempt(w, r, id)
	if !ok {
		return
	}
	ipAcctFailed := false
	defer func() { finishIPAcct(ipAcctFailed) }()

	finishAcct, ok := s.beginAccountAttempt(w, id)
	if !ok {
		return
	}
	acctFailed := false
	defer func() { finishAcct(acctFailed) }()

	if id == model.DefaultUserID {
		verifyCtx, cancelVerify := context.WithTimeout(r.Context(), argon2AttemptTimeout)
		auth.DummyVerifyContext(verifyCtx, req.Password)
		verifyErr := verifyCtx.Err()
		cancelVerify()
		if handleArgon2ContextErr(w, r, verifyErr) {
			return
		}
		ipFailed = true
		ipAcctFailed = true
		acctFailed = true
		writeErr(w, http.StatusUnauthorized, errors.New(invalidCredMsg))
		return
	}

	row, err := s.DB.GetUser(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to sign in"))
		return
	}
	if row == nil || row.PasswordHash == "" {
		verifyCtx, cancelVerify := context.WithTimeout(r.Context(), argon2AttemptTimeout)
		auth.DummyVerifyContext(verifyCtx, req.Password)
		verifyErr := verifyCtx.Err()
		cancelVerify()
		if handleArgon2ContextErr(w, r, verifyErr) {
			return
		}
		ipFailed = true
		ipAcctFailed = true
		acctFailed = true
		writeErr(w, http.StatusUnauthorized, errors.New(invalidCredMsg))
		return
	}

	verifyCtx, cancelVerify := context.WithTimeout(r.Context(), argon2AttemptTimeout)
	valid, err := auth.VerifyPasswordContext(verifyCtx, req.Password, row.PasswordHash)
	cancelVerify()
	if handleArgon2ContextErr(w, r, err) {
		return
	}
	if err != nil || !valid {
		ipFailed = true
		ipAcctFailed = true
		acctFailed = true
		writeErr(w, http.StatusUnauthorized, errors.New(invalidCredMsg))
		return
	}

	_, rawSess, err := s.DB.CreateSessionForPasswordHash(row.ID, row.PasswordHash, r.UserAgent(), db.DefaultSessionTTL)
	if err != nil {
		if errors.Is(err, db.ErrUserNotFound) || errors.Is(err, db.ErrPasswordChanged) {
			ipFailed = true
			ipAcctFailed = true
			acctFailed = true
			writeErr(w, http.StatusUnauthorized, errors.New(invalidCredMsg))
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to create session"))
		return
	}
	s.replaceSessionCookie(w, r, rawSess, db.DefaultSessionTTL)
	u := s.Auth.UserFromRow(row)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": u.CurrentUserInfo,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if c, err := r.Cookie(auth.SessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" && s.DB != nil {
		_ = s.DB.DeleteSessionByToken(c.Value)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogoutAll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("local authentication is not enabled"))
		return
	}
	u := auth.FromContext(r.Context())
	if u.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot manage login sessions; use an interactive session"))
		return
	}
	var req struct {
		KeepCurrent bool `json:"keep_current"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.KeepCurrent && u.SessionID != "" {
		if err := s.DB.DeleteOtherUserSessions(u.ID, u.SessionID); err != nil {
			writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to sign out other devices")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kept_current": true})
		return
	}
	if err := s.DB.DeleteUserSessions(u.ID); err != nil {
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to sign out sessions")
		return
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kept_current": false})
}

func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("local authentication is not enabled"))
		return
	}
	u := auth.FromContext(r.Context())
	if u.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot change passwords; use an interactive session"))
		return
	}
	finishIP, ok := s.beginAuthAttempt(w, r)
	if !ok {
		return
	}
	ipFailed := false
	defer func() { finishIP(ipFailed) }()

	finishAcct, ok := s.beginPasswordChangeAttempt(w, u.ID)
	if !ok {
		return
	}
	acctFailed := false
	defer func() { finishAcct(acctFailed) }()

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	if req.CurrentPassword == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("current password is required"))
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	row, err := s.DB.GetUser(u.ID)
	if err != nil || row == nil {
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to load account")
		return
	}
	verifyCtx, cancelVerify := context.WithTimeout(r.Context(), argon2AttemptTimeout)
	valid, err := auth.VerifyPasswordContext(verifyCtx, req.CurrentPassword, row.PasswordHash)
	cancelVerify()
	if handleArgon2ContextErr(w, r, err) {
		return
	}
	if err != nil || !valid {
		ipFailed = true
		acctFailed = true
		writeErr(w, http.StatusUnauthorized, fmt.Errorf("current password is incorrect"))
		return
	}

	hashCtx, cancelHash := context.WithTimeout(r.Context(), argon2AttemptTimeout)
	newHash, err := auth.HashPasswordContext(hashCtx, req.NewPassword)
	cancelHash()
	if err != nil {
		if handleArgon2ContextErr(w, r, err) {
			return
		}
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to update password")
		return
	}
	if err := s.DB.ChangeUserPassword(u.ID, row.PasswordHash, newHash, u.SessionID); err != nil {
		if errors.Is(err, db.ErrSessionRevoked) {
			s.clearSessionCookie(w, r)
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("session expired — please sign in again"))
			return
		}
		if errors.Is(err, db.ErrPasswordChanged) || errors.Is(err, db.ErrUserNotFound) {
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("account credentials changed — please sign in again"))
			return
		}
		writeSafeErr(w, http.StatusInternalServerError, u, err, "failed to update password")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleInspectAuthInvite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("local authentication is not enabled"))
		return
	}
	if !s.checkAuthRateLimit(w, r) {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.recordAuthFailure(r)
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	token := strings.TrimSpace(req.Token)
	inv, err := s.DB.LookupActiveAuthInvite(token)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to check invite"))
		return
	}
	if inv == nil {
		s.recordAuthFailure(r)
		writeErr(w, http.StatusNotFound, db.ErrInviteNotFound)
		return
	}
	row, err := s.DB.GetUser(inv.UserID)
	if err != nil || row == nil {
		s.recordAuthFailure(r)
		writeErr(w, http.StatusNotFound, db.ErrInviteNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":        true,
		"user_id":      row.ID,
		"display_name": row.DisplayName,
		"purpose":      inv.Purpose,
		"expires_at":   inv.ExpiresAt,
	})
}

func (s *Server) handleAcceptAuthInvite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("local authentication is not enabled"))
		return
	}
	finishIP, ok := s.beginAuthAttempt(w, r)
	if !ok {
		return
	}
	ipFailed := false
	defer func() { finishIP(ipFailed) }()

	var req struct {
		Token       string `json:"token"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		ipFailed = true
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	req.Token = strings.TrimSpace(req.Token)
	if req.Token == "" {
		ipFailed = true
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invite token is required"))
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		ipFailed = true
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Verify invite exists before spending Argon2id work on bogus tokens.
	inv, err := s.DB.LookupActiveAuthInvite(req.Token)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to verify invite"))
		return
	}
	if inv == nil {
		ipFailed = true
		writeErr(w, http.StatusNotFound, db.ErrInviteNotFound)
		return
	}

	hashCtx, cancelHash := context.WithTimeout(r.Context(), argon2AttemptTimeout)
	hash, err := auth.HashPasswordContext(hashCtx, req.Password)
	cancelHash()
	if err != nil {
		if handleArgon2ContextErr(w, r, err) {
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to secure password"))
		return
	}

	row, err := s.DB.ConsumeAuthInviteAndSetPassword(req.Token, hash, auth.ClampDisplayName(req.DisplayName))
	if err != nil {
		if errors.Is(err, db.ErrInviteNotFound) {
			ipFailed = true
			writeErr(w, http.StatusNotFound, db.ErrInviteNotFound)
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to accept invite"))
		return
	}

	_, rawSess, err := s.DB.CreateSessionForPasswordHash(row.ID, hash, r.UserAgent(), db.DefaultSessionTTL)
	if err != nil {
		if errors.Is(err, db.ErrUserNotFound) || errors.Is(err, db.ErrPasswordChanged) {
			writeErr(w, http.StatusConflict, fmt.Errorf("account credentials changed — please sign in"))
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to create session"))
		return
	}
	s.replaceSessionCookie(w, r, rawSess, db.DefaultSessionTTL)
	u := s.Auth.UserFromRow(row)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": u.CurrentUserInfo,
	})
}

func (s *Server) handleCreateUserInvite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if actor.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot create invite links; use an interactive session"))
		return
	}
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invite links are only available in built-in local authentication mode"))
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if id == "" || id == model.DefaultUserID {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid user id is required"))
		return
	}
	if id == actor.ID {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("use Change password to update your own password"))
		return
	}
	if s.Auth.IsEnvAdmin(id) && !actor.EnvAdmin {
		writeErr(w, http.StatusForbidden, fmt.Errorf("cannot manage credentials for an env-pinned admin"))
		return
	}
	target, err := s.DB.GetUser(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("user %q not found", id))
		return
	}

	var req struct {
		Purpose       string `json:"purpose"`
		ExpiresInDays int    `json:"expires_in_days"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	purpose := strings.ToLower(strings.TrimSpace(req.Purpose))
	if purpose == "" {
		if target.HasPassword {
			purpose = "reset"
		} else {
			purpose = "invite"
		}
	}
	if purpose != "invite" && purpose != "reset" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("purpose must be 'invite' or 'reset'"))
		return
	}
	ttl := db.DefaultInviteTTL
	if req.ExpiresInDays > 0 {
		days := req.ExpiresInDays
		if days > 30 {
			days = 30
		}
		ttl = time.Duration(days) * 24 * time.Hour
	}

	inv, rawToken, err := s.DB.CreateAuthInvite(id, purpose, actor.ID, ttl)
	if err != nil {
		if errors.Is(err, db.ErrUserNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	inviteURL := s.requestOrigin(r) + "/#/invite/" + rawToken
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         inv.ID,
		"user_id":    inv.UserID,
		"purpose":    inv.Purpose,
		"expires_at": inv.ExpiresAt,
		"invite_url": inviteURL,
		"token":      rawToken,
	})
}

func (s *Server) handleAdminSetUserPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if actor.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot set user passwords; use an interactive session"))
		return
	}
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("passwords are only available in built-in local authentication mode"))
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if id == "" || id == model.DefaultUserID {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid user id is required"))
		return
	}
	if id == actor.ID {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("use Change password to update your own password"))
		return
	}
	if s.Auth.IsEnvAdmin(id) && !actor.EnvAdmin {
		writeErr(w, http.StatusForbidden, fmt.Errorf("cannot manage credentials for an env-pinned admin"))
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	target, err := s.DB.GetUser(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("user %q not found", id))
		return
	}
	hashCtx, cancelHash := context.WithTimeout(r.Context(), argon2AttemptTimeout)
	hash, err := auth.HashPasswordContext(hashCtx, req.Password)
	cancelHash()
	if err != nil {
		if handleArgon2ContextErr(w, r, err) {
			return
		}
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("failed to secure password"))
		return
	}
	if err := s.DB.SetUserPassword(id, hash, true, ""); err != nil {
		if errors.Is(err, db.ErrUserNotFound) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if actor.TokenID != "" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("API tokens cannot revoke login sessions; use an interactive session"))
		return
	}
	if s.Auth.Mode != "local" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("sessions are only available in built-in local authentication mode"))
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if id == "" || id == model.DefaultUserID {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid user id is required"))
		return
	}
	if s.Auth.IsEnvAdmin(id) && !actor.EnvAdmin && id != actor.ID {
		writeErr(w, http.StatusForbidden, fmt.Errorf("cannot revoke sessions for an env-pinned admin"))
		return
	}
	keepSessionID := ""
	if id == actor.ID {
		keepSessionID = actor.SessionID
	}
	if err := s.DB.RevokeUserSessionsAndInvites(id, keepSessionID); err != nil {
		if errors.Is(err, db.ErrUserNotFound) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("user %q not found", id))
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
