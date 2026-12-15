package discover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
)

// CandidateSeriesRef represents a single series + sequence entry returned by a catalog provider.
type CandidateSeriesRef struct {
	Name     string  `json:"name"`
	Sequence float64 `json:"sequence,omitempty"`
}

// MetadataCandidate represents a book/audiobook metadata match from an external catalog provider.
type MetadataCandidate struct {
	ID                string               `json:"id"`
	Source            string               `json:"source"`       // "audible" | "apple" | "openlibrary"
	SourceLabel       string               `json:"source_label"` // "Audible" | "Apple Books" | "Open Library"
	Title             string               `json:"title"`
	Subtitle          string               `json:"subtitle,omitempty"`
	Author            string               `json:"author,omitempty"`
	Narrator          string               `json:"narrator,omitempty"`
	Series            string               `json:"series,omitempty"`
	SeriesIndex       float64              `json:"series_index,omitempty"`
	SeriesEntries     []CandidateSeriesRef `json:"series_entries,omitempty"`
	Year              int                  `json:"year,omitempty"`
	Genre             string               `json:"genre,omitempty"`
	ISBN              string               `json:"isbn,omitempty"`
	ASIN              string               `json:"asin,omitempty"`
	OLWorkID          string               `json:"ol_work_id,omitempty"`
	Description       string               `json:"description,omitempty"`
	CoverURL          string               `json:"cover_url,omitempty"`
	PreviewURL        string               `json:"preview_url,omitempty"`
	DurationMin       int                  `json:"duration_min,omitempty"`
	Score             float64              `json:"score,omitempty"`
	AuthorWasNarrator bool                 `json:"author_was_narrator,omitempty"`
}

// SeriesOrderBookInput describes one book inside a series when previewing canonical online order.
type SeriesOrderBookInput struct {
	BookSlug        string
	Title           string
	Author          string
	CurrentSequence float64
	CurrentYear     int
}

// SeriesOrderSuggestion represents the online lookup result for a single book in a series.
type SeriesOrderSuggestion struct {
	BookSlug          string  `json:"book_slug"`
	Title             string  `json:"title"`
	Author            string  `json:"author"`
	CurrentSequence   float64 `json:"current_sequence"`
	SuggestedSequence float64 `json:"suggested_sequence,omitempty"`
	CurrentYear       int     `json:"current_year,omitempty"`
	SuggestedYear     int     `json:"suggested_year,omitempty"`
	MatchedTitle      string  `json:"matched_title,omitempty"`
	MatchedSeries     string  `json:"matched_series,omitempty"`
	Source            string  `json:"source,omitempty"`
	Confidence        float64 `json:"confidence,omitempty"`
	Status            string  `json:"status"` // "matched" | "unchanged" | "series_mismatch" | "year_only" | "unmatched"
	Note              string  `json:"note,omitempty"`
}

// SeriesOrderPreview summarizes proposed online series numbers and original publication years.
type SeriesOrderPreview struct {
	SeriesName       string                  `json:"series_name"`
	Items            []SeriesOrderSuggestion `json:"items"`
	MatchedCount     int                     `json:"matched_count"`
	ChangedSeqCount  int                     `json:"changed_seq_count"`
	ChangedYearCount int                     `json:"changed_year_count"`
	MismatchCount    int                     `json:"mismatch_count"`
	UnmatchedCount   int                     `json:"unmatched_count"`
}

// MetadataSearchRequest configures an interactive or automated external metadata lookup.
type MetadataSearchRequest struct {
	Query       string
	Title       string
	Author      string
	Narrator    string
	Series      string
	ISBN        string
	IsAudiobook bool
	Provider    string // "all" | "auto" | "audible" | "apple" | "openlibrary"
	Limit       int
}

var (
	asinRe               = regexp.MustCompile(`^(?i)B0[A-Z0-9]{8}$`)
	htmlTagRe            = regexp.MustCompile(`<[^>]+>`)
	htmlBreakRe          = regexp.MustCompile(`(?i)</?(?:p|br|div|li)\b[^>]*>`)
	leadingNumPrefixRe   = regexp.MustCompile(`^\s*\d{1,3}\s*[-._)]\s+`)
	trailingBracketRe    = regexp.MustCompile(`(?i)\s*[\[(]\s*(?:unabridged|abridged|audiobook|mp3|m4b|epub|retail|v\d+|book\s+\d+[^)\]]*|complete[^)\]]*)\s*[\])]\s*$`)
	dateLikeTitleRe      = regexp.MustCompile(`\b(?:\d{1,2}[/-]\d{1,2}[/-]\d{2,4}|\d{4}[/-]\d{1,2}[/-]\d{1,2})\b`)
	urlLikeTitleRe       = regexp.MustCompile(`(?i)(?:https?://|\.com\b|\.org\b|\.net\b|mp3wrap|mp3splt)`)
	radioShowRe          = regexp.MustCompile(`(?i)\b(?:coast\s+to\s+coast\s+am|art\s+bell|dark\s+matter\s+\d|midnight\s+in\s+the\s+desert|podcast|episode\s+\d+)\b`)
	seqNumRe             = regexp.MustCompile(`\d+(?:\.\d+)?`)
	appleArtworkSizeRe   = regexp.MustCompile(`/\d+x\d+bb\.(jpg|jpeg|png|webp)$`)
	trailingBookNumRe    = regexp.MustCompile(`(?i)\s*(?:[:,–—-]\s*)?(?:book|vol(?:ume)?\.?|part|#)\s*\d+(?:\.\d+)?\s*$`)
	trailingBareDigitRe  = regexp.MustCompile(`\s+\d{1,2}\s*$`)
	multiNewlineRe       = regexp.MustCompile(`\n{3,}`)
	inlineSpacesRe       = regexp.MustCompile(`[ \t]{2,}`)
	seriesParenSuffixRe  = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	seriesGenericTailRe  = regexp.MustCompile(`(?i)\s+(?:series|books?|novels?|trilogy|saga|chronicles?)\s*$`)
	olParenSeriesSeqRe   = regexp.MustCompile(`(?i)\(([^()]{2,60}?)\s*(?:,?\s*(?:book|vol\.?|#)\s*)#?\s*(\d{1,3}(?:\.\d{1,2})?)\s*\)`)
)

var junkAuthorSet = map[string]bool{
	"":                true,
	"artist":          true,
	"author":          true,
	"unknown":         true,
	"unknown author":  true,
	"unknown artist":  true,
	"various":         true,
	"various authors": true,
	"various artists": true,
	"track":           true,
	"none":            true,
	"anonymous":       true,
	"audiobook":       true,
	"audiobooks":      true,
}

var titleStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "of": true, "in": true, "on": true,
	"at": true, "to": true, "for": true, "by": true, "and": true, "or": true,
	"with": true, "from": true, "into": true, "onto": true, "under": true,
	"over": true, "about": true, "through": true, "upon": true,
}

// IsJunkAuthor reports whether author is empty or a generic/placeholder ID3 tag
// (like "Artist", "Unknown", "Unknown artist", "Track", "Various") that should be
// treated as missing and safely overwritten during metadata enrichment.
func IsJunkAuthor(author string) bool {
	return junkAuthorSet[strings.ToLower(strings.TrimSpace(author))]
}

// IsTeachingCompanyAuthor reports whether the author field represents The Teaching Company / The Great Courses.
func IsTeachingCompanyAuthor(author string) bool {
	l := strings.ToLower(strings.TrimSpace(author))
	return strings.Contains(l, "teaching company") || strings.Contains(l, "great courses")
}

func newPublicImageHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if !isPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("blocked non-public image IP %s for %s", ipAddr.IP, host)
				}
			}
			for _, ipAddr := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				err = dialErr
			}
			if err == nil {
				err = fmt.Errorf("no routable public IP found for %s", host)
			}
			return nil, err
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
				return fmt.Errorf("blocked redirect to unsupported scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}
}

func (s *Service) imageHTTPClient(allowAnyPublicHost bool) *http.Client {
	if s.HTTPClient != nil {
		return s.HTTPClient
	}
	if allowAnyPublicHost {
		if s.publicImageClient != nil {
			return s.publicImageClient
		}
		return newPublicImageHTTPClient()
	}
	return s.httpClient()
}

func (s *Service) audibleBase() string {
	if strings.TrimSpace(s.AudibleBaseURL) != "" {
		return strings.TrimRight(s.AudibleBaseURL, "/")
	}
	return defaultAudibleBaseURL
}

func (s *Service) audnexusBase() string {
	if strings.TrimSpace(s.AudnexusBaseURL) != "" {
		return strings.TrimRight(s.AudnexusBaseURL, "/")
	}
	return defaultAudnexusBaseURL
}

func (s *Service) appleBase() string {
	if strings.TrimSpace(s.AppleBaseURL) != "" {
		return strings.TrimRight(s.AppleBaseURL, "/")
	}
	return defaultAppleBaseURL
}

func stripHTMLDescription(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	s := htmlBreakRe.ReplaceAllString(raw, "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	lines := strings.Split(s, "\n")
	var clean []string
	for _, line := range lines {
		line = inlineSpacesRe.ReplaceAllString(strings.TrimSpace(line), " ")
		if line != "" {
			clean = append(clean, line)
		}
	}
	out := strings.Join(clean, "\n\n")
	out = multiNewlineRe.ReplaceAllString(out, "\n\n")
	return db.TruncateRunes(strings.TrimSpace(out), 4000)
}

func parseSeqFloat(raw string) float64 {
	m := seqNumRe.FindString(strings.TrimSpace(raw))
	if m == "" {
		return 0
	}
	v, err := strconv.ParseFloat(m, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func makePreviewCoverURL(rawCoverURL string) string {
	rawCoverURL = strings.TrimSpace(rawCoverURL)
	if rawCoverURL == "" {
		return ""
	}
	u, err := url.Parse(rawCoverURL)
	if err != nil || u.Scheme != "https" || !IsAllowedMetadataCoverHost(u.Hostname()) {
		return ""
	}
	return "/api/metadata/preview-cover?url=" + url.QueryEscape(rawCoverURL)
}

func normalizeAuthorQueryForSearch(author string) string {
	a := strings.TrimSpace(author)
	if IsJunkAuthor(a) {
		return ""
	}
	return cleanLookupAuthor(a)
}

func stripSeriesPrefixFromTitle(title, series string) string {
	t := strings.TrimSpace(title)
	s := strings.TrimSpace(series)
	if t == "" || len(s) < 3 {
		return t
	}
	lowT := strings.ToLower(t)
	lowS := strings.ToLower(s)
	if !strings.HasPrefix(lowT, lowS) {
		return t
	}
	rest := strings.TrimSpace(t[len(s):])
	if rest == "" {
		return t
	}
	// Strip optional delimiter, "Book", "#", and sequence number after the series name:
	// e.g. "Magic Tree House 25 Stage Fright on a Summer Night" -> "Stage Fright on a Summer Night"
	//      "Magic Tree House #25 - Stage Fright..." -> "Stage Fright..."
	re := regexp.MustCompile(`(?i)^(?:[-–—:]\s*)?(?:(?:book|vol(?:ume)?\.?|part)\s*)?#?\d{1,3}(?:\.\d{1,2})?\s*(?:[-–—:.]\s*|\s+)(.+)$`)
	if m := re.FindStringSubmatch(rest); len(m) == 2 && len(strings.TrimSpace(m[1])) >= 3 {
		return strings.TrimSpace(m[1])
	}
	if strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "–") || strings.HasPrefix(rest, "—") {
		trimmed := strings.TrimSpace(strings.TrimLeft(rest, "-–—: "))
		if len(trimmed) >= 3 {
			return trimmed
		}
	}
	return t
}

// cleanMetadataQuery strips common messy filename/tag noise, known series-number prefixes,
// and extracts an embedded "<Author> - <Title>" prefix when present.
func cleanMetadataQuery(title, author, series string) (cleanTitle, cleanAuthor string) {
	t := strings.TrimSpace(title)
	a := normalizeAuthorQueryForSearch(author)

	t = leadingNumPrefixRe.ReplaceAllString(t, "")
	if series != "" {
		t = stripSeriesPrefixFromTitle(t, series)
	}
	for {
		next := trailingBracketRe.ReplaceAllString(t, "")
		if next == t {
			break
		}
		t = strings.TrimSpace(next)
	}
	// Detect "<Author Name> - <Book Title>" (e.g., "Cressida Cowell - How To Train Your Dragon")
	if parts := strings.SplitN(t, " - ", 2); len(parts) == 2 {
		left := strings.TrimSpace(parts[0])
		right := strings.TrimSpace(parts[1])
		leftWords := strings.Fields(left)
		if len(leftWords) >= 2 && len(leftWords) <= 4 && len(right) >= 3 && !strings.ContainsAny(left, "0123456789:#") {
			// If author is empty or looks like a narrator/mismatch, trust the prefix as author hint.
			if a == "" || !authorsOverlap(a, left) {
				if a == "" {
					a = left
				}
				t = right
			}
		}
	}
	// Strip trailing bare part/book digit on multi-word titles (e.g. "How to be a Pirate 1" -> "How to be a Pirate")
	if len(strings.Fields(t)) >= 3 {
		if stripped := strings.TrimSpace(trailingBareDigitRe.ReplaceAllString(t, "")); len(stripped) >= 4 {
			t = stripped
		}
	}
	t = cleanLookupTitle(t)
	return strings.TrimSpace(t), strings.TrimSpace(a)
}

// LooksLikeNonBookMedia returns true for radio broadcasts, raw URLs, or wrapper junk that
// should never be auto-matched to unrelated books during bulk enrichment.
func LooksLikeNonBookMedia(title, author string) bool {
	combined := strings.TrimSpace(title + " " + author)
	if combined == "" {
		return true
	}
	if urlLikeTitleRe.MatchString(combined) || radioShowRe.MatchString(combined) {
		return true
	}
	if dateLikeTitleRe.MatchString(title) {
		return true
	}
	return false
}

// --- Provider 1: Audible Catalog Search + Audnexus ---

type audibleSearchResp struct {
	Products []audibleProduct `json:"products"`
}

type audibleContributor struct {
	ASIN string `json:"asin"`
	Name string `json:"name"`
}

type audibleSeriesEntry struct {
	ASIN     string `json:"asin"`
	Sequence string `json:"sequence"`
	Title    string `json:"title"`
}

type audibleCategoryLadder struct {
	Ladder []struct {
		Name string `json:"name"`
	} `json:"ladder"`
}

type audibleProduct struct {
	ASIN                 string                  `json:"asin"`
	Title                string                  `json:"title"`
	Subtitle             string                  `json:"subtitle"`
	Authors              []audibleContributor    `json:"authors"`
	Narrators            []audibleContributor    `json:"narrators"`
	Series               []audibleSeriesEntry    `json:"series"`
	ReleaseDate          string                  `json:"release_date"`
	IssueDate            string                  `json:"issue_date"`
	ISBN                 string                  `json:"isbn"`
	ProductImages        map[string]string       `json:"product_images"`
	PublisherSummary     string                  `json:"publisher_summary"`
	MerchandisingSummary string                  `json:"merchandising_summary"`
	CategoryLadders      []audibleCategoryLadder `json:"category_ladders"`
	RuntimeLengthMin     int                     `json:"runtime_length_min"`
}

type audnexusBook struct {
	ASIN        string               `json:"asin"`
	Title       string               `json:"title"`
	Subtitle    string               `json:"subtitle"`
	Authors     []audibleContributor `json:"authors"`
	Narrators   []audibleContributor `json:"narrators"`
	Copyright   int                  `json:"copyright"`
	ReleaseDate string               `json:"releaseDate"`
	ISBN        string               `json:"isbn"`
	Image       string               `json:"image"`
	Summary     string               `json:"summary"`
	Description string               `json:"description"`
	RuntimeMin  int                  `json:"runtimeLengthMin"`
	Genres      []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"genres"`
	SeriesPrimary *struct {
		Name     string `json:"name"`
		Position string `json:"position"`
	} `json:"seriesPrimary"`
}

func joinContributors(list []audibleContributor) string {
	seen := map[string]bool{}
	var out []string
	for _, c := range list {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return strings.Join(out, ", ")
}

func pickAudibleGenre(ladders []audibleCategoryLadder) string {
	for _, l := range ladders {
		if len(l.Ladder) >= 2 && strings.TrimSpace(l.Ladder[1].Name) != "" {
			return strings.TrimSpace(l.Ladder[1].Name)
		}
		if len(l.Ladder) == 1 && strings.TrimSpace(l.Ladder[0].Name) != "" {
			return strings.TrimSpace(l.Ladder[0].Name)
		}
	}
	return ""
}

func (s *Service) FetchAudnexus(ctx context.Context, asin string) (*MetadataCandidate, error) {
	asin = strings.ToUpper(strings.TrimSpace(asin))
	if !asinRe.MatchString(asin) {
		return nil, fmt.Errorf("invalid ASIN %q", asin)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("%s/books/%s", s.audnexusBase(), url.PathEscape(asin))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("audnexus HTTP %d", resp.StatusCode)
	}
	var b audnexusBook
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&b); err != nil {
		return nil, err
	}
	desc := stripHTMLDescription(b.Summary)
	if desc == "" {
		desc = stripHTMLDescription(b.Description)
	}
	year := b.Copyright
	if year < 1000 || year > 2100 {
		year = parseYearFromDate(b.ReleaseDate)
	}
	genre := ""
	for _, g := range b.Genres {
		if strings.EqualFold(g.Type, "tag") && strings.TrimSpace(g.Name) != "" {
			genre = strings.TrimSpace(g.Name)
			break
		}
	}
	if genre == "" && len(b.Genres) > 0 {
		genre = strings.TrimSpace(b.Genres[0].Name)
	}
	var seriesName string
	var seriesIdx float64
	if b.SeriesPrimary != nil {
		seriesName = strings.TrimSpace(b.SeriesPrimary.Name)
		seriesIdx = parseSeqFloat(b.SeriesPrimary.Position)
	}
	coverURL := strings.TrimSpace(b.Image)
	return &MetadataCandidate{
		ID:          "audible:" + asin,
		Source:      "audible",
		SourceLabel: "Audible",
		Title:       strings.TrimSpace(b.Title),
		Subtitle:    strings.TrimSpace(b.Subtitle),
		Author:      joinContributors(b.Authors),
		Narrator:    joinContributors(b.Narrators),
		Series:      seriesName,
		SeriesIndex: seriesIdx,
		Year:        year,
		Genre:       genre,
		ISBN:        db.NormalizeISBN(b.ISBN),
		ASIN:        asin,
		Description: desc,
		CoverURL:    coverURL,
		PreviewURL:  makePreviewCoverURL(coverURL),
		DurationMin: b.RuntimeMin,
	}, nil
}

func (s *Service) searchAudible(ctx context.Context, keywords string, limit int) ([]MetadataCandidate, error) {
	keywords = strings.TrimSpace(keywords)
	if keywords == "" {
		return nil, nil
	}
	if asinRe.MatchString(keywords) {
		c, err := s.FetchAudnexus(ctx, keywords)
		if err != nil {
			return nil, err
		}
		return []MetadataCandidate{*c}, nil
	}
	if limit <= 0 || limit > 12 {
		limit = 8
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf(
		"%s/1.0/catalog/products?keywords=%s&num_results=%d&response_groups=contributors,media,product_desc,product_attrs,series,category_ladders&image_sizes=500,1000",
		s.audibleBase(),
		url.QueryEscape(keywords),
		limit,
	)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("audible search HTTP %d", resp.StatusCode)
	}
	var parsed audibleSearchResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed); err != nil {
		return nil, err
	}
	out := make([]MetadataCandidate, 0, len(parsed.Products))
	for _, p := range parsed.Products {
		title := strings.TrimSpace(p.Title)
		if title == "" {
			continue
		}
		coverURL := strings.TrimSpace(p.ProductImages["1000"])
		if coverURL == "" {
			coverURL = strings.TrimSpace(p.ProductImages["500"])
		}
		var seriesName string
		var seriesIdx float64
		var seriesEntries []CandidateSeriesRef
		for _, se := range p.Series {
			sn := strings.TrimSpace(se.Title)
			si := parseSeqFloat(se.Sequence)
			if sn == "" {
				continue
			}
			seriesEntries = append(seriesEntries, CandidateSeriesRef{Name: sn, Sequence: si})
			if seriesName == "" {
				seriesName = sn
				seriesIdx = si
			}
		}
		desc := stripHTMLDescription(p.PublisherSummary)
		if desc == "" {
			desc = stripHTMLDescription(p.MerchandisingSummary)
		}
		year := parseYearFromDate(p.IssueDate)
		if year == 0 {
			year = parseYearFromDate(p.ReleaseDate)
		}
		out = append(out, MetadataCandidate{
			ID:            "audible:" + strings.TrimSpace(p.ASIN),
			Source:        "audible",
			SourceLabel:   "Audible",
			Title:         title,
			Subtitle:      strings.TrimSpace(p.Subtitle),
			Author:        joinContributors(p.Authors),
			Narrator:      joinContributors(p.Narrators),
			Series:        seriesName,
			SeriesIndex:   seriesIdx,
			SeriesEntries: seriesEntries,
			Year:          year,
			Genre:         pickAudibleGenre(p.CategoryLadders),
			ISBN:          db.NormalizeISBN(p.ISBN),
			ASIN:          strings.TrimSpace(p.ASIN),
			Description:   desc,
			CoverURL:      coverURL,
			PreviewURL:    makePreviewCoverURL(coverURL),
			DurationMin:   p.RuntimeLengthMin,
		})
	}
	return out, nil
}

// --- Provider 2: Apple Books (iTunes Search API) ---

type appleSearchResp struct {
	Results []appleSearchItem `json:"results"`
}

type appleSearchItem struct {
	TrackID        int64    `json:"trackId"`
	CollectionID   int64    `json:"collectionId"`
	TrackName      string   `json:"trackName"`
	CollectionName string   `json:"collectionName"`
	ArtistName     string   `json:"artistName"`
	ReleaseDate    string   `json:"releaseDate"`
	Genres         []string `json:"genres"`
	PrimaryGenre   string   `json:"primaryGenreName"`
	ArtworkURL100  string   `json:"artworkUrl100"`
	Description    string   `json:"description"`
}

func upgradeAppleArtworkURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.Replace(raw, "http://", "https://", 1)
	if appleArtworkSizeRe.MatchString(raw) {
		return appleArtworkSizeRe.ReplaceAllString(raw, "/1000x1000bb.$1")
	}
	return raw
}

func pickAppleGenre(primary string, genres []string) string {
	skip := func(g string) bool {
		l := strings.ToLower(strings.TrimSpace(g))
		return l == "" || l == "books" || l == "audiobooks" || l == "fiction & literature"
	}
	for _, g := range genres {
		if !skip(g) {
			return strings.TrimSpace(g)
		}
	}
	if !skip(primary) {
		return strings.TrimSpace(primary)
	}
	if len(genres) > 0 {
		return strings.TrimSpace(genres[0])
	}
	return strings.TrimSpace(primary)
}

func (s *Service) searchAppleBooks(ctx context.Context, term string, media string, limit int) ([]MetadataCandidate, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil, nil
	}
	if media != "audiobook" {
		media = "ebook"
	}
	if limit <= 0 || limit > 12 {
		limit = 8
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf(
		"%s/search?term=%s&media=%s&limit=%d",
		s.appleBase(),
		url.QueryEscape(term),
		url.QueryEscape(media),
		limit,
	)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("apple books HTTP %d", resp.StatusCode)
	}
	var parsed appleSearchResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed); err != nil {
		return nil, err
	}
	out := make([]MetadataCandidate, 0, len(parsed.Results))
	for _, it := range parsed.Results {
		title := strings.TrimSpace(it.TrackName)
		if title == "" {
			title = strings.TrimSpace(it.CollectionName)
		}
		if title == "" {
			continue
		}
		idNum := it.TrackID
		if idNum == 0 {
			idNum = it.CollectionID
		}
		coverURL := upgradeAppleArtworkURL(it.ArtworkURL100)
		// Strip trailing "(Unabridged)" Apple appends to audiobook titles.
		title = trailingBracketRe.ReplaceAllString(title, "")
		out = append(out, MetadataCandidate{
			ID:          fmt.Sprintf("apple:%d", idNum),
			Source:      "apple",
			SourceLabel: "Apple Books",
			Title:       strings.TrimSpace(title),
			Author:      strings.TrimSpace(it.ArtistName),
			Year:        parseYearFromDate(it.ReleaseDate),
			Genre:       pickAppleGenre(it.PrimaryGenre, it.Genres),
			Description: stripHTMLDescription(it.Description),
			CoverURL:    coverURL,
			PreviewURL:  makePreviewCoverURL(coverURL),
		})
	}
	return out, nil
}

// --- Provider 3: Open Library ---

func (s *Service) searchOpenLibraryMetadata(ctx context.Context, query string, limit int) ([]MetadataCandidate, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 12 {
		limit = 8
	}
	docs, err := s.queryOpenLibrary(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	docs = canonicalizeOpenLibraryDocs(docs, queryIsLatinScript(query))
	out := make([]MetadataCandidate, 0, len(docs))
	for _, d := range docs {
		title := strings.TrimSpace(d.Title)
		if title == "" {
			continue
		}
		wid := db.ParseOLWorkID(d.Key)
		var authors []string
		for _, a := range d.AuthorName {
			if a = strings.TrimSpace(a); a != "" {
				authors = append(authors, a)
			}
		}
		author := strings.Join(authors, ", ")
		var isbn string
		for _, raw := range d.ISBN {
			if n := db.NormalizeISBN(raw); n != "" {
				isbn = n
				if len(n) == 13 {
					break
				}
			}
		}
		var coverURL string
		if d.CoverI > 0 {
			olCovers := strings.TrimRight(strings.TrimSpace(s.OLCoversBaseURL), "/")
			if olCovers == "" {
				olCovers = defaultOLCoversBaseURL
			}
			coverURL = fmt.Sprintf("%s/b/id/%d-L.jpg", olCovers, d.CoverI)
		}
		genre := ""
		for _, subj := range d.Subject {
			subj = strings.TrimSpace(subj)
			if len(subj) >= 3 && len(subj) <= 36 && !strings.Contains(subj, ":") && !strings.Contains(subj, "--") {
				genre = subj
				break
			}
		}
		id := "ol:" + wid
		if wid == "" {
			id = "ol:" + db.OrgSlug(title)
		}
		out = append(out, MetadataCandidate{
			ID:          id,
			Source:      "openlibrary",
			SourceLabel: "Open Library",
			Title:       title,
			Author:      author,
			Year:        d.FirstPublishYear,
			Genre:       genre,
			ISBN:        isbn,
			OLWorkID:    wid,
			CoverURL:    coverURL,
			PreviewURL:  makePreviewCoverURL(coverURL),
		})
	}
	return out, nil
}

// EnrichMetadataCandidate fetches additional detail fields (full Audnexus summary/copyright/ISBN
// or Open Library work description) for a single selected candidate.
func (s *Service) EnrichMetadataCandidate(ctx context.Context, cand MetadataCandidate) MetadataCandidate {
	if cand.Source == "audible" && cand.ASIN != "" {
		if full, err := s.FetchAudnexus(ctx, cand.ASIN); err == nil && full != nil {
			if full.Description != "" && (cand.Description == "" || len(full.Description) > len(cand.Description)) {
				cand.Description = full.Description
			}
			if full.Year > 0 && (cand.Year == 0 || full.Year < cand.Year) {
				cand.Year = full.Year
			}
			if full.ISBN != "" && cand.ISBN == "" {
				cand.ISBN = full.ISBN
			}
			if full.Series != "" && cand.Series == "" {
				cand.Series = full.Series
				cand.SeriesIndex = full.SeriesIndex
			}
			if full.SeriesIndex > 0 && cand.SeriesIndex == 0 {
				cand.SeriesIndex = full.SeriesIndex
			}
			if full.Genre != "" && cand.Genre == "" {
				cand.Genre = full.Genre
			}
			if full.CoverURL != "" {
				cand.CoverURL = full.CoverURL
				cand.PreviewURL = makePreviewCoverURL(full.CoverURL)
			}
		}
	} else if cand.Source == "openlibrary" && cand.OLWorkID != "" && cand.Description == "" {
		if work, err := s.fetchOLWork(ctx, cand.OLWorkID); err == nil && work != nil {
			if desc := extractOLDescription(work.DescriptionRaw); desc != "" {
				cand.Description = db.TruncateRunes(desc, 4000)
			}
		}
	}
	return cand
}

// --- Scoring & Orchestration ---

func tokenSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, tok := range strings.Fields(db.NormalizeTitle(s)) {
		if len(tok) > 1 {
			m[tok] = true
		}
	}
	return m
}

func tokenJaccard(a, b string) float64 {
	sa := tokenSet(a)
	sb := tokenSet(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for k := range sa {
		if sb[k] {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func contentTokenSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, tok := range strings.Fields(db.NormalizeTitle(s)) {
		if len(tok) > 1 && !titleStopwords[tok] {
			m[tok] = true
		}
	}
	return m
}

// editDistLe1 reports whether a and b are identical or within Levenshtein edit distance 1
// (restricted to tokens >= 5 bytes to avoid matching unrelated short words like "book"/"look").
func editDistLe1(a, b string) bool {
	if a == b {
		return true
	}
	la, lb := len(a), len(b)
	if la < 5 || lb < 5 {
		return false
	}
	if la-lb > 1 || lb-la > 1 {
		return false
	}
	i, j, diffs := 0, 0, 0
	for i < la && j < lb {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		diffs++
		if diffs > 1 {
			return false
		}
		if la > lb {
			i++
		} else if lb > la {
			j++
		} else {
			i++
			j++
		}
	}
	if i < la || j < lb {
		diffs++
	}
	return diffs <= 1
}

func fuzzySetJaccard(sa, sb map[string]bool) float64 {
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	matchedB := map[string]bool{}
	inter := 0
	// Exact matches first
	for k := range sa {
		if sb[k] {
			inter++
			matchedB[k] = true
		}
	}
	// Single-edit typo matches for remaining words >= 5 chars (e.g. "patroll" vs "patrol")
	for k := range sa {
		if sb[k] {
			continue
		}
		for kb := range sb {
			if matchedB[kb] {
				continue
			}
			if editDistLe1(k, kb) {
				inter++
				matchedB[kb] = true
				break
			}
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func contentTokenJaccard(a, b string) float64 {
	return fuzzySetJaccard(contentTokenSet(a), contentTokenSet(b))
}

// authorsOverlap checks if any parsed contributor in a matches any parsed contributor in b
// (handles multi-author & author+illustrator strings like "Mary Pope Osborne & Sal Murdocca"
// and maps "The Teaching Company" <-> "The Great Courses").
func authorsOverlap(a, b string) bool {
	if IsTeachingCompanyAuthor(a) && IsTeachingCompanyAuthor(b) {
		return true
	}
	pa := db.ParseAuthorList(a)
	pb := db.ParseAuthorList(b)
	if len(pa) == 0 || len(pb) == 0 {
		return sameOrTypoAuthor(a, b)
	}
	for _, xa := range pa {
		for _, xb := range pb {
			if sameOrTypoAuthor(xa.Name, xb.Name) {
				return true
			}
		}
	}
	return false
}

func scoreCandidate(cand *MetadataCandidate, req MetadataSearchRequest) float64 {
	reqTitle := strings.TrimSpace(req.Title)
	if reqTitle == "" {
		reqTitle = strings.TrimSpace(req.Query)
	}
	cleanReqTitle, inferredAuthor := cleanMetadataQuery(reqTitle, req.Author, req.Series)
	if cleanReqTitle == "" {
		cleanReqTitle = reqTitle
	}
	reqAuthor := normalizeAuthorQueryForSearch(req.Author)
	if reqAuthor == "" {
		reqAuthor = inferredAuthor
	}
	reqISBN := db.NormalizeISBN(req.ISBN)

	// 1. Exact ISBN / ASIN match
	if reqISBN != "" && cand.ISBN != "" && reqISBN == cand.ISBN {
		return 0.99
	}
	if asinRe.MatchString(strings.TrimSpace(req.Query)) && strings.EqualFold(cand.ASIN, strings.TrimSpace(req.Query)) {
		return 0.99
	}

	// 2. Title similarity (checking full title, base title before ':', AND suffix after ':' for Audible "Series: Title" format)
	tFullReq := db.NormalizeTitle(cleanReqTitle)
	tBaseReq := db.NormalizeBaseTitle(trailingBookNumRe.ReplaceAllString(cleanReqTitle, ""))
	candTitleClean := trailingBookNumRe.ReplaceAllString(cand.Title, "")
	tFullCand := db.NormalizeTitle(cand.Title)
	tBaseCand := db.NormalizeBaseTitle(candTitleClean)
	tColonSuffixCand := ""
	candColonSuffixRaw := ""
	if colon := strings.IndexByte(candTitleClean, ':'); colon >= 0 {
		candColonSuffixRaw = strings.TrimSpace(candTitleClean[colon+1:])
		tColonSuffixCand = db.NormalizeTitle(candColonSuffixRaw)
	}

	titleScore := 0.0
	switch {
	case tFullReq != "" && tFullReq == tFullCand:
		titleScore = 1.0
	case tFullReq != "" && tColonSuffixCand != "" && (tFullReq == tColonSuffixCand || tBaseReq == tColonSuffixCand):
		// e.g. Audible "A How to Train Your Dragon: A Hero's Guide to Deadly Dragons"
		titleScore = 0.95
	case tBaseReq != "" && tBaseCand != "" && (tBaseReq == tBaseCand || tFullReq == tBaseCand || tBaseReq == tFullCand):
		titleScore = 0.92
	default:
		jac := tokenJaccard(cleanReqTitle, candTitleClean)
		if candColonSuffixRaw != "" {
			if sj := tokenJaccard(cleanReqTitle, candColonSuffixRaw); sj > jac {
				jac = sj
			}
		}
		cjac := contentTokenJaccard(cleanReqTitle, candTitleClean)
		if candColonSuffixRaw != "" {
			if scj := contentTokenJaccard(cleanReqTitle, candColonSuffixRaw); scj > cjac {
				cjac = scj
			}
		}
		if jac > 0 {
			titleScore = jac * 0.85
		}
		// Catch minor preposition typos like "Vacation on the Volcano" vs "Vacation Under the Volcano"
		// when all non-stopword content tokens match (>= 2 content words).
		if cjac >= 0.99 && len(contentTokenSet(cleanReqTitle)) >= 2 && titleScore < 0.88 {
			titleScore = 0.88
		} else if cjac*0.82 > titleScore {
			titleScore = cjac * 0.82
		}
	}
	if titleScore == 0 {
		return 0
	}

	// 3. Author / Narrator-in-Author check
	authorScore := 0.0
	authorPenalty := 0.0
	if reqAuthor != "" {
		if cand.Author != "" && authorsOverlap(reqAuthor, cand.Author) {
			authorScore = 1.0
		} else if cand.Narrator != "" && authorsOverlap(reqAuthor, cand.Narrator) {
			// Audiobook has narrator erroneously stored in Author tag!
			cand.AuthorWasNarrator = true
			authorScore = 0.95
		} else if inferredAuthor != "" && cand.Author != "" && authorsOverlap(inferredAuthor, cand.Author) {
			authorScore = 0.95
		} else if cand.Author != "" {
			// Author actively disagrees
			authorPenalty = 0.35
		}
	}

	// 4. Series boost
	seriesBoost := 0.0
	if strings.TrimSpace(req.Series) != "" && strings.TrimSpace(cand.Series) != "" {
		if db.NormalizeSeriesKey(req.Series) == db.NormalizeSeriesKey(cand.Series) {
			seriesBoost = 0.10
		}
	} else if strings.TrimSpace(req.Series) != "" && strings.Contains(strings.ToLower(cand.Subtitle+" "+cand.Title), strings.ToLower(strings.TrimSpace(req.Series))) {
		seriesBoost = 0.06
	}

	// 5. Weighted total (leave room below 0.99 so media preference & completeness differentiate ties)
	var score float64
	if reqAuthor != "" {
		score = titleScore*0.58 + authorScore*0.30 + seriesBoost - authorPenalty
	} else {
		// Without an author to verify against:
		// - Multi-word exact/near-exact titles (e.g. "Stage Fright on a Summer Night") are distinctive.
		// - Single-word titles (e.g. "Azazel", "Nemesis") are too ambiguous without an author or series match.
		wordCount := len(strings.Fields(tFullReq))
		if wordCount >= 3 && titleScore >= 0.92 {
			score = titleScore*0.84 + seriesBoost
		} else if wordCount <= 1 && seriesBoost == 0 {
			score = titleScore * 0.70
		} else {
			score = titleScore*0.78 + seriesBoost
		}
	}

	// Small quality & media preference tie-breakers
	if cand.CoverURL != "" {
		score += 0.02
	}
	if cand.Description != "" {
		score += 0.015
	}
	if req.IsAudiobook && cand.Source == "audible" {
		score += 0.045
	} else if !req.IsAudiobook && cand.Source == "apple" {
		score += 0.03
	} else if !req.IsAudiobook && cand.Source == "openlibrary" {
		score += 0.02
	}
	if score > 0.985 {
		score = 0.985
	}
	if score < 0 {
		score = 0
	}
	return score
}

// SearchMetadata queries Audible, Apple Books, and/or Open Library in parallel and returns
// ranked metadata candidates ready for interactive selection or automated matching.
func (s *Service) SearchMetadata(ctx context.Context, req MetadataSearchRequest) ([]MetadataCandidate, error) {
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider == "" || provider == "auto" {
		provider = "all"
	}
	limit := req.Limit
	if limit <= 0 || limit > 12 {
		limit = 8
	}

	q := strings.TrimSpace(req.Query)
	if q == "" {
		cleanTitle, cleanAuthor := cleanMetadataQuery(req.Title, req.Author, req.Series)
		if req.ISBN != "" {
			q = db.NormalizeISBN(req.ISBN)
		} else {
			q = cleanTitle
			searchAuthor := cleanAuthor
			if IsTeachingCompanyAuthor(searchAuthor) {
				searchAuthor = "Great Courses"
			}
			if searchAuthor != "" && !strings.Contains(strings.ToLower(q), strings.ToLower(searchAuthor)) {
				q = strings.TrimSpace(q + " " + searchAuthor)
			}
		}
	}
	if q == "" {
		return []MetadataCandidate{}, nil
	}

	type providerResult struct {
		items []MetadataCandidate
		err   error
	}

	wantAudible := provider == "all" || provider == "audible"
	wantApple := provider == "all" || provider == "apple"
	wantOL := provider == "all" || provider == "openlibrary"

	if asinRe.MatchString(q) {
		wantAudible = true
		wantApple = false
		wantOL = false
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		all     []MetadataCandidate
		lastErr error
		anyOK   bool
	)

	run := func(fn func() ([]MetadataCandidate, error)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := fn()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				lastErr = err
				return
			}
			anyOK = true
			all = append(all, items...)
		}()
	}

	if wantAudible {
		run(func() ([]MetadataCandidate, error) {
			return s.searchAudible(ctx, q, limit)
		})
	}
	if wantApple {
		media := "ebook"
		if req.IsAudiobook && provider == "apple" {
			media = "audiobook"
		}
		run(func() ([]MetadataCandidate, error) {
			return s.searchAppleBooks(ctx, q, media, limit)
		})
	}
	if wantOL {
		run(func() ([]MetadataCandidate, error) {
			return s.searchOpenLibraryMetadata(ctx, q, limit)
		})
	}

	wg.Wait()
	if !anyOK && lastErr != nil {
		return nil, lastErr
	}

	// Score & deduplicate by (source, normalized title, normalized author)
	seen := map[string]bool{}
	deduped := make([]MetadataCandidate, 0, len(all))
	for i := range all {
		c := all[i]
		c.Score = scoreCandidate(&c, req)
		key := c.Source + "|" + db.NormalizeTitle(c.Title) + "|" + db.NormalizeAuthorKey(c.Author)
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, c)
	}

	// Cross-pollinate original first-publish years from Open Library onto Apple/Audible hits
	// for the same book so classics don't get modern ebook/audiobook reissue dates (e.g. 2025 vs 1986).
	refineCandidateYearsFromOpenLibrary(deduped)

	sourceRank := func(src string) int {
		if req.IsAudiobook {
			switch src {
			case "audible":
				return 0
			case "apple":
				return 1
			default:
				return 2
			}
		}
		switch src {
		case "apple":
			return 0
		case "openlibrary":
			return 1
		default:
			return 2
		}
	}

	sort.SliceStable(deduped, func(i, j int) bool {
		if deduped[i].Score != deduped[j].Score {
			return deduped[i].Score > deduped[j].Score
		}
		ri, rj := sourceRank(deduped[i].Source), sourceRank(deduped[j].Source)
		if ri != rj {
			return ri < rj
		}
		if (deduped[i].CoverURL != "") != (deduped[j].CoverURL != "") {
			return deduped[i].CoverURL != ""
		}
		return deduped[i].ID < deduped[j].ID
	})
	if len(deduped) > 18 {
		deduped = deduped[:18]
	}
	return deduped, nil
}

// BestMetadataMatch finds a single high-confidence match for automated bulk enrichment.
// Returns (nil, nil) if no candidate meets the strict confidence floor.
func (s *Service) BestMetadataMatch(ctx context.Context, book db.BookRow, provider string) (*MetadataCandidate, error) {
	if LooksLikeNonBookMedia(book.Title, book.Author) {
		return nil, nil
	}
	isAudio := book.AudioSource == "imported" || !book.HasEPUB
	cleanTitle, cleanAuthor := cleanMetadataQuery(book.Title, book.Author, book.Series)
	if cleanTitle == "" {
		return nil, nil
	}
	// Map "The Teaching Company" to Audible's catalog brand "Great Courses" for accurate course lookups.
	searchAuthor := cleanAuthor
	if IsTeachingCompanyAuthor(searchAuthor) {
		searchAuthor = "Great Courses"
	}

	baseReq := MetadataSearchRequest{
		Title:       cleanTitle,
		Author:      book.Author,
		Narrator:    book.Narrator,
		Series:      book.Series,
		ISBN:        book.ISBN,
		IsAudiobook: isAudio,
		Limit:       6,
	}

	trySearch := func(q, prov string) (*MetadataCandidate, error) {
		r := baseReq
		r.Query = q
		r.Provider = prov
		cands, err := s.SearchMetadata(ctx, r)
		if err != nil || len(cands) == 0 {
			return nil, err
		}
		best := cands[0]
		minScore := 0.78
		if normalizeAuthorQueryForSearch(book.Author) == "" && cleanAuthor == "" {
			// Stricter floor when we have no author to cross-check
			minScore = 0.82
		}
		if best.Score < minScore {
			return nil, nil
		}
		enriched := s.EnrichMetadataCandidate(ctx, best)
		// If the hit came from Apple/Audible (not Open Library) and has a blank or reissue-era year,
		// cross-check Open Library for the book's original first_publish_year.
		if prov != "all" && enriched.Source != "openlibrary" && (enriched.Year == 0 || enriched.Year >= 1995) {
			if origYr := s.LookupOriginalPublishYear(ctx, enriched.Title, enriched.Author); origYr > 0 && (enriched.Year == 0 || origYr < enriched.Year) {
				enriched.Year = origYr
			}
		}
		return &enriched, nil
	}

	// Build queries: try title + author first; if author might be a narrator or mismatched, retry title (+ series)
	qPrimary := cleanTitle
	if searchAuthor != "" {
		qPrimary = cleanTitle + " " + searchAuthor
	} else if book.Series != "" && !strings.Contains(strings.ToLower(cleanTitle), strings.ToLower(book.Series)) {
		qPrimary = cleanTitle + " " + book.Series
	}

	prov := strings.ToLower(strings.TrimSpace(provider))
	if prov == "" || prov == "auto" {
		if isAudio {
			if hit, err := trySearch(qPrimary, "audible"); hit != nil {
				return hit, nil
			} else if err != nil && ctx.Err() != nil {
				return nil, err
			}
			// Retry title-only on Audible in case Author field held a narrator or studio
			if searchAuthor != "" && !IsTeachingCompanyAuthor(book.Author) {
				qFallback := cleanTitle
				if book.Series != "" {
					qFallback = cleanTitle + " " + book.Series
				}
				if hit, err := trySearch(qFallback, "audible"); hit != nil {
					return hit, nil
				} else if err != nil && ctx.Err() != nil {
					return nil, err
				}
			}
			// Fallback to Apple Books + Open Library (crucial for children's audiobooks bundled as omnibuses on Audible)
			if hit, err := trySearch(qPrimary, "all"); hit != nil || err != nil {
				return hit, err
			}
			if searchAuthor != "" && !IsTeachingCompanyAuthor(book.Author) {
				return trySearch(cleanTitle, "all")
			}
			return nil, nil
		}
		// Ebooks: Apple Books + Open Library first, Audible fallback
		if hit, err := trySearch(qPrimary, "apple"); hit != nil {
			return hit, nil
		} else if err != nil && ctx.Err() != nil {
			return nil, err
		}
		if hit, err := trySearch(qPrimary, "openlibrary"); hit != nil {
			return hit, nil
		} else if err != nil && ctx.Err() != nil {
			return nil, err
		}
		return trySearch(qPrimary, "audible")
	}

	if hit, err := trySearch(qPrimary, prov); hit != nil || err != nil {
		return hit, err
	}
	if cleanAuthor != "" {
		return trySearch(cleanTitle, prov)
	}
	return nil, nil
}

func isSensiblePublishYear(y int) bool {
	return y >= 1400 && y <= time.Now().Year()+1
}

func candidateComparableTitles(raw string) []string {
	cleaned := trailingBookNumRe.ReplaceAllString(strings.TrimSpace(raw), "")
	cleaned = olParenSeriesSeqRe.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, prev := range out {
			if prev == v {
				return
			}
		}
		out = append(out, v)
	}
	add(db.NormalizeTitle(cleaned))
	add(db.NormalizeBaseTitle(cleaned))
	if colon := strings.IndexByte(cleaned, ':'); colon >= 0 {
		add(db.NormalizeTitle(cleaned[colon+1:]))
	}
	return out
}

func titlesMatchForYear(titleA, titleB string) bool {
	ta := candidateComparableTitles(titleA)
	tb := candidateComparableTitles(titleB)
	for _, a := range ta {
		for _, b := range tb {
			if a == b {
				return true
			}
		}
	}
	cleanA := trailingBookNumRe.ReplaceAllString(olParenSeriesSeqRe.ReplaceAllString(titleA, ""), "")
	cleanB := trailingBookNumRe.ReplaceAllString(olParenSeriesSeqRe.ReplaceAllString(titleB, ""), "")
	if len(contentTokenSet(cleanA)) >= 2 && contentTokenJaccard(cleanA, cleanB) >= 0.90 {
		return true
	}
	return false
}

func sameBookForYear(a, b MetadataCandidate) bool {
	if !titlesMatchForYear(a.Title, b.Title) {
		return false
	}
	if !IsJunkAuthor(a.Author) && !IsJunkAuthor(b.Author) {
		return authorsOverlap(a.Author, b.Author)
	}
	return true
}

// refineCandidateYearsFromOpenLibrary cross-pollinates Open Library's original first_publish_year
// onto matching Apple/Audible candidates so reissue edition dates don't replace original years.
func refineCandidateYearsFromOpenLibrary(cands []MetadataCandidate) {
	var olHits []MetadataCandidate
	for _, c := range cands {
		if c.Source == "openlibrary" && isSensiblePublishYear(c.Year) {
			olHits = append(olHits, c)
		}
	}
	if len(olHits) == 0 {
		return
	}
	for i := range cands {
		if cands[i].Source == "openlibrary" {
			continue
		}
		bestYear := 0
		for _, ol := range olHits {
			if sameBookForYear(cands[i], ol) {
				if bestYear == 0 || ol.Year < bestYear {
					bestYear = ol.Year
				}
			}
		}
		if bestYear > 0 && (cands[i].Year == 0 || bestYear < cands[i].Year) {
			cands[i].Year = bestYear
		}
	}
}

// LookupOriginalPublishYear queries Open Library for a book's original first_publish_year.
// Returns 0 when no high-confidence match is found.
func (s *Service) LookupOriginalPublishYear(ctx context.Context, title, author string) int {
	cleanTitle, inferredAuthor := cleanMetadataQuery(title, author, "")
	if cleanTitle == "" {
		return 0
	}
	cleanAuthor := normalizeAuthorQueryForSearch(author)
	if cleanAuthor == "" {
		cleanAuthor = inferredAuthor
	}
	q := cleanTitle
	if cleanAuthor != "" {
		q = cleanTitle + " " + cleanAuthor
	}
	olCands, err := s.searchOpenLibraryMetadata(ctx, q, 5)
	if err != nil || len(olCands) == 0 {
		return 0
	}
	req := MetadataSearchRequest{
		Title:  cleanTitle,
		Author: cleanAuthor,
	}
	bestYear := 0
	for i := range olCands {
		c := olCands[i]
		if !isSensiblePublishYear(c.Year) {
			continue
		}
		if !titlesMatchForYear(cleanTitle, c.Title) {
			continue
		}
		if cleanAuthor != "" && !IsJunkAuthor(c.Author) && !authorsOverlap(cleanAuthor, c.Author) {
			continue
		}
		if scoreCandidate(&c, req) < 0.74 {
			continue
		}
		if bestYear == 0 || c.Year < bestYear {
			bestYear = c.Year
		}
	}
	return bestYear
}

func canonicalSeriesMatchKey(name string) string {
	s := strings.TrimSpace(name)
	s = seriesParenSuffixRe.ReplaceAllString(s, "")
	s = seriesGenericTailRe.ReplaceAllString(strings.TrimSpace(s), "")
	return db.NormalizeSeriesKey(s)
}

// seriesNamesMatch checks whether two series labels refer to the same series, tolerating
// parenthetical notes like "(Publication Order)", trailing "Series"/"Books", and word-bounded prefixes.
func seriesNamesMatch(targetSeries, candSeries string) bool {
	kt := canonicalSeriesMatchKey(targetSeries)
	kc := canonicalSeriesMatchKey(candSeries)
	if kt == "" || kc == "" {
		return false
	}
	if kt == kc {
		return true
	}
	short, long := kt, kc
	if len(kc) < len(kt) {
		short, long = kc, kt
	}
	if len(short) >= 5 && strings.Contains(" "+long+" ", " "+short+" ") {
		return true
	}
	return false
}

func extractOLSeriesFromTitle(title string) (string, float64) {
	if m := olParenSeriesSeqRe.FindStringSubmatch(title); len(m) == 3 {
		name := strings.TrimSpace(m[1])
		seq := parseSeqFloat(m[2])
		if name != "" && seq > 0 {
			return name, seq
		}
	}
	return "", 0
}

func pickMatchingSeriesEntry(c MetadataCandidate, targetSeries string) (string, float64, bool) {
	for _, se := range c.SeriesEntries {
		if se.Sequence > 0 && seriesNamesMatch(targetSeries, se.Name) {
			return se.Name, se.Sequence, true
		}
	}
	if c.Series != "" && c.SeriesIndex > 0 && seriesNamesMatch(targetSeries, c.Series) {
		return c.Series, c.SeriesIndex, true
	}
	return "", 0, false
}

// LookupSeriesOrder fetches canonical online series numbering (Audible, with Open Library fallback)
// and original first-publish years (Open Library) for all books in a series without modifying the DB.
func (s *Service) LookupSeriesOrder(ctx context.Context, seriesName string, books []SeriesOrderBookInput) (*SeriesOrderPreview, error) {
	preview := &SeriesOrderPreview{
		SeriesName: seriesName,
		Items:      make([]SeriesOrderSuggestion, len(books)),
	}
	if len(books) == 0 {
		return preview, nil
	}

	cleanSeriesName := strings.TrimSpace(seriesParenSuffixRe.ReplaceAllString(seriesName, ""))
	if cleanSeriesName == "" {
		cleanSeriesName = strings.TrimSpace(seriesName)
	}

	const maxWorkers = 4
	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup

	for idx, b := range books {
		wg.Add(1)
		go func(i int, item SeriesOrderBookInput) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			preview.Items[i] = s.lookupSingleBookSeriesOrder(ctx, cleanSeriesName, item)
		}(idx, b)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Sort preview rows into proposed reading order so the diff reads cleanly from #1 upward.
	sort.SliceStable(preview.Items, func(i, j int) bool {
		a, b := preview.Items[i], preview.Items[j]
		seqA := a.SuggestedSequence
		if seqA <= 0 {
			seqA = a.CurrentSequence
		}
		seqB := b.SuggestedSequence
		if seqB <= 0 {
			seqB = b.CurrentSequence
		}
		if (seqA > 0) != (seqB > 0) {
			return seqA > 0
		}
		if seqA != seqB {
			return seqA < seqB
		}
		yrA := a.SuggestedYear
		if yrA <= 0 {
			yrA = a.CurrentYear
		}
		yrB := b.SuggestedYear
		if yrB <= 0 {
			yrB = b.CurrentYear
		}
		if (yrA > 0) != (yrB > 0) {
			return yrA > 0
		}
		if yrA != yrB {
			return yrA < yrB
		}
		return strings.ToLower(a.Title) < strings.ToLower(b.Title)
	})

	for _, it := range preview.Items {
		switch it.Status {
		case "matched":
			preview.MatchedCount++
		case "unchanged":
			preview.MatchedCount++
		case "series_mismatch":
			preview.MismatchCount++
		case "unmatched":
			preview.UnmatchedCount++
		}
		if it.SuggestedSequence > 0 && math.Abs(it.SuggestedSequence-it.CurrentSequence) > 0.001 {
			preview.ChangedSeqCount++
		}
		if it.SuggestedYear > 0 && it.SuggestedYear != it.CurrentYear {
			preview.ChangedYearCount++
		}
	}
	return preview, nil
}

func (s *Service) lookupSingleBookSeriesOrder(ctx context.Context, cleanSeriesName string, item SeriesOrderBookInput) SeriesOrderSuggestion {
	res := SeriesOrderSuggestion{
		BookSlug:        item.BookSlug,
		Title:           item.Title,
		Author:          item.Author,
		CurrentSequence: item.CurrentSequence,
		CurrentYear:     item.CurrentYear,
		Status:          "unmatched",
	}

	cleanTitle, inferredAuthor := cleanMetadataQuery(item.Title, item.Author, cleanSeriesName)
	if cleanTitle == "" {
		res.Note = "Missing title"
		return res
	}
	cleanAuthor := normalizeAuthorQueryForSearch(item.Author)
	if cleanAuthor == "" {
		cleanAuthor = inferredAuthor
	}
	q := cleanTitle
	if cleanAuthor != "" {
		q = cleanTitle + " " + cleanAuthor
	} else if cleanSeriesName != "" {
		q = cleanTitle + " " + cleanSeriesName
	}

	reqAud := MetadataSearchRequest{
		Title:       cleanTitle,
		Author:      cleanAuthor,
		Series:      cleanSeriesName,
		IsAudiobook: true,
	}
	reqOL := MetadataSearchRequest{
		Title:       cleanTitle,
		Author:      cleanAuthor,
		Series:      cleanSeriesName,
		IsAudiobook: false,
	}

	// Query Audible and Open Library concurrently for this book.
	var (
		audCands []MetadataCandidate
		olCands  []MetadataCandidate
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if items, err := s.searchAudible(ctx, q, 6); err == nil {
			audCands = items
		}
	}()
	go func() {
		defer wg.Done()
		if items, err := s.searchOpenLibraryMetadata(ctx, q, 5); err == nil {
			olCands = items
		}
	}()
	wg.Wait()

	// Score Open Library candidates for original first-publish year (+ rare "(Series #N)" fallback).
	var (
		olYear        int
		olBestTitle   string
		olSeriesName  string
		olSeriesSeq   float64
		olBestScore   float64
	)
	for i := range olCands {
		c := olCands[i]
		sc := scoreCandidate(&c, reqOL)
		if sc < 0.74 {
			continue
		}
		if cleanAuthor != "" && !IsJunkAuthor(c.Author) && !authorsOverlap(cleanAuthor, c.Author) {
			continue
		}
		if sc > olBestScore {
			olBestScore = sc
			olBestTitle = strings.TrimSpace(olParenSeriesSeqRe.ReplaceAllString(c.Title, ""))
		}
		if isSensiblePublishYear(c.Year) && titlesMatchForYear(cleanTitle, c.Title) {
			if olYear == 0 || c.Year < olYear {
				olYear = c.Year
			}
		}
		if olSeriesSeq == 0 {
			if sn, sq := extractOLSeriesFromTitle(c.Title); sn != "" && sq > 0 && seriesNamesMatch(cleanSeriesName, sn) {
				olSeriesName = sn
				olSeriesSeq = sq
			}
		}
	}

	pickBestAudible := func(list []MetadataCandidate) (bestMatch *MetadataCandidate, matchSeries string, matchSeq float64, mismatch *MetadataCandidate) {
		bestMatchScore := 0.0
		bestOtherScore := 0.0
		for i := range list {
			c := list[i]
			sc := scoreCandidate(&c, reqAud)
			if sc < 0.74 {
				continue
			}
			if cleanAuthor != "" && !IsJunkAuthor(c.Author) && !authorsOverlap(cleanAuthor, c.Author) && !c.AuthorWasNarrator {
				continue
			}
			c.Score = sc
			if sn, sq, ok := pickMatchingSeriesEntry(c, cleanSeriesName); ok {
				if bestMatch == nil || sc > bestMatchScore {
					cp := c
					bestMatch = &cp
					matchSeries = sn
					matchSeq = sq
					bestMatchScore = sc
				}
			} else if c.Series != "" && c.SeriesIndex > 0 {
				if mismatch == nil || sc > bestOtherScore {
					cp := c
					mismatch = &cp
					bestOtherScore = sc
				}
			}
		}
		return bestMatch, matchSeries, matchSeq, mismatch
	}

	bestMatch, matchSeries, matchSeq, mismatch := pickBestAudible(audCands)

	// If Audible missed due to a minor local typo (e.g. "The Long Patroll" vs "The Long Patrol")
	// and Open Library resolved the clean title, retry Audible once with the cleaned title.
	if bestMatch == nil && mismatch == nil && olBestTitle != "" && !strings.EqualFold(olBestTitle, cleanTitle) {
		retryQ := olBestTitle
		if cleanAuthor != "" {
			retryQ = olBestTitle + " " + cleanAuthor
		}
		if retryItems, err := s.searchAudible(ctx, retryQ, 6); err == nil && len(retryItems) > 0 {
			bestMatch, matchSeries, matchSeq, mismatch = pickBestAudible(retryItems)
		}
	}

	// Determine suggested original publication year (never overwrite an earlier valid year with a newer reissue).
	if olYear > 0 {
		if item.CurrentYear == 0 || olYear <= item.CurrentYear {
			res.SuggestedYear = olYear
		} else {
			res.SuggestedYear = item.CurrentYear
		}
	} else if item.CurrentYear == 0 && bestMatch != nil && isSensiblePublishYear(bestMatch.Year) {
		res.SuggestedYear = bestMatch.Year
	}

	if bestMatch != nil && matchSeq > 0 {
		res.SuggestedSequence = matchSeq
		res.MatchedTitle = bestMatch.Title
		res.MatchedSeries = matchSeries
		res.Source = "audible"
		res.Confidence = bestMatch.Score
		seqChanged := math.Abs(res.SuggestedSequence-item.CurrentSequence) > 0.001
		yrChanged := res.SuggestedYear > 0 && res.SuggestedYear != item.CurrentYear
		if seqChanged || yrChanged {
			res.Status = "matched"
		} else {
			res.Status = "unchanged"
		}
		return res
	}

	if olSeriesSeq > 0 {
		res.SuggestedSequence = olSeriesSeq
		res.MatchedTitle = olBestTitle
		res.MatchedSeries = olSeriesName
		res.Source = "openlibrary"
		res.Confidence = olBestScore
		seqChanged := math.Abs(res.SuggestedSequence-item.CurrentSequence) > 0.001
		yrChanged := res.SuggestedYear > 0 && res.SuggestedYear != item.CurrentYear
		if seqChanged || yrChanged {
			res.Status = "matched"
		} else {
			res.Status = "unchanged"
		}
		return res
	}

	if mismatch != nil {
		res.MatchedTitle = mismatch.Title
		res.MatchedSeries = mismatch.Series
		res.Source = "audible"
		res.Confidence = mismatch.Score
		res.Status = "series_mismatch"
		res.Note = fmt.Sprintf("Listed under %q (#%g) on Audible", mismatch.Series, mismatch.SeriesIndex)
		return res
	}

	if res.SuggestedYear > 0 && res.SuggestedYear != item.CurrentYear {
		res.MatchedTitle = olBestTitle
		res.Source = "openlibrary"
		res.Confidence = olBestScore
		res.Status = "year_only"
		res.Note = "No series number found online; original year found on Open Library"
		return res
	}

	res.Note = "Not found on Audible or Open Library"
	return res
}

// DownloadCoverImage downloads and validates a remote cover image (JPEG, PNG, or WebP, <= 5 MB).
// When allowAnyPublicHost is false, only allowlisted metadata CDNs are permitted.
// Both modes block private/loopback/link-local IPs on every hop.
func (s *Service) DownloadCoverImage(ctx context.Context, rawURL string, allowAnyPublicHost bool) ([]byte, string, string, error) {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, "", "", fmt.Errorf("invalid image URL")
	}
	if allowAnyPublicHost {
		if u.Scheme != "https" && u.Scheme != "http" {
			return nil, "", "", fmt.Errorf("image URL must use http or https")
		}
	} else {
		if u.Scheme != "https" {
			return nil, "", "", fmt.Errorf("cover URL must use https")
		}
		if !IsAllowedMetadataCoverHost(u.Hostname()) {
			return nil, "", "", fmt.Errorf("disallowed cover host %q", u.Hostname())
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", "", err
	}
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Accept", "image/jpeg,image/png,image/webp,*/*;q=0.5")

	resp, err := s.imageHTTPClient(allowAnyPublicHost).Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", "", fmt.Errorf("cover fetch returned HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(data) > maxCoverBytes {
		return nil, "", "", fmt.Errorf("cover image exceeds 5 MB limit")
	}
	if len(data) < 512 {
		return nil, "", "", fmt.Errorf("cover image is empty or placeholder")
	}

	ct, ext, err := ValidateCoverImageBytes(data)
	if err != nil {
		return nil, "", "", err
	}
	return data, ct, ext, nil
}

// ValidateCoverImageBytes inspects magic bytes and allows only JPEG, PNG, or WebP images <= 5 MB.
func ValidateCoverImageBytes(data []byte) (contentType string, ext string, err error) {
	if len(data) == 0 {
		return "", "", fmt.Errorf("empty image file")
	}
	if len(data) > maxCoverBytes {
		return "", "", fmt.Errorf("image exceeds 5 MB limit")
	}
	ct := http.DetectContentType(data)
	switch ct {
	case "image/jpeg":
		return ct, ".jpg", nil
	case "image/png":
		return ct, ".png", nil
	case "image/webp":
		return ct, ".webp", nil
	default:
		return "", "", fmt.Errorf("unsupported image type %q (use JPEG, PNG, or WebP)", ct)
	}
}
