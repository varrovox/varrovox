package discover

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/events"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const defaultEnrichRateDelay = 350 * time.Millisecond

type EnrichMetadataResult struct {
	Processed    int      `json:"processed"`
	Matched      int      `json:"matched"`
	Updated      int      `json:"updated"`
	CoversAdded  int      `json:"covers_added"`
	Skipped      int      `json:"skipped"`
	NotFound     int      `json:"not_found"`
	UpdatedSlugs []string `json:"-"`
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

func (s *Service) EnrichMetadataJob(
	ctx context.Context,
	lib *library.Service,
	hub *events.Hub,
	params map[string]any,
	updateProgress func(int, string),
) (any, error) {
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
			authorMissing := IsJunkAuthor(b.Author)
			needCover := b.CoverPath == "" && !db.HasLockedField(b.LockedFields, "cover")
			needMeta := (authorMissing && !db.HasLockedField(b.LockedFields, "author")) ||
				(isAudio && b.Narrator == "" && !db.HasLockedField(b.LockedFields, "narrator")) ||
				(b.Year == 0 && !db.HasLockedField(b.LockedFields, "year")) ||
				(b.Description == "" && !db.HasLockedField(b.LockedFields, "description")) ||
				(len(fieldsSlice) > 0 && wantField["genre"] && textnorm.IsJunkGenre(b.Genre) && !db.HasLockedField(b.LockedFields, "genre"))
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
			default:
				if !needCover && !needMeta {
					continue
				}
			}
			targets = append(targets, b)
		}
	}

	total := len(targets)
	res := EnrichMetadataResult{}
	if total == 0 {
		updateProgress(100, "No books needed metadata updates")
		return res, nil
	}

	rateDelay := defaultEnrichRateDelay
	updateProgress(1, fmt.Sprintf("Checking metadata for %d book(s)", total))
	dirtySinceBroadcast := 0

	broadcastDirty := func() {
		if dirtySinceBroadcast > 0 && hub != nil {
			hub.Publish("library_updated", map[string]string{"slug": "*"})
			dirtySinceBroadcast = 0
		}
	}
	sleepRateLimit := func(idx int) error {
		if rateDelay <= 0 || idx+1 >= total {
			return nil
		}
		timer := time.NewTimer(rateDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			broadcastDirty()
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}

	for idx, b := range targets {
		if err := ctx.Err(); err != nil {
			broadcastDirty()
			return res, err
		}

		res.Processed++
		pct := max(int(float64(idx)/float64(total)*98.0), 1)
		updateProgress(pct, fmt.Sprintf("%d/%d: %s (%d updated)", idx+1, total, b.Title, res.Updated))

		if LooksLikeNonBookMedia(b.Title, b.Author) {
			res.Skipped++
			continue
		}

		isAudio := b.AudioSource == "imported" || !b.HasEPUB
		authorMissing := IsJunkAuthor(b.Author)
		canCover := wantField["cover"] && !db.HasLockedField(b.LockedFields, "cover") && (overwrite || b.CoverPath == "")
		canAuthor := wantField["author"] && !db.HasLockedField(b.LockedFields, "author")
		canNarrator := wantField["narrator"] && !db.HasLockedField(b.LockedFields, "narrator") && isAudio
		canSeries := wantField["series"] && !db.HasLockedField(b.LockedFields, "series") && (overwrite || b.Series == "" || b.SeriesIndex <= 0)
		canDesc := wantField["description"] && !db.HasLockedField(b.LockedFields, "description") && (overwrite || b.Description == "")
		canYear := wantField["year"] && !db.HasLockedField(b.LockedFields, "year") && (overwrite || b.Year == 0)
		canGenre := wantField["genre"] && !db.HasLockedField(b.LockedFields, "genre") && (overwrite || textnorm.IsJunkGenre(b.Genre))
		canISBN := wantField["isbn"] && !db.HasLockedField(b.LockedFields, "isbn") && (overwrite || b.ISBN == "")

		hasAnyWork := canCover || (canAuthor && (overwrite || authorMissing || isAudio)) ||
			(canNarrator && (overwrite || b.Narrator == "")) ||
			canSeries || canDesc || canYear || canGenre || canISBN
		if !hasAnyWork {
			res.Skipped++
			continue
		}

		hit, matchErr := s.BestMetadataMatch(ctx, b, provider)
		if matchErr != nil && ctx.Err() != nil {
			broadcastDirty()
			return res, ctx.Err()
		}
		if hit == nil {
			res.NotFound++
			if err := sleepRateLimit(idx); err != nil {
				return res, err
			}
			continue
		}

		res.Matched++
		bookChanged := false

		if canCover && hit.CoverURL != "" {
			if data, _, ext, dlErr := s.DownloadCoverImage(ctx, hit.CoverURL, false); dlErr == nil {
				if _, saveErr := lib.SaveBookCover(b.Slug, data, ext, false); saveErr == nil {
					res.CoversAdded++
					bookChanged = true
				}
			}
		}

		patch := library.BookConfigPatch{SkipFieldLocks: true}
		metaChanged := false

		if canAuthor && hit.Author != "" && (overwrite || authorMissing || hit.AuthorWasNarrator || IsTeachingCompanyAuthor(b.Author)) {
			v := hit.Author
			// Strip redundant ", The Great Courses" publisher tag when Audible returns "Prof Name, The Great Courses".
			if IsTeachingCompanyAuthor(v) {
				var people []string
				for _, pa := range textnorm.ParseAuthorList(v) {
					if !IsTeachingCompanyAuthor(pa.Name) {
						people = append(people, pa.Name)
					}
				}
				if len(people) > 0 {
					v = strings.Join(people, ", ")
				}
			}
			if v != "" && !IsJunkAuthor(v) {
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
			} else if b.SeriesIndex <= 0 && hit.SeriesIndex > 0 && textnorm.NormalizeSeriesKey(b.Series) == textnorm.NormalizeSeriesKey(hit.Series) {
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
			if cleaned := textnorm.FormatGenres(textnorm.ParseGenres(hit.Genre)); cleaned != "" {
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
			if _, uErr := lib.UpdateBookConfig(b.Slug, patch); uErr == nil {
				bookChanged = true
			}
		}

		if bookChanged {
			res.Updated++
			res.UpdatedSlugs = append(res.UpdatedSlugs, b.Slug)
			if s.DB != nil && lib != nil {
				if pub, _ := s.DB.GetPublishedExport(b.Slug, "m4b"); pub != nil && lib.IsPathInsidePublishDir(pub.DestPath) {
					_ = s.DB.MarkPublishedExportStale(b.Slug, "m4b", true)
				}
			}
			dirtySinceBroadcast++
			if dirtySinceBroadcast >= 5 {
				broadcastDirty()
			}
		}

		if err := sleepRateLimit(idx); err != nil {
			return res, err
		}
	}

	if (dirtySinceBroadcast > 0 || res.Updated > 0) && hub != nil {
		hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	suffix := "s"
	if res.CoversAdded == 1 {
		suffix = ""
	}
	updateProgress(100, fmt.Sprintf("Updated %d of %d book(s) (%d cover%s added)",
		res.Updated, total, res.CoversAdded, suffix))
	return res, nil
}
