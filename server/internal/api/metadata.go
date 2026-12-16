package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
)

func (s *Server) handleSearchBookMetadata(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("online metadata lookup is disabled on this server"))
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	book, err := s.DB.GetBook(slug)
	if err != nil || book == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book not found"))
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	author := strings.TrimSpace(r.URL.Query().Get("author"))
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	if provider == "" {
		provider = "all"
	}
	reqTitle := book.Title
	reqAuthor := book.Author
	if q != "" {
		reqTitle = q
		if author != "" {
			reqAuthor = author
		} else if !strings.EqualFold(q, book.Title) {
			// User typed a custom query without specifying author: don't penalize against stale author tag.
			reqAuthor = ""
		}
	} else if author != "" {
		reqAuthor = author
	}

	cands, err := s.Discover.SearchMetadata(r.Context(), discover.MetadataSearchRequest{
		Query:       q,
		Title:       reqTitle,
		Author:      reqAuthor,
		Narrator:    book.Narrator,
		Series:      book.Series,
		ISBN:        book.ISBN,
		IsAudiobook: book.AudioSource == "imported" || !book.HasEPUB,
		Provider:    provider,
		Limit:       8,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if cands == nil {
		cands = []model.MetadataCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": cands})
}

func (s *Server) handleEnrichMetadataCandidate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("online metadata lookup is disabled on this server"))
		return
	}
	var cand model.MetadataCandidate
	if err := json.NewDecoder(r.Body).Decode(&cand); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	enriched := s.Discover.EnrichMetadataCandidate(r.Context(), cand)
	writeJSON(w, http.StatusOK, map[string]any{"candidate": enriched})
}

func (s *Server) handleMetadataPreviewCover(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("online metadata lookup is disabled on this server"))
		return
	}
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		http.NotFound(w, r)
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !discover.IsAllowedUpstreamHost(u.Hostname()) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("disallowed cover preview URL"))
		return
	}
	data, ct, _, err := s.Discover.DownloadCoverImage(r.Context(), rawURL, false)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

type applyMetadataRequest struct {
	Title       *string  `json:"title"`
	Subtitle    *string  `json:"subtitle"`
	Author      *string  `json:"author"`
	Narrator    *string  `json:"narrator"`
	Series      *string  `json:"series"`
	SeriesIndex *float64 `json:"series_index"`
	Year        *int     `json:"year"`
	Genre       *string  `json:"genre"`
	ISBN        *string  `json:"isbn"`
	Description *string  `json:"description"`
	CoverURL    *string  `json:"cover_url"`
}

func (s *Server) handleApplyBookMetadata(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	book, err := s.DB.GetBook(slug)
	if err != nil || book == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book not found"))
		return
	}
	var req applyMetadataRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	coverUpdated := false
	if req.CoverURL != nil && strings.TrimSpace(*req.CoverURL) != "" {
		if !s.Cfg.IsDiscoverEnabled() {
			writeErr(w, http.StatusNotFound, fmt.Errorf("online metadata lookup is disabled on this server"))
			return
		}
		rawCover := strings.TrimSpace(*req.CoverURL)
		data, _, ext, dlErr := s.Discover.DownloadCoverImage(r.Context(), rawCover, false)
		if dlErr != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("failed to fetch cover image: %w", dlErr))
			return
		}
		if _, saveErr := s.Lib.SaveBookCover(slug, data, ext, true); saveErr != nil {
			writeErr(w, http.StatusInternalServerError, saveErr)
			return
		}
		coverUpdated = true
	}

	hasMetaPatch := req.Title != nil || req.Subtitle != nil || req.Author != nil ||
		req.Narrator != nil || req.Series != nil || req.SeriesIndex != nil ||
		req.Year != nil || req.Genre != nil || req.ISBN != nil || req.Description != nil

	var detail *library.BookDetail
	if hasMetaPatch {
		patch := library.BookConfigPatch{
			Title:       req.Title,
			Subtitle:    req.Subtitle,
			Author:      req.Author,
			Narrator:    req.Narrator,
			Series:      req.Series,
			SeriesIndex: req.SeriesIndex,
			Year:        req.Year,
			Genre:       req.Genre,
			ISBN:        req.ISBN,
			Description: req.Description,
		}
		detail, err = s.Lib.UpdateBookConfig(slug, patch)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		detail, err = s.Lib.GetBookDetail(slug)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}

	if coverUpdated || hasMetaPatch {
		if s.markPublishedM4BStale(slug) {
			detail.PublishedM4BStale = true
		}
	}

	s.prepareBookDetailForUser(user, detail)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUploadBookCover(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	book, err := s.DB.GetBook(slug)
	if err != nil || book == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("book not found"))
		return
	}

	var data []byte
	var ext string
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid multipart upload: %w", err))
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		file, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("missing file field"))
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, (5<<20)+1))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		_, ext, err = discover.ValidateCoverImageBytes(data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	} else {
		if !s.Cfg.IsDiscoverEnabled() {
			writeErr(w, http.StatusNotFound, fmt.Errorf("online cover download is disabled on this server"))
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(body.URL) == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("url is required"))
			return
		}
		data, _, ext, err = s.Discover.DownloadCoverImage(r.Context(), body.URL, true)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
	}

	detail, err := s.Lib.SaveBookCover(slug, data, ext, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.markPublishedM4BStale(slug) {
		detail.PublishedM4BStale = true
	}
	s.prepareBookDetailForUser(user, detail)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleMetadataStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	stats, err := s.DB.GetMetadataStats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

type startMetadataEnrichRequest struct {
	Slugs      []string `json:"slugs"`
	SeriesSlug string   `json:"series_slug"`
	Scope      string   `json:"scope"`     // "missing_cover" | "missing_meta" | "missing_any" | "all"
	Provider   string   `json:"provider"`  // "auto" | "audible" | "apple" | "openlibrary"
	Overwrite  bool     `json:"overwrite"` // default false
	Fields     []string `json:"fields"`    // optional subset
}

func (s *Server) handleStartMetadataEnrich(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("online metadata lookup is disabled on this server"))
		return
	}
	var req startMetadataEnrichRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Scope == "" && len(req.Slugs) == 0 && strings.TrimSpace(req.SeriesSlug) == "" {
		req.Scope = "missing_any"
	}
	if req.Provider == "" {
		req.Provider = "auto"
	}

	s.enrichMu.Lock()
	defer s.enrichMu.Unlock()

	// Prevent accidental duplicate enrich jobs running concurrently
	if active, err := s.DB.HasActiveJobOfKind("enrich_metadata"); err == nil && active {
		writeErr(w, http.StatusConflict, fmt.Errorf("a metadata enrich job is already running — check Activity"))
		return
	}

	seriesSlug := strings.TrimSpace(req.SeriesSlug)
	if seriesSlug != "" {
		if err := fsutil.ValidateSlug(seriesSlug); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid series_slug: %w", err))
			return
		}
	}
	cleanSlugs := make([]string, 0, len(req.Slugs))
	for _, sl := range req.Slugs {
		sl = strings.TrimSpace(sl)
		if sl == "" {
			continue
		}
		if err := fsutil.ValidateSlug(sl); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid book slug: %w", err))
			return
		}
		cleanSlugs = append(cleanSlugs, sl)
	}

	jobSlug := "library"
	sourceTitle := "Library metadata"
	if seriesSlug != "" {
		jobSlug = "series:" + seriesSlug
		if sr, err := s.DB.GetSeriesBySlug(seriesSlug); err == nil && sr != nil {
			sourceTitle = sr.Name
		}
	} else if len(cleanSlugs) == 1 {
		jobSlug = cleanSlugs[0]
		if b, err := s.DB.GetBook(jobSlug); err == nil && b != nil {
			sourceTitle = b.Title
		}
	} else if len(cleanSlugs) > 1 {
		sourceTitle = fmt.Sprintf("%d selected books", len(cleanSlugs))
	} else if req.Scope == "missing_cover" {
		sourceTitle = "Missing book covers"
	}

	params := map[string]any{
		"slugs":        cleanSlugs,
		"series_slug":  seriesSlug,
		"scope":        req.Scope,
		"provider":     req.Provider,
		"overwrite":    req.Overwrite,
		"fields":       req.Fields,
		"source_title": sourceTitle,
	}
	job, err := s.Jobs.Enqueue(jobSlug, model.JobKindEnrichMetadata, params)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}
