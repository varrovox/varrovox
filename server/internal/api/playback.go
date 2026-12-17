package api

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

func coverCacheVersion(coverPath, updatedAt string) string {
	updated := strings.TrimSpace(updatedAt)
	norm := strings.ReplaceAll(strings.TrimSpace(coverPath), "\\", "/")
	base := path.Base(norm)
	if norm == "" || base == "." || base == "/" || base == ".." {
		base = ""
	}
	if updated != "" && base != "" {
		return updated + "|" + base
	}
	if updated != "" {
		return updated
	}
	return base
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil || row.CoverPath == "" {
		http.NotFound(w, r)
		return
	}
	coverFile, err := s.Lib.ResolveCoverPath(slug, row.CoverPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(coverFile)
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	etagSum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", row.CoverPath, st.Size(), st.ModTime().UnixNano())))
	w.Header().Set("ETag", `"`+hex.EncodeToString(etagSum[:8])+`"`)
	v := r.URL.Query().Get("v")
	if v != "" && row.UpdatedAt != "" && v == coverCacheVersion(row.CoverPath, row.UpdatedAt) {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	serveSafeCoverFile(w, r, coverFile)
}

func (s *Server) handleSegmentedEPUB(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	epubPath, err := s.Lib.EnsureSegmentedEPUB(slug)
	if err != nil {
		writeSafeErr(w, http.StatusNotFound, user, err, "EPUB file not available")
		return
	}
	w.Header().Set("Content-Type", "application/epub+zip")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, epubPath)
}

func (s *Server) handleEPUBManifest(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	manifest, err := s.Lib.BuildEPUBManifest(slug)
	if err != nil {
		writeSafeErr(w, http.StatusNotFound, user, err, "EPUB manifest not available")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSONCompressed(w, r, http.StatusOK, manifest)
}

func (s *Server) handleEPUBFile(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	entryPath := r.URL.Query().Get("path")
	data, version, err := s.Lib.ReadEPUBEntry(slug, entryPath)
	if err != nil {
		if errors.Is(err, library.ErrInvalidEPUBPath) {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		writeSafeErr(w, http.StatusNotFound, user, err, "EPUB entry not found")
		return
	}
	// Raw EPUB entries are fetched by foliate-js as bytes/text and wrapped in blob: URLs.
	// Force octet-stream + sandbox CSP so direct browser navigation can never run EPUB script
	// or access origin cookies.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if v := r.URL.Query().Get("v"); v != "" && v == version {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	if isCompressibleEPUBEntry(entryPath) {
		writeMaybeGzip(w, r, http.StatusOK, data)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleGetSegments(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "segments.json"))
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("segments.json not found"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	writeMaybeGzip(w, r, http.StatusOK, raw)
}

func (s *Server) handleGetAlignment(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out", "alignment.json"))
	if err != nil {
		// Only synthesize track-level external alignment for audio-only external books (never for unaligned paired EPUBs).
		if row, _ := s.DB.GetBook(slug); row == nil || !row.HasEPUB {
			if extAl, extErr := s.Lib.BuildExternalAlignment(slug); extErr == nil && extAl != nil {
				if encoded, mErr := json.Marshal(extAl); mErr == nil {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Cache-Control", "no-cache")
					writeMaybeGzip(w, r, http.StatusOK, encoded)
					return
				}
			}
		}
		writeErr(w, http.StatusNotFound, fmt.Errorf("alignment.json not found (render chapters first)"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	writeMaybeGzip(w, r, http.StatusOK, raw)
}

func (s *Server) handleServeAudio(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	file := r.PathValue("file")
	if err := fsutil.ValidateSlug(file); err != nil {
		http.NotFound(w, r)
		return
	}
	dir, err := s.Lib.BookDir(slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(dir, "out", "audio", file)
	serveName := file
	f, err := os.Open(p)
	if err != nil {
		// Fall back to zero-copy external audio track verified inside an enabled library root
		track, tErr := s.DB.GetBookAudioTrackByFile(slug, file)
		if tErr != nil || track == nil {
			http.NotFound(w, r)
			return
		}
		allowed, cErr := s.Lib.IsPathInsideEnabledRoot(track.SourcePath)
		if cErr != nil || !allowed {
			http.NotFound(w, r)
			return
		}
		servePath := track.SourcePath
		serveName = track.TrackID + track.Ext
		wantCompat := strings.EqualFold(r.URL.Query().Get("compat"), "aac") && fsutil.AllowsCompatAAC(track.Ext)
		if track.NeedsTranscode || wantCompat {
			aacPath, trErr := s.Transcode.EnsureAAC(r.Context(), track.SourcePath, track.FastFingerprint, track.BitRate, track.Channels)
			if trErr != nil {
				if errors.Is(trErr, library.ErrTranscodeBusy) {
					w.Header().Set("Retry-After", "5")
					writeErr(w, http.StatusServiceUnavailable, trErr)
					return
				}
				log.Printf("[api] audio transcode failed for %s/%s: %v", slug, file, trErr)
				writeErr(w, http.StatusInternalServerError, fmt.Errorf("audio transcode failed"))
				return
			}
			servePath = aacPath
			serveName = track.TrackID + ".m4a"
		}
		f, err = os.Open(servePath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	switch strings.ToLower(filepath.Ext(serveName)) {
	case ".m4a", ".m4b", ".mp4":
		w.Header().Set("Content-Type", "audio/mp4")
	case ".aac":
		w.Header().Set("Content-Type", "audio/aac")
	case ".mp3":
		w.Header().Set("Content-Type", "audio/mpeg")
	case ".opus", ".ogg", ".oga":
		w.Header().Set("Content-Type", "audio/ogg")
	case ".flac":
		w.Header().Set("Content-Type", "audio/flac")
	case ".wav":
		w.Header().Set("Content-Type", "audio/wav")
	}
	http.ServeContent(w, r, serveName, st.ModTime(), f)
}

func (s *Server) handleGetProgress(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	p, err := s.DB.GetProgress(user.ID, slug)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to load progress")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"progress": p})
}

func (s *Server) handlePutProgress(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	var req struct {
		ChapterFile string `json:"chapter_file"`
		SentenceID  string `json:"sentence_id"`
		PositionMS  int64  `json:"position_ms"`
		Finished    bool   `json:"finished"`
		FinishedAt  string `json:"finished_at"`
		UpdatedAt   string `json:"updated_at"`
		OnlyIfNewer bool   `json:"only_if_newer"`
		ClientID    string `json:"client_id"`
		Mode        string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	finishedAt := strings.TrimSpace(req.FinishedAt)
	if finishedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, finishedAt)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid finished_at timestamp (expected RFC3339)"))
			return
		}
		finishedAt = parsed.UTC().Format(time.RFC3339Nano)
	}
	if req.Finished && finishedAt == "" {
		finishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	updatedAt := strings.TrimSpace(req.UpdatedAt)
	var clientUpdatedTime time.Time
	if updatedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, updatedAt)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid updated_at timestamp (expected RFC3339)"))
			return
		}
		clientUpdatedTime = parsed.UTC()
		updatedAt = clientUpdatedTime.Format(time.RFC3339Nano)
	} else if req.OnlyIfNewer {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("updated_at is required when only_if_newer is true"))
		return
	}
	clientID := textnorm.TruncateRunes(strings.TrimSpace(req.ClientID), 128)
	req.ClientID = clientID
	p := db.ProgressRow{
		UserID:      user.ID,
		BookSlug:    slug,
		ChapterFile: textnorm.TruncateRunes(strings.TrimSpace(req.ChapterFile), 512),
		SentenceID:  textnorm.TruncateRunes(strings.TrimSpace(req.SentenceID), 512),
		PositionMS:  req.PositionMS,
		Device:      "varrovox",
		FinishedAt:  finishedAt,
		UpdatedAt:   updatedAt,
	}
	book, _ := s.DB.GetBook(slug)
	if book != nil {
		if p.FinishedAt != "" {
			if p.ChapterFile == "" && len(book.ChaptersMeta) > 0 {
				last := book.ChaptersMeta[len(book.ChaptersMeta)-1]
				p.ChapterFile = last.File
				p.PositionMS = last.DurationMS
			}
			p.Percentage = 1.0
		} else {
			p.Percentage = db.ComputeChapterPercentage(book, p.ChapterFile, p.PositionMS)
		}
	} else if p.FinishedAt != "" {
		p.Percentage = 1.0
	}
	explicitMode := strings.ToLower(strings.TrimSpace(req.Mode))
	recordActivity := func(saved *db.ProgressRow) {
		if saved == nil {
			return
		}
		if saved.FinishedAt != "" {
			s.clearLiveActivity(user.ID, slug)
			return
		}
		if !clientUpdatedTime.IsZero() && time.Now().UTC().Sub(clientUpdatedTime) > s.liveActivityWindow() {
			return
		}
		mode := "reading"
		if explicitMode == "listening" || explicitMode == "reading" {
			mode = explicitMode
		} else if book != nil && (!book.HasEPUB || book.IsLegacy) {
			mode = "listening"
		}
		s.recordLiveActivity(user.ID, slug, saved.ChapterFile, saved.PositionMS, saved.Percentage, saved.Device, mode)
	}
	if req.OnlyIfNewer {
		updated, cur, err := s.DB.UpsertProgressIfNewer(p)
		if err != nil {
			writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to save progress")
			return
		}
		if updated && cur != nil {
			if s.Hub != nil {
				s.Hub.Publish("progress_updated", map[string]any{
					"user_id":   user.ID,
					"slug":      slug,
					"client_id": req.ClientID,
					"progress":  cur,
				})
			}
			recordActivity(cur)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"skipped":  !updated,
			"progress": cur,
		})
		return
	}
	if err := s.DB.UpsertProgress(p); err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to save progress")
		return
	}
	cur, _ := s.DB.GetProgress(user.ID, slug)
	if cur != nil {
		if s.Hub != nil {
			s.Hub.Publish("progress_updated", map[string]any{
				"user_id":   user.ID,
				"slug":      slug,
				"client_id": req.ClientID,
				"progress":  cur,
			})
		}
		recordActivity(cur)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "progress": cur})
}

func (s *Server) handleDeleteProgress(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	if err := s.DB.DeleteProgress(user.ID, slug); err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to delete progress")
		return
	}
	if s.Hub != nil {
		s.Hub.Publish("progress_updated", map[string]any{
			"user_id":   user.ID,
			"slug":      slug,
			"client_id": strings.TrimSpace(r.URL.Query().Get("client_id")),
			"progress":  nil,
			"reset":     true,
		})
	}
	s.clearLiveActivity(user.ID, slug)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "progress": nil})
}

func (s *Server) handleListAnnotations(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	items, err := s.DB.ListAnnotations(slug, user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to list annotations")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"annotations": items})
}

const (
	maxAnnotationQuoteRunes = 4000
	maxAnnotationNoteRunes  = 4000
	maxAnnotationIDRunes    = 512
	maxAnnotationColorRunes = 32
	maxAnnotationsPerBook   = 2000
)

func (s *Server) handleCreateAnnotation(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	var req struct {
		Kind        string `json:"kind"`
		ChapterFile string `json:"chapter_file"`
		SentenceID  string `json:"sentence_id"`
		QuoteText   string `json:"quote_text"`
		Note        string `json:"note"`
		Color       string `json:"color"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Kind != "highlight" && req.Kind != "bookmark" && req.Kind != "pronunciation_flag" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid annotation kind %q", req.Kind))
		return
	}
	if req.Kind == "pronunciation_flag" {
		if bookRow, err := s.DB.GetBook(slug); err == nil && bookRow != nil && (bookRow.AudioSource == "imported" || !bookRow.HasEPUB || bookRow.IsLegacy) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("pronunciation flags are only supported for AI-narrated books"))
			return
		}
	}
	sentID := strings.TrimSpace(req.SentenceID)
	if sentID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("sentence_id is required"))
		return
	}
	if !user.IsAdmin {
		if cnt, cErr := s.DB.CountAnnotationsForUserBook(slug, user.ID); cErr == nil && cnt >= maxAnnotationsPerBook {
			writeErr(w, http.StatusTooManyRequests, fmt.Errorf("annotation limit reached for this book"))
			return
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	color := textnorm.TruncateRunes(strings.TrimSpace(req.Color), maxAnnotationColorRunes)
	if color == "" {
		color = "amber"
	}
	row := db.AnnotationRow{
		ID:          uuid.NewString(),
		UserID:      user.ID,
		BookSlug:    slug,
		Kind:        req.Kind,
		ChapterFile: textnorm.TruncateRunes(strings.TrimSpace(req.ChapterFile), maxAnnotationIDRunes),
		SentenceID:  textnorm.TruncateRunes(sentID, maxAnnotationIDRunes),
		QuoteText:   textnorm.TruncateRunes(req.QuoteText, maxAnnotationQuoteRunes),
		Note:        textnorm.TruncateRunes(req.Note, maxAnnotationNoteRunes),
		Color:       color,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.DB.CreateAnnotation(row); err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to create annotation")
		return
	}
	if row.Kind == "pronunciation_flag" && s.Hub != nil {
		s.Hub.Publish("flags_updated", map[string]any{"slug": slug})
	}
	writeJSON(w, http.StatusCreated, row)
}

func (s *Server) handleUpdateAnnotation(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Note     *string `json:"note"`
		Color    *string `json:"color"`
		Resolved *bool   `json:"resolved"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Note != nil {
		trimmed := textnorm.TruncateRunes(*req.Note, maxAnnotationNoteRunes)
		req.Note = &trimmed
	}
	if req.Color != nil {
		trimmed := textnorm.TruncateRunes(strings.TrimSpace(*req.Color), maxAnnotationColorRunes)
		req.Color = &trimmed
	}
	updated, err := s.DB.UpdateAnnotation(slug, id, user.ID, user.IsAdmin, req.Note, req.Color, req.Resolved)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to update annotation")
		return
	}
	if updated == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("annotation not found"))
		return
	}
	if updated.Kind == "pronunciation_flag" && s.Hub != nil {
		s.Hub.Publish("flags_updated", map[string]any{"slug": slug})
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteAnnotation(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	deletedKind, err := s.DB.DeleteAnnotation(slug, r.PathValue("id"), user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to delete annotation")
		return
	}
	if deletedKind == "pronunciation_flag" && s.Hub != nil {
		s.Hub.Publish("flags_updated", map[string]any{"slug": slug})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleExportAnnotationsMD(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user, ok := s.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	detail, err := s.Lib.GetBookDetail(slug)
	if err != nil {
		writeSafeErr(w, http.StatusNotFound, user, err, "book not found")
		return
	}
	items, err := s.DB.ListAnnotations(slug, user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to list annotations")
		return
	}
	chTitle := map[string]string{}
	for _, ch := range detail.Chapters {
		chTitle[ch.File] = ch.Title
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — Highlights & Notes\n\n", detail.Summary.Title)
	if detail.Summary.Author != "" {
		fmt.Fprintf(&b, "*by %s*\n\n", detail.Summary.Author)
	}
	for _, kind := range []struct {
		key   string
		title string
	}{
		{"highlight", "Highlights"},
		{"bookmark", "Audio Bookmarks"},
		{"pronunciation_flag", "Pronunciation Flags"},
	} {
		var group []db.AnnotationRow
		for _, it := range items {
			if it.Kind == kind.key {
				group = append(group, it)
			}
		}
		if len(group) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s\n\n", kind.title)
		for _, it := range group {
			loc := chTitle[it.ChapterFile]
			if loc == "" {
				loc = it.ChapterFile
			}
			status := ""
			if it.Kind == "pronunciation_flag" {
				if it.Resolved {
					status = " *(resolved)*"
				} else {
					status = " *(open)*"
				}
			}
			fmt.Fprintf(&b, "- **%s** (`%s`)%s\n", loc, it.SentenceID, status)
			if it.QuoteText != "" {
				fmt.Fprintf(&b, "  > %s\n", strings.ReplaceAll(it.QuoteText, "\n", "\n  > "))
			}
			if it.Note != "" {
				fmt.Fprintf(&b, "  \n  %s\n", it.Note)
			}
			b.WriteString("\n")
		}
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": slug + "-notes.md"}))
	_, _ = w.Write([]byte(b.String()))
}
