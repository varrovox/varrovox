package scanner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type Service struct {
	DB           *db.DB
	Lib          *library.Service
	BooksDir     string
	CacheDir     string
	Hub          *events.Hub
	ScanInterval time.Duration

	// Overridable hooks for fast, deterministic unit tests and active-job guards.
	ProbeTrack func(ctx context.Context, path string) (*ProbedTrack, error)
	IsSlugBusy func(slug string) bool

	mu       sync.Mutex
	matchMu  sync.Mutex
	scanning map[string]bool
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func NewService(database *db.DB, booksDir, cacheDir string, hub *events.Hub, interval time.Duration) *Service {
	return &Service{
		DB:           database,
		Lib:          &library.Service{BooksDir: booksDir, CacheDir: cacheDir, DB: database},
		BooksDir:     booksDir,
		CacheDir:     cacheDir,
		Hub:          hub,
		ScanInterval: interval,
		ProbeTrack:   ProbeAudioFile,
		scanning:     map[string]bool{},
		stopCh:       make(chan struct{}),
	}
}

func (s *Service) libService() *library.Service {
	if s.Lib != nil {
		return s.Lib
	}
	return &library.Service{BooksDir: s.BooksDir, CacheDir: s.CacheDir, DB: s.DB}
}

// SeedEnvRoots reconciles declarative environment-variable roots into SQLite on startup.
func (s *Service) SeedEnvRoots(ebookDirs, audiobookDirs, mixedDirs []string, autoPublishM4B, hasSeparateExportDir bool) error {
	type seedSpec struct {
		path string
		kind string
	}
	var specs []seedSpec
	seenPath := map[string]bool{}
	add := func(dirs []string, kind string) {
		for _, raw := range dirs {
			p := filepath.Clean(strings.TrimSpace(raw))
			if p == "" || !filepath.IsAbs(p) {
				continue
			}
			if res, err := filepath.EvalSymlinks(p); err == nil {
				p = res
			}
			if seenPath[p] {
				continue
			}
			overlaps := false
			for _, prev := range specs {
				if fsutil.PathsOverlap(prev.path, p) {
					log.Printf("[scanner] skipping overlapping env library root %s (overlaps %s)", p, prev.path)
					overlaps = true
					break
				}
			}
			if overlaps {
				continue
			}
			seenPath[p] = true
			specs = append(specs, seedSpec{path: p, kind: kind})
		}
	}
	add(ebookDirs, "ebooks")
	add(audiobookDirs, "audiobooks")
	add(mixedDirs, "mixed")

	existing, err := s.DB.ListLibraryRoots()
	if err != nil {
		return err
	}

	// Clear from_env on roots that were removed from environment variables so admins can edit/delete them.
	for i := range existing {
		if existing[i].FromEnv && !seenPath[existing[i].Path] {
			existing[i].FromEnv = false
			if err := s.DB.UpsertLibraryRoot(existing[i]); err != nil {
				return err
			}
		}
	}

	// Pass 1: reconcile env roots that already exist in DB (updating writability / publish target first).
	var newSpecs []seedSpec
	for _, sp := range specs {
		writable := fsutil.ProbeDirWritable(sp.path)
		cur, _ := s.DB.GetLibraryRootByPath(sp.path)
		if cur != nil {
			cur.Kind = sp.kind
			cur.FromEnv = true
			cur.Writable = writable
			if !writable && cur.PublishTarget {
				cur.PublishTarget = false
			}
			if err := s.DB.UpsertLibraryRoot(*cur); err != nil {
				return err
			}
			for i := range existing {
				if existing[i].ID == cur.ID {
					existing[i] = *cur
					break
				}
			}
			continue
		}
		newSpecs = append(newSpecs, sp)
	}

	hasPublishTarget := false
	for _, r := range existing {
		if r.PublishTarget {
			hasPublishTarget = true
			break
		}
	}

	// Pass 2: insert newly added env roots.
	for _, sp := range newSpecs {
		writable := fsutil.ProbeDirWritable(sp.path)
		overlapsExisting := false
		for _, ex := range existing {
			if fsutil.PathsOverlap(ex.Path, sp.path) {
				log.Printf("[scanner] skipping overlapping env library root %s (overlaps %s)", sp.path, ex.Path)
				overlapsExisting = true
				break
			}
		}
		if overlapsExisting {
			continue
		}
		name := filepath.Base(sp.path)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = sp.kind
		}
		pub := false
		if autoPublishM4B && !hasSeparateExportDir && !hasPublishTarget && writable && (sp.kind == "audiobooks" || sp.kind == "mixed") {
			pub = true
			hasPublishTarget = true
		}
		row := db.LibraryRootRow{
			ID:            "root-" + uuid.NewString()[:8],
			Name:          name,
			Path:          sp.path,
			Kind:          sp.kind,
			FromEnv:       true,
			Enabled:       true,
			Writable:      writable,
			PublishTarget: pub,
			Status:        "idle",
		}
		if err := s.DB.UpsertLibraryRoot(row); err != nil {
			return err
		}
		existing = append(existing, row)
	}
	return nil
}

// Start kicks off an asynchronous initial scan of all enabled roots and optional periodic rescans.
func (s *Service) Start() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-s.stopCh
			cancel()
		}()
		if roots, err := s.DB.ListLibraryRoots(); err == nil && len(roots) > 0 {
			s.ScanAll(ctx)
		}
		if s.ScanInterval <= 0 {
			<-s.stopCh
			return
		}
		t := time.NewTicker(s.ScanInterval)
		defer t.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-t.C:
				s.ScanAll(ctx)
			}
		}
	}()
}

func (s *Service) Close() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	s.wg.Wait()
}

func (s *Service) ScanAll(ctx context.Context) map[string]db.ScanSummary {
	roots, err := s.DB.ListLibraryRoots()
	if err != nil {
		log.Printf("[scanner] list roots failed: %v", err)
		return nil
	}
	results := map[string]db.ScanSummary{}
	for _, r := range roots {
		if !r.Enabled {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		sum, err := s.scanRootInternal(ctx, r.ID)
		if err != nil {
			log.Printf("[scanner] scan root %s (%s) warning: %v", r.Name, r.Path, err)
			continue
		}
		results[r.ID] = sum
	}
	if ctx.Err() == nil {
		if rsum, rErr := s.ReorganizeLibraryMetadata(); rErr == nil && rsum != nil && (rsum.BooksUpdated > 0 || rsum.CollectionsCreated > 0) {
			log.Printf("[reorganize] updated %d book(s), assigned %d series, created %d catalog collection(s)", rsum.BooksUpdated, rsum.SeriesAssigned, rsum.CollectionsCreated)
		}
		s.DedupeExternalAgainstManaged()
		if msum, err := s.MatchCrossLibrary(); err == nil && msum != nil && (msum.AutoMerged > 0 || msum.SuggestionsCreated > 0) {
			log.Printf("[matcher] auto-merged %d book(s), created %d match suggestion(s)", msum.AutoMerged, msum.SuggestionsCreated)
		}
		s.fulfillPendingBookRequests()
	}
	return results
}

func (s *Service) fulfillPendingBookRequests() {
	pending, err := s.DB.CountPendingBookRequests()
	if err != nil || pending == 0 {
		return
	}
	books, err := s.DB.ListBooks()
	if err != nil {
		return
	}
	// Prefer synced/paired books over EPUB-only over audio-only when multiple entries share a title/author.
	rankBook := func(b db.BookRow) int {
		if b.HasEPUB && (b.HasAlignment || b.HasExternalAudio) {
			return 0
		}
		if b.HasEPUB {
			return 1
		}
		return 2
	}
	sort.SliceStable(books, func(i, j int) bool {
		return rankBook(books[i]) < rankBook(books[j])
	})
	notified := map[string]bool{}
	fulfilledBooks := 0
	for _, b := range books {
		if b.Hidden || b.Missing {
			continue
		}
		users, fErr := s.DB.FulfillMatchingBookRequests(b.Slug, b.Title, b.Author, b.ISBN, b.Tags, 0, "")
		if fErr != nil || len(users) == 0 {
			continue
		}
		fulfilledBooks++
		for _, uid := range users {
			if !notified[uid] {
				notified[uid] = true
				s.publishEvent("requests_updated", map[string]any{"user_id": uid, "slug": b.Slug})
			}
		}
		if rem, rErr := s.DB.CountPendingBookRequests(); rErr == nil && rem == 0 {
			break
		}
	}
	if fulfilledBooks > 0 {
		log.Printf("[scanner] auto-fulfilled pending book request(s) across %d book(s) for %d user(s)", fulfilledBooks, len(notified))
	}
}

func (s *Service) publishEvent(evType string, data any) {
	if s.Hub != nil {
		s.Hub.Publish(evType, data)
	}
}

func (s *Service) tryBeginScan(rootID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanning[rootID] {
		return false
	}
	s.scanning[rootID] = true
	return true
}

func (s *Service) endScan(rootID string) {
	s.mu.Lock()
	delete(s.scanning, rootID)
	s.mu.Unlock()
}

func (s *Service) IsScanning(rootID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanning[rootID]
}

// ScanRoot performs an incremental scan of a single configured external library root,
// followed by a cross-library matching pass.
func (s *Service) ScanRoot(ctx context.Context, rootID string) (db.ScanSummary, error) {
	sum, err := s.scanRootInternal(ctx, rootID)
	if err != nil {
		return sum, err
	}
	if ctx.Err() == nil {
		if _, rErr := s.ReorganizeLibraryMetadata(); rErr != nil {
			log.Printf("[scanner] reorganize after scan root %s: %v", rootID, rErr)
		}
		s.DedupeExternalAgainstManaged()
		if msum, mErr := s.MatchCrossLibrary(); mErr == nil && msum != nil {
			sum.AutoMerged = msum.AutoMerged
			sum.SuggestionsCreated = msum.SuggestionsCreated
		}
		s.fulfillPendingBookRequests()
	}
	return sum, nil
}

func (s *Service) scanRootInternal(ctx context.Context, rootID string) (db.ScanSummary, error) {
	var summary db.ScanSummary
	summary.SkippedByExt = map[string]int{}

	root, err := s.DB.GetLibraryRoot(rootID)
	if err != nil || root == nil {
		return summary, fmt.Errorf("library root %q not found", rootID)
	}
	if !s.tryBeginScan(root.ID) {
		return root.LastScanSummary, nil
	}
	defer s.endScan(root.ID)

	start := time.Now()
	existingSources, err := s.DB.ListBookSourcesForRoot(root.ID)
	if err != nil {
		return summary, err
	}

	// Mount-health / NAS-offline guard: never prune books if the root disappears or mounts empty.
	st, statErr := os.Stat(root.Path)
	if statErr != nil || !st.IsDir() {
		w := false
		msg := "directory unavailable (volume may be unmounted)"
		if statErr != nil {
			msg = statErr.Error()
		}
		_ = s.DB.SetLibraryRootStatus(root.ID, "offline", msg, &w, nil)
		s.publishEvent("library_scan_progress", model.LibraryScanProgressEvent{
			RootID: root.ID, Name: root.Name, Status: "offline", Error: msg,
		})
		return summary, fmt.Errorf("root %s offline: %s", root.Path, msg)
	}
	topEntries, readErr := os.ReadDir(root.Path)
	if readErr != nil {
		w := false
		_ = s.DB.SetLibraryRootStatus(root.ID, "offline", readErr.Error(), &w, nil)
		return summary, readErr
	}
	if len(topEntries) == 0 && countPresentSources(existingSources) > 0 {
		w := fsutil.ProbeDirWritable(root.Path)
		msg := "directory is empty (possible unmounted volume); keeping existing library intact"
		_ = s.DB.SetLibraryRootStatus(root.ID, "offline", msg, &w, nil)
		s.publishEvent("library_scan_progress", model.LibraryScanProgressEvent{
			RootID: root.ID, Name: root.Name, Status: "offline", Error: msg,
		})
		return summary, fmt.Errorf("%s", msg)
	}

	writable := fsutil.ProbeDirWritable(root.Path)
	_ = s.DB.SetLibraryRootStatus(root.ID, "scanning", "", &writable, nil)
	s.publishEvent("library_scan_progress", model.LibraryScanProgressEvent{
		RootID: root.ID, Name: root.Name, Status: "scanning",
	})

	byPath := make(map[string]db.BookSourceRow, len(existingSources))
	for _, src := range existingSources {
		byPath[src.SourcePath] = src
	}

	discovered, walkErr := discoverRootUnits(root.Path, root.Kind, root.ExcludeGlobs, summary.SkippedByExt)
	if walkErr != nil {
		_ = s.DB.SetLibraryRootStatus(root.ID, "error", walkErr.Error(), &writable, nil)
		s.publishEvent("library_scan_progress", model.LibraryScanProgressEvent{
			RootID: root.ID, Name: root.Name, Status: "error", Error: walkErr.Error(),
		})
		return summary, walkErr
	}

	publishedM4BByPath := map[string]bool{}
	if pubs, pErr := s.DB.ListPublishedExports("m4b"); pErr == nil {
		for _, pe := range pubs {
			if pe.DestPath != "" {
				publishedM4BByPath[filepath.Clean(pe.DestPath)] = true
			}
		}
	}
	isKnownPublishedPath := func(p string) bool {
		if len(publishedM4BByPath) == 0 || !strings.EqualFold(filepath.Ext(p), ".m4b") {
			return false
		}
		if publishedM4BByPath[filepath.Clean(p)] {
			return true
		}
		if exp, _ := s.DB.GetPublishedExportByPath(p); exp != nil {
			return true
		}
		return false
	}

	seenSourceIDs := map[string]bool{}
	var newEPUBUnits []epubUnit
	var newAudioUnits []audioUnit
	var newPairedUnits []pairedUnit

	// Re-probe unchanged audiobooks whose previously-indexed row still carries unlocked junk
	// metadata (e.g. Audible Reels URLs in `album`, Mp3Wrap placeholders, or website domains)
	// so improved tag heuristics self-heal existing entries on the next scan.
	junkMetaSlugs := map[string]bool{}
	if allBooks, bErr := s.DB.ListBooks(); bErr == nil {
		for _, b := range allBooks {
			if (!db.HasLockedField(b.LockedFields, "title") && IsJunkAudioTitle(b.Title)) ||
				(!db.HasLockedField(b.LockedFields, "author") && strings.TrimSpace(b.Author) != "" && textnorm.IsGenericAuthor(b.Author)) {
				junkMetaSlugs[b.Slug] = true
			}
		}
	}

	// Pass 1: Fast-path unchanged sources by (source_path, size_bytes, mtime_ns)
	for _, u := range discovered.epubs {
		if prev, ok := byPath[u.path]; ok && prev.MediaKind == "epub" && !prev.Missing && prev.SizeBytes == u.size && prev.MtimeNS == u.mtimeNS {
			seenSourceIDs[prev.ID] = true
			summary.UnchangedSkipped++
			continue
		}
		newEPUBUnits = append(newEPUBUnits, u)
	}
	for _, u := range discovered.audioFolders {
		// Fast-skip known Varrovox-published .m4b files without spawning ffprobe every scan!
		if len(u.files) == 1 && isKnownPublishedPath(u.files[0]) {
			summary.PublishedSkipped++
			continue
		}
		// Folders with multiple standalone .m4b files expand to individual sources on probe;
		// check single-file fast path or directory fast path cleanly.
		if len(u.files) == 1 {
			p := u.files[0]
			if prev, ok := byPath[p]; ok && prev.MediaKind == "audiobook" && !prev.Missing && !junkMetaSlugs[prev.BookSlug] && prev.SizeBytes == u.totalSize && prev.MtimeNS == u.maxMtime {
				seenSourceIDs[prev.ID] = true
				summary.UnchangedSkipped++
				continue
			}
		} else {
			if prev, ok := byPath[u.unitPath]; ok && prev.MediaKind == "audiobook" && !prev.Missing && !junkMetaSlugs[prev.BookSlug] && prev.SizeBytes == u.totalSize && prev.MtimeNS == u.maxMtime {
				seenSourceIDs[prev.ID] = true
				summary.UnchangedSkipped++
				continue
			}
			// Check if this flat folder previously expanded into individual .m4b sources that are all unchanged.
			if allUnchangedM4Bs(u.files, byPath, seenSourceIDs, junkMetaSlugs, &summary) {
				continue
			}
		}
		newAudioUnits = append(newAudioUnits, u)
	}
	for _, u := range discovered.paired {
		epubPrev, epOK := byPath[u.epub.path]
		audPath := u.audio.unitPath
		if len(u.audio.files) == 1 {
			audPath = u.audio.files[0]
		}
		audPrev, audOK := byPath[audPath]
		// If the user explicitly unlinked a mixed-root folder into two separate books, keep them independent.
		if epOK && audOK && epubPrev.BookSlug != audPrev.BookSlug {
			if !epubPrev.Missing && epubPrev.SizeBytes == u.epub.size && epubPrev.MtimeNS == u.epub.mtimeNS {
				seenSourceIDs[epubPrev.ID] = true
				summary.UnchangedSkipped++
			} else {
				newEPUBUnits = append(newEPUBUnits, u.epub)
			}
			if !audPrev.Missing && !junkMetaSlugs[audPrev.BookSlug] && audPrev.SizeBytes == u.audio.totalSize && audPrev.MtimeNS == u.audio.maxMtime {
				seenSourceIDs[audPrev.ID] = true
				summary.UnchangedSkipped++
			} else {
				newAudioUnits = append(newAudioUnits, u.audio)
			}
			continue
		}
		if epOK && audOK && !epubPrev.Missing && !audPrev.Missing &&
			epubPrev.SizeBytes == u.epub.size && epubPrev.MtimeNS == u.epub.mtimeNS &&
			audPrev.SizeBytes == u.audio.totalSize && audPrev.MtimeNS == u.audio.maxMtime {
			seenSourceIDs[epubPrev.ID] = true
			seenSourceIDs[audPrev.ID] = true
			summary.UnchangedSkipped += 2
			continue
		}
		newPairedUnits = append(newPairedUnits, u)
	}

	// Build fingerprint and same-directory maps of currently unseen existing sources so moved/renamed
	// files relocate in place and format upgrades (e.g. .mp3 -> .m4b) update existing books cleanly!
	discoveredFilePaths := map[string]bool{}
	for _, u := range discovered.epubs {
		discoveredFilePaths[filepath.Clean(u.path)] = true
	}
	for _, u := range discovered.audioFolders {
		for _, f := range u.files {
			discoveredFilePaths[filepath.Clean(f)] = true
		}
	}
	for _, u := range discovered.paired {
		discoveredFilePaths[filepath.Clean(u.epub.path)] = true
		for _, f := range u.audio.files {
			discoveredFilePaths[filepath.Clean(f)] = true
		}
	}

	missingByFP := map[string][]db.BookSourceRow{}
	unseenByDir := map[string][]db.BookSourceRow{}
	for _, src := range existingSources {
		if seenSourceIDs[src.ID] {
			continue
		}
		if src.FastFingerprint != "" {
			k := src.MediaKind + ":" + src.FastFingerprint
			missingByFP[k] = append(missingByFP[k], src)
		}
		if dir := sourceBookDir(src); dir != "" {
			dk := src.MediaKind + ":" + dir
			unseenByDir[dk] = append(unseenByDir[dk], src)
		}
	}
	popRelocate := func(mediaKind, fp string) (db.BookSourceRow, bool) {
		k := mediaKind + ":" + fp
		list := missingByFP[k]
		for len(list) > 0 {
			item := list[0]
			list = list[1:]
			if seenSourceIDs[item.ID] {
				continue
			}
			missingByFP[k] = list
			return item, true
		}
		missingByFP[k] = nil
		return db.BookSourceRow{}, false
	}
	popReplaceInDir := func(mediaKind, dir, newSrcPath string, singleBookFolder bool) (db.BookSourceRow, bool) {
		cleanDir := filepath.Clean(dir)
		cleanNew := filepath.Clean(newSrcPath)
		dk := mediaKind + ":" + cleanDir
		list := unseenByDir[dk]
		if len(list) == 0 {
			return db.BookSourceRow{}, false
		}
		eligible := make([]db.BookSourceRow, 0, len(list))
		for _, cand := range list {
			if seenSourceIDs[cand.ID] || cand.BookSlug == "" {
				continue
			}
			candClean := filepath.Clean(cand.SourcePath)
			if !singleBookFolder && candClean != cleanDir && candClean != cleanNew && discoveredFilePaths[candClean] {
				continue
			}
			eligible = append(eligible, cand)
		}
		if len(eligible) == 0 {
			return db.BookSourceRow{}, false
		}
		pickUnique := func(cands []db.BookSourceRow) (db.BookSourceRow, bool) {
			if len(cands) == 1 {
				return cands[0], true
			}
			var live []db.BookSourceRow
			for _, c := range cands {
				if !c.Missing {
					live = append(live, c)
				}
			}
			if len(live) == 1 {
				return live[0], true
			}
			return db.BookSourceRow{}, false
		}
		// Priority 1: matching filename stem (e.g. Book.mp3 -> Book.m4b, safe even in flat/loose folders).
		if newStem := sourceFileStem(mediaKind, cleanNew); newStem != "" {
			var stemMatches []db.BookSourceRow
			for _, cand := range eligible {
				if sourceFileStem(mediaKind, cand.SourcePath) == newStem {
					stemMatches = append(stemMatches, cand)
				}
			}
			if picked, ok := pickUnique(stemMatches); ok {
				return picked, true
			}
		}
		// Priority 2: dedicated single-book folder (e.g. Author/Book/Old.mp3 or multi-file dir -> Author/Book/New.m4b).
		if singleBookFolder {
			if picked, ok := pickUnique(eligible); ok {
				return picked, true
			}
		}
		return db.BookSourceRow{}, false
	}

	for _, u := range newEPUBUnits {
		if ctx.Err() != nil {
			break
		}
		if err := s.indexEPUBUnit(root, u, byPath, seenSourceIDs, popRelocate, popReplaceInDir, &summary); err != nil {
			log.Printf("[scanner] epub %s skipped: %v", u.path, err)
			summary.Errors++
		}
	}

	for _, u := range newAudioUnits {
		if ctx.Err() != nil {
			break
		}
		if err := s.indexAudioUnit(ctx, root, u, byPath, seenSourceIDs, popRelocate, popReplaceInDir, &summary); err != nil {
			log.Printf("[scanner] audiobook %s skipped: %v", u.unitPath, err)
			summary.Errors++
		}
	}

	for _, u := range newPairedUnits {
		if ctx.Err() != nil {
			break
		}
		if err := s.indexPairedUnit(ctx, root, u, byPath, seenSourceIDs, popRelocate, popReplaceInDir, &summary); err != nil {
			log.Printf("[scanner] paired folder %s skipped: %v", u.dir, err)
			summary.Errors++
		}
	}

	// Pass 5: Mark remaining unseen sources as missing (never hard-deleting user progress/annotations)
	newlyMissing := false
	for _, src := range existingSources {
		if seenSourceIDs[src.ID] {
			continue
		}
		if !src.Missing {
			_ = s.DB.SetBookSourceMissing(src.ID, true)
			summary.MissingMarked++
		}
		// Mark parent book missing only if it is external AND ALL of its sources are missing
		if bookRow, bErr := s.DB.GetBook(src.BookSlug); bErr == nil && bookRow != nil && bookRow.Origin == "external" {
			if allSrcs, err := s.DB.ListBookSourcesForBook(src.BookSlug); err == nil && len(allSrcs) > 0 {
				anyPresent := false
				for _, bs := range allSrcs {
					if !bs.Missing {
						anyPresent = true
						break
					}
				}
				wantMissing := !anyPresent
				if bookRow.Missing != wantMissing {
					_ = s.DB.SetBookMissing(src.BookSlug, wantMissing)
					if wantMissing {
						newlyMissing = true
					}
				}
			}
		}
	}
	if newlyMissing {
		_ = s.DB.PruneStalePendingMatchSuggestions()
	}

	summary.DurationMS = time.Since(start).Milliseconds()
	_ = s.DB.SetLibraryRootStatus(root.ID, "ok", "", &writable, &summary)
	summaryCopy := summary
	s.publishEvent("library_scan_progress", model.LibraryScanProgressEvent{
		RootID: root.ID, Name: root.Name, Status: "ok", Summary: &summaryCopy,
	})
	s.publishEvent("library_updated", map[string]string{"slug": "*"})
	return summary, nil
}

func countPresentSources(srcs []db.BookSourceRow) int {
	n := 0
	for _, s := range srcs {
		if !s.Missing {
			n++
		}
	}
	return n
}

func allUnchangedM4Bs(files []string, byPath map[string]db.BookSourceRow, seen map[string]bool, junkMetaSlugs map[string]bool, summary *db.ScanSummary) bool {
	if len(files) < 2 {
		return false
	}
	for _, f := range files {
		if strings.ToLower(filepath.Ext(f)) != ".m4b" {
			return false
		}
		st, err := os.Stat(f)
		if err != nil {
			return false
		}
		prev, ok := byPath[f]
		if !ok || prev.MediaKind != "audiobook" || prev.Missing || junkMetaSlugs[prev.BookSlug] || prev.SizeBytes != st.Size() || prev.MtimeNS != st.ModTime().UnixNano() {
			return false
		}
	}
	for _, f := range files {
		prev := byPath[f]
		seen[prev.ID] = true
		summary.UnchangedSkipped++
	}
	return true
}

func sourceBookDir(src db.BookSourceRow) string {
	clean := filepath.Clean(src.SourcePath)
	if clean == "" || clean == "." {
		return ""
	}
	if src.MediaKind == "audiobook" && !fsutil.IsAudioExt(clean) {
		return clean
	}
	return filepath.Clean(filepath.Dir(clean))
}

func sourceFileStem(mediaKind, p string) string {
	clean := filepath.Clean(p)
	if mediaKind == "audiobook" && !fsutil.IsAudioExt(clean) {
		return ""
	}
	if mediaKind == "epub" && !fsutil.IsExternalEbookExt(clean) {
		return ""
	}
	base := filepath.Base(clean)
	ext := filepath.Ext(base)
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(base, ext)))
}

type replaceInDirFunc func(mediaKind, dir, newSrcPath string, singleBookFolder bool) (db.BookSourceRow, bool)

func (s *Service) resolveExistingSource(
	mediaKind, srcPath, fp, dir string,
	singleBookFolder bool,
	byPath map[string]db.BookSourceRow,
	popRelocate func(mediaKind, fp string) (db.BookSourceRow, bool),
	popReplaceInDir replaceInDirFunc,
) (row db.BookSourceRow, movedOrReplaced bool, found bool) {
	if prev, ok := byPath[srcPath]; ok {
		return prev, false, true
	}
	if globalPrev, _ := s.DB.GetBookSourceByPath(srcPath); globalPrev != nil {
		return *globalPrev, false, true
	}
	if popRelocate != nil && fp != "" {
		if moved, ok := popRelocate(mediaKind, fp); ok {
			return moved, true, true
		}
	}
	if popReplaceInDir != nil {
		if replaced, ok := popReplaceInDir(mediaKind, dir, srcPath, singleBookFolder); ok {
			return replaced, true, true
		}
	}
	return db.BookSourceRow{}, false, false
}

func (s *Service) indexEPUBUnit(
	root *db.LibraryRootRow,
	u epubUnit,
	byPath map[string]db.BookSourceRow,
	seen map[string]bool,
	popRelocate func(mediaKind, fp string) (db.BookSourceRow, bool),
	popReplaceInDir replaceInDirFunc,
	summary *db.ScanSummary,
) error {
	fp, sz, mt, err := fsutil.FastFingerprintFileStat(u.path)
	if err != nil {
		return err
	}

	if _, existedAtPath := byPath[u.path]; !existedAtPath {
		if moved, ok := popRelocate("epub", fp); ok {
			if err := s.DB.RelocateBookSource(moved.ID, root.ID, u.path, sz, mt); err == nil {
				if fsutil.IsEPUBExt(u.path) {
					_ = library.UpdateBookSourceEPUBPath(s.BooksDir, moved.BookSlug, u.path)
				}
				_ = s.DB.SetBookMissing(moved.BookSlug, false)
				seen[moved.ID] = true
				summary.MovedRelocated++
				return nil
			}
		}
	}

	meta, err := ParseEbookMetadata(u.path)
	if err != nil {
		if errors.Is(err, ErrDRMProtected) {
			summary.SkippedByExt[strings.ToLower(filepath.Ext(u.path))+":drm"]++
			return nil
		}
		return err
	}
	sidecarDir := ""
	if u.singleInDir {
		sidecarDir = filepath.Dir(u.path)
		EnrichFromCalibreOPF(root.Path, sidecarDir, meta)
	}
	coverPath := CacheEbookCover(s.CacheDir, root.Path, fp, u.path, meta.CoverHref, meta.CoverBytes, sidecarDir)

	slug := ""
	srcID := "src-" + uuid.NewString()[:12]
	epubDir := filepath.Clean(filepath.Dir(u.path))
	singleBookFolder := u.singleInDir && epubDir != filepath.Clean(root.Path)
	if prev, replaced, ok := s.resolveExistingSource("epub", u.path, "", epubDir, singleBookFolder, byPath, nil, popReplaceInDir); ok {
		slug = prev.BookSlug
		srcID = prev.ID
		if replaced && fsutil.IsEPUBExt(u.path) {
			_ = library.UpdateBookSourceEPUBPath(s.BooksDir, slug, u.path)
		}
	} else {
		slug = s.allocateSlug(meta.Title, meta.Author)
	}

	existingBook, _ := s.DB.GetBook(slug)
	epubSHA, epubMD5, partialMD5 := s.resolveScanEPUBHashes(slug, u.path, sz, existingBook)
	extracted := false
	hasBookToml := false
	if s.BooksDir != "" {
		if _, err := os.Stat(filepath.Join(s.BooksDir, slug, "segments.json")); err == nil {
			extracted = true
		}
		if _, err := os.Stat(filepath.Join(s.BooksDir, slug, "book.toml")); err == nil {
			hasBookToml = true
		}
	}

	row := db.BookRow{
		Slug:           slug,
		Title:          meta.Title,
		Author:         meta.Author,
		Series:         meta.Series,
		SeriesIndex:    meta.SeriesIndex,
		AudioSource:    "tts",
		Origin:         "external",
		Year:           meta.Year,
		Genre:          meta.Genre,
		ISBN:           meta.ISBN,
		Description:    meta.Description,
		Voice:          model.DefaultVoice,
		Lang:           model.DefaultLang,
		Speed:          model.DefaultSpeed,
		CoverPath:      coverPath,
		EpubSHA256:     epubSHA,
		EpubMD5:        epubMD5,
		EpubPartialMD5: partialMD5,
		HasEPUB:        true,
		EpubExtracted:  extracted,
		Missing:        false,
	}
	if existingBook != nil {
		preserveExistingBookFields(&row, existingBook, hasBookToml)
	}

	if err := s.DB.UpsertBook(row); err != nil {
		return err
	}
	src := db.BookSourceRow{
		ID:              srcID,
		BookSlug:        slug,
		RootID:          root.ID,
		MediaKind:       "epub",
		SourcePath:      u.path,
		FastFingerprint: fp,
		SizeBytes:       sz,
		MtimeNS:         mt,
		Missing:         false,
	}
	if err := s.DB.UpsertBookSource(src); err != nil {
		return err
	}
	seen[srcID] = true
	summary.EPUBsIndexed++
	return nil
}

func (s *Service) probeTracksParallel(ctx context.Context, files []string) ([]*ProbedTrack, error) {
	probeFn := s.ProbeTrack
	if probeFn == nil {
		probeFn = ProbeAudioFile
	}
	if len(files) == 1 {
		tr, err := probeFn(ctx, files[0])
		if err != nil {
			return nil, err
		}
		fp, sz, mt, err := fsutil.FastFingerprintFileStat(files[0])
		if err == nil {
			tr.FastFingerprint = fp
			tr.SizeBytes = sz
			tr.MtimeNS = mt
		}
		return []*ProbedTrack{tr}, nil
	}

	workers := runtime.NumCPU()
	if workers > 6 {
		workers = 6
	}
	if workers < 2 {
		workers = 2
	}
	if workers > len(files) {
		workers = len(files)
	}

	type resItem struct {
		tr  *ProbedTrack
		err error
	}
	results := make([]resItem, len(files))
	jobsCh := make(chan int, len(files))
	for i := range files {
		jobsCh <- i
	}
	close(jobsCh)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobsCh {
				if ctx.Err() != nil {
					results[idx] = resItem{err: ctx.Err()}
					continue
				}
				tr, err := probeFn(ctx, files[idx])
				if err == nil && tr != nil {
					if fp, sz, mt, fErr := fsutil.FastFingerprintFileStat(files[idx]); fErr == nil {
						tr.FastFingerprint = fp
						tr.SizeBytes = sz
						tr.MtimeNS = mt
					}
				}
				results[idx] = resItem{tr: tr, err: err}
			}
		}()
	}
	wg.Wait()

	var tracks []*ProbedTrack
	var firstErr error
	for _, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		if r.tr != nil {
			tracks = append(tracks, r.tr)
		}
	}
	if len(tracks) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("no probeable audio tracks")
	}
	return tracks, nil
}

// ExtractVarrovoxSlugTag returns the varrovox_slug provenance tag from probed metadata tags,
// accepting both bare `varrovox_slug` and iTunes-prefixed `com.apple.itunes:varrovox_slug`.
func ExtractVarrovoxSlugTag(tags map[string]string) string {
	if len(tags) == 0 {
		return ""
	}
	if v := strings.TrimSpace(tags["varrovox_slug"]); v != "" {
		return v
	}
	return strings.TrimSpace(tags["com.apple.itunes:varrovox_slug"])
}

func extractVarrovoxSourceTag(tags map[string]string) string {
	if len(tags) == 0 {
		return ""
	}
	if v := strings.TrimSpace(tags["varrovox_source"]); v != "" {
		return strings.ToLower(v)
	}
	return strings.ToLower(strings.TrimSpace(tags["com.apple.itunes:varrovox_source"]))
}

func (s *Service) isVarrovoxPublishedM4B(root *db.LibraryRootRow, tr *ProbedTrack) bool {
	if tr == nil || tr.Ext != ".m4b" {
		return false
	}
	if exp, err := s.DB.GetPublishedExportByPath(tr.Path); err == nil && exp != nil {
		return true
	}
	if vSlug := ExtractVarrovoxSlugTag(tr.Tags); vSlug != "" {
		vSrc := extractVarrovoxSourceTag(tr.Tags)
		if vSrc != "imported" {
			if existing, err := s.DB.GetBook(vSlug); err == nil && existing != nil && existing.AudioSource != "imported" {
				// Only auto-reassociate published_exports inside an explicit publish-target root
				// (or ExportM4BDir) so untrusted external M4Bs in non-publish roots can never hijack
				// published_exports or be deleted during stale cleanup.
				isPublishRoot := root != nil && root.PublishTarget
				if !isPublishRoot && s.Lib != nil && s.Lib.PublishRootForPath(tr.Path) != "" {
					isPublishRoot = true
				}
				if isPublishRoot {
					// Re-associate published_exports ONLY if no live published_exports target currently
					// exists on disk for this book (never clobber a newer path or clear stale=true!).
					curPub, _ := s.DB.GetPublishedExport(vSlug, "m4b")
					needsAssociate := curPub == nil || curPub.DestPath == ""
					if !needsAssociate {
						if _, stErr := os.Stat(curPub.DestPath); stErr != nil {
							needsAssociate = true
						}
					}
					if needsAssociate {
						_ = s.DB.UpsertPublishedExport(db.PublishedExportRow{
							BookSlug:        vSlug,
							Format:          "m4b",
							DestPath:        tr.Path,
							FastFingerprint: tr.FastFingerprint,
							Stale:           false,
						})
					}
				}
				return true
			}
		}
	}
	return false
}

func (s *Service) indexAudioUnit(
	ctx context.Context,
	root *db.LibraryRootRow,
	u audioUnit,
	byPath map[string]db.BookSourceRow,
	seen map[string]bool,
	popRelocate func(mediaKind, fp string) (db.BookSourceRow, bool),
	popReplaceInDir replaceInDirFunc,
	summary *db.ScanSummary,
) error {
	probed, err := s.probeTracksParallel(ctx, u.files)
	if err != nil {
		return err
	}

	// Filter out Varrovox-published M4Bs so scanning a :rw audiobook root never creates duplicate books!
	filtered := make([]*ProbedTrack, 0, len(probed))
	for _, tr := range probed {
		if s.isVarrovoxPublishedM4B(root, tr) {
			summary.PublishedSkipped++
			continue
		}
		filtered = append(filtered, tr)
	}
	if len(filtered) == 0 {
		return nil
	}

	// Determine whether a flat multi-.m4b folder is N distinct books (e.g. A to Z Mysteries)
	// or 1 multi-part book (e.g. Story of Mankind Part 1..3).
	var groups [][]*ProbedTrack
	allM4B := len(filtered) >= 2 && !u.collapsedDiscs
	if allM4B {
		for _, tr := range filtered {
			if tr.Ext != ".m4b" {
				allM4B = false
				break
			}
		}
	}
	if allM4B {
		groups = GroupMultiM4BTracks(filtered)
	} else {
		SortProbedTracks(filtered)
		groups = [][]*ProbedTrack{filtered}
	}

	for _, grp := range groups {
		if err := s.commitAudioGroup(ctx, root, u, grp, len(groups) > 1, byPath, seen, popRelocate, popReplaceInDir, summary); err != nil {
			log.Printf("[scanner] commit audio group in %s: %v", u.unitPath, err)
			summary.Errors++
		}
	}
	return nil
}

func (s *Service) commitAudioGroup(
	ctx context.Context,
	root *db.LibraryRootRow,
	u audioUnit,
	tracks []*ProbedTrack,
	splitFromFolder bool,
	byPath map[string]db.BookSourceRow,
	seen map[string]bool,
	popRelocate func(mediaKind, fp string) (db.BookSourceRow, bool),
	popReplaceInDir replaceInDirFunc,
	summary *db.ScanSummary,
) error {
	if len(tracks) == 0 {
		return nil
	}
	srcPath := u.unitPath
	unitName := filepath.Base(u.unitPath)
	if len(tracks) == 1 {
		srcPath = tracks[0].Path
		if splitFromFolder || u.isRootLoose {
			unitName = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
		}
	} else if splitFromFolder {
		// Multiple parts of one split sub-group inside a flat directory: key by first track path
		srcPath = tracks[0].Path
		unitName = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
	}

	var fp string
	var totalSize, maxMtime int64
	if len(tracks) == 1 {
		fp = tracks[0].FastFingerprint
		totalSize = tracks[0].SizeBytes
		maxMtime = tracks[0].MtimeNS
	} else {
		paths := make([]string, len(tracks))
		for i, tr := range tracks {
			paths[i] = tr.Path
		}
		var err error
		fp, totalSize, maxMtime, err = FastFingerprintFiles(paths)
		if err != nil {
			return err
		}
	}

	if _, existedAtPath := byPath[srcPath]; !existedAtPath {
		if moved, ok := popRelocate("audiobook", fp); ok {
			if err := s.DB.RelocateBookSource(moved.ID, root.ID, srcPath, totalSize, maxMtime); err == nil {
				trackRows := buildTrackRows(moved.BookSlug, tracks)
				if rErr := s.DB.ReplaceBookAudioTracks(moved.BookSlug, trackRows); rErr != nil {
					log.Printf("[scanner] replace relocated audio tracks for %s: %v", moved.BookSlug, rErr)
				}
				if mErr := s.DB.SetBookMissing(moved.BookSlug, false); mErr != nil {
					log.Printf("[scanner] clear missing flag for relocated %s: %v", moved.BookSlug, mErr)
				}
				seen[moved.ID] = true
				summary.MovedRelocated++
				return nil
			}
		}
	}

	parentDirName := ""
	if !u.isRootLoose && !splitFromFolder {
		p := filepath.Dir(u.unitPath)
		if p != root.Path && p != "." && p != string(filepath.Separator) {
			parentDirName = filepath.Base(p)
		}
	}
	meta := InferAudiobookMetadata(tracks, unitName, parentDirName)

	sidecarCover := ""
	if !splitFromFolder && !u.isRootLoose {
		sidecarCover = FindAudiobookSidecarCover(root.Path, u.unitPath)
	}
	embPath, embCodec := "", ""
	for _, tr := range tracks {
		if tr.HasAttachedPic {
			embPath = tr.Path
			embCodec = tr.AttachedPicCodec
			break
		}
	}
	coverPath := CacheAudiobookCover(ctx, s.CacheDir, root.Path, fp, sidecarCover, embPath, embCodec, ExtractEmbeddedCover)

	slug := ""
	srcID := "src-" + uuid.NewString()[:12]
	manualLink := false
	audioDir := filepath.Clean(u.unitPath)
	singleBookFolder := !u.isRootLoose && !splitFromFolder && audioDir != filepath.Clean(root.Path)
	if u.isRootLoose || splitFromFolder {
		audioDir = filepath.Clean(filepath.Dir(srcPath))
	}
	if prev, _, ok := s.resolveExistingSource("audiobook", srcPath, "", audioDir, singleBookFolder, byPath, nil, popReplaceInDir); ok {
		slug = prev.BookSlug
		srcID = prev.ID
		manualLink = prev.ManualLink
	} else if popReplaceInDir != nil && singleBookFolder && filepath.Clean(filepath.Dir(srcPath)) != audioDir {
		if replaced, ok := popReplaceInDir("audiobook", filepath.Dir(srcPath), srcPath, true); ok {
			slug = replaced.BookSlug
			srcID = replaced.ID
			manualLink = replaced.ManualLink
		}
	}
	if slug == "" {
		slug = s.allocateSlug(meta.Title, meta.Author)
	}

	trackRows := buildTrackRows(slug, tracks)
	chaptersMeta, totalDur := BuildChapterMetaFromTracks(trackRows)

	existingBook, _ := s.DB.GetBook(slug)
	hasBookToml := false
	hasDiskAlign := false
	if s.BooksDir != "" {
		if _, err := os.Stat(filepath.Join(s.BooksDir, slug, "book.toml")); err == nil {
			hasBookToml = true
		}
		if _, err := os.Stat(filepath.Join(s.BooksDir, slug, "out", "alignment.json")); err == nil {
			hasDiskAlign = true
		}
	}
	row := db.BookRow{
		Slug:             slug,
		Title:            meta.Title,
		Author:           meta.Author,
		Series:           meta.Series,
		SeriesIndex:      meta.SeriesIndex,
		Narrator:         meta.Narrator,
		AudioSource:      "imported",
		Origin:           "external",
		Year:             meta.Year,
		Genre:            meta.Genre,
		Description:      meta.Description,
		CoverPath:        coverPath,
		HasEPUB:          false,
		EpubExtracted:    false,
		HasAlignment:     len(chaptersMeta) > 0,
		ChapterCount:     len(chaptersMeta),
		RenderedChapters: len(chaptersMeta),
		TotalDurationMS:  totalDur,
		Missing:          false,
		ChaptersMeta:     chaptersMeta,
	}
	if existingBook != nil {
		if existingBook.HasEPUB {
			row.Origin = existingBook.Origin
			row.HasEPUB = true
			row.EpubExtracted = existingBook.EpubExtracted
			row.EpubPartialMD5 = existingBook.EpubPartialMD5
			row.EpubMD5 = existingBook.EpubMD5
			row.EpubSHA256 = existingBook.EpubSHA256
			row.ISBN = existingBook.ISBN
			row.Series = existingBook.Series
			row.SeriesIndex = existingBook.SeriesIndex
			row.HasAlignment = existingBook.HasAlignment
			row.ChapterCount = existingBook.ChapterCount
			row.RenderedChapters = existingBook.RenderedChapters
			row.ChaptersMeta = existingBook.ChaptersMeta
			if existingBook.HasAlignment && existingBook.TotalDurationMS > 0 {
				row.TotalDurationMS = existingBook.TotalDurationMS
			}
		}
		preserveExistingBookFields(&row, existingBook, hasBookToml || existingBook.HasEPUB)
		if !hasDiskAlign && !existingBook.HasEPUB {
			row.HasAlignment = len(chaptersMeta) > 0
			row.ChapterCount = len(chaptersMeta)
			row.RenderedChapters = len(chaptersMeta)
			row.TotalDurationMS = totalDur
			row.ChaptersMeta = chaptersMeta
		}
	}

	if err := s.DB.UpsertBook(row); err != nil {
		return err
	}
	if err := s.DB.ReplaceBookAudioTracks(slug, trackRows); err != nil {
		return err
	}
	src := db.BookSourceRow{
		ID:              srcID,
		BookSlug:        slug,
		RootID:          root.ID,
		MediaKind:       "audiobook",
		SourcePath:      srcPath,
		FastFingerprint: fp,
		SizeBytes:       totalSize,
		MtimeNS:         maxMtime,
		ManualLink:      manualLink,
		Missing:         false,
	}
	if err := s.DB.UpsertBookSource(src); err != nil {
		return err
	}
	seen[srcID] = true
	summary.AudiobooksIndexed++
	return nil
}

func (s *Service) indexPairedUnit(
	ctx context.Context,
	root *db.LibraryRootRow,
	u pairedUnit,
	byPath map[string]db.BookSourceRow,
	seen map[string]bool,
	popRelocate func(mediaKind, fp string) (db.BookSourceRow, bool),
	popReplaceInDir replaceInDirFunc,
	summary *db.ScanSummary,
) error {
	audSrcPath := u.audio.unitPath
	if len(u.audio.files) == 1 {
		audSrcPath = u.audio.files[0]
	}
	// Respect prior admin Unlink on a mixed-root folder: if EPUB and audio currently map to
	// distinct slugs (or their pair is rejected), index them separately instead of re-merging.
	epExistingSlug := ""
	if prev, ok := byPath[u.epub.path]; ok {
		epExistingSlug = prev.BookSlug
	} else if gp, _ := s.DB.GetBookSourceByPath(u.epub.path); gp != nil {
		epExistingSlug = gp.BookSlug
	}
	audExistingSlug := ""
	if prev, ok := byPath[audSrcPath]; ok {
		audExistingSlug = prev.BookSlug
	} else if gp, _ := s.DB.GetBookSourceByPath(audSrcPath); gp != nil {
		audExistingSlug = gp.BookSlug
	}
	if epExistingSlug != "" && audExistingSlug != "" && epExistingSlug != audExistingSlug {
		if err := s.indexEPUBUnit(root, u.epub, byPath, seen, popRelocate, popReplaceInDir, summary); err != nil {
			return err
		}
		return s.indexAudioUnit(ctx, root, u.audio, byPath, seen, popRelocate, popReplaceInDir, summary)
	}

	// Index ebook side first, then attach audio tracks onto the exact same slug.
	epFP, epSz, epMt, err := fsutil.FastFingerprintFileStat(u.epub.path)
	if err != nil {
		return err
	}
	meta, err := ParseEbookMetadata(u.epub.path)
	if err != nil {
		if errors.Is(err, ErrDRMProtected) {
			summary.SkippedByExt[strings.ToLower(filepath.Ext(u.epub.path))+":drm"]++
			return s.indexAudioUnit(ctx, root, u.audio, byPath, seen, popRelocate, popReplaceInDir, summary)
		}
		return err
	}
	EnrichFromCalibreOPF(root.Path, u.dir, meta)

	probed, err := s.probeTracksParallel(ctx, u.audio.files)
	if err != nil {
		return err
	}
	// Filter out Varrovox-published M4Bs in mixed roots so publishing into a :rw mixed root
	// never indexes Varrovox's own TTS M4B back onto the book as external audio!
	filtered := make([]*ProbedTrack, 0, len(probed))
	for _, tr := range probed {
		if s.isVarrovoxPublishedM4B(root, tr) {
			summary.PublishedSkipped++
			continue
		}
		filtered = append(filtered, tr)
	}
	if len(filtered) == 0 {
		return s.indexEPUBUnit(root, u.epub, byPath, seen, popRelocate, popReplaceInDir, summary)
	}
	probed = filtered
	SortProbedTracks(probed)
	audMeta := InferAudiobookMetadata(probed, filepath.Base(u.dir), filepath.Base(filepath.Dir(u.dir)))

	audSrcPath = u.audio.unitPath
	if len(probed) == 1 {
		audSrcPath = probed[0].Path
	}
	var audFP string
	var audSz, audMt int64
	if len(probed) == 1 {
		audFP = probed[0].FastFingerprint
		audSz = probed[0].SizeBytes
		audMt = probed[0].MtimeNS
	} else {
		paths := make([]string, len(probed))
		for i, tr := range probed {
			paths[i] = tr.Path
		}
		audFP, audSz, audMt, err = FastFingerprintFiles(paths)
		if err != nil {
			return err
		}
	}

	slug := ""
	epSrcID := "src-" + uuid.NewString()[:12]
	audSrcID := "src-" + uuid.NewString()[:12]
	if prev, movedOrReplaced, ok := s.resolveExistingSource("epub", u.epub.path, epFP, u.dir, true, byPath, popRelocate, popReplaceInDir); ok {
		slug = prev.BookSlug
		epSrcID = prev.ID
		if movedOrReplaced && fsutil.IsEPUBExt(u.epub.path) {
			_ = library.UpdateBookSourceEPUBPath(s.BooksDir, slug, u.epub.path)
		}
	}
	if prev, _, ok := s.resolveExistingSource("audiobook", audSrcPath, audFP, u.dir, true, byPath, popRelocate, popReplaceInDir); ok {
		if slug == "" {
			slug = prev.BookSlug
			audSrcID = prev.ID
		} else if prev.BookSlug == slug {
			audSrcID = prev.ID
		}
	}
	if slug == "" {
		slug = s.allocateSlug(meta.Title, meta.Author)
	}

	coverPath := CacheEbookCover(s.CacheDir, root.Path, epFP, u.epub.path, meta.CoverHref, meta.CoverBytes, u.dir)
	if coverPath == "" {
		sidecar := FindAudiobookSidecarCover(root.Path, u.dir)
		embPath, embCodec := "", ""
		for _, tr := range probed {
			if tr.HasAttachedPic {
				embPath = tr.Path
				embCodec = tr.AttachedPicCodec
				break
			}
		}
		coverPath = CacheAudiobookCover(ctx, s.CacheDir, root.Path, audFP, sidecar, embPath, embCodec, ExtractEmbeddedCover)
	}
	trackRows := buildTrackRows(slug, probed)
	_, totalDur := BuildChapterMetaFromTracks(trackRows)
	existingBook, _ := s.DB.GetBook(slug)
	epubSHA, epubMD5, partialMD5 := s.resolveScanEPUBHashes(slug, u.epub.path, epSz, existingBook)
	extracted := false
	hasBookToml := false
	if s.BooksDir != "" {
		if _, err := os.Stat(filepath.Join(s.BooksDir, slug, "segments.json")); err == nil {
			extracted = true
		}
		if _, err := os.Stat(filepath.Join(s.BooksDir, slug, "book.toml")); err == nil {
			hasBookToml = true
		}
	}

	pairedSeries := meta.Series
	pairedSeriesIdx := meta.SeriesIndex
	if pairedSeries == "" && audMeta.Series != "" {
		pairedSeries = audMeta.Series
		pairedSeriesIdx = audMeta.SeriesIndex
	}
	pairedDesc := meta.Description
	if pairedDesc == "" {
		pairedDesc = audMeta.Description
	}
	row := db.BookRow{
		Slug:            slug,
		Title:           meta.Title,
		Author:          meta.Author,
		Series:          pairedSeries,
		SeriesIndex:     pairedSeriesIdx,
		Narrator:        audMeta.Narrator,
		AudioSource:     "imported",
		Origin:          "external",
		Year:            meta.Year,
		Genre:           meta.Genre,
		ISBN:            meta.ISBN,
		Description:     pairedDesc,
		Voice:           model.DefaultVoice,
		Lang:            model.DefaultLang,
		Speed:           model.DefaultSpeed,
		CoverPath:       coverPath,
		EpubSHA256:      epubSHA,
		EpubMD5:         epubMD5,
		EpubPartialMD5:  partialMD5,
		HasEPUB:         true,
		EpubExtracted:   extracted,
		HasAlignment:    false,
		TotalDurationMS: totalDur,
		Missing:         false,
	}
	if existingBook != nil {
		preserveExistingBookFields(&row, existingBook, hasBookToml)
	}
	if err := s.DB.UpsertBook(row); err != nil {
		return err
	}
	if err := s.DB.ReplaceBookAudioTracks(slug, trackRows); err != nil {
		return err
	}
	if err := s.DB.UpsertBookSource(db.BookSourceRow{
		ID: epSrcID, BookSlug: slug, RootID: root.ID, MediaKind: "epub",
		SourcePath: u.epub.path, FastFingerprint: epFP, SizeBytes: epSz, MtimeNS: epMt,
	}); err != nil {
		return err
	}
	if err := s.DB.UpsertBookSource(db.BookSourceRow{
		ID: audSrcID, BookSlug: slug, RootID: root.ID, MediaKind: "audiobook",
		SourcePath: audSrcPath, FastFingerprint: audFP, SizeBytes: audSz, MtimeNS: audMt,
	}); err != nil {
		return err
	}
	seen[epSrcID] = true
	seen[audSrcID] = true
	summary.PairedIndexed++
	return nil
}

func buildTrackRows(slug string, tracks []*ProbedTrack) []db.BookAudioTrackRow {
	out := make([]db.BookAudioTrackRow, 0, len(tracks))
	var cursor int64
	for i, tr := range tracks {
		start := cursor
		cursor += tr.DurationMS
		out = append(out, db.BookAudioTrackRow{
			BookSlug:        slug,
			TrackID:         fmt.Sprintf("t%03d", i),
			TrackIndex:      i,
			SourcePath:      tr.Path,
			Ext:             tr.Ext,
			Codec:           tr.Codec,
			SampleRate:      tr.SampleRate,
			Channels:        tr.Channels,
			BitRate:         tr.BitRate,
			DurationMS:      tr.DurationMS,
			TimelineStartMS: start,
			TimelineEndMS:   cursor,
			Chapters:        tr.Chapters,
			FastFingerprint: tr.FastFingerprint,
			SizeBytes:       tr.SizeBytes,
			MtimeNS:         tr.MtimeNS,
			NeedsTranscode:  TrackNeedsTranscode(tr.Ext, tr.Codec),
		})
	}
	return out
}

// preserveExistingBookFields keeps user edits (from book.toml), alignment/TTS/export state,
// tags, and covers intact when rescans refresh an already-indexed external book.
func preserveExistingBookFields(row *db.BookRow, existing *db.BookRow, preferExistingMeta bool) {
	if existing == nil {
		return
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "title") {
		if existing.Title != "" {
			row.Title = existing.Title
		}
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "subtitle") {
		row.Subtitle = existing.Subtitle
	} else if existing.Subtitle != "" {
		row.Subtitle = existing.Subtitle
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "author") {
		if preferExistingMeta && existing.Author != "" || db.HasLockedField(existing.LockedFields, "author") {
			row.Author = existing.Author
		}
	}
	if db.HasLockedField(existing.LockedFields, "series") {
		row.Series = existing.Series
		row.SeriesIndex = existing.SeriesIndex
	} else if (preferExistingMeta || row.Series == "") && existing.Series != "" {
		row.Series = existing.Series
		row.SeriesIndex = existing.SeriesIndex
	} else if row.Series == existing.Series && row.SeriesIndex == 0 && existing.SeriesIndex > 0 {
		row.SeriesIndex = existing.SeriesIndex
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "year") || (row.Year == 0 && existing.Year > 0) {
		if existing.Year > 0 || db.HasLockedField(existing.LockedFields, "year") {
			row.Year = existing.Year
		}
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "genre") || (row.Genre == "" && existing.Genre != "") {
		if existing.Genre != "" || db.HasLockedField(existing.LockedFields, "genre") {
			row.Genre = existing.Genre
		}
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "isbn") || (row.ISBN == "" && existing.ISBN != "") {
		if existing.ISBN != "" || db.HasLockedField(existing.LockedFields, "isbn") {
			row.ISBN = existing.ISBN
		}
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "description") || (row.Description == "" && existing.Description != "") {
		if existing.Description != "" || db.HasLockedField(existing.LockedFields, "description") {
			row.Description = existing.Description
		}
	}
	if preferExistingMeta || db.HasLockedField(existing.LockedFields, "cover") || (row.CoverPath == "" && existing.CoverPath != "") {
		if existing.CoverPath != "" || db.HasLockedField(existing.LockedFields, "cover") {
			row.CoverPath = existing.CoverPath
		}
	}
	if db.HasLockedField(existing.LockedFields, "narrator") {
		row.Narrator = existing.Narrator
	}
	if existing.Voice != "" {
		row.Voice = existing.Voice
	}
	if existing.Lang != "" {
		row.Lang = existing.Lang
	}
	if existing.Speed > 0 {
		row.Speed = existing.Speed
	}
	if existing.AudioSource != "" {
		row.AudioSource = existing.AudioSource
	}
	if existing.Narrator != "" && (preferExistingMeta || row.Narrator == "") {
		row.Narrator = existing.Narrator
	}
	if existing.HasScan {
		row.HasScan = true
		row.ScanUnknowns = existing.ScanUnknowns
	}
	if existing.HasAlignment {
		row.HasAlignment = true
	}
	if existing.HasM4B {
		row.HasM4B = true
	}
	if existing.HasReadaloud {
		row.HasReadaloud = true
	}
	if existing.ChapterCount > 0 {
		row.ChapterCount = existing.ChapterCount
	}
	if existing.RenderedChapters > 0 {
		row.RenderedChapters = existing.RenderedChapters
	}
	if existing.TotalDurationMS > 0 {
		row.TotalDurationMS = existing.TotalDurationMS
	}
	if len(existing.ChaptersMeta) > 0 {
		row.ChaptersMeta = existing.ChaptersMeta
	}
	if len(existing.Tags) > 0 {
		row.Tags = existing.Tags
	}
	if row.CoverPath == "" {
		row.CoverPath = existing.CoverPath
	}
	if row.EpubSHA256 == "" {
		row.EpubSHA256 = existing.EpubSHA256
	}
	if row.EpubMD5 == "" {
		row.EpubMD5 = existing.EpubMD5
	}
	if row.EpubPartialMD5 == "" {
		row.EpubPartialMD5 = existing.EpubPartialMD5
	}
	if existing.IsLegacy {
		row.IsLegacy = true
	}
	if existing.Origin == "managed" {
		row.Origin = "managed"
	}
	row.Hidden = existing.Hidden
	row.DedupState = existing.DedupState
}

// resolveScanEPUBHashes computes the EPUB hashes for the file that ResolveOriginalEPUB actually
// serves: a local books/<slug>/original.epub takes precedence over the external source file so
// KoSync hashes stay aligned with OPDS downloads.
func (s *Service) resolveScanEPUBHashes(slug, extPath string, extSize int64, existing *db.BookRow) (sha256Hex, md5Hex, partialMD5 string) {
	if s.BooksDir != "" && slug != "" {
		localOrig := filepath.Join(s.BooksDir, slug, "original.epub")
		if st, err := os.Stat(localOrig); err == nil && !st.IsDir() {
			partialMD5, _ = library.KOReaderPartialMD5(localOrig)
			if existing != nil && partialMD5 != "" && existing.EpubPartialMD5 == partialMD5 && existing.EpubSHA256 != "" {
				return existing.EpubSHA256, existing.EpubMD5, partialMD5
			}
			if st.Size() <= 256<<20 {
				sha256Hex, _ = fsutil.SHA256File(localOrig)
			}
			md5Hex, _ = library.FileMD5(localOrig)
			return sha256Hex, md5Hex, partialMD5
		}
	}
	if fsutil.IsEPUBExt(extPath) {
		partialMD5, _ = library.KOReaderPartialMD5(extPath)
		if extSize <= 256<<20 {
			sha256Hex, _ = fsutil.SHA256File(extPath)
		}
		if existing != nil && existing.EpubMD5 != "" && partialMD5 != "" && existing.EpubPartialMD5 != partialMD5 {
			md5Hex, _ = library.FileMD5(extPath)
		}
	}
	return sha256Hex, md5Hex, partialMD5
}

// ProbeStandaloneAudiobookRow rebuilds a standalone external audiobook BookRow directly from its
// source audio files and cached/sidecar/embedded artwork during unlink, avoiding carryover of
// EPUB-only metadata (like genre, year, or EPUB title suffixes) or missing covers.
func (s *Service) ProbeStandaloneAudiobookRow(
	ctx context.Context,
	slug string,
	tracks []db.BookAudioTrackRow,
	audioSrc *db.BookSourceRow,
	fallback db.BookRow,
) db.BookRow {
	chaptersMeta, totalDur := BuildChapterMetaFromTracks(tracks)

	rootPath := ""
	if s.DB != nil && audioSrc != nil && audioSrc.RootID != "" {
		if root, err := s.DB.GetLibraryRoot(audioSrc.RootID); err == nil && root != nil {
			rootPath = filepath.Clean(root.Path)
		}
	}

	var existingPaths []string
	for _, tr := range tracks {
		if tr.SourcePath == "" {
			continue
		}
		if st, err := os.Stat(tr.SourcePath); err == nil && !st.IsDir() {
			existingPaths = append(existingPaths, tr.SourcePath)
		}
	}

	bookDir := ""
	unitName := ""
	parentDirName := ""
	srcPath := ""
	if audioSrc != nil && audioSrc.SourcePath != "" {
		srcPath = filepath.Clean(audioSrc.SourcePath)
	} else if len(tracks) > 0 && tracks[0].SourcePath != "" {
		srcPath = filepath.Clean(tracks[0].SourcePath)
	}
	if srcPath != "" {
		if fsutil.IsAudioExt(srcPath) {
			bookDir = filepath.Dir(srcPath)
			if rootPath != "" && filepath.Clean(bookDir) == rootPath {
				unitName = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
			} else {
				unitName = filepath.Base(bookDir)
				parent := filepath.Dir(bookDir)
				if parent != "" && parent != "." && parent != string(filepath.Separator) && (rootPath == "" || filepath.Clean(parent) != rootPath) {
					parentDirName = filepath.Base(parent)
				}
			}
		} else {
			bookDir = srcPath
			unitName = filepath.Base(bookDir)
			parent := filepath.Dir(bookDir)
			if parent != "" && parent != "." && parent != string(filepath.Separator) && (rootPath == "" || filepath.Clean(parent) != rootPath) {
				parentDirName = filepath.Base(parent)
			}
		}
	}

	fp := ""
	if audioSrc != nil {
		fp = audioSrc.FastFingerprint
	}
	sidecarCover := ""
	if rootPath != "" && bookDir != "" && filepath.Clean(bookDir) != rootPath {
		sidecarCover = FindAudiobookSidecarCover(rootPath, bookDir)
	}

	row := db.BookRow{
		Slug:             slug,
		Title:            fallback.Title,
		Author:           fallback.Author,
		Narrator:         fallback.Narrator,
		AudioSource:      "imported",
		Origin:           "external",
		HasEPUB:          false,
		EpubExtracted:    false,
		HasAlignment:     len(chaptersMeta) > 0,
		ChapterCount:     len(chaptersMeta),
		RenderedChapters: len(chaptersMeta),
		TotalDurationMS:  totalDur,
		ChaptersMeta:     chaptersMeta,
		Tags:             fallback.Tags,
	}

	var probed []*ProbedTrack
	if len(existingPaths) > 0 {
		if res, err := s.probeTracksParallel(ctx, existingPaths); err == nil && len(res) > 0 {
			probed = res
		}
	}
	if len(probed) > 0 {
		meta := InferAudiobookMetadata(probed, unitName, parentDirName)
		if meta.Title != "" && meta.Title != "Untitled Audiobook" {
			row.Title = meta.Title
		}
		if meta.Author != "" {
			row.Author = meta.Author
		}
		if meta.Narrator != "" {
			row.Narrator = meta.Narrator
		}
		row.Series = meta.Series
		row.SeriesIndex = meta.SeriesIndex
		row.Year = meta.Year
		row.Genre = meta.Genre
		row.Description = meta.Description
		if fp == "" {
			if len(probed) == 1 {
				fp = probed[0].FastFingerprint
			} else if computedFP, _, _, fErr := FastFingerprintFiles(existingPaths); fErr == nil {
				fp = computedFP
			}
		}
		embPath, embCodec := "", ""
		for _, tr := range probed {
			if tr.HasAttachedPic {
				embPath = tr.Path
				embCodec = tr.AttachedPicCodec
				break
			}
		}
		row.CoverPath = CacheAudiobookCover(ctx, s.CacheDir, rootPath, fp, sidecarCover, embPath, embCodec, ExtractEmbeddedCover)
	} else {
		row.CoverPath = CacheAudiobookCover(ctx, s.CacheDir, rootPath, fp, sidecarCover, "", "", nil)
	}

	return row
}

// ShouldClearBorrowedEPUBSeries reports whether an EPUB's current series was likely copied from
// the unlinked audiobook during merge (and is NOT present in the EPUB's own OPF/Calibre metadata).
func (s *Service) ShouldClearBorrowedEPUBSeries(epubBook *db.BookRow, epubSrc *db.BookSourceRow, audioSeries string) bool {
	if epubBook == nil || strings.TrimSpace(epubBook.Series) == "" || strings.TrimSpace(audioSeries) == "" {
		return false
	}
	if db.HasLockedField(epubBook.LockedFields, "series") {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(epubBook.Series), strings.TrimSpace(audioSeries)) {
		return false
	}
	if epubSrc == nil || epubSrc.SourcePath == "" || !fsutil.IsEPUBExt(epubSrc.SourcePath) {
		return false
	}
	meta, err := ParseEPUBMetadata(epubSrc.SourcePath)
	if err != nil || meta == nil {
		return false
	}
	if s.DB != nil && epubSrc.RootID != "" {
		if root, rErr := s.DB.GetLibraryRoot(epubSrc.RootID); rErr == nil && root != nil {
			EnrichFromCalibreOPF(root.Path, filepath.Dir(epubSrc.SourcePath), meta)
		}
	}
	return !strings.EqualFold(strings.TrimSpace(meta.Series), strings.TrimSpace(epubBook.Series))
}

func (s *Service) isSlugFree(cand string) bool {
	if existing, _ := s.DB.GetBook(cand); existing != nil {
		return false
	}
	if s.BooksDir != "" {
		if _, err := os.Stat(filepath.Join(s.BooksDir, cand)); err == nil {
			return false
		}
	}
	return true
}

func (s *Service) allocateSlug(title, author string) string {
	base := BookSlug(title)
	if s.isSlugFree(base) {
		return base
	}
	if surname := authorSurnameSlug(author); surname != "" {
		cand := base + "-" + surname
		if len(cand) > 96 {
			cand = strings.TrimRight(cand[:96], "-")
		}
		if s.isSlugFree(cand) {
			return cand
		}
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if s.isSlugFree(cand) {
			return cand
		}
	}
	return base + "-" + uuid.NewString()[:8]
}

func authorSurnameSlug(author string) string {
	author = strings.TrimSpace(author)
	if author == "" {
		return ""
	}
	if i := strings.IndexByte(author, ','); i > 0 {
		return slugify(author[:i])
	}
	parts := strings.Fields(author)
	if len(parts) == 0 {
		return ""
	}
	return slugify(parts[len(parts)-1])
}

type epubUnit struct {
	path        string
	size        int64
	mtimeNS     int64
	singleInDir bool
}

type audioUnit struct {
	unitPath       string
	files          []string
	totalSize      int64
	maxMtime       int64
	collapsedDiscs bool
	isRootLoose    bool
}

type pairedUnit struct {
	dir   string
	epub  epubUnit
	audio audioUnit
}

type discoveredUnits struct {
	epubs        []epubUnit
	audioFolders []audioUnit
	paired       []pairedUnit
}

func readIgnorePatterns(rootPath, dir string) []string {
	ignorePath := filepath.Join(dir, ".varrovoxignore")
	if ok, _ := fsutil.IsPathInsideDir(rootPath, ignorePath); !ok {
		return nil
	}
	f, err := os.Open(ignorePath)
	if err != nil {
		return nil
	}
	defer f.Close()
	var pats []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pats = append(pats, line)
	}
	return pats
}

func matchesAnyGlob(name, relPath string, patterns []string) bool {
	relSlash := filepath.ToSlash(relPath)
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		cleanPat := strings.TrimSuffix(pat, "/")
		if ok, _ := filepath.Match(cleanPat, name); ok {
			return true
		}
		if ok, _ := filepath.Match(cleanPat, relSlash); ok {
			return true
		}
		if strings.EqualFold(cleanPat, name) || strings.EqualFold(cleanPat, relSlash) {
			return true
		}
	}
	return false
}

func discoverRootUnits(rootPath, kind string, excludeGlobs []string, skippedByExt map[string]int) (*discoveredUnits, error) {
	wantEPUB := kind == "ebooks" || kind == "mixed"
	wantAudio := kind == "audiobooks" || kind == "mixed"

	out := &discoveredUnits{}
	var walk func(dir string, inheritedIgnores []string) error
	walk = func(dir string, inheritedIgnores []string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		ignores := inheritedIgnores
		if local := readIgnorePatterns(rootPath, dir); len(local) > 0 {
			ignores = append(append([]string(nil), inheritedIgnores...), local...)
		}

		var directEPUBs []epubUnit
		hasCalibreOPF := false
		var directAudioFiles []string
		var directAudioSize int64
		var directAudioMtime int64
		var subDirs []string

		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || name == "__MACOSX" {
				continue
			}
			full := filepath.Join(dir, name)
			rel, _ := filepath.Rel(rootPath, full)
			if matchesAnyGlob(name, rel, ignores) {
				continue
			}
			if e.IsDir() {
				subDirs = append(subDirs, full)
				continue
			}
			ext := strings.ToLower(filepath.Ext(name))
			if strings.EqualFold(name, "metadata.opf") {
				hasCalibreOPF = true
			}
			info, err := e.Info()
			if err != nil || info.Size() == 0 {
				continue
			}
			if fsutil.IsExternalEbookExt(name) {
				if wantEPUB {
					if ok, _ := fsutil.IsPathInsideDir(rootPath, full); ok {
						if st, sErr := os.Stat(full); sErr == nil && !st.IsDir() && st.Size() > 0 {
							directEPUBs = append(directEPUBs, epubUnit{
								path:    full,
								size:    st.Size(),
								mtimeNS: st.ModTime().UnixNano(),
							})
						}
					}
				} else {
					skippedByExt[ext]++
				}
				continue
			}
			if fsutil.IsAudioExt(name) {
				if wantAudio {
					if ok, _ := fsutil.IsPathInsideDir(rootPath, full); ok {
						if st, sErr := os.Stat(full); sErr == nil && !st.IsDir() && st.Size() > 0 {
							directAudioFiles = append(directAudioFiles, full)
							directAudioSize += st.Size()
							if mt := st.ModTime().UnixNano(); mt > directAudioMtime {
								directAudioMtime = mt
							}
						}
					}
				} else {
					skippedByExt[ext]++
				}
				continue
			}
			if ext != "" && !fsutil.IsCoverExt(name) && ext != ".opf" {
				skippedByExt[ext]++
			}
		}

		// Multi-disc collapse: if this non-root folder has disc-named subdirs (CD1, CD2, Disc 1, ...)
		// containing audio files (ignoring non-audio subdirs like Artwork/ or Extras/), collapse them upward!
		collapsedAudio := []string{}
		collapsedSize := int64(0)
		collapsedMtime := int64(0)
		collapsedDiscs := false
		remainingSubDirs := subDirs

		if wantAudio && dir != rootPath && len(directAudioFiles) == 0 && len(subDirs) > 0 {
			var discDirs []string
			var nonDiscAudioDirs []string
			var nonAudioDirs []string
			for _, sd := range subDirs {
				hasAud := dirContainsConfinedAudio(rootPath, sd)
				if !hasAud {
					nonAudioDirs = append(nonAudioDirs, sd)
					continue
				}
				if IsDiscDirName(filepath.Base(sd)) {
					discDirs = append(discDirs, sd)
				} else {
					nonDiscAudioDirs = append(nonDiscAudioDirs, sd)
				}
			}
			if len(discDirs) > 0 && len(nonDiscAudioDirs) == 0 {
				sort.Slice(discDirs, func(i, j int) bool { return NaturalLess(discDirs[i], discDirs[j]) })
				for _, sd := range discDirs {
					discIgnores := ignores
					if localDisc := readIgnorePatterns(rootPath, sd); len(localDisc) > 0 {
						discIgnores = append(append([]string(nil), ignores...), localDisc...)
					}
					_ = filepath.WalkDir(sd, func(p string, d fs.DirEntry, err error) error {
						if err != nil {
							return nil
						}
						if p != sd && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__MACOSX") {
							if d.IsDir() {
								return filepath.SkipDir
							}
							return nil
						}
						if p != sd {
							relP, _ := filepath.Rel(rootPath, p)
							if matchesAnyGlob(d.Name(), relP, discIgnores) {
								if d.IsDir() {
									return filepath.SkipDir
								}
								return nil
							}
						}
						if d.IsDir() {
							return nil
						}
						if fsutil.IsAudioExt(d.Name()) {
							if ok, _ := fsutil.IsPathInsideDir(rootPath, p); ok {
								if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() && st.Size() > 0 {
									collapsedAudio = append(collapsedAudio, p)
								}
							}
						}
						return nil
					})
				}
				if len(collapsedAudio) > 0 {
					collapsedAudio = DeduplicateFolderAudioFiles(collapsedAudio)
					for _, f := range collapsedAudio {
						if info, sErr := os.Stat(f); sErr == nil {
							collapsedSize += info.Size()
							if mt := info.ModTime().UnixNano(); mt > collapsedMtime {
								collapsedMtime = mt
							}
						}
					}
					collapsedDiscs = true
					remainingSubDirs = nonAudioDirs
				}
			}
		}

		// Deduplicate multi-format audio files inside a non-root book directory
		folderAudio := directAudioFiles
		folderAudioSize := directAudioSize
		folderAudioMtime := directAudioMtime
		if len(collapsedAudio) > 0 {
			folderAudio = collapsedAudio
			folderAudioSize = collapsedSize
			folderAudioMtime = collapsedMtime
		} else if dir != rootPath && len(folderAudio) > 1 {
			folderAudio = DeduplicateFolderAudioFiles(folderAudio)
			folderAudioSize = 0
			folderAudioMtime = 0
			for _, f := range folderAudio {
				if info, err := os.Stat(f); err == nil {
					folderAudioSize += info.Size()
					if mt := info.ModTime().UnixNano(); mt > folderAudioMtime {
						folderAudioMtime = mt
					}
				}
			}
		}

		// Deduplicate multi-format ebook siblings (e.g. Calibre Book.epub + Book.azw3 + Book.mobi -> prefer .epub)
		if len(directEPUBs) > 1 {
			directEPUBs = deduplicateFolderEbooks(directEPUBs, dir != rootPath && hasCalibreOPF)
		}

		if kind == "mixed" && dir != rootPath && len(directEPUBs) == 1 && len(folderAudio) > 0 {
			ep := directEPUBs[0]
			ep.singleInDir = true
			out.paired = append(out.paired, pairedUnit{
				dir:  dir,
				epub: ep,
				audio: audioUnit{
					unitPath:       dir,
					files:          folderAudio,
					totalSize:      folderAudioSize,
					maxMtime:       folderAudioMtime,
					collapsedDiscs: collapsedDiscs,
				},
			})
		} else {
			if len(directEPUBs) > 0 {
				single := dir != rootPath && len(directEPUBs) == 1
				for i := range directEPUBs {
					directEPUBs[i].singleInDir = single
					out.epubs = append(out.epubs, directEPUBs[i])
				}
			}
			if len(folderAudio) > 0 {
				if dir == rootPath {
					// Loose audio files sitting directly in the library root are individual books
					sort.Slice(folderAudio, func(i, j int) bool { return NaturalLess(folderAudio[i], folderAudio[j]) })
					for _, f := range folderAudio {
						if info, err := os.Stat(f); err == nil {
							out.audioFolders = append(out.audioFolders, audioUnit{
								unitPath:    f,
								files:       []string{f},
								totalSize:   info.Size(),
								maxMtime:    info.ModTime().UnixNano(),
								isRootLoose: true,
							})
						}
					}
				} else {
					out.audioFolders = append(out.audioFolders, audioUnit{
						unitPath:       dir,
						files:          folderAudio,
						totalSize:      folderAudioSize,
						maxMtime:       folderAudioMtime,
						collapsedDiscs: collapsedDiscs,
					})
				}
			}
		}

		sort.Slice(remainingSubDirs, func(i, j int) bool { return NaturalLess(remainingSubDirs[i], remainingSubDirs[j]) })
		for _, sd := range remainingSubDirs {
			if err := walk(sd, ignores); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(rootPath, excludeGlobs); err != nil {
		return nil, err
	}
	return out, nil
}

func dirContainsConfinedAudio(rootPath, dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		if p != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__MACOSX") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if fsutil.IsAudioExt(d.Name()) {
			if ok, _ := fsutil.IsPathInsideDir(rootPath, p); ok {
				found = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

// deduplicateFolderEbooks collapses sibling ebook files representing the same book into a single
// preferred format (.epub > .azw3 > .kf8 > .mobi > .fb2).
//   - Inside a Calibre book folder (hasCalibreOPF == true), all ebook files belong to that single
//     book, so only the highest-ranked format is kept.
//   - Otherwise (e.g. a flat folder of loose ebooks), files sharing the same lowercase filename
//     stem collapse to their highest-ranked format while distinct titles are all preserved.
func deduplicateFolderEbooks(units []epubUnit, hasCalibreOPF bool) []epubUnit {
	if len(units) <= 1 {
		return units
	}
	better := func(a, b epubUnit) bool {
		// Prefer DRM-free siblings over DRM-locked siblings so a locked .azw3 never shadows a DRM-free .mobi
		da, db := IsMOBIDRMProtected(a.path), IsMOBIDRMProtected(b.path)
		if da != db {
			return !da
		}
		ra, rb := fsutil.EbookFormatRank(a.path), fsutil.EbookFormatRank(b.path)
		if ra != rb {
			return ra < rb
		}
		return NaturalLess(a.path, b.path)
	}
	if hasCalibreOPF {
		best := units[0]
		for _, u := range units[1:] {
			if better(u, best) {
				best = u
			}
		}
		return []epubUnit{best}
	}
	byStem := map[string]epubUnit{}
	var order []string
	for _, u := range units {
		base := filepath.Base(u.path)
		stem := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base))))
		if stem == "" {
			stem = strings.ToLower(base)
		}
		prev, exists := byStem[stem]
		if !exists {
			byStem[stem] = u
			order = append(order, stem)
		} else if better(u, prev) {
			byStem[stem] = u
		}
	}
	out := make([]epubUnit, 0, len(order))
	for _, stem := range order {
		out = append(out, byStem[stem])
	}
	sort.Slice(out, func(i, j int) bool { return NaturalLess(out[i].path, out[j].path) })
	return out
}
