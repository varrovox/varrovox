package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const (
	transcodeJobTimeout = 15 * time.Minute
	evictGraceWindow    = 60 * time.Second
)

type transcodeCall struct {
	done    chan struct{}
	waiters int
	path    string
	err     error
}

// TranscodeCache lazily transcodes incompatible external audio tracks (e.g. .wma, or .ogg on Safari)
// into faststart AAC .m4a files under <CacheDir>/transcode/, deduplicating concurrent Range requests
// via single-flight with a detached transcode context (so an aborted browser Range probe never kills
// the shared ffmpeg job for waiting callers) and bounding disk usage via mutex-serialized LRU eviction.
type TranscodeCache struct {
	dir      string
	maxBytes int64
	RunFn    func(ctx context.Context, srcPath, dstTmp string, bitRate, channels int) error

	mu       sync.Mutex
	inflight map[string]*transcodeCall
	evictMu  sync.Mutex
}

func NewTranscodeCache(cacheDir string, maxGB int) *TranscodeCache {
	if maxGB <= 0 {
		maxGB = 5
	}
	return &TranscodeCache{
		dir:      filepath.Join(cacheDir, "transcode"),
		maxBytes: int64(maxGB) << 30,
		RunFn:    defaultTranscodeAAC,
		inflight: map[string]*transcodeCall{},
	}
}

func targetAACBitrate(bitRate, channels int) string {
	if channels >= 2 {
		if bitRate >= 192000 {
			return "192k"
		}
		if bitRate >= 160000 {
			return "160k"
		}
		return "128k"
	}
	if bitRate >= 128000 {
		return "128k"
	}
	return "96k"
}

func defaultTranscodeAAC(ctx context.Context, srcPath, dstTmp string, bitRate, channels int) error {
	targetBR := targetAACBitrate(bitRate, channels)
	cmd := exec.CommandContext(ctx,
		"ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-i", srcPath,
		"-vn", "-sn", "-dn", "-map", "0:a:0",
		"-c:a", "aac", "-b:a", targetBR,
		"-movflags", "+faststart",
		dstTmp,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg transcode failed: %w (%s)", err, string(out))
	}
	return nil
}

func (c *TranscodeCache) cacheKey(srcPath, fingerprint string) string {
	if fingerprint != "" {
		if len(fingerprint) > 40 {
			return fingerprint[:40]
		}
		return fingerprint
	}
	h := sha256.Sum256([]byte(srcPath))
	return hex.EncodeToString(h[:20])
}

// InflightWaiters returns the number of callers currently coalesced behind an in-flight transcode.
func (c *TranscodeCache) InflightWaiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for _, call := range c.inflight {
		total += call.waiters
	}
	return total
}

func (c *TranscodeCache) EnsureAAC(ctx context.Context, srcPath, fingerprint string, bitRate, channels int) (string, error) {
	targetBR := targetAACBitrate(bitRate, channels)
	key := c.cacheKey(srcPath, fingerprint) + "-" + targetBR
	dst := filepath.Join(c.dir, key+".m4a")
	if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(dst, now, now)
		return dst, nil
	}

	c.mu.Lock()
	if call, ok := c.inflight[key]; ok {
		call.waiters++
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			call.waiters--
			c.mu.Unlock()
		}()
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &transcodeCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	// Run the shared transcode in a goroutine with a detached bounded context so Caller 1
	// cancelling an initial browser Range probe never poisons Caller 2 waiting on call.done.
	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.inflight, key)
			c.mu.Unlock()
			close(call.done)
		}()

		if err := os.MkdirAll(c.dir, 0o755); err != nil {
			call.err = err
			return
		}
		tmp, err := os.CreateTemp(c.dir, ".transcode-*.tmp.m4a")
		if err != nil {
			call.err = err
			return
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()

		tctx, cancel := context.WithTimeout(context.Background(), transcodeJobTimeout)
		defer cancel()

		run := c.RunFn
		if run == nil {
			run = defaultTranscodeAAC
		}
		if err := run(tctx, srcPath, tmpPath, bitRate, channels); err != nil {
			_ = os.Remove(tmpPath)
			call.err = err
			return
		}
		if err := os.Rename(tmpPath, dst); err != nil {
			_ = os.Remove(tmpPath)
			call.err = err
			return
		}
		call.path = dst
		go c.evictLRU(dst)
	}()

	select {
	case <-call.done:
		return call.path, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *TranscodeCache) evictLRU(protectPath string) {
	if c.maxBytes <= 0 {
		return
	}
	c.evictMu.Lock()
	defer c.evictMu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		size int64
		mt   time.Time
	}
	var files []item
	var total int64
	cutoff := time.Now().Add(-evictGraceWindow)
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".m4a" || e.Name()[0] == '.' {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(c.dir, e.Name())
		total += info.Size()
		if full == protectPath || info.ModTime().After(cutoff) {
			continue
		}
		files = append(files, item{
			path: full,
			size: info.Size(),
			mt:   info.ModTime(),
		})
	}
	if total <= c.maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mt.Before(files[j].mt) })
	for _, f := range files {
		if total <= c.maxBytes {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}
