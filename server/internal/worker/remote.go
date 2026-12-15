package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/library"
)

const (
	defaultLeaseTimeout = 60 * time.Second
	defaultOnlineTTL    = 45 * time.Second
	defaultClaimTimeout = 5 * time.Second
	DefaultStartupGrace = 10 * time.Second
	cancelledLeaseTTL   = 5 * time.Minute
	kokoroSampleRate    = 24000
)

var (
	ErrBrokerClosed    = errors.New("remote worker broker closed")
	ErrNoOnlineWorker  = errors.New("no eligible remote worker online")
	ErrNoWorkerClaimed = errors.New("remote worker did not claim chapter in time")
	ErrLeaseLost       = errors.New("remote worker lease expired")
	ErrLeaseNotFound   = errors.New("lease not found")
	ErrLeaseConflict   = errors.New("lease expired, cancelled, or unknown")
	ErrWorkerMismatch  = errors.New("worker id does not match lease")
)

// RetryableRemoteError wraps an error reported by a remote worker when fallback to LocalWorker is allowed.
type RetryableRemoteError struct {
	Err error
}

func (e *RetryableRemoteError) Error() string { return e.Err.Error() }
func (e *RetryableRemoteError) Unwrap() error { return e.Err }

// IsRetryableRemoteError reports whether err from RemoteBroker should trigger fallback to LocalWorker.
func IsRetryableRemoteError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNoOnlineWorker) || errors.Is(err, ErrNoWorkerClaimed) || errors.Is(err, ErrLeaseLost) {
		return true
	}
	var re *RetryableRemoteError
	return errors.As(err, &re)
}

// RemoteWorkerInfo summarizes a currently connected pull-based remote worker for /api/meta and UI status.
type RemoteWorkerInfo struct {
	WorkerID      string   `json:"worker_id"`
	Name          string   `json:"name"`
	Capabilities  []string `json:"capabilities,omitempty"`
	State         string   `json:"state"` // "idle" | "busy"
	ActiveSlug    string   `json:"active_slug,omitempty"`
	ActiveChapter int      `json:"active_chapter,omitempty"`
	LastSeenAt    string   `json:"last_seen_at"`
}

// ClaimRequest is posted by an agent to POST /worker/claim.
type ClaimRequest struct {
	WorkerID     string   `json:"worker_id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	WaitSec      int      `json:"wait_sec"`

	// WaitDuration overrides WaitSec when > 0 (used by unit tests for sub-second polls).
	WaitDuration time.Duration `json:"-"`
}

// LeaseAssignment is returned on HTTP 200 from POST /worker/claim.
type LeaseAssignment struct {
	LeaseID     string `json:"lease_id"`
	Kind        string `json:"kind"`
	Slug        string `json:"slug"`
	Chapter     int    `json:"chapter"`
	ChapterFile string `json:"chapter_file"`
	Title       string `json:"title"`
	Stem        string `json:"stem"`
	LeaseTTLSec int    `json:"lease_ttl_sec"`
	BundleURL   string `json:"bundle_url"`
}

// HeartbeatRequest is posted by an agent to POST /worker/leases/{id}/heartbeat.
type HeartbeatRequest struct {
	Event    string  `json:"event"`
	Percent  float64 `json:"percent"`
	Title    string  `json:"title"`
	ElapsedS float64 `json:"elapsed_s"`
}

// HeartbeatResponse is returned by POST /worker/leases/{id}/heartbeat.
type HeartbeatResponse struct {
	OK        bool `json:"ok"`
	Cancelled bool `json:"cancelled"`
}

// ChapterUploadMeta is the JSON "meta" part of POST /worker/leases/{id}/result.
type ChapterUploadMeta struct {
	File          string                     `json:"file"`
	Index         int                        `json:"index"`
	Title         string                     `json:"title"`
	Stem          string                     `json:"stem"`
	WavDurationMS int64                      `json:"wav_duration_ms"`
	DurationMS    int64                      `json:"duration_ms"`
	WallS         float64                    `json:"wall_s"`
	ChunksNew     int                        `json:"chunks_new"`
	ChunksCached  int                        `json:"chunks_cached"`
	Segments      []library.AlignmentSegment `json:"segments"`
}

// LeaseSnapshot is an immutable view of an active lease for HTTP handlers.
type LeaseSnapshot struct {
	ID          string
	WorkerID    string
	WorkerName  string
	Kind        string
	Slug        string
	Chapter     int
	ChapterFile string
	Title       string
	Stem        string
}

type remoteWorkerRecord struct {
	ID           string
	Name         string
	Capabilities map[string]bool
	CapList      []string
	LastSeen     time.Time
	ActiveLease  string
	ActiveSlug   string
	ActiveChap   int
}

type chapterTaskSpec struct {
	Kind        string
	Slug        string
	Chapter     int
	ChapterFile string
	Title       string
	Stem        string
	RequiredCap string
	OnProgress  ProgressFunc
}

type pendingTask struct {
	spec       chapterTaskSpec
	assignedCh chan *activeLease
	cancelled  bool
}

type claimWaiter struct {
	workerID string
	caps     map[string]bool
	ch       chan *activeLease
}

type leaseOutcome struct {
	Result    map[string]any
	Err       error
	Retryable bool
}

type activeLease struct {
	ID          string
	WorkerID    string
	WorkerName  string
	Kind        string
	Slug        string
	Chapter     int
	ChapterFile string
	Title       string
	Stem        string
	LeaseTTLSec int
	ExpiresAt   time.Time
	Cancelled   bool
	Committing  bool
	Done        bool
	Started     bool
	OnProgress  ProgressFunc

	progressMu     sync.Mutex
	progressClosed bool
	doneCh         chan leaseOutcome
}

func (l *activeLease) toAssignment() *LeaseAssignment {
	return &LeaseAssignment{
		LeaseID:     l.ID,
		Kind:        l.Kind,
		Slug:        l.Slug,
		Chapter:     l.Chapter,
		ChapterFile: l.ChapterFile,
		Title:       l.Title,
		Stem:        l.Stem,
		LeaseTTLSec: l.LeaseTTLSec,
		BundleURL:   "/worker/leases/" + l.ID + "/bundle",
	}
}

func (l *activeLease) toSnapshot() *LeaseSnapshot {
	return &LeaseSnapshot{
		ID:          l.ID,
		WorkerID:    l.WorkerID,
		WorkerName:  l.WorkerName,
		Kind:        l.Kind,
		Slug:        l.Slug,
		Chapter:     l.Chapter,
		ChapterFile: l.ChapterFile,
		Title:       l.Title,
		Stem:        l.Stem,
	}
}

// RemoteBroker coordinates pull-based remote render workers over /worker/* endpoints.
type RemoteBroker struct {
	booksDir     string
	lexiconsDir  string
	leaseTimeout time.Duration
	onlineTTL    time.Duration
	claimTimeout time.Duration
	startupGrace time.Duration
	startedAt    time.Time
	now          func() time.Time

	mu               sync.Mutex
	closed           bool
	closeCh          chan struct{}
	workers          map[string]*remoteWorkerRecord
	pending          []*pendingTask
	waiters          []*claimWaiter
	leases           map[string]*activeLease
	cancelledLeases  map[string]time.Time
	lastNotifiedSig  string
	onWorkersChanged func([]RemoteWorkerInfo)

	bookMuLock sync.Mutex
	bookLocks  map[string]*sync.Mutex
}

// NewRemoteBroker constructs a RemoteBroker backed by booksDir and lexiconsDir.
func NewRemoteBroker(booksDir, lexiconsDir string, leaseTimeout time.Duration) *RemoteBroker {
	if leaseTimeout <= 0 {
		leaseTimeout = defaultLeaseTimeout
	}
	return &RemoteBroker{
		booksDir:        booksDir,
		lexiconsDir:     lexiconsDir,
		leaseTimeout:    leaseTimeout,
		onlineTTL:       defaultOnlineTTL,
		claimTimeout:    defaultClaimTimeout,
		startedAt:       time.Now(),
		now:             time.Now,
		closeCh:         make(chan struct{}),
		workers:         map[string]*remoteWorkerRecord{},
		leases:          map[string]*activeLease{},
		cancelledLeases: map[string]time.Time{},
		bookLocks:       map[string]*sync.Mutex{},
	}
}

// SetStartupGrace configures how long after broker creation RenderChapter will wait for
// a remote worker to reconnect (e.g. after a server restart/redeploy) before falling back
// to the local worker.
func (b *RemoteBroker) SetStartupGrace(d time.Duration) {
	b.mu.Lock()
	b.startupGrace = d
	b.startedAt = b.now()
	b.mu.Unlock()
}

func (b *RemoteBroker) startupGraceRemainingLocked(now time.Time) time.Duration {
	if b.startupGrace <= 0 || b.startedAt.IsZero() {
		return 0
	}
	rem := b.startedAt.Add(b.startupGrace).Sub(now)
	if rem < 0 {
		return 0
	}
	return rem
}

// ShouldTryRemote reports whether HybridWorker should attempt remote dispatch — either
// because an eligible worker is online, or because the broker is still inside its post-boot
// reconnect grace window.
func (b *RemoteBroker) ShouldTryRemote(capability string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	now := b.now()
	return b.hasOnlineWorkerLocked(capability, now) || b.startupGraceRemainingLocked(now) > 0
}

// SetOnWorkersChanged registers a callback invoked outside broker locks whenever the online/busy
// state of connected remote workers changes.
func (b *RemoteBroker) SetOnWorkersChanged(fn func([]RemoteWorkerInfo)) {
	b.mu.Lock()
	b.onWorkersChanged = fn
	b.mu.Unlock()
}

// AudioOutDir validates slug and returns books/<slug>/out/audio.
func (b *RemoteBroker) AudioOutDir(slug string) (string, error) {
	if err := library.ValidateSlug(slug); err != nil {
		return "", err
	}
	return filepath.Join(b.booksDir, slug, "out", "audio"), nil
}

func (b *RemoteBroker) lockBook(slug string) *sync.Mutex {
	b.bookMuLock.Lock()
	defer b.bookMuLock.Unlock()
	m, ok := b.bookLocks[slug]
	if !ok {
		m = &sync.Mutex{}
		b.bookLocks[slug] = m
	}
	return m
}

func (b *RemoteBroker) isWorkerOnlineLocked(w *remoteWorkerRecord, now time.Time) bool {
	if w.ActiveLease != "" {
		return true
	}
	if w.LastSeen.IsZero() {
		return false
	}
	return now.Sub(w.LastSeen) <= b.onlineTTL
}

func (b *RemoteBroker) onlineWorkersLocked(now time.Time) []RemoteWorkerInfo {
	out := make([]RemoteWorkerInfo, 0, len(b.workers))
	for _, w := range b.workers {
		if !b.isWorkerOnlineLocked(w, now) {
			continue
		}
		state := "idle"
		if w.ActiveLease != "" {
			state = "busy"
		}
		caps := append([]string(nil), w.CapList...)
		out = append(out, RemoteWorkerInfo{
			WorkerID:      w.ID,
			Name:          w.Name,
			Capabilities:  caps,
			State:         state,
			ActiveSlug:    w.ActiveSlug,
			ActiveChapter: w.ActiveChap,
			LastSeenAt:    w.LastSeen.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkerID < out[j].WorkerID })
	return out
}

func workersSignature(list []RemoteWorkerInfo) string {
	var sb strings.Builder
	for _, w := range list {
		fmt.Fprintf(&sb, "%s|%s|%s|%s|%d;", w.WorkerID, w.Name, w.State, w.ActiveSlug, w.ActiveChapter)
	}
	return sb.String()
}

func (b *RemoteBroker) prepareWorkerNotifyLocked(now time.Time) (func([]RemoteWorkerInfo), []RemoteWorkerInfo) {
	if b.onWorkersChanged == nil {
		return nil, nil
	}
	list := b.onlineWorkersLocked(now)
	sig := workersSignature(list)
	if sig == b.lastNotifiedSig {
		return nil, nil
	}
	b.lastNotifiedSig = sig
	return b.onWorkersChanged, list
}

func (b *RemoteBroker) pruneCancelledLocked(now time.Time) {
	for id, ts := range b.cancelledLeases {
		if now.Sub(ts) > cancelledLeaseTTL {
			delete(b.cancelledLeases, id)
		}
	}
}

// OnlineWorkers returns a sorted snapshot of all currently online remote workers.
func (b *RemoteBroker) OnlineWorkers() []RemoteWorkerInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.onlineWorkersLocked(b.now())
}

// OnlineWorkerCount returns the number of currently online remote workers advertising `capability`.
func (b *RemoteBroker) OnlineWorkerCount(capability string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0
	}
	now := b.now()
	n := 0
	for _, w := range b.workers {
		if b.isWorkerOnlineLocked(w, now) && (capability == "" || w.Capabilities[capability]) {
			n++
		}
	}
	return n
}

// HasOnlineWorker reports whether at least one online worker advertises the given capability.
func (b *RemoteBroker) HasOnlineWorker(capability string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	return b.hasOnlineWorkerLocked(capability, b.now())
}

func (b *RemoteBroker) hasOnlineWorkerLocked(capability string, now time.Time) bool {
	for _, w := range b.workers {
		if !b.isWorkerOnlineLocked(w, now) {
			continue
		}
		if capability == "" || w.Capabilities[capability] {
			return true
		}
	}
	return false
}

func normalizeCaps(raw []string) (map[string]bool, []string) {
	m := make(map[string]bool, len(raw))
	list := make([]string, 0, len(raw))
	for _, c := range raw {
		c = strings.TrimSpace(c)
		if c == "" || m[c] {
			continue
		}
		m[c] = true
		list = append(list, c)
	}
	sort.Strings(list)
	return m, list
}

func (b *RemoteBroker) createLeaseLocked(w *remoteWorkerRecord, spec chapterTaskSpec, now time.Time) *activeLease {
	ttlSec := int(math.Ceil(b.leaseTimeout.Seconds()))
	if ttlSec < 1 {
		ttlSec = 1
	}
	lease := &activeLease{
		ID:          uuid.NewString(),
		WorkerID:    w.ID,
		WorkerName:  w.Name,
		Kind:        spec.Kind,
		Slug:        spec.Slug,
		Chapter:     spec.Chapter,
		ChapterFile: spec.ChapterFile,
		Title:       spec.Title,
		Stem:        spec.Stem,
		LeaseTTLSec: ttlSec,
		ExpiresAt:   now.Add(b.leaseTimeout),
		OnProgress:  spec.OnProgress,
		doneCh:      make(chan leaseOutcome, 1),
	}
	b.leases[lease.ID] = lease
	w.ActiveLease = lease.ID
	w.ActiveSlug = lease.Slug
	w.ActiveChap = lease.Chapter
	w.LastSeen = now
	return lease
}

func (b *RemoteBroker) clearWorkerLeaseLocked(workerID, leaseID string) {
	if w, ok := b.workers[workerID]; ok && w.ActiveLease == leaseID {
		w.ActiveLease = ""
		w.ActiveSlug = ""
		w.ActiveChap = 0
	}
}

// Claim registers worker presence and long-polls up to wait_sec (1..30, default 25) for a chapter lease.
// Returns (nil, nil) on idle timeout (HTTP 204 No Content).
func (b *RemoteBroker) Claim(ctx context.Context, req ClaimRequest) (*LeaseAssignment, error) {
	workerID := strings.TrimSpace(req.WorkerID)
	if workerID == "" || len(workerID) > 128 {
		return nil, fmt.Errorf("worker_id is required (1..128 chars)")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = workerID
	}
	if len(name) > 128 {
		name = name[:128]
	}

	waitDur := req.WaitDuration
	if waitDur <= 0 {
		waitSec := req.WaitSec
		if waitSec == 0 {
			waitSec = 25
		} else if waitSec < 1 {
			waitSec = 1
		} else if waitSec > 30 {
			waitSec = 30
		}
		waitDur = time.Duration(waitSec) * time.Second
	}

	capSet, capList := normalizeCaps(req.Capabilities)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ErrBrokerClosed
	}
	now := b.now()
	w, ok := b.workers[workerID]
	if !ok {
		w = &remoteWorkerRecord{ID: workerID}
		b.workers[workerID] = w
	}
	w.Name = name
	w.Capabilities = capSet
	w.CapList = capList
	w.LastSeen = now

	// Check if a pending chapter matches this worker's capabilities.
	for i, task := range b.pending {
		if task.cancelled {
			continue
		}
		if task.spec.RequiredCap == "" || capSet[task.spec.RequiredCap] {
			b.pending = append(b.pending[:i], b.pending[i+1:]...)
			lease := b.createLeaseLocked(w, task.spec, now)
			task.assignedCh <- lease
			cb, snap := b.prepareWorkerNotifyLocked(now)
			b.mu.Unlock()
			if cb != nil {
				cb(snap)
			}
			return lease.toAssignment(), nil
		}
	}

	waiter := &claimWaiter{
		workerID: workerID,
		caps:     capSet,
		ch:       make(chan *activeLease, 1),
	}
	b.waiters = append(b.waiters, waiter)
	cb, snap := b.prepareWorkerNotifyLocked(now)
	b.mu.Unlock()
	if cb != nil {
		cb(snap)
	}

	timer := time.NewTimer(waitDur)
	defer timer.Stop()

	removeWaiterLocked := func() {
		for i, wt := range b.waiters {
			if wt == waiter {
				b.waiters = append(b.waiters[:i], b.waiters[i+1:]...)
				break
			}
		}
	}

	select {
	case lease := <-waiter.ch:
		if lease == nil {
			return nil, ErrBrokerClosed
		}
		return lease.toAssignment(), nil

	case <-timer.C:
		b.mu.Lock()
		removeWaiterLocked()
		// Catch a lease handed off right as the poll timer fired.
		select {
		case lease := <-waiter.ch:
			b.mu.Unlock()
			if lease == nil {
				return nil, ErrBrokerClosed
			}
			return lease.toAssignment(), nil
		default:
		}
		if rec, ok := b.workers[workerID]; ok {
			rec.LastSeen = b.now()
		}
		b.mu.Unlock()
		return nil, nil

	case <-b.closeCh:
		b.mu.Lock()
		removeWaiterLocked()
		b.mu.Unlock()
		return nil, ErrBrokerClosed

	case <-ctx.Done():
		var orphanLease *activeLease
		b.mu.Lock()
		removeWaiterLocked()
		// If a lease was assigned right as the caller disconnected, fail it immediately
		// so RenderChapter can fall back without waiting for leaseTimeout.
		select {
		case lease := <-waiter.ch:
			if lease != nil && !lease.Done {
				orphanLease = lease
				lease.Done = true
				lease.Cancelled = true
				delete(b.leases, lease.ID)
				b.cancelledLeases[lease.ID] = b.now()
				b.clearWorkerLeaseLocked(lease.WorkerID, lease.ID)
			}
		default:
		}
		cb, snap := b.prepareWorkerNotifyLocked(b.now())
		b.mu.Unlock()
		if orphanLease != nil {
			orphanLease.progressMu.Lock()
			orphanLease.progressClosed = true
			orphanLease.progressMu.Unlock()
			orphanLease.doneCh <- leaseOutcome{Err: ErrLeaseLost, Retryable: true}
		}
		if cb != nil {
			cb(snap)
		}
		return nil, ctx.Err()
	}
}

// GetActiveLease verifies that leaseID exists, is active (not cancelled/expired/done),
// and matches workerID if workerID is non-empty.
func (b *RemoteBroker) GetActiveLease(leaseID, workerID string) (*LeaseSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	lease, ok := b.leases[leaseID]
	if !ok {
		if _, wasCancelled := b.cancelledLeases[leaseID]; wasCancelled {
			return nil, ErrLeaseConflict
		}
		return nil, ErrLeaseNotFound
	}
	if lease.Done || lease.Cancelled || !now.Before(lease.ExpiresAt) {
		return nil, ErrLeaseConflict
	}
	if workerID != "" && lease.WorkerID != workerID {
		return nil, ErrWorkerMismatch
	}
	return lease.toSnapshot(), nil
}

// Heartbeat extends the lease TTL, forwards progress events to onProgress, and reports cancellation.
func (b *RemoteBroker) Heartbeat(leaseID, workerID string, hb HeartbeatRequest) (HeartbeatResponse, error) {
	b.mu.Lock()
	now := b.now()
	b.pruneCancelledLocked(now)
	lease, ok := b.leases[leaseID]
	if !ok {
		if _, wasCancelled := b.cancelledLeases[leaseID]; wasCancelled {
			b.mu.Unlock()
			return HeartbeatResponse{OK: true, Cancelled: true}, nil
		}
		b.mu.Unlock()
		return HeartbeatResponse{}, ErrLeaseNotFound
	}
	if workerID != "" && lease.WorkerID != workerID {
		b.mu.Unlock()
		return HeartbeatResponse{}, ErrWorkerMismatch
	}
	if lease.Cancelled || lease.Done || (!lease.Committing && !now.Before(lease.ExpiresAt)) {
		b.mu.Unlock()
		return HeartbeatResponse{OK: true, Cancelled: true}, nil
	}

	lease.ExpiresAt = now.Add(b.leaseTimeout)
	if w, ok := b.workers[lease.WorkerID]; ok {
		w.LastSeen = now
	}
	needStart := false
	evName := strings.TrimSpace(hb.Event)
	if evName == "chapter_start" {
		lease.Started = true
	} else if evName == "chapter_progress" && !lease.Started {
		lease.Started = true
		needStart = true
	}
	chapter := lease.Chapter
	title := lease.Title
	chFile := lease.ChapterFile
	onProgress := lease.OnProgress
	b.mu.Unlock()

	if onProgress != nil && (evName == "chapter_start" || evName == "chapter_progress") {
		lease.progressMu.Lock()
		if !lease.progressClosed {
			if evName == "chapter_start" || needStart {
				onProgress(map[string]any{
					"event":    "chapter_start",
					"chapter":  float64(chapter),
					"progress": float64(1),
					"total":    float64(1),
					"title":    title,
					"file":     chFile,
				})
			}
			if evName == "chapter_progress" {
				pct := hb.Percent
				if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 {
					pct = 0
				} else if pct > 100 {
					pct = 100
				}
				onProgress(map[string]any{
					"event":   "chapter_progress",
					"chapter": float64(chapter),
					"percent": float64(pct),
					"title":   title,
				})
			}
		}
		lease.progressMu.Unlock()
	}

	return HeartbeatResponse{OK: true, Cancelled: false}, nil
}

// FailLease releases an active lease and notifies RenderChapter immediately.
func (b *RemoteBroker) FailLease(leaseID, workerID, errMsg string, retryable bool) error {
	b.mu.Lock()
	now := b.now()
	lease, ok := b.leases[leaseID]
	if !ok {
		b.mu.Unlock()
		return ErrLeaseConflict
	}
	if workerID != "" && lease.WorkerID != workerID {
		b.mu.Unlock()
		return ErrWorkerMismatch
	}
	if lease.Done || lease.Cancelled || lease.Committing {
		b.mu.Unlock()
		return ErrLeaseConflict
	}
	lease.Done = true
	delete(b.leases, leaseID)
	b.clearWorkerLeaseLocked(lease.WorkerID, leaseID)
	if w, ok := b.workers[lease.WorkerID]; ok {
		w.LastSeen = now
	}
	cb, snap := b.prepareWorkerNotifyLocked(now)
	b.mu.Unlock()

	lease.progressMu.Lock()
	lease.progressClosed = true
	lease.progressMu.Unlock()

	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		msg = "remote worker failed"
	}
	err := fmt.Errorf("remote worker (%s): %s", lease.WorkerName, msg)
	lease.doneCh <- leaseOutcome{Err: err, Retryable: retryable}

	if cb != nil {
		cb(snap)
	}
	return nil
}

// CommitResult atomically installs the uploaded chapter M4A (strictly at the server-derived path),
// removes any stale WAVs for that chapter, atomically merges alignment.json, fires chapter_done,
// and resolves RenderChapter.
func (b *RemoteBroker) CommitResult(leaseID, workerID, tmpM4APath string, meta ChapterUploadMeta) error {
	// First verify lease and capture server-derived slug/chapter before taking the per-book lock.
	snap, err := b.GetActiveLease(leaseID, workerID)
	if err != nil {
		if errors.Is(err, ErrLeaseNotFound) {
			return ErrLeaseConflict
		}
		return err
	}

	bookMu := b.lockBook(snap.Slug)
	bookMu.Lock()

	// Re-verify lease atomically under b.mu and mark Committing so lease expiry cannot race disk writes.
	b.mu.Lock()
	now := b.now()
	lease, ok := b.leases[leaseID]
	if !ok || lease.Done || lease.Cancelled || lease.Committing || !now.Before(lease.ExpiresAt) {
		b.mu.Unlock()
		bookMu.Unlock()
		return ErrLeaseConflict
	}
	if workerID != "" && lease.WorkerID != workerID {
		b.mu.Unlock()
		bookMu.Unlock()
		return ErrWorkerMismatch
	}
	lease.Committing = true
	b.mu.Unlock()

	releaseCommitting := func() {
		b.mu.Lock()
		lease.Committing = false
		b.mu.Unlock()
	}

	bookDir := filepath.Join(b.booksDir, lease.Slug)
	cfg, err := library.ReadBookToml(filepath.Join(bookDir, "book.toml"))
	if err != nil {
		releaseCommitting()
		bookMu.Unlock()
		return fmt.Errorf("read book.toml: %w", err)
	}

	// Strictly re-derive audio path from server lease record (never from client meta or filename).
	audioDir := filepath.Join(bookDir, "out", "audio")
	audioFileName := lease.Stem + ".m4a"
	if !library.IsSafeSubpath(audioDir, audioFileName) {
		releaseCommitting()
		bookMu.Unlock()
		return fmt.Errorf("unsafe derived audio path %q", audioFileName)
	}
	dstM4A := filepath.Join(audioDir, audioFileName)
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		releaseCommitting()
		bookMu.Unlock()
		return fmt.Errorf("mkdir out/audio: %w", err)
	}
	if err := os.Rename(tmpM4APath, dstM4A); err != nil {
		releaseCommitting()
		bookMu.Unlock()
		return fmt.Errorf("commit chapter m4a: %w", err)
	}

	// Remove stale WAV(s) from any earlier local render so package.py's existing_chapter_source()
	// always selects the freshly uploaded M4A over an outdated WAV.
	wavDir := filepath.Join(bookDir, "out", "wav")
	_ = os.Remove(filepath.Join(wavDir, lease.Stem+".wav"))
	_ = os.Remove(filepath.Join(wavDir, fmt.Sprintf("%02d.wav", lease.Chapter)))

	// Sanitize and clamp segments to actual encoded duration.
	segments := make([]library.AlignmentSegment, len(meta.Segments))
	for i, seg := range meta.Segments {
		if seg.StartMS < 0 {
			seg.StartMS = 0
		}
		if seg.EndMS < seg.StartMS {
			seg.EndMS = seg.StartMS
		}
		if meta.DurationMS > 0 {
			if seg.StartMS > meta.DurationMS {
				seg.StartMS = meta.DurationMS
			}
			if seg.EndMS > meta.DurationMS {
				seg.EndMS = meta.DurationMS
			}
		}
		segments[i] = seg
	}

	chapterRec := map[string]any{
		"index":           lease.Chapter,
		"title":           lease.Title,
		"file":            lease.ChapterFile,
		"stem":            lease.Stem,
		"audio":           "audio/" + audioFileName,
		"wav_duration_ms": meta.WavDurationMS,
		"duration_ms":     meta.DurationMS,
		"segments":        segments,
	}
	alignPath := filepath.Join(bookDir, "out", "alignment.json")
	if err := mergeAndWriteAlignment(alignPath, cfg, lease.ChapterFile, chapterRec); err != nil {
		releaseCommitting()
		bookMu.Unlock()
		return fmt.Errorf("merge alignment.json: %w", err)
	}
	bookMu.Unlock()

	// Finalize lease state.
	b.mu.Lock()
	doneNow := b.now()
	lease.Done = true
	lease.Committing = false
	delete(b.leases, leaseID)
	b.clearWorkerLeaseLocked(lease.WorkerID, leaseID)
	if w, ok := b.workers[lease.WorkerID]; ok {
		w.LastSeen = doneNow
	}
	onProgress := lease.OnProgress
	cb, workerSnap := b.prepareWorkerNotifyLocked(doneNow)
	b.mu.Unlock()

	if cb != nil {
		cb(workerSnap)
	}

	// Emit chapter_done synchronously before unblocking RenderChapter so jobs.go never races
	// with a callback after Render() returns.
	lease.progressMu.Lock()
	if !lease.progressClosed && onProgress != nil {
		onProgress(map[string]any{
			"event":         "chapter_done",
			"chapter":       float64(lease.Chapter),
			"total":         float64(1),
			"title":         lease.Title,
			"audio":         "audio/" + audioFileName,
			"duration_ms":   float64(meta.DurationMS),
			"segments":      float64(len(segments)),
			"wall_s":        meta.WallS,
			"chunks_new":    float64(meta.ChunksNew),
			"chunks_cached": float64(meta.ChunksCached),
			"worker_id":     lease.WorkerID,
			"worker_name":   lease.WorkerName,
		})
	}
	lease.progressClosed = true
	lease.progressMu.Unlock()

	audioS := float64(meta.DurationMS) / 1000.0
	realtimeX := 0.0
	if meta.WallS > 0 {
		realtimeX = math.Round((audioS/meta.WallS)*10) / 10
	}
	summary := map[string]any{
		"event":      "render_done",
		"chapters":   1,
		"audio_s":    math.Round(audioS*100) / 100,
		"wall_s":     math.Round(meta.WallS*100) / 100,
		"realtime_x": realtimeX,
		"alignment":  alignPath,
		"remote":     true,
		"worker":     lease.WorkerName,
	}
	lease.doneCh <- leaseOutcome{Result: summary}
	return nil
}

// mergeAndWriteAlignment mirrors varrovox/render.py's _merge_and_write_alignment atomically.
func mergeAndWriteAlignment(alignPath string, cfg library.BookConfig, updatedFile string, updatedRec map[string]any) error {
	unlock, err := lockAlignmentFile(filepath.Dir(alignPath))
	if err != nil {
		return fmt.Errorf("lock alignment.json: %w", err)
	}
	defer unlock()

	existingByFile := map[string]map[string]any{}
	if raw, err := os.ReadFile(alignPath); err == nil {
		var old struct {
			Chapters []map[string]any `json:"chapters"`
		}
		if json.Unmarshal(raw, &old) == nil {
			for _, ch := range old.Chapters {
				if fname, ok := ch["file"].(string); ok && fname != "" {
					existingByFile[fname] = ch
				}
			}
		}
	}

	existingByFile[updatedFile] = updatedRec

	ordered := make([]map[string]any, 0, len(cfg.Chapters))
	for idx, ch := range cfg.Chapters {
		rec, ok := existingByFile[ch.File]
		if !ok {
			continue
		}
		copied := make(map[string]any, len(rec)+2)
		for k, v := range rec {
			copied[k] = v
		}
		copied["index"] = idx + 1
		copied["title"] = ch.Title
		ordered = append(ordered, copied)
	}

	speed := cfg.Speed
	if speed <= 0 {
		speed = 1.0
	}
	doc := map[string]any{
		"version":     1,
		"sample_rate": kokoroSampleRate,
		"voice":       cfg.Voice,
		"lang":        cfg.Lang,
		"speed":       speed,
		"chapters":    ordered,
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return library.AtomicWriteFile(alignPath, encoded)
}

// RenderChapter dispatches a single 1-based chapter render to an online remote worker and blocks
// until it completes, fails, expires, or ctx is cancelled.
func (b *RemoteBroker) RenderChapter(ctx context.Context, slug string, chapterIdx int, onProgress ProgressFunc) (map[string]any, error) {
	if err := library.ValidateSlug(slug); err != nil {
		return nil, err
	}
	bookDir := filepath.Join(b.booksDir, slug)
	cfg, err := library.ReadBookToml(filepath.Join(bookDir, "book.toml"))
	if err != nil {
		return nil, fmt.Errorf("read book.toml: %w", err)
	}
	if chapterIdx < 1 || chapterIdx > len(cfg.Chapters) {
		return nil, fmt.Errorf("chapter %d out of range (1..%d)", chapterIdx, len(cfg.Chapters))
	}
	ch := cfg.Chapters[chapterIdx-1]
	scriptDir := filepath.Join(bookDir, "script")
	if ch.File == "" || strings.ContainsAny(ch.File, `/\`) || !library.IsSafeSubpath(scriptDir, ch.File) {
		return nil, fmt.Errorf("invalid chapter file %q", ch.File)
	}
	stem := strings.TrimSuffix(ch.File, filepath.Ext(ch.File))
	if stem == "" || !library.IsSafeSubpath(filepath.Join(bookDir, "out", "audio"), stem+".m4a") {
		return nil, fmt.Errorf("invalid chapter stem derived from %q", ch.File)
	}

	spec := chapterTaskSpec{
		Kind:        "render",
		Slug:        slug,
		Chapter:     chapterIdx,
		ChapterFile: ch.File,
		Title:       ch.Title,
		Stem:        stem,
		RequiredCap: "render",
		OnProgress:  onProgress,
	}

	var lease *activeLease
	var task *pendingTask

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ErrBrokerClosed
	}
	now := b.now()
	waitLimit := b.claimTimeout
	if !b.hasOnlineWorkerLocked("render", now) {
		graceRem := b.startupGraceRemainingLocked(now)
		if graceRem <= 0 {
			b.mu.Unlock()
			return nil, ErrNoOnlineWorker
		}
		waitLimit = graceRem
		log.Printf("[remote-worker] waiting up to %s after startup for a remote worker to reconnect (%s chapter %d)", graceRem.Round(time.Millisecond), slug, chapterIdx)
	}

	// Fast path: hand off immediately to an already-waiting long-poll claimant.
	for i, wt := range b.waiters {
		if wt.caps["render"] {
			w := b.workers[wt.workerID]
			if w == nil {
				continue
			}
			b.waiters = append(b.waiters[:i], b.waiters[i+1:]...)
			lease = b.createLeaseLocked(w, spec, now)
			wt.ch <- lease
			cb, snap := b.prepareWorkerNotifyLocked(now)
			b.mu.Unlock()
			if cb != nil {
				cb(snap)
			}
			break
		}
	}

	// Worker is online (e.g., finishing its previous HTTP response) but not yet in /worker/claim:
	// queue briefly for claimTimeout before falling back.
	if lease == nil {
		task = &pendingTask{
			spec:       spec,
			assignedCh: make(chan *activeLease, 1),
		}
		b.pending = append(b.pending, task)
		b.mu.Unlock()

		claimTimer := time.NewTimer(waitLimit)
		defer claimTimer.Stop()

		removePendingLocked := func() {
			task.cancelled = true
			for i, pt := range b.pending {
				if pt == task {
					b.pending = append(b.pending[:i], b.pending[i+1:]...)
					break
				}
			}
		}

		select {
		case lease = <-task.assignedCh:
			if lease == nil {
				return nil, ErrBrokerClosed
			}
		case <-claimTimer.C:
			b.mu.Lock()
			removePendingLocked()
			select {
			case lease = <-task.assignedCh:
			default:
			}
			b.mu.Unlock()
			if lease == nil {
				return nil, ErrNoWorkerClaimed
			}
		case <-ctx.Done():
			var orphan *activeLease
			b.mu.Lock()
			removePendingLocked()
			select {
			case orphan = <-task.assignedCh:
				if orphan != nil && !orphan.Done {
					orphan.Done = true
					orphan.Cancelled = true
					delete(b.leases, orphan.ID)
					b.cancelledLeases[orphan.ID] = b.now()
					b.clearWorkerLeaseLocked(orphan.WorkerID, orphan.ID)
				}
			default:
			}
			cb, snap := b.prepareWorkerNotifyLocked(b.now())
			b.mu.Unlock()
			if orphan != nil {
				orphan.progressMu.Lock()
				orphan.progressClosed = true
				orphan.progressMu.Unlock()
			}
			if cb != nil {
				cb(snap)
			}
			return nil, ctx.Err()
		case <-b.closeCh:
			b.mu.Lock()
			removePendingLocked()
			b.mu.Unlock()
			return nil, ErrBrokerClosed
		}
	}

	// Lease is active — wait for completion, cancellation, shutdown, or heartbeat expiry.
	return b.awaitLease(ctx, lease)
}

func (b *RemoteBroker) awaitLease(ctx context.Context, lease *activeLease) (map[string]any, error) {
	waitDur := b.leaseTimeout
	if waitDur <= 0 {
		waitDur = defaultLeaseTimeout
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()

	for {
		select {
		case out := <-lease.doneCh:
			if out.Err != nil {
				if out.Retryable {
					return nil, &RetryableRemoteError{Err: out.Err}
				}
				return nil, out.Err
			}
			return out.Result, nil

		case <-timer.C:
			b.mu.Lock()
			if lease.Done {
				b.mu.Unlock()
				out := <-lease.doneCh
				if out.Err != nil {
					if out.Retryable {
						return nil, &RetryableRemoteError{Err: out.Err}
					}
					return nil, out.Err
				}
				return out.Result, nil
			}
			if lease.Committing {
				// Upload rename + alignment merge is in flight; give it a moment to finish.
				b.mu.Unlock()
				timer.Reset(50 * time.Millisecond)
				continue
			}
			now := b.now()
			if rem := lease.ExpiresAt.Sub(now); rem > 0 {
				b.mu.Unlock()
				timer.Reset(rem)
				continue
			}
			// Lease expired without heartbeat.
			lease.Done = true
			lease.Cancelled = true
			delete(b.leases, lease.ID)
			b.cancelledLeases[lease.ID] = now
			b.clearWorkerLeaseLocked(lease.WorkerID, lease.ID)
			// Mark worker offline immediately so subsequent chapters fall back without waiting.
			if w, ok := b.workers[lease.WorkerID]; ok {
				w.LastSeen = time.Time{}
			}
			cb, snap := b.prepareWorkerNotifyLocked(now)
			b.mu.Unlock()

			lease.progressMu.Lock()
			lease.progressClosed = true
			lease.progressMu.Unlock()

			if cb != nil {
				cb(snap)
			}
			return nil, ErrLeaseLost

		case <-ctx.Done():
			b.mu.Lock()
			now := b.now()
			lease.Cancelled = true
			if !lease.Committing {
				lease.Done = true
				delete(b.leases, lease.ID)
				b.cancelledLeases[lease.ID] = now
				b.clearWorkerLeaseLocked(lease.WorkerID, lease.ID)
			}
			cb, snap := b.prepareWorkerNotifyLocked(now)
			b.mu.Unlock()

			lease.progressMu.Lock()
			lease.progressClosed = true
			lease.progressMu.Unlock()

			if cb != nil {
				cb(snap)
			}
			return nil, ctx.Err()

		case <-b.closeCh:
			b.mu.Lock()
			now := b.now()
			lease.Cancelled = true
			lease.Done = true
			delete(b.leases, lease.ID)
			b.cancelledLeases[lease.ID] = now
			b.clearWorkerLeaseLocked(lease.WorkerID, lease.ID)
			b.mu.Unlock()

			lease.progressMu.Lock()
			lease.progressClosed = true
			lease.progressMu.Unlock()

			return nil, ErrBrokerClosed
		}
	}
}

// Close shuts down the broker and unblocks all long-pollers and in-flight RenderChapter calls.
func (b *RemoteBroker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.closeCh)
	for _, wt := range b.waiters {
		close(wt.ch)
	}
	b.waiters = nil
	for _, pt := range b.pending {
		pt.cancelled = true
		close(pt.assignedCh)
	}
	b.pending = nil
	b.mu.Unlock()
	return nil
}

// ParallelChapterRenderer is an optional ConversionWorker extension that dispatches
// multiple chapters concurrently across online remote worker(s) and, when beneficial
// without introducing a slow straggler, the local fallback worker.
type ParallelChapterRenderer interface {
	RenderChaptersParallel(
		ctx context.Context,
		slug string,
		chapters []int,
		shouldPreempt func() bool,
		onProgress ProgressFunc,
	) (preempted bool, lastResult map[string]any, err error)
}

// HybridWorker wraps a LocalWorker and delegates single-chapter Render calls to an online
// RemoteBroker worker when available, automatically falling back to LocalWorker on disconnect,
// timeout, or retryable failure.
type HybridWorker struct {
	Local  ConversionWorker
	Broker *RemoteBroker
	// DisableLocalAssist, when true, prevents the local worker from concurrently assisting
	// while a remote worker is online (fallback on remote disconnect still applies).
	DisableLocalAssist bool
}

// NewHybridWorker returns a ConversionWorker combining a local fallback worker and remote broker.
func NewHybridWorker(local ConversionWorker, broker *RemoteBroker) *HybridWorker {
	return &HybridWorker{Local: local, Broker: broker}
}

func (h *HybridWorker) Extract(ctx context.Context, epubPath, slug string, force bool) (*ExtractResult, error) {
	return h.Local.Extract(ctx, epubPath, slug, force)
}

func (h *HybridWorker) ExtractWithOpts(ctx context.Context, opts ExtractOpts) (*ExtractResult, error) {
	if ext, ok := h.Local.(ExternalExtractor); ok {
		return ext.ExtractWithOpts(ctx, opts)
	}
	return h.Local.Extract(ctx, opts.EPUB, opts.Slug, opts.Force)
}

func (h *HybridWorker) ImportAudio(ctx context.Context, opts ImportAudioOpts, onProgress ProgressFunc) (*ExtractResult, error) {
	return h.Local.ImportAudio(ctx, opts, onProgress)
}

func (h *HybridWorker) Align(ctx context.Context, opts AlignOpts, onProgress ProgressFunc) (map[string]any, error) {
	return h.Local.Align(ctx, opts, onProgress)
}

func (h *HybridWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	return h.Local.Scan(ctx, slug)
}

func (h *HybridWorker) Prep(ctx context.Context, slug string, onProgress ProgressFunc) (json.RawMessage, error) {
	return h.Local.Prep(ctx, slug, onProgress)
}

func (h *HybridWorker) Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *SayOverride) (*SayResult, error) {
	return h.Local.Say(ctx, slug, text, raw, voice, lang, speed, outPath, override)
}

func (h *HybridWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*ProofResult, error) {
	return h.Local.Proof(ctx, slug, compare, outPath)
}

func (h *HybridWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress ProgressFunc) (*PackageResult, error) {
	return h.Local.Package(ctx, slug, m4b, mp3, readaloud, onProgress)
}

func (h *HybridWorker) PackageWithOpts(ctx context.Context, slug string, opts PackageOpts, onProgress ProgressFunc) (*PackageResult, error) {
	if ext, ok := h.Local.(ExternalPackager); ok {
		return ext.PackageWithOpts(ctx, slug, opts, onProgress)
	}
	return h.Local.Package(ctx, slug, opts.M4B, opts.MP3, opts.Readaloud, onProgress)
}

func (h *HybridWorker) localAssistEnabled() bool {
	if h.DisableLocalAssist || h.Local == nil {
		return false
	}
	for _, key := range []string{"VARROVOX_PARALLEL_LOCAL_ASSIST", "E2A_PARALLEL_LOCAL_ASSIST"} {
		if raw := strings.TrimSpace(strings.ToLower(os.Getenv(key))); raw != "" {
			return raw != "0" && raw != "false" && raw != "off" && raw != "no"
		}
	}
	return true
}

func (h *HybridWorker) chapterScriptSizes(slug string, chapters []int) map[int]int64 {
	sizes := make(map[int]int64, len(chapters))
	const defaultSize int64 = 1024
	for _, chIdx := range chapters {
		sizes[chIdx] = defaultSize
	}
	if h.Broker == nil || h.Broker.booksDir == "" {
		return sizes
	}
	bookDir := filepath.Join(h.Broker.booksDir, slug)
	cfg, err := library.ReadBookToml(filepath.Join(bookDir, "book.toml"))
	if err != nil {
		return sizes
	}
	for _, chIdx := range chapters {
		if chIdx < 1 || chIdx > len(cfg.Chapters) {
			continue
		}
		file := cfg.Chapters[chIdx-1].File
		if file == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(bookDir, "script", file)); err == nil && st.Size() > 0 {
			sizes[chIdx] = st.Size()
		}
	}
	return sizes
}

// pickLocalAssistIndex chooses a chapter from the tail of `queue` that the slower local GPU
// can complete before fast remote worker(s) finish the remaining chapters (straggler guard).
// Returns -1 when no chapter should be taken locally yet.
func pickLocalAssistIndex(queue []int, sizes map[int]int64, remoteSlots int) int {
	// Always keep at least 2 unstarted chapters ahead for remote worker(s) to stay fed.
	minQueue := max(3, remoteSlots+2)
	if len(queue) < minQueue {
		return -1
	}
	var totalBytes int64
	for _, chIdx := range queue {
		sz := sizes[chIdx]
		if sz <= 0 {
			sz = 1024
		}
		totalBytes += sz
	}
	// Remote worker (e.g. Apple M4 Pro ~30x RT) is typically ~5-6x faster than local fallback (~5.6x RT).
	// Scale budget down proportionally when multiple remote workers are active.
	divisor := int64(6 * max(remoteSlots, 1))
	maxLocalBytes := totalBytes / divisor
	if maxLocalBytes <= 0 {
		return -1
	}
	// Prefer the tail of the queue (never stealing queue[0], the next reading-order chapter).
	for i := len(queue) - 1; i >= 1; i-- {
		sz := sizes[queue[i]]
		if sz <= 0 {
			sz = 1024
		}
		if sz <= maxLocalBytes {
			return i
		}
	}
	return -1
}

// RenderChaptersParallel dispatches `chapters` concurrently across all online remote workers
// and (subject to a straggler guard) the local worker, preserving reading order on the fastest
// worker, graceful preemption, cancellation, and seamless local fallback if remote workers drop.
func (h *HybridWorker) RenderChaptersParallel(
	ctx context.Context,
	slug string,
	chapters []int,
	shouldPreempt func() bool,
	onProgress ProgressFunc,
) (bool, map[string]any, error) {
	if len(chapters) == 0 {
		return false, nil, nil
	}
	if len(chapters) == 1 || h.Broker == nil || !h.Broker.ShouldTryRemote("render") {
		var lastRes map[string]any
		for i, chIdx := range chapters {
			if i > 0 && shouldPreempt != nil && shouldPreempt() {
				return true, lastRes, nil
			}
			res, err := h.Render(ctx, slug, []int{chIdx}, onProgress)
			if err != nil {
				return false, lastRes, err
			}
			lastRes = res
		}
		return false, lastRes, nil
	}

	onlineRemote := h.Broker.OnlineWorkerCount("render")
	remoteSlots := max(onlineRemote, 1)
	if remoteSlots > len(chapters) {
		remoteSlots = len(chapters)
	}
	sizes := h.chapterScriptSizes(slug, chapters)
	localAssist := h.localAssistEnabled()

	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()

	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	queue := append([]int(nil), chapters...)
	remoteActive := remoteSlots
	remoteClaimedAny := onlineRemote > 0
	completedAny := false
	preempted := false
	var firstErr error
	var lastRes map[string]any

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-jobCtx.Done():
			mu.Lock()
			cond.Broadcast()
			mu.Unlock()
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	var wg sync.WaitGroup

	for slot := 0; slot < remoteSlots; slot++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if jobCtx.Err() != nil || firstErr != nil || preempted || len(queue) == 0 {
					remoteActive--
					cond.Broadcast()
					mu.Unlock()
					return
				}
				if completedAny && shouldPreempt != nil && shouldPreempt() {
					preempted = true
					remoteActive--
					cond.Broadcast()
					mu.Unlock()
					return
				}
				chIdx := queue[0]
				queue = queue[1:]
				mu.Unlock()

				res, err := h.Broker.RenderChapter(jobCtx, slug, chIdx, func(ev map[string]any) {
					mu.Lock()
					if !remoteClaimedAny {
						remoteClaimedAny = true
						cond.Broadcast()
					}
					mu.Unlock()
					if onProgress != nil {
						onProgress(ev)
					}
				})

				mu.Lock()
				if err == nil {
					completedAny = true
					remoteClaimedAny = true
					lastRes = res
					cond.Broadcast()
					mu.Unlock()
					continue
				}
				if jobCtx.Err() != nil {
					remoteActive--
					cond.Broadcast()
					mu.Unlock()
					return
				}
				if IsRetryableRemoteError(err) {
					log.Printf("[remote-worker] falling back to local worker for %s chapter %d: %v", slug, chIdx, err)
					queue = append([]int{chIdx}, queue...)
					remoteActive--
					cond.Broadcast()
					mu.Unlock()
					return
				}
				if firstErr == nil {
					firstErr = err
				}
				cancelJob()
				remoteActive--
				cond.Broadcast()
				mu.Unlock()
				return
			}
		}()
	}

	if h.Local != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				for remoteActive > 0 && !remoteClaimedAny && jobCtx.Err() == nil && firstErr == nil && !preempted && len(queue) > 0 {
					cond.Wait()
				}
				if jobCtx.Err() != nil || firstErr != nil || preempted {
					mu.Unlock()
					return
				}
				if len(queue) == 0 {
					if remoteActive == 0 {
						mu.Unlock()
						return
					}
					cond.Wait()
					mu.Unlock()
					continue
				}
				if completedAny && shouldPreempt != nil && shouldPreempt() {
					preempted = true
					cond.Broadcast()
					mu.Unlock()
					return
				}

				var chIdx int
				remoteOnline := remoteActive > 0 && h.Broker.HasOnlineWorker("render")
				if remoteOnline {
					if !localAssist {
						cond.Wait()
						mu.Unlock()
						continue
					}
					pick := pickLocalAssistIndex(queue, sizes, remoteActive)
					if pick < 0 {
						cond.Wait()
						mu.Unlock()
						continue
					}
					chIdx = queue[pick]
					queue = append(queue[:pick], queue[pick+1:]...)
				} else {
					// Fallback mode: remote workers are offline, take next chapter in reading order.
					chIdx = queue[0]
					queue = queue[1:]
				}
				mu.Unlock()

				res, err := h.Local.Render(jobCtx, slug, []int{chIdx}, onProgress)

				mu.Lock()
				if err == nil {
					completedAny = true
					lastRes = res
					cond.Broadcast()
				} else if jobCtx.Err() == nil {
					if firstErr == nil {
						firstErr = err
					}
					cancelJob()
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	if firstErr != nil {
		return false, lastRes, firstErr
	}
	if ctx.Err() != nil {
		return false, lastRes, ctx.Err()
	}
	return preempted && len(queue) > 0, lastRes, nil
}

func (h *HybridWorker) Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error) {
	if h.Broker != nil && len(only) == 1 && h.Broker.ShouldTryRemote("render") {
		res, err := h.Broker.RenderChapter(ctx, slug, only[0], onProgress)
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !IsRetryableRemoteError(err) {
			return nil, err
		}
		log.Printf("[remote-worker] falling back to local worker for %s chapter %d: %v", slug, only[0], err)
	}
	return h.Local.Render(ctx, slug, only, onProgress)
}

func (h *HybridWorker) Status() WorkerStatus {
	st := h.Local.Status()
	st.Mode = "hybrid"
	if h.Broker != nil {
		st.Remote = h.Broker.OnlineWorkers()
	}
	return st
}

func (h *HybridWorker) Close() error {
	var firstErr error
	if h.Broker != nil {
		if err := h.Broker.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if h.Local != nil {
		if err := h.Local.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
