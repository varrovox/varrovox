package scanner

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/library"
)

// MatchSummary reports the result of a cross-library matching pass.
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
	reUnabridged     = regexp.MustCompile(`(?i)\bunabridged\b`)
	reISBNNonAlnum   = regexp.MustCompile(`[^0-9Xx]`)
	reASIN           = regexp.MustCompile(`(?i)\b(B0[A-Z0-9]{8})\b`)
	reHonorifics     = regexp.MustCompile(`(?i)\b(?:sir|dr|mr|mrs|ms|prof|professor|rev|reverend|st|saint|jr|sr|phd|md|esq)\b\.?`)
	reAuthorSplit    = regexp.MustCompile(`(?i)\s*(?:;|/|&|\band\b)\s*`)
	reSeriesTrimPart = regexp.MustCompile(`(?i)\b(?:book|vol(?:ume)?\.?|part|episode)\s*#?\s*(?:\d+|i|ii|iii|iv|v|vi|vii|viii|ix|x|xi|xii)\b`)
	reJunkAuthorTag  = regexp.MustCompile(`(?i)(?:https?://|www\.\S+|\b(?:mp3wrap|mp3splt|audiobooksforfree)\b|^(?:[a-z0-9-]+\.)+(?:com|net|org|io|info|biz)(?:/\S*)?$)`)
)

var matchStopWords = map[string]bool{
	"the": true, "a": true, "an": true, "of": true, "and": true,
	"in": true, "on": true, "at": true, "to": true, "for": true,
	"by": true, "with": true, "from": true, "into": true,
	"book": true, "vol": true, "volume": true, "part": true,
	"edition": true, "series": true, "novel": true, "audiobook": true,
	"unabridged": true, "abridged": true,
}

var genericAuthors = map[string]bool{
	"": true, "unknown": true, "unknown author": true, "unknown artist": true,
	"artist": true, "author": true, "track": true,
	"librivox": true, "various": true, "various authors": true, "various artists": true,
	"anonymous": true, "none": true, "audiobook": true, "audiobooks": true,
}

func foldLatinDiacritic(r rune) string {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā', 'ă', 'ą':
		return "a"
	case 'æ':
		return "ae"
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return "c"
	case 'ď', 'đ':
		return "d"
	case 'è', 'é', 'ê', 'ë', 'ē', 'ĕ', 'ė', 'ę', 'ě':
		return "e"
	case 'ĝ', 'ğ', 'ġ', 'ģ':
		return "g"
	case 'ĥ', 'ħ':
		return "h"
	case 'ì', 'í', 'î', 'ï', 'ĩ', 'ī', 'ĭ', 'į', 'ı':
		return "i"
	case 'ĵ':
		return "j"
	case 'ķ':
		return "k"
	case 'ĺ', 'ļ', 'ľ', 'ŀ', 'ł':
		return "l"
	case 'ñ', 'ń', 'ņ', 'ň':
		return "n"
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'ō', 'ŏ', 'ő':
		return "o"
	case 'œ':
		return "oe"
	case 'ŕ', 'ŗ', 'ř':
		return "r"
	case 'ś', 'ŝ', 'ş', 'š':
		return "s"
	case 'ß':
		return "ss"
	case 'ţ', 'ť', 'ŧ':
		return "t"
	case 'ù', 'ú', 'û', 'ü', 'ũ', 'ū', 'ŭ', 'ů', 'ű', 'ų':
		return "u"
	case 'ŵ':
		return "w"
	case 'ý', 'ÿ', 'ŷ':
		return "y"
	case 'ź', 'ż', 'ž':
		return "z"
	default:
		return string(r)
	}
}

func asciiFoldLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if r < 128 {
			b.WriteRune(r)
		} else if unicode.Is(unicode.Mn, r) {
			// Skip combining diacritical marks
			continue
		} else {
			b.WriteString(foldLatinDiacritic(r))
		}
	}
	return b.String()
}

func cleanAlphaNumSpaces(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "\u2019", "")
	s = strings.ReplaceAll(s, "\u2018", "")
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range asciiFoldLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// NormalizeISBN13 normalizes ISBN-10 or ISBN-13 into canonical 13-digit ISBN-13, or returns "".
func NormalizeISBN13(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(strings.ToLower(s), "urn:isbn:")
	s = strings.TrimPrefix(s, "isbn:")
	s = strings.TrimPrefix(s, "isbn")
	digits := strings.ToUpper(reISBNNonAlnum.ReplaceAllString(s, ""))
	if len(digits) == 13 && (strings.HasPrefix(digits, "978") || strings.HasPrefix(digits, "979")) {
		for i := 0; i < 13; i++ {
			if digits[i] < '0' || digits[i] > '9' {
				return ""
			}
		}
		return digits
	}
	if len(digits) == 10 {
		for i := 0; i < 9; i++ {
			if digits[i] < '0' || digits[i] > '9' {
				return ""
			}
		}
		last := digits[9]
		if !((last >= '0' && last <= '9') || last == 'X') {
			return ""
		}
		core := "978" + digits[:9]
		sum := 0
		for i := 0; i < 12; i++ {
			d := int(core[i] - '0')
			if i%2 == 1 {
				sum += 3 * d
			} else {
				sum += d
			}
		}
		check := (10 - (sum % 10)) % 10
		return fmt.Sprintf("%s%d", core, check)
	}
	return ""
}

// ExtractASIN extracts an Amazon ASIN (B0xxxxxxxx) if present.
func ExtractASIN(raw string) string {
	m := reASIN.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) >= 2 {
		return strings.ToUpper(m[1])
	}
	return ""
}

// IsBoxSetOrOmnibus returns true when a title clearly represents a multi-book box set or omnibus.
func IsBoxSetOrOmnibus(title string) bool {
	return reBoxSet.MatchString(title)
}

// IsAbridgedTitle returns true when a title explicitly marks an abridged edition.
func IsAbridgedTitle(title string) bool {
	if !reAbridged.MatchString(title) {
		return false
	}
	// Strip "unabridged" first so "Unabridged" doesn't match "\babridged\b" (already word-bounded, extra safe).
	cleaned := reUnabridged.ReplaceAllString(title, "")
	return reAbridged.MatchString(cleaned)
}

// IsDramatizedTitle returns true when a title indicates a dramatized / full-cast / GraphicAudio adaptation.
func IsDramatizedTitle(title string) bool {
	return reDramatized.MatchString(title)
}

// NormalizeTitleForMatch strips Calibre IDs, format tags, edition tags, and punctuation.
func NormalizeTitleForMatch(raw string) string {
	s := strings.TrimSpace(raw)
	s = reCalibreID.ReplaceAllString(s, "")
	s = reFormatTag.ReplaceAllString(s, " ")
	s = reDramatized.ReplaceAllString(s, " ")
	s = reEditionTag.ReplaceAllString(s, " ")
	return cleanAlphaNumSpaces(s)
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
		return cleanAlphaNumSpaces(s[:idx]), true
	}
	for _, sep := range []string{":", " - ", " — ", " – "} {
		if idx := strings.Index(s, sep); idx > 2 {
			return cleanAlphaNumSpaces(s[:idx]), true
		}
	}
	return cleanAlphaNumSpaces(s), false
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
	full       string
	first      string
	firstInit  byte
	last       string
	collapsed  string // initials merged, e.g. "cs lewis"
}

func isGenericAuthor(raw string) bool {
	if reJunkAuthorTag.MatchString(strings.TrimSpace(raw)) {
		return true
	}
	return genericAuthors[cleanAlphaNumSpaces(raw)]
}

var surnameParticles = map[string]bool{
	"de": true, "del": true, "della": true, "di": true, "da": true, "du": true,
	"la": true, "le": true, "van": true, "von": true, "der": true, "den": true,
	"st": true, "saint": true, "mac": true, "mc": true,
}

func looksLikeSingleSurname(part string) bool {
	toks := strings.Fields(cleanAlphaNumSpaces(part))
	if len(toks) == 1 {
		return true
	}
	if len(toks) == 2 && surnameParticles[toks[0]] {
		return true
	}
	return false
}

func parseAuthors(raw string) []parsedAuthor {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	// Handle "Last, First" ONLY when left looks like a single surname (or particle+surname) and right
	// isn't just a trailing suffix like "Jr." — avoiding flipping multi-author lists like "Neil Gaiman, Terry Pratchett".
	if !strings.ContainsAny(raw, ";&/") && !strings.Contains(strings.ToLower(raw), " and ") && strings.Count(raw, ",") == 1 {
		parts := strings.SplitN(raw, ",", 2)
		left, right := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		rightNoHon := strings.TrimSpace(reHonorifics.ReplaceAllString(right, " "))
		if left != "" && rightNoHon != "" {
			if looksLikeSingleSurname(left) {
				raw = right + " " + left
			} else {
				// Comma-separated multi-author string ("Neil Gaiman, Terry Pratchett")
				raw = left + " ; " + right
			}
		}
	}
	chunks := reAuthorSplit.Split(raw, -1)
	out := make([]parsedAuthor, 0, len(chunks))
	for _, ch := range chunks {
		ch = reHonorifics.ReplaceAllString(ch, " ")
		// Collapse initials like "C. S. Lewis" -> "C.S. Lewis" -> tokens
		norm := cleanAlphaNumSpaces(ch)
		if norm == "" || genericAuthors[norm] {
			continue
		}
		fields := strings.Fields(norm)
		if len(fields) == 0 {
			continue
		}
		last := fields[len(fields)-1]
		first := ""
		var firstInit byte
		if len(fields) >= 2 {
			first = fields[0]
			firstInit = first[0]
		}
		// Build collapsed-initial form: ["c", "s", "lewis"] -> "cs lewis"
		var initBuf strings.Builder
		var rest []string
		for i, f := range fields {
			if i < len(fields)-1 && len(f) == 1 {
				initBuf.WriteString(f)
			} else {
				if initBuf.Len() > 0 {
					rest = append(rest, initBuf.String())
					initBuf.Reset()
				}
				rest = append(rest, f)
			}
		}
		if initBuf.Len() > 0 {
			rest = append(rest, initBuf.String())
		}
		out = append(out, parsedAuthor{
			full:      norm,
			first:     first,
			firstInit: firstInit,
			last:      last,
			collapsed: strings.Join(rest, " "),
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
					if x.first == y.first || ((len(x.first) == 1 || len(y.first) == 1) && x.firstInit == y.firstInit) {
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
		return score, reason, allowAuto
	}

	// Tier 1: Exact ISBN-13 (with ISBN-10 conversion) or ASIN match.
	isbnE := NormalizeISBN13(epub.ISBN)
	isbnA := NormalizeISBN13(audio.ISBN)
	if isbnE != "" && isbnE == isbnA {
		return applyEditionGuards(1.0, "Exact ISBN match", true)
	}
	asinE := ExtractASIN(epub.ISBN)
	asinA := ExtractASIN(audio.ISBN)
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

	// Author check
	epGenAuth := isGenericAuthor(epub.Author)
	auGenAuth := isGenericAuthor(audio.Author)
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
	seriesE := cleanAlphaNumSpaces(epub.Series)
	seriesA := cleanAlphaNumSpaces(audio.Series)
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
			// Also check book_sources in case tracks were empty.
			if srcs, err := s.DB.ListBookSourcesForBook(b.Slug); err == nil {
				hasAudSrc := false
				for _, src := range srcs {
					if src.MediaKind == "audiobook" {
						hasAudSrc = true
						break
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
		if s.BooksDir != "" {
			(&library.Service{BooksDir: s.BooksDir, DB: s.DB}).AttachExternalAudioOnDisk(c.epub.Slug, c.audio.Narrator)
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

// AllocateStandaloneAudioSlug picks a free slug when unlinking an external audiobook from an EPUB book.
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
