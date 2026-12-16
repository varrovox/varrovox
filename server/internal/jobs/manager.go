package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/prep"
	"github.com/varrovox/varrovox/server/internal/worker"
)

const MaxCrashAttempts = 3

var (
	ErrJobNotFound        = errors.New("job not found")
	ErrJobActive          = errors.New("cannot remove an active job; cancel it first")
	ErrInvalidClearStatus = errors.New("invalid job status")
)

func NormalizeClearStatuses(statuses []string) ([]string, error) {
	if len(statuses) == 0 {
		return []string{model.JobStatusDone, model.JobStatusFailed, model.JobStatusCancelled}, nil
	}
	out := make([]string, 0, len(statuses))
	seen := map[string]bool{}
	for _, raw := range statuses {
		st := strings.ToLower(strings.TrimSpace(raw))
		if st == "" {
			continue
		}
		switch st {
		case model.JobStatusDone, model.JobStatusFailed, model.JobStatusCancelled:
			if !seen[st] {
				seen[st] = true
				out = append(out, st)
			}
		default:
			return nil, fmt.Errorf("%w %q: only done, failed, or cancelled jobs can be cleared", ErrInvalidClearStatus, raw)
		}
	}
	if len(out) == 0 {
		return []string{model.JobStatusDone, model.JobStatusFailed, model.JobStatusCancelled}, nil
	}
	return out, nil
}

type ExportCallback func(slug string, artifacts map[string]string)

type MetadataEnrichFunc func(ctx context.Context, params map[string]any, updateProgress func(int, string)) (any, error)

type Manager struct {
	DB               *db.DB
	Lib              *library.Service
	Worker           worker.ConversionWorker
	Prep             *prep.Service
	Hub              *events.Hub
	OnExport         ExportCallback
	MetadataEnricher MetadataEnrichFunc

	AutoPublishM4BDefault bool
	ProbeM4BSlug          func(ctx context.Context, path string) (string, error)
	HotfixPublishDebounce time.Duration

	queueOpMu        sync.Mutex // serializes queue DB/memory transitions (Enqueue, Retry, Remove, CancelQueued, terminal completion); always acquired before mu
	mu               sync.Mutex
	highQ            []string
	lowQ             []string
	wakeCh           chan struct{}
	cancels          map[string]context.CancelFunc
	userCancelled    map[string]bool
	queued           map[string]bool
	republishTimers  map[string]*time.Timer
	pendingRepublish map[string]bool
	publishGen       map[string]uint64
	shuttingDown     atomic.Bool
	stopCh           chan struct{}
	wg               sync.WaitGroup
}

func NewManager(database *db.DB, lib *library.Service, w worker.ConversionWorker, p *prep.Service, hub *events.Hub) *Manager {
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
		pendingRepublish:      map[string]bool{},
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
	clear(m.pendingRepublish)
	m.mu.Unlock()
	m.wg.Wait()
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
		Status:      model.JobStatusQueued,
		ParamsJSON:  string(pb),
		ProgressPct: 0,
		ProgressMsg: "Queued",
		Priority:    priority,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	if priority {
		j.ProgressMsg = "Priority queued"
	}
	m.queueOpMu.Lock()
	if err := m.DB.CreateJob(j); err != nil {
		m.queueOpMu.Unlock()
		return nil, err
	}
	m.pushQueue(j.ID, priority)
	m.queueOpMu.Unlock()
	m.Hub.Publish("job_updated", j)
	return &j, nil
}

// Retry re-queues a failed or cancelled job, preserving any checkpointed completed chapters.
func (m *Manager) Retry(jobID string) (*db.JobRow, error) {
	m.queueOpMu.Lock()
	m.mu.Lock()
	_, running := m.cancels[jobID]
	alreadyQueued := m.queued[jobID]
	m.mu.Unlock()
	if alreadyQueued || running {
		j, err := m.DB.GetJob(jobID)
		m.queueOpMu.Unlock()
		return j, err
	}

	j, transitioned, err := m.DB.TransitionJobForRetry(jobID)
	if err != nil {
		m.queueOpMu.Unlock()
		return nil, err
	}
	if j == nil {
		m.queueOpMu.Unlock()
		return nil, fmt.Errorf("job %q not found", jobID)
	}
	if !transitioned {
		m.queueOpMu.Unlock()
		if j.Status == model.JobStatusRunning || j.Status == model.JobStatusQueued {
			return j, nil
		}
		if j.Status == model.JobStatusDone {
			return nil, fmt.Errorf("job %q is already complete", jobID)
		}
		return j, nil
	}

	m.mu.Lock()
	if !m.queued[j.ID] {
		if _, running := m.cancels[j.ID]; !running {
			m.queued[j.ID] = true
			if j.Priority {
				m.highQ = append(m.highQ, j.ID)
			} else {
				m.lowQ = append(m.lowQ, j.ID)
			}
		}
	}
	m.mu.Unlock()
	m.queueOpMu.Unlock()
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
	if j.Status == model.JobStatusQueued {
		j.Status = model.JobStatusCancelled
		j.ProgressMsg = "Cancelled"
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		if err := m.DB.UpdateJob(*j); err != nil {
			log.Printf("[jobs] failed to persist cancel for job %s: %v", shortID(j.ID), err)
		}
		m.Hub.Publish("job_updated", *j)
	}
	return nil
}

// CancelQueued drains all waiting (queued) jobs and marks them cancelled in SQLite
// without interrupting any currently running job or racing with concurrent Enqueue/Retry calls.
func (m *Manager) CancelQueued() (int64, error) {
	m.queueOpMu.Lock()
	m.mu.Lock()
	m.highQ = nil
	m.lowQ = nil
	m.queued = map[string]bool{}
	runningIDs := make([]string, 0, len(m.cancels))
	for id := range m.cancels {
		runningIDs = append(runningIDs, id)
	}
	m.mu.Unlock()

	cancelled, err := m.DB.CancelQueuedJobs(runningIDs)
	m.queueOpMu.Unlock()
	if err != nil {
		return 0, err
	}
	if cancelled > 0 {
		m.Hub.Publish("jobs_cleared", map[string]any{
			"cancelled": cancelled,
			"statuses":  []string{model.JobStatusQueued},
		})
	}
	return cancelled, nil
}

func cleanupJobUploadParams(paramsJSON string) {
	if strings.TrimSpace(paramsJSON) == "" {
		return
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(paramsJSON), &p); err != nil {
		return
	}
	if cleanupUpload, _ := p["cleanup_upload"].(bool); cleanupUpload {
		if epubPath, _ := p["epub"].(string); epubPath != "" {
			_ = os.Remove(epubPath)
		}
	}
	if cleanupDir, _ := p["cleanup_dir"].(string); cleanupDir != "" {
		_ = os.RemoveAll(cleanupDir)
	}
}

func (m *Manager) Remove(jobID string) error {
	id := strings.TrimSpace(jobID)
	if id == "" {
		return fmt.Errorf("%w", ErrJobNotFound)
	}
	m.queueOpMu.Lock()
	m.mu.Lock()
	isQueued := m.queued[id]
	_, isRunning := m.cancels[id]
	m.mu.Unlock()
	if isQueued || isRunning {
		m.queueOpMu.Unlock()
		return ErrJobActive
	}

	j, err := m.DB.GetJob(id)
	if err != nil {
		m.queueOpMu.Unlock()
		return err
	}
	if j == nil {
		m.queueOpMu.Unlock()
		return fmt.Errorf("%w: %q", ErrJobNotFound, id)
	}
	if j.Status == model.JobStatusQueued || j.Status == model.JobStatusRunning {
		m.queueOpMu.Unlock()
		return ErrJobActive
	}
	deleted, err := m.DB.DeleteFinishedJob(id)
	m.queueOpMu.Unlock()
	if err != nil {
		return err
	}
	if !deleted {
		return ErrJobActive
	}
	cleanupJobUploadParams(j.ParamsJSON)
	m.Hub.Publish("jobs_cleared", map[string]any{
		"ids":     []string{id},
		"removed": int64(1),
	})
	return nil
}

// finishJobTerminal atomically persists a job's terminal state and clears its active
// running entry under queueOpMu so concurrent Retry/Remove callers never observe a
// finished SQLite row while m.cancels still treats the job as running.
func (m *Manager) finishJobTerminal(j *db.JobRow) {
	m.queueOpMu.Lock()
	if err := m.DB.UpdateJob(*j); err != nil {
		log.Printf("[jobs] failed to persist final state (%s) for job %s: %v", j.Status, shortID(j.ID), err)
	}
	m.mu.Lock()
	delete(m.cancels, j.ID)
	delete(m.userCancelled, j.ID)
	m.mu.Unlock()
	m.queueOpMu.Unlock()
	m.Hub.Publish("job_updated", *j)
}

func (m *Manager) Clear(statuses []string) (int64, error) {
	clean, err := NormalizeClearStatuses(statuses)
	if err != nil {
		return 0, err
	}
	m.queueOpMu.Lock()
	paramsList, _ := m.DB.ListFinishedJobParams(clean)
	removed, err := m.DB.DeleteFinishedJobs(clean)
	m.queueOpMu.Unlock()
	if err != nil {
		return 0, err
	}
	for _, pj := range paramsList {
		cleanupJobUploadParams(pj)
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
			(*q)[0] = ""
			*q = (*q)[1:]
			if len(*q) == 0 {
				*q = nil
			}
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
	// Register cancel atomically under m.mu before returning so Cancel() cannot race runOne().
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

func (m *Manager) wasUserCancelled(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.userCancelled[id]
}
