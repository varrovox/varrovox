package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
	"github.com/varrovox/varrovox/server/internal/worker"
)

func (m *Manager) runOne(id string, ctx context.Context, cancel context.CancelFunc) {
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		delete(m.userCancelled, id)
		m.mu.Unlock()
	}()

	j, err := m.DB.GetJob(id)
	if err != nil || j == nil || j.Status != model.JobStatusQueued {
		return
	}
	if ctx.Err() != nil || m.wasUserCancelled(id) {
		j.Status = model.JobStatusCancelled
		j.ProgressMsg = "Cancelled"
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		m.finishJobTerminal(j)
		return
	}

	j.Status = model.JobStatusRunning
	j.Attempts++
	j.StartedAt = time.Now().UTC().Format(time.RFC3339)
	j.ProgressMsg = "Starting " + j.Kind
	if err := m.DB.UpdateJob(*j); err != nil {
		log.Printf("[jobs] failed to persist running state for job %s: %v", shortID(j.ID), err)
	}
	m.Hub.Publish("job_updated", *j)

	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[jobs] panic in job %s (%s): %v\n%s", shortID(j.ID), j.Kind, rec, debug.Stack())
			j.Status = model.JobStatusFailed
			j.Error = fmt.Sprintf("internal error: %v", rec)
			j.ProgressMsg = "Failed"
			j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			m.finishJobTerminal(j)
		}
	}()

	params := map[string]any{}
	_ = json.Unmarshal([]byte(j.ParamsJSON), &params)

	updateProgress := func(pct int, msg string) {
		j.ProgressPct = pct
		j.ProgressMsg = msg
		if err := m.DB.UpdateJob(*j); err != nil {
			log.Printf("[jobs] failed to persist progress for job %s: %v", shortID(j.ID), err)
		}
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
		if err := m.DB.UpdateJob(*j); err != nil {
			log.Printf("[jobs] failed to persist source title for job %s: %v", shortID(j.ID), err)
		}
		m.Hub.Publish("job_updated", *j)
	}

	var res any
	var runErr error
	var preempted bool

	switch j.Kind {
	case model.JobKindExtract:
		res, runErr = m.runExtract(ctx, j, params, updateProgress)
	case model.JobKindScan:
		res, runErr = m.runScan(ctx, j, updateProgress)
	case model.JobKindPrepAI:
		res, runErr = m.runPrepAI(ctx, j, updateProgress)
	case model.JobKindRender:
		res, preempted, runErr = m.runRender(ctx, j, params, updateProgress)
		if preempted {
			return
		}
	case model.JobKindImportAudio:
		res, runErr = m.runImportAudio(ctx, j, params, updateProgress, setSourceTitle)
	case model.JobKindAlign:
		res, runErr = m.runAlign(ctx, j, params, updateProgress, setSourceTitle)
	case model.JobKindPackage:
		res, runErr = m.runPackage(ctx, j, params, updateProgress)
	case model.JobKindEnrichMetadata:
		if m.MetadataEnricher == nil {
			runErr = fmt.Errorf("metadata enrichment is not enabled on this server")
		} else {
			res, runErr = m.MetadataEnricher(ctx, params, updateProgress)
		}
	default:
		runErr = fmt.Errorf("unknown job kind %q", j.Kind)
	}

	if runErr != nil {
		if m.shuttingDown.Load() && !m.wasUserCancelled(id) {
			// Graceful server shutdown: re-queue cleanly without counting against crash attempts.
			j.Status = model.JobStatusQueued
			if j.Attempts > 0 {
				j.Attempts--
			}
			j.StartedAt = ""
			j.FinishedAt = ""
			j.ProgressMsg = "Paused for restart — will resume"
			if err := m.DB.UpdateJob(*j); err != nil {
				log.Printf("[jobs] failed to persist restart pause for job %s: %v", shortID(j.ID), err)
			}
			log.Printf("[jobs] paused job %s (%s %s) for clean restart", shortID(j.ID), j.Kind, j.BookSlug)
			return
		}
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		if ctx.Err() == context.Canceled || m.wasUserCancelled(id) {
			j.Status = model.JobStatusCancelled
			j.ProgressMsg = "Cancelled"
		} else {
			j.Status = model.JobStatusFailed
			errMsg := strings.TrimSpace(runErr.Error())
			if errMsg == "" {
				errMsg = "job failed without an error message"
			}
			j.Error = errMsg
			j.ProgressMsg = "Failed"
		}
	} else {
		j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		j.Status = model.JobStatusDone
		j.ProgressPct = 100
		j.ProgressMsg = "Complete"
		if rb, err := json.Marshal(res); err == nil {
			j.ResultJSON = string(rb)
		}
	}
	m.finishJobTerminal(j)
	if j.BookSlug != "" {
		m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
		if j.Kind == model.JobKindRender || j.Kind == model.JobKindPackage {
			m.flushPendingRepublish(j.BookSlug)
		}
	}
}

func (m *Manager) finishImportedBook(slug string, params map[string]any, watchDefaultName, cleanupUploadPath, cleanupDir string) {
	if sha, _ := params["watch_sha"].(string); sha != "" && slug != "" {
		wname, _ := params["watch_name"].(string)
		if wname == "" {
			wname = watchDefaultName
		}
		_ = m.DB.MarkWatchSeen(sha, wname, slug)
	}
	if cleanupUploadPath != "" {
		_ = os.Remove(cleanupUploadPath)
	}
	if cleanupDir != "" {
		_ = os.RemoveAll(cleanupDir)
	}
	if slug == "" {
		return
	}

	syncedBook, _ := m.Lib.SyncBook(slug)
	reqID, _ := params["request_id"].(string)
	gtID := 0
	if f, ok := params["gutenberg_id"].(float64); ok && f > 0 {
		gtID = int(f)
	}
	srcDesc, _ := params["source_description"].(string)
	srcAuthor, _ := params["source_author"].(string)
	if strings.TrimSpace(srcDesc) != "" || (gtID > 0 && strings.TrimSpace(srcAuthor) != "") {
		if bd, err := m.Lib.GetBookDetail(slug); err == nil && bd != nil {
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
				if updated, err := m.Lib.UpdateBookConfig(slug, patch); err == nil && updated != nil {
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
		if users, _ := m.DB.FulfillMatchingBookRequests(slug, syncedBook.Title, syncedBook.Author, syncedBook.ISBN, bookTags, gtID, reqID); len(users) > 0 {
			addUsers(users)
		}
	} else if reqID != "" || gtID > 0 {
		if users, _ := m.DB.FulfillMatchingBookRequests(slug, "", "", "", nil, gtID, reqID); len(users) > 0 {
			addUsers(users)
		}
	}
	if srcTitle, _ := params["source_title"].(string); srcTitle != "" {
		if users, _ := m.DB.FulfillMatchingBookRequests(slug, srcTitle, srcAuthor, "", bookTags, gtID, ""); len(users) > 0 {
			addUsers(users)
		}
	}
	for uid := range affectedUsers {
		m.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": slug})
	}
}

func (m *Manager) runExtract(ctx context.Context, j *db.JobRow, params map[string]any, updateProgress func(int, string)) (any, error) {
	epubPath, _ := params["epub"].(string)
	slug, _ := params["slug"].(string)
	force, _ := params["force"].(bool)
	copyEPUB := boolParam(params, "copy_epub", true)
	skipScan := boolParam(params, "skip_scan", false)
	cleanupUpload, _ := params["cleanup_upload"].(bool)
	cleanupDir, _ := params["cleanup_dir"].(string)
	if epubPath == "" {
		return nil, fmt.Errorf("missing source ebook path")
	}
	if _, err := os.Stat(epubPath); err != nil {
		return nil, fmt.Errorf("source ebook no longer exists on disk (%s)", filepath.Base(epubPath))
	}
	switch {
	case fsutil.IsPDFExt(epubPath):
		updateProgress(10, "Converting PDF to reflowable EPUB & segmenting sentences")
	case fsutil.IsConvertibleEbookExt(epubPath):
		extLabel := strings.ToUpper(strings.TrimPrefix(filepath.Ext(epubPath), "."))
		updateProgress(10, fmt.Sprintf("Converting %s to EPUB & segmenting sentences", extLabel))
	default:
		updateProgress(10, "Extracting EPUB & segmenting sentences")
	}

	var extRes *worker.ExtractResult
	var err error
	if !copyEPUB {
		extRes, err = m.Worker.ExtractWithOpts(ctx, worker.ExtractOpts{
			EPUB:     epubPath,
			Slug:     slug,
			Force:    force,
			CopyEPUB: false,
		})
	} else {
		extRes, err = m.Worker.Extract(ctx, epubPath, slug, force)
	}
	if err != nil {
		// Keep temp upload files on disk so failed/cancelled jobs can be retried;
		// they are cleaned up on success, Remove/Clear, or stale-upload pruning.
		return nil, err
	}
	j.BookSlug = extRes.Slug
	var scanRes map[string]any
	if !skipScan {
		updateProgress(60, "Scanning pronunciation risks")
		var scanErr error
		scanRes, scanErr = m.Worker.Scan(ctx, extRes.Slug)
		if scanErr != nil {
			log.Printf("[jobs] post-extract scan warning for %s: %v", extRes.Slug, scanErr)
		}
	}
	uploadToClean := ""
	if cleanupUpload {
		uploadToClean = epubPath
	}
	if copyEPUB && extRes.Slug != "" && m.DB != nil {
		_ = m.DB.ClearBookEPUBHashes(extRes.Slug)
	}
	m.finishImportedBook(extRes.Slug, params, filepath.Base(epubPath), uploadToClean, cleanupDir)
	return map[string]any{"extract": extRes, "scan": scanRes}, nil
}

func (m *Manager) runScan(ctx context.Context, j *db.JobRow, updateProgress func(int, string)) (any, error) {
	if err := m.ensureBookExtracted(ctx, j.BookSlug, updateProgress); err != nil {
		return nil, err
	}
	updateProgress(20, "Scanning script & lexicons")
	res, err := m.Worker.Scan(ctx, j.BookSlug)
	if err == nil {
		_, _ = m.Lib.SyncBook(j.BookSlug)
		m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
	}
	return res, err
}

func (m *Manager) runPrepAI(ctx context.Context, j *db.JobRow, updateProgress func(int, string)) (any, error) {
	if err := m.ensureBookExtracted(ctx, j.BookSlug, updateProgress); err != nil {
		return nil, err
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
		return nil, err
	}
	_, _ = m.Lib.SyncBook(j.BookSlug)
	m.Hub.Publish("library_updated", map[string]string{"slug": j.BookSlug})
	return map[string]any{"proposals": len(props), "provider": provider}, nil
}

func (m *Manager) yieldJobToPriority(j *db.JobRow, completedCount, totalCh int) {
	j.Status = model.JobStatusQueued
	if j.Attempts > 0 {
		j.Attempts--
	}
	j.StartedAt = ""
	j.FinishedAt = ""
	j.ProgressMsg = fmt.Sprintf("Yielded to priority job (%d/%d chapters done)", completedCount, max(totalCh, 1))
	m.queueOpMu.Lock()
	if err := m.DB.UpdateJob(*j); err != nil {
		log.Printf("[jobs] failed to persist priority yield for job %s: %v", shortID(j.ID), err)
	}
	m.mu.Lock()
	delete(m.cancels, j.ID)
	delete(m.userCancelled, j.ID)
	m.queued[j.ID] = true
	m.lowQ = append(m.lowQ, j.ID)
	m.mu.Unlock()
	m.queueOpMu.Unlock()
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
	m.Hub.Publish("job_updated", *j)
}

func (m *Manager) runRender(ctx context.Context, j *db.JobRow, params map[string]any, updateProgress func(int, string)) (any, bool, error) {
	if err := m.ensureBookExtracted(ctx, j.BookSlug, updateProgress); err != nil {
		return nil, false, err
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
				return nil, false, fmt.Errorf("auto-prep failed: %w", prepErr)
			}
			applied, failed, applyErr := m.Prep.ApplyAllPendingProposals(j.BookSlug, "accept")
			if applyErr != nil {
				return nil, false, fmt.Errorf("applying auto-prep proposals failed: %w", applyErr)
			}
			if failed > 0 {
				log.Printf("[jobs] auto-prep for %s: applied %d proposal(s), %d failed", j.BookSlug, applied, failed)
			}
			params["auto_prep_done"] = true
			params["auto_prep_applied"] = applied
			if failed > 0 {
				params["auto_prep_failed"] = failed
			}
			if pb, err := json.Marshal(params); err == nil {
				j.ParamsJSON = string(pb)
			}
			if applied > 0 && failed > 0 {
				updateProgress(16, fmt.Sprintf("Applied %d pronunciation fix(es) (%d skipped); starting audio…", applied, failed))
			} else if applied > 0 {
				updateProgress(16, fmt.Sprintf("Applied %d pronunciation fix(es); starting audio…", applied))
			} else if failed > 0 {
				updateProgress(16, fmt.Sprintf("Pronunciation check complete (%d proposal(s) could not be applied); starting audio…", failed))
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
		return map[string]any{"chapters": totalCh, "resumed_complete": true}, false, nil
	}

	renderOnly := remaining
	if len(targetList) == 0 {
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

	var res any
	var runErr error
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
			m.yieldJobToPriority(j, len(completed), totalCh)
			return nil, true, nil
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
				m.yieldJobToPriority(j, len(completed), totalCh)
				return nil, true, nil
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

	if runErr == nil {
		row, _ := m.Lib.SyncBook(j.BookSlug)
		if row != nil && row.AudioSource != "imported" && row.ChapterCount > 0 && row.RenderedChapters >= row.ChapterCount {
			pub, _ := m.DB.GetPublishedExport(j.BookSlug, "m4b")
			hasLivePub := pub != nil && m.Lib.IsPathInsidePublishDir(pub.DestPath)
			if pub != nil && !hasLivePub {
				_ = m.DB.DeletePublishedExport(j.BookSlug, "m4b")
			}
			if hasLivePub {
				m.BumpPublishGen(j.BookSlug)
				_ = m.DB.MarkPublishedExportStale(j.BookSlug, "m4b", true)
				m.ScheduleRepublishM4B(j.BookSlug)
			} else if m.IsAutoPublishM4B() && m.Lib.HasActiveM4BPublishDir() && !boolParam(params, "hotfix", false) {
				if active, _ := m.DB.HasActiveJobKindForSlug(j.BookSlug, model.JobKindPackage); !active {
					if _, eErr := m.Enqueue(j.BookSlug, model.JobKindPackage, map[string]any{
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
	return res, false, runErr
}

func (m *Manager) runImportAudio(ctx context.Context, j *db.JobRow, params map[string]any, updateProgress func(int, string), setSourceTitle func(string)) (any, error) {
	audioPaths := extractStringSlice(params["audio"])
	slug, _ := params["slug"].(string)
	title, _ := params["title"].(string)
	author, _ := params["author"].(string)
	narrator, _ := params["narrator"].(string)
	force := boolParam(params, "force", false)
	cleanupDir, _ := params["cleanup_dir"].(string)
	if len(audioPaths) == 0 {
		return nil, fmt.Errorf("missing audio input paths")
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
		// Keep claimed upload dir intact so failed/cancelled jobs can be retried;
		// cleaned up on success, Remove/Clear, or stale-upload pruning.
		return nil, err
	}
	j.BookSlug = impRes.Slug
	defaultName := ""
	if len(audioPaths) > 0 {
		defaultName = filepath.Base(audioPaths[0])
	}
	m.finishImportedBook(impRes.Slug, params, defaultName, "", cleanupDir)
	return impRes, nil
}

func (m *Manager) runAlign(ctx context.Context, j *db.JobRow, params map[string]any, updateProgress func(int, string), setSourceTitle func(string)) (any, error) {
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
		// Keep claimed upload dir intact so failed/cancelled jobs can be retried;
		// cleaned up on success, Remove/Clear, or stale-upload pruning.
		return nil, err
	}
	if s, ok := alignRes["slug"].(string); ok && s != "" {
		j.BookSlug = s
	}
	defaultName := ""
	if epubPath != "" {
		defaultName = filepath.Base(epubPath)
	}
	m.finishImportedBook(j.BookSlug, params, defaultName, "", cleanupDir)
	return alignRes, nil
}

func (m *Manager) runPackage(ctx context.Context, j *db.JobRow, params map[string]any, updateProgress func(int, string)) (any, error) {
	m4bFlag := boolParam(params, "m4b", true)
	mp3Flag := boolParam(params, "mp3", false)
	raFlag := boolParam(params, "readaloud", true)
	autoExport := boolParam(params, "auto_export", false)
	publishFlag := boolParam(params, "publish", true)
	if err := m.refreshExternalTracksSidecar(j.BookSlug); err != nil {
		return nil, err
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
				return nil, pErr
			}
			m4bOutPath = dest
		}
	}
	updateProgress(20, "Packaging audiobook artifacts")
	progressCb := func(ev map[string]any) {
		if f, ok := ev["format"].(string); ok {
			updateProgress(85, "Packaged "+f)
		}
	}
	var pkgRes *worker.PackageResult
	var err error
	if m4bOutPath != "" {
		pkgRes, err = m.Worker.PackageWithOpts(ctx, j.BookSlug, worker.PackageOpts{
			M4B:        m4bFlag,
			MP3:        mp3Flag,
			Readaloud:  raFlag,
			M4BOutPath: m4bOutPath,
		}, progressCb)
	} else {
		pkgRes, err = m.Worker.Package(ctx, j.BookSlug, m4bFlag, mp3Flag, raFlag, progressCb)
	}
	if err != nil {
		return nil, err
	}
	publishedDirect := false
	if m4bOutPath != "" && pkgRes != nil {
		outM4B := pkgRes.Artifacts["m4b"]
		if outM4B != "" && fsutil.SameFileOrPath(outM4B, m4bOutPath) {
			fp, _ := fsutil.FastFingerprintFile(outM4B)
			stillStale := m.PublishGen(j.BookSlug) != startGen
			if uErr := m.DB.UpsertPublishedExport(db.PublishedExportRow{
				BookSlug:        j.BookSlug,
				Format:          "m4b",
				DestPath:        outM4B,
				FastFingerprint: fp,
				Stale:           stillStale,
			}); uErr != nil {
				log.Printf("[jobs] failed to record published M4B export for %s: %v", j.BookSlug, uErr)
			}
			publishedDirect = true
			if prevPub != nil && prevPub.DestPath != "" && !fsutil.SameFileOrPath(prevPub.DestPath, outM4B) {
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
				continue // already written atomically straight to the publish target
			}
			exportArts[k] = v
		}
		if len(exportArts) > 0 {
			m.OnExport(j.BookSlug, exportArts)
		}
	}
	_, _ = m.Lib.SyncBook(j.BookSlug)
	return pkgRes, nil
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
	return fsutil.AtomicWriteFile(sidecarPath, append(payload, '\n'))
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
	_, extErr := m.Worker.ExtractWithOpts(ctx, worker.ExtractOpts{
		EPUB:     epubPath,
		Slug:     slug,
		Force:    false,
		CopyEPUB: false,
	})
	if extErr != nil {
		return fmt.Errorf("prepare chapters failed: %w", extErr)
	}
	_, _ = m.Lib.SyncBook(slug)
	if m.Hub != nil {
		m.Hub.Publish("library_updated", map[string]string{"slug": slug})
	}
	return nil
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

// sameAuthorIdentity reports whether two author strings share a normalized surname
// (e.g. "graf Leo Tolstoy" vs "Leo Tolstoy"), so Gutenberg import cleanup never overwrites
// an unrelated or manually customized author.
func sameAuthorIdentity(a, b string) bool {
	sa := textnorm.NormalizeAuthorSurname(a)
	return sa != "" && sa == textnorm.NormalizeAuthorSurname(b)
}
