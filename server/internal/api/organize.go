package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/discover"
	"github.com/varrovox/varrovox/server/internal/library"
	"github.com/varrovox/varrovox/server/internal/scanner"
)

type SeriesSummary struct {
	ID               string   `json:"id"`
	Slug             string   `json:"slug"`
	Name             string   `json:"name"`
	SortName         string   `json:"sort_name"`
	Description      string   `json:"description,omitempty"`
	CoverPath        string   `json:"cover_path,omitempty"`
	BookCount        int      `json:"book_count"`
	ReadCount        int      `json:"read_count"`
	InProgressCount  int      `json:"in_progress_count"`
	TotalDurationMS  int64    `json:"total_duration_ms"`
	Authors          []string `json:"authors"`
	SampleCovers     []string `json:"sample_covers"`
	SampleBookSlugs  []string `json:"sample_book_slugs"`
	MemberBookSlugs  []string `json:"member_book_slugs"`
	NextBookSlug     string   `json:"next_book_slug,omitempty"`
	NextBookTitle    string   `json:"next_book_title,omitempty"`
	NextBookSequence float64  `json:"next_book_sequence,omitempty"`
	NextBookInProg   bool     `json:"next_book_in_progress,omitempty"`
	LastReadAt       string   `json:"last_read_at,omitempty"`
	LatestAddedAt    string   `json:"latest_added_at,omitempty"`
	Tags             []string `json:"tags"`
}

type SeriesBookEntry struct {
	Book          db.BookRow `json:"book"`
	Sequence      float64    `json:"sequence"`
	SequenceLabel string     `json:"sequence_label,omitempty"`
	IsPrimary     bool       `json:"is_primary"`
}

type SeriesDetailResponse struct {
	Series      SeriesSummary      `json:"series"`
	Books       []SeriesBookEntry  `json:"books"`
	Collections []db.CollectionRow `json:"collections"`
}

type CollectionSummary struct {
	ID                string   `json:"id"`
	Slug              string   `json:"slug"`
	Name              string   `json:"name"`
	SortName          string   `json:"sort_name"`
	Description       string   `json:"description,omitempty"`
	CoverPath         string   `json:"cover_path,omitempty"`
	Kind              string   `json:"kind"`
	CollapseOnShelf   bool     `json:"collapse_on_shelf"`
	OwnerUserID       string   `json:"owner_user_id,omitempty"`
	IsShared          bool     `json:"is_shared"`
	CanEdit           bool     `json:"can_edit"`
	BookCount         int      `json:"book_count"`
	DirectBookCount   int      `json:"direct_book_count"`
	SeriesCount       int      `json:"series_count"`
	ReadCount         int      `json:"read_count"`
	TotalDurationMS   int64    `json:"total_duration_ms"`
	SampleCovers      []string `json:"sample_covers"`
	MemberBookSlugs   []string `json:"member_book_slugs"`
	MemberSeriesSlugs []string `json:"member_series_slugs"`
	LastReadAt        string   `json:"last_read_at,omitempty"`
	LatestAddedAt     string   `json:"latest_added_at,omitempty"`
	Tags              []string `json:"tags"`
}

type CollectionDetailResponse struct {
	Collection CollectionSummary `json:"collection"`
	Series     []SeriesSummary   `json:"series"`
	Books      []db.BookRow      `json:"books"`
}

type AuthorSummary struct {
	ID              string   `json:"id"`
	Slug            string   `json:"slug"`
	Name            string   `json:"name"`
	SortName        string   `json:"sort_name"`
	Bio             string   `json:"bio,omitempty"`
	BookCount       int      `json:"book_count"`
	SeriesCount     int      `json:"series_count"`
	ReadCount       int      `json:"read_count"`
	TotalDurationMS int64    `json:"total_duration_ms"`
	SeriesNames     []string `json:"series_names"`
	SeriesSlugs     []string `json:"series_slugs"`
	SampleCovers    []string `json:"sample_covers"`
	MemberBookSlugs []string `json:"member_book_slugs"`
}

type AuthorDetailResponse struct {
	Author          AuthorSummary   `json:"author"`
	Series          []SeriesSummary `json:"series"`
	StandaloneBooks []db.BookRow    `json:"standalone_books"`
	AllBooks        []db.BookRow    `json:"all_books"`
}

type orgSnapshot struct {
	booksBySlug      map[string]db.BookRow
	seriesList       []db.SeriesRow
	seriesByID       map[string]db.SeriesRow
	seriesBySlug     map[string]db.SeriesRow
	bookSeriesLinks  []db.BookSeriesLink
	seriesEntries    map[string][]SeriesBookEntry // seriesID -> sorted visible entries
	seriesSummaries  map[string]SeriesSummary     // seriesID -> summary
	authorsList      []db.AuthorRow
	authorByID       map[string]db.AuthorRow
	bookAuthorLinks  []db.BookAuthorLink
	collectionsList  []db.CollectionRow
	collectionItems  []db.CollectionItemRow
}

func isBookFinished(b db.BookRow) bool {
	return b.Progress != nil && b.Progress.FinishedAt != ""
}

func isBookInProgress(b db.BookRow) bool {
	return b.Progress != nil && b.Progress.UpdatedAt != "" && b.Progress.FinishedAt == ""
}

func (s *Server) buildOrgSnapshot(user auth.User) (*orgSnapshot, error) {
	allBooks, err := s.DB.ListBooksForUser(user.ID)
	if err != nil {
		return nil, err
	}
	booksBySlug := make(map[string]db.BookRow, len(allBooks))
	for _, b := range allBooks {
		if user.CanAccessTags(b.Tags) {
			booksBySlug[b.Slug] = b
		}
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
	seriesEntries := map[string][]SeriesBookEntry{}
	for _, l := range bsLinks {
		b, ok := booksBySlug[l.BookSlug]
		if !ok {
			continue
		}
		seriesEntries[l.SeriesID] = append(seriesEntries[l.SeriesID], SeriesBookEntry{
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

	seriesSummaries := make(map[string]SeriesSummary, len(seriesList))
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
	authorByID := make(map[string]db.AuthorRow, len(authorsList))
	for _, a := range authorsList {
		authorByID[a.ID] = a
	}
	baLinks, err := s.DB.ListAllBookAuthors()
	if err != nil {
		return nil, err
	}

	colsList, err := s.DB.ListCollectionsForUser(user.ID)
	if err != nil {
		return nil, err
	}
	colItems, err := s.DB.ListAllCollectionItems()
	if err != nil {
		return nil, err
	}

	return &orgSnapshot{
		booksBySlug:     booksBySlug,
		seriesList:      seriesList,
		seriesByID:      seriesByID,
		seriesBySlug:    seriesBySlug,
		bookSeriesLinks: bsLinks,
		seriesEntries:   seriesEntries,
		seriesSummaries: seriesSummaries,
		authorsList:     authorsList,
		authorByID:      authorByID,
		bookAuthorLinks: baLinks,
		collectionsList: colsList,
		collectionItems: colItems,
	}, nil
}

func buildSeriesSummary(sr db.SeriesRow, entries []SeriesBookEntry) SeriesSummary {
	sum := SeriesSummary{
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
	var inProgEntry *SeriesBookEntry
	var firstUnreadEntry *SeriesBookEntry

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

func (snap *orgSnapshot) buildCollectionSummary(c db.CollectionRow, user auth.User) (CollectionSummary, []SeriesSummary, []db.BookRow, bool) {
	canEdit := (c.OwnerUserID == "" && user.IsAdmin) || (c.OwnerUserID != "" && c.OwnerUserID == user.ID)
	cs := CollectionSummary{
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

	var memberSeries []SeriesSummary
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

func addBookToCollectionStats(cs *CollectionSummary, b db.BookRow, tagSeen map[string]bool) {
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

func (snap *orgSnapshot) buildAuthorSummary(a db.AuthorRow) (AuthorSummary, []SeriesSummary, []db.BookRow, []db.BookRow) {
	as := AuthorSummary{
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
	var authorSeries []SeriesSummary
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

	// 1. Primary series navigation (prev/next visible book in sequence order).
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
				nav := &library.SeriesNavSummary{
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

	// 2. Visible collections containing this book directly or via any of its series.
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

// --- Series HTTP Handlers ---

func (s *Server) handleListSeries(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]SeriesSummary, 0, len(snap.seriesSummaries))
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
		writeErr(w, http.StatusInternalServerError, err)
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
	writeJSONCompressed(w, r, http.StatusOK, SeriesDetailResponse{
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
	row, err := s.DB.UpdateSeries(slug, req.Name, req.Description, req.CoverPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if row == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("series %q not found", slug))
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, row)
}

func (s *Server) handleDeleteSeries(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	if err := s.DB.DeleteSeries(slug); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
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
	merged, err := s.DB.MergeSeries(targetSlug, strings.TrimSpace(req.SourceSlug))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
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
	if err := s.DB.SetSeriesBooks(slug, req.Books, req.ReplaceAll); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSyncSeriesOrder(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r)
	if !ok {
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
	inputs := make([]discover.SeriesOrderBookInput, 0, len(entries))
	for _, e := range entries {
		inputs = append(inputs, discover.SeriesOrderBookInput{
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
	if err := library.ValidateSlug(slug); err != nil {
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
	s.Hub.Publish("library_updated", map[string]string{"slug": slug})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Collections HTTP Handlers ---

func (s *Server) handleListCollections(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]CollectionSummary, 0, len(snap.collectionsList))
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
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var found *db.CollectionRow
	for i := range snap.collectionsList {
		if snap.collectionsList[i].Slug == slug {
			found = &snap.collectionsList[i]
			break
		}
	}
	if found == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	cs, memberSeries, standaloneBooks, visible := snap.buildCollectionSummary(*found, user)
	if !visible {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if memberSeries == nil {
		memberSeries = []SeriesSummary{}
	}
	if standaloneBooks == nil {
		standaloneBooks = []db.BookRow{}
	}
	writeJSONCompressed(w, r, http.StatusOK, CollectionDetailResponse{
		Collection: cs,
		Series:     memberSeries,
		Books:      standaloneBooks,
	})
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

func (s *Server) handleCreateCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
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
	ownerID := user.ID
	if user.IsAdmin && (req.Shared == nil || *req.Shared) {
		ownerID = ""
	}
	col, err := s.DB.CreateCollection(req.Name, req.Description, req.Kind, req.CollapseOnShelf, ownerID, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var seriesIDs []string
	for _, ss := range req.SeriesSlugs {
		if sr, _ := s.DB.GetSeriesBySlug(ss); sr != nil {
			seriesIDs = append(seriesIDs, sr.ID)
		}
	}
	validBooks := make([]string, 0, len(req.BookSlugs))
	for _, bs := range req.BookSlugs {
		if s.canAccessSlug(user, bs) {
			validBooks = append(validBooks, bs)
		}
	}
	if len(validBooks) > 0 || len(seriesIDs) > 0 {
		_ = s.DB.AddCollectionItems(col.ID, validBooks, seriesIDs)
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusCreated, col)
}

func (s *Server) handleUpdateCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	cur, err := s.DB.GetCollectionBySlug(slug)
	if err != nil || cur == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if !s.canEditCollection(user, cur) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to edit this collection"))
		return
	}
	var req struct {
		Name            *string `json:"name"`
		Description     *string `json:"description"`
		Kind            *string `json:"kind"`
		CoverPath       *string `json:"cover_path"`
		CollapseOnShelf *bool   `json:"collapse_on_shelf"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	updated, err := s.DB.UpdateCollection(slug, req.Name, req.Description, req.Kind, req.CoverPath, req.CollapseOnShelf)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteCollection(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	cur, err := s.DB.GetCollectionBySlug(slug)
	if err != nil || cur == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if !s.canEditCollection(user, cur) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to delete this collection"))
		return
	}
	if err := s.DB.DeleteCollection(slug); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleModifyCollectionItems(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	slug := r.PathValue("slug")
	cur, err := s.DB.GetCollectionBySlug(slug)
	if err != nil || cur == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("collection %q not found", slug))
		return
	}
	if !s.canEditCollection(user, cur) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("not permitted to modify this collection"))
		return
	}
	var req struct {
		Books       []string `json:"books"`
		Series      []string `json:"series"`       // series slugs or IDs
		RemoveBooks []string `json:"remove_books"` // convenience for single PATCH/POST
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	resolveSeriesIDs := func(refs []string) []string {
		var ids []string
		for _, ref := range refs {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			if sr, _ := s.DB.GetSeriesBySlug(ref); sr != nil {
				ids = append(ids, sr.ID)
			} else if sr, _ := s.DB.GetSeriesByID(ref); sr != nil {
				ids = append(ids, sr.ID)
			}
		}
		return ids
	}

	if r.Method == http.MethodDelete {
		if err := s.DB.RemoveCollectionItems(cur.ID, req.Books, resolveSeriesIDs(req.Series)); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		allowedBooks := make([]string, 0, len(req.Books))
		for _, bs := range req.Books {
			if s.canAccessSlug(user, bs) {
				allowedBooks = append(allowedBooks, bs)
			}
		}
		if err := s.DB.AddCollectionItems(cur.ID, allowedBooks, resolveSeriesIDs(req.Series)); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if len(req.RemoveBooks) > 0 {
			_ = s.DB.RemoveCollectionItems(cur.ID, req.RemoveBooks, nil)
		}
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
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
	var found *db.CollectionRow
	for i := range snap.collectionsList {
		if snap.collectionsList[i].Slug == slug {
			found = &snap.collectionsList[i]
			break
		}
	}
	if found == nil {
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
	cs, _, _, _ := snap.buildCollectionSummary(*found, user)
	n, err := s.DB.BulkAddRemoveBookTags(cs.MemberBookSlugs, req.AddTags, req.RemoveTags)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": n})
}

// --- Authors HTTP Handlers ---

func (s *Server) handleListAuthors(w http.ResponseWriter, r *http.Request) {
	user := auth.FromContext(r.Context())
	snap, err := s.buildOrgSnapshot(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]AuthorSummary, 0, len(snap.authorsList))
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
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var found *db.AuthorRow
	for i := range snap.authorsList {
		if snap.authorsList[i].Slug == slug {
			found = &snap.authorsList[i]
			break
		}
	}
	if found == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("author %q not found", slug))
		return
	}
	as, authorSeries, standalone, allBooks := snap.buildAuthorSummary(*found)
	if as.BookCount == 0 && !user.IsAdmin {
		writeErr(w, http.StatusNotFound, fmt.Errorf("author %q not found", slug))
		return
	}
	if authorSeries == nil {
		authorSeries = []SeriesSummary{}
	}
	if standalone == nil {
		standalone = []db.BookRow{}
	}
	if allBooks == nil {
		allBooks = []db.BookRow{}
	}
	writeJSONCompressed(w, r, http.StatusOK, AuthorDetailResponse{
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
	updated, err := s.DB.UpdateAuthor(slug, req.Name, req.Bio)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if updated == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("author %q not found", slug))
		return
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
	merged, err := s.DB.MergeAuthors(targetSlug, strings.TrimSpace(req.SourceSlug))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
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
	n, err := s.DB.SwapAuthorToNarrator(slug, req.ReplacementAuthor)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": n})
}

// --- Bulk Organize & Cleanup Handlers ---

func (s *Server) applyBulkBookGenreUpdate(slug, nextGenre string) error {
	if s.Lib != nil {
		if _, err := s.Lib.UpdateBookConfig(slug, library.BookConfigPatch{Genre: &nextGenre}); err != nil {
			return err
		}
		if pub, _ := s.DB.GetPublishedExport(slug, "m4b"); pub != nil && s.Lib.IsPathInsidePublishDir(pub.DestPath) {
			if s.Jobs != nil {
				s.Jobs.BumpPublishGen(slug)
			}
			_ = s.DB.MarkPublishedExportStale(slug, "m4b", true)
		}
		return nil
	}
	return s.DB.UpdateBookMetadataInDB(slug, db.BookMetadataUpdate{Genre: &nextGenre})
}

func (s *Server) handleBulkBooksOrganize(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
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
		if err := library.ValidateSlug(sl); err != nil {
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
					if b.SeriesIndex > 0 && db.NormalizeSeriesKey(b.Series) == sr.NormKey {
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
		updated = len(entries)

	case "clear_series":
		for _, sl := range req.Slugs {
			if err := s.DB.UpdateBookMetadataInDB(sl, db.BookMetadataUpdate{ClearSeries: true}); err == nil {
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
		if err != nil || col == nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("collection not found or invalid"))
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
		if err != nil || col == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("collection not found"))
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
			if authStr != "" {
				a := authStr
				upd.Author = &a
			}
			if narrStr != "" {
				n := narrStr
				upd.Narrator = &n
			}
			if upd.Author == nil && upd.Narrator == nil {
				continue
			}
			if err := s.DB.UpdateBookMetadataInDB(sl, upd); err == nil {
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
			if err := s.DB.UpdateBookMetadataInDB(sl, db.BookMetadataUpdate{
				Author:   &newAuth,
				Narrator: &newNarr,
			}); err == nil {
				updated++
			}
		}

	case "set_genre":
		rawGenres := append([]string{}, req.Genres...)
		if strings.TrimSpace(req.Genre) != "" {
			rawGenres = append(rawGenres, req.Genre)
		}
		cleanGenre := db.FormatGenres(rawGenres)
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
		addList := db.ParseGenres(strings.Join(rawGenres, ", "))
		if len(addList) == 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("at least one valid genre is required"))
			return
		}
		for _, sl := range req.Slugs {
			b, _ := s.DB.GetBook(sl)
			if b == nil {
				continue
			}
			nextGenre := db.MergeBookGenres(b.Genre, addList, nil)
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
			if parsed := db.ParseGenres(rg); len(parsed) > 0 {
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
			nextGenre := db.MergeBookGenres(b.Genre, nil, remList)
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
	if s.Scanner == nil {
		sc := scanner.NewService(s.DB, s.Cfg.BooksDir, s.Cfg.CacheDir, s.Hub, 0)
		suggs, err := sc.DetectCleanupSuggestions()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"suggestions": suggs})
		return
	}
	suggs, err := s.Scanner.DetectCleanupSuggestions()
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
	sc := s.Scanner
	if sc == nil {
		sc = scanner.NewService(s.DB, s.Cfg.BooksDir, s.Cfg.CacheDir, s.Hub, 0)
	}
	sum, err := sc.ReorganizeLibraryMetadata()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": sum})
}
