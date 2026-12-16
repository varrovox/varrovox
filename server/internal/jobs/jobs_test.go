package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/worker"
)

type fakeWorker struct {
	mu        sync.Mutex
	onExtract func(ctx context.Context, epubPath, slug string, force bool) (*worker.ExtractResult, error)
	onScan    func(ctx context.Context, slug string) (map[string]any, error)
	onRender  func(ctx context.Context, slug string, only []int, onProgress worker.ProgressFunc) (map[string]any, error)
	calls     [][]int
}

func (f *fakeWorker) Extract(ctx context.Context, epubPath, slug string, force bool) (*worker.ExtractResult, error) {
	f.mu.Lock()
	fn := f.onExtract
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, epubPath, slug, force)
	}
	return &worker.ExtractResult{Slug: slug}, nil
}
func (f *fakeWorker) ExtractWithOpts(ctx context.Context, opts worker.ExtractOpts) (*worker.ExtractResult, error) {
	return f.Extract(ctx, opts.EPUB, opts.Slug, opts.Force)
}
func (f *fakeWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	f.mu.Lock()
	fn := f.onScan
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, slug)
	}
	return map[string]any{}, nil
}
func (f *fakeWorker) Prep(ctx context.Context, slug string, onProgress worker.ProgressFunc) (json.RawMessage, error) {
	return json.RawMessage(`{"lexicon":[],"sentence_edits":[],"sentence_skips":[]}`), nil
}
func (f *fakeWorker) Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *model.LexiconEntry) (*worker.SayResult, error) {
	return &worker.SayResult{}, nil
}
func (f *fakeWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*worker.ProofResult, error) {
	return &worker.ProofResult{}, nil
}
func (f *fakeWorker) Render(ctx context.Context, slug string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
	cp := append([]int(nil), only...)
	f.mu.Lock()
	f.calls = append(f.calls, cp)
	fn := f.onRender
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, slug, cp, onProgress)
	}
	for _, ch := range cp {
		if onProgress != nil {
			onProgress(map[string]any{"event": "chapter_done", "chapter": float64(ch), "audio": "audio/ch.m4a"})
		}
	}
	return map[string]any{"chapters": len(cp)}, nil
}
func (f *fakeWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return &worker.PackageResult{Artifacts: map[string]string{}}, nil
}
func (f *fakeWorker) PackageWithOpts(ctx context.Context, slug string, opts worker.PackageOpts, onProgress worker.ProgressFunc) (*worker.PackageResult, error) {
	return f.Package(ctx, slug, opts.M4B, opts.MP3, opts.Readaloud, onProgress)
}
func (f *fakeWorker) ImportAudio(ctx context.Context, opts worker.ImportAudioOpts, onProgress worker.ProgressFunc) (*worker.ExtractResult, error) {
	return &worker.ExtractResult{Slug: opts.Slug}, nil
}
func (f *fakeWorker) Align(ctx context.Context, opts worker.AlignOpts, onProgress worker.ProgressFunc) (map[string]any, error) {
	return map[string]any{"slug": opts.Book}, nil
}
func (f *fakeWorker) Status() worker.WorkerStatus { return worker.WorkerStatus{Mode: "fake"} }
func (f *fakeWorker) Close() error                { return nil }

func setupTestEnv(t *testing.T) (*db.DB, *library.Service, string) {
	t.Helper()
	tmp := t.TempDir()
	database, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	booksDir := filepath.Join(tmp, "books")
	slug := "demo-book"
	bookDir := filepath.Join(booksDir, slug)
	if err := os.MkdirAll(filepath.Join(bookDir, "script"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	toml := `title = "Demo Book"
author = "Tester"
voice = "bm_lewis"
lang = "b"
speed = 1.0

[[chapters]]
title = "Chapter One"
file = "01.md"

[[chapters]]
title = "Chapter Two"
file = "02.md"

[[chapters]]
title = "Chapter Three"
file = "03.md"
`
	if err := os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(toml), 0o644); err != nil {
		t.Fatalf("write book.toml: %v", err)
	}
	for _, name := range []string{"01.md", "02.md", "03.md"} {
		_ = os.WriteFile(filepath.Join(bookDir, "script", name), []byte("# Heading\n\nHello world.\n"), 0o644)
	}

	lib := &library.Service{
		BooksDir:    booksDir,
		LexiconsDir: filepath.Join(tmp, "lexicons"),
		DB:          database,
	}
	if err := lib.SyncAll(); err != nil {
		t.Fatalf("sync all: %v", err)
	}
	return database, lib, slug
}

func waitForJobStatus(t *testing.T, database *db.DB, id, want string) *db.JobRow {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := database.GetJob(id)
		if err == nil && j != nil && j.Status == want {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	j, _ := database.GetJob(id)
	t.Fatalf("timed out waiting for job %s status=%q; got %+v", id, want, j)
	return nil
}

func TestGracefulShutdownPausesAndAutoResumesFromCheckpoint(t *testing.T) {
	database, lib, slug := setupTestEnv(t)

	ch1Done := make(chan struct{})
	fw1 := &fakeWorker{
		onRender: func(ctx context.Context, s string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
			onProgress(map[string]any{"event": "chapter_start", "chapter": float64(1), "progress": float64(1), "total": float64(3), "title": "Chapter One"})
			onProgress(map[string]any{"event": "chapter_done", "chapter": float64(1), "audio": "audio/01.m4a"})
			close(ch1Done)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	hub1 := events.NewHub()
	defer hub1.Close()
	jm1 := jobs.NewManager(database, lib, fw1, nil, hub1)
	job, err := jm1.Enqueue(slug, "render", map[string]any{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	select {
	case <-ch1Done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chapter 1 checkpoint")
	}

	// Simulate clean server stop (SIGINT/SIGTERM)
	jm1.Close()

	paused, err := database.GetJob(job.ID)
	if err != nil || paused == nil {
		t.Fatalf("get paused job: %v", err)
	}
	if paused.Status != "queued" {
		t.Fatalf("expected paused status=queued, got %q (err=%q)", paused.Status, paused.Error)
	}
	if paused.Attempts != 0 {
		t.Fatalf("expected graceful pause not to burn crash attempts, got attempts=%d", paused.Attempts)
	}

	// Simulate server restart with a fresh Manager against the same SQLite DB
	fw2 := &fakeWorker{}
	hub2 := events.NewHub()
	defer hub2.Close()
	jm2 := jobs.NewManager(database, lib, fw2, nil, hub2)
	defer jm2.Close()

	done := waitForJobStatus(t, database, job.ID, "done")
	if done.ProgressPct != 100 {
		t.Fatalf("expected progress 100, got %d", done.ProgressPct)
	}

	fw2.mu.Lock()
	defer fw2.mu.Unlock()
	var flattened []int
	for _, call := range fw2.calls {
		flattened = append(flattened, call...)
	}
	if !reflect.DeepEqual(flattened, []int{2, 3}) {
		t.Fatalf("expected resumed render to only render remaining chapters [2 3], got %v", fw2.calls)
	}
}

func TestCrashRecoveryAndCrashLoopGuard(t *testing.T) {
	database, lib, slug := setupTestEnv(t)

	// Simulate two jobs left in 'running' state after a hard crash (SIGKILL)
	resumable := db.JobRow{
		ID:         "crash-resumable",
		BookSlug:   slug,
		Kind:       "render",
		Status:     "running",
		ParamsJSON: `{"only":[2],"completed_chapters":[]}`,
		Attempts:   1,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	poisoned := db.JobRow{
		ID:         "crash-poisoned",
		BookSlug:   slug,
		Kind:       "render",
		Status:     "running",
		ParamsJSON: `{"only":[3]}`,
		Attempts:   jobs.MaxCrashAttempts,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if err := database.CreateJob(resumable); err != nil {
		t.Fatalf("create resumable: %v", err)
	}
	if err := database.CreateJob(poisoned); err != nil {
		t.Fatalf("create poisoned: %v", err)
	}

	fw := &fakeWorker{}
	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	waitForJobStatus(t, database, resumable.ID, "done")
	failed := waitForJobStatus(t, database, poisoned.ID, "failed")
	if failed.Error == "" {
		t.Fatalf("expected crash-loop error message on poisoned job")
	}

	fw.mu.Lock()
	defer fw.mu.Unlock()
	if len(fw.calls) != 1 || !reflect.DeepEqual(fw.calls[0], []int{2}) {
		t.Fatalf("expected only resumable chapter [2] to run, got %v", fw.calls)
	}
}

func TestUserCancelAndRetryPreservesCheckpoint(t *testing.T) {
	database, lib, slug := setupTestEnv(t)

	ch1Done := make(chan struct{})
	firstRun := true
	var mu sync.Mutex
	fw := &fakeWorker{
		onRender: func(ctx context.Context, s string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
			mu.Lock()
			isFirst := firstRun
			firstRun = false
			mu.Unlock()
			if isFirst {
				onProgress(map[string]any{"event": "chapter_done", "chapter": float64(1), "audio": "audio/01.m4a"})
				close(ch1Done)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			for _, c := range only {
				onProgress(map[string]any{"event": "chapter_done", "chapter": float64(c), "audio": "audio/02.m4a"})
			}
			return map[string]any{"chapters": len(only)}, nil
		},
	}

	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	job, err := jm.Enqueue(slug, "render", map[string]any{"only": []int{1, 2}})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	select {
	case <-ch1Done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chapter 1")
	}

	if err := jm.Cancel(job.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	waitForJobStatus(t, database, job.ID, "cancelled")

	if _, err := jm.Retry(job.ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	waitForJobStatus(t, database, job.ID, "done")

	fw.mu.Lock()
	defer fw.mu.Unlock()
	if len(fw.calls) != 2 {
		t.Fatalf("expected 2 render calls, got %d (%v)", len(fw.calls), fw.calls)
	}
	if !reflect.DeepEqual(fw.calls[1], []int{2}) {
		t.Fatalf("expected retry to skip completed chapter 1 and only render [2], got %v", fw.calls[1])
	}
}

func TestHighPriorityPreemptsBulkRenderAtChapterBoundary(t *testing.T) {
	database, lib, slug := setupTestEnv(t)

	ch1Started := make(chan struct{})
	releaseCh1 := make(chan struct{})
	var eventsMu sync.Mutex
	var evLog []string

	fw := &fakeWorker{
		onRender: func(ctx context.Context, s string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
			eventsMu.Lock()
			for _, ch := range only {
				evLog = append(evLog, "render:"+string(rune('0'+ch)))
			}
			first := len(evLog) == 1
			eventsMu.Unlock()
			if first {
				close(ch1Started)
				<-releaseCh1
			}
			for _, ch := range only {
				if onProgress != nil {
					onProgress(map[string]any{"event": "chapter_done", "chapter": float64(ch), "audio": "audio/ch.m4a"})
				}
			}
			return map[string]any{"chapters": len(only)}, nil
		},
	}

	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	// Enqueue a low-priority bulk 3-chapter render.
	bulk, err := jm.Enqueue(slug, "render", map[string]any{"only": []int{1, 2, 3}})
	if err != nil {
		t.Fatalf("enqueue bulk: %v", err)
	}
	select {
	case <-ch1Started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chapter 1 to start")
	}

	// While chapter 1 is running, enqueue a high-priority hotfix render for chapter 3.
	hotfix, err := jm.EnqueueWithPriority(slug, "render", map[string]any{"only": []int{3}}, true)
	if err != nil {
		t.Fatalf("enqueue priority: %v", err)
	}

	// Let chapter 1 complete; bulk render should yield so hotfix runs before chapters 2 & 3.
	close(releaseCh1)

	waitForJobStatus(t, database, hotfix.ID, "done")
	bulkDone := waitForJobStatus(t, database, bulk.ID, "done")
	if bulkDone.Attempts != 1 {
		t.Fatalf("preemption should not burn extra crash attempts (expected 1 total attempt), got attempts=%d", bulkDone.Attempts)
	}

	eventsMu.Lock()
	got := append([]string(nil), evLog...)
	eventsMu.Unlock()
	// Chapter 1 runs first, then high-priority ch 3 runs BEFORE bulk resumes ch 2 and ch 3.
	want := []string{"render:1", "render:3", "render:2", "render:3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected preemption order %v, got %v", want, got)
	}
}

func TestRetryRejectsDoneJob(t *testing.T) {
	database, lib, slug := setupTestEnv(t)
	fw := &fakeWorker{}
	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	job, err := jm.Enqueue(slug, "scan", map[string]any{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	waitForJobStatus(t, database, job.ID, "done")

	if _, err := jm.Retry(job.ID); err == nil {
		t.Fatal("expected Retry on a done job to return an error")
	}
}

func TestChapterProgressPreservesTitleAndPercent(t *testing.T) {
	database, lib, slug := setupTestEnv(t)

	gotProgress := make(chan struct{})
	release := make(chan struct{})
	fw := &fakeWorker{
		onRender: func(ctx context.Context, s string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
			onProgress(map[string]any{"event": "chapter_start", "chapter": float64(2), "progress": float64(1), "total": float64(1), "title": "Part One"})
			onProgress(map[string]any{"event": "chapter_progress", "chapter": float64(2), "percent": float64(25)})
			close(gotProgress)
			<-release
			onProgress(map[string]any{"event": "chapter_done", "chapter": float64(2), "audio": "audio/02.m4a"})
			return map[string]any{"chapters": 1}, nil
		},
	}

	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	job, err := jm.Enqueue(slug, "render", map[string]any{"only": []int{2}})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	select {
	case <-gotProgress:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chapter_progress")
	}

	cur, err := database.GetJob(job.ID)
	if err != nil || cur == nil {
		t.Fatalf("get job: %v", err)
	}
	if cur.ProgressPct != 25 {
		t.Fatalf("expected ProgressPct=25, got %d", cur.ProgressPct)
	}
	if !strings.Contains(cur.ProgressMsg, "Part One") || !strings.Contains(cur.ProgressMsg, "25%") {
		t.Fatalf("expected ProgressMsg with chapter title and percent, got %q", cur.ProgressMsg)
	}

	close(release)
	waitForJobStatus(t, database, job.ID, "done")
}

func TestRemoveAndClearJobs(t *testing.T) {
	database, lib, slug := setupTestEnv(t)

	started := make(chan struct{})
	release := make(chan struct{})
	fw := &fakeWorker{
		onRender: func(ctx context.Context, s string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
			close(started)
			<-release
			return map[string]any{"chapters": 1}, nil
		},
	}

	hub := events.NewHub()
	defer hub.Close()
	evCh := hub.Subscribe()
	defer hub.Unsubscribe(evCh)

	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	// Seed finished rows directly.
	for _, j := range []db.JobRow{
		{ID: "job-done-1", BookSlug: slug, Kind: "scan", Status: "done", ProgressPct: 100},
		{ID: "job-fail-1", BookSlug: slug, Kind: "align", Status: "failed", Error: "missing file"},
		{ID: "job-fail-2", BookSlug: slug, Kind: "render", Status: "failed", Error: "boom"},
		{ID: "job-cancel-1", BookSlug: slug, Kind: "package", Status: "cancelled"},
	} {
		if err := database.CreateJob(j); err != nil {
			t.Fatalf("create %s: %v", j.ID, err)
		}
	}

	// Start an active running job and a queued job behind it.
	runningJob, err := jm.Enqueue(slug, "render", map[string]any{"only": []int{1}})
	if err != nil {
		t.Fatalf("enqueue running: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for running job to start")
	}
	queuedJob, err := jm.Enqueue(slug, "scan", map[string]any{})
	if err != nil {
		t.Fatalf("enqueue queued: %v", err)
	}

	// Removing active (running or queued) jobs must fail with ErrJobActive.
	if err := jm.Remove(runningJob.ID); !errors.Is(err, jobs.ErrJobActive) {
		t.Fatalf("expected ErrJobActive for running job, got %v", err)
	}
	if err := jm.Remove(queuedJob.ID); !errors.Is(err, jobs.ErrJobActive) {
		t.Fatalf("expected ErrJobActive for queued job, got %v", err)
	}
	if err := jm.Remove("nonexistent"); !errors.Is(err, jobs.ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound for unknown job, got %v", err)
	}

	// Removing a single finished job succeeds and publishes jobs_cleared.
	if err := jm.Remove("job-fail-1"); err != nil {
		t.Fatalf("remove job-fail-1: %v", err)
	}
	if got, err := database.GetJob("job-fail-1"); err != nil || got != nil {
		t.Fatalf("expected job-fail-1 deleted, got %+v err=%v", got, err)
	}
	waitForEvent := func(wantType string) events.Event {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-evCh:
				if ev.Type == wantType {
					return ev
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE event %q", wantType)
			}
		}
	}
	waitForEvent("jobs_cleared")

	// Clearing invalid or active status must fail without removing anything.
	if _, err := jm.Clear([]string{"running"}); !errors.Is(err, jobs.ErrInvalidClearStatus) {
		t.Fatalf("expected ErrInvalidClearStatus for running, got %v", err)
	}
	if _, err := jm.Clear([]string{"failed", "queued"}); !errors.Is(err, jobs.ErrInvalidClearStatus) {
		t.Fatalf("expected ErrInvalidClearStatus for failed+queued, got %v", err)
	}
	if got, _ := database.GetJob("job-fail-2"); got == nil {
		t.Fatal("failed job must remain after rejected Clear")
	}

	// Clear only failed jobs: removes job-fail-2, keeps done, cancelled, running, queued.
	removed, err := jm.Clear([]string{"failed"})
	if err != nil || removed != 1 {
		t.Fatalf("expected Clear(failed) removed=1, got removed=%d err=%v", removed, err)
	}
	waitForEvent("jobs_cleared")
	if got, _ := database.GetJob("job-fail-2"); got != nil {
		t.Fatal("job-fail-2 should have been cleared")
	}
	if got, _ := database.GetJob("job-done-1"); got == nil {
		t.Fatal("job-done-1 should remain after Clear(failed)")
	}
	if got, _ := database.GetJob("job-cancel-1"); got == nil {
		t.Fatal("job-cancel-1 should remain after Clear(failed)")
	}

	// Clear all finished jobs: removes done + cancelled, preserves running + queued.
	removed, err = jm.Clear(nil)
	if err != nil || removed != 2 {
		t.Fatalf("expected Clear(nil) removed=2, got removed=%d err=%v", removed, err)
	}
	waitForEvent("jobs_cleared")
	if got, _ := database.GetJob("job-done-1"); got != nil {
		t.Fatal("job-done-1 should have been cleared")
	}
	if got, _ := database.GetJob("job-cancel-1"); got != nil {
		t.Fatal("job-cancel-1 should have been cleared")
	}
	if got, _ := database.GetJob(runningJob.ID); got == nil {
		t.Fatal("running job must never be cleared")
	}
	if got, _ := database.GetJob(queuedJob.ID); got == nil {
		t.Fatal("queued job must never be cleared")
	}

	close(release)
	waitForJobStatus(t, database, runningJob.ID, "done")
	waitForJobStatus(t, database, queuedJob.ID, "done")
}

func TestListJobsPreservesAllActiveAndCancelQueued(t *testing.T) {
	database, lib, slug := setupTestEnv(t)
	started := make(chan struct{})
	release := make(chan struct{})
	fw := &fakeWorker{
		onRender: func(ctx context.Context, s string, only []int, onProgress worker.ProgressFunc) (map[string]any, error) {
			close(started)
			<-release
			return map[string]any{"chapters": 1}, nil
		},
	}
	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	// Seed 65 finished jobs first so finished rows exceed the default limit=50.
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 65; i++ {
		_ = database.CreateJob(db.JobRow{
			ID:        fmt.Sprintf("done-%03d", i),
			BookSlug:  slug,
			Kind:      "align",
			Status:    "done",
			CreatedAt: base.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
		})
	}

	// Enqueue 1 running job + 60 queued jobs (exceeding limit=50).
	runningJob, err := jm.Enqueue(slug, "render", map[string]any{"only": []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for running job to start")
	}
	queuedIDs := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		qj, err := jm.Enqueue(fmt.Sprintf("book-%03d", i), "align", nil)
		if err != nil {
			t.Fatal(err)
		}
		queuedIDs = append(queuedIDs, qj.ID)
	}

	// ListJobsWithRecent(10) must STILL return the running job first + ALL 60 queued jobs in FIFO order + 10 recent finished jobs.
	list, err := database.ListJobsWithRecent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1+60+10 {
		t.Fatalf("expected 71 jobs (1 running + 60 queued + 10 done), got %d", len(list))
	}
	if list[0].ID != runningJob.ID || list[0].Status != "running" {
		t.Fatalf("expected running job first, got %+v", list[0])
	}
	if list[1].ID != queuedIDs[0] || list[60].ID != queuedIDs[59] {
		t.Fatalf("expected queued jobs in FIFO order, got first=%s last=%s", list[1].ID, list[60].ID)
	}
	// ListJobs(10) also never drops any of the 61 active jobs.
	listCapped, err := database.ListJobs(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listCapped) != 61 {
		t.Fatalf("expected all 61 active jobs under ListJobs(10), got %d", len(listCapped))
	}

	// Indexed ActiveJobKindForSlug finds the running job and any queued job.
	if kind, err := database.ActiveJobKindForSlug(slug); err != nil || kind != "render" {
		t.Fatalf("expected active kind=render for %s, got %q err=%v", slug, kind, err)
	}
	if kind, err := database.ActiveJobKindForSlug("book-059"); err != nil || kind != "align" {
		t.Fatalf("expected active kind=align for book-059, got %q err=%v", kind, err)
	}

	// CancelQueued cancels all 60 waiting jobs while leaving the running job intact.
	sub := hub.Subscribe()
	defer hub.Unsubscribe(sub)
	cancelled, err := jm.CancelQueued()
	if err != nil {
		t.Fatal(err)
	}
	if cancelled != 60 {
		t.Fatalf("expected 60 cancelled queued jobs, got %d", cancelled)
	}
	select {
	case ev := <-sub:
		if ev.Type != "jobs_cleared" {
			t.Fatalf("expected jobs_cleared event on hub, got %q", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for jobs_cleared hub event")
	}
	if got, _ := database.GetJob(runningJob.ID); got == nil || got.Status != "running" {
		t.Fatalf("running job must stay running after CancelQueued, got %+v", got)
	}
	if got, _ := database.GetJob(queuedIDs[0]); got == nil || got.Status != "cancelled" {
		t.Fatalf("queued job should be cancelled, got %+v", got)
	}
	if kind, err := database.ActiveJobKindForSlug("book-059"); err != nil || kind != "" {
		t.Fatalf("expected no active job for book-059 after CancelQueued, got %q err=%v", kind, err)
	}

	close(release)
	waitForJobStatus(t, database, runningJob.ID, "done")
}

func TestImmediateRetryAndRemoveAfterTerminalState(t *testing.T) {
	database, lib, slug := setupTestEnv(t)
	var failScan atomic.Bool
	fw := &fakeWorker{
		onScan: func(ctx context.Context, s string) (map[string]any, error) {
			if failScan.Load() {
				return nil, fmt.Errorf("transient scan error")
			}
			return map[string]any{"ok": true}, nil
		},
	}
	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	// Repeatedly trigger immediate Retry/Remove right on terminal DB visibility to catch
	// any window where m.cancels still marks a finished job as running.
	for i := 0; i < 10; i++ {
		failScan.Store(true)
		j, err := jm.Enqueue(slug, "scan", map[string]any{})
		if err != nil {
			t.Fatalf("enqueue failed scan %d: %v", i, err)
		}
		waitForJobStatus(t, database, j.ID, "failed")

		failScan.Store(false)
		retried, err := jm.Retry(j.ID)
		if err != nil {
			t.Fatalf("retry failed job %d: %v", i, err)
		}
		if retried.Status != "queued" && retried.Status != "running" && retried.Status != "done" {
			t.Fatalf("expected retried job %d to re-enter active/done flow, got %q", i, retried.Status)
		}
		waitForJobStatus(t, database, j.ID, "done")

		if _, err := jm.Retry(j.ID); err == nil {
			t.Fatalf("iteration %d: expected Retry on done job to fail", i)
		}
		if err := jm.Remove(j.ID); err != nil {
			t.Fatalf("iteration %d: expected immediate Remove on done job to succeed, got %v", i, err)
		}
	}
}

func TestFailedUploadJobCanRetryAndCleansUpOnRemove(t *testing.T) {
	database, lib, slug := setupTestEnv(t)
	var failExtract atomic.Bool
	fw := &fakeWorker{
		onExtract: func(ctx context.Context, epubPath, s string, force bool) (*worker.ExtractResult, error) {
			if failExtract.Load() {
				return nil, fmt.Errorf("transient extract error")
			}
			return &worker.ExtractResult{Slug: slug}, nil
		},
	}
	hub := events.NewHub()
	defer hub.Close()
	jm := jobs.NewManager(database, lib, fw, nil, hub)
	defer jm.Close()

	// 1. Failed upload keeps temp file so Retry succeeds and cleans up afterward.
	tmpUpload1 := filepath.Join(t.TempDir(), "upload-retry.epub")
	if err := os.WriteFile(tmpUpload1, []byte("epub-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	failExtract.Store(true)
	j1, err := jm.Enqueue("", model.JobKindExtract, map[string]any{
		"epub":           tmpUpload1,
		"slug":           slug,
		"cleanup_upload": true,
		"skip_scan":      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForJobStatus(t, database, j1.ID, "failed")
	if _, err := os.Stat(tmpUpload1); err != nil {
		t.Fatalf("expected temp upload to survive failed extract for Retry, stat err=%v", err)
	}
	failExtract.Store(false)
	if _, err := jm.Retry(j1.ID); err != nil {
		t.Fatalf("retry failed upload job: %v", err)
	}
	waitForJobStatus(t, database, j1.ID, "done")
	if _, err := os.Stat(tmpUpload1); !os.IsNotExist(err) {
		t.Fatalf("expected temp upload cleaned up after successful retry, stat err=%v", err)
	}

	// 2. Removing a failed upload job cleans up its temp upload file and cleanup_dir.
	tmpDir2 := filepath.Join(t.TempDir(), "claimed-test")
	_ = os.MkdirAll(tmpDir2, 0o755)
	tmpUpload2 := filepath.Join(tmpDir2, "upload-remove.epub")
	if err := os.WriteFile(tmpUpload2, []byte("epub-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	failExtract.Store(true)
	j2, err := jm.Enqueue("", model.JobKindExtract, map[string]any{
		"epub":           tmpUpload2,
		"slug":           slug,
		"cleanup_upload": true,
		"cleanup_dir":    tmpDir2,
		"skip_scan":      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForJobStatus(t, database, j2.ID, "failed")
	if err := jm.Remove(j2.ID); err != nil {
		t.Fatalf("remove failed upload job: %v", err)
	}
	if _, err := os.Stat(tmpDir2); !os.IsNotExist(err) {
		t.Fatalf("expected cleanup_dir removed when failed job is removed, stat err=%v", err)
	}
}
