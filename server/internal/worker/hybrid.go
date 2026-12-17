package worker

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/varrovox/varrovox/server/internal/library"
)

// ParallelChapterRenderer dispatches multiple chapters concurrently across online remote
// worker(s) and, when beneficial without introducing a slow straggler, the local fallback worker.
type ParallelChapterRenderer interface {
	RenderChaptersParallel(
		ctx context.Context,
		slug string,
		chapters []int,
		shouldPreempt func() bool,
		onProgress ProgressFunc,
	) (preempted bool, lastResult map[string]any, err error)
}

// HybridWorker embeds a local ConversionWorker and delegates Render calls to an online
// RemoteBroker worker when available, automatically falling back locally on disconnect,
// timeout, or retryable failure.
type HybridWorker struct {
	ConversionWorker
	Broker              *RemoteBroker
	ParallelLocalAssist bool
}

func NewHybridWorker(local ConversionWorker, broker *RemoteBroker) *HybridWorker {
	return &HybridWorker{
		ConversionWorker:    local,
		Broker:              broker,
		ParallelLocalAssist: true,
	}
}

func (h *HybridWorker) SetParallelLocalAssist(enabled bool) {
	h.ParallelLocalAssist = enabled
}

// LocalAvailable reports whether the wrapped local worker can execute on this host.
func (h *HybridWorker) LocalAvailable() bool {
	if h == nil || h.ConversionWorker == nil {
		return false
	}
	if chk, ok := h.ConversionWorker.(interface{ LocalAvailable() bool }); ok {
		return chk.LocalAvailable()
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

// pickLocalAssistIndex chooses a chapter from the tail of queue that the slower local GPU
// can complete before fast remote worker(s) finish the remaining chapters (straggler guard).
func pickLocalAssistIndex(queue []int, sizes map[int]int64, remoteSlots int) int {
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
	// Remote worker (e.g. Apple M4 Pro ~65x RT) is typically much faster than local fallback (~5-6x RT).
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

func insertChapterInOrder(queue []int, chIdx int, orderPos map[int]int) []int {
	targetPos, hasTarget := orderPos[chIdx]
	if !hasTarget {
		return append(queue, chIdx)
	}
	idx := len(queue)
	for i, existing := range queue {
		if p, ok := orderPos[existing]; ok && p > targetPos {
			idx = i
			break
		}
	}
	queue = append(queue, 0)
	copy(queue[idx+1:], queue[idx:])
	queue[idx] = chIdx
	return queue
}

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
	orderPos := make(map[int]int, len(chapters))
	for i, chIdx := range chapters {
		orderPos[chIdx] = i
	}
	localAvail := h.LocalAvailable()
	localAssist := localAvail && h.ParallelLocalAssist

	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()

	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	queue := append([]int(nil), chapters...)
	remoteActive := remoteSlots
	remoteClaimedAny := onlineRemote > 0
	localInFlight := false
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
				for len(queue) == 0 && localInFlight && jobCtx.Err() == nil && firstErr == nil && !preempted {
					cond.Wait()
				}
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
				if IsRetryableRemoteError(err) && localAvail {
					log.Printf("[remote-worker] falling back to local worker for %s chapter %d: %v", slug, chIdx, err)
					queue = insertChapterInOrder(queue, chIdx, orderPos)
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

	if localAvail {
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
				assisted := remoteOnline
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
					chIdx = queue[0]
					queue = queue[1:]
				}
				localInFlight = true
				mu.Unlock()

				res, err := h.ConversionWorker.Render(jobCtx, slug, []int{chIdx}, onProgress)

				mu.Lock()
				localInFlight = false
				if err == nil {
					completedAny = true
					lastRes = res
					cond.Broadcast()
				} else if jobCtx.Err() == nil {
					if preempted {
						queue = insertChapterInOrder(queue, chIdx, orderPos)
						cond.Broadcast()
					} else if assisted && remoteActive > 0 && h.Broker.HasOnlineWorker("render") {
						log.Printf("[hybrid-worker] local assist failed on %s chapter %d (%v); re-queuing for remote worker(s) and disabling local assist for this job", slug, chIdx, err)
						queue = insertChapterInOrder(queue, chIdx, orderPos)
						localAssist = false
						cond.Broadcast()
					} else {
						if firstErr == nil {
							firstErr = err
						}
						cancelJob()
						cond.Broadcast()
					}
				} else {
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
		if !IsRetryableRemoteError(err) || !h.LocalAvailable() {
			return nil, err
		}
		log.Printf("[remote-worker] falling back to local worker for %s chapter %d: %v", slug, only[0], err)
	}
	return h.ConversionWorker.Render(ctx, slug, only, onProgress)
}

func (h *HybridWorker) Status() WorkerStatus {
	st := h.ConversionWorker.Status()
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
	if h.ConversionWorker != nil {
		if err := h.ConversionWorker.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
