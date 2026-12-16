package api

import (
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
	authFailureWindow      = 5 * time.Minute
	authFailureMaxAttempts = 30
	authFailureMaxTracked  = 4096
)

type authFailureLimiter struct {
	mu      sync.Mutex
	window  time.Duration
	limit   int
	now     func() time.Time
	buckets map[string][]time.Time
}

func newAuthFailureLimiter() *authFailureLimiter {
	return &authFailureLimiter{
		window:  authFailureWindow,
		limit:   authFailureMaxAttempts,
		now:     time.Now,
		buckets: make(map[string][]time.Time),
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
		return 0, false
	}
	l.buckets[key] = ts
	if len(ts) < l.limit {
		return 0, false
	}
	wait := ts[0].Add(l.window).Sub(now)
	if wait < time.Second {
		wait = time.Second
	}
	return wait, true
}

func (l *authFailureLimiter) recordFailure(key string) {
	if l == nil || key == "" {
		return
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) >= authFailureMaxTracked {
		for k, v := range l.buckets {
			pruned := pruneTimestamps(v, cutoff)
			if len(pruned) == 0 {
				delete(l.buckets, k)
			} else {
				l.buckets[k] = pruned
			}
		}
		if len(l.buckets) >= authFailureMaxTracked {
			// Evict the bucket with the oldest most-recent activity (LRU) so actively
			// rate-limited attacker buckets aren't evicted randomly during an IP-spray.
			var oldestKey string
			var oldestAt time.Time
			hasOldest := false
			for k, v := range l.buckets {
				if len(v) == 0 {
					oldestKey = k
					hasOldest = true
					break
				}
				last := v[len(v)-1]
				if !hasOldest || last.Before(oldestAt) {
					oldestKey = k
					oldestAt = last
					hasOldest = true
				}
			}
			if hasOldest {
				delete(l.buckets, oldestKey)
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

func (s *Server) checkAuthRateLimit(w http.ResponseWriter, r *http.Request) bool {
	if s.authLimiter == nil {
		return true
	}
	if wait, limited := s.authLimiter.retryAfter(s.clientRateLimitKey(r)); limited {
		secs := int(wait.Seconds())
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeErr(w, http.StatusTooManyRequests, fmt.Errorf("too many failed authentication attempts; retry in %ds", secs))
		return false
	}
	return true
}

func (s *Server) recordAuthFailure(r *http.Request) {
	if s.authLimiter != nil {
		s.authLimiter.recordFailure(s.clientRateLimitKey(r))
	}
}
