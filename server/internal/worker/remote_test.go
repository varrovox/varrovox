package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
)

type stubLocalWorker struct {
	mu          sync.Mutex
	renderCalls int
	lastSlug    string
	lastOnly    []int
	renderErr   error
	renderRes   map[string]any
}

func (s *stubLocalWorker) Extract(ctx context.Context, epubPath, slug string, force bool) (*ExtractResult, error) {
	return &ExtractResult{Slug: slug}, nil
}
func (s *stubLocalWorker) ExtractWithOpts(ctx context.Context, opts ExtractOpts) (*ExtractResult, error) {
	return s.Extract(ctx, opts.EPUB, opts.Slug, opts.Force)
}
func (s *stubLocalWorker) ImportAudio(ctx context.Context, opts ImportAudioOpts, onProgress ProgressFunc) (*ExtractResult, error) {
	return &ExtractResult{Slug: opts.Slug}, nil
}
func (s *stubLocalWorker) Align(ctx context.Context, opts AlignOpts, onProgress ProgressFunc) (map[string]any, error) {
	return map[string]any{"ok": true}, nil
}
func (s *stubLocalWorker) Scan(ctx context.Context, slug string) (map[string]any, error) {
	return map[string]any{"ok": true}, nil
}
func (s *stubLocalWorker) Prep(ctx context.Context, slug string, onProgress ProgressFunc) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (s *stubLocalWorker) Say(ctx context.Context, slug, text string, raw bool, voice, lang string, speed float64, outPath string, override *model.LexiconEntry) (*SayResult, error) {
	return &SayResult{}, nil
}
func (s *stubLocalWorker) Proof(ctx context.Context, slug string, compare bool, outPath string) (*ProofResult, error) {
	return &ProofResult{}, nil
}
func (s *stubLocalWorker) Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error) {
	s.mu.Lock()
	s.renderCalls++
	s.lastSlug = slug
	s.lastOnly = append([]int(nil), only...)
	err := s.renderErr
	res := s.renderRes
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return map[string]any{"local": true, "chapters": len(only)}, nil
}
func (s *stubLocalWorker) Package(ctx context.Context, slug string, m4b, mp3, readaloud bool, onProgress ProgressFunc) (*PackageResult, error) {
	return &PackageResult{Artifacts: map[string]string{}}, nil
}
func (s *stubLocalWorker) PackageWithOpts(ctx context.Context, slug string, opts PackageOpts, onProgress ProgressFunc) (*PackageResult, error) {
	return s.Package(ctx, slug, opts.M4B, opts.MP3, opts.Readaloud, onProgress)
}
func (s *stubLocalWorker) Status() WorkerStatus { return WorkerStatus{Mode: "local", Running: true, PID: 42} }
func (s *stubLocalWorker) Close() error         { return nil }

func setupRemoteTestBook(t *testing.T) (booksDir, lexDir, bookDir string) {
	t.Helper()
	root := t.TempDir()
	booksDir = filepath.Join(root, "books")
	lexDir = filepath.Join(root, "lexicons")
	bookDir = filepath.Join(booksDir, "demo-book")
	for _, p := range []string{
		filepath.Join(bookDir, "script"),
		filepath.Join(bookDir, "out", "audio"),
		filepath.Join(bookDir, "out", "wav"),
		lexDir,
	} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tomlBody := `
title = "Demo Book"
author = "Test Author"
voice = "bm_lewis"
lang = "b"
speed = 1.05
lexicons = ["golf"]

[[chapters]]
title = "Chapter One"
file = "01-ch1.md"

[[chapters]]
title = "Chapter Two"
file = "02-ch2.md"
`
	if err := os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(bookDir, "script", "01-ch1.md"), []byte("# [p001-s0001] One.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bookDir, "script", "02-ch2.md"), []byte("# [p002-s0001] Two.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(lexDir, "golf.toml"), []byte("lang = \"b\"\n"), 0o644)
	return booksDir, lexDir, bookDir
}

func waitForBrokerState(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitForWaiterCount(t *testing.T, b *RemoteBroker, want int) {
	t.Helper()
	waitForBrokerState(t, fmt.Sprintf("broker waiters == %d", want), func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.waiters) == want
	})
}

func waitForPendingCount(t *testing.T, b *RemoteBroker, want int) {
	t.Helper()
	waitForBrokerState(t, fmt.Sprintf("broker pending == %d", want), func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.pending) == want
	})
}

func TestRemoteBrokerClaimLongPollAndPresence(t *testing.T) {
	booksDir, _, _ := setupRemoteTestBook(t)
	now := time.Now()
	var clockMu sync.Mutex
	broker := NewRemoteBroker(booksDir, "", 60*time.Second)
	broker.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	defer broker.Close()

	if broker.HasOnlineWorker("render") {
		t.Fatal("expected no online worker initially")
	}

	// Context-bounded idle poll cleanly removes waiter, returns DeadlineExceeded, and marks worker online.
	pollCtx, cancelPoll := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelPoll()
	lease, err := broker.Claim(pollCtx, ClaimRequest{
		WorkerID:     "mac-m4-pro",
		Name:         "Mac M4 Pro",
		Capabilities: []string{"kokoro-mps", "render"},
		WaitSec:      1,
	})
	if !errors.Is(err, context.DeadlineExceeded) || lease != nil {
		t.Fatalf("expected (nil, context.DeadlineExceeded) on cancelled idle poll, got lease=%+v err=%v", lease, err)
	}
	waitForWaiterCount(t, broker, 0)
	if !broker.HasOnlineWorker("render") || !broker.HasOnlineWorker("kokoro-mps") {
		t.Fatal("expected worker online with render and kokoro-mps capabilities")
	}
	if broker.HasOnlineWorker("qwen-mlx") {
		t.Fatal("expected qwen-mlx capability to be false")
	}
	workers := broker.OnlineWorkers()
	if len(workers) != 1 || workers[0].Name != "Mac M4 Pro" || workers[0].State != "idle" {
		t.Fatalf("unexpected online workers: %+v", workers)
	}

	// Advance clock past onlineTTL -> worker goes offline.
	clockMu.Lock()
	now = now.Add(46 * time.Second)
	clockMu.Unlock()
	if broker.HasOnlineWorker("render") {
		t.Fatal("expected worker offline after onlineTTL elapsed")
	}
	if len(broker.OnlineWorkers()) != 0 {
		t.Fatalf("expected 0 online workers after TTL, got %+v", broker.OnlineWorkers())
	}
}

func TestRemoteBrokerEndToEndHeartbeatCommitAlignmentAndStaleWAVCleanup(t *testing.T) {
	booksDir, _, bookDir := setupRemoteTestBook(t)

	// Seed existing alignment.json with chapter 1 (including extra fields) and stale WAVs for chapter 2.
	existingAlign := `{
  "version": 1,
  "sample_rate": 24000,
  "voice": "bm_lewis",
  "lang": "b",
  "speed": 1.05,
  "chapters": [
    {
      "index": 1,
      "title": "Old Title One",
      "file": "01-ch1.md",
      "stem": "01-ch1",
      "audio": "audio/01-ch1.m4a",
      "wav_duration_ms": 1000,
      "duration_ms": 1010,
      "match_pct": 99.5,
      "segments": [
        {"id": "p001-s0001", "kind": "heading", "start_ms": 0, "end_ms": 900, "extra_ids": ["p001-s0002"]}
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(bookDir, "out", "alignment.json"), []byte(existingAlign), 0o644); err != nil {
		t.Fatal(err)
	}
	staleStemWAV := filepath.Join(bookDir, "out", "wav", "02-ch2.wav")
	staleLegacyWAV := filepath.Join(bookDir, "out", "wav", "02.wav")
	keepCh1WAV := filepath.Join(bookDir, "out", "wav", "01-ch1.wav")
	_ = os.WriteFile(staleStemWAV, []byte("RIFFoldwav"), 0o644)
	_ = os.WriteFile(staleLegacyWAV, []byte("RIFFlegacy"), 0o644)
	_ = os.WriteFile(keepCh1WAV, []byte("RIFFch1"), 0o644)

	broker := NewRemoteBroker(booksDir, "", 5*time.Second)
	defer broker.Close()
	local := &stubLocalWorker{}
	hw := NewHybridWorker(local, broker)

	var notifyCount atomic.Int32
	broker.SetOnWorkersChanged(func(ws []RemoteWorkerInfo) {
		notifyCount.Add(1)
	})

	// Start agent long-poll claim in background.
	claimedCh := make(chan *LeaseAssignment, 1)
	claimErrCh := make(chan error, 1)
	go func() {
		lease, err := broker.Claim(context.Background(), ClaimRequest{
			WorkerID:     "mac-m4-pro",
			Name:         "Mac M4 Pro",
			Capabilities: []string{"kokoro-mps", "render"},
			WaitSec:      2,
		})
		if err != nil {
			claimErrCh <- err
			return
		}
		claimedCh <- lease
	}()

	// Wait until claim goroutine is parked in waiters and worker is online.
	waitForWaiterCount(t, broker, 1)
	if !broker.HasOnlineWorker("render") {
		t.Fatal("worker did not come online")
	}

	var eventsMu sync.Mutex
	var events []map[string]any
	renderDone := make(chan struct {
		res map[string]any
		err error
	}, 1)
	go func() {
		res, err := hw.Render(context.Background(), "demo-book", []int{2}, func(ev map[string]any) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		})
		renderDone <- struct {
			res map[string]any
			err error
		}{res, err}
	}()

	var lease *LeaseAssignment
	select {
	case err := <-claimErrCh:
		t.Fatalf("claim error: %v", err)
	case lease = <-claimedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for lease")
	}
	if lease == nil || lease.Slug != "demo-book" || lease.Chapter != 2 || lease.ChapterFile != "02-ch2.md" || lease.Stem != "02-ch2" || lease.Title != "Chapter Two" {
		t.Fatalf("unexpected lease assignment: %+v", lease)
	}

	// Verify HybridWorker.Status() reports busy remote worker.
	st := hw.Status()
	if st.Mode != "hybrid" || len(st.Remote) != 1 || st.Remote[0].State != "busy" || st.Remote[0].ActiveChapter != 2 {
		t.Fatalf("unexpected hybrid status: %+v", st)
	}

	// Send chapter_start and chapter_progress heartbeats.
	hb1, err := broker.Heartbeat(lease.LeaseID, "mac-m4-pro", HeartbeatRequest{Event: "chapter_start", Percent: 0, Title: "Chapter Two"})
	if err != nil || !hb1.OK || hb1.Cancelled {
		t.Fatalf("heartbeat 1 failed: %+v err=%v", hb1, err)
	}
	hb2, err := broker.Heartbeat(lease.LeaseID, "mac-m4-pro", HeartbeatRequest{Event: "chapter_progress", Percent: 62, Title: "Chapter Two"})
	if err != nil || !hb2.OK || hb2.Cancelled {
		t.Fatalf("heartbeat 2 failed: %+v err=%v", hb2, err)
	}

	// Commit M4A result with segments (including spoken-only, spine_index=0, extra_ids, and unclamped end_ms).
	tmpM4A := filepath.Join(bookDir, "out", "audio", ".upload-test.tmp.m4a")
	m4aPayload := []byte("ftypM4A-fake-aac-stream-chapter-2")
	if err := os.WriteFile(tmpM4A, m4aPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	segID := "p002-s0001"
	spine0 := 0
	meta := ChapterUploadMeta{
		File:          "02-ch2.md",
		Index:         2,
		Title:         "Chapter Two",
		Stem:          "02-ch2",
		WavDurationMS: 4100,
		DurationMS:    4120,
		WallS:         0.25,
		ChunksNew:     3,
		ChunksCached:  1,
		Segments: []library.AlignmentSegment{
			{ID: nil, Kind: "heading", StartMS: 0, EndMS: 500, SpokenOnly: true},
			{ID: &segID, Kind: "para", StartMS: 500, EndMS: 9999, SpineIndex: &spine0, SpineHref: "ch02.xhtml", ExtraIDs: []string{"p002-s0002"}},
		},
	}
	if err := broker.CommitResult(lease.LeaseID, "mac-m4-pro", tmpM4A, meta); err != nil {
		t.Fatalf("CommitResult failed: %v", err)
	}

	out := <-renderDone
	if out.err != nil {
		t.Fatalf("HybridWorker.Render failed: %v", out.err)
	}
	if local.renderCalls != 0 {
		t.Fatalf("expected 0 local render calls, got %d", local.renderCalls)
	}

	// Verify M4A written to server-derived path.
	gotM4A, err := os.ReadFile(filepath.Join(bookDir, "out", "audio", "02-ch2.m4a"))
	if err != nil || string(gotM4A) != string(m4aPayload) {
		t.Fatalf("unexpected committed M4A: err=%v data=%q", err, string(gotM4A))
	}

	// Verify both stale WAVs for chapter 2 were removed while chapter 1 WAV remains untouched.
	if _, err := os.Stat(staleStemWAV); !os.IsNotExist(err) {
		t.Fatalf("expected stale stem WAV %s to be deleted, stat err=%v", staleStemWAV, err)
	}
	if _, err := os.Stat(staleLegacyWAV); !os.IsNotExist(err) {
		t.Fatalf("expected stale legacy WAV %s to be deleted, stat err=%v", staleLegacyWAV, err)
	}
	if _, err := os.Stat(keepCh1WAV); err != nil {
		t.Fatalf("chapter 1 WAV should not have been removed: %v", err)
	}

	// Verify alignment.json schema parity & ordering.
	rawAlign, err := os.ReadFile(filepath.Join(bookDir, "out", "alignment.json"))
	if err != nil {
		t.Fatal(err)
	}
	var al library.AlignmentFile
	if err := json.Unmarshal(rawAlign, &al); err != nil {
		t.Fatalf("decode alignment.json: %v", err)
	}
	if al.Version != 1 || al.SampleRate != 24000 || al.Voice != "bm_lewis" || al.Lang != "b" || al.Speed != 1.05 {
		t.Fatalf("unexpected alignment header: %+v", al)
	}
	if len(al.Chapters) != 2 {
		t.Fatalf("expected 2 merged chapters, got %d", len(al.Chapters))
	}
	// Chapter 1 preserved with refreshed title from book.toml + preserved match_pct & extra_ids.
	if al.Chapters[0].Index != 1 || al.Chapters[0].Title != "Chapter One" || al.Chapters[0].MatchPct != 99.5 {
		t.Fatalf("unexpected chapter 1 after merge: %+v", al.Chapters[0])
	}
	if len(al.Chapters[0].Segments) != 1 || len(al.Chapters[0].Segments[0].ExtraIDs) != 1 || al.Chapters[0].Segments[0].ExtraIDs[0] != "p001-s0002" {
		t.Fatalf("expected chapter 1 extra_ids preserved, got %+v", al.Chapters[0].Segments)
	}
	// Chapter 2 committed with server-derived audio path, clamped end_ms, spine_index=0, spoken_only, and extra_ids.
	ch2 := al.Chapters[1]
	if ch2.Index != 2 || ch2.Title != "Chapter Two" || ch2.File != "02-ch2.md" || ch2.Stem != "02-ch2" || ch2.Audio != "audio/02-ch2.m4a" || ch2.DurationMS != 4120 {
		t.Fatalf("unexpected chapter 2 after merge: %+v", ch2)
	}
	if len(ch2.Segments) != 2 || ch2.Segments[0].ID != nil || !ch2.Segments[0].SpokenOnly {
		t.Fatalf("expected spoken-only segment 0, got %+v", ch2.Segments)
	}
	if ch2.Segments[1].EndMS != 4120 || ch2.Segments[1].SpineIndex == nil || *ch2.Segments[1].SpineIndex != 0 || len(ch2.Segments[1].ExtraIDs) != 1 {
		t.Fatalf("unexpected segment 1 after clamping/merge: %+v", ch2.Segments[1])
	}

	// Verify progress events had float64 numeric fields matching jobs.go expectations.
	eventsMu.Lock()
	defer eventsMu.Unlock()
	if len(events) != 3 {
		t.Fatalf("expected 3 progress events (start, progress, done), got %d: %+v", len(events), events)
	}
	if events[0]["event"] != "chapter_start" || events[0]["chapter"].(float64) != 2 {
		t.Fatalf("unexpected event 0: %+v", events[0])
	}
	if events[1]["event"] != "chapter_progress" || events[1]["percent"].(float64) != 62 {
		t.Fatalf("unexpected event 1: %+v", events[1])
	}
	if events[2]["event"] != "chapter_done" || events[2]["chapter"].(float64) != 2 || events[2]["audio"] != "audio/02-ch2.m4a" {
		t.Fatalf("unexpected event 2: %+v", events[2])
	}
	if notifyCount.Load() < 2 {
		t.Fatalf("expected OnWorkersChanged notifications on state transitions, got %d", notifyCount.Load())
	}
}

func TestHybridWorkerFallbackOfflineExpiryAndFail(t *testing.T) {
	booksDir, _, bookDir := setupRemoteTestBook(t)

	// 1. Offline remote worker -> immediate fallback to LocalWorker with zero delay.
	broker := NewRemoteBroker(booksDir, "", 80*time.Millisecond)
	defer broker.Close()
	local := &stubLocalWorker{}
	hw := NewHybridWorker(local, broker)

	if broker.ShouldTryRemote("render") {
		t.Fatal("expected ShouldTryRemote=false when no worker is online")
	}
	res, err := hw.Render(context.Background(), "demo-book", []int{1}, nil)
	if err != nil || res["local"] != true {
		t.Fatalf("expected immediate local fallback, got res=%+v err=%v", res, err)
	}

	// 2. Lease expires mid-chapter -> falls back to LocalWorker; late commit/heartbeat rejected.
	claimedCh := make(chan *LeaseAssignment, 1)
	go func() {
		lease, _ := broker.Claim(context.Background(), ClaimRequest{
			WorkerID:     "sleepy-mac",
			Name:         "Sleepy Mac",
			Capabilities: []string{"render"},
			WaitSec:      2,
		})
		claimedCh <- lease
	}()
	waitForWaiterCount(t, broker, 1)

	renderDone := make(chan error, 1)
	go func() {
		_, err := hw.Render(context.Background(), "demo-book", []int{1}, nil)
		renderDone <- err
	}()
	lease := <-claimedCh
	if lease == nil {
		t.Fatal("expected non-nil lease")
	}

	// Do NOT send heartbeats; wait for leaseTimeout (80ms) -> fallback to local succeeds.
	if err := <-renderDone; err != nil {
		t.Fatalf("expected fallback to local worker after lease expiry, got %v", err)
	}
	if local.renderCalls != 2 {
		t.Fatalf("expected 2 local render calls after expiry fallback, got %d", local.renderCalls)
	}
	// Late heartbeat sees cancelled=true; late CommitResult gets ErrLeaseConflict.
	hb, err := broker.Heartbeat(lease.LeaseID, "sleepy-mac", HeartbeatRequest{Event: "chapter_progress", Percent: 90})
	if err != nil || !hb.Cancelled {
		t.Fatalf("expected cancelled=true on expired lease heartbeat, got hb=%+v err=%v", hb, err)
	}
	tmpM4A := filepath.Join(bookDir, "out", "audio", ".late.tmp.m4a")
	_ = os.WriteFile(tmpM4A, []byte("late"), 0o644)
	if err := broker.CommitResult(lease.LeaseID, "sleepy-mac", tmpM4A, ChapterUploadMeta{DurationMS: 1000}); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict on late commit, got %v", err)
	}
	_ = os.Remove(tmpM4A)
	if _, err := os.Stat(filepath.Join(bookDir, "out", "audio", "01-ch1.m4a")); !os.IsNotExist(err) {
		t.Fatal("expired lease commit must not write final m4a")
	}

	// 3. Explicit retryable=true fail -> immediate fallback to LocalWorker.
	broker2 := NewRemoteBroker(booksDir, "", 5*time.Second)
	defer broker2.Close()
	local2 := &stubLocalWorker{}
	hw2 := NewHybridWorker(local2, broker2)

	claimedCh2 := make(chan *LeaseAssignment, 1)
	go func() {
		l, _ := broker2.Claim(context.Background(), ClaimRequest{
			WorkerID:     "mac",
			Capabilities: []string{"render"},
			WaitSec:      2,
		})
		claimedCh2 <- l
	}()
	waitForWaiterCount(t, broker2, 1)
	done2 := make(chan error, 1)
	go func() {
		_, err := hw2.Render(context.Background(), "demo-book", []int{1}, nil)
		done2 <- err
	}()
	l2 := <-claimedCh2
	if err := broker2.FailLease(l2.LeaseID, "mac", "MPS out of memory", true); err != nil {
		t.Fatalf("FailLease retryable failed: %v", err)
	}
	if err := <-done2; err != nil || local2.renderCalls != 1 {
		t.Fatalf("expected immediate fallback on retryable fail: err=%v localCalls=%d", err, local2.renderCalls)
	}

	// 4. Explicit retryable=false fail -> returns error WITHOUT local fallback.
	claimedCh3 := make(chan *LeaseAssignment, 1)
	go func() {
		l, _ := broker2.Claim(context.Background(), ClaimRequest{
			WorkerID:     "mac",
			Capabilities: []string{"render"},
			WaitSec:      2,
		})
		claimedCh3 <- l
	}()
	waitForWaiterCount(t, broker2, 1)
	done3 := make(chan error, 1)
	go func() {
		_, err := hw2.Render(context.Background(), "demo-book", []int{1}, nil)
		done3 <- err
	}()
	l3 := <-claimedCh3
	if err := broker2.FailLease(l3.LeaseID, "mac", "invalid script syntax", false); err != nil {
		t.Fatalf("FailLease non-retryable failed: %v", err)
	}
	if err := <-done3; err == nil {
		t.Fatal("expected non-retryable fail to return error")
	}
	if local2.renderCalls != 1 {
		t.Fatalf("non-retryable fail must not trigger local fallback; localCalls=%d", local2.renderCalls)
	}
}

func TestRemoteBrokerCancelPropagationAndInterChapterTurnaround(t *testing.T) {
	booksDir, _, _ := setupRemoteTestBook(t)
	broker := NewRemoteBroker(booksDir, "", 5*time.Second)
	defer broker.Close()
	local := &stubLocalWorker{}
	hw := NewHybridWorker(local, broker)

	// 1. Cancel propagation: ctx cancel aborts remote render without falling back to local,
	//    and next heartbeat sees cancelled=true.
	claimedCh := make(chan *LeaseAssignment, 1)
	go func() {
		l, _ := broker.Claim(context.Background(), ClaimRequest{
			WorkerID:     "mac",
			Capabilities: []string{"render"},
			WaitSec:      2,
		})
		claimedCh <- l
	}()
	waitForWaiterCount(t, broker, 1)

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		_, err := hw.Render(ctx, "demo-book", []int{1}, nil)
		doneCh <- err
	}()
	lease := <-claimedCh
	cancel()

	if err := <-doneCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if local.renderCalls != 0 {
		t.Fatalf("cancelled render must not fall back to local, got %d calls", local.renderCalls)
	}
	hb, err := broker.Heartbeat(lease.LeaseID, "mac", HeartbeatRequest{Event: "chapter_progress", Percent: 20})
	if err != nil || !hb.Cancelled {
		t.Fatalf("expected heartbeat cancelled=true after ctx cancel, got hb=%+v err=%v", hb, err)
	}

	// 2. Inter-chapter turnaround: worker is online (last_seen fresh) but not yet in Claim() when
	//    next chapter starts; chapter parks in pending and worker claims it on next Claim().
	turnaroundDone := make(chan error, 1)
	go func() {
		_, err := hw.Render(context.Background(), "demo-book", []int{2}, nil)
		turnaroundDone <- err
	}()
	waitForPendingCount(t, broker, 1)
	lease2, err := broker.Claim(context.Background(), ClaimRequest{
		WorkerID:     "mac",
		Capabilities: []string{"render"},
		WaitSec:      1,
	})
	if err != nil || lease2 == nil || lease2.Chapter != 2 {
		t.Fatalf("expected queued chapter 2 to be claimed during turnaround, got lease=%+v err=%v", lease2, err)
	}
	// Cleanly fail it so goroutine exits.
	_ = broker.FailLease(lease2.LeaseID, "mac", "done test", false)
	<-turnaroundDone

	// 3. Multi-chapter / empty only slice delegates to LocalWorker cleanly.
	if res, err := hw.Render(context.Background(), "demo-book", []int{1, 2}, nil); err != nil || res["local"] != true {
		t.Fatalf("expected multi-chapter Render to delegate to local, got res=%+v err=%v", res, err)
	}
}

func TestRemoteBrokerStartupGraceWindow(t *testing.T) {
	booksDir, _, bookDir := setupRemoteTestBook(t)

	// 1. Worker reconnects during the startup grace window -> claims chapter without local fallback.
	broker := NewRemoteBroker(booksDir, "", 5*time.Second)
	broker.SetStartupGrace(400 * time.Millisecond)
	defer broker.Close()
	local := &stubLocalWorker{}
	hw := NewHybridWorker(local, broker)

	if broker.HasOnlineWorker("render") {
		t.Fatal("expected no worker online initially")
	}
	if !broker.ShouldTryRemote("render") {
		t.Fatal("expected ShouldTryRemote=true during startup grace window")
	}

	renderDone := make(chan error, 1)
	go func() {
		_, err := hw.Render(context.Background(), "demo-book", []int{1}, nil)
		renderDone <- err
	}()

	waitForPendingCount(t, broker, 1)
	lease, err := broker.Claim(context.Background(), ClaimRequest{
		WorkerID:     "mac-m4-pro",
		Name:         "Mac M4 Pro",
		Capabilities: []string{"render"},
		WaitSec:      1,
	})
	if err != nil || lease == nil || lease.Chapter != 1 {
		t.Fatalf("expected reconnecting worker to claim chapter 1 during grace window, got lease=%+v err=%v", lease, err)
	}
	tmpM4A := filepath.Join(bookDir, "out", "audio", ".grace.tmp.m4a")
	_ = os.WriteFile(tmpM4A, []byte("M4A-GRACE"), 0o644)
	if err := broker.CommitResult(lease.LeaseID, "mac-m4-pro", tmpM4A, ChapterUploadMeta{DurationMS: 1000}); err != nil {
		t.Fatalf("CommitResult failed: %v", err)
	}
	if err := <-renderDone; err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if local.renderCalls != 0 {
		t.Fatalf("expected 0 local render calls when remote reconnected in grace window, got %d", local.renderCalls)
	}

	// 2. No worker reconnects before startup grace expires -> falls back to local, and subsequent
	//    calls after grace expires skip remote waiting entirely.
	broker2 := NewRemoteBroker(booksDir, "", 5*time.Second)
	broker2.SetStartupGrace(60 * time.Millisecond)
	defer broker2.Close()
	local2 := &stubLocalWorker{}
	hw2 := NewHybridWorker(local2, broker2)

	res, err := hw2.Render(context.Background(), "demo-book", []int{1}, nil)
	if err != nil || res["local"] != true || local2.renderCalls != 1 {
		t.Fatalf("expected fallback after startup grace expired, got res=%+v err=%v calls=%d", res, err, local2.renderCalls)
	}
	if broker2.ShouldTryRemote("render") {
		t.Fatal("expected ShouldTryRemote=false after startup grace window elapsed")
	}
	res2, err := hw2.Render(context.Background(), "demo-book", []int{2}, nil)
	if err != nil || res2["local"] != true || local2.renderCalls != 2 {
		t.Fatalf("expected immediate local fallback after grace window elapsed, got res=%+v err=%v calls=%d", res2, err, local2.renderCalls)
	}
}

func TestHybridWorkerStragglerGuardSkipsLocalOnShortQueue(t *testing.T) {
	booksDir, _, bookDir := setupRemoteTestBook(t)
	_ = os.MkdirAll(filepath.Join(bookDir, "out", "audio"), 0o755)
	broker := NewRemoteBroker(booksDir, "", 5*time.Second)
	defer broker.Close()

	local := &parallelStubLocalWorker{}
	hw := NewHybridWorker(local, broker)

	remoteCtx, cancelRemote := context.WithCancel(context.Background())
	remoteDone := make(chan struct{})
	go func() {
		defer close(remoteDone)
		for {
			lease, err := broker.Claim(remoteCtx, ClaimRequest{
				WorkerID:     "mac",
				Name:         "Mac M4 Pro",
				Capabilities: []string{"render"},
				WaitSec:      5,
			})
			if err != nil {
				return
			}
			if lease == nil {
				continue
			}
			tmpM4A := filepath.Join(bookDir, "out", "audio", fmt.Sprintf(".tmp-%d.m4a", lease.Chapter))
			_ = os.WriteFile(tmpM4A, []byte("M4A"), 0o644)
			_ = broker.CommitResult(lease.LeaseID, "mac", tmpM4A, ChapterUploadMeta{DurationMS: 1000})
		}
	}()
	waitForWaiterCount(t, broker, 1)

	preempted, _, err := hw.RenderChaptersParallel(context.Background(), "demo-book", []int{1, 2}, nil, nil)
	cancelRemote()
	<-remoteDone
	if err != nil || preempted {
		t.Fatalf("RenderChaptersParallel short queue failed: preempted=%v err=%v", preempted, err)
	}
	local.mu.Lock()
	localCalls := local.renderCalls
	local.mu.Unlock()
	if localCalls != 0 {
		t.Fatalf("expected straggler guard to keep slow local worker idle on 2-chapter queue, got %d local calls", localCalls)
	}
}

type parallelStubLocalWorker struct {
	stubLocalWorker
	mu            sync.Mutex
	rendered      []int
	onRenderStart func(ch int)
}

func (p *parallelStubLocalWorker) Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error) {
	if p.onRenderStart != nil && len(only) > 0 {
		p.onRenderStart(only[0])
	}
	p.mu.Lock()
	p.renderCalls++
	p.rendered = append(p.rendered, only...)
	p.mu.Unlock()
	for _, ch := range only {
		if onProgress != nil {
			onProgress(map[string]any{"event": "chapter_start", "chapter": float64(ch), "title": fmt.Sprintf("Ch %d", ch)})
			onProgress(map[string]any{"event": "chapter_done", "chapter": float64(ch), "audio": fmt.Sprintf("audio/%02d.m4a", ch)})
		}
	}
	return map[string]any{"local": true}, nil
}

func TestHybridWorkerRenderChaptersParallelAndFallback(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	bookDir := filepath.Join(booksDir, "big-book")
	_ = os.MkdirAll(filepath.Join(bookDir, "script"), 0o755)
	_ = os.MkdirAll(filepath.Join(bookDir, "out", "audio"), 0o755)

	var tomlBuf strings.Builder
	tomlBuf.WriteString("title = \"Big Book\"\nauthor = \"Author\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n\n")
	chapters := make([]int, 0, 10)
	for i := 1; i <= 10; i++ {
		fname := fmt.Sprintf("%02d-ch%d.md", i, i)
		fmt.Fprintf(&tomlBuf, "[[chapters]]\ntitle = \"Chapter %d\"\nfile = \"%s\"\n\n", i, fname)
		_ = os.WriteFile(filepath.Join(bookDir, "script", fname), make([]byte, 2000), 0o644)
		chapters = append(chapters, i)
	}
	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBuf.String()), 0o644)

	broker := NewRemoteBroker(booksDir, "", 5*time.Second)
	defer broker.Close()

	// Synchronize chapter 1 commit on local assist starting its first tail chapter so both workers
	// are deterministically verified to execute concurrently without relying on wall-clock delays.
	localStarted := make(chan struct{})
	var localStartOnce sync.Once
	local := &parallelStubLocalWorker{
		onRenderStart: func(_ int) {
			localStartOnce.Do(func() { close(localStarted) })
		},
	}
	hw := NewHybridWorker(local, broker)

	var remoteMu sync.Mutex
	remoteRendered := []int{}
	remoteCtx, cancelRemote := context.WithCancel(context.Background())
	remoteDone := make(chan struct{})
	go func() {
		defer close(remoteDone)
		for {
			lease, err := broker.Claim(remoteCtx, ClaimRequest{
				WorkerID:     "mac",
				Name:         "Mac M4 Pro",
				Capabilities: []string{"render"},
				WaitSec:      5,
			})
			if err != nil {
				return
			}
			if lease == nil {
				continue
			}
			if lease.Chapter == 1 {
				select {
				case <-localStarted:
				case <-remoteCtx.Done():
					return
				}
			}
			// Simulate remote disconnect on chapter 4 to verify seamless fallback re-queuing!
			if lease.Chapter == 4 {
				_ = broker.FailLease(lease.LeaseID, "mac", "laptop lid closed", true)
				return
			}
			tmpM4A := filepath.Join(bookDir, "out", "audio", fmt.Sprintf(".tmp-%d.m4a", lease.Chapter))
			_ = os.WriteFile(tmpM4A, []byte("M4A"), 0o644)
			if err := broker.CommitResult(lease.LeaseID, "mac", tmpM4A, ChapterUploadMeta{DurationMS: 1000}); err == nil {
				remoteMu.Lock()
				remoteRendered = append(remoteRendered, lease.Chapter)
				remoteMu.Unlock()
			}
		}
	}()
	waitForWaiterCount(t, broker, 1)

	var doneMu sync.Mutex
	doneChapters := map[int]int{}
	preempted, _, err := hw.RenderChaptersParallel(context.Background(), "big-book", chapters, nil, func(ev map[string]any) {
		if ev["event"] == "chapter_done" {
			if ch, ok := ev["chapter"].(float64); ok {
				doneMu.Lock()
				doneChapters[int(ch)]++
				doneMu.Unlock()
			}
		}
	})
	cancelRemote()
	<-remoteDone

	if err != nil {
		t.Fatalf("RenderChaptersParallel failed: %v", err)
	}
	if preempted {
		t.Fatal("expected preempted=false")
	}
	for i := 1; i <= 10; i++ {
		if doneChapters[i] != 1 {
			t.Fatalf("chapter %d completed %d times (want 1); done=%+v remote=%v local=%v", i, doneChapters[i], doneChapters, remoteRendered, local.rendered)
		}
	}
	remoteMu.Lock()
	nRemote := len(remoteRendered)
	remoteMu.Unlock()
	local.mu.Lock()
	nLocal := len(local.rendered)
	localChapters := append([]int(nil), local.rendered...)
	local.mu.Unlock()
	if nRemote == 0 || nLocal == 0 {
		t.Fatalf("expected both remote and local workers to participate; remote=%d local=%d", nRemote, nLocal)
	}
	for _, ch := range localChapters {
		if ch == 1 {
			t.Fatalf("expected local assist to pick from tail rather than stealing chapter 1; local=%v", localChapters)
		}
	}
}

type unavailableLocalWorker struct {
	stubLocalWorker
}

func (u *unavailableLocalWorker) LocalAvailable() bool { return false }

func TestHybridWorkerSkipsLocalAssistWhenLocalPythonUnavailable(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	lexDir := filepath.Join(tmp, "lexicons")
	_ = os.MkdirAll(lexDir, 0o755)
	bookDir := filepath.Join(booksDir, "lean-book")
	_ = os.MkdirAll(filepath.Join(bookDir, "script"), 0o755)
	_ = os.MkdirAll(filepath.Join(bookDir, "out", "audio"), 0o755)

	var tomlBuf strings.Builder
	tomlBuf.WriteString("title = \"Lean Book\"\nauthor = \"A\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n")
	chapters := make([]int, 0, 5)
	for i := 1; i <= 5; i++ {
		fname := fmt.Sprintf("%02d-ch.md", i)
		fmt.Fprintf(&tomlBuf, "[[chapters]]\ntitle = \"Chapter %d\"\nfile = %q\n", i, fname)
		_ = os.WriteFile(filepath.Join(bookDir, "script", fname), []byte(strings.Repeat("[p001-s0001] Hello world.\n", 20)), 0o644)
		chapters = append(chapters, i)
	}
	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBuf.String()), 0o644)

	broker := NewRemoteBroker(booksDir, lexDir, 2*time.Second)
	defer broker.Close()
	local := &unavailableLocalWorker{
		stubLocalWorker: stubLocalWorker{renderErr: errors.New("python3: executable file not found in $PATH")},
	}
	hw := NewHybridWorker(local, broker)
	if hw.LocalAvailable() {
		t.Fatal("expected HybridWorker.LocalAvailable() == false when wrapped local worker is unavailable")
	}

	remoteCtx, cancelRemote := context.WithCancel(context.Background())
	remoteDone := make(chan struct{})
	go func() {
		defer close(remoteDone)
		for {
			lease, err := broker.Claim(remoteCtx, ClaimRequest{
				WorkerID:     "remote-only",
				Name:         "Remote GPU",
				Capabilities: []string{"render"},
				WaitSec:      5,
			})
			if err != nil {
				return
			}
			if lease == nil {
				continue
			}
			tmpM4A := filepath.Join(bookDir, "out", "audio", fmt.Sprintf(".tmp-%d.m4a", lease.Chapter))
			_ = os.WriteFile(tmpM4A, []byte("M4A"), 0o644)
			_ = broker.CommitResult(lease.LeaseID, "remote-only", tmpM4A, ChapterUploadMeta{DurationMS: 1000})
		}
	}()
	waitForWaiterCount(t, broker, 1)

	preempted, _, err := hw.RenderChaptersParallel(context.Background(), "lean-book", chapters, nil, nil)
	cancelRemote()
	<-remoteDone

	if err != nil {
		t.Fatalf("expected all chapters to render via remote worker without local assist error, got: %v", err)
	}
	if preempted {
		t.Fatal("expected preempted=false")
	}
	local.mu.Lock()
	calls := local.renderCalls
	local.mu.Unlock()
	if calls != 0 {
		t.Fatalf("expected 0 local render calls when LocalAvailable()==false, got %d", calls)
	}
}

type failingAssistLocalWorker struct {
	stubLocalWorker
	failErr     error
	failStarted chan int
	releaseFail chan struct{}
}

func (f *failingAssistLocalWorker) Render(ctx context.Context, slug string, only []int, onProgress ProgressFunc) (map[string]any, error) {
	f.mu.Lock()
	f.renderCalls++
	f.mu.Unlock()
	if f.failStarted != nil && len(only) > 0 {
		select {
		case f.failStarted <- only[0]:
		default:
		}
	}
	if f.releaseFail != nil {
		select {
		case <-f.releaseFail:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, f.failErr
}

func TestHybridWorkerDegradesToRemoteWhenLocalAssistFails(t *testing.T) {
	tmp := t.TempDir()
	booksDir := filepath.Join(tmp, "books")
	bookDir := filepath.Join(booksDir, "rescue-book")
	_ = os.MkdirAll(filepath.Join(bookDir, "script"), 0o755)
	_ = os.MkdirAll(filepath.Join(bookDir, "out", "audio"), 0o755)

	var tomlBuf strings.Builder
	tomlBuf.WriteString("title = \"Rescue Book\"\nauthor = \"Author\"\nvoice = \"bm_lewis\"\nlang = \"b\"\nspeed = 1.0\n\n")
	chapters := make([]int, 0, 8)
	for i := 1; i <= 8; i++ {
		fname := fmt.Sprintf("%02d-ch%d.md", i, i)
		fmt.Fprintf(&tomlBuf, "[[chapters]]\ntitle = \"Chapter %d\"\nfile = \"%s\"\n\n", i, fname)
		_ = os.WriteFile(filepath.Join(bookDir, "script", fname), make([]byte, 2000), 0o644)
		chapters = append(chapters, i)
	}
	_ = os.WriteFile(filepath.Join(bookDir, "book.toml"), []byte(tomlBuf.String()), 0o644)

	broker := NewRemoteBroker(booksDir, "", 5*time.Second)
	defer broker.Close()

	// Hold local assist failure until remote has drained every other chapter from the queue
	// to verify both mid-queue and tail-chapter rescue without aborting the job.
	failStarted := make(chan int, 1)
	releaseFail := make(chan struct{})
	var releaseOnce sync.Once
	local := &failingAssistLocalWorker{
		failErr:     errors.New("RuntimeError: level_zero backend failed with error: 38 (UR_RESULT_ERROR_OUT_OF_HOST_MEMORY)"),
		failStarted: failStarted,
		releaseFail: releaseFail,
	}
	hw := NewHybridWorker(local, broker)

	var remoteMu sync.Mutex
	remoteRendered := []int{}
	remoteCtx, cancelRemote := context.WithCancel(context.Background())
	remoteDone := make(chan struct{})
	go func() {
		defer close(remoteDone)
		for {
			lease, err := broker.Claim(remoteCtx, ClaimRequest{
				WorkerID:     "mac",
				Name:         "Mac M4 Pro",
				Capabilities: []string{"render"},
				WaitSec:      5,
			})
			if err != nil {
				return
			}
			if lease == nil {
				continue
			}
			if lease.Chapter == 1 {
				// Ensure local assist has picked up its tail chapter before remote drains the rest.
				select {
				case <-failStarted:
				case <-remoteCtx.Done():
					return
				}
			}
			tmpM4A := filepath.Join(bookDir, "out", "audio", fmt.Sprintf(".tmp-%d.m4a", lease.Chapter))
			_ = os.WriteFile(tmpM4A, []byte("M4A"), 0o644)
			if err := broker.CommitResult(lease.LeaseID, "mac", tmpM4A, ChapterUploadMeta{DurationMS: 1000}); err == nil {
				remoteMu.Lock()
				remoteRendered = append(remoteRendered, lease.Chapter)
				nDone := len(remoteRendered)
				remoteMu.Unlock()
				if nDone == 7 {
					// All other 7 chapters are done; now let local assist fail on the 8th!
					releaseOnce.Do(func() { close(releaseFail) })
				}
			}
		}
	}()
	waitForWaiterCount(t, broker, 1)

	var doneMu sync.Mutex
	doneChapters := map[int]int{}
	preempted, _, err := hw.RenderChaptersParallel(context.Background(), "rescue-book", chapters, nil, func(ev map[string]any) {
		if ev["event"] == "chapter_done" {
			if ch, ok := ev["chapter"].(float64); ok {
				doneMu.Lock()
				doneChapters[int(ch)]++
				doneMu.Unlock()
			}
		}
	})
	releaseOnce.Do(func() { close(releaseFail) })
	cancelRemote()
	<-remoteDone

	if err != nil {
		t.Fatalf("expected remote worker to rescue failed local assist chapter, got err=%v", err)
	}
	if preempted {
		t.Fatal("expected preempted=false")
	}
	for i := 1; i <= 8; i++ {
		if doneChapters[i] != 1 {
			t.Fatalf("chapter %d completed %d times (want 1); done=%+v remote=%v", i, doneChapters[i], doneChapters, remoteRendered)
		}
	}
	local.mu.Lock()
	localCalls := local.renderCalls
	local.mu.Unlock()
	if localCalls != 1 {
		t.Fatalf("expected local assist to be disabled after its failure (1 call), got %d", localCalls)
	}
}


