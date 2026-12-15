package db

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// UncategorizedGenreSentinel is the reserved filter token representing books with no valid genre.
const UncategorizedGenreSentinel = "__none__"

var (
	genreBisacPrefixRe = regexp.MustCompile(`(?i)^[a-z]{3}\d{6}\s*`)
	genreBisacOnlyRe   = regexp.MustCompile(`(?i)^[a-z]{3}\d{6}$`)
	genreDateOnlyRe    = regexp.MustCompile(`^[\d\s\-–—./c]+$`)
	genreMultiSpaceRe  = regexp.MustCompile(`\s+`)
)

var genreJunkSet = map[string]bool{
	"genre":                  true,
	"genres":                 true,
	"audiobook":              true,
	"audiobooks":             true,
	"audio book":             true,
	"audio books":            true,
	"audiobooks on cassette": true,
	"ebook":                  true,
	"ebooks":                 true,
	"e-book":                 true,
	"e-books":                true,
	"internet ebook":         true,
	"book":                   true,
	"books":                  true,
	"general":                true,
	"amazon.com":             true,
	"collection":             true,
	"unknown":                true,
	"none":                   true,
	"n/a":                    true,
	"unclassified":           true,
	"uncategorized":          true,
	"misc":                   true,
	"miscellaneous":          true,
	"other":                  true,
}

var genreBroadSet = map[string]bool{
	"fiction":            true,
	"nonfiction":         true,
	"non-fiction":        true,
	"poetry":             true,
	"drama":              true,
	"history":            true,
	"biography":          true,
	"autobiography":      true,
	"memoir":             true,
	"philosophy":         true,
	"essays":             true,
	"humor":              true,
	"science":            true,
	"travel":             true,
	"fantasy":            true,
	"mystery":            true,
	"thriller":           true,
	"horror":             true,
	"romance":            true,
	"sports":             true,
	"religion":           true,
	"politics":           true,
	"economics":          true,
	"business":           true,
	"psychology":         true,
	"self-help":          true,
	"cooking":            true,
	"art":                true,
	"music":              true,
	"short stories":      true,
	"juvenile fiction":   true,
	"historical fiction": true,
	"science fiction":    true,
	"literary fiction":   true,
	"young adult":        true,
	"classics":           true,
}

// NormalizeGenreKey returns the case-insensitive, whitespace-collapsed lookup key for a genre label.
func NormalizeGenreKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(genreMultiSpaceRe.ReplaceAllString(raw, " ")))
}

func isAllCapsGenre(s string) bool {
	hasUpper := false
	letterCount := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letterCount++
			if unicode.IsLower(r) {
				return false
			}
			if unicode.IsUpper(r) {
				hasUpper = true
			}
		}
	}
	return hasUpper && letterCount > 2
}

func titleCaseGenre(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	capNext := true
	for _, r := range strings.ToLower(s) {
		if capNext && unicode.IsLetter(r) {
			b.WriteRune(unicode.ToUpper(r))
			capNext = false
			continue
		}
		b.WriteRune(r)
		if unicode.IsSpace(r) || r == '&' || r == '-' || r == '/' {
			capNext = true
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			capNext = false
		}
	}
	return b.String()
}

func isJunkGenreToken(s string) bool {
	if s == "" || len([]rune(s)) < 2 {
		return true
	}
	if strings.HasPrefix(s, "#") {
		return true
	}
	if genreBisacOnlyRe.MatchString(s) || genreDateOnlyRe.MatchString(s) {
		return true
	}
	return genreJunkSet[strings.ToLower(s)]
}

func cleanGenreSegment(raw string) string {
	s := strings.TrimSpace(genreMultiSpaceRe.ReplaceAllString(raw, " "))
	if s == "" {
		return ""
	}
	hadBisac := genreBisacPrefixRe.MatchString(s)
	if hadBisac {
		s = strings.TrimSpace(genreBisacPrefixRe.ReplaceAllString(s, ""))
	}
	if s == "" {
		return ""
	}

	if strings.Contains(s, " -- ") {
		rawParts := strings.Split(s, " -- ")
		parts := make([]string, 0, len(rawParts))
		for _, p := range rawParts {
			p = strings.TrimSpace(p)
			if p != "" && !strings.EqualFold(p, "general") {
				parts = append(parts, p)
			}
		}
		picked := ""
		for i := len(parts) - 1; i >= 0; i-- {
			if genreBroadSet[strings.ToLower(parts[i])] {
				picked = parts[i]
				break
			}
		}
		if picked == "" {
			for _, p := range parts {
				if !isJunkGenreToken(p) {
					picked = p
					break
				}
			}
		}
		s = picked
	} else if hadBisac || strings.Contains(s, " / ") || strings.Count(s, "/") >= 2 {
		rawParts := strings.Split(s, "/")
		parts := make([]string, 0, len(rawParts))
		for _, p := range rawParts {
			p = strings.TrimSpace(p)
			if p != "" && !strings.EqualFold(p, "general") && !isJunkGenreToken(p) {
				parts = append(parts, p)
			}
		}
		if len(parts) > 0 {
			s = parts[len(parts)-1]
		} else {
			s = ""
		}
	}

	s = strings.TrimSpace(genreMultiSpaceRe.ReplaceAllString(s, " "))
	if isJunkGenreToken(s) {
		return ""
	}
	if isAllCapsGenre(s) {
		s = titleCaseGenre(s)
	}
	return s
}

// ParseGenres splits a book's raw genre field into cleaned, case-insensitively deduplicated genre names.
func ParseGenres(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	pieces := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	var out []string
	seen := make(map[string]bool, len(pieces))
	for _, piece := range pieces {
		cleaned := cleanGenreSegment(piece)
		if cleaned == "" {
			continue
		}
		key := NormalizeGenreKey(cleaned)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, cleaned)
	}
	return out
}

// FormatGenres cleans, deduplicates, and joins one or more genre strings with ", ".
func FormatGenres(genres []string) string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range genres {
		for _, g := range ParseGenres(raw) {
			key := NormalizeGenreKey(g)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, g)
		}
	}
	return strings.Join(out, ", ")
}

// IsJunkGenre reports whether a raw genre string contains no valid genres (blank or placeholder only).
func IsJunkGenre(raw string) bool {
	return len(ParseGenres(raw)) == 0
}

// MergeBookGenres applies add and/or remove genre lists onto an existing raw genre string.
func MergeBookGenres(existing string, add, remove []string) string {
	remSet := map[string]bool{}
	for _, raw := range remove {
		for _, g := range ParseGenres(raw) {
			remSet[NormalizeGenreKey(g)] = true
		}
		if k := NormalizeGenreKey(raw); k != "" {
			remSet[k] = true
		}
	}

	var out []string
	seen := map[string]bool{}
	for _, g := range ParseGenres(existing) {
		k := NormalizeGenreKey(g)
		if remSet[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, g)
	}
	for _, raw := range add {
		for _, g := range ParseGenres(raw) {
			k := NormalizeGenreKey(g)
			if remSet[k] || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, g)
		}
	}
	return strings.Join(out, ", ")
}

// BookMatchesGenre reports whether a book's raw genre string matches the requested genre filter
// (exact case-insensitive match against any parsed genre, or UncategorizedGenreSentinel for no genre).
func BookMatchesGenre(raw, filter string) bool {
	want := strings.TrimSpace(filter)
	if want == "" {
		return true
	}
	genres := ParseGenres(raw)
	if want == UncategorizedGenreSentinel {
		return len(genres) == 0
	}
	wantKey := NormalizeGenreKey(want)
	for _, g := range genres {
		if NormalizeGenreKey(g) == wantKey {
			return true
		}
	}
	return false
}

func isMixedCaseGenre(s string) bool {
	hasUpper, hasLower := false, false
	for _, r := range s {
		if unicode.IsUpper(r) {
			hasUpper = true
		} else if unicode.IsLower(r) {
			hasLower = true
		}
	}
	return hasUpper && hasLower
}

// CollectLibraryGenres returns canonical genre display names across books sorted by book count desc,
// then alphabetically (case-insensitive).
func CollectLibraryGenres(books []BookRow) []string {
	type genreStat struct {
		count   int
		casings map[string]int
	}
	stats := map[string]*genreStat{}
	for _, b := range books {
		seenBook := map[string]bool{}
		for _, g := range ParseGenres(b.Genre) {
			k := NormalizeGenreKey(g)
			if seenBook[k] {
				continue
			}
			seenBook[k] = true
			st := stats[k]
			if st == nil {
				st = &genreStat{casings: map[string]int{}}
				stats[k] = st
			}
			st.count++
			st.casings[g]++
		}
	}
	type ranked struct {
		name  string
		key   string
		count int
	}
	list := make([]ranked, 0, len(stats))
	for k, st := range stats {
		bestName := ""
		bestFreq := -1
		for label, freq := range st.casings {
			if bestName == "" ||
				freq > bestFreq ||
				(freq == bestFreq && isMixedCaseGenre(label) && !isMixedCaseGenre(bestName)) ||
				(freq == bestFreq && isMixedCaseGenre(label) == isMixedCaseGenre(bestName) && label < bestName) {
				bestName = label
				bestFreq = freq
			}
		}
		list = append(list, ranked{name: bestName, key: k, count: st.count})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].key < list[j].key
	})
	out := make([]string, len(list))
	for i, item := range list {
		out[i] = item.name
	}
	return out
}
