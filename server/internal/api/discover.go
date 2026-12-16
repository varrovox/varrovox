package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const maxRequestJSONBytes = 64 << 10 // 64 KB cap for book request payloads

var safeDiscoverCoverPathRe = regexp.MustCompile(`^/api/discover/cover/(?:ol|gutenberg)/[0-9]{1,12}(?:\?size=[ml])?$`)

func (s *Server) requireDiscover(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	user := auth.FromContext(r.Context())
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book discovery is disabled on this server"))
		return user, false
	}
	if !user.IsAdmin && !user.CanDiscover {
		writeErr(w, http.StatusForbidden, fmt.Errorf("book discovery is not enabled for your account"))
		return user, false
	}
	return user, true
}

func (s *Server) handleDiscoverSearch(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireDiscover(w, r)
	if !ok {
		return
	}
	q := textnorm.TruncateRunes(strings.TrimSpace(r.URL.Query().Get("q")), 200)
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	visible, _ := s.visibleBooksForUser(user)
	res, err := s.Discover.SearchWithSource(r.Context(), q, source, visible, user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "search failed")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDiscoverDetail(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireDiscover(w, r)
	if !ok {
		return
	}
	qv := r.URL.Query()
	gtID, _ := strconv.Atoi(strings.TrimSpace(qv.Get("gutenberg_id")))
	coverID, _ := strconv.Atoi(strings.TrimSpace(qv.Get("cover_id")))
	year, _ := strconv.Atoi(strings.TrimSpace(qv.Get("year")))
	pages, _ := strconv.Atoi(strings.TrimSpace(qv.Get("pages")))
	if gtID < 0 || gtID >= 10_000_000 {
		gtID = 0
	}
	if coverID < 0 {
		coverID = 0
	}
	if year < 0 || year > 2200 {
		year = 0
	}
	if pages < 0 || pages > 50000 {
		pages = 0
	}

	dq := discover.DetailQuery{
		OLWorkID:    textnorm.ParseOLWorkID(qv.Get("ol_work_id")),
		GutenbergID: gtID,
		CoverID:     coverID,
		Title:       textnorm.TruncateRunes(strings.TrimSpace(qv.Get("title")), 200),
		Author:      textnorm.TruncateRunes(strings.TrimSpace(qv.Get("author")), 150),
		Year:        year,
		ISBN:        textnorm.NormalizeISBN(qv.Get("isbn")),
		Pages:       pages,
	}
	visible, _ := s.visibleBooksForUser(user)
	preview, err := s.Discover.Detail(r.Context(), dq, visible, user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusBadRequest, user, err, "failed to load book details")
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleDiscoverCover(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	if !s.Cfg.IsDiscoverEnabled() {
		http.NotFound(w, r)
		return
	}
	if !user.IsAdmin && !user.CanDiscover {
		writeErr(w, http.StatusForbidden, fmt.Errorf("book discovery is not enabled for your account"))
		return
	}
	source := r.PathValue("source")
	id := r.PathValue("id")
	size := r.URL.Query().Get("size")

	imgPath, ct, err := s.Discover.FetchCover(r.Context(), source, id, size)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		if strings.Contains(err.Error(), "invalid cover") {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		http.NotFound(w, r)
		return
	}

	// Detect exact content-type from cached bytes so PNG/WebP work cleanly under X-Content-Type-Options: nosniff
	if f, err := os.Open(imgPath); err == nil {
		var head [512]byte
		n, _ := f.Read(head[:])
		_ = f.Close()
		if n > 0 {
			if sniffed := http.DetectContentType(head[:n]); isAllowedCoverMIME(sniffed) {
				ct = sniffed
			} else {
				http.NotFound(w, r)
				return
			}
		}
	}
	if !isAllowedCoverMIME(ct) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=604800")
	http.ServeFile(w, r, imgPath)
}

func (s *Server) handleDiscoverImport(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book discovery is disabled on this server"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestJSONBytes)
	var req struct {
		GutenbergID int    `json:"gutenberg_id"`
		Title       string `json:"title"`
		Author      string `json:"author"`
		RequestID   string `json:"request_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.GutenbergID <= 0 || req.GutenbergID >= 10_000_000 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("valid gutenberg_id is required"))
		return
	}

	s.importMu.Lock()
	if s.inflightGutenberg[req.GutenbergID] {
		s.importMu.Unlock()
		writeErr(w, http.StatusConflict, fmt.Errorf("this book is already being added to your library"))
		return
	}
	activeJob, err := s.DB.FindActiveGutenbergExtractJob(req.GutenbergID)
	if err != nil {
		s.importMu.Unlock()
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if activeJob != nil {
		s.importMu.Unlock()
		writeErr(w, http.StatusConflict, fmt.Errorf("this book is already being added to your library"))
		return
	}
	if s.inflightGutenberg == nil {
		s.inflightGutenberg = map[int]bool{}
	}
	s.inflightGutenberg[req.GutenbergID] = true
	s.importMu.Unlock()
	defer func() {
		s.importMu.Lock()
		delete(s.inflightGutenberg, req.GutenbergID)
		s.importMu.Unlock()
	}()

	uploadDir := filepath.Join(s.Cfg.CacheDir, "uploads")
	dstPath, err := s.Discover.DownloadGutenbergEPUB(r.Context(), req.GutenbergID, uploadDir)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("download from Project Gutenberg failed: %w", err))
		return
	}

	params := map[string]any{
		"epub":           dstPath,
		"slug":           "",
		"force":          false,
		"cleanup_upload": true,
		"gutenberg_id":   req.GutenbergID,
	}
	if title := textnorm.TruncateRunes(strings.TrimSpace(req.Title), 300); title != "" {
		params["source_title"] = title
	}
	if author := textnorm.TruncateRunes(strings.TrimSpace(req.Author), 200); author != "" {
		params["source_author"] = author
	}
	if reqID := textnorm.TruncateRunes(strings.TrimSpace(req.RequestID), 80); reqID != "" {
		params["request_id"] = reqID
	}
	// Best-effort fetch of Project Gutenberg marc520 summary so newly imported books
	// automatically show a description in BookDetail (never fails the import if unavailable).
	sumCtx, sumCancel := context.WithTimeout(r.Context(), 4*time.Second)
	if summary, err := s.Discover.FetchGutenbergSummary(sumCtx, req.GutenbergID); err == nil && summary != "" {
		params["source_description"] = summary
	}
	sumCancel()

	job, err := s.Jobs.Enqueue("", model.JobKindExtract, params)
	if err != nil {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleDiscoverSyncCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book discovery is disabled on this server"))
		return
	}
	started := s.Discover.TriggerSync()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "started": started})
}

type bookRequestDTO struct {
	db.BookRequestRow
	Links []discover.ExternalLink `json:"links"`
}

func (s *Server) toRequestDTO(row db.BookRequestRow) bookRequestDTO {
	return bookRequestDTO{
		BookRequestRow: row,
		Links:          s.Discover.BuildLinks(row.Title, row.Author, row.Year, row.ISBN, row.OLWorkID, row.GutenbergID),
	}
}

func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	rows, err := s.DB.ListBookRequests(user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to load book requests")
		return
	}
	out := make([]bookRequestDTO, 0, len(rows))
	pending := 0
	for _, row := range rows {
		if row.Status == "pending" {
			pending++
		}
		out = append(out, s.toRequestDTO(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"requests":      out,
		"pending_count": pending,
	})
}

func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireDiscover(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestJSONBytes)
	var req struct {
		Title       string `json:"title"`
		Author      string `json:"author"`
		Year        int    `json:"year"`
		ISBN        string `json:"isbn"`
		OLWorkID    string `json:"ol_work_id"`
		GutenbergID int    `json:"gutenberg_id"`
		CoverURL    string `json:"cover_url"`
		Note        string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	title := textnorm.TruncateRunes(strings.TrimSpace(req.Title), 300)
	if title == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("title is required"))
		return
	}
	author := textnorm.TruncateRunes(strings.TrimSpace(req.Author), 200)
	note := textnorm.TruncateRunes(strings.TrimSpace(req.Note), 280)
	coverURL := strings.TrimSpace(req.CoverURL)
	if coverURL != "" && !safeDiscoverCoverPathRe.MatchString(coverURL) {
		coverURL = ""
	}
	gtID := req.GutenbergID
	if gtID < 0 || gtID >= 10_000_000 {
		gtID = 0
	}
	year := req.Year
	if year < 0 || year > 2200 {
		year = 0
	}

	userName := user.DisplayName
	if userName == "" {
		userName = user.ID
	}

	row, created, err := s.DB.CreateOrGetBookRequest(db.BookRequestRow{
		ID:          uuid.NewString(),
		UserID:      user.ID,
		UserName:    userName,
		Title:       title,
		Author:      author,
		Year:        year,
		ISBN:        textnorm.TruncateRunes(strings.TrimSpace(req.ISBN), 32),
		OLWorkID:    textnorm.ParseOLWorkID(req.OLWorkID),
		GutenbergID: gtID,
		CoverURL:    coverURL,
		Note:        note,
		Status:      "pending",
	})
	if err != nil {
		if errors.Is(err, db.ErrTooManyPendingRequests) {
			writeErr(w, http.StatusTooManyRequests, err)
			return
		}
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to create book request")
		return
	}
	s.Hub.Publish("requests_updated", map[string]any{
		"user_id":    row.UserID,
		"request_id": row.ID,
		"status":     row.Status,
	})
	statusCode := http.StatusOK
	if created {
		statusCode = http.StatusCreated
	}
	writeJSON(w, statusCode, s.toRequestDTO(*row))
}

func (s *Server) handleUpdateRequest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("request id is required"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestJSONBytes)
	var req struct {
		Status   string `json:"status"`
		BookSlug string `json:"book_slug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	slug := strings.TrimSpace(req.BookSlug)
	if slug != "" {
		if err := fsutil.ValidateSlug(slug); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	updated, err := s.DB.UpdateBookRequestStatus(id, strings.TrimSpace(req.Status), slug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if updated == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("request not found"))
		return
	}
	s.Hub.Publish("requests_updated", map[string]any{
		"user_id":    updated.UserID,
		"request_id": updated.ID,
		"status":     updated.Status,
		"slug":       updated.BookSlug,
	})
	writeJSON(w, http.StatusOK, s.toRequestDTO(*updated))
}

func (s *Server) handleDeleteRequest(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("request id is required"))
		return
	}
	var targetUserID string
	if user.IsAdmin {
		if existing, err := s.DB.GetBookRequest(id); err == nil && existing != nil {
			targetUserID = existing.UserID
		}
	} else {
		targetUserID = user.ID
	}
	deleted, err := s.DB.DeleteBookRequest(id, user.ID, user.IsAdmin)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to delete book request")
		return
	}
	if !deleted {
		writeErr(w, http.StatusNotFound, fmt.Errorf("request not found"))
		return
	}
	s.Hub.Publish("requests_updated", map[string]any{
		"user_id":    targetUserID,
		"request_id": id,
		"status":     "deleted",
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleFetchBookSummary(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book discovery is disabled on this server"))
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	detail, err := s.Lib.GetBookDetail(slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	summary, source, err := s.Discover.LookupSummary(r.Context(), detail.Config.Title, detail.Config.Author, detail.Config.ISBN)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if strings.TrimSpace(summary) == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no summary found on Open Library or Project Gutenberg"))
		return
	}
	updated, err := s.Lib.UpdateBookConfig(slug, library.BookConfigPatch{
		Description: &summary,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.markPublishedM4BStale(slug) {
		updated.PublishedM4BStale = true
	}
	s.prepareBookDetailForUser(user, updated)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, map[string]any{
		"detail": updated,
		"source": source,
	})
}
