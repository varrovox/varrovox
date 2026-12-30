package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/fsutil"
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
	ErrInvalidBundle   = errors.New("invalid chapter bundle request")
)

type UploadReadError struct {
	Err error
}

func (e *UploadReadError) Error() string { return fmt.Sprintf("read audio upload: %v", e.Err) }
func (e *UploadReadError) Unwrap() error { return e.Err }

type RetryableRemoteError struct {
	Err error
}

func (e *RetryableRemoteError) Error() string { return e.Err.Error() }
func (e *RetryableRemoteError) Unwrap() error { return e.Err }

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

type RemoteWorkerInfo struct {
	WorkerID      string   `json:"worker_id"`
	Name          string   `json:"name"`
	Capabilities  []string `json:"capabilities,omitempty"`
	State         string   `json:"state"` // "idle" | "busy"
	ActiveSlug    string   `json:"active_slug,omitempty"`
	ActiveChapter int      `json:"active_chapter,omitempty"`
	LastSeenAt    string   `json:"last_seen_at"`
}

type ClaimRequest struct {
	WorkerID     string   `json:"worker_id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	WaitSec      int      `json:"wait_sec"`
}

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

type HeartbeatRequest struct {
	Event    string  `json:"event"`
	Percent  float64 `json:"percent"`
	Title    string  `json:"title"`
	ElapsedS float64 `json:"elapsed_s"`
}

type HeartbeatResponse struct {
	OK        bool `json:"ok"`
	Cancelled bool `json:"cancelled"`
}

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
	commitDone  chan struct{}
	Done        bool
	Started     bool
	OnProgress  ProgressFunc

	progressMu     sync.Mutex
	progressClosed bool
	doneCh         chan leaseOutcome
}

func (l *activeLease) closeProgress() {
	l.progressMu.Lock()
	l.progressClosed = true
	l.progressMu.Unlock()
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
// a remote worker to reconnect after a server restart before falling back locally.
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

func (b *RemoteBroker) ShouldTryRemote(capability string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	now := b.now()
	return b.hasOnlineWorkerLocked(capability, now) || b.startupGraceRemainingLocked(now) > 0
}

func (b *RemoteBroker) SetOnWorkersChanged(fn func([]RemoteWorkerInfo)) {
	b.mu.Lock()
	b.onWorkersChanged = fn
	b.mu.Unlock()
}

func (b *RemoteBroker) AudioOutDir(slug string) (string, error) {
	if err := fsutil.ValidateSlug(slug); err != nil {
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

const (
	workerPruneAge    = 10 * time.Minute
	maxTrackedWorkers = 256
)

func (b *RemoteBroker) pruneStaleWorkersLocked(now time.Time) {
	if len(b.workers) == 0 {
		return
	}
	for id, w := range b.workers {
		if w.ActiveLease == "" && !b.isWorkerOnlineLocked(w, now) && now.Sub(w.LastSeen) > workerPruneAge {
			delete(b.workers, id)
		}
	}
	if len(b.workers) <= maxTrackedWorkers {
		return
	}
	type stale struct {
		id       string
		lastSeen time.Time
	}
	var offline []stale
	for id, w := range b.workers {
		if w.ActiveLease == "" && !b.isWorkerOnlineLocked(w, now) {
			offline = append(offline, stale{id: id, lastSeen: w.LastSeen})
		}
	}
	sort.Slice(offline, func(i, j int) bool { return offline[i].lastSeen.Before(offline[j].lastSeen) })
	for _, s := range offline {
		if len(b.workers) <= maxTrackedWorkers {
			break
		}
		delete(b.workers, s.id)
	}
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

func (b *RemoteBroker) OnlineWorkers() []RemoteWorkerInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.onlineWorkersLocked(b.now())
}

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

func (b *RemoteBroker) teardownLeaseLocked(lease *activeLease, now time.Time, recordCancelled, markWorkerOffline bool) {
	lease.Done = true
	if recordCancelled {
		lease.Cancelled = true
		b.cancelledLeases[lease.ID] = now
	}
	delete(b.leases, lease.ID)
	b.clearWorkerLeaseLocked(lease.WorkerID, lease.ID)
	if markWorkerOffline {
		if w, ok := b.workers[lease.WorkerID]; ok {
			w.LastSeen = time.Time{}
		}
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

	waitSec := req.WaitSec
	if waitSec == 0 {
		waitSec = 25
	} else if waitSec < 1 {
		waitSec = 1
	} else if waitSec > 30 {
		waitSec = 30
	}
	waitDur := time.Duration(waitSec) * time.Second

	capSet, capList := normalizeCaps(req.Capabilities)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ErrBrokerClosed
	}
	now := b.now()
	b.pruneStaleWorkersLocked(now)
	w, ok := b.workers[workerID]
	if !ok {
		w = &remoteWorkerRecord{ID: workerID}
		b.workers[workerID] = w
	}
	w.Name = name
	w.Capabilities = capSet
	w.CapList = capList
	w.LastSeen = now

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
		now := b.now()
		select {
		case lease := <-waiter.ch:
			if lease != nil && !lease.Done {
				orphanLease = lease
				b.teardownLeaseLocked(lease, now, true, false)
			}
		default:
		}
		cb, snap := b.prepareWorkerNotifyLocked(now)
		b.mu.Unlock()
		if orphanLease != nil {
			orphanLease.closeProgress()
			orphanLease.doneCh <- leaseOutcome{Err: ErrLeaseLost, Retryable: true}
		}
		if cb != nil {
			cb(snap)
		}
		return nil, ctx.Err()
	}
}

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
	if workerID == "" || lease.WorkerID != workerID {
		return nil, ErrWorkerMismatch
	}
	return lease.toSnapshot(), nil
}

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
	if workerID == "" || lease.WorkerID != workerID {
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

func (b *RemoteBroker) FailLease(leaseID, workerID, errMsg string, retryable bool) error {
	b.mu.Lock()
	now := b.now()
	lease, ok := b.leases[leaseID]
	if !ok {
		b.mu.Unlock()
		return ErrLeaseConflict
	}
	if workerID == "" || lease.WorkerID != workerID {
		b.mu.Unlock()
		return ErrWorkerMismatch
	}
	if lease.Done || lease.Cancelled || lease.Committing {
		b.mu.Unlock()
		return ErrLeaseConflict
	}
	b.teardownLeaseLocked(lease, now, false, false)
	if w, ok := b.workers[lease.WorkerID]; ok {
		w.LastSeen = now
	}
	cb, snap := b.prepareWorkerNotifyLocked(now)
	b.mu.Unlock()

	lease.closeProgress()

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

func (b *RemoteBroker) RenderChapter(ctx context.Context, slug string, chapterIdx int, onProgress ProgressFunc) (map[string]any, error) {
	if err := fsutil.ValidateSlug(slug); err != nil {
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
	if ch.File == "" || strings.ContainsAny(ch.File, `/\`) || !fsutil.IsSafeSubpath(scriptDir, ch.File) {
		return nil, fmt.Errorf("invalid chapter file %q", ch.File)
	}
	stem := strings.TrimSuffix(ch.File, filepath.Ext(ch.File))
	if stem == "" || !fsutil.IsSafeSubpath(filepath.Join(bookDir, "out", "audio"), stem+".m4a") {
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
			now := b.now()
			select {
			case orphan = <-task.assignedCh:
				if orphan != nil && !orphan.Done {
					b.teardownLeaseLocked(orphan, now, true, false)
				}
			default:
			}
			cb, snap := b.prepareWorkerNotifyLocked(now)
			b.mu.Unlock()
			if orphan != nil {
				orphan.closeProgress()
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

	return b.awaitLease(ctx, lease)
}

func outcomeToResult(out leaseOutcome) (map[string]any, error) {
	if out.Err != nil {
		if out.Retryable {
			return nil, &RetryableRemoteError{Err: out.Err}
		}
		return nil, out.Err
	}
	return out.Result, nil
}

func (b *RemoteBroker) cancelAwaitedLease(lease *activeLease, retErr error) (map[string]any, error) {
	b.mu.Lock()
	now := b.now()
	lease.Cancelled = true
	if !lease.Committing {
		b.teardownLeaseLocked(lease, now, true, false)
	}
	cb, snap := b.prepareWorkerNotifyLocked(now)
	b.mu.Unlock()

	lease.closeProgress()
	if cb != nil {
		cb(snap)
	}
	return nil, retErr
}

func (b *RemoteBroker) closeAwaitedLease(lease *activeLease) (map[string]any, error) {
	b.mu.Lock()
	now := b.now()
	if !lease.Committing {
		b.teardownLeaseLocked(lease, now, true, false)
	} else {
		lease.Cancelled = true
	}
	b.mu.Unlock()

	lease.closeProgress()
	return nil, ErrBrokerClosed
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
			return outcomeToResult(out)

		case <-timer.C:
			b.mu.Lock()
			if lease.Done {
				b.mu.Unlock()
				return outcomeToResult(<-lease.doneCh)
			}
			if lease.Committing {
				waitCh := lease.commitDone
				b.mu.Unlock()
				select {
				case <-waitCh:
				case out := <-lease.doneCh:
					return outcomeToResult(out)
				case <-ctx.Done():
					return b.cancelAwaitedLease(lease, ctx.Err())
				case <-b.closeCh:
					return b.closeAwaitedLease(lease)
				}
				timer.Reset(0)
				continue
			}
			now := b.now()
			if rem := lease.ExpiresAt.Sub(now); rem > 0 {
				b.mu.Unlock()
				timer.Reset(rem)
				continue
			}
			// Mark worker offline immediately so subsequent chapters fall back without waiting.
			b.teardownLeaseLocked(lease, now, true, true)
			cb, snap := b.prepareWorkerNotifyLocked(now)
			b.mu.Unlock()

			lease.closeProgress()
			if cb != nil {
				cb(snap)
			}
			return nil, ErrLeaseLost

		case <-ctx.Done():
			return b.cancelAwaitedLease(lease, ctx.Err())

		case <-b.closeCh:
			return b.closeAwaitedLease(lease)
		}
	}
}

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
