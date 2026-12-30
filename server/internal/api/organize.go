package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/scanner"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type orgSnapshot struct {
	booksBySlug      map[string]db.BookRow
	seriesList       []db.SeriesRow
	seriesByID       map[string]db.SeriesRow
	seriesBySlug     map[string]db.SeriesRow
	bookSeriesLinks  []db.BookSeriesLink
	seriesEntries    map[string][]model.SeriesBookEntry // seriesID -> sorted visible entries
	seriesSummaries  map[string]model.SeriesSummary     // seriesID -> summary
	authorsList      []db.AuthorRow
	authorBySlug     map[string]db.AuthorRow
	bookAuthorLinks  []db.BookAuthorLink
	collectionsList  []db.CollectionRow
	collectionBySlug map[string]db.CollectionRow
	collectionItems  []db.CollectionItemRow
}

func isBookFinished(b db.BookRow) bool {
	return b.Progress != nil && b.Progress.FinishedAt != ""
}

func isBookInProgress(b db.BookRow) bool {
	return b.Progress != nil && b.Progress.UpdatedAt != "" && b.Progress.FinishedAt == ""
}

func (s *Server) buildOrgSnapshot(user auth.User) (*orgSnapshot, error) {
	visibleBooks, err := s.visibleBooksForUser(user)
	if err != nil {
		return nil, err
	}
	booksBySlug := make(map[string]db.BookRow, len(visibleBooks))
	for _, b := range visibleBooks {
		booksBySlug[b.Slug] = b
	}

	seriesList, err := s.DB.ListSeries()
	if err != nil {
		return nil, err
	}
	seriesByID := make(map[string]db.SeriesRow, len(seriesList))
	seriesBySlug := make(map[string]db.SeriesRow, len(seriesList))
	for _, sr := range seriesList {
		seriesByID[sr.ID] = sr
		seriesBySlug[sr.Slug] = sr
	}

	bsLinks, err := s.DB.ListAllBookSeriesLinks()
	if err != nil {
		return nil, err
	}
	seriesEntries := map[string][]model.SeriesBookEntry{}
	for _, l := range bsLinks {
		b, ok := booksBySlug[l.BookSlug]
		if !ok {
			continue
		}
		seriesEntries[l.SeriesID] = append(seriesEntries[l.SeriesID], model.SeriesBookEntry{
			Book:          b,
			Sequence:      l.Sequence,
			SequenceLabel: l.SequenceLabel,
			IsPrimary:     l.IsPrimary,
		})
	}
	for sid, entries := range seriesEntries {
		sort.SliceStable(entries, func(i, j int) bool {
			ai, aj := entries[i].Sequence, entries[j].Sequence
			if (ai > 0) != (aj > 0) {
				return ai > 0
			}
			if ai != aj {
				return ai < aj
			}
			return scanner.NaturalLess(entries[i].Book.Title, entries[j].Book.Title)
		})
		seriesEntries[sid] = entries
	}

	seriesSummaries := make(map[string]model.SeriesSummary, len(seriesList))
	for _, sr := range seriesList {
		entries := seriesEntries[sr.ID]
		if len(entries) == 0 && !user.IsAdmin {
			continue
		}
		if len(entries) == 0 && sr.AutoCreated {
			continue
		}
		sum := buildSeriesSummary(sr, entries)
		seriesSummaries[sr.ID] = sum
	}

	authorsList, err := s.DB.ListAuthors()
	if err != nil {
		return nil, err
	}
	authorBySlug := make(map[string]db.AuthorRow, len(authorsList))
	for _, a := range authorsList {
		authorBySlug[a.Slug] = a
	}
	baLinks, err := s.DB.ListAllBookAuthors()
	if err != nil {
		return nil, err
	}

	colsList, err := s.DB.ListCollectionsForUser(user.ID)
	if err != nil {
		return nil, err
	}
	collectionBySlug := make(map[string]db.CollectionRow, len(colsList))
	for _, c := range colsList {
		collectionBySlug[c.Slug] = c
	}
	colItems, err := s.DB.ListCollectionItemsForUser(user.ID)
	if err != nil {
		return nil, err
	}

	return &orgSnapshot{
		booksBySlug:      booksBySlug,
		seriesList:       seriesList,
		seriesByID:       seriesByID,
		seriesBySlug:     seriesBySlug,
		bookSeriesLinks:  bsLinks,
		seriesEntries:    seriesEntries,
		seriesSummaries:  seriesSummaries,
		authorsList:      authorsList,
		authorBySlug:     authorBySlug,
		bookAuthorLinks:  baLinks,
		collectionsList:  colsList,
		collectionBySlug: collectionBySlug,
		collectionItems:  colItems,
	}, nil
}

func buildSeriesSummary(sr db.SeriesRow, entries []model.SeriesBookEntry) model.SeriesSummary {
	sum := model.SeriesSummary{
		ID:              sr.ID,
		Slug:            sr.Slug,
		Name:            sr.Name,
		SortName:        sr.SortName,
		Description:     sr.Description,
		CoverPath:       sr.CoverPath,
		BookCount:       len(entries),
		Authors:         []string{},
		SampleCovers:    []string{},
		SampleBookSlugs: []string{},
		MemberBookSlugs: make([]string, 0, len(entries)),
		Tags:            []string{},
	}
	authorSeen := map[string]bool{}
	tagSeen := map[string]bool{}
	var latestInProgAt string
	var inProgEntry *model.SeriesBookEntry
	var firstUnreadEntry *model.SeriesBookEntry

	for i := range entries {
		e := &entries[i]
		b := e.Book
		sum.MemberBookSlugs = append(sum.MemberBookSlugs, b.Slug)
		if len(sum.SampleBookSlugs) < 4 {
			sum.SampleBookSlugs = append(sum.SampleBookSlugs, b.Slug)
		}
		if b.CoverPath != "" && len(sum.SampleCovers) < 4 {
			sum.SampleCovers = append(sum.SampleCovers, b.Slug)
		}
		sum.TotalDurationMS += b.TotalDurationMS
		if isBookFinished(b) {
			sum.ReadCount++
		} else {
			if firstUnreadEntry == nil {
				firstUnreadEntry = e
			}
			if isBookInProgress(b) {
				sum.InProgressCount++
				if b.Progress.UpdatedAt > latestInProgAt {
					latestInProgAt = b.Progress.UpdatedAt
					inProgEntry = e
				}
			}
		}
		if b.Progress != nil && b.Progress.UpdatedAt > sum.LastReadAt {
			sum.LastReadAt = b.Progress.UpdatedAt
		}
		added := b.AddedAt
		if added == "" {
			added = b.UpdatedAt
		}
		if added > sum.LatestAddedAt {
			sum.LatestAddedAt = added
		}
		if a := strings.TrimSpace(b.Author); a != "" && !authorSeen[a] {
			authorSeen[a] = true
			sum.Authors = append(sum.Authors, a)
		}
		for _, t := range b.Tags {
			if !tagSeen[t] {
				tagSeen[t] = true
				sum.Tags = append(sum.Tags, t)
			}
		}
	}
	sort.Strings(sum.Tags)
	if inProgEntry != nil {
		sum.NextBookSlug = inProgEntry.Book.Slug
		sum.NextBookTitle = inProgEntry.Book.Title
		sum.NextBookSequence = inProgEntry.Sequence
		sum.NextBookInProg = true
	} else if firstUnreadEntry != nil {
		sum.NextBookSlug = firstUnreadEntry.Book.Slug
		sum.NextBookTitle = firstUnreadEntry.Book.Title
		sum.NextBookSequence = firstUnreadEntry.Sequence
	}
	return sum
}

func (snap *orgSnapshot) buildCollectionSummary(c db.CollectionRow, user auth.User) (model.CollectionSummary, []model.SeriesSummary, []db.BookRow, bool) {
	canEdit := (c.OwnerUserID == "" && user.IsAdmin) || (c.OwnerUserID != "" && c.OwnerUserID == user.ID)
	cs := model.CollectionSummary{
		ID:                c.ID,
		Slug:              c.Slug,
		Name:              c.Name,
		SortName:          c.SortName,
		Description:       c.Description,
		CoverPath:         c.CoverPath,
		Kind:              c.Kind,
		CollapseOnShelf:   c.CollapseOnShelf,
		OwnerUserID:       c.OwnerUserID,
		IsShared:          c.OwnerUserID == "",
		CanEdit:           canEdit,
		SampleCovers:      []string{},
		MemberBookSlugs:   []string{},
		MemberSeriesSlugs: []string{},
		Tags:              []string{},
	}

	var memberSeries []model.SeriesSummary
	var directBooks []db.BookRow
	seriesCoveredBooks := map[string]bool{}
	seenBooks := map[string]bool{}
	tagSeen := map[string]bool{}

	for _, it := range snap.collectionItems {
		if it.CollectionID != c.ID {
			continue
		}
		switch it.ItemType {
		case "series":
			ss, ok := snap.seriesSummaries[it.ItemID]
			if !ok || ss.BookCount == 0 {
				continue
			}
			memberSeries = append(memberSeries, ss)
			cs.MemberSeriesSlugs = append(cs.MemberSeriesSlugs, ss.Slug)
			for _, bSlug := range ss.MemberBookSlugs {
				seriesCoveredBooks[bSlug] = true
				if !seenBooks[bSlug] {
					seenBooks[bSlug] = true
					if b, ok := snap.booksBySlug[bSlug]; ok {
						addBookToCollectionStats(&cs, b, tagSeen)
					}
				}
			}
		case "book":
			b, ok := snap.booksBySlug[it.ItemID]
			if !ok {
				continue
			}
			directBooks = append(directBooks, b)
			if !seenBooks[b.Slug] {
				seenBooks[b.Slug] = true
				addBookToCollectionStats(&cs, b, tagSeen)
			}
		}
	}

	// Standalone/direct books not already represented inside one of this collection's member series.
	standaloneBooks := make([]db.BookRow, 0, len(directBooks))
	for _, b := range directBooks {
		if !seriesCoveredBooks[b.Slug] {
			standaloneBooks = append(standaloneBooks, b)
		}
	}
	cs.DirectBookCount = len(directBooks)
	cs.SeriesCount = len(memberSeries)
	cs.BookCount = len(cs.MemberBookSlugs)
	sort.Strings(cs.Tags)

	// Non-admin users only see shared collections that actually contain >=1 book visible to them.
	visible := canEdit || cs.BookCount > 0 || cs.SeriesCount > 0
	return cs, memberSeries, standaloneBooks, visible
}

func addBookToCollectionStats(cs *model.CollectionSummary, b db.BookRow, tagSeen map[string]bool) {
	cs.MemberBookSlugs = append(cs.MemberBookSlugs, b.Slug)
	if b.CoverPath != "" && len(cs.SampleCovers) < 4 {
		cs.SampleCovers = append(cs.SampleCovers, b.Slug)
	}
	cs.TotalDurationMS += b.TotalDurationMS
	if isBookFinished(b) {
		cs.ReadCount++
	}
	if b.Progress != nil && b.Progress.UpdatedAt > cs.LastReadAt {
		cs.LastReadAt = b.Progress.UpdatedAt
	}
	added := b.AddedAt
	if added == "" {
		added = b.UpdatedAt
	}
	if added > cs.LatestAddedAt {
		cs.LatestAddedAt = added
	}
	for _, t := range b.Tags {
		if !tagSeen[t] {
			tagSeen[t] = true
			cs.Tags = append(cs.Tags, t)
		}
	}
}

func (snap *orgSnapshot) buildAuthorSummary(a db.AuthorRow) (model.AuthorSummary, []model.SeriesSummary, []db.BookRow, []db.BookRow) {
	as := model.AuthorSummary{
		ID:              a.ID,
		Slug:            a.Slug,
		Name:            a.Name,
		SortName:        a.SortName,
		Bio:             a.Bio,
		SeriesNames:     []string{},
		SeriesSlugs:     []string{},
		SampleCovers:    []string{},
		MemberBookSlugs: []string{},
	}

	var allBooks []db.BookRow
	seenBook := map[string]bool{}
	for _, l := range snap.bookAuthorLinks {
		if l.AuthorID != a.ID || l.Role != "author" || seenBook[l.BookSlug] {
			continue
		}
		b, ok := snap.booksBySlug[l.BookSlug]
		if !ok {
			continue
		}
		seenBook[l.BookSlug] = true
		allBooks = append(allBooks, b)
	}
	sort.Slice(allBooks, func(i, j int) bool {
		return scanner.NaturalLess(allBooks[i].Title, allBooks[j].Title)
	})

	seriesByIDSeen := map[string]bool{}
	var authorSeries []model.SeriesSummary
	var standalone []db.BookRow
	bookPrimarySeries := map[string]string{}
	for _, l := range snap.bookSeriesLinks {
		if l.IsPrimary {
			bookPrimarySeries[l.BookSlug] = l.SeriesID
		}
	}

	for _, b := range allBooks {
		as.MemberBookSlugs = append(as.MemberBookSlugs, b.Slug)
		if b.CoverPath != "" && len(as.SampleCovers) < 4 {
			as.SampleCovers = append(as.SampleCovers, b.Slug)
		}
		as.TotalDurationMS += b.TotalDurationMS
		if isBookFinished(b) {
			as.ReadCount++
		}
		if sid := bookPrimarySeries[b.Slug]; sid != "" {
			if !seriesByIDSeen[sid] {
				seriesByIDSeen[sid] = true
				if ss, ok := snap.seriesSummaries[sid]; ok {
					authorSeries = append(authorSeries, ss)
				}
			}
		} else {
			standalone = append(standalone, b)
		}
	}
	sort.Slice(authorSeries, func(i, j int) bool {
		return strings.ToLower(authorSeries[i].SortName) < strings.ToLower(authorSeries[j].SortName)
	})
	for _, ss := range authorSeries {
		as.SeriesNames = append(as.SeriesNames, ss.Name)
		as.SeriesSlugs = append(as.SeriesSlugs, ss.Slug)
	}
	as.BookCount = len(allBooks)
	as.SeriesCount = len(authorSeries)
	return as, authorSeries, standalone, allBooks
}

func (s *Server) enrichBookDetailOrganization(user auth.User, detail *library.BookDetail) {
	if detail == nil || s.DB == nil {
		return
	}
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		return
	}
	slug := detail.Summary.Slug

	var primarySeriesID string
	for _, l := range detail.SeriesLinks {
		if l.IsPrimary {
			primarySeriesID = l.SeriesID
			break
		}
	}
	if primarySeriesID != "" {
		entries := snap.seriesEntries[primarySeriesID]
		sr := snap.seriesByID[primarySeriesID]
		for i, e := range entries {
			if e.Book.Slug == slug {
				nav := &model.SeriesNavSummary{
					SeriesSlug: sr.Slug,
					SeriesName: sr.Name,
					Position:   i + 1,
					Total:      len(entries),
				}
				if i > 0 {
					pb := entries[i-1].Book
					nav.PrevBook = &pb
				}
				if i+1 < len(entries) {
					nb := entries[i+1].Book
					nav.NextBook = &nb
				}
				detail.SeriesNav = nav
				break
			}
		}
	}

	bookSeriesSet := map[string]bool{}
	for _, l := range detail.SeriesLinks {
		bookSeriesSet[l.SeriesID] = true
	}
	colHasBook := map[string]bool{}
	for _, it := range snap.collectionItems {
		if (it.ItemType == "book" && it.ItemID == slug) || (it.ItemType == "series" && bookSeriesSet[it.ItemID]) {
			colHasBook[it.CollectionID] = true
		}
	}
	var memberCols []db.CollectionRow
	for _, c := range snap.collectionsList {
		if colHasBook[c.ID] {
			memberCols = append(memberCols, c)
		}
	}
	detail.Collections = memberCols
}

func (s *Server) handleListSeries(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to list series")
		return
	}
	out := make([]model.SeriesSummary, 0, len(snap.seriesSummaries))
	for _, sr := range snap.seriesList {
		if sum, ok := snap.seriesSummaries[sr.ID]; ok {
			out = append(out, sum)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, map[string]any{"series": out})
}

func (s *Server) handleGetSeries(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to load series")
		return
	}
	sr, ok := snap.seriesBySlug[slug]
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("series %q not found", slug))
		return
	}
	entries := snap.seriesEntries[sr.ID]
	if len(entries) == 0 && !user.IsAdmin {
		writeErr(w, http.StatusNotFound, fmt.Errorf("series %q not found", slug))
		return
	}
	sum := buildSeriesSummary(sr, entries)
	colIDs := map[string]bool{}
	for _, it := range snap.collectionItems {
		if it.ItemType == "series" && it.ItemID == sr.ID {
			colIDs[it.CollectionID] = true
		}
	}
	cols := []db.CollectionRow{}
	for _, c := range snap.collectionsList {
		if colIDs[c.ID] {
			cols = append(cols, c)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, model.SeriesDetailResponse{
		Series:      sum,
		Books:       entries,
		Collections: cols,
	})
}

func (s *Server) handleCreateSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	row, err := s.DB.CreateSeries(req.Name, req.Description)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusCreated, row)
}

func (s *Server) seriesBookSlugs(seriesSlugs ...string) []string {
	ids := map[string]bool{}
	for _, sl := range seriesSlugs {
		sl = strings.TrimSpace(sl)
		if sl == "" {
			continue
		}
		if sr, err := s.DB.GetSeriesBySlug(sl); err == nil && sr != nil {
			ids[sr.ID] = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	links, err := s.DB.ListAllBookSeriesLinks()
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range links {
		if ids[l.SeriesID] {
			out = append(out, l.BookSlug)
		}
	}
	return dedupStrings(out)
}

func (s *Server) authorBookSlugs(authorSlugs ...string) []string {
	want := map[string]bool{}
	for _, sl := range authorSlugs {
		if sl = strings.TrimSpace(sl); sl != "" {
			want[sl] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	links, err := s.DB.ListAllBookAuthors()
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range links {
		if want[l.AuthorSlug] {
			out = append(out, l.BookSlug)
		}
	}
	return dedupStrings(out)
}

func (s *Server) syncAffectedBooksOrgState(slugs []string) {
	for _, sl := range dedupStrings(slugs) {
		b, err := s.DB.GetBook(sl)
		if err != nil || b == nil {
			continue
		}
		if s.Lib != nil {
			_ = s.Lib.SyncBookTomlOrgFields(sl, b.Author, b.Narrator, b.Series, b.SeriesIndex)
		}
		s.markPublishedM4BStale(sl)
	}
}

func (s *Server) handleUpdateSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		CoverPath   *string `json:"cover_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var affected []string
	if req.Name != nil {
		affected = s.seriesBookSlugs(slug)
	}
	row, err := s.DB.UpdateSeries(slug, req.Name, req.Description, req.CoverPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if row == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("series %q not found", slug))
		return
	}
	if req.Name != nil {
		s.syncAffectedBooksOrgState(affected)
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, row)
}

func (s *Server) handleDeleteSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	affected := s.seriesBookSlugs(slug)
	if err := s.DB.DeleteSeries(slug); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.syncAffectedBooksOrgState(affected)
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMergeSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	targetSlug := r.PathValue("slug")
	var req struct {
		SourceSlug string `json:"source_slug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sourceSlug := strings.TrimSpace(req.SourceSlug)
	affected := s.seriesBookSlugs(targetSlug, sourceSlug)
	merged, err := s.DB.MergeSeries(targetSlug, sourceSlug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.syncAffectedBooksOrgState(affected)
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, merged)
}

func (s *Server) handleSetSeriesBooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	var req struct {
		Books      []db.SeriesBookOrderEntry `json:"books"`
		ReplaceAll bool                      `json:"replace_all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	affected := s.seriesBookSlugs(slug)
	for _, b := range req.Books {
		affected = append(affected, b.BookSlug)
	}
	if err := s.DB.SetSeriesBooks(slug, req.Books, req.ReplaceAll); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.syncAffectedBooksOrgState(affected)
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSyncSeriesOrder(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if !s.Cfg.IsDiscoverEnabled() {
		writeErr(w, http.StatusNotFound, fmt.Errorf("online metadata lookup is disabled on this server"))
		return
	}
	if s.Discover == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("metadata lookup service is not configured"))
		return
	}
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sr, exists := snap.seriesBySlug[slug]
	if !exists {
		writeErr(w, http.StatusNotFound, fmt.Errorf("series %q not found", slug))
		return
	}
	entries := snap.seriesEntries[sr.ID]
	inputs := make([]model.SeriesOrderBookInput, 0, len(entries))
	for _, e := range entries {
		inputs = append(inputs, model.SeriesOrderBookInput{
			BookSlug:        e.Book.Slug,
			Title:           e.Book.Title,
			Author:          e.Book.Author,
			CurrentSequence: e.Sequence,
			CurrentYear:     e.Book.Year,
		})
	}
	preview, err := s.Discover.LookupSeriesOrder(r.Context(), sr.Name, inputs)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleBulkTagSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	sr, err := s.DB.GetSeriesBySlug(slug)
	if err != nil || sr == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("series %q not found", slug))
		return
	}
	var req struct {
		AddTags    []string `json:"add_tags"`
		RemoveTags []string `json:"remove_tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	links, err := s.DB.ListAllBookSeriesLinks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var slugs []string
	for _, l := range links {
		if l.SeriesID == sr.ID {
			slugs = append(slugs, l.BookSlug)
		}
	}
	n, err := s.DB.BulkAddRemoveBookTags(slugs, req.AddTags, req.RemoveTags)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": n})
}

func (s *Server) handleSetBookSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := fsutil.ValidateSlug(slug); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Series []db.BookSeriesInput `json:"series"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DB.SetBookSeriesMemberships(slug, req.Series); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.syncAffectedBooksOrgState([]string{slug})
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListCollections(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to list collections")
		return
	}
	out := make([]model.CollectionSummary, 0, len(snap.collectionsList))
	for _, c := range snap.collectionsList {
		cs, _, _, visible := snap.buildCollectionSummary(c, user)
		if visible {
			out = append(out, cs)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, map[string]any{"collections": out})
}

func (s *Server) handleGetCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to load collection")
		return
	}
	found, exists := snap.collectionBySlug[slug]
	if !exists {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	cs, memberSeries, standaloneBooks, visible := snap.buildCollectionSummary(found, user)
	if !visible {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if memberSeries == nil {
		memberSeries = []model.SeriesSummary{}
	}
	if standaloneBooks == nil {
		standaloneBooks = []db.BookRow{}
	}
	writeJSONCompressed(w, r, http.StatusOK, model.CollectionDetailResponse{
		Collection: cs,
		Series:     memberSeries,
		Books:      standaloneBooks,
	})
}

func (s *Server) canViewCollectionMeta(user auth.User, c *db.CollectionRow) bool {
	if c == nil {
		return false
	}
	if user.IsAdmin || c.OwnerUserID == user.ID {
		return true
	}
	if c.OwnerUserID != "" {
		return false
	}
	// For shelf-restricted readers, match GET /api/collections/{slug} visibility so mutating
	// endpoints cannot be used as a 403-vs-404 slug existence oracle on hidden shared collections.
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		return false
	}
	_, _, _, visible := snap.buildCollectionSummary(*c, user)
	return visible
}

func (s *Server) canEditCollection(user auth.User, c *db.CollectionRow) bool {
	if c == nil {
		return false
	}
	if c.OwnerUserID == "" {
		return user.IsAdmin
	}
	return c.OwnerUserID == user.ID
}

func (s *Server) filterVisibleSeriesIDs(user auth.User, ids []string) []string {
	if len(ids) == 0 || user.IsAdmin {
		return ids
	}
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := snap.seriesSummaries[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

const (
	maxPrivateCollectionsPerUser = 200
	maxCollectionBodyBytes       = 256 << 10
	maxCollectionRequestBooks    = 500
	maxCollectionRequestSeries   = 100
)

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func (s *Server) resolveCollectionBookSlugs(user auth.User, rawSlugs []string) []string {
	deduped := dedupStrings(rawSlugs)
	if len(deduped) == 0 {
		return nil
	}
	if user.IsAdmin {
		out := make([]string, 0, len(deduped))
		for _, bs := range deduped {
			if fsutil.ValidateSlug(bs) == nil {
				out = append(out, bs)
			}
		}
		return out
	}
	visible, err := s.visibleBooksForUser(user)
	if err != nil || len(visible) == 0 {
		return nil
	}
	visSet := make(map[string]struct{}, len(visible))
	for _, b := range visible {
		visSet[b.Slug] = struct{}{}
	}
	out := make([]string, 0, len(deduped))
	for _, bs := range deduped {
		if _, ok := visSet[bs]; ok {
			out = append(out, bs)
		}
	}
	return out
}

func (s *Server) resolveCollectionSeriesIDs(refs []string, allowID bool) []string {
	deduped := dedupStrings(refs)
	if len(deduped) == 0 {
		return nil
	}
	allSeries, err := s.DB.ListSeries()
	if err != nil || len(allSeries) == 0 {
		return nil
	}
	bySlug := make(map[string]string, len(allSeries))
	byID := make(map[string]string, len(allSeries))
	for _, sr := range allSeries {
		bySlug[sr.Slug] = sr.ID
		byID[sr.ID] = sr.ID
	}
	seen := make(map[string]struct{}, len(deduped))
	out := make([]string, 0, len(deduped))
	for _, ref := range deduped {
		id := bySlug[ref]
		if id == "" && allowID {
			id = byID[ref]
		}
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *Server) publishCollectionUpdated(ownerUserID string) {
	if s.Hub == nil {
		return
	}
	if ownerUserID != "" {
		s.Hub.Publish("library_updated", map[string]any{"slug": "*", "user_id": ownerUserID})
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
}

func (s *Server) handleCreateCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, maxCollectionBodyBytes)
	var req struct {
		Name            string   `json:"name"`
		Description     string   `json:"description"`
		Kind            string   `json:"kind"`
		CollapseOnShelf bool     `json:"collapse_on_shelf"`
		Shared          *bool    `json:"shared"`
		BookSlugs       []string `json:"book_slugs"`
		SeriesSlugs     []string `json:"series_slugs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.BookSlugs) > maxCollectionRequestBooks {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("too many books in request (max %d)", maxCollectionRequestBooks))
		return
	}
	if len(req.SeriesSlugs) > maxCollectionRequestSeries {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("too many series in request (max %d)", maxCollectionRequestSeries))
		return
	}
	ownerID := user.ID
	if user.IsAdmin && (req.Shared == nil || *req.Shared) {
		ownerID = ""
	}
	if ownerID != "" && !user.IsAdmin {
		if cnt, cErr := s.DB.CountPrivateCollectionsForUser(ownerID); cErr == nil && cnt >= maxPrivateCollectionsPerUser {
			writeErr(w, http.StatusTooManyRequests, fmt.Errorf("private collection limit reached"))
			return
		}
	}
	col, err := s.DB.CreateCollection(req.Name, req.Description, req.Kind, req.CollapseOnShelf, ownerID, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	seriesIDs := s.filterVisibleSeriesIDs(user, s.resolveCollectionSeriesIDs(req.SeriesSlugs, false))
	validBooks := s.resolveCollectionBookSlugs(user, req.BookSlugs)
	if len(validBooks) > 0 || len(seriesIDs) > 0 {
		if err := s.DB.AddCollectionItems(col.ID, validBooks, seriesIDs); err != nil {
			writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to add collection items")
			return
		}
	}
	s.publishCollectionUpdated(col.OwnerUserID)
	writeJSON(w, http.StatusCreated, col)
}

func (s *Server) handleUpdateCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	cur, err := s.DB.GetCollectionBySlug(slug)
	if err != nil || cur == nil || !s.canViewCollectionMeta(user, cur) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if !s.canEditCollection(user, cur) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to edit this collection"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCollectionBodyBytes)
	var req struct {
		Name            *string `json:"name"`
		Description     *string `json:"description"`
		Kind            *string `json:"kind"`
		CoverPath       *string `json:"cover_path"`
		CollapseOnShelf *bool   `json:"collapse_on_shelf"`
		Shared          *bool   `json:"shared"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var ownerUserID *string
	if req.Shared != nil {
		if *req.Shared {
			if !user.IsAdmin {
				writeErr(w, http.StatusForbidden, fmt.Errorf("only admins can share collections"))
				return
			}
			empty := ""
			ownerUserID = &empty
		} else {
			uid := user.ID
			ownerUserID = &uid
		}
	}
	coverPath := req.CoverPath
	if !user.IsAdmin {
		coverPath = nil
	}
	updated, err := s.DB.UpdateCollection(slug, req.Name, req.Description, req.Kind, coverPath, req.CollapseOnShelf, ownerUserID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if cur.OwnerUserID == "" || updated.OwnerUserID == "" {
		s.publishCollectionUpdated("")
	} else {
		s.publishCollectionUpdated(updated.OwnerUserID)
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	cur, err := s.DB.GetCollectionBySlug(slug)
	if err != nil || cur == nil || !s.canViewCollectionMeta(user, cur) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if !s.canEditCollection(user, cur) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to delete this collection"))
		return
	}
	if err := s.DB.DeleteCollection(slug); err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to delete collection")
		return
	}
	s.publishCollectionUpdated(cur.OwnerUserID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleModifyCollectionItems(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	cur, err := s.DB.GetCollectionBySlug(slug)
	if err != nil || cur == nil || !s.canViewCollectionMeta(user, cur) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if !s.canEditCollection(user, cur) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to modify this collection"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCollectionBodyBytes)
	var req struct {
		Books       []string `json:"books"`
		Series      []string `json:"series"`       // series slugs or IDs
		RemoveBooks []string `json:"remove_books"` // convenience for single PATCH/POST
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Books) > maxCollectionRequestBooks || len(req.RemoveBooks) > maxCollectionRequestBooks {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("too many books in request (max %d)", maxCollectionRequestBooks))
		return
	}
	if len(req.Series) > maxCollectionRequestSeries {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("too many series in request (max %d)", maxCollectionRequestSeries))
		return
	}

	if r.Method == http.MethodDelete {
		if err := s.DB.RemoveCollectionItems(cur.ID, dedupStrings(req.Books), s.resolveCollectionSeriesIDs(req.Series, true)); err != nil {
			writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to update collection items")
			return
		}
	} else {
		allowedBooks := s.resolveCollectionBookSlugs(user, req.Books)
		seriesIDs := s.filterVisibleSeriesIDs(user, s.resolveCollectionSeriesIDs(req.Series, true))
		if err := s.DB.AddCollectionItems(cur.ID, allowedBooks, seriesIDs); err != nil {
			writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to update collection items")
			return
		}
		if removeBooks := dedupStrings(req.RemoveBooks); len(removeBooks) > 0 {
			if err := s.DB.RemoveCollectionItems(cur.ID, removeBooks, nil); err != nil {
				writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to update collection items")
				return
			}
		}
	}
	s.publishCollectionUpdated(cur.OwnerUserID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleBulkTagCollection(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	found, exists := snap.collectionBySlug[slug]
	if !exists {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	var req struct {
		AddTags    []string `json:"add_tags"`
		RemoveTags []string `json:"remove_tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cs, _, _, _ := snap.buildCollectionSummary(found, user)
	n, err := s.DB.BulkAddRemoveBookTags(cs.MemberBookSlugs, req.AddTags, req.RemoveTags)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": n})
}

func (s *Server) handleListAuthors(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to list authors")
		return
	}
	out := make([]model.AuthorSummary, 0, len(snap.authorsList))
	for _, a := range snap.authorsList {
		as, _, _, _ := snap.buildAuthorSummary(a)
		if as.BookCount > 0 {
			out = append(out, as)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, map[string]any{"authors": out})
}

func (s *Server) handleGetAuthor(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeSafeErr(w, http.StatusInternalServerError, user, err, "failed to load author")
		return
	}
	found, exists := snap.authorBySlug[slug]
	if !exists {
		writeErr(w, http.StatusNotFound, fmt.Errorf("author %q not found", slug))
		return
	}
	as, authorSeries, standalone, allBooks := snap.buildAuthorSummary(found)
	if as.BookCount == 0 && !user.IsAdmin {
		writeErr(w, http.StatusNotFound, fmt.Errorf("author %q not found", slug))
		return
	}
	if authorSeries == nil {
		authorSeries = []model.SeriesSummary{}
	}
	if standalone == nil {
		standalone = []db.BookRow{}
	}
	if allBooks == nil {
		allBooks = []db.BookRow{}
	}
	writeJSONCompressed(w, r, http.StatusOK, model.AuthorDetailResponse{
		Author:          as,
		Series:          authorSeries,
		StandaloneBooks: standalone,
		AllBooks:        allBooks,
	})
}

func (s *Server) handleUpdateAuthor(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	var req struct {
		Name *string `json:"name"`
		Bio  *string `json:"bio"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var affected []string
	if req.Name != nil {
		affected = s.authorBookSlugs(slug)
	}
	updated, err := s.DB.UpdateAuthor(slug, req.Name, req.Bio)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if updated == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("author %q not found", slug))
		return
	}
	if req.Name != nil {
		s.syncAffectedBooksOrgState(affected)
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleMergeAuthor(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	targetSlug := r.PathValue("slug")
	var req struct {
		SourceSlug string `json:"source_slug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sourceSlug := strings.TrimSpace(req.SourceSlug)
	affected := s.authorBookSlugs(targetSlug, sourceSlug)
	merged, err := s.DB.MergeAuthors(targetSlug, sourceSlug)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.syncAffectedBooksOrgState(affected)
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, merged)
}

func (s *Server) handleSwapAuthorToNarrator(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	var req struct {
		ReplacementAuthor string `json:"replacement_author"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	affected := s.authorBookSlugs(slug)
	n, err := s.DB.SwapAuthorToNarrator(slug, req.ReplacementAuthor)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.syncAffectedBooksOrgState(affected)
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": n})
}

func (s *Server) applyBulkBookMetadataPatch(slug string, patch library.BookConfigPatch, fallbackDB db.BookMetadataUpdate) error {
	if s.Lib != nil {
		if dir, err := s.Lib.BookDir(slug); err == nil {
			if _, stErr := os.Stat(filepath.Join(dir, "book.toml")); stErr == nil {
				if _, err := s.Lib.UpdateBookConfig(slug, patch); err != nil {
					return err
				}
				s.markPublishedM4BStale(slug)
				return nil
			}
		}
	}
	if err := s.DB.UpdateBookMetadataInDB(slug, fallbackDB); err != nil {
		return err
	}
	s.markPublishedM4BStale(slug)
	return nil
}

func (s *Server) applyBulkBookGenreUpdate(slug, nextGenre string) error {
	return s.applyBulkBookMetadataPatch(
		slug,
		library.BookConfigPatch{Genre: &nextGenre},
		db.BookMetadataUpdate{Genre: &nextGenre},
	)
}

func (s *Server) handleBulkBooksOrganize(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Slugs          []string `json:"slugs"`
		Action         string   `json:"action"` // set_series | clear_series | add_collection | remove_collection | set_author | swap_author_narrator | set_genre | add_genres | remove_genres | clear_genre | add_tags | remove_tags
		SeriesName     string   `json:"series_name"`
		AutoNumber     bool     `json:"auto_number"`
		StartIndex     float64  `json:"start_index"`
		CollectionSlug string   `json:"collection_slug"`
		CollectionName string   `json:"collection_name"`
		Author         string   `json:"author"`
		Narrator       string   `json:"narrator"`
		Genre          string   `json:"genre"`
		Genres         []string `json:"genres"`
		Tags           []string `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Slugs) == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("select at least one book"))
		return
	}
	for _, sl := range req.Slugs {
		if err := fsutil.ValidateSlug(sl); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}

	updated := 0
	var createdSeriesSlug string
	var createdColSlug string

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "set_series":
		name := strings.TrimSpace(req.SeriesName)
		if name == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("series_name is required"))
			return
		}
		sr, err := s.DB.CreateSeries(name, "")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		createdSeriesSlug = sr.Slug
		start := req.StartIndex
		if start <= 0 {
			start = 1
		}
		entries := make([]db.SeriesBookOrderEntry, 0, len(req.Slugs))
		seq := start
		for _, sl := range req.Slugs {
			var idx float64
			if req.AutoNumber {
				if b, _ := s.DB.GetBook(sl); b != nil {
					if b.SeriesIndex > 0 && textnorm.NormalizeSeriesKey(b.Series) == sr.NormKey {
						idx = b.SeriesIndex
					} else if _, _, pn, ok := scanner.ParseSeriesFromTitle(b.Title); ok && pn > 0 {
						idx = pn
					} else if n, _, ok := scanner.ParseLeadingNumberedTitle(b.Title); ok && n > 0 {
						idx = n
					}
				}
				if idx <= 0 {
					idx = seq
				}
				seq = idx + 1
			}
			entries = append(entries, db.SeriesBookOrderEntry{BookSlug: sl, Sequence: idx})
		}
		if err := s.DB.SetSeriesBooks(sr.Slug, entries, false); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, e := range entries {
			if s.Lib != nil {
				if dir, dErr := s.Lib.BookDir(e.BookSlug); dErr == nil {
					if _, stErr := os.Stat(filepath.Join(dir, "book.toml")); stErr == nil {
						seriesName := sr.Name
						seq := e.Sequence
						if _, uErr := s.Lib.UpdateBookConfig(e.BookSlug, library.BookConfigPatch{
							Series:      &seriesName,
							SeriesIndex: &seq,
						}); uErr != nil {
							log.Printf("[organize] sync book.toml series for %s: %v", e.BookSlug, uErr)
						}
					}
				}
			}
			s.markPublishedM4BStale(e.BookSlug)
		}
		updated = len(entries)

	case "clear_series":
		for _, sl := range req.Slugs {
			if err := s.applyBulkBookMetadataPatch(
				sl,
				library.BookConfigPatch{ClearSeries: true},
				db.BookMetadataUpdate{ClearSeries: true},
			); err == nil {
				updated++
			}
		}

	case "add_collection":
		var col *db.CollectionRow
		var err error
		if strings.TrimSpace(req.CollectionSlug) != "" {
			col, err = s.DB.GetCollectionBySlug(strings.TrimSpace(req.CollectionSlug))
		} else if strings.TrimSpace(req.CollectionName) != "" {
			col, err = s.DB.CreateCollection(strings.TrimSpace(req.CollectionName), "", "manual", false, "", false)
		}
		if err != nil || col == nil || !s.canViewCollectionMeta(user, col) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("collection not found or invalid"))
			return
		}
		if !s.canEditCollection(user, col) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to modify this collection"))
			return
		}
		if err := s.DB.AddCollectionItems(col.ID, req.Slugs, nil); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		createdColSlug = col.Slug
		updated = len(req.Slugs)

	case "remove_collection":
		col, err := s.DB.GetCollectionBySlug(strings.TrimSpace(req.CollectionSlug))
		if err != nil || col == nil || !s.canViewCollectionMeta(user, col) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("collection not found"))
			return
		}
		if !s.canEditCollection(user, col) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to modify this collection"))
			return
		}
		if err := s.DB.RemoveCollectionItems(col.ID, req.Slugs, nil); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		updated = len(req.Slugs)

	case "set_author":
		authStr := strings.TrimSpace(req.Author)
		narrStr := strings.TrimSpace(req.Narrator)
		for _, sl := range req.Slugs {
			upd := db.BookMetadataUpdate{}
			patch := library.BookConfigPatch{}
			if authStr != "" {
				a := authStr
				upd.Author = &a
				patch.Author = &a
			}
			if narrStr != "" {
				n := narrStr
				upd.Narrator = &n
				patch.Narrator = &n
			}
			if upd.Author == nil && upd.Narrator == nil {
				continue
			}
			if err := s.applyBulkBookMetadataPatch(sl, patch, upd); err == nil {
				updated++
			}
		}

	case "swap_author_narrator":
		for _, sl := range req.Slugs {
			b, _ := s.DB.GetBook(sl)
			if b == nil {
				continue
			}
			newAuth := strings.TrimSpace(req.Author)
			if newAuth == "" {
				newAuth = b.Narrator
			}
			newNarr := b.Author
			if err := s.applyBulkBookMetadataPatch(
				sl,
				library.BookConfigPatch{Author: &newAuth, Narrator: &newNarr},
				db.BookMetadataUpdate{Author: &newAuth, Narrator: &newNarr},
			); err == nil {
				updated++
			}
		}

	case "set_genre":
		rawGenres := append([]string{}, req.Genres...)
		if strings.TrimSpace(req.Genre) != "" {
			rawGenres = append(rawGenres, req.Genre)
		}
		cleanGenre := textnorm.FormatGenres(rawGenres)
		if cleanGenre == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("genre is required"))
			return
		}
		for _, sl := range req.Slugs {
			if err := s.applyBulkBookGenreUpdate(sl, cleanGenre); err == nil {
				updated++
			}
		}

	case "add_genres":
		rawGenres := append([]string{}, req.Genres...)
		if strings.TrimSpace(req.Genre) != "" {
			rawGenres = append(rawGenres, req.Genre)
		}
		addList := textnorm.ParseGenres(strings.Join(rawGenres, ", "))
		if len(addList) == 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("at least one valid genre is required"))
			return
		}
		for _, sl := range req.Slugs {
			b, _ := s.DB.GetBook(sl)
			if b == nil {
				continue
			}
			nextGenre := textnorm.MergeBookGenres(b.Genre, addList, nil)
			if err := s.applyBulkBookGenreUpdate(sl, nextGenre); err == nil {
				updated++
			}
		}

	case "remove_genres":
		rawGenres := append([]string{}, req.Genres...)
		if strings.TrimSpace(req.Genre) != "" {
			rawGenres = append(rawGenres, req.Genre)
		}
		var remList []string
		for _, rg := range rawGenres {
			if parsed := textnorm.ParseGenres(rg); len(parsed) > 0 {
				remList = append(remList, parsed...)
			} else if t := strings.TrimSpace(rg); t != "" {
				remList = append(remList, t)
			}
		}
		if len(remList) == 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("at least one genre is required"))
			return
		}
		for _, sl := range req.Slugs {
			b, _ := s.DB.GetBook(sl)
			if b == nil {
				continue
			}
			nextGenre := textnorm.MergeBookGenres(b.Genre, nil, remList)
			if err := s.applyBulkBookGenreUpdate(sl, nextGenre); err == nil {
				updated++
			}
		}

	case "clear_genre":
		for _, sl := range req.Slugs {
			if err := s.applyBulkBookGenreUpdate(sl, ""); err == nil {
				updated++
			}
		}

	case "add_tags":
		n, err := s.DB.BulkAddRemoveBookTags(req.Slugs, req.Tags, nil)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		updated = n

	case "remove_tags":
		n, err := s.DB.BulkAddRemoveBookTags(req.Slugs, nil, req.Tags)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		updated = n

	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unsupported bulk action %q", req.Action))
		return
	}

	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"updated":         updated,
		"series_slug":     createdSeriesSlug,
		"collection_slug": createdColSlug,
	})
}

func (s *Server) handleCleanupSuggestions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	suggs, err := scanner.DetectCleanupSuggestions(s.DB)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"suggestions": suggs})
}

func (s *Server) handleReorganizeLibraries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	sum, err := scanner.ReorganizeLibraryMetadata(s.DB)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if s.Hub != nil && (sum.BooksUpdated > 0 || sum.CollectionsCreated > 0) {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": sum})
}
