package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/scanner"
)

func isValidLibraryKind(kind string) bool {
	return kind == "ebooks" || kind == "audiobooks" || kind == "mixed"
}

func resolveCleanDir(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if res, err := filepath.EvalSymlinks(p); err == nil {
		return res
	}
	return filepath.Clean(p)
}

func (s *Server) validateLibraryRootTarget(cleanPath string) error {
	if cleanPath == filepath.Dir(cleanPath) {
		return fmt.Errorf("filesystem root %s cannot be registered as a library root", cleanPath)
	}
	for _, internal := range []struct {
		label string
		dir   string
	}{
		{"books directory", s.Cfg.BooksDir},
		{"cache directory", s.Cfg.CacheDir},
		{"lexicons directory", s.Cfg.LexiconsDir},
	} {
		resolved := resolveCleanDir(internal.dir)
		if resolved != "" && fsutil.PathsOverlap(resolved, cleanPath) {
			return fmt.Errorf("library path %s overlaps Varrovox %s (%s)", cleanPath, internal.label, resolved)
		}
	}
	if s.Cfg.DBPath != "" {
		dbDir := resolveCleanDir(filepath.Dir(s.Cfg.DBPath))
		if dbDir != "" && fsutil.PathAtOrInsideDir(cleanPath, dbDir) {
			return fmt.Errorf("library path %s contains Varrovox database directory (%s)", cleanPath, dbDir)
		}
	}
	return nil
}

func (s *Server) isConfinedToMediaRoot(targetPath string) (string, error) {
	cleaned := filepath.Clean(strings.TrimSpace(targetPath))
	if cleaned == "" || !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("library path must be an absolute path")
	}
	var rootRes string
	if s.Cfg.MediaRoot != "" {
		var err error
		rootRes, err = filepath.EvalSymlinks(s.Cfg.MediaRoot)
		if err != nil {
			return "", fmt.Errorf("media root unavailable")
		}
		// Reject lexically out-of-root paths BEFORE touching the filesystem so callers cannot
		// use error messages as an existence or file-vs-directory oracle outside VARROVOX_MEDIA_ROOT.
		if !fsutil.PathAtOrInsideDir(s.Cfg.MediaRoot, cleaned) && !fsutil.PathAtOrInsideDir(rootRes, cleaned) {
			return "", fmt.Errorf("path must stay inside VARROVOX_MEDIA_ROOT (%s)", s.Cfg.MediaRoot)
		}
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		if s.Cfg.MediaRoot != "" {
			return "", fmt.Errorf("path must stay inside VARROVOX_MEDIA_ROOT (%s) and be an accessible directory", s.Cfg.MediaRoot)
		}
		return "", fmt.Errorf("path not accessible: %w", err)
	}
	if rootRes != "" && !fsutil.PathAtOrInsideDir(rootRes, resolved) {
		return "", fmt.Errorf("path must stay inside VARROVOX_MEDIA_ROOT (%s)", s.Cfg.MediaRoot)
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("path is not a directory")
	}
	return resolved, nil
}

func (s *Server) handleListLibraries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	roots, err := s.DB.ListLibraryRoots()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for i := range roots {
		if s.Scanner != nil && s.Scanner.IsScanning(roots[i].ID) {
			roots[i].Status = "scanning"
		}
	}
	hidden, _ := s.DB.ListHiddenBooks()
	missing, _ := s.DB.ListMissingBooks()
	pendingMatches, _ := s.DB.ListMatchSuggestions("pending", "")
	pubDir, pubLabel, _ := s.Lib.ActiveM4BPublishDirCached()
	writeJSON(w, http.StatusOK, map[string]any{
		"roots":                 roots,
		"media_root":            s.Cfg.MediaRoot,
		"auto_publish_m4b":      s.Lib.IsAutoPublishM4BEnabled(s.Cfg.AutoPublishM4B),
		"export_m4b_dir":        s.Cfg.ExportM4BDir,
		"active_publish_dir":    pubDir,
		"active_publish_label":  pubLabel,
		"hidden_count":          len(hidden),
		"missing_count":         len(missing),
		"pending_matches_count": len(pendingMatches),
	})
}

func (s *Server) handleUpdateLibrarySettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		AutoPublishM4B *bool `json:"auto_publish_m4b"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.AutoPublishM4B != nil {
		val := "false"
		if *req.AutoPublishM4B {
			val = "true"
		}
		if err := s.DB.SetAppSetting("auto_publish_m4b", val); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if s.Hub != nil {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	pubDir, pubLabel, _ := s.Lib.ActiveM4BPublishDirCached()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"auto_publish_m4b":     s.Lib.IsAutoPublishM4BEnabled(s.Cfg.AutoPublishM4B),
		"active_publish_dir":   pubDir,
		"active_publish_label": pubLabel,
	})
}

func (s *Server) handleCreateLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		Name          string   `json:"name"`
		Path          string   `json:"path"`
		Kind          string   `json:"kind"`
		ExcludeGlobs  []string `json:"exclude_globs"`
		PublishTarget bool     `json:"publish_target"`
		ScanNow       *bool    `json:"scan_now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if !isValidLibraryKind(kind) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("kind must be 'ebooks', 'audiobooks', or 'mixed'"))
		return
	}
	cleanPath, err := s.isConfinedToMediaRoot(req.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.validateLibraryRootTarget(cleanPath); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if existing, _ := s.DB.GetLibraryRootByPath(cleanPath); existing != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("library root already configured for %s", cleanPath))
		return
	}
	if roots, err := s.DB.ListLibraryRoots(); err == nil {
		for _, r := range roots {
			if fsutil.PathsOverlap(r.Path, cleanPath) {
				writeErr(w, http.StatusConflict, fmt.Errorf("path %s overlaps with existing library root %q (%s)", cleanPath, r.Name, r.Path))
				return
			}
		}
	}
	writable := fsutil.ProbeDirWritable(cleanPath)
	if req.PublishTarget {
		if kind == "ebooks" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("ebook-only library roots cannot be an M4B publish target"))
			return
		}
		if !writable {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("directory %s is mounted read-only and cannot be a publish target", cleanPath))
			return
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(cleanPath)
	}
	row := db.LibraryRootRow{
		ID:            "root-" + uuid.NewString()[:8],
		Name:          name,
		Path:          cleanPath,
		Kind:          kind,
		FromEnv:       false,
		Enabled:       true,
		Writable:      writable,
		PublishTarget: req.PublishTarget,
		ExcludeGlobs:  req.ExcludeGlobs,
		Status:        "idle",
	}
	if err := s.DB.UpsertLibraryRoot(row); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if row.PublishTarget {
		if err := s.DB.ClearOtherPublishTargets(row.ID); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if (req.ScanNow == nil || *req.ScanNow) && s.Scanner != nil {
		rootID := row.ID
		s.goBackground(func(ctx context.Context) {
			if _, err := s.Scanner.ScanRoot(ctx, rootID); err != nil && ctx.Err() == nil {
				log.Printf("[libraries] background scan of root %s failed: %v", rootID, err)
			}
		})
	}
	if s.Hub != nil {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	writeJSON(w, http.StatusCreated, row)
}

func (s *Server) handleUpdateLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	cur, err := s.DB.GetLibraryRoot(id)
	if err != nil || cur == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("library root %q not found", id))
		return
	}
	var req struct {
		Name          *string   `json:"name"`
		Kind          *string   `json:"kind"`
		Enabled       *bool     `json:"enabled"`
		ExcludeGlobs  *[]string `json:"exclude_globs"`
		PublishTarget *bool     `json:"publish_target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		cur.Name = strings.TrimSpace(*req.Name)
	}
	if req.Kind != nil {
		k := strings.ToLower(strings.TrimSpace(*req.Kind))
		if !isValidLibraryKind(k) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("kind must be 'ebooks', 'audiobooks', or 'mixed'"))
			return
		}
		if cur.FromEnv && k != cur.Kind {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("library kind of an env-configured root is controlled by server config"))
			return
		}
		cur.Kind = k
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.ExcludeGlobs != nil {
		cur.ExcludeGlobs = *req.ExcludeGlobs
	}
	cur.Writable = fsutil.ProbeDirWritable(cur.Path)
	if req.PublishTarget != nil {
		if *req.PublishTarget {
			if !cur.Enabled {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("disabled library roots cannot be an M4B publish target"))
				return
			}
			if cur.Kind == "ebooks" {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("ebook-only library roots cannot be an M4B publish target"))
				return
			}
			if !cur.Writable {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("directory %s is mounted read-only", cur.Path))
				return
			}
		}
		cur.PublishTarget = *req.PublishTarget
	}
	if !cur.Enabled || !cur.Writable || cur.Kind == "ebooks" {
		cur.PublishTarget = false
	}
	if err := s.DB.UpdateLibraryRoot(*cur); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if cur.PublishTarget {
		if err := s.DB.ClearOtherPublishTargets(cur.ID); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if s.Hub != nil {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	writeJSON(w, http.StatusOK, cur)
}

func (s *Server) handleDeleteLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	cur, err := s.DB.GetLibraryRoot(id)
	if err != nil || cur == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("library root %q not found", id))
		return
	}
	if cur.FromEnv {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("env-configured library roots cannot be removed via UI; disable them or update server env vars instead"))
		return
	}
	orphaned, surviving, err := s.DB.DeleteLibraryRoot(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Clean up Varrovox sidecar dirs for removed external books so SyncAll() never resurrects them as managed!
	for _, slug := range orphaned {
		if dir, dErr := s.Lib.BookDir(slug); dErr == nil {
			_ = os.RemoveAll(dir)
		}
	}
	// Recompute book state for paired external books that still have a surviving source in another root.
	for _, slug := range surviving {
		s.reconcileSurvivingExternalBook(slug)
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) reconcileSurvivingExternalBook(slug string) {
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		return
	}
	srcs, _ := s.DB.ListBookSourcesForBook(slug)
	hasEPUBSrc, hasAudioSrc := false, false
	for _, src := range srcs {
		if src.MediaKind == "epub" && !src.Missing {
			hasEPUBSrc = true
		} else if src.MediaKind == "audiobook" && !src.Missing {
			hasAudioSrc = true
		}
	}
	if row.Origin == "external" {
		row.HasEPUB = hasEPUBSrc
		if !hasEPUBSrc {
			row.EpubExtracted = false
		}
	}
	// Only clear imported audio when the book doesn't have managed local source_audio/ on disk.
	hasManagedAudioDir := false
	if row.Origin == "managed" {
		if dir, dErr := s.Lib.BookDir(slug); dErr == nil {
			if st, stErr := os.Stat(filepath.Join(dir, "source_audio")); stErr == nil && st.IsDir() {
				hasManagedAudioDir = true
			}
		}
	}
	if !hasAudioSrc && !hasManagedAudioDir && row.AudioSource == "imported" {
		row.AudioSource = "tts"
		row.Narrator = ""
		row.HasAlignment = false
		row.RenderedChapters = 0
		row.TotalDurationMS = 0
		row.ChaptersMeta = nil
	}
	if err := s.DB.UpsertBook(*row); err != nil {
		log.Printf("[libraries] reconcile upsert %s: %v", slug, err)
	}
	if !hasAudioSrc && !hasManagedAudioDir {
		if err := s.Lib.ClearExternalAlignmentOnDisk(slug); err != nil {
			log.Printf("[libraries] clear external alignment on %s: %v", slug, err)
		}
	} else if dir, dErr := s.Lib.BookDir(slug); dErr == nil {
		if _, stErr := os.Stat(filepath.Join(dir, "book.toml")); stErr == nil {
			if _, sErr := s.Lib.SyncBook(slug); sErr != nil {
				log.Printf("[libraries] reconcile sync %s: %v", slug, sErr)
			}
		}
	}
}

func (s *Server) handleScanLibraries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if s.Scanner == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("library scanner is not enabled"))
		return
	}
	var req struct {
		RootID string `json:"root_id"`
		Sync   bool   `json:"sync"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Sync {
		if req.RootID != "" {
			sum, err := s.Scanner.ScanRoot(r.Context(), req.RootID)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": sum})
			return
		}
		res := s.Scanner.ScanAll(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": res})
		return
	}
	rootID := req.RootID
	s.goBackground(func(ctx context.Context) {
		if rootID != "" {
			if _, err := s.Scanner.ScanRoot(ctx, rootID); err != nil && ctx.Err() == nil {
				log.Printf("[libraries] background scan of root %s failed: %v", rootID, err)
			}
		} else {
			s.Scanner.ScanAll(ctx)
		}
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "status": "scanning"})
}

func (s *Server) handleBrowseLibraryDirs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		if s.Cfg.MediaRoot != "" {
			rawPath = s.Cfg.MediaRoot
		} else {
			rawPath = "/"
		}
	}
	cleanPath, err := s.isConfinedToMediaRoot(rawPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	entries, err := os.ReadDir(cleanPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	type dirEntry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	dirs := []dirEntry{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(cleanPath, e.Name())
		dirs = append(dirs, dirEntry{
			Name: e.Name(),
			Path: full,
		})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })

	parent := filepath.Dir(cleanPath)
	if parent == cleanPath {
		parent = ""
	}
	if parent != "" && s.Cfg.MediaRoot != "" {
		if _, pErr := s.isConfinedToMediaRoot(parent); pErr != nil {
			parent = ""
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":       cleanPath,
		"parent":     parent,
		"media_root": s.Cfg.MediaRoot,
		"writable":   fsutil.CheckDirWritable(cleanPath),
		"dirs":       dirs,
	})
}

func (s *Server) handleListHiddenBooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	books, err := s.DB.ListHiddenBooks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

func (s *Server) handleListMissingBooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	books, err := s.DB.ListMissingBooks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

func (s *Server) handlePruneMissingBooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		Slugs []string `json:"slugs"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	s.importMu.Lock()
	defer s.importMu.Unlock()

	targets := req.Slugs
	if len(targets) == 0 {
		allMissing, err := s.DB.ListMissingBooks()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		targets = make([]string, 0, len(allMissing))
		for _, b := range allMissing {
			targets = append(targets, b.Slug)
		}
	}

	seenSlug := map[string]bool{}
	removed := 0
	skipped := 0
	for _, rawSlug := range targets {
		slug := strings.TrimSpace(rawSlug)
		if slug == "" || seenSlug[slug] {
			continue
		}
		seenSlug[slug] = true
		if err := fsutil.ValidateSlug(slug); err != nil {
			skipped++
			continue
		}
		row, err := s.DB.GetBook(slug)
		if err != nil || row == nil || row.Origin != "external" || !row.Missing {
			skipped++
			continue
		}
		if s.hasActiveWorkOnSlug(slug) != "" {
			skipped++
			continue
		}
		if s.Jobs != nil {
			s.Jobs.CancelRepublishTimer(slug)
		}
		if dir, dErr := s.Lib.BookDir(slug); dErr == nil {
			_ = os.RemoveAll(dir)
		}
		if err := s.DB.DeleteBookData(slug); err != nil {
			skipped++
			continue
		}
		s.clearLiveActivity("", slug)
		removed++
	}

	if removed > 0 {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	remaining, _ := s.DB.ListMissingBooks()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"removed":   removed,
		"skipped":   skipped,
		"remaining": remaining,
	})
}

func (s *Server) handleHideBook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DB.SetBookHidden(slug, true); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.clearLiveActivity("", slug)
	_ = s.DB.PruneStalePendingMatchSuggestions()
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hidden": true})
}

func (s *Server) handleUnhideBook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DB.SetBookHidden(slug, false); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hidden": false})
}

func (s *Server) handleResetExternalBookState(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if kind := s.hasActiveWorkOnSlug(slug); kind != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, slug))
		return
	}
	if s.Jobs != nil {
		s.Jobs.CancelRepublishTimer(slug)
	}
	detail, err := s.Lib.ResetExternalBookState(slug)
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.prepareBookDetailForUser(user, detail)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}

// handlePrepareBook lazily extracts an indexed external EPUB on first open/prep/render/align
// without copying original.epub, coalescing duplicate concurrent requests cleanly.
func (s *Server) handlePrepareBook(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}

	s.importMu.Lock()
	defer s.importMu.Unlock()

	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book %q not found", slug))
		return
	}
	if !row.HasEPUB {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("book %q has no EPUB to prepare", slug))
		return
	}
	if row.EpubExtracted {
		writeJSON(w, http.StatusOK, map[string]any{"ready": true, "slug": slug})
		return
	}
	epubPath, err := s.Lib.ResolveSourceEbook(slug)
	if err != nil || epubPath == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("source ebook unavailable (external volume may be offline)"))
		return
	}

	if active, err := s.DB.FindActiveJob(slug, "extract"); err == nil && active != nil {
		writeJSON(w, http.StatusAccepted, map[string]any{"ready": false, "job": sanitizeJobForUser(user, *active)})
		return
	}
	if !user.IsAdmin {
		if activeCount, err := s.DB.CountActiveJobsByKind("extract"); err == nil && activeCount >= 4 {
			writeErr(w, http.StatusTooManyRequests, fmt.Errorf("too many books are currently being prepared; try again in a few seconds"))
			return
		}
	}

	// Only admins get priority preemption; non-admin prepares run normally so they cannot starve admin renders/hotfixes.
	job, err := s.Jobs.EnqueueWithPriority(slug, model.JobKindExtract, map[string]any{
		"epub":         epubPath,
		"slug":         slug,
		"force":        false,
		"copy_epub":    false,
		"skip_scan":    true,
		"source_title": row.Title,
	}, user.IsAdmin)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ready": false, "job": sanitizeJobForUser(user, *job)})
}

type matchSuggestionView struct {
	db.MatchSuggestionRow
	EPUBBook  *db.BookRow `json:"epub_book,omitempty"`
	AudioBook *db.BookRow `json:"audio_book,omitempty"`
}

func (s *Server) hasActiveWorkOnSlug(slug string) string {
	kind, err := s.DB.ActiveJobKindForSlug(slug)
	if err != nil {
		return ""
	}
	return kind
}

func (s *Server) cleanupMergedAudioSidecar(slug string) {
	if s.Lib == nil || s.Lib.BooksDir == "" || slug == "" {
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(dir, "original.epub")); err == nil {
		return
	}
	if _, err := os.Stat(filepath.Join(dir, "segments.json")); err == nil {
		return
	}
	_ = os.RemoveAll(dir)
}

func (s *Server) buildMatchSuggestionViews(rows []db.MatchSuggestionRow) []matchSuggestionView {
	out := make([]matchSuggestionView, 0, len(rows))
	for _, m := range rows {
		ep, _ := s.DB.GetBook(m.EPUBSlug)
		au, _ := s.DB.GetBook(m.AudioSlug)
		if ep == nil || au == nil {
			continue
		}
		out = append(out, matchSuggestionView{
			MatchSuggestionRow: m,
			EPUBBook:           ep,
			AudioBook:          au,
		})
	}
	return out
}

func isSafeBulkMatch(m db.MatchSuggestionRow, epubCount, audioCount map[string]int) bool {
	if m.Status != "pending" {
		return false
	}
	if epubCount[m.EPUBSlug] != 1 || audioCount[m.AudioSlug] != 1 {
		return false
	}
	r := strings.ToLower(m.Reason)
	for _, flag := range []string{"abridged", "dramatized", "full-cast", "multiple candidates", "verify author"} {
		if strings.Contains(r, flag) {
			return false
		}
	}
	return true
}

func (s *Server) handleListMatchSuggestions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := strings.TrimSpace(r.URL.Query().Get("slug"))
	if slug != "" {
		if err := fsutil.ValidateSlug(slug); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	_ = s.DB.PruneStalePendingMatchSuggestions()
	rows, err := s.DB.ListMatchSuggestions("pending", slug)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": s.buildMatchSuggestionViews(rows)})
}

func (s *Server) handleAcceptAllMatchSuggestions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()

	_ = s.DB.PruneStalePendingMatchSuggestions()
	rows, err := s.DB.ListMatchSuggestions("pending", "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	epubCount := make(map[string]int, len(rows))
	audioCount := make(map[string]int, len(rows))
	for _, m := range rows {
		epubCount[m.EPUBSlug]++
		audioCount[m.AudioSlug]++
	}

	merged := 0
	skipped := 0
	for _, m := range rows {
		if !isSafeBulkMatch(m, epubCount, audioCount) {
			skipped++
			continue
		}
		if _, _, err := s.mergeExternalAudioBookLocked(m.EPUBSlug, m.AudioSlug, m.ID, m.Score, m.Reason); err != nil {
			skipped++
			continue
		}
		merged++
	}

	_ = s.DB.PruneStalePendingMatchSuggestions()
	if merged > 0 {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	remRows, _ := s.DB.ListMatchSuggestions("pending", "")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"merged":    merged,
		"skipped":   skipped,
		"remaining": s.buildMatchSuggestionViews(remRows),
	})
}

func (s *Server) hasLocalSourceAudio(slug string) bool {
	if s.Lib == nil || slug == "" {
		return false
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, "source_audio"))
	return err == nil && st.IsDir()
}

func (s *Server) mergeExternalAudioBookLocked(epubSlug, audioSlug, matchID string, score float64, reason string) (string, int, error) {
	if kind := s.hasActiveWorkOnSlug(epubSlug); kind != "" {
		return "", http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, epubSlug)
	}
	if kind := s.hasActiveWorkOnSlug(audioSlug); kind != "" {
		return "", http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, audioSlug)
	}
	if s.hasLocalSourceAudio(epubSlug) {
		return "", http.StatusConflict, fmt.Errorf("book %q already has uploaded audiobook files; revert to AI voice first", epubSlug)
	}
	auBook, _ := s.DB.GetBook(audioSlug)
	auNarrator := ""
	if auBook != nil {
		auNarrator = auBook.Narrator
	}
	if s.Jobs != nil {
		s.Jobs.CancelRepublishTimer(epubSlug)
	}
	if err := s.DB.MergeExternalAudioIntoEPUB(epubSlug, audioSlug, true, matchID, score, reason); err != nil {
		return "", http.StatusConflict, err
	}
	if err := s.Lib.AttachExternalAudioOnDisk(epubSlug, auNarrator); err != nil {
		log.Printf("[libraries] attach external audio on disk for %s: %v", epubSlug, err)
	}
	s.cleanupMergedAudioSidecar(audioSlug)
	return auNarrator, http.StatusOK, nil
}

func (s *Server) respondLinkedBookLocked(w http.ResponseWriter, user auth.User, epubSlug, audioSlug, narrator string, wantSync bool) {
	var alignJob *db.JobRow
	var syncErrMsg string
	if wantSync {
		j, _, syncErr := s.enqueueAlignLocked(epubSlug, alignRequest{Narrator: narrator})
		if syncErr != nil {
			syncErrMsg = syncErr.Error()
		} else {
			alignJob = j
		}
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	detail, _ := s.Lib.GetBookDetail(epubSlug)
	s.prepareBookDetailForUser(user, detail)
	resp := map[string]any{
		"ok":         true,
		"epub_slug":  epubSlug,
		"audio_slug": audioSlug,
		"book":       detail,
	}
	if alignJob != nil {
		resp["job"] = alignJob
	}
	if syncErrMsg != "" {
		resp["sync_error"] = syncErrMsg
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAcceptMatchSuggestion(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing match id"))
		return
	}
	var req struct {
		Sync bool `json:"sync"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()

	m, err := s.DB.GetMatchSuggestion(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if m == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("match suggestion not found"))
		return
	}
	if m.Status != "pending" {
		writeErr(w, http.StatusConflict, fmt.Errorf("match suggestion is already %s", m.Status))
		return
	}
	auNarrator, status, err := s.mergeExternalAudioBookLocked(m.EPUBSlug, m.AudioSlug, m.ID, m.Score, m.Reason)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	s.respondLinkedBookLocked(w, user, m.EPUBSlug, m.AudioSlug, auNarrator, req.Sync)
}

func (s *Server) handleDismissMatchSuggestion(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing match id"))
		return
	}
	m, err := s.DB.GetMatchSuggestion(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if m == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("match suggestion not found"))
		return
	}
	if m.Status != "pending" {
		writeErr(w, http.StatusConflict, fmt.Errorf("match suggestion is already %s", m.Status))
		return
	}
	if err := s.DB.UpdateMatchSuggestionStatus(id, "rejected"); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "rejected"})
}

func (s *Server) handleLinkBook(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		AudioSlug string `json:"audio_slug"`
		EPUBSlug  string `json:"epub_slug"`
		Sync      bool   `json:"sync"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	epubSlug := ""
	audioSlug := ""
	if strings.TrimSpace(req.AudioSlug) != "" {
		epubSlug = slug
		audioSlug = strings.TrimSpace(req.AudioSlug)
	} else if strings.TrimSpace(req.EPUBSlug) != "" {
		epubSlug = strings.TrimSpace(req.EPUBSlug)
		audioSlug = slug
	} else {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("provide audio_slug or epub_slug"))
		return
	}
	if err := fsutil.ValidateSlug(epubSlug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := fsutil.ValidateSlug(audioSlug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	s.importMu.Lock()
	defer s.importMu.Unlock()

	auNarrator, status, err := s.mergeExternalAudioBookLocked(epubSlug, audioSlug, "", 1.0, "Manually linked by admin")
	if err != nil {
		writeErr(w, status, err)
		return
	}
	s.respondLinkedBookLocked(w, user, epubSlug, audioSlug, auNarrator, req.Sync)
}

func (s *Server) handleUnlinkBook(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	s.importMu.Lock()
	defer s.importMu.Unlock()

	if kind := s.hasActiveWorkOnSlug(slug); kind != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, slug))
		return
	}
	epubBook, err := s.DB.GetBook(slug)
	if err != nil || epubBook == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book %q not found", slug))
		return
	}
	if !epubBook.HasEPUB {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("book %q is not a paired EPUB book", slug))
		return
	}
	tracks, err := s.DB.ListBookAudioTracks(slug)
	if err != nil || len(tracks) == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("book %q has no linked external audiobook to unlink", slug))
		return
	}
	var audioSrc, epubSrc *db.BookSourceRow
	if srcs, sErr := s.DB.ListBookSourcesForBook(slug); sErr == nil {
		for i := range srcs {
			switch srcs[i].MediaKind {
			case "audiobook":
				if audioSrc == nil {
					audioSrc = &srcs[i]
				}
			case "epub":
				if epubSrc == nil {
					epubSrc = &srcs[i]
				}
			}
		}
	}

	var audioRow db.BookRow
	newAudioSlug := ""
	if s.Scanner != nil {
		newAudioSlug = s.Scanner.AllocateStandaloneAudioSlug(slug, epubBook.Title, epubBook.Author)
		audioRow = s.Scanner.ProbeStandaloneAudiobookRow(r.Context(), newAudioSlug, tracks, audioSrc, *epubBook)
	} else {
		chaptersMeta, totalDur := scanner.BuildChapterMetaFromTracks(tracks)
		newAudioSlug = slug + "-audiobook"
		audioCover := ""
		if strings.HasPrefix(epubBook.CoverPath, "@cache/") {
			audioCover = epubBook.CoverPath
		}
		audioRow = db.BookRow{
			Slug:             newAudioSlug,
			Title:            epubBook.Title,
			Author:           epubBook.Author,
			Narrator:         epubBook.Narrator,
			AudioSource:      "imported",
			Origin:           "external",
			CoverPath:        audioCover,
			HasEPUB:          false,
			EpubExtracted:    false,
			HasAlignment:     len(chaptersMeta) > 0,
			ChapterCount:     len(chaptersMeta),
			RenderedChapters: len(chaptersMeta),
			TotalDurationMS:  totalDur,
			ChaptersMeta:     chaptersMeta,
			Tags:             epubBook.Tags,
		}
	}

	if err := s.DB.UnlinkExternalAudioFromEPUB(slug, newAudioSlug, audioRow, ""); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err := s.Lib.ClearExternalAlignmentOnDisk(slug); err != nil {
		log.Printf("[libraries] clear external alignment on %s: %v", slug, err)
	}
	if s.Scanner != nil && s.Scanner.ShouldClearBorrowedEPUBSeries(epubBook, epubSrc, audioRow.Series) {
		if err := s.Lib.ClearBorrowedSeriesOnDisk(slug, audioRow.Series); err != nil {
			log.Printf("[libraries] clear borrowed series on disk for %s: %v", slug, err)
		}
		if err := s.DB.ClearBookScanSeries(slug); err != nil {
			log.Printf("[libraries] clear borrowed scan series in DB for %s: %v", slug, err)
		}
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	detail, _ := s.Lib.GetBookDetail(slug)
	s.prepareBookDetailForUser(user, detail)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"epub_slug":  slug,
		"audio_slug": newAudioSlug,
		"book":       detail,
	})
}
