package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/library"
)

const defaultEnrichRateDelay = 350 * time.Millisecond

func (s *Server) handleSearchBookMetadata(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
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
		cands = []discover.MetadataCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": cands})
}

func (s *Server) handleEnrichMetadataCandidate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var cand discover.MetadataCandidate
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
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		http.NotFound(w, r)
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || !discover.IsAllowedMetadataCoverHost(u.Hostname()) {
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
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

type applyMetadataRequest struct {
	Source      string   `json:"source"`
	ASIN        string   `json:"asin"`
	OLWorkID    string   `json:"ol_work_id"`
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

	// Download & save cover first if requested
	coverUpdated := false
	if req.CoverURL != nil && strings.TrimSpace(*req.CoverURL) != "" {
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
		if pub, _ := s.DB.GetPublishedExport(slug, "m4b"); pub != nil {
			_ = s.DB.MarkPublishedExportStale(slug, "m4b", true)
		}
	}

	detail.Progress, _ = s.DB.GetProgress(user.ID, slug)
	s.enrichBookDetailOrganization(user, detail)
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUploadBookCover(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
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
	if pub, _ := s.DB.GetPublishedExport(slug, "m4b"); pub != nil {
		_ = s.DB.MarkPublishedExportStale(slug, "m4b", true)
	}
	detail.Progress, _ = s.DB.GetProgress(user.ID, slug)
	s.enrichBookDetailOrganization(user, detail)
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

	// Prevent accidental duplicate enrich jobs running concurrently
	if active, err := s.DB.HasActiveJobOfKind("enrich_metadata"); err == nil && active {
		writeErr(w, http.StatusConflict, fmt.Errorf("a metadata enrich job is already running — check Activity"))
		return
	}

	jobSlug := "library"
	sourceTitle := "Library metadata"
	if strings.TrimSpace(req.SeriesSlug) != "" {
		jobSlug = strings.TrimSpace(req.SeriesSlug)
		if sr, err := s.DB.GetSeriesBySlug(jobSlug); err == nil && sr != nil {
			sourceTitle = sr.Name
		}
	} else if len(req.Slugs) == 1 {
		jobSlug = req.Slugs[0]
		if b, err := s.DB.GetBook(jobSlug); err == nil && b != nil {
			sourceTitle = b.Title
		}
	} else if len(req.Slugs) > 1 {
		sourceTitle = fmt.Sprintf("%d selected books", len(req.Slugs))
	} else if req.Scope == "missing_cover" {
		sourceTitle = "Missing book covers"
	}

	params := map[string]any{
		"slugs":        req.Slugs,
		"series_slug":  strings.TrimSpace(req.SeriesSlug),
		"scope":        req.Scope,
		"provider":     req.Provider,
		"overwrite":    req.Overwrite,
		"fields":       req.Fields,
		"source_title": sourceTitle,
	}
	job, err := s.Jobs.Enqueue(jobSlug, "enrich_metadata", params)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func extractParamStrings(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

type enrichMetadataResult struct {
	Processed   int `json:"processed"`
	Matched     int `json:"matched"`
	Updated     int `json:"updated"`
	CoversAdded int `json:"covers_added"`
	Skipped     int `json:"skipped"`
	NotFound    int `json:"not_found"`
}

func (s *Server) enrichMetadataJob(ctx context.Context, params map[string]any, updateProgress func(int, string)) (any, error) {
	slugs := extractParamStrings(params["slugs"])
	seriesSlug, _ := params["series_slug"].(string)
	scope, _ := params["scope"].(string)
	provider, _ := params["provider"].(string)
	overwrite, _ := params["overwrite"].(bool)
	fieldsSlice := extractParamStrings(params["fields"])

	if provider == "" {
		provider = "auto"
	}
	if scope == "" {
		scope = "missing_any"
	}

	wantField := map[string]bool{
		"cover":       true,
		"author":      true,
		"narrator":    true,
		"series":      true,
		"description": true,
		"year":        true,
		"genre":       true,
		"isbn":        true,
	}
	if len(fieldsSlice) > 0 {
		for k := range wantField {
			wantField[k] = false
		}
		for _, f := range fieldsSlice {
			wantField[strings.ToLower(strings.TrimSpace(f))] = true
		}
	} else if scope == "missing_cover" {
		for k := range wantField {
			wantField[k] = false
		}
		wantField["cover"] = true
	}

	var targets []db.BookRow
	switch {
	case len(slugs) > 0:
		for _, sl := range slugs {
			if b, err := s.DB.GetBook(sl); err == nil && b != nil && !b.Hidden && !b.Missing {
				targets = append(targets, *b)
			}
		}
	case seriesSlug != "":
		sr, err := s.DB.GetSeriesBySlug(seriesSlug)
		if err != nil || sr == nil {
			return nil, fmt.Errorf("series %q not found", seriesSlug)
		}
		links, err := s.DB.ListAllBookSeriesLinks()
		if err != nil {
			return nil, err
		}
		seenSlug := map[string]bool{}
		for _, lnk := range links {
			if lnk.SeriesID != sr.ID || seenSlug[lnk.BookSlug] {
				continue
			}
			seenSlug[lnk.BookSlug] = true
			if b, gErr := s.DB.GetBook(lnk.BookSlug); gErr == nil && b != nil && !b.Hidden && !b.Missing {
				targets = append(targets, *b)
			}
		}
	default:
		all, err := s.DB.ListBooks()
		if err != nil {
			return nil, err
		}
		for _, b := range all {
			if b.Hidden || b.Missing {
				continue
			}
			isAudio := b.AudioSource == "imported" || !b.HasEPUB
			authorMissing := discover.IsJunkAuthor(b.Author)
			needCover := b.CoverPath == "" && !db.HasLockedField(b.LockedFields, "cover")
			needMeta := (authorMissing && !db.HasLockedField(b.LockedFields, "author")) ||
				(isAudio && b.Narrator == "" && !db.HasLockedField(b.LockedFields, "narrator")) ||
				(b.Year == 0 && !db.HasLockedField(b.LockedFields, "year")) ||
				(b.Description == "" && !db.HasLockedField(b.LockedFields, "description")) ||
				(len(fieldsSlice) > 0 && wantField["genre"] && db.IsJunkGenre(b.Genre) && !db.HasLockedField(b.LockedFields, "genre"))
			switch scope {
			case "missing_cover":
				if !needCover {
					continue
				}
			case "missing_meta":
				if !needMeta {
					continue
				}
			case "all":
				// include all
			default: // missing_any
				if !needCover && !needMeta {
					continue
				}
			}
			targets = append(targets, b)
		}
	}

	total := len(targets)
	res := enrichMetadataResult{}
	if total == 0 {
		updateProgress(100, "No books needed metadata updates")
		return res, nil
	}

	rateDelay := s.MetadataEnrichDelay
	if rateDelay == 0 {
		rateDelay = defaultEnrichRateDelay
	}
	if rateDelay < 0 {
		rateDelay = 0
	}

	updateProgress(1, fmt.Sprintf("Checking metadata for %d book(s)", total))
	dirtySinceBroadcast := 0

	for idx, b := range targets {
		if err := ctx.Err(); err != nil {
			if dirtySinceBroadcast > 0 {
				s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
			}
			return res, err
		}

		res.Processed++
		pct := int(float64(idx) / float64(total) * 98.0)
		if pct < 1 {
			pct = 1
		}
		updateProgress(pct, fmt.Sprintf("%d/%d: %s (%d updated)", idx+1, total, b.Title, res.Updated))

		if discover.LooksLikeNonBookMedia(b.Title, b.Author) {
			res.Skipped++
			continue
		}

		// Determine if this book even has an eligible unlocked field to fill
		isAudio := b.AudioSource == "imported" || !b.HasEPUB
		authorMissing := discover.IsJunkAuthor(b.Author)
		canCover := wantField["cover"] && !db.HasLockedField(b.LockedFields, "cover") && (overwrite || b.CoverPath == "")
		canAuthor := wantField["author"] && !db.HasLockedField(b.LockedFields, "author")
		canNarrator := wantField["narrator"] && !db.HasLockedField(b.LockedFields, "narrator") && isAudio
		canSeries := wantField["series"] && !db.HasLockedField(b.LockedFields, "series") && (overwrite || b.Series == "" || b.SeriesIndex <= 0)
		canDesc := wantField["description"] && !db.HasLockedField(b.LockedFields, "description") && (overwrite || b.Description == "")
		canYear := wantField["year"] && !db.HasLockedField(b.LockedFields, "year") && (overwrite || b.Year == 0)
		canGenre := wantField["genre"] && !db.HasLockedField(b.LockedFields, "genre") && (overwrite || db.IsJunkGenre(b.Genre))
		canISBN := wantField["isbn"] && !db.HasLockedField(b.LockedFields, "isbn") && (overwrite || b.ISBN == "")

		hasAnyWork := canCover || (canAuthor && (overwrite || authorMissing || isAudio)) ||
			(canNarrator && (overwrite || b.Narrator == "")) ||
			canSeries || canDesc || canYear || canGenre || canISBN
		if !hasAnyWork {
			res.Skipped++
			continue
		}

		hit, matchErr := s.Discover.BestMetadataMatch(ctx, b, provider)
		if matchErr != nil && ctx.Err() != nil {
			if dirtySinceBroadcast > 0 {
				s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
			}
			return res, ctx.Err()
		}
		if hit == nil {
			res.NotFound++
			if rateDelay > 0 && idx+1 < total {
				select {
				case <-ctx.Done():
					return res, ctx.Err()
				case <-time.After(rateDelay):
				}
			}
			continue
		}

		res.Matched++
		bookChanged := false

		// 1. Download and store cover if needed
		if canCover && hit.CoverURL != "" {
			if data, _, ext, dlErr := s.Discover.DownloadCoverImage(ctx, hit.CoverURL, false); dlErr == nil {
				if _, saveErr := s.Lib.SaveBookCover(b.Slug, data, ext, false); saveErr == nil {
					res.CoversAdded++
					bookChanged = true
				}
			}
		}

		// 2. Patch metadata fields safely
		patch := library.BookConfigPatch{SkipFieldLocks: true}
		metaChanged := false

		if canAuthor && hit.Author != "" && (overwrite || authorMissing || hit.AuthorWasNarrator || discover.IsTeachingCompanyAuthor(b.Author)) {
			v := hit.Author
			// Strip redundant ", The Great Courses" publisher tag when Audible returns "Prof Name, The Great Courses"
			if discover.IsTeachingCompanyAuthor(v) {
				var people []string
				for _, pa := range db.ParseAuthorList(v) {
					if !discover.IsTeachingCompanyAuthor(pa.Name) {
						people = append(people, pa.Name)
					}
				}
				if len(people) > 0 {
					v = strings.Join(people, ", ")
				}
			}
			if v != "" && !discover.IsJunkAuthor(v) {
				patch.Author = &v
				metaChanged = true
			}
		}
		if canNarrator && hit.Narrator != "" && (overwrite || b.Narrator == "" || hit.AuthorWasNarrator) {
			v := hit.Narrator
			patch.Narrator = &v
			metaChanged = true
		}
		if canSeries && hit.Series != "" {
			if overwrite || b.Series == "" {
				v := hit.Series
				patch.Series = &v
				if hit.SeriesIndex > 0 {
					si := hit.SeriesIndex
					patch.SeriesIndex = &si
				}
				metaChanged = true
			} else if b.SeriesIndex <= 0 && hit.SeriesIndex > 0 && db.NormalizeSeriesKey(b.Series) == db.NormalizeSeriesKey(hit.Series) {
				si := hit.SeriesIndex
				patch.SeriesIndex = &si
				metaChanged = true
			}
		}
		if canDesc && hit.Description != "" {
			v := hit.Description
			patch.Description = &v
			metaChanged = true
		}
		if canYear && hit.Year > 0 {
			y := hit.Year
			patch.Year = &y
			metaChanged = true
		}
		if canGenre && hit.Genre != "" {
			if cleaned := db.FormatGenres(db.ParseGenres(hit.Genre)); cleaned != "" {
				patch.Genre = &cleaned
				metaChanged = true
			}
		}
		if canISBN && hit.ISBN != "" {
			v := hit.ISBN
			patch.ISBN = &v
			metaChanged = true
		}

		if metaChanged {
			if _, uErr := s.Lib.UpdateBookConfig(b.Slug, patch); uErr == nil {
				bookChanged = true
			}
		}

		if bookChanged {
			res.Updated++
			dirtySinceBroadcast++
			if dirtySinceBroadcast >= 5 {
				s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
				dirtySinceBroadcast = 0
			}
		}

		if rateDelay > 0 && idx+1 < total {
			select {
			case <-ctx.Done():
				if dirtySinceBroadcast > 0 {
					s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
				}
				return res, ctx.Err()
			case <-time.After(rateDelay):
			}
		}
	}

	if dirtySinceBroadcast > 0 || res.Updated > 0 {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	updateProgress(100, fmt.Sprintf("Updated %d of %d book(s) (%d cover%s added)",
		res.Updated, total, res.CoversAdded, pluralS(res.CoversAdded)))

	// Re-encode result cleanly via JSON-compatible struct
	_ = json.Marshal
	return res, nil
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
