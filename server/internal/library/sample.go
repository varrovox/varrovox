package library

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/varrovox/varrovox/server/internal/textnorm"
)

var frontMatterTokens = []string{
	"dedication", "copyright", "title page", "half title", "contents",
	"cover", "acknowledg", "bibliography", "timeline", "chronology",
	"maps", "colophon", "epigraph", "also by", "about the author",
	"endnotes", "footnotes", "index",
}

func isFrontMatterChapter(ch ChapterConfig) bool {
	if IsBackmatterChapter(ch.Title) {
		return true
	}
	hay := strings.ToLower(ch.Title + " " + ch.File)
	for _, tok := range frontMatterTokens {
		if strings.Contains(hay, tok) {
			return true
		}
	}
	return false
}

// extractSampleTextFromScripts picks a natural 1-3 sentence prose excerpt (~120-280 chars)
// from already-loaded chapter scripts for voice auditioning without re-reading disk.
func extractSampleTextFromScripts(chapters []ChapterConfig, scripts map[string][]byte) (string, string) {
	if len(chapters) == 0 {
		return "", ""
	}
	ordered := make([]ChapterConfig, 0, len(chapters))
	deferred := make([]ChapterConfig, 0, len(chapters))
	for _, ch := range chapters {
		if isFrontMatterChapter(ch) {
			deferred = append(deferred, ch)
		} else {
			ordered = append(ordered, ch)
		}
	}
	ordered = append(ordered, deferred...)

	var fallbackText, fallbackSource string
	for _, ch := range ordered {
		raw, ok := scripts[ch.File]
		if !ok || len(raw) == 0 {
			continue
		}
		paras := extractProseParagraphs(string(raw))
		for i, p := range paras {
			n := utf8.RuneCountInString(p)
			if n >= 60 {
				chosen := p
				// Append the next paragraph when brief to stay in Kokoro's long-context sweet spot.
				if n < 120 && i+1 < len(paras) {
					combined := chosen + " " + paras[i+1]
					if utf8.RuneCountInString(combined) <= 280 {
						chosen = combined
					}
				}
				return trimSampleExcerpt(chosen), ch.Title
			}
			if fallbackText == "" && n >= 20 {
				fallbackText = p
				fallbackSource = ch.Title
			}
		}
	}
	if fallbackText != "" {
		return trimSampleExcerpt(fallbackText), fallbackSource
	}
	return "", ""
}

func extractProseParagraphs(md string) []string {
	md = htmlCommentRe.ReplaceAllString(md, "")
	md = strings.ReplaceAll(md, "\r\n", "\n")
	blocks := strings.Split(md, "\n\n")
	out := make([]string, 0, 8)
	for _, blk := range blocks {
		rawLines := strings.Split(blk, "\n")
		parts := make([]string, 0, len(rawLines))
		skipBlock := false
		for _, ln := range rawLines {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			if len(parts) == 0 && (strings.HasPrefix(t, "#") || strings.HasPrefix(t, ">") || t == "---" || t == "***") {
				skipBlock = true
				break
			}
			if m := segIDPrefixRe.FindStringIndex(t); m != nil {
				t = strings.TrimSpace(t[m[1]:])
			}
			if t != "" {
				parts = append(parts, t)
			}
		}
		if skipBlock || len(parts) == 0 {
			continue
		}
		text := strings.Join(parts, " ")
		text = inlineLinkRe.ReplaceAllString(text, "$1")
		text = strings.ReplaceAll(text, "*", "")
		text = textnorm.CleanWhitespace(text)
		if !looksLikeProse(text) {
			continue
		}
		out = append(out, text)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func looksLikeProse(s string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(s, "—") || strings.HasPrefix(s, "--") || strings.HasPrefix(s, "©") {
		return false
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "www.") || strings.HasPrefix(lower, "isbn") {
		return false
	}
	if strings.Contains(lower, "all rights reserved") || strings.HasPrefix(lower, "copyright") {
		return false
	}
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters >= 15
}

func trimSampleExcerpt(s string) string {
	runes := []rune(s)
	if len(runes) <= 260 {
		return s
	}
	var boundaries []int
	for i := 0; i < len(runes); i++ {
		if runes[i] != '.' && runes[i] != '!' && runes[i] != '?' {
			continue
		}
		end := i + 1
		for end < len(runes) && strings.ContainsRune(`"'”’)]`, runes[end]) {
			end++
		}
		if end == len(runes) || unicode.IsSpace(runes[end]) {
			boundaries = append(boundaries, end)
		}
	}
	best := 0
	for _, b := range boundaries {
		if b <= 280 {
			best = b
		}
	}
	if best >= 90 {
		return strings.TrimSpace(string(runes[:best]))
	}
	for _, b := range boundaries {
		if b <= 340 {
			return strings.TrimSpace(string(runes[:b]))
		}
	}
	cut := 245
	if cut > len(runes) {
		cut = len(runes)
	}
	for cut > 120 && !unicode.IsSpace(runes[cut-1]) {
		cut--
	}
	return strings.TrimSpace(string(runes[:cut])) + "…"
}
