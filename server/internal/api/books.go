package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
)

func (s *Server) handleListBooks(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	visible, err := s.visibleBooksForUser(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if inc := strings.TrimSpace(r.URL.Query().Get("include_missing")); user.IsAdmin && (inc == "1" || strings.EqualFold(inc, "true")) {
		if missingBooks, mErr := s.DB.ListMissingBooks(); mErr == nil {
			visible = append(visible, missingBooks...)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": visible})
}

func (s *Server) handleSyncBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if err := s.Lib.SyncAll(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Scanner != nil {
		s.goBackground(func(ctx context.Context) {
			s.Scanner.ScanAll(ctx)
		})
	}
	books, err := s.DB.ListBooksForUser(user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if pending, _ := s.DB.CountPendingBookRequests(); pending > 0 {
		notified := map[string]bool{}
		for _, b := range books {
			if b.Hidden || b.Missing {
				continue
			}
			users, _ := s.DB.FulfillMatchingBookRequests(b.Slug, b.Title, b.Author, b.ISBN, b.Tags, 0, "")
			for _, uid := range users {
				if !notified[uid] {
					notified[uid] = true
					s.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": b.Slug})
				}
			}
		}
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

func (s *Server) handleImportBook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	// 16 MB in memory; larger parts spill to temp files. Total size is capped in Handler.
	// RemoveAll is required explicitly because Server.Handler wraps r via r.WithContext,
	// so net/http's finishRequest sees w.req.MultipartForm == nil.
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, fmt.Errorf("parse upload: %w", err))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	slug := strings.TrimSpace(r.FormValue("slug"))
	if slug != "" {
		if err := fsutil.ValidateSlug(slug); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if existing, err := s.DB.GetBook(slug); err == nil && existing != nil && existing.Origin == "external" {
			writeErr(w, http.StatusConflict, fmt.Errorf("slug %q belongs to an external library book; choose another slug", slug))
			return
		}
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("missing 'file' form field: %w", err))
		return
	}
	defer file.Close()
	if !fsutil.IsUploadEbookExt(hdr.Filename) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported ebook format; accepted formats: %s", fsutil.SupportedUploadEbookHint))
		return
	}

	uploadDir := filepath.Join(s.Cfg.CacheDir, "uploads")
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	dst, err := os.CreateTemp(uploadDir, "upload-*"+ext)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	dstPath := dst.Name()
	written, copyErr := io.Copy(dst, file)
	closeErr := dst.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		status := http.StatusInternalServerError
		var tooLarge *http.MaxBytesError
		if errors.As(copyErr, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, copyErr)
		return
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, closeErr)
		return
	}
	if written == 0 {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusBadRequest, fmt.Errorf("uploaded file is empty"))
		return
	}

	force := r.FormValue("force") == "true"
	params := map[string]any{
		"epub":           dstPath,
		"slug":           slug,
		"force":          force,
		"cleanup_upload": true,
	}
	if srcTitle := strings.TrimSpace(strings.TrimSuffix(filepath.Base(hdr.Filename), filepath.Ext(hdr.Filename))); srcTitle != "" {
		params["source_title"] = srcTitle
	}
	if reqID := strings.TrimSpace(r.FormValue("request_id")); reqID != "" {
		params["request_id"] = reqID
	}
	job, err := s.Jobs.Enqueue(slug, model.JobKindExtract, params)
	if err != nil {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) prepareBookDetailForUser(user auth.User, detail *library.BookDetail) {
	if detail == nil {
		return
	}
	detail.Progress, _ = s.DB.GetProgress(user.ID, detail.Summary.Slug)
	s.enrichBookDetailOrganization(user, detail)
}

func (s *Server) handleGetBook(w http.ResponseWriter, r *http.Request) {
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
	s.prepareBookDetailForUser(user, detail)
	if !user.IsAdmin {
		detail.Config.SourceEPUB = ""
		detail.Sources = nil
		detail.PublishedM4BPath = ""
		if detail.M4BPath != "" {
			detail.M4BPath = filepath.Base(detail.M4BPath)
		}
		if detail.ReadaloudPath != "" {
			detail.ReadaloudPath = filepath.Base(detail.ReadaloudPath)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, detail)
}

func (s *Server) handleDeleteBook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if kind := s.hasActiveWorkOnSlug(slug); kind != "" {
		writeErr(w, http.StatusConflict, fmt.Errorf("wait for active %s job on %s to finish first", kind, slug))
		return
	}
	if s.Jobs != nil {
		s.Jobs.CancelRepublishTimer(slug)
	}
	if err := s.Lib.DeleteBook(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.clearLiveActivity("", slug)
	if s.Scanner != nil {
		s.Scanner.DedupeExternalAgainstManaged()
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePatchBookConfig(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var patch library.BookConfigPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var rawVoice, rawLang string
	var rawSpeed float64
	if patch.Voice != nil {
		rawVoice = *patch.Voice
	}
	if patch.Lang != nil {
		rawLang = *patch.Lang
	}
	if patch.Speed != nil {
		rawSpeed = *patch.Speed
	}
	cleanVoice, cleanLang, err := validateVoiceConfig(rawVoice, rawLang, rawSpeed)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if patch.Voice != nil {
		patch.Voice = &cleanVoice
	}
	if patch.Lang != nil {
		patch.Lang = &cleanLang
	}
	detail, err := s.Lib.UpdateBookConfig(slug, patch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if patch.Title != nil || patch.Author != nil || patch.Year != nil || patch.Subtitle != nil || patch.Genre != nil || patch.Description != nil || patch.Series != nil || patch.SeriesIndex != nil || patch.ClearSeries {
		if s.markPublishedM4BStale(slug) {
			detail.PublishedM4BStale = true
		}
	}
	if patch.Tags != nil || patch.Title != nil || patch.Author != nil {
		if pending, _ := s.DB.CountPendingBookRequests(); pending > 0 {
			b := detail.Summary
			if !b.Hidden && !b.Missing {
				if users, _ := s.DB.FulfillMatchingBookRequests(b.Slug, b.Title, b.Author, b.ISBN, b.Tags, 0, ""); len(users) > 0 {
					for _, uid := range users {
						s.Hub.Publish("requests_updated", map[string]any{"user_id": uid, "slug": b.Slug})
					}
				}
			}
		}
	}
	s.prepareBookDetailForUser(user, detail)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleStartPackage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	bookRow, _ := s.DB.GetBook(slug)
	if bookRow != nil {
		if bookRow.Origin == "external" && !bookRow.EpubExtracted && bookRow.HasEPUB {
			writeErr(w, http.StatusConflict, fmt.Errorf("prepare/extract this external EPUB first via POST /api/books/%s/prepare", slug))
			return
		}
		if bookRow.Origin == "external" && !bookRow.HasEPUB {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("external audio-only books are streamed directly and do not need repackaging"))
			return
		}
	}
	var req struct {
		M4B        *bool `json:"m4b"`
		MP3        bool  `json:"mp3"`
		Readaloud  *bool `json:"readaloud"`
		AutoExport bool  `json:"auto_export"`
		Publish    *bool `json:"publish"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	isZeroCopyExt := bookRow != nil && bookRow.HasExternalAudio
	m4bVal := !isZeroCopyExt
	if req.M4B != nil {
		m4bVal = *req.M4B
	}
	if isZeroCopyExt && (m4bVal || req.MP3) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("zero-copy external audiobooks already exist on disk; build Readaloud EPUB3 instead"))
		return
	}
	raVal := true
	if req.Readaloud != nil {
		raVal = *req.Readaloud
	} else if bookRow != nil && !bookRow.HasEPUB {
		raVal = false
	}
	publishVal := true
	if req.Publish != nil {
		publishVal = *req.Publish
	}
	job, err := s.Jobs.Enqueue(slug, model.JobKindPackage, map[string]any{
		"m4b":         m4bVal,
		"mp3":         req.MP3,
		"readaloud":   raVal,
		"auto_export": req.AutoExport,
		"publish":     publishVal,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleDownloadExport(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.authorizeBook(w, r, slug); !ok {
		return
	}
	format := r.PathValue("format")
	m4bPath, raPath, mp3Dir, err := s.Lib.FindExportPaths(slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	dir, _ := s.Lib.BookDir(slug)
	if format == "mp3" {
		if mp3Dir == "" {
			http.NotFound(w, r)
			return
		}
		entries, err := os.ReadDir(mp3Dir)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		var files []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".mp3") {
				files = append(files, e.Name())
			}
		}
		if len(files) == 0 {
			http.NotFound(w, r)
			return
		}
		sort.Strings(files)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": slug + "-mp3.zip"}))
		zw := zip.NewWriter(w)
		for _, name := range files {
			f, err := os.Open(filepath.Join(mp3Dir, name))
			if err != nil {
				continue
			}
			hdr := &zip.FileHeader{Name: name, Method: zip.Store}
			if st, err := f.Stat(); err == nil {
				hdr.Modified = st.ModTime()
			}
			if fw, err := zw.CreateHeader(hdr); err == nil {
				_, _ = io.Copy(fw, f)
			}
			f.Close()
		}
		_ = zw.Close()
		return
	}
	var target string
	switch format {
	case "m4b":
		target = m4bPath
	case "readaloud":
		target = raPath
	case "original":
		if resolved, rErr := s.Lib.ResolveOriginalEPUB(slug); rErr == nil {
			target = resolved
		} else if resolved, rErr := s.Lib.ResolveSourceEbook(slug); rErr == nil {
			target = resolved
		} else {
			target = filepath.Join(dir, "original.epub")
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown format %q", format))
		return
	}
	if target == "" {
		http.NotFound(w, r)
		return
	}
	if _, err := os.Stat(target); err != nil {
		http.NotFound(w, r)
		return
	}
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(target)})
	if cd == "" {
		cd = mime.FormatMediaType("attachment", map[string]string{"filename": slug + strings.ToLower(filepath.Ext(target))})
	}
	if cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	switch strings.ToLower(filepath.Ext(target)) {
	case ".epub":
		w.Header().Set("Content-Type", "application/epub+zip")
	case ".m4b", ".m4a":
		w.Header().Set("Content-Type", "audio/mp4")
	case ".mp3":
		w.Header().Set("Content-Type", "audio/mpeg")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeFile(w, r, target)
}

func (s *Server) handleExportToDir(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Format string `json:"format"` // m4b | readaloud
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	detail, err := s.Lib.GetBookDetail(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	dir, _ := s.Lib.BookDir(slug)
	var dst string
	switch req.Format {
	case "m4b":
		if detail.M4BPath == "" {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no M4B packaged yet"))
			return
		}
		if detail.PublishedM4B && s.Cfg.ExportM4BDir != "" {
			if ok, _ := fsutil.IsPathInsideDir(s.Cfg.ExportM4BDir, detail.M4BPath); ok {
				dst = detail.M4BPath
				break
			}
		}
		srcRoot := filepath.Join(dir, "out", "m4b")
		if detail.PublishedM4B {
			if matchedRoot := s.Lib.PublishRootForPath(detail.M4BPath); matchedRoot != "" {
				srcRoot = matchedRoot
			} else {
				srcRoot = filepath.Dir(detail.M4BPath)
			}
		}
		dst, err = fsutil.ExportArtifact(detail.M4BPath, srcRoot, s.Cfg.ExportM4BDir)
	case "readaloud":
		if detail.ReadaloudPath == "" {
			writeErr(w, http.StatusNotFound, fmt.Errorf("no Readaloud EPUB packaged yet"))
			return
		}
		dst, err = fsutil.ExportArtifact(detail.ReadaloudPath, filepath.Join(dir, "out", "readaloud"), s.Cfg.ExportReadaloudDir)
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("format must be 'm4b' or 'readaloud'"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"exported_to": dst})
}
