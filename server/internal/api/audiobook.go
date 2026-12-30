package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
)

const (
	uploadSessionTTL    = 24 * time.Hour
	maxUploadSessionCnt = 64
)

var uploadSessionIDRe = regexp.MustCompile(`^sess-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var claimedSessionDirRe = regexp.MustCompile(`^claimed-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func uploadSessionLastMod(dir string) time.Time {
	var newest time.Time
	if st, err := os.Stat(dir); err == nil {
		newest = st.ModTime()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return newest
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

// pruneStaleUploadSessions deletes abandoned sess-* chunk upload folders older than maxAge
// and returns the count of remaining active upload sessions.
func pruneStaleUploadSessions(uploadsRoot string, maxAge time.Duration) int {
	entries, err := os.ReadDir(uploadsRoot)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	active := 0
	for _, e := range entries {
		if !e.IsDir() {
			if strings.HasPrefix(e.Name(), "upload-") {
				if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
					_ = os.Remove(filepath.Join(uploadsRoot, e.Name()))
				}
			}
			continue
		}
		if !uploadSessionIDRe.MatchString(e.Name()) && !claimedSessionDirRe.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(uploadsRoot, e.Name())
		lastMod := uploadSessionLastMod(dir)
		if !lastMod.IsZero() && lastMod.Before(cutoff) {
			_ = os.RemoveAll(dir)
			continue
		}
		if uploadSessionIDRe.MatchString(e.Name()) {
			active++
		}
	}
	return active
}

func (s *Server) uploadSessionDir(id string) (string, error) {
	if !uploadSessionIDRe.MatchString(id) {
		return "", fmt.Errorf("invalid upload_id %q", id)
	}
	return filepath.Join(s.Cfg.CacheDir, "uploads", id), nil
}

func sanitizeUploadFilename(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00/\\") {
		return "", fmt.Errorf("invalid filename %q", raw)
	}
	base := filepath.Base(raw)
	if base == "" || base == "." || base == ".." || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "-") {
		return "", fmt.Errorf("invalid filename %q", raw)
	}
	ext := strings.ToLower(filepath.Ext(base))
	if !fsutil.IsUploadEbookExt(base) && !fsutil.IsAudioExt(base) && !fsutil.IsCoverExt(base) {
		return "", fmt.Errorf("unsupported file type %q", ext)
	}
	return base, nil
}

func dirTotalBytes(dir string) int64 {
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !info.IsDir() {
			total += info.Size()
		}
	}
	return total
}

func scanUploadSession(dir string) (epubs []string, audios []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if fsutil.IsUploadEbookExt(e.Name()) {
			epubs = append(epubs, full)
		} else if fsutil.IsAudioExt(e.Name()) {
			audios = append(audios, full)
		}
	}
	sort.Slice(epubs, func(i, j int) bool {
		ri, rj := fsutil.EbookFormatRank(epubs[i]), fsutil.EbookFormatRank(epubs[j])
		if ri != rj {
			return ri < rj
		}
		return epubs[i] < epubs[j]
	})
	sort.Strings(audios)
	return epubs, audios, nil
}

func (s *Server) handleUploadInit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	uploadsRoot := filepath.Join(s.Cfg.CacheDir, "uploads")
	if active := pruneStaleUploadSessions(uploadsRoot, uploadSessionTTL); active >= maxUploadSessionCnt {
		writeErr(w, http.StatusTooManyRequests, fmt.Errorf("too many active upload sessions; finish or delete pending uploads first"))
		return
	}
	id := "sess-" + uuid.NewString()
	dir, err := s.uploadSessionDir(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"upload_id":       id,
		"max_chunk_bytes": maxChunkBytes,
	})
}

func (s *Server) uploadSessionLock(id string) *sync.Mutex {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	if s.uploadLocks == nil {
		s.uploadLocks = map[string]*sync.Mutex{}
	}
	mu, ok := s.uploadLocks[id]
	if !ok {
		mu = &sync.Mutex{}
		s.uploadLocks[id] = mu
	}
	return mu
}

func (s *Server) deleteUploadSessionLock(id string) {
	s.uploadMu.Lock()
	delete(s.uploadLocks, id)
	s.uploadMu.Unlock()
}

// claimUploadSession atomically transfers an upload session directory to a unique claimed-* path
// so concurrent finalization calls cannot enqueue duplicate jobs racing on cleanup_dir.
func (s *Server) claimUploadSession(id string) (string, error) {
	dir, err := s.uploadSessionDir(id)
	if err != nil {
		return "", err
	}
	if st, sErr := os.Stat(dir); sErr != nil || !st.IsDir() {
		return "", os.ErrNotExist
	}
	sessMu := s.uploadSessionLock(id)
	sessMu.Lock()
	defer func() {
		sessMu.Unlock()
		s.deleteUploadSessionLock(id)
	}()
	if st, sErr := os.Stat(dir); sErr != nil || !st.IsDir() {
		return "", os.ErrNotExist
	}
	claimedDir := filepath.Join(filepath.Dir(dir), "claimed-"+strings.TrimPrefix(id, "sess-"))
	if err := os.Rename(dir, claimedDir); err != nil {
		return "", err
	}
	return claimedDir, nil
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	dir, err := s.uploadSessionDir(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// Check existence before allocating a per-session lock entry so probes cannot grow uploadLocks.
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("upload session not found"))
		return
	}

	sessMu := s.uploadSessionLock(id)
	sessMu.Lock()
	defer sessMu.Unlock()

	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("upload session not found"))
		return
	}

	safeName, err := sanitizeUploadFilename(r.URL.Query().Get("filename"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var offset int64
	if rawOff := strings.TrimSpace(r.URL.Query().Get("offset")); rawOff != "" {
		parsed, err := strconv.ParseInt(rawOff, 10, 64)
		if err != nil || parsed < 0 || parsed > maxSessionBytes {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid chunk offset"))
			return
		}
		offset = parsed
	}

	dstPath := filepath.Join(dir, safeName)
	curTotal := dirTotalBytes(dir)
	var oldFileSize int64
	if st, err := os.Stat(dstPath); err == nil && !st.IsDir() {
		oldFileSize = st.Size()
	}
	baseOther := curTotal - oldFileSize
	if baseOther < 0 {
		baseOther = 0
	}
	if baseOther+offset > maxSessionBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("upload session exceeds maximum size"))
		return
	}
	maxRemaining := maxSessionBytes - (baseOther + offset)
	if r.ContentLength > 0 && r.ContentLength > maxRemaining {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("upload session exceeds maximum size"))
		return
	}

	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(dstPath, flags, 0o644)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			_ = f.Close()
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	written, copyErr := io.Copy(f, io.LimitReader(r.Body, maxRemaining+1))
	closeErr := f.Close()
	if written > maxRemaining {
		_ = os.Truncate(dstPath, oldFileSize)
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("upload session exceeds maximum size"))
		return
	}
	if copyErr != nil {
		status := http.StatusInternalServerError
		var tooLarge *http.MaxBytesError
		if errors.As(copyErr, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, fmt.Errorf("write upload chunk: %w", copyErr))
		return
	}
	if closeErr != nil {
		writeErr(w, http.StatusInternalServerError, closeErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"filename": safeName,
		"offset":   offset,
		"written":  written,
	})
}

func (s *Server) handleUploadDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	dir, err := s.uploadSessionDir(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sessMu := s.uploadSessionLock(id)
	sessMu.Lock()
	_ = os.RemoveAll(dir)
	sessMu.Unlock()
	s.uploadMu.Lock()
	delete(s.uploadLocks, id)
	s.uploadMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func inferSourceTitle(explicitTitle, sourceTitle string, epubs, audios []string) string {
	if t := strings.TrimSpace(explicitTitle); t != "" {
		return t
	}
	if t := strings.TrimSpace(sourceTitle); t != "" {
		return t
	}
	stripExt := func(p string) string {
		base := filepath.Base(p)
		return strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base)))
	}
	if len(epubs) > 0 {
		if t := stripExt(epubs[0]); t != "" {
			return t
		}
	}
	if len(audios) == 1 {
		return stripExt(audios[0])
	}
	if len(audios) > 1 {
		first := stripExt(audios[0])
		if first != "" {
			return fmt.Sprintf("%s (+%d files)", first, len(audios)-1)
		}
		return fmt.Sprintf("%d audio files", len(audios))
	}
	return ""
}

// handleImportAudio finalizes a chunked upload session into either:
//   - a standalone audio-only book (`import_audio` job) when only audio files were uploaded
//   - a paired synced book (`align` job) when both an `.epub` and audio files were uploaded
//   - a regular EPUB extract (`extract` job) when only an `.epub` was uploaded
func (s *Server) handleImportAudio(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		UploadID    string `json:"upload_id"`
		Slug        string `json:"slug"`
		Title       string `json:"title"`
		SourceTitle string `json:"source_title"`
		Author      string `json:"author"`
		Narrator    string `json:"narrator"`
		Force       bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Slug != "" {
		if err := fsutil.ValidateSlug(req.Slug); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if existing, err := s.DB.GetBook(req.Slug); err == nil && existing != nil && existing.Origin == "external" {
			writeErr(w, http.StatusConflict, fmt.Errorf("slug %q belongs to an external library book; choose another slug", req.Slug))
			return
		}
	}
	uploadID := strings.TrimSpace(req.UploadID)
	if _, err := s.uploadSessionDir(uploadID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dir, err := s.claimUploadSession(uploadID)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("upload session not found"))
		return
	}
	epubs, audios, err := scanUploadSession(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		writeErr(w, http.StatusNotFound, fmt.Errorf("upload session not found"))
		return
	}
	if len(epubs) == 0 && len(audios) == 0 {
		_ = os.RemoveAll(dir)
		writeErr(w, http.StatusBadRequest, fmt.Errorf("no supported EPUB or audio files found in upload session"))
		return
	}
	srcTitle := inferSourceTitle(req.Title, req.SourceTitle, epubs, audios)

	if len(epubs) > 0 && len(audios) > 0 {
		params := map[string]any{
			"epub":        epubs[0],
			"audio":       []string{dir},
			"slug":        req.Slug,
			"narrator":    strings.TrimSpace(req.Narrator),
			"force":       req.Force,
			"cleanup_dir": dir,
		}
		if srcTitle != "" {
			params["source_title"] = srcTitle
		}
		job, err := s.Jobs.Enqueue(req.Slug, model.JobKindAlign, params)
		if err != nil {
			_ = os.RemoveAll(dir)
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusAccepted, job)
		return
	}

	if len(audios) > 0 {
		params := map[string]any{
			"audio":       []string{dir},
			"slug":        req.Slug,
			"title":       strings.TrimSpace(req.Title),
			"author":      strings.TrimSpace(req.Author),
			"narrator":    strings.TrimSpace(req.Narrator),
			"force":       req.Force,
			"cleanup_dir": dir,
		}
		if srcTitle != "" {
			params["source_title"] = srcTitle
		}
		job, err := s.Jobs.Enqueue(req.Slug, model.JobKindImportAudio, params)
		if err != nil {
			_ = os.RemoveAll(dir)
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusAccepted, job)
		return
	}

	params := map[string]any{
		"epub":        epubs[0],
		"slug":        req.Slug,
		"force":       req.Force,
		"cleanup_dir": dir,
	}
	if srcTitle != "" {
		params["source_title"] = srcTitle
	}
	job, err := s.Jobs.Enqueue(req.Slug, model.JobKindExtract, params)
	if err != nil {
		_ = os.RemoveAll(dir)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

// handleStartAlign pairs an uploaded audiobook onto an existing EPUB book OR attaches an uploaded EPUB
// onto an existing audio-only book, enqueueing a background `align` job.
func (s *Server) handleStartAlign(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req alignRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	s.importMu.Lock()
	defer s.importMu.Unlock()

	job, status, err := s.enqueueAlignLocked(slug, req)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

type alignRequest struct {
	UploadID string `json:"upload_id"`
	Narrator string `json:"narrator"`
	Force    bool   `json:"force"`
	UseCache *bool  `json:"use_cache"`
}

type bulkAlignRequest struct {
	Slugs    []string `json:"slugs"`
	AllReady bool     `json:"all_ready"`
	Force    bool     `json:"force"`
	UseCache *bool    `json:"use_cache"`
}

type bulkAlignError struct {
	Slug  string `json:"slug"`
	Error string `json:"error"`
}

func (s *Server) handleBulkAlign(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req bulkAlignRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Slugs) == 0 && !req.AllReady {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("provide slugs or set all_ready=true"))
		return
	}

	var targets []string
	seen := make(map[string]bool)
	if len(req.Slugs) > 0 {
		for _, raw := range req.Slugs {
			sl := strings.TrimSpace(raw)
			if sl == "" {
				continue
			}
			if err := fsutil.ValidateSlug(sl); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid slug %q: %w", sl, err))
				return
			}
			if !seen[sl] {
				seen[sl] = true
				targets = append(targets, sl)
			}
		}
		if len(targets) == 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("no valid slugs provided"))
			return
		}
	}

	s.importMu.Lock()
	defer s.importMu.Unlock()

	if len(targets) == 0 && req.AllReady {
		allBooks, err := s.DB.ListBooks()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, b := range allBooks {
			if model.IsBookReadyToSync(b) && !seen[b.Slug] {
				seen[b.Slug] = true
				targets = append(targets, b.Slug)
			}
		}
	}

	queuedJobs := make([]db.JobRow, 0, len(targets))
	errList := make([]bulkAlignError, 0)
	alreadyActive := 0
	alreadySynced := 0
	skipped := 0

	for _, sl := range targets {
		b, err := s.DB.GetBook(sl)
		if err != nil {
			errList = append(errList, bulkAlignError{Slug: sl, Error: err.Error()})
			continue
		}
		if b == nil || b.Missing || b.Hidden {
			skipped++
			continue
		}
		if !req.Force && b.HasAlignment {
			alreadySynced++
			continue
		}
		hasAlignableAudio := b.HasExternalAudio || s.hasLocalSourceAudio(sl) || (req.Force && b.AudioSource == "imported")
		if !b.HasEPUB || !hasAlignableAudio {
			skipped++
			continue
		}
		if kind := s.hasActiveWorkOnSlug(sl); kind != "" {
			alreadyActive++
			continue
		}
		job, _, enqErr := s.enqueueAlignLocked(sl, alignRequest{
			Force:    req.Force,
			UseCache: req.UseCache,
		})
		if enqErr != nil {
			errList = append(errList, bulkAlignError{Slug: sl, Error: enqErr.Error()})
			continue
		}
		if job != nil {
			queuedJobs = append(queuedJobs, *job)
		}
	}

	status := http.StatusOK
	if len(queuedJobs) > 0 {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]any{
		"ok":             true,
		"queued":         len(queuedJobs),
		"already_active": alreadyActive,
		"already_synced": alreadySynced,
		"skipped":        skipped,
		"jobs":           queuedJobs,
		"errors":         errList,
	})
}

func (s *Server) resolveVerifiedExternalAudioTracks(slug string) ([]string, []string, int, error) {
	extTracks, tErr := s.DB.ListBookAudioTracks(slug)
	if tErr != nil || len(extTracks) == 0 {
		return nil, nil, http.StatusNotFound, fmt.Errorf("no external audiobook tracks found for %q", slug)
	}
	validPaths := make([]string, 0, len(extTracks))
	trackIDs := make([]string, 0, len(extTracks))
	for _, tr := range extTracks {
		if ok, _ := s.Lib.IsPathInsideEnabledRoot(tr.SourcePath); ok {
			validPaths = append(validPaths, tr.SourcePath)
			trackIDs = append(trackIDs, tr.TrackID)
		}
	}
	if len(validPaths) != len(extTracks) {
		return nil, nil, http.StatusConflict, fmt.Errorf("%d of %d external audiobook track(s) are currently unavailable (volume may be offline)", len(extTracks)-len(validPaths), len(extTracks))
	}
	return validPaths, trackIDs, http.StatusOK, nil
}

func (s *Server) enqueueAlignLocked(slug string, req alignRequest) (*db.JobRow, int, error) {
	if kind := s.hasActiveWorkOnSlug(slug); kind != "" {
		return nil, http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, slug)
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		row, err = s.Lib.SyncBook(slug)
		if err != nil || row == nil {
			return nil, http.StatusNotFound, fmt.Errorf("book %q not found", slug)
		}
	}

	params := map[string]any{
		"book":     slug,
		"narrator": strings.TrimSpace(req.Narrator),
		"force":    req.Force,
	}
	if req.UseCache != nil {
		params["use_cache"] = *req.UseCache
	}

	var claimedDir string
	defer func() {
		if claimedDir != "" {
			_ = os.RemoveAll(claimedDir)
		}
	}()

	if uploadID := strings.TrimSpace(req.UploadID); uploadID != "" {
		if _, err := s.uploadSessionDir(uploadID); err != nil {
			return nil, http.StatusBadRequest, err
		}
		dir, err := s.claimUploadSession(uploadID)
		if err != nil {
			return nil, http.StatusNotFound, fmt.Errorf("upload session not found")
		}
		claimedDir = dir
		epubs, audios, err := scanUploadSession(dir)
		if err != nil {
			return nil, http.StatusNotFound, fmt.Errorf("upload session not found")
		}
		if len(epubs) == 0 && len(audios) == 0 {
			return nil, http.StatusBadRequest, fmt.Errorf("no supported EPUB or audio files found in upload session")
		}
		if len(epubs) > 0 {
			params["epub"] = epubs[0]
		}
		if len(audios) > 0 {
			params["audio"] = []string{dir}
		}
		params["cleanup_dir"] = dir
	} else {
		bookDir, err := s.Lib.BookDir(slug)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		srcAudioDir := filepath.Join(bookDir, "source_audio")
		outAudioDir := filepath.Join(bookDir, "out", "audio")
		if st, err := os.Stat(srcAudioDir); err == nil && st.IsDir() {
			params["audio"] = []string{srcAudioDir}
		} else if validPaths, trackIDs, status, tErr := s.resolveVerifiedExternalAudioTracks(slug); tErr == nil {
			params["audio"] = validPaths
			params["track_ids"] = trackIDs
			params["zero_copy"] = true
		} else if status == http.StatusConflict {
			return nil, status, tErr
		} else if row.AudioSource == "imported" && row.HasEPUB {
			if entries, err := os.ReadDir(outAudioDir); err == nil && len(entries) > 0 {
				// In-place re-align against existing imported chapter audio (staged safely by pair_and_align)
				params["in_place"] = true
			} else {
				return nil, http.StatusBadRequest, fmt.Errorf("upload an audiobook or EPUB to align")
			}
		} else {
			return nil, http.StatusBadRequest, fmt.Errorf("upload an audiobook or EPUB to align")
		}
	}

	// If aligning onto an unextracted external ebook, supply its resolved mount path directly (without copying original.epub).
	if row.HasEPUB && !row.EpubExtracted {
		if _, hasEPUBUpload := params["epub"]; !hasEPUBUpload {
			epubPath, epErr := s.Lib.ResolveSourceEbook(slug)
			if epErr != nil || epubPath == "" {
				return nil, http.StatusNotFound, fmt.Errorf("external ebook source unavailable")
			}
			params["epub"] = epubPath
			params["slug"] = slug
			params["copy_epub"] = false
			delete(params, "book")
		}
	}
	// If pairing an uploaded EPUB onto an external audio-only book (no books/<slug>/book.toml yet), supply its tracks + slug directly (zero-copy).
	if !row.HasEPUB && row.Origin == "external" {
		if _, hasAudio := params["audio"]; !hasAudio {
			validPaths, trackIDs, status, tErr := s.resolveVerifiedExternalAudioTracks(slug)
			if tErr != nil {
				return nil, status, tErr
			}
			params["audio"] = validPaths
			params["track_ids"] = trackIDs
			params["zero_copy"] = true
			params["slug"] = slug
			delete(params, "book")
		}
	}

	if !row.HasEPUB {
		if _, hasEPUBUpload := params["epub"]; !hasEPUBUpload {
			return nil, http.StatusBadRequest, fmt.Errorf("this is an audio-only book; upload a matching ebook file (%s) to align it", fsutil.SupportedUploadEbookHint)
		}
	} else {
		_, hasAudioUpload := params["audio"]
		_, inPlace := params["in_place"]
		if !hasAudioUpload && !inPlace {
			return nil, http.StatusBadRequest, fmt.Errorf("upload audiobook file(s) to align with this EPUB")
		}
	}

	job, err := s.Jobs.Enqueue(slug, model.JobKindAlign, params)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	claimedDir = ""
	return job, http.StatusAccepted, nil
}

func (s *Server) handleRevertToTTS(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if kind := s.hasActiveWorkOnSlug(slug); kind != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("wait for or cancel the active %s job for this book first", kind))
		return
	}
	if s.Jobs != nil {
		s.Jobs.CancelRepublishTimer(slug)
	}
	detail, err := s.Lib.RevertBookToTTS(slug)
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("book %q not found", slug))
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.prepareBookDetailForUser(user, detail)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}
