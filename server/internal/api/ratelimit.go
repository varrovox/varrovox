package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	authFailureWindow               = 5 * time.Minute
	authFailureMaxAttempts          = 30
	ipAccountFailureMaxAttempts     = 10
	accountFailureMaxAttempts       = 15
	passwordChangeFailureMaxAttempts = 10
	authMaxInflightPerKey           = 4
	authFailureMaxTracked           = 4096
	maxRateLimitKeyBytes            = 256
)

func boundRateLimitKey(raw string) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	if len(key) <= maxRateLimitKeyBytes {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return "sha256:" + hex.EncodeToString(sum[:])
}

type authFailureLimiter struct {
	mu          sync.Mutex
	window      time.Duration
	limit       int
	maxInflight int
	now         func() time.Time
	buckets     map[string][]time.Time
	inflight    map[string]int
}

func newAuthFailureLimiter() *authFailureLimiter {
	return newAuthFailureLimiterWithLimit(authFailureWindow, authFailureMaxAttempts)
}

func newAuthFailureLimiterWithLimit(window time.Duration, limit int) *authFailureLimiter {
	return &authFailureLimiter{
		window:      window,
		limit:       limit,
		maxInflight: authMaxInflightPerKey,
		now:         time.Now,
		buckets:     make(map[string][]time.Time),
		inflight:    make(map[string]int),
	}
}

func (l *authFailureLimiter) retryAfter(key string) (time.Duration, bool) {
	if l == nil || key == "" {
		return 0, false
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	ts := pruneTimestamps(l.buckets[key], cutoff)
	if len(ts) == 0 {
		delete(l.buckets, key)
	} else {
		l.buckets[key] = ts
	}
	inFlight := l.inflight[key]
	if len(ts)+inFlight < l.limit && (l.maxInflight <= 0 || inFlight < l.maxInflight) {
		return 0, false
	}
	var wait time.Duration
	if len(ts) > 0 && len(ts)+inFlight >= l.limit {
		wait = ts[0].Add(l.window).Sub(now)
	} else {
		wait = 2 * time.Second
	}
	if wait < time.Second {
		wait = time.Second
	}
	return wait, true
}

// tryBegin reserves an in-flight slot for an expensive auth check (such as Argon2id login) so
// concurrent request bursts cannot slip past the failure cap before the first verification finishes.
func (l *authFailureLimiter) tryBegin(key string) (wait time.Duration, allowed bool) {
	if l == nil || key == "" {
		return 0, true
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	ts := pruneTimestamps(l.buckets[key], cutoff)
	if len(ts) == 0 {
		delete(l.buckets, key)
	} else {
		l.buckets[key] = ts
	}
	inFlight := l.inflight[key]
	if len(ts)+inFlight >= l.limit {
		w := time.Second
		if len(ts) > 0 {
			w = ts[0].Add(l.window).Sub(now)
		}
		if w < time.Second {
			w = time.Second
		}
		return w, false
	}
	if l.maxInflight > 0 && inFlight >= l.maxInflight {
		return 2 * time.Second, false
	}
	l.inflight[key] = inFlight + 1
	return 0, true
}

// end releases a previously reserved in-flight slot and records a failure atomically BEFORE
// decrementing inflight so no concurrent request can sneak through the transition window.
func (l *authFailureLimiter) end(key string, failed bool) {
	if l == nil || key == "" {
		return
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	if failed {
		l.recordFailureLocked(key, now, cutoff)
	}
	if n := l.inflight[key]; n <= 1 {
		delete(l.inflight, key)
	} else {
		l.inflight[key] = n - 1
	}
}

func (l *authFailureLimiter) recordFailure(key string) {
	if l == nil || key == "" {
		return
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.recordFailureLocked(key, now, cutoff)
}

func (l *authFailureLimiter) recordFailureLocked(key string, now, cutoff time.Time) {
	if _, exists := l.buckets[key]; !exists && len(l.buckets) >= authFailureMaxTracked {
		for k, v := range l.buckets {
			pruned := pruneTimestamps(v, cutoff)
			if len(pruned) == 0 {
				delete(l.buckets, k)
			} else {
				l.buckets[k] = pruned
			}
		}
		if len(l.buckets) >= authFailureMaxTracked {
			// Preferentially evict non-saturated buckets (lowest failure count, then oldest activity)
			// so a spray across 4096 fresh keys can never evict an actively locked-out bucket.
			var victimKey string
			victimSaturated := true
			victimCount := 0
			var victimAt time.Time
			hasVictim := false

			for k, v := range l.buckets {
				if len(v) == 0 {
					victimKey = k
					hasVictim = true
					break
				}
				sat := len(v) >= l.limit
				cnt := len(v)
				last := v[len(v)-1]
				if !hasVictim ||
					(victimSaturated && !sat) ||
					(sat == victimSaturated && (cnt < victimCount || (cnt == victimCount && last.Before(victimAt)))) {
					victimKey = k
					victimSaturated = sat
					victimCount = cnt
					victimAt = last
					hasVictim = true
				}
			}
			if hasVictim {
				delete(l.buckets, victimKey)
			}
		}
	}
	ts := pruneTimestamps(l.buckets[key], cutoff)
	ts = append(ts, now)
	l.buckets[key] = ts
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return ts
	}
	if i >= len(ts) {
		return nil
	}
	return append([]time.Time(nil), ts[i:]...)
}

func (s *Server) clientRateLimitKey(r *http.Request) string {
	// Only inspect proxy-forwarded client IP headers when the direct TCP peer is trusted.
	if s.Auth != nil && s.Auth.PeerTrusted(r.RemoteAddr) {
		// Only trust CF-Connecting-IP when running behind Cloudflare Access and a single header line is present;
		// generic reverse proxies (nginx, Caddy, Traefik, Tailscale) forward client-supplied CF-Connecting-IP untouched.
		if s.Auth.Mode == "cloudflare" {
			if cfVals := r.Header.Values("CF-Connecting-IP"); len(cfVals) == 1 {
				if cfIP := strings.TrimSpace(cfVals[0]); cfIP != "" {
					if addr, err := netip.ParseAddr(cfIP); err == nil {
						return addr.Unmap().String()
					}
				}
			}
		}
		if xffVals := r.Header.Values("X-Forwarded-For"); len(xffVals) > 0 {
			parts := strings.Split(strings.Join(xffVals, ","), ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				addr, err := netip.ParseAddr(cand)
				if err != nil {
					// Fail closed on malformed/unparseable XFF hops rather than walking past them
					// into attacker-supplied entries further left.
					break
				}
				unmapped := addr.Unmap()
				if !s.Auth.PeerTrusted(net.JoinHostPort(unmapped.String(), "0")) {
					return unmapped.String()
				}
			}
		}
	}
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ap.Addr().Unmap().String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func writeRateLimited(w http.ResponseWriter, wait time.Duration, msg string) {
	secs := int(wait.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeErr(w, http.StatusTooManyRequests, fmt.Errorf("%s; retry in %ds", msg, secs))
}

func (s *Server) checkAuthRateLimit(w http.ResponseWriter, r *http.Request) bool {
	if s.authLimiter == nil {
		return true
	}
	if wait, limited := s.authLimiter.retryAfter(s.clientRateLimitKey(r)); limited {
		writeRateLimited(w, wait, "too many failed authentication attempts")
		return false
	}
	return true
}

func (s *Server) recordAuthFailure(r *http.Request) {
	if s.authLimiter != nil {
		s.authLimiter.recordFailure(s.clientRateLimitKey(r))
	}
}

func (s *Server) beginAuthAttempt(w http.ResponseWriter, r *http.Request) (finish func(failed bool), ok bool) {
	if s.authLimiter == nil {
		return func(bool) {}, true
	}
	key := s.clientRateLimitKey(r)
	wait, allowed := s.authLimiter.tryBegin(key)
	if !allowed {
		writeRateLimited(w, wait, "too many authentication attempts")
		return nil, false
	}
	done := false
	return func(failed bool) {
		if done {
			return
		}
		done = true
		s.authLimiter.end(key, failed)
	}, true
}

func (s *Server) beginIPAccountAttempt(w http.ResponseWriter, r *http.Request, userID string) (finish func(failed bool), ok bool) {
	if s.ipAccountLimiter == nil {
		return func(bool) {}, true
	}
	normUser := boundRateLimitKey(userID)
	if normUser == "" {
		return func(bool) {}, true
	}
	key := s.clientRateLimitKey(r) + "\x00" + normUser
	wait, allowed := s.ipAccountLimiter.tryBegin(key)
	if !allowed {
		writeRateLimited(w, wait, "too many failed sign-in attempts for this account from your network")
		return nil, false
	}
	done := false
	return func(failed bool) {
		if done {
			return
		}
		done = true
		s.ipAccountLimiter.end(key, failed)
	}, true
}

func (s *Server) beginAccountAttempt(w http.ResponseWriter, userID string) (finish func(failed bool), ok bool) {
	if s.accountLimiter == nil {
		return func(bool) {}, true
	}
	key := boundRateLimitKey(userID)
	if key == "" {
		return func(bool) {}, true
	}
	wait, allowed := s.accountLimiter.tryBegin(key)
	if !allowed {
		writeRateLimited(w, wait, "too many failed sign-in attempts for this account")
		return nil, false
	}
	done := false
	return func(failed bool) {
		if done {
			return
		}
		done = true
		s.accountLimiter.end(key, failed)
	}, true
}

func (s *Server) beginPasswordChangeAttempt(w http.ResponseWriter, userID string) (finish func(failed bool), ok bool) {
	if s.passwordChangeLimiter == nil {
		return func(bool) {}, true
	}
	key := boundRateLimitKey(userID)
	if key == "" {
		return func(bool) {}, true
	}
	wait, allowed := s.passwordChangeLimiter.tryBegin(key)
	if !allowed {
		writeRateLimited(w, wait, "too many failed password change attempts")
		return nil, false
	}
	done := false
	return func(failed bool) {
		if done {
			return
		}
		done = true
		s.passwordChangeLimiter.end(key, failed)
	}, true
}
