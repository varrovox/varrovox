package api

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/auth"
	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type opdsFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	XMLNS   string      `xml:"xmlns:dc,attr"`
	OPDS    string      `xml:"xmlns:opds,attr"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Author  opdsAuthor  `xml:"author"`
	Links   []opdsLink  `xml:"link"`
	Entries []opdsEntry `xml:"entry"`
}

type opdsAuthor struct {
	Name string `xml:"name"`
}

type opdsLink struct {
	Rel        string `xml:"rel,attr"`
	Href       string `xml:"href,attr"`
	Type       string `xml:"type,attr"`
	Title      string `xml:"title,attr,omitempty"`
	FacetGroup string `xml:"opds:facetGroup,attr,omitempty"`
}

type opdsEntry struct {
	ID      string     `xml:"id"`
	Title   string     `xml:"title"`
	Updated string     `xml:"updated"`
	Author  opdsAuthor `xml:"author"`
	Summary string     `xml:"summary,omitempty"`
	Links   []opdsLink `xml:"link"`
}

const (
	opdsAcqType = "application/atom+xml;profile=opds-catalog;kind=acquisition"
	opdsNavType = "application/atom+xml;profile=opds-catalog;kind=navigation"
)

func (s *Server) authOPDS(w http.ResponseWriter, r *http.Request) (auth.User, string, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !s.checkAuthRateLimit(w, r) {
		return auth.User{}, "", false
	}
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		_, pass, ok := r.BasicAuth()
		if ok {
			token = strings.TrimSpace(pass)
		}
	}
	u, ok := s.authBySyncToken(token)
	if !ok {
		s.recordAuthFailure(r)
		w.Header().Set("WWW-Authenticate", `Basic realm="Varrovox OPDS"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return auth.User{}, "", false
	}
	return u, token, true
}

func writeOPDSFeed(w http.ResponseWriter, feed opdsFeed, feedType string) {
	raw, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", feedType+";charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(raw)
}

func opdsEntryForBook(base, now string, b db.BookRow, titlePrefix string) opdsEntry {
	updated := b.UpdatedAt
	if updated == "" {
		updated = now
	}
	author := b.Author
	if author == "" {
		author = "Unknown"
	}
	slugEsc := url.PathEscape(b.Slug)
	links := []opdsLink{
		{
			Rel:   "http://opds-spec.org/acquisition",
			Href:  fmt.Sprintf("%s/books/%s/download", base, slugEsc),
			Type:  "application/epub+zip",
			Title: "Download EPUB",
		},
	}
	if b.CoverPath != "" {
		coverURL := fmt.Sprintf("%s/books/%s/cover", base, slugEsc)
		links = append(links,
			opdsLink{Rel: "http://opds-spec.org/image", Href: coverURL, Type: "image/jpeg"},
			opdsLink{Rel: "http://opds-spec.org/image/thumbnail", Href: coverURL, Type: "image/jpeg"},
		)
	}
	title := b.Title
	if titlePrefix != "" {
		title = titlePrefix + title
	}
	summary := b.Subtitle
	if summary == "" && b.Series != "" {
		if b.SeriesIndex > 0 {
			summary = fmt.Sprintf("%s #%g", b.Series, b.SeriesIndex)
		} else {
			summary = b.Series
		}
	}
	return opdsEntry{
		ID:      "urn:varrovox:book:" + b.Slug,
		Title:   title,
		Updated: updated,
		Author:  opdsAuthor{Name: author},
		Summary: summary,
		Links:   links,
	}
}

func (s *Server) handleOPDSFeed(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	books, err := s.visibleBooksForUser(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)

	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:catalog",
		Title:   "Varrovox Library",
		Updated: now,
		Author:  opdsAuthor{Name: "Varrovox"},
		Links: []opdsLink{
			{Rel: "self", Href: base, Type: opdsAcqType},
			{Rel: "start", Href: base, Type: opdsAcqType},
			{Rel: "http://opds-spec.org/facet", Href: base + "/series", Type: opdsNavType, Title: "Browse by Series", FacetGroup: "Browse"},
			{Rel: "http://opds-spec.org/facet", Href: base + "/authors", Type: opdsNavType, Title: "Browse by Author", FacetGroup: "Browse"},
			{Rel: "http://opds-spec.org/facet", Href: base + "/collections", Type: opdsNavType, Title: "Browse by Collection", FacetGroup: "Browse"},
		},
		Entries: make([]opdsEntry, 0, len(books)),
	}

	for _, b := range books {
		if !b.HasEPUB || b.IsLegacy {
			continue
		}
		if query != "" {
			hay := strings.ToLower(b.Title + " " + b.Author + " " + b.Series + " " + b.Genre + " " + strings.Join(textnorm.ParseGenres(b.Genre), " ") + " " + strings.Join(b.Tags, " "))
			if !strings.Contains(hay, query) {
				continue
			}
		}
		feed.Entries = append(feed.Entries, opdsEntryForBook(base, now, b, ""))
	}

	writeOPDSFeed(w, feed, opdsAcqType)
}

func (s *Server) handleOPDSSeriesList(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	snap, err := s.buildOrgSnapshot(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)
	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:series",
		Title:   "Varrovox — Series",
		Updated: now,
		Author:  opdsAuthor{Name: "Varrovox"},
		Links: []opdsLink{
			{Rel: "self", Href: base + "/series", Type: opdsNavType},
			{Rel: "start", Href: base, Type: opdsAcqType},
		},
		Entries: []opdsEntry{},
	}
	for _, sr := range snap.seriesList {
		entries := snap.seriesEntries[sr.ID]
		epubCnt := 0
		for _, e := range entries {
			if e.Book.HasEPUB && !e.Book.IsLegacy {
				epubCnt++
			}
		}
		if epubCnt == 0 {
			continue
		}
		feed.Entries = append(feed.Entries, opdsEntry{
			ID:      "urn:varrovox:series:" + sr.Slug,
			Title:   sr.Name,
			Updated: sr.UpdatedAt,
			Author:  opdsAuthor{Name: "Varrovox"},
			Summary: fmt.Sprintf("%d EPUB book(s)", epubCnt),
			Links: []opdsLink{{
				Rel:   "subsection",
				Href:  base + "/series/" + url.PathEscape(sr.Slug),
				Type:  opdsAcqType,
				Title: sr.Name,
			}},
		})
	}
	writeOPDSFeed(w, feed, opdsNavType)
}

func (s *Server) handleOPDSSeriesBooks(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sr, exists := snap.seriesBySlug[slug]
	if !exists {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	entries := snap.seriesEntries[sr.ID]
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)
	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:series:" + sr.Slug,
		Title:   sr.Name,
		Updated: now,
		Author:  opdsAuthor{Name: "Varrovox"},
		Links: []opdsLink{
			{Rel: "self", Href: base + "/series/" + url.PathEscape(sr.Slug), Type: opdsAcqType},
			{Rel: "up", Href: base + "/series", Type: opdsNavType},
			{Rel: "start", Href: base, Type: opdsAcqType},
		},
		Entries: []opdsEntry{},
	}
	for _, e := range entries {
		if !e.Book.HasEPUB || e.Book.IsLegacy {
			continue
		}
		pref := ""
		if e.Sequence > 0 {
			pref = fmt.Sprintf("#%g · ", e.Sequence)
		}
		feed.Entries = append(feed.Entries, opdsEntryForBook(base, now, e.Book, pref))
	}
	if !u.IsAdmin && len(feed.Entries) == 0 {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	writeOPDSFeed(w, feed, opdsAcqType)
}

func (s *Server) handleOPDSAuthorsList(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	snap, err := s.buildOrgSnapshot(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)
	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:authors",
		Title:   "Varrovox — Authors",
		Updated: now,
		Author:  opdsAuthor{Name: "Varrovox"},
		Links: []opdsLink{
			{Rel: "self", Href: base + "/authors", Type: opdsNavType},
			{Rel: "start", Href: base, Type: opdsAcqType},
		},
		Entries: []opdsEntry{},
	}
	for _, a := range snap.authorsList {
		_, _, _, allBooks := snap.buildAuthorSummary(a)
		epubCnt := 0
		for _, b := range allBooks {
			if b.HasEPUB && !b.IsLegacy {
				epubCnt++
			}
		}
		if epubCnt == 0 {
			continue
		}
		feed.Entries = append(feed.Entries, opdsEntry{
			ID:      "urn:varrovox:author:" + a.Slug,
			Title:   a.Name,
			Updated: a.UpdatedAt,
			Author:  opdsAuthor{Name: a.Name},
			Summary: fmt.Sprintf("%d EPUB book(s)", epubCnt),
			Links: []opdsLink{{
				Rel:   "subsection",
				Href:  base + "/authors/" + url.PathEscape(a.Slug),
				Type:  opdsAcqType,
				Title: a.Name,
			}},
		})
	}
	writeOPDSFeed(w, feed, opdsNavType)
}

func (s *Server) handleOPDSAuthorBooks(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	found, exists := snap.authorBySlug[slug]
	if !exists {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	_, _, _, allBooks := snap.buildAuthorSummary(found)
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)
	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:author:" + found.Slug,
		Title:   found.Name,
		Updated: now,
		Author:  opdsAuthor{Name: found.Name},
		Links: []opdsLink{
			{Rel: "self", Href: base + "/authors/" + url.PathEscape(found.Slug), Type: opdsAcqType},
			{Rel: "up", Href: base + "/authors", Type: opdsNavType},
			{Rel: "start", Href: base, Type: opdsAcqType},
		},
		Entries: []opdsEntry{},
	}
	for _, b := range allBooks {
		if !b.HasEPUB || b.IsLegacy {
			continue
		}
		feed.Entries = append(feed.Entries, opdsEntryForBook(base, now, b, ""))
	}
	if !u.IsAdmin && len(feed.Entries) == 0 {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	writeOPDSFeed(w, feed, opdsAcqType)
}

func (s *Server) handleOPDSCollectionsList(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	snap, err := s.buildOrgSnapshot(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)
	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:collections",
		Title:   "Varrovox — Collections",
		Updated: now,
		Author:  opdsAuthor{Name: "Varrovox"},
		Links: []opdsLink{
			{Rel: "self", Href: base + "/collections", Type: opdsNavType},
			{Rel: "start", Href: base, Type: opdsAcqType},
		},
		Entries: []opdsEntry{},
	}
	for _, c := range snap.collectionsList {
		cs, _, _, visible := snap.buildCollectionSummary(c, u)
		if !visible {
			continue
		}
		epubCnt := 0
		for _, bs := range cs.MemberBookSlugs {
			if b, ok := snap.booksBySlug[bs]; ok && b.HasEPUB && !b.IsLegacy {
				epubCnt++
			}
		}
		if epubCnt == 0 {
			continue
		}
		feed.Entries = append(feed.Entries, opdsEntry{
			ID:      "urn:varrovox:collection:" + c.Slug,
			Title:   c.Name,
			Updated: c.UpdatedAt,
			Author:  opdsAuthor{Name: "Varrovox"},
			Summary: fmt.Sprintf("%d EPUB book(s)", epubCnt),
			Links: []opdsLink{{
				Rel:   "subsection",
				Href:  base + "/collections/" + url.PathEscape(c.Slug),
				Type:  opdsAcqType,
				Title: c.Name,
			}},
		})
	}
	writeOPDSFeed(w, feed, opdsNavType)
}

func (s *Server) handleOPDSCollectionBooks(w http.ResponseWriter, r *http.Request) {
	u, token, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	snap, err := s.buildOrgSnapshot(u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	found, exists := snap.collectionBySlug[slug]
	if !exists {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	cs, _, _, visible := snap.buildCollectionSummary(found, u)
	if !visible {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	base := s.requestOrigin(r) + "/opds/" + token
	now := time.Now().UTC().Format(time.RFC3339)
	feed := opdsFeed{
		XMLNS:   "http://purl.org/dc/terms/",
		OPDS:    "http://opds-spec.org/2010/catalog",
		ID:      "urn:varrovox:opds:collection:" + found.Slug,
		Title:   found.Name,
		Updated: now,
		Author:  opdsAuthor{Name: "Varrovox"},
		Links: []opdsLink{
			{Rel: "self", Href: base + "/collections/" + url.PathEscape(found.Slug), Type: opdsAcqType},
			{Rel: "up", Href: base + "/collections", Type: opdsNavType},
			{Rel: "start", Href: base, Type: opdsAcqType},
		},
		Entries: []opdsEntry{},
	}
	for _, bs := range cs.MemberBookSlugs {
		if b, ok := snap.booksBySlug[bs]; ok && b.HasEPUB && !b.IsLegacy {
			feed.Entries = append(feed.Entries, opdsEntryForBook(base, now, b, ""))
		}
	}
	writeOPDSFeed(w, feed, opdsAcqType)
}

func (s *Server) handleOPDSDownload(w http.ResponseWriter, r *http.Request) {
	u, _, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if !s.canAccessSlug(u, slug) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	s.serveOriginalEPUB(w, r.WithContext(auth.WithUser(r.Context(), u)), slug)
}

func (s *Server) handleOPDSCover(w http.ResponseWriter, r *http.Request) {
	u, _, ok := s.authOPDS(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if !s.canAccessSlug(u, slug) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	s.serveBookCoverFile(w, r, slug)
}
