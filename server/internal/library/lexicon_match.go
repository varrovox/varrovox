package library

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// SharedLexiconRecommendation describes an unenabled shared lexicon that matches a book's text.
type SharedLexiconRecommendation struct {
	Name             string   `json:"name"`
	Lang             string   `json:"lang"`
	EntryCount       int      `json:"entry_count"`
	MatchCount       int      `json:"match_count"`
	TotalOccurrences int      `json:"total_occurrences"`
	SampleWords      []string `json:"sample_words"`
}

var (
	backmatterTitleRe = regexp.MustCompile(
		`(?i)^(?:` +
			`(?:select(?:ed)?\s+)?bibliograph(?:y|ies)(?:\b.*)?` +
			`|further\s+reading(?:\b.*)?|works\s+cited(?:\b.*)?|references|sources` +
			`|(?:explanatory|textual|chapter|source|bibliographical)\s+notes?(?:\b.*)?` +
			`|notes?(?:\s+(?:and\s+references|on\s+the\s+text|to\s+the\s+text))?` +
			`|endnotes?(?:\b.*)?|footnotes?(?:\b.*)?` +
			`|index(?:\s+of\b.*)?|(?:general|subject|name)\s+index` +
			`|glossar(?:y|ies)(?:\s+of\b.*)?` +
			`|appendi(?:x|ces)(?:\b.*)?` +
			`|(?:list\s+of\s+)?(?:maps?|illustrations?|figures?|tables?|plates?|abbreviations?)` +
			`|copyright(?:\s+page)?|colophon|imprint|permissions?|credits?` +
			`|acknowledg(?:e)?ments?|about\s+the\s+(?:author|authors|translator|publisher|book)` +
			`|(?:also|other\s+books?|books?)\s+by\b.*|praise\s+for\b.*` +
			`|(?:table\s+of\s+)?contents|title\s+page|half[\s-]+title|cover|dedication` +
			`|timeline(?:\s+(?:for|of)\b.*)?|chronolog(?:y|ical\s+table)(?:\s+of\b.*)?` +
			`)$`,
	)
	backmatterContPrevRe = regexp.MustCompile(`(?i)(?:notes?|endnotes?|footnotes?|maps?|illustrations?|plates?|appendi(?:x|ces)|glossar(?:y|ies))`)
	lexWordTokenRe       = regexp.MustCompile(`[\p{L}][\p{L}'’.-]*[\p{L}.]|[\p{L}]`)
)

// IsBackmatterChapter returns true when a chapter title looks like frontmatter or scholarly apparatus.
func IsBackmatterChapter(title string) bool {
	t := strings.TrimSpace(multiSpaceRe.ReplaceAllString(title, " "))
	t = strings.TrimRight(t, ".:")
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "*") {
		return true
	}
	return backmatterTitleRe.MatchString(t)
}

// DetectBackmatterChapters returns chapter filenames detected as frontmatter/backmatter,
// including split apparatus sub-sections sandwiched inside backmatter in the second half.
func DetectBackmatterChapters(chapters []ChapterConfig) map[string]bool {
	n := len(chapters)
	if n == 0 {
		return map[string]bool{}
	}
	flags := make([]bool, n)
	for i, ch := range chapters {
		flags[i] = IsBackmatterChapter(ch.Title)
	}
	if n >= 6 {
		half := n / 2
		for i := half; i < n-1; i++ {
			if !flags[i] && flags[i-1] && flags[i+1] && backmatterContPrevRe.MatchString(chapters[i-1].Title) {
				flags[i] = true
			}
		}
	}
	out := make(map[string]bool)
	for i, ch := range chapters {
		if flags[i] && ch.File != "" {
			out[ch.File] = true
		}
	}
	if len(out) >= n {
		return map[string]bool{}
	}
	return out
}

func normLexApostrophe(s string) string {
	return strings.ReplaceAll(s, "’", "'")
}

func stripLexPossessive(s string) string {
	norm := normLexApostrophe(s)
	if strings.HasSuffix(norm, "'s") || strings.HasSuffix(norm, "'S") {
		return norm[:len(norm)-2]
	}
	return strings.TrimSuffix(norm, "'")
}

func isSimpleLexWord(w string) bool {
	if w == "" {
		return false
	}
	for _, r := range w {
		if unicode.IsSpace(r) {
			return false
		}
		if !unicode.IsLetter(r) && r != '\'' && r != '’' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

// RecommendSharedLexicons scans a book's narrative chapter scripts against unenabled
// shared lexicons in s.LexiconsDir and returns those with meaningful vocabulary overlap.
func (s *Service) RecommendSharedLexicons(slug string) ([]SharedLexiconRecommendation, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	cfg, err := readBookToml(filepath.Join(dir, "book.toml"))
	if err != nil {
		return nil, err
	}
	if len(cfg.Chapters) == 0 {
		return []SharedLexiconRecommendation{}, nil
	}

	enabled := make(map[string]bool, len(cfg.Lexicons))
	for _, name := range cfg.Lexicons {
		enabled[strings.ToLower(strings.TrimSpace(name))] = true
	}

	sharedSummaries, err := s.ListSharedLexicons()
	if err != nil || len(sharedSummaries) == 0 {
		return []SharedLexiconRecommendation{}, err
	}

	var candidateDocs []*LexiconDoc
	for _, sum := range sharedSummaries {
		if enabled[strings.ToLower(sum.Name)] || sum.Count == 0 {
			continue
		}
		doc, err := s.ReadSharedLexicon(sum.Name)
		if err != nil || doc == nil || len(doc.Entries) == 0 {
			continue
		}
		candidateDocs = append(candidateDocs, doc)
	}
	if len(candidateDocs) == 0 {
		return []SharedLexiconRecommendation{}, nil
	}

	excluded := DetectBackmatterChapters(cfg.Chapters)

	ciCounts := make(map[string]int, 4096)
	csCounts := make(map[string]int, 4096)
	var plainBuilder strings.Builder

	for _, ch := range cfg.Chapters {
		if ch.File == "" || excluded[ch.File] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "script", ch.File))
		if err != nil {
			continue
		}
		// Strip HTML comments and inline [word](/ph/) overrides before tokenizing.
		cleaned := htmlCommentRe.ReplaceAllString(string(raw), " ")
		cleaned = inlineLinkRe.ReplaceAllString(cleaned, " ")
		for _, line := range strings.Split(cleaned, "\n") {
			ln := strings.TrimSpace(line)
			if ln == "" || ln == "---" || ln == "***" {
				continue
			}
			ln = strings.TrimLeft(ln, "#>")
			ln = strings.TrimSpace(ln)
			ln = segIDPrefixRe.ReplaceAllString(ln, "")
			if ln == "" {
				continue
			}
			plainBuilder.WriteString(ln)
			plainBuilder.WriteByte('\n')
			for _, tok := range lexWordTokenRe.FindAllString(ln, -1) {
				norm := normLexApostrophe(tok)
				csCounts[norm]++
				ciCounts[strings.ToLower(norm)]++
				trimmedDot := strings.TrimSuffix(norm, ".")
				if trimmedDot != norm && trimmedDot != "" {
					csCounts[trimmedDot]++
					ciCounts[strings.ToLower(trimmedDot)]++
				}
				base := stripLexPossessive(trimmedDot)
				if base != trimmedDot && base != norm && base != "" {
					csCounts[base]++
					ciCounts[strings.ToLower(base)]++
				}
			}
		}
	}

	if len(ciCounts) == 0 {
		return []SharedLexiconRecommendation{}, nil
	}
	plainText := plainBuilder.String()
	plainLower := strings.ToLower(plainText)

	type wordHit struct {
		word  string
		count int
	}

	recs := []SharedLexiconRecommendation{}
	for _, doc := range candidateDocs {
		var hits []wordHit
		totalOcc := 0
		for _, entry := range doc.Entries {
			w := strings.TrimSpace(entry.Word)
			if w == "" {
				continue
			}
			normW := normLexApostrophe(w)
			cnt := 0
			if isSimpleLexWord(normW) && !strings.Contains(normW, ".") {
				if entry.Case {
					cnt = csCounts[normW]
				} else {
					cnt = ciCounts[strings.ToLower(normW)]
				}
			} else if isSimpleLexWord(normW) && strings.HasSuffix(normW, ".") {
				// Dotted abbreviations like "Jr.", "cf.", "cc."
				if entry.Case {
					cnt = csCounts[normW]
				} else {
					cnt = ciCounts[strings.ToLower(normW)]
				}
			} else {
				// Multi-word phrase like "Des Moines" or "per se"
				hay := plainLower
				needle := strings.ToLower(normW)
				if entry.Case {
					hay = plainText
					needle = normW
				}
				if strings.Contains(hay, needle) {
					pat := `(?:\b|^)` + regexp.QuoteMeta(needle) + `(?:\b|$)`
					if re, err := regexp.Compile(pat); err == nil {
						cnt = len(re.FindAllStringIndex(hay, -1))
					}
				}
			}
			if cnt > 0 {
				hits = append(hits, wordHit{word: w, count: cnt})
				totalOcc += cnt
			}
		}

		minEntries := 3
		minTotal := 3
		if len(doc.Entries) <= 10 {
			minEntries = 2
			minTotal = 3
		}
		if len(hits) < minEntries || totalOcc < minTotal {
			continue
		}

		sort.Slice(hits, func(i, j int) bool {
			if hits[i].count != hits[j].count {
				return hits[i].count > hits[j].count
			}
			return hits[i].word < hits[j].word
		})
		sampleCap := 5
		if len(hits) < sampleCap {
			sampleCap = len(hits)
		}
		samples := make([]string, sampleCap)
		for i := 0; i < sampleCap; i++ {
			samples[i] = hits[i].word
		}
		recs = append(recs, SharedLexiconRecommendation{
			Name:             doc.Name,
			Lang:             doc.Lang,
			EntryCount:       len(doc.Entries),
			MatchCount:       len(hits),
			TotalOccurrences: totalOcc,
			SampleWords:      samples,
		})
	}

	sort.Slice(recs, func(i, j int) bool {
		if recs[i].MatchCount != recs[j].MatchCount {
			return recs[i].MatchCount > recs[j].MatchCount
		}
		if recs[i].TotalOccurrences != recs[j].TotalOccurrences {
			return recs[i].TotalOccurrences > recs[j].TotalOccurrences
		}
		return recs[i].Name < recs[j].Name
	})
	return recs, nil
}
