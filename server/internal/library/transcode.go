package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/fsutil"
)

const (
	transcodeJobTimeout      = 15 * time.Minute
	evictGraceWindow         = 60 * time.Second
	defaultMaxConcurrent     = 3
	defaultOrphanCancelGrace = 15 * time.Second
)

// ErrTranscodeBusy is returned when too many distinct audio tracks are transcoding concurrently.
var ErrTranscodeBusy = errors.New("audio transcoder busy; retry shortly")

type transcodeCall struct {
	done          chan struct{}
	waiters       int // coalesced secondary callers (for InflightWaiters)
	activeCallers int // total live callers (initiator + coalesced)
	orphanTimer   *time.Timer
	cancelFn      context.CancelFunc
	finished      bool
	path          string
	err           error
}

// TranscodeCache lazily transcodes incompatible external audio tracks (e.g. .wma, or .ogg on Safari)
// into faststart AAC .m4a files under <CacheDir>/transcode/, deduplicating concurrent Range requests
// via single-flight with a bounded semaphore, orphan cancellation, and mutex-serialized LRU eviction.
type TranscodeCache struct {
	dir               string
	maxBytes          int64
	MaxConcurrent     int
	OrphanCancelGrace time.Duration
	RunFn             func(ctx context.Context, srcPath, dstTmp string, bitRate, channels int) error

	semInit  sync.Once
	sem      chan struct{}
	mu       sync.Mutex
	inflight map[string]*transcodeCall
	evictMu  sync.Mutex
}

func NewTranscodeCache(cacheDir string, maxGB int) *TranscodeCache {
	if maxGB <= 0 {
		maxGB = 5
	}
	return &TranscodeCache{
		dir:               filepath.Join(cacheDir, "transcode"),
		maxBytes:          int64(maxGB) << 30,
		MaxConcurrent:     defaultMaxConcurrent,
		OrphanCancelGrace: defaultOrphanCancelGrace,
		RunFn:             defaultTranscodeAAC,
		inflight:          map[string]*transcodeCall{},
	}
}

func (c *TranscodeCache) maxConcurrent() int {
	if c.MaxConcurrent > 0 {
		return c.MaxConcurrent
	}
	return defaultMaxConcurrent
}

func (c *TranscodeCache) orphanGrace() time.Duration {
	if c.OrphanCancelGrace > 0 {
		return c.OrphanCancelGrace
	}
	return defaultOrphanCancelGrace
}

func (c *TranscodeCache) getSem() chan struct{} {
	c.semInit.Do(func() {
		c.sem = make(chan struct{}, c.maxConcurrent())
	})
	return c.sem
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
		"-protocol_whitelist", "file",
		"-format_whitelist", fsutil.AllowedAudioDemuxers,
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

func (c *TranscodeCache) releaseCaller(call *transcodeCall, wasWaiter bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wasWaiter && call.waiters > 0 {
		call.waiters--
	}
	if call.activeCallers > 0 {
		call.activeCallers--
	}
	if call.activeCallers == 0 && !call.finished && call.orphanTimer == nil {
		grace := c.orphanGrace()
		call.orphanTimer = time.AfterFunc(grace, func() {
			c.mu.Lock()
			cancel := call.cancelFn
			stillOrphaned := call.activeCallers == 0 && !call.finished
			call.orphanTimer = nil
			c.mu.Unlock()
			if stillOrphaned && cancel != nil {
				cancel()
			}
		})
	}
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
		call.activeCallers++
		if call.orphanTimer != nil {
			call.orphanTimer.Stop()
			call.orphanTimer = nil
		}
		c.mu.Unlock()
		defer c.releaseCaller(call, true)
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	maxInflight := c.maxConcurrent() * 2
	if maxInflight < 6 {
		maxInflight = 6
	}
	if len(c.inflight) >= maxInflight {
		c.mu.Unlock()
		return "", ErrTranscodeBusy
	}
	tctx, cancel := context.WithTimeout(context.Background(), transcodeJobTimeout)
	call := &transcodeCall{
		done:          make(chan struct{}),
		activeCallers: 1,
		cancelFn:      cancel,
	}
	c.inflight[key] = call
	c.mu.Unlock()
	defer c.releaseCaller(call, false)

	// Run the shared transcode in a goroutine with a bounded semaphore and orphan cancellation so
	// Caller 1 cancelling an initial browser Range probe never poisons Caller 2, while disconnected
	// bursts cannot run unbounded parallel 15-minute ffmpeg jobs.
	go func() {
		defer func() {
			cancel()
			c.mu.Lock()
			call.finished = true
			if call.orphanTimer != nil {
				call.orphanTimer.Stop()
				call.orphanTimer = nil
			}
			delete(c.inflight, key)
			c.mu.Unlock()
			close(call.done)
		}()

		sem := c.getSem()
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-tctx.Done():
			call.err = tctx.Err()
			return
		}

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
	var oldFiles []item
	var recentFiles []item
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
		if full == protectPath {
			continue
		}
		it := item{
			path: full,
			size: info.Size(),
			mt:   info.ModTime(),
		}
		if info.ModTime().After(cutoff) {
			recentFiles = append(recentFiles, it)
		} else {
			oldFiles = append(oldFiles, it)
		}
	}
	if total <= c.maxBytes {
		return
	}
	sort.Slice(oldFiles, func(i, j int) bool { return oldFiles[i].mt.Before(oldFiles[j].mt) })
	for _, f := range oldFiles {
		if total <= c.maxBytes {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
	// If burst transcodes still exceed 1.5x maxBytes, override the grace window for non-protected files.
	hardCap := c.maxBytes + c.maxBytes/2
	if total > hardCap && len(recentFiles) > 0 {
		sort.Slice(recentFiles, func(i, j int) bool { return recentFiles[i].mt.Before(recentFiles[j].mt) })
		for _, f := range recentFiles {
			if total <= hardCap {
				break
			}
			if os.Remove(f.path) == nil {
				total -= f.size
			}
		}
	}
}
