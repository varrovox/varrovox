package scanner

import (
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/varrovox/varrovox/server/internal/db"
)

// ReorganizeSummary reports how many books/collections were enriched by folder & title heuristics.
type ReorganizeSummary struct {
	BooksUpdated       int `json:"books_updated"`
	SeriesAssigned     int `json:"series_assigned"`
	AuthorsCleaned     int `json:"authors_cleaned"`
	CollectionsCreated int `json:"collections_created"`
}

// CleanupSuggestion describes a non-destructive organization improvement surfaced in the Admin UI.
type CleanupSuggestion struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // "merge_series" | "merge_author" | "swap_narrator" | "catalog_collection"
	Title       string `json:"title"`
	Description string `json:"description"`
	TargetSlug  string `json:"target_slug,omitempty"`
	TargetName  string `json:"target_name,omitempty"`
	SourceSlug  string `json:"source_slug,omitempty"`
	SourceName  string `json:"source_name,omitempty"`
	BookCount   int    `json:"book_count,omitempty"`
	BookSlugs   []string `json:"book_slugs,omitempty"`
}

var (
	reReleaseTag         = regexp.MustCompile(`\s*(?:~[^~]+~|\[[^\]]+\])\s*`)
	reFolderNoiseSuffix  = regexp.MustCompile(`(?i)\s*(?:[-–—]\s*)?(?:\(\s*complete(?:\s+series)?\s*\)|complete(?:\s+series)?|audiobooks?|audio\s+books?|books?|series)\s*$`)
	reLeadingNumPrefix   = regexp.MustCompile(`^\s*(?:book\s*)?#?\s*(\d{1,3}(?:\.\d{1,2})?)\s*(?:[.\-_):]+|\s+-\s+|\s+)\s*(.+?)\s*$`)
	reSeriesPrefixNum    = regexp.MustCompile(`(?i)^(.+?)\s+(book\s+|#)?(\d{1,3}(?:\.\d{1,2})?)\s*([-–—:]\s*)(.+?)\s*$`)
	reBookOfSeries       = regexp.MustCompile(`(?i)^(.+?)(?:[:\-–—]\s*|\s+)book\s+(one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|\d{1,3}(?:\.\d{1,2})?|[ivx]{1,4})\s+of\s+(?:the\s+)?(.+?)\s*$`)
	reTitleSeriesBook    = regexp.MustCompile(`(?i)^(.+?)(?:[:\-–—]\s+|\s*\(\s*|\s+)([A-Za-z0-9'’&.,\s]{3,60}?),?\s+(?:book|vol(?:ume)?\.?|part|#)\s*#?\s*(one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|\d{1,3}(?:\.\d{1,2})?|[ivx]{1,4})\s*\)?\s*$`)
	reTitleByAuthor      = regexp.MustCompile(`(?i)^(.{3,90}?)\s+by\s+([A-Z][A-Za-z'’.\-]+(?:\s+[A-Z][A-Za-z'’.\-]+){1,3})\s*$`)
	reJunkTitle          = regexp.MustCompile(`(?i)^(?:(?:disc|disk|cd|track|part|chapter)[_\s\-]*\d+|unknown\s+(?:album|title|book|audiobook)(?:\b|$)|untitled(?:\s+audiobook)?$)`)
	reBareVolumeLabel    = regexp.MustCompile(`(?i)^(?:vol(?:ume)?\.?|book|part|pt\.?|episode|chapter|disc|disk|cd|#)\s*#?\s*(?:\d+(?:\.\d+)?|[ivx]{1,4})$`)
	reChapterTrailNum    = regexp.MustCompile(`(?i)(?:\s*(?:ch(?:apter)?\.?|part|pt\.?|track|disc|disk)?\s*(?:[\(\[]\s*\d+\s*[\)\]]|[-–—_]\s*\d+|\b\d{1,3}\s*(?:[\(\[]\s*\d+\s*[\)\]])?))+\s*$`)
	reGenericChapterBase = regexp.MustCompile(`(?i)^(?:chapter|ch|track|part|pt|disc|disk|cd|section|lecture|book|file|audio|mp3|hour|episode|prologue|epilogue|intro|introduction)$`)
	reHasLetter          = regexp.MustCompile(`[A-Za-z]`)
	reCatalogDirKeywords = regexp.MustCompile(`(?i)\b(?:teaching\s+company|great\s+courses|lectures?|courses?|antholog(?:y|ies)|short\s+works|librivox)\b`)
	reSeriesTagNum       = regexp.MustCompile(`(?i)\b(?:book|vol(?:ume)?\.?|part|#)?\s*(one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|\d{1,3}(?:\.\d{1,2})?|[ivx]{1,4})\b`)
	reParensSuffix       = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	reSeriesKindSuffix   = regexp.MustCompile(`(?i)\s+(?:trilogy|duology|series)\s*$`)
	reSeriesAfterNameNum = regexp.MustCompile(`(?i)^(?:[-–—:]\s*)?(?:(?:book|vol(?:ume)?\.?|part)\s*)?#?(\d{1,3}(?:\.\d{1,2})?)\s*(?:[-–—:.]\s*|\s+)(.+?)\s*$`)
)

// stripKnownSeriesPrefixNumber strips a leading "<Series Name> <Number> <Title>" (with or without
// hyphen/colon separator, e.g. "Magic Tree House 25 Stage Fright on a Summer Night") when the
// book's series name is already known.
func stripKnownSeriesPrefixNumber(rawTitle, seriesName string) (cleanTitle string, seq float64, ok bool) {
	t := cleanAudioTitle(rawTitle)
	ser := cleanWhitespace(seriesName)
	if t == "" || len(ser) < 3 {
		return "", 0, false
	}
	lowT := strings.ToLower(t)
	lowS := strings.ToLower(ser)
	if !strings.HasPrefix(lowT, lowS) {
		return "", 0, false
	}
	rest := strings.TrimSpace(t[len(ser):])
	if rest == "" {
		return "", 0, false
	}
	if m := reSeriesAfterNameNum.FindStringSubmatch(rest); len(m) == 3 {
		n := parseFlexibleSequence(m[1])
		tail := strings.TrimSpace(m[2])
		if n > 0 && n < 1000 && len(tail) >= 2 {
			return tail, n, true
		}
	}
	return "", 0, false
}

var junkSeriesNames = map[string]bool{
	"":              true,
	"book":          true,
	"books":         true,
	"ebook":         true,
	"ebooks":        true,
	"audiobook":     true,
	"audiobooks":    true,
	"audio book":    true,
	"audio books":   true,
	"short story":   true,
	"short stories": true,
	"stories":       true,
	"story":         true,
	"anthology":     true,
	"anthologies":   true,
	"collection":    true,
	"collections":   true,
	"complete works": true,
	"works":         true,
	"vol":           true,
	"volume":        true,
	"part":          true,
	"disc":          true,
	"disk":          true,
	"cd":            true,
	"track":         true,
	"chapter":       true,
	"series":        true,
	"standalone":    true,
	"standalones":   true,
	"misc":          true,
	"miscellaneous": true,
	"other":         true,
	"various":       true,
	"unknown":       true,
	"none":          true,
	"n a":           true,
	"uncategorized": true,
	"fiction":       true,
	"nonfiction":    true,
	"non fiction":   true,
	"novel":         true,
	"novels":        true,
}

// IsJunkSeriesName reports whether a candidate series name is a generic container/format word
// (such as "Book", "Short Stories", or "Audiobooks") that should never create a Series grouping.
func IsJunkSeriesName(name string) bool {
	return junkSeriesNames[db.NormalizeSeriesKey(name)]
}

var englishNumberWords = map[string]float64{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
	"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
	"eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15,
	"sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19, "twenty": 20,
}

func parseFlexibleSequence(raw string) float64 {
	s := strings.TrimSpace(strings.TrimLeft(raw, "#"))
	if s == "" {
		return 0
	}
	if slash := strings.IndexByte(s, '/'); slash > 0 {
		s = strings.TrimSpace(s[:slash])
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && f < 10000 {
		return f
	}
	low := strings.ToLower(s)
	if v, ok := englishNumberWords[low]; ok {
		return v
	}
	if n := parseSmallRomanOrInt(low); n > 0 && n <= 20 {
		return float64(n)
	}
	return 0
}

// ParseSeriesFromTitle extracts (cleanTitle, seriesName, seriesIndex) from structured book titles
// or filenames like "A Crown of Swords: Book Seven of The Wheel of Time",
// "Titandeath: The Horus Heresy, Book 53", or "Magic Tree House 1 - Dinosaurs Before Dark".
func ParseSeriesFromTitle(raw string) (cleanTitle, seriesName string, seq float64, ok bool) {
	s := cleanAudioTitle(raw)
	if s == "" {
		return "", "", 0, false
	}

	// 1. "<Title>: Book Seven of The Wheel of Time"
	if m := reBookOfSeries.FindStringSubmatch(s); len(m) == 4 {
		t := strings.TrimSpace(strings.TrimRight(m[1], ":-–— "))
		n := parseFlexibleSequence(m[2])
		ser := strings.TrimSpace(strings.TrimRight(m[3], ".,) "))
		if t != "" && n > 0 && len(ser) >= 3 && !IsJunkSeriesName(ser) {
			// Preserve "The " if present in the original string right before ser.
			origTail := strings.ToLower(s)
			if strings.Contains(origTail, "of the "+strings.ToLower(ser)) {
				ser = "The " + ser
			}
			return t, cleanWhitespace(ser), n, true
		}
	}

	// 2. "<Series> 1 - <Title>" (e.g. "Magic Tree House 1 - Dinosaurs Before Dark" or "Magic Tree House 32 -Winter of the Ice Wizard")
	// Require an explicit "Book" / "#" marker when the separator is ":" so standalone titled books
	// ending in a number (e.g. "Escape from Camp 14: One Man's Remarkable Odyssey") aren't split into bogus series.
	if m := reSeriesPrefixNum.FindStringSubmatch(s); len(m) == 6 {
		ser := strings.TrimSpace(m[1])
		marker := strings.TrimSpace(m[2])
		n := parseFlexibleSequence(m[3])
		sep := m[4]
		t := strings.TrimSpace(m[5])
		// Reject numeric ranges like "Magic Tree House Books 9-16" when there is no space after '-' and tail starts with a digit.
		isNumericRange := strings.TrimSpace(sep) == sep && len(t) > 0 && t[0] >= '0' && t[0] <= '9'
		isBareColonSubtitle := strings.HasPrefix(strings.TrimSpace(sep), ":") && marker == ""
		if !isNumericRange && !isBareColonSubtitle && len(ser) >= 3 && n > 0 && len(t) >= 2 && !IsJunkAudioTitle(ser) && !IsJunkSeriesName(ser) {
			return t, cleanWhitespace(ser), n, true
		}
	}

	// 3. "<Title>: <Series>, Book <N>" or "<Title> (<Series>, Book <N>)" or "<Title> - <Series> Book <N>"
	if m := reTitleSeriesBook.FindStringSubmatch(s); len(m) == 4 {
		t := strings.TrimSpace(strings.TrimRight(m[1], ":-–—(, "))
		ser := strings.TrimSpace(strings.Trim(m[2], ":-–—(, "))
		n := parseFlexibleSequence(m[3])
		// Guard against false matches where "series" is empty or just "the" / "a".
		if len(t) >= 2 && len(ser) >= 3 && n > 0 && db.NormalizeSeriesKey(ser) != "" && !IsJunkSeriesName(ser) {
			// Avoid matching loose space splits when there was NO delimiter (`:`, `-`, `(`, `,`) unless series is clearly distinct.
			delimIdx := len(m[1])
			hasExplicitDelim := strings.ContainsAny(m[1], ":-–—(") || strings.Contains(s[delimIdx:], ",") || strings.Contains(s[delimIdx:], "(")
			if hasExplicitDelim || strings.Contains(strings.ToLower(s), " book ") {
				return t, cleanWhitespace(ser), n, true
			}
		}
	}

	return s, "", 0, false
}

// ParseSeriesFromSubtitle parses standalone subtitle tags like "The Horus Heresy, Book 1" or "Book Two of the Stormlight Archive".
func ParseSeriesFromSubtitle(raw string) (seriesName string, seq float64) {
	s := cleanWhitespace(raw)
	if s == "" {
		return "", 0
	}
	if _, ser, n, ok := ParseSeriesFromTitle("X: " + s); ok {
		return ser, n
	}
	return "", 0
}

// ParseLeadingNumberedTitle splits "04. The Flight of the Eisenstein" -> (4, "The Flight of the Eisenstein", true).
func ParseLeadingNumberedTitle(raw string) (float64, string, bool) {
	s := cleanAudioTitle(raw)
	m := reLeadingNumPrefix.FindStringSubmatch(s)
	if len(m) != 3 {
		return 0, s, false
	}
	n := parseFlexibleSequence(m[1])
	rest := strings.TrimSpace(m[2])
	// Reject years like "1984" or "2001: A Space Odyssey".
	if n <= 0 || n >= 1000 || len(rest) < 2 {
		return 0, s, false
	}
	return n, rest, true
}

// CleanSeriesFolderName strips release tags and suffixes like "- complete", "Books", "Audiobooks".
func CleanSeriesFolderName(dirName string) string {
	s := reReleaseTag.ReplaceAllString(dirName, " ")
	s = cleanWhitespace(s)
	for i := 0; i < 3; i++ {
		next := strings.TrimSpace(reFolderNoiseSuffix.ReplaceAllString(s, ""))
		next = strings.TrimRight(next, " -–—_:")
		if next == "" || next == s {
			break
		}
		s = next
	}
	return cleanWhitespace(s)
}

func extractAudioSeriesFromTags(tags map[string]string) (string, float64) {
	if len(tags) == 0 {
		return "", 0
	}
	ser := ""
	for _, k := range []string{
		"series", "series_name", "series-name", "seriesname",
		"mvnm", "movementname", "movement_name",
		"com.apple.itunes:series", "com.apple.itunes:series-name",
		"album_series",
	} {
		if v := strings.TrimSpace(tags[k]); v != "" {
			ser = cleanWhitespace(v)
			break
		}
	}
	var idx float64
	for _, k := range []string{
		"series-part", "series_part", "seriespart", "series_index", "series-index",
		"mvin", "movement", "movementindex", "movement_index",
		"com.apple.itunes:series-part", "com.apple.itunes:series_index",
	} {
		if v := strings.TrimSpace(tags[k]); v != "" {
			if n := parseFlexibleSequence(v); n > 0 {
				idx = n
				break
			}
		}
	}
	if ser != "" && idx == 0 {
		for _, k := range []string{"part", "com.apple.itunes:part"} {
			if v := strings.TrimSpace(tags[k]); v != "" {
				if n := parseFlexibleSequence(v); n > 0 {
					idx = n
					break
				}
			}
		}
	}
	if ser == "" {
		// Check subtitle / grouping for explicit "Series, Book N" patterns.
		for _, k := range []string{"subtitle", "grouping", "contentgroup", "tit3"} {
			if v := strings.TrimSpace(tags[k]); v != "" {
				if ps, pn := ParseSeriesFromSubtitle(v); ps != "" {
					ser = ps
					if idx == 0 {
						idx = pn
					}
					break
				}
			}
		}
	} else if idx == 0 {
		for _, k := range []string{"subtitle", "grouping", "contentgroup", "tit3"} {
			if v := strings.TrimSpace(tags[k]); v != "" {
				if ps, pn := ParseSeriesFromSubtitle(v); ps != "" && pn > 0 {
					nkSer := db.NormalizeSeriesKey(ser)
					nkSub := db.NormalizeSeriesKey(ps)
					if nkSub == nkSer || strings.Contains(nkSer, nkSub) || strings.Contains(nkSub, nkSer) {
						idx = pn
						break
					}
				}
			}
		}
	}
	if ser != "" && idx == 0 {
		// Sometimes series tag itself carries "#3" or "Book 3".
		if m := reSeriesTagNum.FindStringSubmatch(ser); len(m) >= 2 && strings.ContainsAny(ser, "#0123456789") {
			if _, ps, pn, ok := ParseSeriesFromTitle("X: " + ser); ok {
				ser = ps
				idx = pn
			}
		}
	}
	if IsJunkSeriesName(ser) {
		return "", 0
	}
	return ser, idx
}

type folderBookUnit struct {
	book         db.BookRow
	sourcePath   string
	rootPath     string
	containerDir string
	unitName     string
	fileStem     string
}

func computeBookFolderUnits(books []db.BookRow, sources []db.BookSourceRow, rootsByID map[string]string) []folderBookUnit {
	booksBySlug := make(map[string]db.BookRow, len(books))
	for _, b := range books {
		booksBySlug[b.Slug] = b
	}

	// Count how many audiobook/epub sources share each immediate parent directory to distinguish
	// single-file-in-book-dir (e.g. "53. Titandeath/Titandeath.m4b") from flat multi-book folders ("A to Z Mysteries/*.m4b").
	dirFileCount := map[string]int{}
	for _, src := range sources {
		if src.Missing {
			continue
		}
		ext := strings.ToLower(filepath.Ext(src.SourcePath))
		if ext == ".epub" || IsAudioExt(src.SourcePath) {
			dirFileCount[filepath.Dir(src.SourcePath)]++
		}
	}

	// Prefer audiobook source for folder heuristics when a book has both, else epub source.
	bestSrcBySlug := map[string]db.BookSourceRow{}
	for _, src := range sources {
		if src.Missing {
			continue
		}
		prev, ok := bestSrcBySlug[src.BookSlug]
		if !ok || (prev.MediaKind != "audiobook" && src.MediaKind == "audiobook") {
			bestSrcBySlug[src.BookSlug] = src
		}
	}

	var units []folderBookUnit
	for slug, src := range bestSrcBySlug {
		b, ok := booksBySlug[slug]
		if !ok || b.Hidden || b.Missing {
			continue
		}
		rootPath := filepath.Clean(rootsByID[src.RootID])
		cleanPath := filepath.Clean(src.SourcePath)
		ext := strings.ToLower(filepath.Ext(cleanPath))
		isFile := ext == ".epub" || IsAudioExt(cleanPath)

		var containerDir, unitName, fileStem string
		if isFile {
			fileStem = strings.TrimSuffix(filepath.Base(cleanPath), filepath.Ext(cleanPath))
			parent := filepath.Dir(cleanPath)
			if parent == rootPath || dirFileCount[parent] >= 2 {
				// Flat multi-book folder (e.g. "A to Z Mysteries/*.m4b") or loose root file.
				containerDir = parent
				unitName = fileStem
			} else {
				// Single file inside its own book directory (e.g. "53. Titandeath/Titandeath.m4b").
				unitName = filepath.Base(parent)
				containerDir = filepath.Dir(parent)
			}
		} else {
			unitName = filepath.Base(cleanPath)
			containerDir = filepath.Dir(cleanPath)
		}

		units = append(units, folderBookUnit{
			book:         b,
			sourcePath:   cleanPath,
			rootPath:     rootPath,
			containerDir: filepath.Clean(containerDir),
			unitName:     unitName,
			fileStem:     fileStem,
		})
	}
	return units
}

// inferTitleFromChapters extracts a repeated common book title prefix shared across >=70% of
// audiobook chapter titles (e.g. "Magic Tree House 32 -Winter of the Ice Wizard (1)".."(11)").
func inferTitleFromChapters(chapters []db.BookChapterMeta) string {
	if len(chapters) < 2 {
		return ""
	}
	counts := map[string]int{}
	display := map[string]string{}
	valid := 0
	for _, ch := range chapters {
		raw := strings.TrimSpace(ch.Title)
		if raw == "" {
			continue
		}
		base := strings.TrimSpace(reChapterTrailNum.ReplaceAllString(raw, ""))
		base = strings.TrimRight(base, " -–—_:")
		base = cleanWhitespace(base)
		if len(base) < 4 || !reHasLetter.MatchString(base) || reGenericChapterBase.MatchString(base) || reJunkTitle.MatchString(base) {
			continue
		}
		valid++
		key := strings.ToLower(base)
		counts[key]++
		if display[key] == "" {
			display[key] = base
		}
	}
	if valid < 2 {
		return ""
	}
	bestKey, bestCnt := "", 0
	for k, c := range counts {
		if c > bestCnt {
			bestKey, bestCnt = k, c
		}
	}
	if bestCnt >= 2 && bestCnt*10 >= valid*7 {
		return display[bestKey]
	}
	return ""
}

// ReorganizeLibraryMetadata runs the non-destructive Stage 1 + Stage 2 folder & title heuristics
// across all unlocked books, inferring multi-author series, fixing junk tags, cleaning narrator-as-author
// swaps, and collapsing large publisher/course catalog folders into Collections.
func (s *Service) ReorganizeLibraryMetadata() (*ReorganizeSummary, error) {
	summary := &ReorganizeSummary{}
	if s.DB == nil {
		return summary, nil
	}
	books, err := s.DB.ListBooks()
	if err != nil {
		return summary, err
	}
	roots, err := s.DB.ListLibraryRoots()
	if err != nil {
		return summary, err
	}
	rootsByID := make(map[string]string, len(roots))
	var allSources []db.BookSourceRow
	for _, r := range roots {
		rootsByID[r.ID] = r.Path
		if srcs, sErr := s.DB.ListBookSourcesForRoot(r.ID); sErr == nil {
			allSources = append(allSources, srcs...)
		}
	}

	units := computeBookFolderUnits(books, allSources, rootsByID)

	type pendingEdit struct {
		title       string
		author      string
		narrator    string
		series      string
		seriesIndex float64
		clearSeries bool
		changed     bool
		seriesAdded bool
		authorFixed bool
	}
	edits := make(map[string]*pendingEdit, len(books))
	getEdit := func(b db.BookRow) *pendingEdit {
		if e, ok := edits[b.Slug]; ok {
			return e
		}
		e := &pendingEdit{
			title:       b.Title,
			author:      b.Author,
			narrator:    b.Narrator,
			series:      b.Series,
			seriesIndex: b.SeriesIndex,
		}
		edits[b.Slug] = e
		return e
	}

	unitBySlug := make(map[string]folderBookUnit, len(units))
	for _, u := range units {
		unitBySlug[u.book.Slug] = u
	}

	// Stage 1: Per-book title/filename series extraction & basic author hygiene (unlocked fields only).
	for _, b := range books {
		if b.Hidden || b.Missing {
			continue
		}
		ed := getEdit(b)
		u := unitBySlug[b.Slug]

		// Recover blatantly junk/truncated album tags ("Unknown album (...)", "Disc_01", Audible Reels URLs,
		// Mp3Wrap placeholders, or trailing-colon placeholders like "Magic Tree House Coullection:")
		// from the folder name or shared chapter titles.
		if !db.HasLockedField(b.LockedFields, "title") && (IsJunkAudioTitle(ed.title) || strings.HasSuffix(strings.TrimSpace(ed.title), ":")) {
			chTitle := inferTitleFromChapters(b.ChaptersMeta)
			for _, cand := range []string{u.unitName, chTitle} {
				if cand == "" || IsJunkAudioTitle(cand) {
					continue
				}
				if cleanT, ser, idx, ok := ParseSeriesFromTitle(cand); ok && cleanT != "" {
					ed.title = cleanT
					ed.changed = true
					if !db.HasLockedField(b.LockedFields, "series") && ser != "" {
						ed.series = ser
						if idx > 0 {
							ed.seriesIndex = idx
						}
						ed.clearSeries = false
						ed.seriesAdded = true
					}
					break
				}
				cleaned := cleanAudioTitle(cand)
				if cleaned != "" && cleaned != ed.title && !strings.HasSuffix(cleaned, ":") {
					ed.title = cleaned
					ed.changed = true
					break
				}
			}
		}

		// Clean up previously-scanned bogus series names ("Book", "Short Stories") or unnumbered
		// author-name-only series (e.g. "Isaac Asimov" #0 from an author folder), leaving manual/locked edits untouched.
		if !db.HasLockedField(b.LockedFields, "series") && ed.series != "" {
			isAuthorOnlyUnnumbered := ed.seriesIndex <= 0 && ed.author != "" &&
				db.NormalizeAuthorKey(ed.series) != "" &&
				db.NormalizeAuthorKey(ed.series) == db.NormalizeAuthorKey(ed.author)
			if IsJunkSeriesName(ed.series) || isAuthorOnlyUnnumbered {
				ed.series = ""
				ed.seriesIndex = 0
				ed.clearSeries = true
				ed.changed = true
			}
		}

		if !db.HasLockedField(b.LockedFields, "series") && ed.series == "" {
			for _, cand := range []string{ed.title, u.fileStem, u.unitName} {
				if cand == "" {
					continue
				}
				cleanT, ser, idx, ok := ParseSeriesFromTitle(cand)
				if !ok {
					continue
				}
				ed.series = ser
				ed.seriesIndex = idx
				ed.clearSeries = false
				ed.changed = true
				ed.seriesAdded = true
				if cand == ed.title && !db.HasLockedField(b.LockedFields, "title") && cleanT != "" && cleanT != ed.title {
					ed.title = cleanT
				}
				break
			}
		}

		if !db.HasLockedField(b.LockedFields, "author") && ed.author != "" {
			cleanedAuth := CleanAuthorString(ed.author)
			if cleanedAuth != ed.author {
				ed.author = cleanedAuth
				ed.changed = true
				ed.authorFixed = true
			}
		}

		// Strip space-separated "<Series> <Num> <Title>" when series is already set
		// (e.g. "Magic Tree House 25 Stage Fright on a Summer Night" -> "Stage Fright on a Summer Night", #25).
		if ed.series != "" {
			if cleanT, seq, ok := stripKnownSeriesPrefixNumber(ed.title, ed.series); ok {
				if !db.HasLockedField(b.LockedFields, "title") && cleanT != "" && cleanT != ed.title {
					ed.title = cleanT
					ed.changed = true
				}
				if !db.HasLockedField(b.LockedFields, "series") && ed.seriesIndex <= 0 && seq > 0 {
					ed.seriesIndex = seq
					ed.changed = true
				}
			}
		}
	}

	// Stage 2: Sibling-folder context pass across external books sharing a container directory.
	byContainer := map[string][]folderBookUnit{}
	for _, u := range units {
		if u.containerDir == "" || u.containerDir == "." || u.containerDir == u.rootPath {
			continue
		}
		byContainer[u.containerDir] = append(byContainer[u.containerDir], u)
	}

	for containerDir, sibs := range byContainer {
		if len(sibs) < 2 {
			continue
		}
		sort.Slice(sibs, func(i, j int) bool { return NaturalLess(sibs[i].unitName, sibs[j].unitName) })
		rawFolderName := filepath.Base(containerDir)
		cleanFolderName := CleanSeriesFolderName(rawFolderName)
		normFolderKey := db.NormalizeSeriesKey(cleanFolderName)

		// Rule A: Collect narrators known across siblings in this container (≥2 mentions) to fix Author/Narrator swaps.
		narrCounts := map[string]int{}
		narrDisplay := map[string]string{}
		for _, u := range sibs {
			ed := getEdit(u.book)
			if nk := db.NormalizeAuthorKey(ed.narrator); nk != "" {
				narrCounts[nk]++
				narrDisplay[nk] = db.NormalizeAuthorDisplay(ed.narrator)
			}
		}
		isKnownSibNarrator := func(name string) (string, bool) {
			nk := db.NormalizeAuthorKey(name)
			if nk != "" && narrCounts[nk] >= 2 {
				return narrDisplay[nk], true
			}
			return "", false
		}
		for _, u := range sibs {
			b := u.book
			ed := getEdit(b)
			// Split "Author/KnownNarrator" (e.g. "James Swallow/Jonathan Keeble")
			if !db.HasLockedField(b.LockedFields, "author") && strings.Contains(ed.author, "/") {
				parts := strings.SplitN(ed.author, "/", 2)
				left, right := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
				if left != "" && right != "" {
					if disp, ok := isKnownSibNarrator(right); ok {
						ed.author = left
						if !db.HasLockedField(b.LockedFields, "narrator") && ed.narrator == "" {
							ed.narrator = disp
						}
						ed.changed = true
						ed.authorFixed = true
					}
				}
			}
			// Recover "<Title> by <RealAuthor>" when author is a known sibling narrator or generic/publisher.
			if m := reTitleByAuthor.FindStringSubmatch(ed.title); len(m) == 3 {
				cleanT, realAuth := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
				if disp, isNarr := isKnownSibNarrator(ed.author); isNarr || isGenericAuthor(ed.author) {
					if !db.HasLockedField(b.LockedFields, "narrator") && isNarr && (ed.narrator == "" || strings.EqualFold(ed.narrator, "Black Library") || strings.EqualFold(ed.narrator, cleanT)) {
						ed.narrator = disp
					}
					if !db.HasLockedField(b.LockedFields, "author") {
						ed.author = realAuth
						ed.authorFixed = true
					}
					if !db.HasLockedField(b.LockedFields, "title") && cleanT != "" {
						ed.title = cleanT
					}
					ed.changed = true
				}
			}
		}

		// Rule B: Broken/identical tag override (e.g. Magic Tree House where 20+ folders all had album="Magic Tree House" or "Disc_111505_1").
		titleCounts := map[string]int{}
		distinctUnits := map[string]bool{}
		for _, u := range sibs {
			ed := getEdit(u.book)
			titleCounts[db.NormalizeSeriesKey(ed.title)]++
			distinctUnits[strings.ToLower(u.unitName)] = true
		}
		if len(distinctUnits) >= 3 {
			for _, u := range sibs {
				b := u.book
				ed := getEdit(b)
				nt := db.NormalizeSeriesKey(ed.title)
				chBase := inferTitleFromChapters(b.ChaptersMeta)
				isSeriesPlaceholder := strings.HasSuffix(strings.TrimSpace(ed.title), ":")
				if !isSeriesPlaceholder && normFolderKey != "" && strings.HasPrefix(nt, normFolderKey+" ") {
					extraWords := strings.Fields(strings.TrimSpace(strings.TrimPrefix(nt, normFolderKey+" ")))
					if len(extraWords) >= 1 && len(extraWords) <= 2 {
						for _, cand := range []string{u.unitName, chBase} {
							if ct, _, _, ok := ParseSeriesFromTitle(cand); ok && ct != "" && !strings.Contains(nt, db.NormalizeSeriesKey(ct)) {
								isSeriesPlaceholder = true
								break
							}
						}
					}
				}
				isBrokenTitle := (nt != "" && titleCounts[nt] >= 3) || IsJunkAudioTitle(ed.title) || (nt != "" && nt == normFolderKey && len(sibs) >= 3) || isSeriesPlaceholder
				if !isBrokenTitle {
					continue
				}
				applied := false
				for _, cand := range []string{u.unitName, chBase} {
					if cand == "" {
						continue
					}
					if cleanT, ser, idx, ok := ParseSeriesFromTitle(cand); ok {
						if !db.HasLockedField(b.LockedFields, "title") && cleanT != "" {
							ed.title = cleanT
							ed.changed = true
						}
						if !db.HasLockedField(b.LockedFields, "series") && ser != "" {
							ed.series = ser
							ed.seriesIndex = idx
							ed.clearSeries = false
							ed.changed = true
							ed.seriesAdded = true
						}
						applied = true
						break
					}
				}
				if applied {
					continue
				}
				if num, rest, ok := ParseLeadingNumberedTitle(u.unitName); ok {
					if !db.HasLockedField(b.LockedFields, "title") && rest != "" {
						ed.title = rest
						ed.changed = true
					}
					if !db.HasLockedField(b.LockedFields, "series") && cleanFolderName != "" && !IsJunkSeriesName(cleanFolderName) {
						ed.series = cleanFolderName
						ed.seriesIndex = num
						ed.clearSeries = false
						ed.changed = true
						ed.seriesAdded = true
					}
				} else if !db.HasLockedField(b.LockedFields, "title") {
					cand := u.unitName
					if cand == "" || IsJunkAudioTitle(cand) {
						cand = chBase
					}
					cleanedUnit := cleanAudioTitle(cand)
					if cleanedUnit != "" && cleanedUnit != ed.title {
						ed.title = cleanedUnit
						ed.changed = true
					}
				}
			}
		}

		// Rule C: Numbered series folder detection (e.g. "Warhammer 40k The Horus Heresy - complete/01. Horus Rising" .. "54. The Buried Dagger").
		numberedCount := 0
		sibNum := make(map[string]float64, len(sibs))
		sibRestTitle := make(map[string]string, len(sibs))
		existingSeriesCounts := map[string]int{}
		existingSeriesDisplay := map[string]string{}
		for _, u := range sibs {
			ed := getEdit(u.book)
			if ed.series != "" {
				sk := db.NormalizeSeriesKey(ed.series)
				existingSeriesCounts[sk]++
				if existingSeriesDisplay[sk] == "" {
					existingSeriesDisplay[sk] = ed.series
				}
			}
			if _, _, n, ok := ParseSeriesFromTitle(u.unitName); ok && n > 0 {
				numberedCount++
				sibNum[u.book.Slug] = n
			} else if n, rest, ok := ParseLeadingNumberedTitle(u.unitName); ok {
				numberedCount++
				sibNum[u.book.Slug] = n
				sibRestTitle[u.book.Slug] = rest
			} else if n, rest, ok := ParseLeadingNumberedTitle(ed.title); ok {
				numberedCount++
				sibNum[u.book.Slug] = n
				sibRestTitle[u.book.Slug] = rest
			}
		}

		// Check if containerDir is actually an Author folder (e.g. "Isaac Asimov/" or "Terry Pratchett/")
		// so numbered subfolders inside an author directory never turn the author's name into a Series!
		folderAuthorKey := db.NormalizeAuthorKey(cleanFolderName)
		folderMatchesAuthorCnt := 0
		folderAuthoredCnt := 0
		if folderAuthorKey != "" {
			for _, u := range sibs {
				ed := getEdit(u.book)
				if ed.author == "" || isGenericAuthor(ed.author) {
					continue
				}
				folderAuthoredCnt++
				if db.NormalizeAuthorKey(ed.author) == folderAuthorKey {
					folderMatchesAuthorCnt++
				}
			}
		}
		isAuthorContainerDir := folderAuthorKey != "" && folderMatchesAuthorCnt >= 2 && folderMatchesAuthorCnt*2 >= folderAuthoredCnt

		isNumberedSeriesFolder := len(sibs) >= 3 && numberedCount >= 3 && numberedCount*2 >= len(sibs)
		if isNumberedSeriesFolder && cleanFolderName != "" && !IsJunkSeriesName(cleanFolderName) {
			// Prefer a cleaner canonical series name if children already carry one contained inside the folder name
			// (e.g. "The Horus Heresy" inside "Warhammer 40k The Horus Heresy - complete", or "Magic Tree House" inside "Magic Tree House Books").
			chosenSeries := cleanFolderName
			bestCount := 0
			for sk, cnt := range existingSeriesCounts {
				if sk != "" && !IsJunkSeriesName(existingSeriesDisplay[sk]) && (strings.Contains(normFolderKey, sk) || strings.Contains(sk, normFolderKey)) {
					if cnt > bestCount || (cnt == bestCount && len(existingSeriesDisplay[sk]) < len(chosenSeries)) {
						bestCount = cnt
						chosenSeries = existingSeriesDisplay[sk]
					}
				}
			}
			// Never promote an author's own folder (e.g. "Isaac Asimov/") into a Series unless children
			// explicitly carried a distinct series tag.
			if bestCount == 0 && isAuthorContainerDir {
				goto skipRuleC
			}
			chosenNorm := db.NormalizeSeriesKey(chosenSeries)
			for _, u := range sibs {
				b := u.book
				ed := getEdit(b)
				if !db.HasLockedField(b.LockedFields, "series") {
					curNorm := db.NormalizeSeriesKey(ed.series)
					if ed.series == "" || curNorm == normFolderKey || curNorm == chosenNorm {
						if ed.series != chosenSeries {
							ed.series = chosenSeries
							ed.clearSeries = false
							ed.changed = true
							ed.seriesAdded = true
						}
						if ed.seriesIndex <= 0 && sibNum[b.Slug] > 0 {
							ed.seriesIndex = sibNum[b.Slug]
							ed.changed = true
						}
					}
				}
				if !db.HasLockedField(b.LockedFields, "title") {
					if _, rest, ok := ParseLeadingNumberedTitle(ed.title); ok && rest != "" {
						ed.title = rest
						ed.changed = true
					} else if cleanT, seq, ok := stripKnownSeriesPrefixNumber(ed.title, chosenSeries); ok {
						ed.title = cleanT
						ed.changed = true
						if !db.HasLockedField(b.LockedFields, "series") && ed.seriesIndex <= 0 && seq > 0 {
							ed.seriesIndex = seq
						}
					}
				}
				// Clear polluted series-as-author (e.g. "Warhammer 40K: The Horus Heresy", "Horus Heresy", "Magic Tree House Books 9-16").
				if !db.HasLockedField(b.LockedFields, "author") && ed.author != "" {
					authNorm := db.NormalizeSeriesKey(ed.author)
					if authNorm == chosenNorm || authNorm == normFolderKey ||
						(chosenNorm != "" && len(chosenNorm) >= 6 && strings.Contains(authNorm, chosenNorm)) {
						ed.author = ""
						ed.changed = true
						ed.authorFixed = true
					}
				}
			}

			// Propagate unanimous/majority sibling author in a single-author series folder
			// (e.g. 24 Magic Tree House books by "Mary Pope Osborne" fill empty/junk authors on siblings).
			authCounts := map[string]int{}
			authDisplay := map[string]string{}
			authoredTotal := 0
			for _, u := range sibs {
				ed := getEdit(u.book)
				if ed.author == "" || isGenericAuthor(ed.author) {
					continue
				}
				ak := db.NormalizeAuthorKey(ed.author)
				if ak == "" {
					continue
				}
				authoredTotal++
				authCounts[ak]++
				if authDisplay[ak] == "" {
					authDisplay[ak] = ed.author
				}
			}
			bestAuthKey, bestAuthCount := "", 0
			for ak, cnt := range authCounts {
				if cnt > bestAuthCount {
					bestAuthKey, bestAuthCount = ak, cnt
				}
			}
			if bestAuthCount >= 3 && bestAuthCount*10 >= authoredTotal*7 {
				dominantAuthor := authDisplay[bestAuthKey]
				for _, u := range sibs {
					b := u.book
					ed := getEdit(b)
					if !db.HasLockedField(b.LockedFields, "author") && (ed.author == "" || isGenericAuthor(ed.author)) {
						ed.author = dominantAuthor
						ed.changed = true
						ed.authorFixed = true
					}
				}
			}
			continue
		}
	skipRuleC:

		// Rule D: Shared-prefix flat folder (e.g. "A to Z Mysteries/A-Z Mysteries - The Absent Author.m4b").
		if len(sibs) >= 3 {
			prefixCounts := map[string]int{}
			prefixDisplay := map[string]string{}
			type prefSplit struct {
				normPrefix string
				rest       string
			}
			splits := make(map[string]prefSplit, len(sibs))
			for _, u := range sibs {
				ed := getEdit(u.book)
				cand := ed.title
				if cand == "" {
					cand = u.unitName
				}
				for _, sep := range []string{" - ", " — ", " – ", ": "} {
					if idx := strings.Index(cand, sep); idx >= 3 {
						pref := strings.TrimSpace(cand[:idx])
						rest := strings.TrimSpace(cand[idx+len(sep):])
						np := db.NormalizeSeriesKey(pref)
						if np != "" && len(rest) >= 2 && np != db.NormalizeAuthorKey(ed.author) {
							prefixCounts[np]++
							if prefixDisplay[np] == "" {
								prefixDisplay[np] = pref
							}
							splits[u.book.Slug] = prefSplit{normPrefix: np, rest: rest}
						}
						break
					}
				}
			}
			bestPref, bestCnt := "", 0
			for np, cnt := range prefixCounts {
				if cnt > bestCnt {
					bestPref = np
					bestCnt = cnt
				}
			}
			if bestCnt >= 3 && bestCnt*10 >= len(sibs)*6 && !IsJunkSeriesName(prefixDisplay[bestPref]) {
				chosenSeries := prefixDisplay[bestPref]
				// Prefer the full folder name when it cleanly expands the prefix (e.g. "A to Z Mysteries" over "A-Z Mysteries").
				if cleanFolderName != "" && !IsJunkSeriesName(cleanFolderName) && !isAuthorContainerDir && (strings.Contains(normFolderKey, bestPref) || strings.HasPrefix(strings.ToLower(cleanFolderName), strings.ToLower(chosenSeries[:1]))) && !reCatalogDirKeywords.MatchString(cleanFolderName) {
					if len(cleanFolderName) >= len(chosenSeries) && len(cleanFolderName) <= len(chosenSeries)+12 {
						chosenSeries = cleanFolderName
					}
				}
				seqCounter := 0
				for _, u := range sibs {
					b := u.book
					ed := getEdit(b)
					sp, matched := splits[b.Slug]
					if !matched || sp.normPrefix != bestPref {
						continue
					}
					seqCounter++
					if !db.HasLockedField(b.LockedFields, "series") && ed.series == "" {
						ed.series = chosenSeries
						ed.clearSeries = false
						if ed.seriesIndex <= 0 {
							ed.seriesIndex = float64(seqCounter)
						}
						ed.changed = true
						ed.seriesAdded = true
					}
					if !db.HasLockedField(b.LockedFields, "title") && sp.rest != "" && sp.rest != ed.title && !reBareVolumeLabel.MatchString(sp.rest) {
						ed.title = sp.rest
						ed.changed = true
					}
				}
				continue
			}
		}

		// Rule E: Large publisher/course catalog folder (e.g. "The Teaching Company~Burnedheal~/" with 274 courses).
		// Auto-create a collapsed catalog Collection so lecture catalogs don't drown the main shelf!
		if len(sibs) >= 15 && cleanFolderName != "" && reCatalogDirKeywords.MatchString(rawFolderName) {
			col, cErr := s.DB.EnsureAutoCollection(cleanFolderName, "catalog", true)
			if cErr == nil && col != nil {
				slugs := make([]string, 0, len(sibs))
				for _, u := range sibs {
					slugs = append(slugs, u.book.Slug)
				}
				if aErr := s.DB.AddCollectionItems(col.ID, slugs, nil); aErr == nil {
					summary.CollectionsCreated++
				}
			}
		}
	}

	// Commit all unlocked heuristic edits directly to SQLite (without creating empty sidecar book.toml dirs!).
	for slug, ed := range edits {
		if !ed.changed {
			continue
		}
		t := ed.title
		a := ed.author
		n := ed.narrator
		ser := ed.series
		si := ed.seriesIndex
		upd := db.BookMetadataUpdate{
			Title:          &t,
			Author:         &a,
			Narrator:       &n,
			Series:         &ser,
			SeriesIndex:    &si,
			ClearSeries:    ed.clearSeries,
			SkipFieldLocks: true,
		}
		if err := s.DB.UpdateBookMetadataInDB(slug, upd); err != nil {
			log.Printf("[reorganize] update %s: %v", slug, err)
			continue
		}
		summary.BooksUpdated++
		if ed.seriesAdded {
			summary.SeriesAssigned++
		}
		if ed.authorFixed {
			summary.AuthorsCleaned++
		}
	}

	if summary.BooksUpdated > 0 || summary.CollectionsCreated > 0 {
		s.publishEvent("library_updated", map[string]string{"slug": "*"})
	}
	return summary, nil
}

// CleanAuthorString cleans folder suffixes, placeholder ID3 tags, and release-group artifacts from scanned authors.
func CleanAuthorString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reReleaseTag.ReplaceAllString(s, " ")
	s = cleanWhitespace(s)
	if isGenericAuthor(s) {
		return ""
	}
	// Strip trailing "Audiobooks" / "Books" ONLY when not part of a known collective like "Black Library".
	low := strings.ToLower(s)
	if strings.HasSuffix(low, " audiobooks") || strings.HasSuffix(low, " audiobook") {
		s = strings.TrimSpace(reFolderNoiseSuffix.ReplaceAllString(s, ""))
	}
	if isGenericAuthor(s) {
		return ""
	}
	return s
}

// DetectCleanupSuggestions inspects the live library for duplicate series/authors, narrator-as-author
// mismatches, and large uncollapsed folders to surface as 1-click actions in the Admin UI.
func (s *Service) DetectCleanupSuggestions() ([]CleanupSuggestion, error) {
	if s.DB == nil {
		return []CleanupSuggestion{}, nil
	}
	books, err := s.DB.ListBooks()
	if err != nil {
		return nil, err
	}
	authors, err := s.DB.ListAuthors()
	if err != nil {
		return nil, err
	}
	bookAuthors, err := s.DB.ListAllBookAuthors()
	if err != nil {
		return nil, err
	}
	seriesList, err := s.DB.ListSeries()
	if err != nil {
		return nil, err
	}
	bookSeries, err := s.DB.ListAllBookSeriesLinks()
	if err != nil {
		return nil, err
	}

	out := []CleanupSuggestion{}

	visibleBooks := make(map[string]db.BookRow, len(books))
	for _, b := range books {
		visibleBooks[b.Slug] = b
	}

	// 1. Detect narrators sitting in the Author field.
	// Only count books where a person narrates someone *else's* work (not self-narrated books
	// such as Great Courses lectures or authors reading their own books) so self-narrating
	// authors are never flagged as false positives.
	otherNarrCounts := map[string]int{}
	bookNarrKeys := make(map[string]map[string]bool, len(books))
	for _, b := range books {
		if strings.TrimSpace(b.Narrator) == "" {
			continue
		}
		authKeys := map[string]bool{}
		for _, pa := range db.ParseAuthorList(b.Author) {
			if ak := db.NormalizeAuthorKey(pa.Name); ak != "" {
				authKeys[ak] = true
			}
		}
		if ak := db.NormalizeAuthorKey(b.Author); ak != "" {
			authKeys[ak] = true
		}

		narrKeys := map[string]bool{}
		for _, pn := range db.ParseAuthorList(b.Narrator) {
			if nk := db.NormalizeAuthorKey(pn.Name); nk != "" {
				narrKeys[nk] = true
			}
		}
		if len(narrKeys) == 0 {
			if nk := db.NormalizeAuthorKey(b.Narrator); nk != "" {
				narrKeys[nk] = true
			}
		}
		bookNarrKeys[b.Slug] = narrKeys
		for nk := range narrKeys {
			if !authKeys[nk] {
				otherNarrCounts[nk]++
			}
		}
	}

	authorNormByID := make(map[string]string, len(authors))
	for _, a := range authors {
		authorNormByID[a.ID] = a.NormKey
	}
	authorBookCount := map[string]int{}
	nonSelfAuthorBookCount := map[string]int{}
	for _, ba := range bookAuthors {
		if ba.Role != "author" {
			continue
		}
		if _, visible := visibleBooks[ba.BookSlug]; !visible {
			continue
		}
		authorBookCount[ba.AuthorID]++
		if nk := authorNormByID[ba.AuthorID]; nk == "" || !bookNarrKeys[ba.BookSlug][nk] {
			nonSelfAuthorBookCount[ba.AuthorID]++
		}
	}
	for _, a := range authors {
		cnt := authorBookCount[a.ID]
		if cnt == 0 || nonSelfAuthorBookCount[a.ID] == 0 {
			continue
		}
		if otherNarrCounts[a.NormKey] >= 2 {
			out = append(out, CleanupSuggestion{
				ID:          "narr-" + a.Slug,
				Kind:        "swap_narrator",
				Title:       a.Name + " looks like a narrator",
				Description: "Listed as narrator on other books — move to Narrator on " + strconv.Itoa(cnt) + " book(s).",
				SourceSlug:  a.Slug,
				SourceName:  a.Name,
				BookCount:   cnt,
			})
		}
	}

	// 2. Detect near-duplicate series (e.g. "The Chronicles of Narnia (Publication Order)" vs "The Chronicles of Narnia",
	// or "Divergent Trilogy" vs "Divergent").
	seriesBookCount := map[string]int{}
	for _, bs := range bookSeries {
		if _, visible := visibleBooks[bs.BookSlug]; !visible {
			continue
		}
		seriesBookCount[bs.SeriesID]++
	}
	byBaseSeries := map[string][]db.SeriesRow{}
	for _, ser := range seriesList {
		if seriesBookCount[ser.ID] == 0 {
			continue
		}
		cleaned := reParensSuffix.ReplaceAllString(ser.Name, "")
		cleaned = reSeriesKindSuffix.ReplaceAllString(cleaned, "")
		base := db.NormalizeSeriesKey(cleaned)
		if base != "" {
			byBaseSeries[base] = append(byBaseSeries[base], ser)
		}
	}
	for _, grp := range byBaseSeries {
		if len(grp) < 2 {
			continue
		}
		sort.Slice(grp, func(i, j int) bool {
			if len(grp[i].Name) != len(grp[j].Name) {
				return len(grp[i].Name) < len(grp[j].Name)
			}
			return seriesBookCount[grp[i].ID] > seriesBookCount[grp[j].ID]
		})
		target := grp[0]
		for _, src := range grp[1:] {
			out = append(out, CleanupSuggestion{
				ID:          "mser-" + target.Slug + "-" + src.Slug,
				Kind:        "merge_series",
				Title:       "Merge \"" + src.Name + "\" into \"" + target.Name + "\"",
				Description: strconv.Itoa(seriesBookCount[src.ID]) + " book(s) can be combined with " + strconv.Itoa(seriesBookCount[target.ID]) + " book(s).",
				TargetSlug:  target.Slug,
				TargetName:  target.Name,
				SourceSlug:  src.Slug,
				SourceName:  src.Name,
				BookCount:   seriesBookCount[src.ID] + seriesBookCount[target.ID],
			})
		}
	}

	// 3. Detect near-duplicate authors sharing identical surname + first-name prefix (e.g. "J. K. Rowling" vs "Joanne Rowling" or typo/suffix variants).
	byBaseAuthor := map[string][]db.AuthorRow{}
	for _, a := range authors {
		if authorBookCount[a.ID] == 0 {
			continue
		}
		base := db.NormalizeAuthorKey(reFolderNoiseSuffix.ReplaceAllString(a.Name, ""))
		if base != "" {
			byBaseAuthor[base] = append(byBaseAuthor[base], a)
		}
	}
	for _, grp := range byBaseAuthor {
		if len(grp) < 2 {
			continue
		}
		sort.Slice(grp, func(i, j int) bool {
			if authorBookCount[grp[i].ID] != authorBookCount[grp[j].ID] {
				return authorBookCount[grp[i].ID] > authorBookCount[grp[j].ID]
			}
			return len(grp[i].Name) < len(grp[j].Name)
		})
		target := grp[0]
		for _, src := range grp[1:] {
			out = append(out, CleanupSuggestion{
				ID:          "maut-" + target.Slug + "-" + src.Slug,
				Kind:        "merge_author",
				Title:       "Merge author \"" + src.Name + "\" into \"" + target.Name + "\"",
				Description: "Combines " + strconv.Itoa(authorBookCount[src.ID]) + " book(s) under one author.",
				TargetSlug:  target.Slug,
				TargetName:  target.Name,
				SourceSlug:  src.Slug,
				SourceName:  src.Name,
				BookCount:   authorBookCount[src.ID] + authorBookCount[target.ID],
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].BookCount != out[j].BookCount {
			return out[i].BookCount > out[j].BookCount
		}
		return out[i].Title < out[j].Title
	})
	if len(out) > 40 {
		out = out[:40]
	}
	return out, nil
}
