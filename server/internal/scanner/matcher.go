package scanner

import (
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type MatchSummary struct {
	AutoMerged         int `json:"auto_merged"`
	SuggestionsCreated int `json:"suggestions_created"`
}

var (
	reCalibreID      = regexp.MustCompile(`\s*\(\s*\d{1,7}\s*\)\s*$`)
	reFormatTag      = regexp.MustCompile(`(?i)[\(\[]\s*(?:unabridged|abridged|audiobook|audio\s*book|mp3|m4b)\s*[\)\]]`)
	reDramatized     = regexp.MustCompile(`(?i)\b(?:dramatized(?:\s+adaptation)?|full[\s-]+cast|radio\s+drama|graphic\s*audio)\b`)
	reEditionTag     = regexp.MustCompile(`(?i)\b(?:(?:new\s+classic|revised|expanded|deluxe|special|collector'?s?|illustrated|anniversary|centennial|definitive|complete|unabridged|\d+(?:st|nd|rd|th)\s+anniversary|tenth\s+anniversary|twentieth\s+anniversary)\s+edition)\b`)
	reSeriesNumTag   = regexp.MustCompile(`(?i)\b(?:book|vol(?:ume)?\.?|part|episode|installment)\s*#?\s*(\d+|i|ii|iii|iv|v|vi|vii|viii|ix|x|xi|xii)\b`)
	reHashNumTag     = regexp.MustCompile(`#\s*(\d+)\b`)
	reTrailingNumTag = regexp.MustCompile(`(?i)\s+(\d{1,2}|ii|iii|iv|v|vi|vii|viii|ix|x)\s*$`)
	reBoxSet         = regexp.MustCompile(`(?i)\b(?:box\s*set|boxset|omnibus|trilogy|tetralogy|anthology|complete\s+series|complete\s+collection|collected\s+works|books?\s+\d+\s*(?:[-–—]|to|through|&)\s*\d+|\d+\s*-?\s*book\s+(?:set|bundle|collection|pack))\b`)
	reAbridged       = regexp.MustCompile(`(?i)\babridged\b`)
	reSeriesTrimPart = regexp.MustCompile(`(?i)\b(?:book|vol(?:ume)?\.?|part|episode)\s*#?\s*(?:\d+|i|ii|iii|iv|v|vi|vii|viii|ix|x|xi|xii)\b`)
)

var matchStopWords = map[string]bool{
	"the": true, "a": true, "an": true, "of": true, "and": true,
	"in": true, "on": true, "at": true, "to": true, "for": true,
	"by": true, "with": true, "from": true, "into": true,
	"book": true, "vol": true, "volume": true, "part": true,
	"edition": true, "series": true, "novel": true, "audiobook": true,
	"unabridged": true, "abridged": true,
}

func IsBoxSetOrOmnibus(title string) bool {
	return reBoxSet.MatchString(title)
}

func IsAbridgedTitle(title string) bool {
	return reAbridged.MatchString(title)
}

func IsDramatizedTitle(title string) bool {
	return reDramatized.MatchString(title)
}

func IsGraphicOrComicBook(b db.BookRow) bool {
	return IsGraphicOrComicText(b.Title) ||
		IsGraphicOrComicText(b.Subtitle) ||
		IsGraphicOrComicText(b.Author) ||
		IsGraphicOrComicText(b.Genre)
}

// NormalizeTitleForMatch strips Calibre IDs, format tags, edition tags, and punctuation.
func NormalizeTitleForMatch(raw string) string {
	s := strings.TrimSpace(raw)
	s = reCalibreID.ReplaceAllString(s, "")
	s = reFormatTag.ReplaceAllString(s, " ")
	s = reDramatized.ReplaceAllString(s, " ")
	s = reEditionTag.ReplaceAllString(s, " ")
	return textnorm.CleanAlphaNumSpaces(s)
}

func stripLeadingArticle(norm string) string {
	parts := strings.Fields(norm)
	if len(parts) >= 2 && (parts[0] == "the" || parts[0] == "a" || parts[0] == "an") {
		return strings.Join(parts[1:], " ")
	}
	return norm
}

func parseSmallRomanOrInt(tok string) int {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "i":
		return 1
	case "ii":
		return 2
	case "iii":
		return 3
	case "iv":
		return 4
	case "v":
		return 5
	case "vi":
		return 6
	case "vii":
		return 7
	case "viii":
		return 8
	case "ix":
		return 9
	case "x":
		return 10
	case "xi":
		return 11
	case "xii":
		return 12
	}
	n := 0
	for _, c := range tok {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// extractBookNumber extracts an explicit book/volume/part number (e.g. "Book 2", "Volume III", "#3", or trailing "2"), or 0.
func extractBookNumber(raw string) int {
	cleaned := reCalibreID.ReplaceAllString(strings.TrimSpace(raw), "")
	cleaned = reFormatTag.ReplaceAllString(cleaned, " ")
	for _, re := range []*regexp.Regexp{reSeriesNumTag, reHashNumTag} {
		if m := re.FindStringSubmatch(cleaned); len(m) >= 2 {
			if n := parseSmallRomanOrInt(m[1]); n > 0 {
				return n
			}
		}
	}
	if m := reTrailingNumTag.FindStringSubmatch(cleaned); len(m) >= 2 {
		// Only treat a trailing small number/roman numeral as a sequel index if preceded by at least one word (e.g. "Dune 2", not "1984")
		prefix := strings.TrimSpace(cleaned[:len(cleaned)-len(m[0])])
		if len(strings.Fields(prefix)) >= 1 {
			if n := parseSmallRomanOrInt(m[1]); n > 0 && n <= 20 {
				return n
			}
		}
	}
	return 0
}

func effectiveBookNumber(title string, seriesIndex float64) int {
	if n := extractBookNumber(title); n > 0 {
		return n
	}
	if seriesIndex > 0 && seriesIndex == float64(int(seriesIndex)) {
		return int(seriesIndex)
	}
	return 0
}

// splitMainTitleAndSubtitle returns (mainTitle, hasSubtitle) when a title has a colon/dash/parenthetical suffix.
func splitMainTitleAndSubtitle(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	s = reCalibreID.ReplaceAllString(s, "")
	s = reFormatTag.ReplaceAllString(s, " ")
	s = reDramatized.ReplaceAllString(s, " ")
	s = reEditionTag.ReplaceAllString(s, " ")
	// Check parenthetical series suffix like "The Way of Kings (Stormlight Archive, Book 1)"
	if idx := strings.IndexByte(s, '('); idx > 2 {
		return textnorm.CleanAlphaNumSpaces(s[:idx]), true
	}
	for _, sep := range []string{":", " - ", " — ", " – "} {
		if idx := strings.Index(s, sep); idx > 2 {
			return textnorm.CleanAlphaNumSpaces(s[:idx]), true
		}
	}
	return textnorm.CleanAlphaNumSpaces(s), false
}

func stripSeriesText(normTitle, normSeries string) string {
	s := reSeriesTrimPart.ReplaceAllString(normTitle, " ")
	if normSeries != "" {
		s = strings.ReplaceAll(" "+s+" ", " "+normSeries+" ", " ")
	}
	return strings.Join(strings.Fields(s), " ")
}

func significantTitleTokens(norm string) []string {
	raw := strings.Fields(reSeriesTrimPart.ReplaceAllString(norm, " "))
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, w := range raw {
		if matchStopWords[w] || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	if len(out) == 0 {
		for _, w := range raw {
			if !seen[w] {
				seen[w] = true
				out = append(out, w)
			}
		}
	}
	return out
}

type parsedAuthor struct {
	full      string
	first     string
	firstInit rune
	last      string
	collapsed string // initials merged, e.g. "cs lewis"
}

func parseAuthors(raw string) []parsedAuthor {
	parsed := textnorm.ParseAuthorList(raw)
	if len(parsed) == 0 {
		return nil
	}
	out := make([]parsedAuthor, 0, len(parsed))
	for _, pa := range parsed {
		norm := textnorm.CleanAlphaNumSpaces(textnorm.StripHonorifics(pa.Name))
		if norm == "" || textnorm.GenericAuthors[norm] {
			continue
		}
		fields := strings.Fields(norm)
		if len(fields) == 0 {
			continue
		}
		last := fields[len(fields)-1]
		first := ""
		var firstInit rune
		if len(fields) >= 2 {
			first = fields[0]
			firstInit = []rune(first)[0]
		}
		out = append(out, parsedAuthor{
			full:      norm,
			first:     first,
			firstInit: firstInit,
			last:      last,
			collapsed: textnorm.NormalizeAuthorKey(pa.Name),
		})
	}
	return out
}

// AuthorsMatch checks whether two author strings refer to the same author.
// Returns (matched, strong).
func AuthorsMatch(a, b string) (bool, bool) {
	pa := parseAuthors(a)
	pb := parseAuthors(b)
	if len(pa) == 0 || len(pb) == 0 {
		return false, false
	}
	for _, x := range pa {
		for _, y := range pb {
			if x.full == y.full || x.collapsed == y.collapsed {
				return true, true
			}
			if x.last == y.last && len(x.last) >= 2 {
				if x.first != "" && y.first != "" {
					// Match exact first name, OR initial match ONLY when at least one side is a 1-letter initial
					// (so "John Smith" and "Jane Smith" do not match!).
					if x.first == y.first || ((len([]rune(x.first)) == 1 || len([]rune(y.first)) == 1) && x.firstInit == y.firstInit) {
						return true, true
					}
					continue
				}
				// One side has surname only (e.g. "Orwell" vs "George Orwell")
				if len(x.last) >= 4 {
					return true, false
				}
			}
		}
	}
	return false, false
}

// ScoreBookPair evaluates how likely an EPUB book and an external audiobook represent the same work.
// Returns (score in [0,1], human-readable reason, whether auto-merge is permitted).
func ScoreBookPair(epub, audio db.BookRow) (float64, string, bool) {
	// Guardrail: never match a box set / omnibus against a single book.
	if IsBoxSetOrOmnibus(epub.Title) != IsBoxSetOrOmnibus(audio.Title) {
		return 0, "", false
	}

	abridged := IsAbridgedTitle(audio.Title) || (IsAbridgedTitle(epub.Title) != IsAbridgedTitle(audio.Title))
	dramatized := IsDramatizedTitle(audio.Title) != IsDramatizedTitle(epub.Title)
	graphic := IsGraphicOrComicBook(epub) != IsGraphicOrComicBook(audio)
	applyEditionGuards := func(score float64, reason string, allowAuto bool) (float64, string, bool) {
		if abridged {
			if score > 0.85 {
				score = 0.85
			}
			reason += " (Abridged)"
			allowAuto = false
		}
		if dramatized {
			if score > 0.85 {
				score = 0.85
			}
			reason += " (Dramatized)"
			allowAuto = false
		}
		if graphic {
			if score > 0.80 {
				score = 0.80
			}
			reason += " (Graphic Novel/Comic)"
			allowAuto = false
		}
		return score, reason, allowAuto
	}

	// Tier 1: Exact ISBN-13 (with ISBN-10 conversion) or ASIN match.
	isbnE := textnorm.NormalizeISBN13(epub.ISBN)
	isbnA := textnorm.NormalizeISBN13(audio.ISBN)
	if isbnE != "" && isbnE == isbnA {
		return applyEditionGuards(1.0, "Exact ISBN match", true)
	}
	asinE := textnorm.ExtractASIN(epub.ISBN)
	asinA := textnorm.ExtractASIN(audio.ISBN)
	if asinE != "" && asinE == asinA {
		return applyEditionGuards(1.0, "Exact ASIN match", true)
	}

	// Guardrail: explicit conflicting book/volume numbers across title & series_index (e.g. Book 1 vs Book 2).
	numE := effectiveBookNumber(epub.Title, epub.SeriesIndex)
	numA := effectiveBookNumber(audio.Title, audio.SeriesIndex)
	if numE > 0 && numA > 0 && numE != numA {
		return 0, "", false
	}
	if epub.SeriesIndex > 0 && audio.SeriesIndex > 0 && epub.SeriesIndex != audio.SeriesIndex {
		return 0, "", false
	}

	baseE := NormalizeTitleForMatch(epub.Title)
	baseA := NormalizeTitleForMatch(audio.Title)
	if baseE == "" || baseA == "" {
		return 0, "", false
	}
	noArtE := stripLeadingArticle(baseE)
	noArtA := stripLeadingArticle(baseA)

	epGenAuth := textnorm.IsGenericAuthor(epub.Author)
	auGenAuth := textnorm.IsGenericAuthor(audio.Author)
	authMatch, strongAuth := AuthorsMatch(epub.Author, audio.Author)

	if !epGenAuth && !auGenAuth && !authMatch {
		return 0, "", false
	}
	if epGenAuth || auGenAuth {
		// Missing/generic author on one side: only allow a manual suggestion when title matches exactly and is distinctive.
		toks := significantTitleTokens(baseE)
		if (baseE == baseA || noArtE == noArtA) && (len(baseE) >= 8 || len(toks) >= 2) {
			return applyEditionGuards(0.80, "Exact title match (verify author)", false)
		}
		return 0, "", false
	}

	// Tier 2: High-confidence exact title match with matching author.
	if baseE == baseA || noArtE == noArtA {
		if strongAuth {
			return applyEditionGuards(0.98, "Exact author & title match", true)
		}
		return applyEditionGuards(0.92, "Author surname & exact title match", true)
	}

	// Check main-title match ONLY when ONE side has no subtitle and equals the other's main title before `:`/`-`/`(`
	// (e.g. "The Way of Kings" vs "The Way of Kings: Book 1 of the Stormlight Archive").
	// Never match two DIFFERENT subtitles sharing a series prefix (e.g. "Mistborn: The Final Empire" vs "Mistborn: The Well of Ascension")!
	mainERaw, hasSubE := splitMainTitleAndSubtitle(epub.Title)
	mainARaw, hasSubA := splitMainTitleAndSubtitle(audio.Title)
	mainE := stripLeadingArticle(mainERaw)
	mainA := stripLeadingArticle(mainARaw)
	seriesE := textnorm.CleanAlphaNumSpaces(epub.Series)
	seriesA := textnorm.CleanAlphaNumSpaces(audio.Series)
	knownSeries := seriesE
	if knownSeries == "" {
		knownSeries = seriesA
	}

	if hasSubE != hasSubA && mainE != "" && mainE == mainA && len(mainE) >= 4 && mainE != stripLeadingArticle(knownSeries) {
		hasSeriesCue := (knownSeries != "" && (strings.Contains(baseE, knownSeries) || strings.Contains(baseA, knownSeries))) ||
			reSeriesNumTag.MatchString(epub.Title) || reSeriesNumTag.MatchString(audio.Title)
		if hasSeriesCue && strongAuth {
			return applyEditionGuards(0.92, "Exact author & main title (series tag stripped)", true)
		}
		return applyEditionGuards(0.86, "Same author & matching main title", false)
	}

	// Check stripping known series metadata from titles (when both sides share explicit Series metadata).
	if seriesE != "" && seriesA != "" && seriesE == seriesA {
		coreE := stripLeadingArticle(stripSeriesText(baseE, seriesE))
		coreA := stripLeadingArticle(stripSeriesText(baseA, seriesA))
		if coreE != "" && coreE == coreA && len(coreE) >= 3 {
			return applyEditionGuards(0.93, "Exact author, series & title match", strongAuth)
		}
	}

	// Tier 3: Same author + strong title token overlap (e.g. "Mistborn: The Final Empire" vs "The Final Empire - Mistborn Book 1").
	toksE := significantTitleTokens(baseE)
	toksA := significantTitleTokens(baseA)
	if len(toksE) == 0 || len(toksA) == 0 {
		return 0, "", false
	}
	setE := make(map[string]bool, len(toksE))
	for _, t := range toksE {
		setE[t] = true
	}
	overlap := 0
	for _, t := range toksA {
		if setE[t] {
			overlap++
		}
	}
	if overlap == 0 {
		return 0, "", false
	}

	union := len(setE) + len(toksA) - overlap
	jaccard := float64(overlap) / float64(union)
	minLen := len(toksE)
	if len(toksA) < minLen {
		minLen = len(toksA)
	}
	containment := float64(overlap) / float64(minLen)

	// Require at least 2 shared meaningful tokens OR a single distinctive >=6 char word covering the full shorter title.
	if overlap < 2 && !(overlap == 1 && minLen == 1 && len(toksE[0]) >= 6 && len(toksA[0]) >= 6) {
		return 0, "", false
	}

	// Blend Jaccard (0.65) and containment (0.35) into fuzzy suggestion band [0.72, 0.88].
	combined := 0.65*jaccard + 0.35*containment
	if combined < 0.72 {
		return 0, "", false
	}
	score := 0.72 + (combined-0.72)*(0.88-0.72)/(1.0-0.72)
	if score > 0.88 {
		score = 0.88
	}
	reason := "Same author & similar title"
	if jaccard >= 0.99 {
		reason = "Same author & matching title tokens"
	}
	return applyEditionGuards(score, reason, false)
}

// MatchCrossLibrary scans unmatched EPUB-only and external Audiobook-only books, auto-merges
// high-confidence non-ambiguous pairs, and records fuzzy/abridged/ambiguous pairs as pending match_suggestions.
func (s *Service) MatchCrossLibrary() (*MatchSummary, error) {
	s.matchMu.Lock()
	defer s.matchMu.Unlock()

	summary := &MatchSummary{}
	if s.DB == nil {
		return summary, nil
	}
	_ = s.DB.PruneStalePendingMatchSuggestions()

	books, err := s.DB.ListBooks()
	if err != nil {
		return summary, err
	}
	trackCounts, err := s.DB.ListBookAudioTrackCounts()
	if err != nil {
		return summary, err
	}
	rejected, err := s.DB.ListRejectedMatchPairs()
	if err != nil {
		return summary, err
	}

	var epubs []db.BookRow
	var audios []db.BookRow
	epubPathBySlug := map[string]string{}
	for _, b := range books {
		if b.Hidden || b.Missing {
			continue
		}
		if b.HasEPUB {
			// Skip books that already have external audio tracks or already have aligned/rendered imported audio.
			if trackCounts[b.Slug] > 0 || b.AudioSource == "imported" {
				continue
			}
			// Do not auto-overwrite a book that already has rendered TTS audio.
			if b.RenderedChapters > 0 || b.HasAlignment {
				continue
			}
			// Skip already-extracted EPUBs that yielded 0 text chapters (e.g. image-only graphic novels/comics).
			if b.EpubExtracted && b.ChapterCount == 0 {
				continue
			}
			// Also check book_sources in case tracks were empty, and capture EPUB source path for matchability checks.
			if srcs, err := s.DB.ListBookSourcesForBook(b.Slug); err == nil {
				hasAudSrc := false
				for _, src := range srcs {
					if src.MediaKind == "audiobook" {
						hasAudSrc = true
						break
					}
					if src.MediaKind == "epub" && src.SourcePath != "" && epubPathBySlug[b.Slug] == "" {
						epubPathBySlug[b.Slug] = src.SourcePath
					}
				}
				if hasAudSrc {
					continue
				}
			}
			epubs = append(epubs, b)
		} else if b.Origin == "external" && trackCounts[b.Slug] > 0 {
			audios = append(audios, b)
		}
	}

	if len(epubs) == 0 || len(audios) == 0 {
		return summary, nil
	}

	type candidate struct {
		epub      db.BookRow
		audio     db.BookRow
		score     float64
		reason    string
		autoMerge bool
	}

	type epubCheckResult struct {
		unsuitable bool
		reason     string
	}
	epubSuitability := map[string]epubCheckResult{}
	checkEPUB := func(slug string) (bool, string) {
		if res, ok := epubSuitability[slug]; ok {
			return res.unsuitable, res.reason
		}
		p := epubPathBySlug[slug]
		if p == "" || !fsutil.IsEPUBExt(p) {
			epubSuitability[slug] = epubCheckResult{}
			return false, ""
		}
		bad, rsn := InspectEPUBMatchability(p)
		epubSuitability[slug] = epubCheckResult{unsuitable: bad, reason: rsn}
		return bad, rsn
	}

	var cands []candidate
	for _, ep := range epubs {
		for _, au := range audios {
			if rejected[[2]string{ep.Slug, au.Slug}] {
				continue
			}
			score, reason, autoOK := ScoreBookPair(ep, au)
			if score < 0.72 {
				continue
			}
			if bad, epReason := checkEPUB(ep.Slug); bad {
				autoOK = false
				if score > 0.78 {
					score = 0.78
				}
				if !strings.Contains(reason, epReason) {
					reason += " (" + epReason + ")"
				}
			}
			cands = append(cands, candidate{
				epub:      ep,
				audio:     au,
				score:     score,
				reason:    reason,
				autoMerge: autoOK && score >= 0.90,
			})
		}
	}
	if len(cands) == 0 {
		return summary, nil
	}

	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		if cands[i].epub.Slug != cands[j].epub.Slug {
			return cands[i].epub.Slug < cands[j].epub.Slug
		}
		return cands[i].audio.Slug < cands[j].audio.Slug
	})

	// Ambiguity guardrail: if an EPUB or Audiobook has any runner-up candidate within 0.05 of its top
	// auto-merge score, demote auto-merge on that book so the admin chooses the right edition.
	allByEPUB := map[string][]int{}
	allByAudio := map[string][]int{}
	for idx, c := range cands {
		allByEPUB[c.epub.Slug] = append(allByEPUB[c.epub.Slug], idx)
		allByAudio[c.audio.Slug] = append(allByAudio[c.audio.Slug], idx)
	}
	demoteComp := func(groups map[string][]int) {
		for _, idxs := range groups {
			if len(idxs) < 2 || !cands[idxs[0]].autoMerge {
				continue
			}
			topScore := cands[idxs[0]].score
			if topScore-cands[idxs[1]].score <= 0.05 {
				for _, idx := range idxs {
					if cands[idx].autoMerge {
						cands[idx].autoMerge = false
						if !strings.Contains(cands[idx].reason, "multiple candidates") {
							cands[idx].reason += " (multiple candidates)"
						}
					}
				}
			}
		}
	}
	demoteComp(allByEPUB)
	demoteComp(allByAudio)

	mergedEPUB := map[string]bool{}
	mergedAudio := map[string]bool{}

	// Pass 1: Execute high-confidence non-conflicting auto-merges.
	for _, c := range cands {
		if !c.autoMerge || mergedEPUB[c.epub.Slug] || mergedAudio[c.audio.Slug] {
			continue
		}
		if s.IsSlugBusy != nil && (s.IsSlugBusy(c.epub.Slug) || s.IsSlugBusy(c.audio.Slug)) {
			continue
		}
		// Never auto-merge onto a book that already has local uploaded source_audio/.
		if s.BooksDir != "" {
			if st, err := os.Stat(filepath.Join(s.BooksDir, c.epub.Slug, "source_audio")); err == nil && st.IsDir() {
				continue
			}
		}
		suggID := "match-" + uuid.NewString()[:12]
		if err := s.DB.MergeExternalAudioIntoEPUB(c.epub.Slug, c.audio.Slug, false, suggID, c.score, c.reason); err != nil {
			log.Printf("[matcher] auto-merge %s + %s failed: %v", c.epub.Slug, c.audio.Slug, err)
			continue
		}
		if s.BooksDir != "" || s.Lib != nil {
			if aErr := s.libService().AttachExternalAudioOnDisk(c.epub.Slug, c.audio.Narrator); aErr != nil {
				log.Printf("[matcher] attach external audio on disk for %s: %v", c.epub.Slug, aErr)
			}
		}
		s.cleanupEmptySidecarDir(c.audio.Slug)
		mergedEPUB[c.epub.Slug] = true
		mergedAudio[c.audio.Slug] = true
		summary.AutoMerged++
	}

	// Pass 2: Record pending suggestions for remaining unmatched books (cap to top 3 per book).
	suggCountEPUB := map[string]int{}
	suggCountAudio := map[string]int{}
	for _, c := range cands {
		if mergedEPUB[c.epub.Slug] || mergedAudio[c.audio.Slug] {
			continue
		}
		if suggCountEPUB[c.epub.Slug] >= 3 || suggCountAudio[c.audio.Slug] >= 3 {
			continue
		}
		err := s.DB.UpsertMatchSuggestion(db.MatchSuggestionRow{
			ID:        "match-" + uuid.NewString()[:12],
			EPUBSlug:  c.epub.Slug,
			AudioSlug: c.audio.Slug,
			Score:     c.score,
			Reason:    c.reason,
			Status:    "pending",
		})
		if err == nil {
			suggCountEPUB[c.epub.Slug]++
			suggCountAudio[c.audio.Slug]++
			summary.SuggestionsCreated++
		}
	}

	if (summary.AutoMerged > 0 || summary.SuggestionsCreated > 0) && s.Hub != nil {
		s.Hub.Publish("library_updated", map[string]string{"slug": "*"})
	}
	return summary, nil
}

// cleanupEmptySidecarDir removes books/<slug>/ if it exists for a merged external audiobook and holds no EPUB or TTS artifacts.
func (s *Service) cleanupEmptySidecarDir(slug string) {
	if s.BooksDir == "" || slug == "" {
		return
	}
	dir := filepath.Join(s.BooksDir, slug)
	if _, err := os.Stat(dir); err != nil {
		return
	}
	// Only remove if it has no original.epub and no segments.json (pure external audio sidecar).
	if _, err := os.Stat(filepath.Join(dir, "original.epub")); err == nil {
		return
	}
	if _, err := os.Stat(filepath.Join(dir, "segments.json")); err == nil {
		return
	}
	_ = os.RemoveAll(dir)
}

func (s *Service) AllocateStandaloneAudioSlug(epubSlug, title, author string) string {
	if prev, err := s.DB.GetAcceptedAudioSlugForEPUB(epubSlug); err == nil && prev != "" && prev != epubSlug && s.isSlugFree(prev) {
		return prev
	}
	base := BookSlug(title)
	if base != epubSlug && s.isSlugFree(base) {
		return base
	}
	cand := base + "-audiobook"
	if len(cand) > 96 {
		cand = strings.TrimRight(cand[:96], "-")
	}
	if s.isSlugFree(cand) {
		return cand
	}
	return s.allocateSlug(title+" audiobook", author)
}
