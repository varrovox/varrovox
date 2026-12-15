package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

const MaxCrashAttempts = 3

var (
	ErrJobNotFound        = errors.New("job not found")
	ErrJobActive          = errors.New("cannot remove an active job; cancel it first")
	ErrInvalidClearStatus = errors.New("invalid job status")
)

// NormalizeClearStatuses validates and deduplicates terminal job statuses
// accepted by Manager.Clear (done, failed, cancelled). An empty list defaults
// to all three terminal statuses.
func NormalizeClearStatuses(statuses []string) ([]string, error) {
	if len(statuses) == 0 {
		return []string{"done", "failed", "cancelled"}, nil
	}
	out := make([]string, 0, len(statuses))
	seen := map[string]bool{}
	for _, raw := range statuses {
		st := strings.ToLower(strings.TrimSpace(raw))
		if st == "" {
			continue
		}
		switch st {
		case "done", "failed", "cancelled":
			if !seen[st] {
				seen[st] = true
				out = append(out, st)
			}
		default:
			return nil, fmt.Errorf("%w %q: only done, failed, or cancelled jobs can be cleared", ErrInvalidClearStatus, raw)
		}
	}
	if len(out) == 0 {
		return []string{"done", "failed", "cancelled"}, nil
	}
	return out, nil
}

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Hub fans out Server-Sent Events to connected browsers.
type Hub struct {
	mu     sync.RWMutex
	subs   map[chan Event]struct{}
	closed bool
}

func NewHub() *Hub {
	return &Hub{subs: map[chan Event]struct{}{}}
}

func (h *Hub) Subscribe() chan Event {
	ch := make(chan Event, 64)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(ch)
		return ch
	}
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) Unsubscribe(ch chan Event) {
	h.mu.Lock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
	h.mu.Unlock()
}

// Close closes all active SSE subscriber channels so HTTP shutdown completes immediately.
func (h *Hub) Close() {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		for ch := range h.subs {
			delete(h.subs, ch)
			close(ch)
		}
	}
	h.mu.Unlock()
}

func (h *Hub) Publish(evType string, data any) {
	ev := Event{Type: evType, Data: data}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return
	}
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

type ExportCallback func(slug string, artifacts map[string]string)

type MetadataEnrichFunc func(ctx context.Context, params map[string]any, updateProgress func(int, string)) (any, error)

type Manager struct {
	DB               *db.DB
	Lib              *library.Service
	Worker           worker.ConversionWorker
	Prep             *prep.Service
	Hub              *Hub
	OnExport         ExportCallback
	MetadataEnricher MetadataEnrichFunc

	// Phase C: safe provenance-tagged M4B publishing & hotfix debounced republish
	AutoPublishM4BDefault bool
	ProbeM4BSlug          func(ctx context.Context, path string) (string, error)
	HotfixPublishDebounce time.Duration

	mu              sync.Mutex
	highQ           []string
	lowQ            []string
	wakeCh          chan struct{}
	cancels         map[string]context.CancelFunc
	userCancelled   map[string]bool
	queued          map[string]bool
	republishTimers map[string]*time.Timer
	publishGen      map[string]uint64
	shuttingDown    atomic.Bool
	stopCh          chan struct{}
	wg              sync.WaitGroup
}

func NewManager(database *db.DB, lib *library.Service, w worker.ConversionWorker, p *prep.Service, hub *Hub) *Manager {
	resumable, err := database.RecoverInterruptedJobs(MaxCrashAttempts)
	if err != nil {
		log.Printf("[jobs] recover warning: %v", err)
	}
	m := &Manager{
		DB:                    database,
		Lib:                   lib,
		Worker:                w,
		Prep:                  p,
		Hub:                   hub,
		HotfixPublishDebounce: 2 * time.Minute,
		wakeCh:                make(chan struct{}, 1),
		cancels:               map[string]context.CancelFunc{},
		userCancelled:         map[string]bool{},
		queued:                map[string]bool{},
		republishTimers:       map[string]*time.Timer{},
		publishGen:            map[string]uint64{},
		stopCh:                make(chan struct{}),
	}

	if len(resumable) > 0 {
		log.Printf("[jobs] auto-resuming %d queued/interrupted job(s) from SQLite", len(resumable))
		for _, j := range resumable {
			m.queued[j.ID] = true
			if j.Priority {
				m.highQ = append(m.highQ, j.ID)
			} else {
				m.lowQ = append(m.lowQ, j.ID)
			}
		}
		select {
		case m.wakeCh <- struct{}{}:
		default:
		}
	}

	m.wg.Add(1)
	go m.loop()
	return m
}

// BeginShutdown marks the manager as shutting down so any interrupted active job
// is paused back to queued rather than treated as failed.
func (m *Manager) BeginShutdown() {
	m.shuttingDown.Store(true)
}

// Close gracefully pauses any running job (re-queuing it in SQLite so it auto-resumes on next start)
// without marking queued or active jobs as failed or cancelled.
func (m *Manager) Close() {
	m.mu.Lock()
	m.shuttingDown.Store(true)
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	for _, fn := range m.cancels {
		fn()
	}
	for slug, t := range m.republishTimers {
		t.Stop()
		delete(m.republishTimers, slug)
	}
	m.mu.Unlock()
	m.wg.Wait()
}

// BumpPublishGen increments a per-book monotonic generation counter whenever audio or M4B
// metadata changes so an in-flight package job never clears stale=true for a newer edit.
func (m *Manager) BumpPublishGen(slug string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishGen[slug]++
	return m.publishGen[slug]
}

// PublishGen returns the current per-book publish generation counter.
func (m *Manager) PublishGen(slug string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publishGen[slug]
}

// IsAutoPublishM4B reports whether newly completed full renders should auto-publish M4Bs.
func (m *Manager) IsAutoPublishM4B() bool {
	if m.Lib != nil {
		return m.Lib.IsAutoPublishM4BEnabled(m.AutoPublishM4BDefault)
	}
	return m.AutoPublishM4BDefault
}

// CancelRepublishTimer cancels any pending debounced M4B republish timer for slug.
func (m *Manager) CancelRepublishTimer(slug string) {
	m.mu.Lock()
	if t, ok := m.republishTimers[slug]; ok {
		t.Stop()
		delete(m.republishTimers, slug)
	}
	m.mu.Unlock()
}

// ScheduleRepublishM4B schedules (or resets) a debounced M4B republish job after hot-fix renders.
func (m *Manager) ScheduleRepublishM4B(slug string) {
	if slug == "" || m.shuttingDown.Load() {
		return
	}
	delay := m.HotfixPublishDebounce
	if delay <= 0 {
		delay = 2 * time.Minute
	}
	m.mu.Lock()
	if m.shuttingDown.Load() {
		m.mu.Unlock()
		return
	}
	if prev, ok := m.republishTimers[slug]; ok {
		prev.Stop()
	}
	var self *time.Timer
	self = time.AfterFunc(delay, func() {
		m.mu.Lock()
		cur, ok := m.republishTimers[slug]
		if !ok || cur != self || m.shuttingDown.Load() {
			m.mu.Unlock()
			return
		}
		delete(m.republishTimers, slug)
		m.wg.Add(1)
		m.mu.Unlock()
		defer m.wg.Done()

		if m.DB == nil || m.Lib == nil || !m.Lib.HasActiveM4BPublishDir() {
			return
		}
		pub, err := m.DB.GetPublishedExport(slug, "m4b")
		if err != nil || pub == nil || !pub.Stale {
			return
		}
		// If the user manually deleted the published M4B from Plex/ABS, prune the dead row and do not resurrect it.
		if !m.Lib.IsPathInsidePublishDir(pub.DestPath) {
			_ = m.DB.DeletePublishedExport(slug, "m4b")
			return
		}
		if m.hasActiveJobKindOnSlug(slug, "render", "package") {
			// Re-arm rather than dropping the republish if another job is currently active on this slug.
			m.ScheduleRepublishM4B(slug)
			return
		}
		if _, err := m.Enqueue(slug, "package", map[string]any{
			"m4b":       true,
			"mp3":       false,
			"readaloud": false,
			"publish":   true,
		}); err != nil {
			log.Printf("[jobs] debounced M4B republish enqueue failed for %s: %v", slug, err)
		}
	})
	m.republishTimers[slug] = self
	m.mu.Unlock()
}

func (m *Manager) hasActiveJobKindOnSlug(slug string, kinds ...string) bool {
	if m.DB == nil || slug == "" || len(kinds) == 0 {
		return false
	}
	ok, err := m.DB.HasActiveJobKindForSlug(slug, kinds...)
	return err == nil && ok
}

func (m *Manager) Enqueue(bookSlug, kind string, params any) (*db.JobRow, error) {
	return m.EnqueueWithPriority(bookSlug, kind, params, false)
}

func (m *Manager) EnqueueWithPriority(bookSlug, kind string, params any, priority bool) (*db.JobRow, error) {
	pb, err := json.Marshal(params)
	if err != nil {
		pb = []byte("{}")
	}
	j := db.JobRow{
		ID:          uuid.NewString(),
		BookSlug:    bookSlug,
		Kind:        kind,
		Status:      "queued",
		ParamsJSON:  string(pb),
		ProgressPct: 0,
		ProgressMsg: "Queued",
		Priority:    priority,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	if priority {
		j.ProgressMsg = "Priority queued"
	}
	if err := m.DB.CreateJob(j); err != nil {
		return nil, err
	}
	m.pushQueue(j.ID, priority)
	m.Hub.Publish("job_updated", j)
	return &j, nil
}

// Retry re-queues a failed or cancelled job, preserving any checkpointed completed chapters.
func (m *Manager) Retry(jobID string) (*db.JobRow, error) {
	m.mu.Lock()
	if m.queued[jobID] {
		m.mu.Unlock()
		return m.DB.GetJob(jobID)
	}
	if _, running := m.cancels[jobID]; running {
		m.mu.Unlock()
		return m.DB.GetJob(jobID)
	}
	j, err := m.DB.GetJob(jobID)
	if err != nil || j == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("job %q not found", jobID)
	}
	if j.Status == "running" || j.Status == "queued" {
		m.mu.Unlock()
		return j, nil
	}
	if j.Status == "done" {
		m.mu.Unlock()
		return nil, fmt.Errorf("job %q is already complete", jobID)
	}
	j.Status = "queued"
	j.Error = ""
	j.Attempts = 0
	j.StartedAt = ""
	j.FinishedAt = ""
	j.ProgressMsg = "Retrying"
	if err := m.DB.UpdateJob(*j); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.queued[j.ID] = true
	if j.Priority {
		m.highQ = append(m.highQ, j.ID)
	} else {
		m.lowQ = append(m.lowQ, j.ID)
	}
	m.mu.Unlock()
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
	m.Hub.Publish("job_updated", *j)
	return j, nil
}

func (m *Manager) hasHighPriority() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.highQ {
		if m.queued[id] {
			return true
		}
	}
	return false
}

func (m *Manager) pushQueue(id string, priority bool) {
	m.mu.Lock()
	m.queued[id] = true
	if priority {
		m.highQ = append(m.highQ, id)
	} else {
		m.lowQ = append(m.lowQ, id)
	}
	m.mu.Unlock()
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
}

func (m *Manager) Cancel(jobID string) error {
	m.mu.Lock()
	delete(m.queued, jobID)
	cancelFn, running := m.cancels[jobID]
	if running {
		m.userCancelled[jobID] = true
	}
	m.mu.Unlock()

	if running {
		cancelFn()
		return nil
	}
	j, err := m.DB.GetJob(jobID)
	if err != nil || j == nil {
		return fmt.Errorf("job %q not found", jobID)
	}
	if j.Status == "queued" {
		j.Status = "cancelled"
		j.ProgressMsg = "Cancelled"
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		_ = m.DB.UpdateJob(*j)
		m.Hub.Publish("job_updated", *j)
	}
	return nil
}

// CancelQueued atomically drains all waiting (queued) jobs and marks them cancelled
// in SQLite without interrupting any currently running job.
func (m *Manager) CancelQueued() (int64, error) {
	m.mu.Lock()
	m.highQ = nil
	m.lowQ = nil
	m.queued = map[string]bool{}
	runningIDs := make([]string, 0, len(m.cancels))
	for id := range m.cancels {
		runningIDs = append(runningIDs, id)
	}
	cancelled, err := m.DB.CancelQueuedJobs(runningIDs)
	m.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if cancelled > 0 {
		m.Hub.Publish("jobs_cleared", map[string]any{
			"cancelled": cancelled,
			"statuses":  []string{"queued"},
		})
	}
	return cancelled, nil
}

// Remove deletes a single finished (done, failed, or cancelled) job from history.
// Active (queued or running) jobs cannot be removed and return ErrJobActive.
func (m *Manager) Remove(jobID string) error {
	id := strings.TrimSpace(jobID)
	if id == "" {
		return fmt.Errorf("%w", ErrJobNotFound)
	}
	m.mu.Lock()
	if m.queued[id] {
		m.mu.Unlock()
		return ErrJobActive
	}
	if _, running := m.cancels[id]; running {
		m.mu.Unlock()
		return ErrJobActive
	}
	j, err := m.DB.GetJob(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if j == nil {
		m.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrJobNotFound, id)
	}
	if j.Status == "queued" || j.Status == "running" {
		m.mu.Unlock()
		return ErrJobActive
	}
	deleted, err := m.DB.DeleteFinishedJob(id)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if !deleted {
		return ErrJobActive
	}
	m.Hub.Publish("jobs_cleared", map[string]any{
		"ids":     []string{id},
		"removed": int64(1),
	})
	return nil
}

// Clear removes finished jobs matching statuses (subset of done, failed, cancelled;
// empty clears all finished jobs). Active jobs are never affected.
func (m *Manager) Clear(statuses []string) (int64, error) {
	clean, err := NormalizeClearStatuses(statuses)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	removed, err := m.DB.DeleteFinishedJobs(clean)
	m.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if removed > 0 {
		m.Hub.Publish("jobs_cleared", map[string]any{
			"removed":  removed,
			"statuses": clean,
		})
	}
	return removed, nil
}

func (m *Manager) popNext() (string, context.Context, context.CancelFunc, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pick := func(q *[]string) (string, bool) {
		for len(*q) > 0 {
			id := (*q)[0]
			*q = (*q)[1:]
			if m.queued[id] {
				delete(m.queued, id)
				return id, true
			}
		}
		return "", false
	}
	id, ok := pick(&m.highQ)
	if !ok {
		id, ok = pick(&m.lowQ)
	}
	if !ok {
		return "", nil, nil, false
	}
	// Register cancel atomically under m.mu before returning so Cancel() can never
	// race between popNext() and runOne().
	ctx, cancel := context.WithCancel(context.Background())
	m.cancels[id] = cancel
	delete(m.userCancelled, id)
	return id, ctx, cancel, true
}

func (m *Manager) loop() {
	defer m.wg.Done()
	for {
		for {
			if m.shuttingDown.Load() {
				return
			}
			select {
			case <-m.stopCh:
				return
			default:
			}
			id, ctx, cancel, ok := m.popNext()
			if !ok {
				break
			}
			m.runOne(id, ctx, cancel)
		}
		select {
		case <-m.stopCh:
			return
		case <-m.wakeCh:
		}
	}
}

func (m *Manager) runOne(id string, ctx context.Context, cancel context.CancelFunc) {
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		delete(m.userCancelled, id)
		m.mu.Unlock()
	}()

	j, err := m.DB.GetJob(id)
	if err != nil || j == nil || j.Status != "queued" {
		return
	}
	if ctx.Err() != nil || m.wasUserCancelled(id) {
		j.Status = "cancelled"
		j.ProgressMsg = "Cancelled"
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		_ = m.DB.UpdateJob(*j)
		m.Hub.Publish("job_updated", *j)
		return
	}

	j.Status = "running"
	j.Attempts++
	j.StartedAt = time.Now().UTC().Format(time.RFC3339)
	j.ProgressMsg = "Starting " + j.Kind
	_ = m.DB.UpdateJob(*j)
	m.Hub.Publish("job_updated", *j)

	params := map[string]any{}
	_ = json.Unmarshal([]byte(j.ParamsJSON), &params)

	updateProgress := func(pct int, msg string) {
		j.ProgressPct = pct
		j.ProgressMsg = msg
		_ = m.DB.UpdateJob(*j)
		m.Hub.Publish("job_updated", *j)
	}
	setSourceTitle := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		if cur, _ := params["source_title"].(string); cur == t {
			return
		}
		params["source_title"] = t
		if pb, err := json.Marshal(params); err == nil {
			j.ParamsJSON = string(pb)
		}
		_ = m.DB.UpdateJob(*j)
		m.Hub.Publish("job_updated", *j)
	}

	var res any
	var runErr error

	switch j.Kind {
	case "extract":
		epubPath, _ := params["epub"].(string)
		slug, _ := params["slug"].(string)
		force, _ := params["force"].(bool)
		copyEPUB := boolParam(params, "copy_epub", true)
		skipScan := boolParam(params, "skip_scan", false)
		cleanupUpload, _ := params["cleanup_upload"].(bool)
		cleanupDir, _ := params["cleanup_dir"].(string)
		if epubPath == "" {
			runErr = fmt.Errorf("missing source ebook path")
			break
		}
		if _, err := os.Stat(epubPath); err != nil {
			runErr = fmt.Errorf("source ebook no longer exists on disk (%s)", filepath.Base(epubPath))
			break
		}
		switch {
		case library.IsPDFExt(epubPath):
			updateProgress(10, "Converting PDF to reflowable EPUB & segmenting sentences")
		case library.IsConvertibleEbookExt(epubPath):
			extLabel := strings.ToUpper(strings.TrimPrefix(filepath.Ext(epubPath), "."))
			updateProgress(10, fmt.Sprintf("Converting %s to EPUB & segmenting sentences", extLabel))
		default:
			updateProgress(10, "Extracting EPUB & segmenting sentences")
		}
		var extRes *worker.ExtractResult
		var err error
		if !copyEPUB {
			if ext, ok := m.Worker.(worker.ExternalExtractor); ok {
				extRes, err = ext.ExtractWithOpts(ctx, worker.ExtractOpts{
					EPUB:     epubPath,
					Slug:     slug,
					Force:    force,
					CopyEPUB: false,
				})
			} else {
				extRes, err = m.Worker.Extract(ctx, epubPath, slug, force)
			}
		} else {
			extRes, err = m.Worker.Extract(ctx, epubPath, slug, force)
		}
		if err != nil {
			// Clean up temp upload on user cancel or permanent failure; keep on server shutdown so resume works.
			if !m.shuttingDown.Load() {
				if cleanupUpload {
					_ = os.Remove(epubPath)
				}
				if cleanupDir != "" {
					_ = os.RemoveAll(cleanupDir)
				}
			}
			runErr = err
			break
		}
		j.BookSlug = extRes.Slug
		if sha, _ := params["watch_sha"].(string); sha != "" {
			_ = m.DB.MarkWatchSeen(sha, filepath.Base(epubPath), extRes.Slug)
		}
		var scanRes map[string]any
		if !skipScan {
			updateProgress(60, "Scanning pronunciation risks")
			var scanErr error
			scanRes, scanErr = m.Worker.Scan(ctx, extRes.Slug)
			if scanErr != nil {
				log.Printf("[jobs] post-extract scan warning for %s: %v", extRes.Slug, scanErr)
			}
		}
		if cleanupUpload {
			_ = os.Remove(epubPath)
		}
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		syncedBook, _ := m.Lib.SyncBook(extRes.Slug)
		reqID, _ := params["request_id"].(string)
		gtID := 0
		if f, ok := params["gutenberg_id"].(float64); ok && f > 0 {
			gtID = int(f)
		}
		srcDesc, _ := params["source_description"].(string)
		srcAuthor, _ := params["source_author"].(string)
		if strings.TrimSpace(srcDesc) != "" || (gtID > 0 && strings.TrimSpace(srcAuthor) != "") {
			if bd, err := m.Lib.GetBookDetail(extRes.Slug); err == nil && bd != nil {
				var patch library.BookConfigPatch
				changed := false
				if strings.TrimSpace(srcDesc) != "" && strings.TrimSpace(bd.Config.Description) == "" {
					desc := strings.TrimSpace(srcDesc)
					patch.Description = &desc
					changed = true
				}
				if gtID > 0 && strings.TrimSpace(srcAuthor) != "" {
					author := strings.TrimSpace(srcAuthor)
					curAuthor := strings.TrimSpace(bd.Config.Author)
					if curAuthor == "" || (author != curAuthor && sameAuthorIdentity(curAuthor, author)) {
						patch.Author = &author
						changed = true
					}
				}
				if changed {
					if updated, err := m.Lib.UpdateBookConfig(extRes.Slug, patch); err == nil && updated != nil {
						syncedBook = &updated.Summary
					}
				}
			}
		}
		var bookTags []string
		affectedUsers := map[string]bool{}
		addUsers := func(list []string) {
			for _, u := range list {
				affectedUsers[u] = true
			}
		}
		if syncedBook != nil {
			bookTags = syncedBook.Tags
			if users, _ := m.DB.FulfillMatchingBookRequests(extRes.Slug, syncedBook.Title, syncedBook.Author, syncedBook.ISBN, bookTags, gtID, reqID); len(users) > 0 {
				addUsers(users)
			}
		} else if reqID != "" || gtID > 0 {
			if users, _ := m.DB.FulfillMatchingBookRequests(extRes.Slug, "", "", "", nil, gtID, reqID); len(users) > 0 {
				addUsers(users)
			}
		}
		if srcTitle, _ := params["source_title"].(string); srcTitle != "" {
			srcAuthor, _ := params["source_author"].(string)
			if users, _ := m.DB.FulfillMatchingBookRequests(extRes.Slug, srcTitle, srcAuthor, "", bookTags, gtID, ""); len(users) > 0 {
				addUsers(users)
			}
		}
		for uid := range affectedUsers {
			m.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": extRes.Slug})
		}
		res = map[string]any{"extract": extRes, "scan": scanRes}

	case "scan":
		if err := m.ensureBookExtracted(ctx, j.BookSlug, updateProgress); err != nil {
			runErr = err
			break
		}
		updateProgress(20, "Scanning script & lexicons")
		res, runErr = m.Worker.Scan(ctx, j.BookSlug)
		if runErr == nil {
			_, _ = m.Lib.SyncBook(j.BookSlug)
			m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
		}

	case "prep_ai":
		if err := m.ensureBookExtracted(ctx, j.BookSlug, updateProgress); err != nil {
			runErr = err
			break
		}
		provider := m.Prep.Provider()
		if provider == "local" {
			updateProgress(10, "Checking pronunciations & script…")
		} else {
			updateProgress(15, "Suggesting pronunciation fixes…")
		}
		props, err := m.Prep.GenerateProposalsWithProgress(ctx, j.BookSlug, func(ev map[string]any) {
			pct := 0
			if p, ok := ev["pct"].(float64); ok {
				pct = int(p)
			}
			msg, _ := ev["msg"].(string)
			if pct > 0 || msg != "" {
				updateProgress(pct, msg)
			}
		})
		if err != nil {
			runErr = err
			break
		}
		_, _ = m.Lib.SyncBook(j.BookSlug)
		m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
		res = map[string]any{"proposals": len(props), "provider": provider}

	case "render":
		if err := m.ensureBookExtracted(ctx, j.BookSlug, updateProgress); err != nil {
			runErr = err
			break
		}
		if boolParam(params, "auto_prep", false) && !boolParam(params, "auto_prep_done", false) {
			if m.Prep != nil && m.Prep.Enabled() {
				updateProgress(5, "Checking pronunciations…")
				_, prepErr := m.Prep.GenerateProposalsWithProgress(ctx, j.BookSlug, func(ev map[string]any) {
					msg, _ := ev["msg"].(string)
					if msg == "" {
						msg = "Checking pronunciations…"
					}
					pct := 5
					if p, ok := ev["pct"].(float64); ok && p > 0 {
						pct = 5 + int(p*0.10)
						if pct > 15 {
							pct = 15
						}
					}
					updateProgress(pct, msg)
				})
				if prepErr != nil {
					runErr = fmt.Errorf("auto-prep failed: %w", prepErr)
					break
				}
				applied, _, _ := m.Prep.ApplyAllPendingProposals(j.BookSlug, "accept")
				params["auto_prep_done"] = true
				params["auto_prep_applied"] = applied
				if pb, err := json.Marshal(params); err == nil {
					j.ParamsJSON = string(pb)
				}
				if applied > 0 {
					updateProgress(16, fmt.Sprintf("Applied %d pronunciation fix(es); starting audio…", applied))
				} else {
					updateProgress(16, "Pronunciation check complete; starting audio…")
				}
				_, _ = m.Lib.SyncBook(j.BookSlug)
				m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
			} else {
				params["auto_prep_done"] = true
				if pb, err := json.Marshal(params); err == nil {
					j.ParamsJSON = string(pb)
				}
			}
		}

		completed := map[int]bool{}
		for _, c := range extractIntSlice(params["completed_chapters"]) {
			completed[c] = true
		}

		// Determine full target chapter list so we can skip already-checkpointed chapters on resume
		targetList := extractIntSlice(params["only"])
		if len(targetList) == 0 {
			if detail, err := m.Lib.GetBookDetail(j.BookSlug); err == nil {
				for _, ch := range detail.Chapters {
					targetList = append(targetList, ch.Index)
				}
			}
		}
		var remaining []int
		for _, chIdx := range targetList {
			if !completed[chIdx] {
				remaining = append(remaining, chIdx)
			}
		}
		totalCh := len(targetList)
		alreadyDone := len(targetList) - len(remaining)
		if totalCh > 0 && len(remaining) == 0 {
			res = map[string]any{"chapters": totalCh, "resumed_complete": true}
			break
		}

		renderOnly := remaining
		if len(targetList) == 0 {
			// Fallback if book detail couldn't be pre-read
			renderOnly = extractIntSlice(params["only"])
			totalCh = 1
			alreadyDone = 0
		}

		if alreadyDone > 0 && totalCh > 0 {
			pct := int(float64(alreadyDone) / float64(totalCh) * 100)
			updateProgress(pct, fmt.Sprintf("Resuming (%d/%d chapters done)", alreadyDone, totalCh))
		}

		// Render chapter-by-chapter (or concurrently across remote + local workers when hybrid) so:
		// 1. Interactive /say & /proof calls can run between chapters instead of waiting hours.
		// 2. High-priority hotfix or chapter-first play jobs preempt low-priority bulk renders at chapter boundaries.
		type activeChState struct {
			title string
			pct   float64
		}
		var progressMu sync.Mutex
		activeCh := map[int]*activeChState{}

		formatActiveProgressLocked := func() (int, string) {
			doneFrac := float64(len(completed))
			activeKeys := make([]int, 0, len(activeCh))
			for chNum, st := range activeCh {
				if completed[chNum] {
					continue
				}
				doneFrac += st.pct / 100.0
				activeKeys = append(activeKeys, chNum)
			}
			sort.Ints(activeKeys)
			overall := int(doneFrac / float64(max(totalCh, 1)) * 100)
			if overall > 99 {
				overall = 99
			}
			if len(activeKeys) == 0 {
				return overall, fmt.Sprintf("Completed %d/%d chapters", len(completed), max(totalCh, 1))
			}
			if len(activeKeys) == 1 {
				chNum := activeKeys[0]
				st := activeCh[chNum]
				displayPos := min(len(completed)+1, max(totalCh, 1))
				if len(renderOnly) > 0 && chNum >= 1 && chNum <= totalCh {
					displayPos = chNum
				}
				if st.pct > 0 {
					if st.title != "" {
						return overall, fmt.Sprintf("Chapter %d/%d: %s (%d%%)", displayPos, max(totalCh, 1), st.title, int(st.pct))
					}
					return overall, fmt.Sprintf("Chapter %d/%d (%d%%)", displayPos, max(totalCh, 1), int(st.pct))
				}
				if st.title != "" {
					return overall, fmt.Sprintf("Chapter %d/%d: %s", displayPos, max(totalCh, 1), st.title)
				}
				return overall, fmt.Sprintf("Chapter %d/%d", displayPos, max(totalCh, 1))
			}
			parts := make([]string, 0, len(activeKeys))
			for _, chNum := range activeKeys {
				st := activeCh[chNum]
				if st.pct > 0 {
					parts = append(parts, fmt.Sprintf("Ch %d %d%%", chNum, int(st.pct)))
				} else {
					parts = append(parts, fmt.Sprintf("Ch %d", chNum))
				}
			}
			return overall, fmt.Sprintf("%d chapters active (%s) · %d/%d done", len(activeKeys), strings.Join(parts, ", "), len(completed), max(totalCh, 1))
		}

		handleRenderEvent := func(fallbackBatchPos int, ev map[string]any) {
			evName, _ := ev["event"].(string)
			progressMu.Lock()
			switch evName {
			case "chapter_start":
				chNum := fallbackBatchPos
				if c, ok := ev["chapter"].(float64); ok && c > 0 {
					chNum = int(c)
				} else if p, ok := ev["progress"].(float64); ok && p > 0 {
					chNum = alreadyDone + int(p)
				}
				if totalCh <= 0 {
					if t, ok := ev["total"].(float64); ok && t > 0 {
						totalCh = int(t)
					}
				}
				title, _ := ev["title"].(string)
				activeCh[chNum] = &activeChState{title: title, pct: 0}
				pct, msg := formatActiveProgressLocked()
				updateProgress(pct, msg)
				progressMu.Unlock()
			case "chapter_progress":
				if chPct, ok := ev["percent"].(float64); ok && totalCh > 0 {
					chNum := fallbackBatchPos
					if c, ok := ev["chapter"].(float64); ok && c > 0 {
						chNum = int(c)
					}
					st := activeCh[chNum]
					if st == nil {
						title, _ := ev["title"].(string)
						st = &activeChState{title: title}
						activeCh[chNum] = st
					}
					st.pct = chPct
					pct, msg := formatActiveProgressLocked()
					updateProgress(pct, msg)
				}
				progressMu.Unlock()
			case "chapter_done":
				if chNumF, ok := ev["chapter"].(float64); ok && chNumF > 0 {
					chNum := int(chNumF)
					completed[chNum] = true
					delete(activeCh, chNum)
					doneList := make([]int, 0, len(completed))
					for k := range completed {
						doneList = append(doneList, k)
					}
					sort.Ints(doneList)
					params["completed_chapters"] = doneList
					if pb, err := json.Marshal(params); err == nil {
						j.ParamsJSON = string(pb)
					}
					pct, msg := formatActiveProgressLocked()
					updateProgress(pct, msg)
				}
				progressMu.Unlock()
				_, _ = m.Lib.SyncBook(j.BookSlug)
				m.Hub.Publish("chapter_rendered", map[string]any{
					"slug":    j.BookSlug,
					"chapter": ev["chapter"],
					"audio":   ev["audio"],
					"job_id":  j.ID,
				})
				m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
			default:
				progressMu.Unlock()
			}
		}

		preempted := false
		if pr, ok := m.Worker.(worker.ParallelChapterRenderer); ok && len(renderOnly) > 1 {
			preempted, res, runErr = pr.RenderChaptersParallel(
				ctx,
				j.BookSlug,
				renderOnly,
				func() bool { return !j.Priority && m.hasHighPriority() },
				func(ev map[string]any) { handleRenderEvent(0, ev) },
			)
			if preempted && runErr == nil {
				j.Status = "queued"
				if j.Attempts > 0 {
					j.Attempts--
				}
				j.StartedAt = ""
				j.FinishedAt = ""
				j.ProgressMsg = fmt.Sprintf("Yielded to priority job (%d/%d chapters done)", len(completed), max(totalCh, 1))
				_ = m.DB.UpdateJob(*j)
				m.pushQueue(j.ID, false)
				m.Hub.Publish("job_updated", *j)
			}
		} else {
			batches := [][]int{}
			if len(renderOnly) > 0 {
				for _, chIdx := range renderOnly {
					batches = append(batches, []int{chIdx})
				}
			} else {
				batches = append(batches, nil)
			}

			for bIdx, batch := range batches {
				if bIdx > 0 && !j.Priority && m.hasHighPriority() {
					// Yield cleanly to high-priority work without burning crash attempts.
					j.Status = "queued"
					if j.Attempts > 0 {
						j.Attempts--
					}
					j.StartedAt = ""
					j.FinishedAt = ""
					j.ProgressMsg = fmt.Sprintf("Yielded to priority job (%d/%d chapters done)", len(completed), max(totalCh, 1))
					_ = m.DB.UpdateJob(*j)
					m.pushQueue(j.ID, false)
					m.Hub.Publish("job_updated", *j)
					preempted = true
					break
				}
				if ctx.Err() != nil {
					runErr = ctx.Err()
					break
				}

				batchPos := alreadyDone + bIdx + 1
				if len(batch) == 1 {
					batchPos = batch[0]
				}
				res, runErr = m.Worker.Render(ctx, j.BookSlug, batch, func(ev map[string]any) {
					handleRenderEvent(batchPos, ev)
				})
				if runErr != nil {
					break
				}
			}
		}
		if preempted {
			return
		}
		if runErr == nil {
			row, _ := m.Lib.SyncBook(j.BookSlug)
			if row != nil && row.AudioSource != "imported" && row.ChapterCount > 0 && row.RenderedChapters >= row.ChapterCount {
				pub, _ := m.DB.GetPublishedExport(j.BookSlug, "m4b")
				hasLivePub := pub != nil && m.Lib.IsPathInsidePublishDir(pub.DestPath)
				if pub != nil && !hasLivePub {
					// User deleted the published M4B from disk; prune dead record so we don't resurrect it when auto-publish is off.
					_ = m.DB.DeletePublishedExport(j.BookSlug, "m4b")
				}
				if hasLivePub {
					m.BumpPublishGen(j.BookSlug)
					_ = m.DB.MarkPublishedExportStale(j.BookSlug, "m4b", true)
					m.ScheduleRepublishM4B(j.BookSlug)
				} else if m.IsAutoPublishM4B() && m.Lib.HasActiveM4BPublishDir() && !boolParam(params, "hotfix", false) {
					if !m.hasActiveJobKindOnSlug(j.BookSlug, "package") {
						if _, eErr := m.Enqueue(j.BookSlug, "package", map[string]any{
							"m4b":       true,
							"mp3":       false,
							"readaloud": false,
							"publish":   true,
						}); eErr != nil {
							log.Printf("[jobs] auto-publish M4B enqueue failed for %s: %v", j.BookSlug, eErr)
						}
					}
				}
			}
		}

	case "import_audio":
		audioPaths := extractStringSlice(params["audio"])
		slug, _ := params["slug"].(string)
		title, _ := params["title"].(string)
		author, _ := params["author"].(string)
		narrator, _ := params["narrator"].(string)
		force := boolParam(params, "force", false)
		cleanupDir, _ := params["cleanup_dir"].(string)
		if len(audioPaths) == 0 {
			runErr = fmt.Errorf("missing audio input paths")
			break
		}
		updateProgress(5, "Probing audiobook files")
		impRes, err := m.Worker.ImportAudio(ctx, worker.ImportAudioOpts{
			Audio:    audioPaths,
			Slug:     slug,
			Title:    title,
			Author:   author,
			Narrator: narrator,
			Force:    force,
		}, func(ev map[string]any) {
			evName, _ := ev["event"].(string)
			switch evName {
			case "import_start":
				if t, _ := ev["title"].(string); t != "" {
					setSourceTitle(t)
				}
				if tot, _ := ev["total"].(float64); tot > 0 {
					updateProgress(5, fmt.Sprintf("Importing %d chapter(s)", int(tot)))
				}
			case "import_chapter_start", "import_chapter_done":
				chNum, _ := ev["chapter"].(float64)
				comp, _ := ev["completed"].(float64)
				tot, _ := ev["total"].(float64)
				chTitle, _ := ev["title"].(string)
				if tot > 0 {
					done := comp
					if done <= 0 {
						done = chNum
						if evName == "import_chapter_start" {
							done = chNum - 1
						}
					}
					pct := 5 + int(done/tot*90.0)
					if pct > 98 {
						pct = 98
					}
					verb := "Importing"
					shown := int(chNum)
					if evName == "import_chapter_done" {
						verb = "Imported"
						if comp > 0 {
							shown = int(comp)
						}
					}
					updateProgress(pct, fmt.Sprintf("%s %d/%d: %s", verb, shown, int(tot), chTitle))
				}
			}
		})
		if err != nil {
			if !m.shuttingDown.Load() && cleanupDir != "" {
				_ = os.RemoveAll(cleanupDir)
			}
			runErr = err
			break
		}
		j.BookSlug = impRes.Slug
		if sha, _ := params["watch_sha"].(string); sha != "" {
			wname, _ := params["watch_name"].(string)
			if wname == "" && len(audioPaths) > 0 {
				wname = filepath.Base(audioPaths[0])
			}
			_ = m.DB.MarkWatchSeen(sha, wname, impRes.Slug)
		}
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		syncedBook, _ := m.Lib.SyncBook(impRes.Slug)
		reqID, _ := params["request_id"].(string)
		if syncedBook != nil {
			if users, _ := m.DB.FulfillMatchingBookRequests(impRes.Slug, syncedBook.Title, syncedBook.Author, syncedBook.ISBN, syncedBook.Tags, 0, reqID); len(users) > 0 {
				for _, uid := range users {
					m.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": impRes.Slug})
				}
			}
		} else if reqID != "" {
			if users, _ := m.DB.FulfillMatchingBookRequests(impRes.Slug, "", "", "", nil, 0, reqID); len(users) > 0 {
				for _, uid := range users {
					m.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": impRes.Slug})
				}
			}
		}
		res = impRes

	case "align":
		epubPath, _ := params["epub"].(string)
		bookRef, _ := params["book"].(string)
		// Only fall back bookRef -> j.BookSlug when no explicit epub extraction path is provided;
		// unextracted external books intentionally omit "book" so pair_and_align extracts first.
		if bookRef == "" && epubPath == "" {
			bookRef = j.BookSlug
		}
		audioPaths := extractStringSlice(params["audio"])
		trackIDs := extractStringSlice(params["track_ids"])
		slug, _ := params["slug"].(string)
		narrator, _ := params["narrator"].(string)
		modelID, _ := params["model"].(string)
		force := boolParam(params, "force", false)
		zeroCopy := boolParam(params, "zero_copy", false)
		var copyEPUB *bool
		if ce, ok := params["copy_epub"].(bool); ok {
			copyEPUB = &ce
		}
		cleanupDir, _ := params["cleanup_dir"].(string)
		var useCache *bool
		if uc, ok := params["use_cache"].(bool); ok {
			useCache = &uc
		}

		updateProgress(3, "Preparing audiobook alignment")
		alignRes, err := m.Worker.Align(ctx, worker.AlignOpts{
			Book:     bookRef,
			EPUB:     epubPath,
			Audio:    audioPaths,
			TrackIDs: trackIDs,
			Slug:     slug,
			Narrator: narrator,
			Model:    modelID,
			Force:    force,
			CopyEPUB: copyEPUB,
			ZeroCopy: zeroCopy,
			UseCache: useCache,
		}, func(ev map[string]any) {
			evName, _ := ev["event"].(string)
			switch evName {
			case "align_start":
				if t, _ := ev["title"].(string); t != "" && j.BookSlug == "" {
					setSourceTitle(t)
				}
				tracks, _ := ev["tracks"].(float64)
				updateProgress(6, fmt.Sprintf("Transcribing %d audio track(s)", max(int(tracks), 1)))
			case "align_transcribe_start", "align_transcribe_done":
				tr, _ := ev["track"].(float64)
				tot, _ := ev["total_tracks"].(float64)
				fname, _ := ev["file"].(string)
				overallPct, hasOverall := ev["overall_pct"].(float64)
				if tot > 0 {
					var frac float64
					if hasOverall && overallPct >= 0 {
						frac = overallPct / 100.0
					} else {
						done := tr
						if evName == "align_transcribe_start" {
							done = tr - 1
						}
						frac = done / tot
					}
					pct := 8 + int(frac*67.0)
					if pct > 75 {
						pct = 75
					}
					msg := fmt.Sprintf("Transcribing track %d/%d: %s", int(tr), int(tot), fname)
					if int(tot) == 1 {
						msg = fmt.Sprintf("Transcribing %s", fname)
					}
					updateProgress(pct, msg)
				}
			case "align_transcribe_progress":
				tr, _ := ev["track"].(float64)
				tot, _ := ev["total_tracks"].(float64)
				fname, _ := ev["file"].(string)
				trackPct, _ := ev["track_pct"].(float64)
				overallPct, _ := ev["overall_pct"].(float64)
				pct := 8 + int((overallPct/100.0)*67.0)
				if pct < 8 {
					pct = 8
				}
				if pct > 74 {
					pct = 74
				}
				msg := fmt.Sprintf("Transcribing track %d/%d (%d%%): %s", int(tr), int(tot), int(trackPct), fname)
				if int(tot) <= 1 {
					msg = fmt.Sprintf("Transcribing %s (%d%%)", fname, int(trackPct))
				}
				updateProgress(pct, msg)
			case "align_materialize_start":
				tot, _ := ev["total"].(float64)
				if int(tot) > 1 {
					updateProgress(76, fmt.Sprintf("Preparing audio for %d chapters…", int(tot)))
				} else {
					updateProgress(76, "Preparing chapter audio…")
				}
			case "align_chapter_start", "align_chapter_done":
				pos, _ := ev["completed"].(float64)
				if pos <= 0 {
					pos, _ = ev["progress"].(float64)
				}
				if pos <= 0 {
					pos, _ = ev["chapter"].(float64)
				}
				tot, _ := ev["total"].(float64)
				chTitle, _ := ev["title"].(string)
				if tot > 0 {
					done := pos
					if evName == "align_chapter_start" && ev["completed"] == nil {
						done = pos - 1
					}
					pct := 76 + int(done/tot*22.0)
					if pct > 98 {
						pct = 98
					}
					updateProgress(pct, fmt.Sprintf("Syncing chapter %d/%d: %s", max(int(pos), 1), int(tot), chTitle))
				}
			}
		})
		if err != nil {
			if !m.shuttingDown.Load() && cleanupDir != "" {
				_ = os.RemoveAll(cleanupDir)
			}
			runErr = err
			break
		}
		if s, ok := alignRes["slug"].(string); ok && s != "" {
			j.BookSlug = s
		}
		if sha, _ := params["watch_sha"].(string); sha != "" && j.BookSlug != "" {
			wname, _ := params["watch_name"].(string)
			if wname == "" && epubPath != "" {
				wname = filepath.Base(epubPath)
			}
			_ = m.DB.MarkWatchSeen(sha, wname, j.BookSlug)
		}
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		if j.BookSlug != "" {
			_, _ = m.Lib.SyncBook(j.BookSlug)
		}
		res = alignRes

	case "package":
		m4bFlag := boolParam(params, "m4b", true)
		mp3Flag := boolParam(params, "mp3", false)
		raFlag := boolParam(params, "readaloud", true)
		autoExport := boolParam(params, "auto_export", false)
		publishFlag := boolParam(params, "publish", true)
		if err := m.refreshExternalTracksSidecar(j.BookSlug); err != nil {
			runErr = err
			break
		}
		if m4bFlag {
			m.CancelRepublishTimer(j.BookSlug)
		}
		startGen := m.PublishGen(j.BookSlug)
		var prevPub *db.PublishedExportRow
		if m4bFlag && m.DB != nil {
			prevPub, _ = m.DB.GetPublishedExport(j.BookSlug, "m4b")
		}
		var probeFn func(string) (string, error)
		if m.ProbeM4BSlug != nil {
			probeFn = func(p string) (string, error) {
				return m.ProbeM4BSlug(ctx, p)
			}
		}
		var m4bOutPath string
		if m4bFlag && publishFlag && m.Lib != nil {
			row, _ := m.DB.GetBook(j.BookSlug)
			if row == nil || !row.HasExternalAudio {
				dest, _, pErr := m.Lib.ResolveM4BPublishDest(j.BookSlug, probeFn)
				if pErr != nil {
					runErr = pErr
					break
				}
				m4bOutPath = dest
			}
		}
		updateProgress(20, "Packaging audiobook artifacts")
		var pkgRes *worker.PackageResult
		var err error
		progressCb := func(ev map[string]any) {
			if f, ok := ev["format"].(string); ok {
				updateProgress(85, "Packaged "+f)
			}
		}
		if m4bOutPath != "" {
			if extPkg, ok := m.Worker.(worker.ExternalPackager); ok {
				pkgRes, err = extPkg.PackageWithOpts(ctx, j.BookSlug, worker.PackageOpts{
					M4B:        m4bFlag,
					MP3:        mp3Flag,
					Readaloud:  raFlag,
					M4BOutPath: m4bOutPath,
				}, progressCb)
			} else {
				pkgRes, err = m.Worker.Package(ctx, j.BookSlug, m4bFlag, mp3Flag, raFlag, progressCb)
			}
		} else {
			pkgRes, err = m.Worker.Package(ctx, j.BookSlug, m4bFlag, mp3Flag, raFlag, progressCb)
		}
		if err != nil {
			runErr = err
			break
		}
		publishedDirect := false
		if m4bOutPath != "" && pkgRes != nil {
			outM4B := pkgRes.Artifacts["m4b"]
			if outM4B != "" && library.SameFileOrPath(outM4B, m4bOutPath) {
				fp, _ := library.FastFingerprintFile(outM4B)
				stillStale := m.PublishGen(j.BookSlug) != startGen
				_ = m.DB.UpsertPublishedExport(db.PublishedExportRow{
					BookSlug:        j.BookSlug,
					Format:          "m4b",
					DestPath:        outM4B,
					FastFingerprint: fp,
					Stale:           stillStale,
				})
				publishedDirect = true
				// If a rename/metadata update moved the published M4B to a new path, remove the
				// superseded Varrovox-owned old file so Plex/ABS does not keep stale duplicates.
				if prevPub != nil && prevPub.DestPath != "" && !library.SameFileOrPath(prevPub.DestPath, outM4B) {
					m.cleanupSupersededPublishedM4B(j.BookSlug, prevPub, probeFn)
				}
				if stillStale {
					m.ScheduleRepublishM4B(j.BookSlug)
				}
			}
		}
		if autoExport && m.OnExport != nil && pkgRes != nil {
			exportArts := make(map[string]string, len(pkgRes.Artifacts))
			for k, v := range pkgRes.Artifacts {
				if k == "m4b" && publishedDirect {
					continue // already written atomically straight to the publish target (zero double-copy)
				}
				exportArts[k] = v
			}
			if len(exportArts) > 0 {
				m.OnExport(j.BookSlug, exportArts)
			}
		}
		_, _ = m.Lib.SyncBook(j.BookSlug)
		res = pkgRes

	case "enrich_metadata":
		if m.MetadataEnricher == nil {
			runErr = fmt.Errorf("metadata enrichment is not enabled on this server")
			break
		}
		res, runErr = m.MetadataEnricher(ctx, params, updateProgress)

	default:
		runErr = fmt.Errorf("unknown job kind %q", j.Kind)
	}

	if runErr != nil {
		if m.shuttingDown.Load() && !m.wasUserCancelled(id) {
			// Graceful server shutdown: re-queue cleanly without counting against crash attempts
			j.Status = "queued"
			if j.Attempts > 0 {
				j.Attempts--
			}
			j.StartedAt = ""
			j.FinishedAt = ""
			j.ProgressMsg = "Paused for restart — will resume"
			_ = m.DB.UpdateJob(*j)
			log.Printf("[jobs] paused job %s (%s %s) for clean restart", shortID(j.ID), j.Kind, j.BookSlug)
			return
		}
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		if ctx.Err() == context.Canceled || m.wasUserCancelled(id) {
			j.Status = "cancelled"
			j.ProgressMsg = "Cancelled"
		} else {
			j.Status = "failed"
			errMsg := strings.TrimSpace(runErr.Error())
			if errMsg == "" {
				errMsg = "job failed without an error message"
			}
			j.Error = errMsg
			j.ProgressMsg = "Failed"
		}
	} else {
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		j.Status = "done"
		j.ProgressPct = 100
		j.ProgressMsg = "Complete"
		if rb, err := json.Marshal(res); err == nil {
			j.ResultJSON = string(rb)
		}
	}
	_ = m.DB.UpdateJob(*j)
	m.Hub.Publish("job_updated", *j)
	if j.BookSlug != "" {
		m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
	}
}

func (m *Manager) wasUserCancelled(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.userCancelled[id]
}

func extractIntSlice(v any) []int {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(arr))
	for _, x := range arr {
		if f, ok := x.(float64); ok {
			out = append(out, int(f))
		}
	}
	return out
}

func extractStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if s, ok2 := v.([]string); ok2 {
			return s
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func boolParam(m map[string]any, key string, def bool) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return def
}

// sameAuthorIdentity reports whether two author strings share a normalized surname/token
// (e.g. "graf Leo Tolstoy" vs "Leo Tolstoy"), so Gutenberg import cleanup never overwrites
// an unrelated or manually customized author.
func sameAuthorIdentity(a, b string) bool {
	ka := db.NormalizeBookMatchKey("x", a)
	kb := db.NormalizeBookMatchKey("x", b)
	return ka != "" && ka == kb
}

// refreshExternalTracksSidecar keeps books/<slug>/out/external_tracks.json synchronized with current
// containment-checked book_audio_tracks paths, removing any stale sidecar if tracks are gone or disabled.
func (m *Manager) refreshExternalTracksSidecar(slug string) error {
	if m.DB == nil || m.Lib == nil || slug == "" {
		return nil
	}
	dir, err := m.Lib.BookDir(slug)
	if err != nil {
		return nil
	}
	outDir := filepath.Join(dir, "out")
	sidecarPath := filepath.Join(outDir, "external_tracks.json")
	tracks, err := m.DB.ListBookAudioTracks(slug)
	if err != nil || len(tracks) == 0 {
		_ = os.Remove(sidecarPath)
		return nil
	}
	type extEntry struct {
		ID              string `json:"id"`
		Path            string `json:"path"`
		Ext             string `json:"ext"`
		Codec           string `json:"codec"`
		SampleRate      int    `json:"sample_rate"`
		Channels        int    `json:"channels"`
		BitRate         int    `json:"bit_rate"`
		DurationMS      int64  `json:"duration_ms"`
		TimelineStartMS int64  `json:"timeline_start_ms"`
		TimelineEndMS   int64  `json:"timeline_end_ms"`
	}
	entries := make([]extEntry, 0, len(tracks))
	for _, tr := range tracks {
		if ok, err := m.Lib.IsPathInsideEnabledRoot(tr.SourcePath); ok && err == nil {
			resolved, rErr := filepath.EvalSymlinks(tr.SourcePath)
			if rErr != nil {
				resolved = tr.SourcePath
			}
			entries = append(entries, extEntry{
				ID:              tr.TrackID,
				Path:            resolved,
				Ext:             tr.Ext,
				Codec:           tr.Codec,
				SampleRate:      tr.SampleRate,
				Channels:        tr.Channels,
				BitRate:         tr.BitRate,
				DurationMS:      tr.DurationMS,
				TimelineStartMS: tr.TimelineStartMS,
				TimelineEndMS:   tr.TimelineEndMS,
			})
		}
	}
	if len(entries) != len(tracks) {
		// Fail closed: remove any stale sidecar so Readaloud packaging never slices disabled or escaped files.
		_ = os.Remove(sidecarPath)
		return fmt.Errorf("%d of %d external audiobook track(s) are currently unavailable or disabled", len(tracks)-len(entries), len(tracks))
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(map[string]any{"version": 1, "tracks": entries}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(outDir, ".external-tracks-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(payload, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, sidecarPath)
}

// cleanupSupersededPublishedM4B removes a previously published Varrovox-owned M4B after a
// rename/metadata update publishes to a new path, verifying ownership and publish-root containment
// so unrelated human audiobooks can never be deleted.
func (m *Manager) cleanupSupersededPublishedM4B(slug string, prev *db.PublishedExportRow, probeFn func(string) (string, error)) {
	if m.Lib == nil || prev == nil || prev.DestPath == "" {
		return
	}
	pubRoot := m.Lib.PublishRootForPath(prev.DestPath)
	if pubRoot == "" || !m.Lib.IsPathInsidePublishDir(prev.DestPath) {
		return
	}
	st, err := os.Lstat(prev.DestPath)
	if err != nil || st.IsDir() || (st.Mode()&os.ModeSymlink != 0) {
		return
	}
	owned := false
	if probeFn != nil {
		if tagSlug, pErr := probeFn(prev.DestPath); pErr == nil && strings.TrimSpace(tagSlug) != "" {
			owned = strings.TrimSpace(tagSlug) == slug
		}
	}
	if !owned && prev.FastFingerprint != "" {
		if curFP, fErr := library.FastFingerprintFile(prev.DestPath); fErr == nil && curFP == prev.FastFingerprint {
			owned = true
		}
	}
	if !owned {
		return
	}
	if err := os.Remove(prev.DestPath); err != nil {
		return
	}
	// Prune now-empty book/author subfolders strictly inside pubRoot.
	cur := filepath.Dir(prev.DestPath)
	for i := 0; i < 3; i++ {
		if library.SameFileOrPath(cur, pubRoot) {
			break
		}
		if err := os.Remove(cur); err != nil {
			break
		}
		cur = filepath.Dir(cur)
	}
}

// ensureBookExtracted transparently unpacks an unextracted external EPUB (zero-copy)
// so scan, auto-prep, and render jobs never require a separate manual "Prepare" step.
func (m *Manager) ensureBookExtracted(ctx context.Context, slug string, updateProgress func(int, string)) error {
	if m.DB == nil || m.Lib == nil || m.Worker == nil || slug == "" {
		return nil
	}
	row, err := m.DB.GetBook(slug)
	if err != nil || row == nil || !row.HasEPUB || row.EpubExtracted {
		return nil
	}
	epubPath, epErr := m.Lib.ResolveSourceEbook(slug)
	if epErr != nil || epubPath == "" {
		return fmt.Errorf("source ebook unavailable (external volume may be offline)")
	}
	if _, stErr := os.Stat(epubPath); stErr != nil {
		return fmt.Errorf("source ebook no longer exists on disk (%s)", filepath.Base(epubPath))
	}
	if updateProgress != nil {
		updateProgress(4, "Preparing chapters…")
	}
	var extErr error
	if ext, ok := m.Worker.(worker.ExternalExtractor); ok {
		_, extErr = ext.ExtractWithOpts(ctx, worker.ExtractOpts{
			EPUB:     epubPath,
			Slug:     slug,
			Force:    false,
			CopyEPUB: false,
		})
	} else {
		_, extErr = m.Worker.Extract(ctx, epubPath, slug, false)
	}
	if extErr != nil {
		return fmt.Errorf("prepare chapters failed: %w", extErr)
	}
	_, _ = m.Lib.SyncBook(slug)
	if m.Hub != nil {
		m.Hub.Publish("library_updated", map[string]string{"slug": slug})
	}
	return nil
}
