package discover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

type ttlEntry[V any] struct {
	val       V
	expiresAt time.Time
}

type ttlCache[K comparable, V any] struct {
	mu      sync.RWMutex
	entries map[K]ttlEntry[V]
	maxSize int
	ttl     time.Duration
}

func newTTLCache[K comparable, V any](maxSize int, ttl time.Duration) ttlCache[K, V] {
	return ttlCache[K, V]{
		entries: map[K]ttlEntry[V]{},
		maxSize: maxSize,
		ttl:     ttl,
	}
}

func (c *ttlCache[K, V]) get(key K) (V, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.entries == nil {
		var zero V
		return zero, false
	}
	e, ok := c.entries[key]
	if !ok || !time.Now().Before(e.expiresAt) {
		var zero V
		return zero, false
	}
	return e.val, true
}

func (c *ttlCache[K, V]) put(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[K]ttlEntry[V]{}
	}
	maxSz := c.maxSize
	if maxSz <= 0 {
		maxSz = maxWorkCacheSize
	}
	ttl := c.ttl
	if ttl <= 0 {
		ttl = workCacheTTL
	}
	if len(c.entries) >= maxSz {
		now := time.Now()
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxSz {
			c.entries = map[K]ttlEntry[V]{}
		}
	}
	c.entries[key] = ttlEntry[V]{
		val:       val,
		expiresAt: time.Now().Add(ttl),
	}
}

func IsAllowedUpstreamHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, domain := range []string{
		"openlibrary.org",
		"archive.org",
		"gutenberg.org",
		"audible.com",
		"audnex.us",
		"itunes.apple.com",
		"mzstatic.com",
		"m.media-amazon.com",
		"ssl-images-amazon.com",
	} {
		if h == domain || strings.HasSuffix(h, "."+domain) {
			return true
		}
	}
	return false
}

func isPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	return addr.IsGlobalUnicast()
}

func newSSRFHTTPClient(allowAnyPublicHost bool, maxIdle, maxIdlePerHost int) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if !isPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("blocked non-public upstream IP %s for %s", ipAddr.IP, host)
				}
			}
			for _, ipAddr := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				err = dialErr
			}
			if err == nil {
				err = fmt.Errorf("no routable public IP found for %s", host)
			}
			return nil, err
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   maxIdlePerHost,
	}
	return &http.Client{
		// No global Timeout here so per-operation context.WithTimeout governs long downloads/syncs.
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if allowAnyPublicHost {
				if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
					return fmt.Errorf("blocked redirect to unsupported scheme %q", req.URL.Scheme)
				}
				return nil
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("blocked redirect to non-HTTPS scheme %q", req.URL.Scheme)
			}
			if !IsAllowedUpstreamHost(req.URL.Hostname()) {
				return fmt.Errorf("blocked redirect to disallowed host %q", req.URL.Hostname())
			}
			return nil
		},
	}
}

func (s *Service) fetchJSON(ctx context.Context, timeout time.Duration, endpoint string, maxBytes int64, label string, dst any) error {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s HTTP %d", label, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(dst)
}
