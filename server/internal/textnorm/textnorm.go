package textnorm

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ParsedAuthor struct {
	Name string
	Role string // "author" | "translator" | "editor"
}

var (
	reOrgSlugNonAlnum   = regexp.MustCompile(`[^a-z0-9]+`)
	reMultiSpace        = regexp.MustCompile(`\s+`)
	reRoleSuffix        = regexp.MustCompile(`(?i)\s*(?:[-–—]\s*|\(\s*)(translator|trans\.?|editor|ed\.?|narrator|illustrator|foreword|introduction|compiled\s+by)\s*\)?\s*$`)
	reAuthorSep         = regexp.MustCompile(`(?i)\s*(?:;|/|&|\band\b)\s*`)
	reInitialTight      = regexp.MustCompile(`\b([A-Z])\.\s*([A-Z])\.`)
	reHonorificClean    = regexp.MustCompile(`(?i)\b(?:sir|dr|mr|mrs|ms|prof|professor|rev|reverend|jr|sr|phd|ph\.d|md|m\.d|s\.j|esq)\b\.?`)
	reFolderNoiseAuth   = regexp.MustCompile(`(?i)\s+(?:audiobooks?|books?)\s*$`)
	reParenSuffix       = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]\s*$`)
	reYearRange         = regexp.MustCompile(`\b\d{3,4}\??\s*-\s*\d{0,4}\??\b`)
	reAuthorRole        = regexp.MustCompile(`\[[^\]]*\]`)
	reLeadingArt        = regexp.MustCompile(`^(the|a|an)\s+`)
	reValidOLWork       = regexp.MustCompile(`^OL[0-9]{1,12}W$`)
	reISBNNonAlnum      = regexp.MustCompile(`[^0-9Xx]`)
	reISBN13            = regexp.MustCompile(`(?:^|[^0-9])(97[89][0-9]{10})(?:[^0-9]|$)`)
	reISBN10            = regexp.MustCompile(`(?:^|[^0-9])([0-9]{9}[0-9Xx])(?:[^0-9]|$)`)
	reASIN              = regexp.MustCompile(`(?i)\b(B0[A-Z0-9]{8})\b`)
	reYear4             = regexp.MustCompile(`\b((?:1[0-9]|20)[0-9]{2})\b`)
	reHTMLTag           = regexp.MustCompile(`<[^>]+>`)
	reHTMLBreak         = regexp.MustCompile(`(?i)</?(?:p|br|div|li)\b[^>]*>`)
	reMultiNewline      = regexp.MustCompile(`\n{3,}`)
	reInlineSpaces      = regexp.MustCompile(`[ \t]{2,}`)
	reSeriesPrefixSeq   = regexp.MustCompile(`(?i)^(?:[-–—:]\s*)?(?:(?:book|vol(?:ume)?\.?|part)\s*)?#?\d{1,3}(?:\.\d{1,2})?\s*(?:[-–—:.]\s*|\s+)(.+)$`)
	reJunkAuthorTag     = regexp.MustCompile(`(?i)(?:https?://|www\.\S+|\b(?:mp3wrap|mp3splt|audiobooksforfree)\b|^(?:[a-z0-9-]+\.)+(?:com|net|org|io|info|biz)(?:/\S*)?$)`)
)

var SurnameParticles = map[string]bool{
	"de": true, "del": true, "della": true, "di": true, "da": true, "du": true,
	"la": true, "le": true, "van": true, "von": true, "der": true, "den": true,
	"st": true, "saint": true, "mac": true, "mc": true,
}

var GenericAuthors = map[string]bool{
	"": true, "unknown": true, "unknown author": true, "unknown artist": true,
	"artist": true, "author": true, "track": true,
	"various": true, "various authors": true, "various artists": true,
	"anonymous": true, "none": true, "librivox": true,
	"audiobook": true, "audiobooks": true,
}

var CollectiveWords = map[string]bool{
	"company": true, "courses": true, "press": true, "publishing": true,
	"library": true, "books": true, "inc": true, "llc": true, "ltd": true,
	"studios": true, "productions": true, "project": true, "foundation": true,
	"university": true, "society": true, "association": true, "editors": true,
	"narrators": true, "series": true, "heresy": true, "trilogy": true,
}

var authorSuffixSet = map[string]bool{
	"jr": true, "sr": true, "ii": true, "iii": true, "iv": true,
	"phd": true, "md": true, "esq": true, "sir": true, "dr": true,
}

func FoldLatinRune(r rune) string {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā', 'ă', 'ą':
		return "a"
	case 'æ':
		return "ae"
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return "c"
	case 'ď', 'đ', 'ð':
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
	case 'ţ', 'ť', 'ŧ', 'þ':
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

func FoldLowerASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if r < 128 {
			b.WriteRune(r)
		} else if unicode.Is(unicode.Mn, r) {
			continue
		} else {
			b.WriteString(FoldLatinRune(r))
		}
	}
	return b.String()
}

func CleanAlphaNumSpaces(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "\u2019", "")
	s = strings.ReplaceAll(s, "\u2018", "")
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range FoldLowerASCII(s) {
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

func CleanAlphaNum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteString(FoldLatinRune(r))
		}
	}
	return b.String()
}

func CleanWhitespace(s string) string {
	return strings.TrimSpace(reMultiSpace.ReplaceAllString(s, " "))
}

func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func IsGenericAuthor(raw string) bool {
	if reJunkAuthorTag.MatchString(strings.TrimSpace(raw)) {
		return true
	}
	return GenericAuthors[CleanAlphaNumSpaces(raw)]
}

func LooksLikeSingleSurname(part string) bool {
	toks := strings.Fields(CleanAlphaNumSpaces(part))
	if len(toks) == 1 {
		return true
	}
	if len(toks) == 2 && SurnameParticles[toks[0]] {
		return true
	}
	return false
}

func OrgSlug(name string) string {
	folded := FoldLowerASCII(name)
	folded = strings.ReplaceAll(folded, "'", "")
	folded = strings.ReplaceAll(folded, "\u2019", "")
	s := strings.Trim(reOrgSlugNonAlnum.ReplaceAllString(folded, "-"), "-")
	if len(s) > 80 {
		s = strings.TrimRight(s[:80], "-")
	}
	if s != "" {
		return s
	}
	h := sha1.Sum([]byte(name))
	return "item-" + hex.EncodeToString(h[:])[:10]
}

func NormalizeSeriesKey(name string) string {
	norm := CleanAlphaNumSpaces(name)
	if norm == "" {
		return ""
	}
	parts := strings.Fields(norm)
	if len(parts) >= 2 && (parts[0] == "the" || parts[0] == "an" || (parts[0] == "a" && parts[1] != "to" && len(parts[1]) > 1)) {
		parts = parts[1:]
	}
	return strings.Join(parts, " ")
}

func SeriesSortName(name string) string {
	trimmed := strings.TrimSpace(name)
	low := strings.ToLower(trimmed)
	for _, pref := range []string{"the ", "an "} {
		if strings.HasPrefix(low, pref) && len(trimmed) > len(pref) {
			return strings.TrimSpace(trimmed[len(pref):])
		}
	}
	if strings.HasPrefix(low, "a ") && len(trimmed) > 2 {
		rest := strings.TrimSpace(trimmed[2:])
		restFields := strings.Fields(strings.ToLower(rest))
		if len(restFields) > 0 && restFields[0] != "to" && len(restFields[0]) > 1 {
			return rest
		}
	}
	return trimmed
}

// NormalizeAuthorDisplay cleans spacing and tight initials (e.g. "J.K. Rowling" -> "J. K. Rowling").
func NormalizeAuthorDisplay(name string) string {
	s := CleanWhitespace(name)
	s = strings.Trim(s, ",;/- ")
	if s == "" {
		return ""
	}
	// Run twice to handle three initials like "J.R.R. Tolkien" -> "J. R. R. Tolkien".
	s = reInitialTight.ReplaceAllString(s, "$1. $2.")
	s = reInitialTight.ReplaceAllString(s, "$1. $2.")
	return CleanWhitespace(s)
}

func StripHonorifics(name string) string {
	return reHonorificClean.ReplaceAllString(name, " ")
}

func NormalizeAuthorKey(name string) string {
	clean := StripHonorifics(name)
	norm := CleanAlphaNumSpaces(clean)
	if norm == "" {
		return ""
	}
	fields := strings.Fields(norm)
	if len(fields) == 0 {
		return ""
	}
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
	return strings.Join(rest, " ")
}

// AuthorSortName returns "Last, First" for personal names and preserves collective/single names.
func AuthorSortName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "the ") {
		return strings.TrimSpace(s[4:])
	}
	words := strings.Fields(s)
	if len(words) < 2 {
		return s
	}
	for _, w := range words {
		if CollectiveWords[CleanAlphaNumSpaces(w)] {
			return s
		}
	}
	end := len(words)
	for end > 1 {
		tok := CleanAlphaNumSpaces(words[end-1])
		if tok == "jr" || tok == "sr" || tok == "ii" || tok == "iii" || tok == "iv" || tok == "md" || tok == "phd" {
			end--
			continue
		}
		break
	}
	if end < 2 {
		return s
	}
	lastStart := end - 1
	if lastStart > 1 && SurnameParticles[CleanAlphaNumSpaces(words[lastStart-1])] {
		lastStart--
	}
	last := strings.Join(words[lastStart:end], " ")
	first := strings.Join(words[:lastStart], " ")
	if first == "" {
		return s
	}
	return last + ", " + first
}

// ParseAuthorList splits multi-author strings, flips single "Last, First", normalizes initials,
// and separates translator/editor roles.
func ParseAuthorList(raw string) []ParsedAuthor {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if idx := strings.IndexByte(raw, '~'); idx > 2 {
		raw = strings.TrimSpace(raw[:idx])
	}

	primaryChunks := reAuthorSep.Split(raw, -1)
	var expanded []string
	for _, ch := range primaryChunks {
		ch = strings.TrimSpace(ch)
		if ch == "" {
			continue
		}
		if strings.Contains(ch, ",") {
			parts := strings.Split(ch, ",")
			if len(parts) == 2 {
				left := strings.TrimSpace(parts[0])
				right := strings.TrimSpace(parts[1])
				rightRoleless := strings.TrimSpace(reRoleSuffix.ReplaceAllString(right, ""))
				rightNoHon := strings.TrimSpace(StripHonorifics(rightRoleless))
				if left != "" && rightNoHon != "" && !reRoleSuffix.MatchString(right) && LooksLikeSingleSurname(left) && !CollectiveWords[CleanAlphaNumSpaces(left)] && len(strings.Fields(rightNoHon)) <= 3 {
					expanded = append(expanded, right+" "+left)
					continue
				}
			}
			for _, p := range parts {
				p = strings.TrimSpace(p)
				if p != "" {
					expanded = append(expanded, p)
				}
			}
			continue
		}
		expanded = append(expanded, ch)
	}

	var out []ParsedAuthor
	seen := map[string]bool{}
	for _, item := range expanded {
		role := "author"
		if m := reRoleSuffix.FindStringSubmatch(item); len(m) >= 2 {
			rLow := strings.ToLower(strings.TrimSpace(m[1]))
			switch {
			case strings.HasPrefix(rLow, "trans"):
				role = "translator"
			case strings.HasPrefix(rLow, "ed") || strings.HasPrefix(rLow, "comp"):
				role = "editor"
			case strings.HasPrefix(rLow, "narr"):
				continue
			}
			item = strings.TrimSpace(reRoleSuffix.ReplaceAllString(item, ""))
		}
		item = reFolderNoiseAuth.ReplaceAllString(item, "")
		item = NormalizeAuthorDisplay(item)
		key := NormalizeAuthorKey(item)
		if key == "" || GenericAuthors[key] {
			continue
		}
		dedupKey := role + ":" + key
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		out = append(out, ParsedAuthor{Name: item, Role: role})
	}
	return out
}

func ParseOLWorkID(raw string) string {
	k := strings.TrimSpace(raw)
	k = strings.TrimPrefix(k, "/works/")
	k = strings.TrimPrefix(k, "works/")
	if !reValidOLWork.MatchString(k) {
		return ""
	}
	return k
}

func NormalizeISBN(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) != 10 && len(s) != 13 {
		return ""
	}
	return s
}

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

func ExtractISBN(identifiers []string) string {
	isbn10 := ""
	for _, raw := range identifiers {
		cleaned := strings.NewReplacer("-", "", " ", "").Replace(raw)
		if m := reISBN13.FindStringSubmatch(cleaned); len(m) == 2 {
			return m[1]
		}
		if isbn10 == "" && (strings.Contains(strings.ToLower(raw), "isbn") || len(cleaned) == 10) {
			if m := reISBN10.FindStringSubmatch(cleaned); len(m) == 2 {
				isbn10 = strings.ToUpper(m[1])
			}
		}
	}
	return isbn10
}

func ExtractASIN(raw string) string {
	m := reASIN.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) >= 2 {
		return strings.ToUpper(m[1])
	}
	return ""
}

func ExtractYear4(raw string) int {
	m := reYear4.FindStringSubmatch(raw)
	if len(m) < 2 {
		return 0
	}
	y, _ := strconv.Atoi(m[1])
	return y
}

func StripHTML(raw string) string {
	s := html.UnescapeString(raw)
	s = reHTMLTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return CleanWhitespace(s)
}

func StripHTMLDescription(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	s := reHTMLBreak.ReplaceAllString(raw, "\n")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	lines := strings.Split(s, "\n")
	var clean []string
	for _, line := range lines {
		line = reInlineSpaces.ReplaceAllString(strings.TrimSpace(line), " ")
		if line != "" {
			clean = append(clean, line)
		}
	}
	out := strings.Join(clean, "\n\n")
	out = reMultiNewline.ReplaceAllString(out, "\n\n")
	return TruncateRunes(strings.TrimSpace(out), 4000)
}

func StripSeriesPrefixFromTitle(title, series string) string {
	t := strings.TrimSpace(title)
	s := strings.TrimSpace(series)
	if t == "" || len(s) < 3 {
		return t
	}
	lowerS := strings.ToLower(s)
	if !strings.HasPrefix(strings.ToLower(t), lowerS) {
		return t
	}
	// Compute the exact UTF-8 byte boundary in t whose lowercased prefix equals lowerS,
	// avoiding slice panics when Unicode case-folding changes byte length (e.g. 'İ' -> "i\u0307").
	cut := -1
	var acc strings.Builder
	for idx, r := range t {
		acc.WriteString(strings.ToLower(string(r)))
		if acc.Len() >= len(lowerS) {
			if acc.String() == lowerS {
				cut = idx + utf8.RuneLen(r)
			}
			break
		}
	}
	if cut < 0 || cut > len(t) {
		return t
	}
	rest := strings.TrimSpace(t[cut:])
	if rest == "" {
		return t
	}
	if m := reSeriesPrefixSeq.FindStringSubmatch(rest); len(m) == 2 && len(strings.TrimSpace(m[1])) >= 3 {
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

func normalizeTitleCore(s string) string {
	s = reParenSuffix.ReplaceAllString(s, "")
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteString(FoldLatinRune(r))
		} else if r == '\'' || r == '\u2019' {
			// Drop apostrophes ("alice's" -> "alices")
		} else {
			b.WriteRune(' ')
		}
	}
	out := CleanWhitespace(b.String())
	out = reLeadingArt.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

// NormalizeTitle preserves subtitles so distinct series volumes never collapse into one key.
func NormalizeTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return normalizeTitleCore(s)
}

// NormalizeBaseTitle strips subtitles after ":" / ";" / " — " / " - " for secondary classic-edition matching.
func NormalizeBaseTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "\r\n"); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	for _, sep := range []string{":", ";", " — ", " – ", " - "} {
		if idx := strings.Index(s, sep); idx >= 3 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	return normalizeTitleCore(s)
}

// NormalizeAuthorSurname extracts a lowercase diacritic-folded primary surname across
// "First Last", "Last, First", and "First Last, Second Author" formats.
func NormalizeAuthorSurname(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, ";"); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = reAuthorRole.ReplaceAllString(s, "")
	s = reYearRange.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	segment := s
	if comma := strings.Index(s, ","); comma > 0 {
		segment = strings.TrimSpace(s[:comma])
	}
	words := strings.Fields(segment)
	for i := len(words) - 1; i >= 0; i-- {
		w := CleanAlphaNum(words[i])
		if w == "" || authorSuffixSet[w] {
			continue
		}
		return w
	}
	return ""
}

func NormalizeBookMatchKey(title, author string) string {
	nt := NormalizeTitle(title)
	if nt == "" {
		return ""
	}
	na := NormalizeAuthorSurname(author)
	if na == "" {
		return nt
	}
	return nt + "|" + na
}

func NormalizeBaseBookMatchKey(title, author string) string {
	nt := NormalizeBaseTitle(title)
	if nt == "" {
		return ""
	}
	na := NormalizeAuthorSurname(author)
	if na == "" {
		return nt
	}
	return nt + "|" + na
}

func EditDistanceBounded(a, b string, maxDist int) int {
	if a == b {
		return 0
	}
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	if la-lb > maxDist || lb-la > maxDist {
		return maxDist + 1
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		rowMin := curr[0]
		for j := 1; j <= lb; j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			v := del
			if ins < v {
				v = ins
			}
			if sub < v {
				v = sub
			}
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > maxDist {
			return maxDist + 1
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func NormalizeTags(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		v := strings.ToLower(strings.TrimSpace(t))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
