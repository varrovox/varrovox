package scanner

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

type EPUBMeta struct {
	Title       string
	Author      string
	Translators []string
	Series      string
	SeriesIndex float64
	Year        int
	Genre       string
	Language    string
	ISBN        string
	Identifiers []string
	Description string
	CoverHref   string // zip-relative path inside EPUB
	CoverBytes  []byte // raw embedded cover image bytes (e.g. MOBI/AZW3/FB2)
}

var (
	slugNonAlnum       = regexp.MustCompile(`[^a-z0-9]+`)
	reGraphicOrComic   = regexp.MustCompile(`(?i)\b(?:graphic\s+novels?|comic(?:\s+books?|\s+adaptation)?s?|manga)\b`)
	reHTMLHiddenBlocks = regexp.MustCompile(`(?is)<(?:head|style|script|title)\b[^>]*>.*?</(?:head|style|script|title)>|<!--.*?-->`)
	reHTMLTags         = regexp.MustCompile(`(?s)<[^>]+>`)
	// Translator patterns: case-insensitive cue, case-sensitive Title-Cased personal name(s) so normal prose never false-positives.
	reTranslatorSuffix     = regexp.MustCompile(`([A-Z](?:[\p{L}'’-]+|\.)(?:\s+(?:[A-Z][\p{L}'’-]+|[A-Z]\.|de|la|du|van|von|di|da)){1,3})\s*(?:[-–—,/|]|[\(\[])\s*(?i:translators?|trans\.?)\b`)
	reTranslatorBy         = regexp.MustCompile(`(?i:\b(?:translated(?:,?\s+(?:from\s+(?:the\s+)?[\p{L}]{3,20}(?:\s+[\p{L}]{3,20})?|with\s+(?:an?\s+)?(?:introduction|notes|commentary|preface|foreword|afterword)(?:\s+and\s+(?:notes|commentary|introduction|glossary))?|and\s+(?:edited|annotated|introduced)),?){0,2}|new\s+translation|translation|trans\.?)\s+by\s+(?:(?:the\s+)?(?:(?:acclaimed|renowned|celebrated|eminent|distinguished|noted|award-winning|leading|famous|classicist|scholar|poet|professor|dr\.?|prof\.?|sir)\s+){0,4}))([A-Z](?:[\p{L}'’-]+|\.)(?:\s+(?:[A-Z][\p{L}'’-]+|[A-Z]\.|de|la|du|van|von|di|da)){1,3}(?:\s*(?:&|and)\s+[A-Z](?:[\p{L}'’-]+|\.)(?:\s+(?:[A-Z][\p{L}'’-]+|[A-Z]\.|de|la|du|van|von|di|da)){1,3})?)`)
	reTranslatorPossessive = regexp.MustCompile(`([A-Z](?:[\p{L}'’-]+|\.)(?:\s+(?:[A-Z][\p{L}'’-]+|[A-Z]\.)){1,2})(?:'s|’s)\s+(?i:translation\b)`)
	reTranslatorAndSplit   = regexp.MustCompile(`\s*(?:&|\band\b)\s*`)
)

var nonTranslatorNameTokens = map[string]bool{
	"the": true, "a": true, "an": true, "and": true, "of": true, "in": true, "on": true, "for": true,
	"penguin": true, "oxford": true, "vintage": true, "modern": true, "library": true, "classic": true,
	"classics": true, "edition": true, "editions": true, "deluxe": true, "series": true, "press": true,
	"university": true, "books": true, "book": true, "audible": true, "audio": true, "audiobook": true,
	"introduction": true, "notes": true, "preface": true, "foreword": true, "afterword": true,
	"english": true, "greek": true, "latin": true, "russian": true, "french": true, "italian": true,
	"german": true, "spanish": true, "japanese": true, "chinese": true, "arabic": true, "hebrew": true,
	"complete": true, "unabridged": true, "abridged": true, "revised": true, "new": true, "original": true,
	"translator": true, "translators": true, "translation": true, "author": true, "editor": true,
}

func isPlausiblePersonName(raw string) bool {
	cleaned := textnorm.CleanWhitespace(strings.Trim(raw, " \t\r\n.,;:()[]\"'"))
	fields := strings.Fields(cleaned)
	if len(fields) < 2 || len(fields) > 5 {
		return false
	}
	nonInitWords := 0
	for _, f := range fields {
		low := strings.ToLower(strings.TrimRight(f, "."))
		if nonTranslatorNameTokens[low] {
			return false
		}
		if len([]rune(low)) >= 2 {
			nonInitWords++
		}
	}
	lastWord := strings.TrimRight(fields[len(fields)-1], ".")
	return nonInitWords >= 2 || (nonInitWords >= 1 && len([]rune(lastWord)) >= 3)
}

// ExtractTranslatorNames extracts explicit translator person names from titles, folder paths,
// author credits ("Homer, Emily Wilson - translator"), descriptions ("Robert Fagles's translation"),
// or front-matter text ("Translated from the Russian by Richard Pevear and Larissa Volokhonsky").
func ExtractTranslatorNames(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out []string
	addSplit := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		parts := reTranslatorAndSplit.Split(raw, -1)
		for _, p := range parts {
			p = textnorm.CleanWhitespace(strings.Trim(p, " \t\r\n.,;:()[]\"'"))
			if isPlausiblePersonName(p) {
				out = appendUnique(out, p)
			}
		}
	}
	for _, re := range []*regexp.Regexp{reTranslatorSuffix, reTranslatorBy, reTranslatorPossessive} {
		for _, m := range re.FindAllStringSubmatch(text, 8) {
			if len(m) >= 2 {
				addSplit(m[1])
			}
		}
	}
	return out
}

// TranslatorSurnames returns normalized lowercase surnames for translator names, excluding any
// surname that belongs to the book's own author(s).
func TranslatorSurnames(names []string, authorStr string) (surnames []string, labels map[string]string) {
	if len(names) == 0 {
		return nil, nil
	}
	authorSurnames := map[string]bool{}
	for _, pa := range textnorm.ParseAuthorList(authorStr) {
		norm := textnorm.CleanAlphaNumSpaces(textnorm.StripHonorifics(pa.Name))
		if fields := strings.Fields(norm); len(fields) > 0 {
			authorSurnames[fields[len(fields)-1]] = true
		}
	}
	seen := map[string]bool{}
	labels = map[string]string{}
	for _, raw := range names {
		for _, pa := range textnorm.ParseAuthorList(raw) {
			cleaned := textnorm.CleanWhitespace(pa.Name)
			norm := textnorm.CleanAlphaNumSpaces(textnorm.StripHonorifics(cleaned))
			fields := strings.Fields(norm)
			if len(fields) == 0 {
				continue
			}
			last := fields[len(fields)-1]
			if len(last) < 3 || nonTranslatorNameTokens[last] || authorSurnames[last] || seen[last] {
				continue
			}
			seen[last] = true
			surnames = append(surnames, last)
			labels[last] = cleaned
		}
	}
	return surnames, labels
}

// IsGraphicOrComicText reports whether a title, creator, or genre string identifies a graphic novel, comic, or manga edition.
func IsGraphicOrComicText(s string) bool {
	return reGraphicOrComic.MatchString(s)
}

func slugify(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "’", "")
	s = strings.ReplaceAll(s, "'", "")
	s = slugNonAlnum.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// BookSlug mirrors varrovox/epub.py:book_slug (never empty even for CJK/Cyrillic titles).
func BookSlug(title string) string {
	if s := slugify(title); s != "" {
		if len(s) > 80 {
			s = strings.TrimRight(s[:80], "-")
		}
		if s != "" {
			return s
		}
	}
	h := sha1.Sum([]byte(title))
	return "book-" + hex.EncodeToString(h[:])[:10]
}

// FastFingerprintFiles builds a stable directory/multi-file fingerprint based on ordered
// track basenames and their individual file fingerprints (location-independent so moves match).
func FastFingerprintFiles(paths []string) (string, int64, int64, error) {
	h := sha256.New()
	_, _ = fmt.Fprint(h, "tracks-v1:")
	var totalSize int64
	var maxMtime int64
	for _, p := range paths {
		fp, sz, mt, err := fsutil.FastFingerprintFileStat(p)
		if err != nil {
			return "", 0, 0, err
		}
		totalSize += sz
		if mt > maxMtime {
			maxMtime = mt
		}
		_, _ = fmt.Fprintf(h, "%s=%s;", strings.ToLower(filepath.Base(p)), fp)
	}
	return hex.EncodeToString(h.Sum(nil)), totalSize, maxMtime, nil
}

func isSafeZipHref(href string) bool {
	if href == "" || strings.ContainsRune(href, '\x00') || strings.HasPrefix(href, "/") || strings.Contains(href, "\\") {
		return false
	}
	for _, part := range strings.Split(href, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func readZipEntryBounded(zr *zip.ReadCloser, target string, maxBytes int64) ([]byte, error) {
	target = path.Clean(strings.TrimPrefix(target, "/"))
	if !isSafeZipHref(target) {
		return nil, fmt.Errorf("unsafe zip path %q", target)
	}
	for _, f := range zr.File {
		if path.Clean(f.Name) == target {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxBytes))
		}
	}
	return nil, os.ErrNotExist
}

type opfDetails struct {
	meta           *EPUBMeta
	spineHrefs     []string
	manifestImages int
}

func parseOPFBytes(opfBytes []byte, opfBase string) (*EPUBMeta, error) {
	det, err := parseOPFDetails(opfBytes, opfBase)
	if det == nil {
		return nil, err
	}
	return det.meta, err
}

func parseOPFDetails(opfBytes []byte, opfBase string) (*opfDetails, error) {
	dec := fsutil.NewLenientXMLDecoder(opfBytes)
	meta := &EPUBMeta{}
	var coverID string
	var subjects []string
	var inMetadata, inManifest, inSpine bool
	var currentTag string
	var currentMetaProp string
	var currentMetaRefines string
	var currentElemID string
	var currentElemRole string
	var textBuf strings.Builder
	byElemID := map[string]string{}
	roleRefines := map[string]string{}

	type manifestItem struct {
		id        string
		href      string
		mediaType string
		props     string
	}
	var manifest []manifestItem
	var spineIDRefs []string

	flushText := func(local string, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		switch local {
		case "title":
			if meta.Title == "" {
				meta.Title = textnorm.CleanWhitespace(val)
			}
		case "creator":
			cleaned := textnorm.CleanWhitespace(val)
			if currentElemID != "" {
				byElemID[currentElemID] = cleaned
			}
			if strings.EqualFold(currentElemRole, "trl") {
				meta.Translators = appendUnique(meta.Translators, cleaned)
			} else if meta.Author == "" {
				meta.Author = cleaned
			}
		case "contributor":
			cleaned := textnorm.CleanWhitespace(val)
			if currentElemID != "" {
				byElemID[currentElemID] = cleaned
			}
			if strings.EqualFold(currentElemRole, "trl") {
				meta.Translators = appendUnique(meta.Translators, cleaned)
			}
		case "language":
			if meta.Language == "" {
				meta.Language = textnorm.CleanWhitespace(val)
			}
		case "date":
			if meta.Year == 0 {
				if y := textnorm.ExtractYear4(val); y >= 1000 && y <= 2100 {
					meta.Year = y
				}
			}
		case "description":
			if meta.Description == "" {
				meta.Description = textnorm.StripHTML(val)
			}
		case "subject":
			s := textnorm.CleanWhitespace(val)
			if s != "" {
				subjects = append(subjects, s)
			}
		case "identifier":
			meta.Identifiers = appendUnique(meta.Identifiers, val)
		case "meta":
			switch currentMetaProp {
			case "belongs-to-collection":
				if meta.Series == "" {
					meta.Series = textnorm.CleanWhitespace(val)
				}
			case "group-position":
				if meta.SeriesIndex == 0 {
					if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f < 100000 {
						meta.SeriesIndex = f
					}
				}
			case "role":
				if currentMetaRefines != "" {
					roleRefines[strings.TrimPrefix(currentMetaRefines, "#")] = strings.ToLower(strings.TrimSpace(val))
				}
			}
		}
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return &opfDetails{meta: meta}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			loc := strings.ToLower(t.Name.Local)
			switch loc {
			case "metadata":
				inMetadata = true
			case "manifest":
				inManifest = true
			case "spine":
				inSpine = true
			case "itemref":
				if inSpine {
					for _, a := range t.Attr {
						if a.Name.Local == "idref" && strings.TrimSpace(a.Value) != "" {
							spineIDRefs = append(spineIDRefs, strings.TrimSpace(a.Value))
							break
						}
					}
				}
			case "item":
				if inManifest {
					var it manifestItem
					for _, a := range t.Attr {
						switch a.Name.Local {
						case "id":
							it.id = a.Value
						case "href":
							it.href = a.Value
						case "media-type":
							it.mediaType = a.Value
						case "properties":
							it.props = a.Value
						}
					}
					manifest = append(manifest, it)
				}
			case "meta":
				if inMetadata {
					var nameAttr, contentAttr, propAttr, refinesAttr string
					for _, a := range t.Attr {
						switch a.Name.Local {
						case "name":
							nameAttr = strings.TrimSpace(a.Value)
						case "content":
							contentAttr = strings.TrimSpace(a.Value)
						case "property":
							propAttr = strings.TrimSpace(a.Value)
						case "refines":
							refinesAttr = strings.TrimSpace(a.Value)
						}
					}
					switch strings.ToLower(nameAttr) {
					case "cover":
						if contentAttr != "" {
							coverID = contentAttr
						}
					case "calibre:series":
						if contentAttr != "" {
							meta.Series = textnorm.CleanWhitespace(contentAttr)
						}
					case "calibre:series_index":
						if contentAttr != "" {
							if f, err := strconv.ParseFloat(contentAttr, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f < 100000 {
								meta.SeriesIndex = f
							}
						}
					}
					if propAttr != "" {
						currentTag = "meta"
						currentMetaProp = strings.ToLower(propAttr)
						currentMetaRefines = refinesAttr
						textBuf.Reset()
					}
				}
			default:
				if inMetadata {
					switch loc {
					case "title", "creator", "contributor", "language", "date", "description", "subject", "identifier":
						currentTag = loc
						currentMetaProp = ""
						currentMetaRefines = ""
						currentElemID = ""
						currentElemRole = ""
						for _, a := range t.Attr {
							switch strings.ToLower(a.Name.Local) {
							case "id":
								currentElemID = strings.TrimSpace(a.Value)
							case "role":
								currentElemRole = strings.TrimSpace(a.Value)
							}
						}
						textBuf.Reset()
					}
				}
			}
		case xml.CharData:
			if currentTag != "" {
				textBuf.Write(t)
			}
		case xml.EndElement:
			loc := strings.ToLower(t.Name.Local)
			if loc == "metadata" {
				inMetadata = false
			} else if loc == "manifest" {
				inManifest = false
			} else if loc == "spine" {
				inSpine = false
			}
			if currentTag != "" && loc == currentTag {
				flushText(currentTag, textBuf.String())
				currentTag = ""
				currentMetaProp = ""
				currentMetaRefines = ""
				currentElemID = ""
				currentElemRole = ""
				textBuf.Reset()
			}
		}
	}

	for id, role := range roleRefines {
		if role == "trl" {
			if name := byElemID[id]; name != "" {
				meta.Translators = appendUnique(meta.Translators, name)
			}
		}
	}

	meta.ISBN = textnorm.ExtractISBN(meta.Identifiers)
	if len(subjects) > 0 {
		// Keep books.tags reserved for curated Varrovox shelf & access-control tags (matching varrovox/epub.py);
		// use <dc:subject> only to derive a single clean genre label.
		meta.Genre = textnorm.PickCleanGenre(subjects)
	}

	resolveHref := func(raw string) string {
		if raw == "" {
			return ""
		}
		unesc, err := url.PathUnescape(raw)
		if err != nil {
			unesc = raw
		}
		joined := path.Clean(path.Join(opfBase, unesc))
		if !isSafeZipHref(joined) {
			return ""
		}
		return joined
	}
	for _, it := range manifest {
		if !strings.HasPrefix(strings.ToLower(it.mediaType), "image/") {
			continue
		}
		if (coverID != "" && it.id == coverID) || hasWord(it.props, "cover-image") {
			if h := resolveHref(it.href); h != "" {
				meta.CoverHref = h
				break
			}
		}
	}
	if meta.CoverHref == "" {
		for _, it := range manifest {
			if !strings.HasPrefix(strings.ToLower(it.mediaType), "image/") {
				continue
			}
			if strings.Contains(strings.ToLower(it.id), "cover") || strings.Contains(strings.ToLower(it.href), "cover") {
				if h := resolveHref(it.href); h != "" {
					meta.CoverHref = h
					break
				}
			}
		}
	}

	manifestByID := make(map[string]manifestItem, len(manifest))
	manifestImages := 0
	for _, it := range manifest {
		if it.id != "" {
			manifestByID[it.id] = it
		}
		if strings.HasPrefix(strings.ToLower(it.mediaType), "image/") {
			manifestImages++
		}
	}
	spineHrefs := make([]string, 0, len(spineIDRefs))
	for _, idref := range spineIDRefs {
		it, ok := manifestByID[idref]
		if !ok || hasWord(it.props, "nav") {
			continue
		}
		if h := resolveHref(it.href); h != "" {
			spineHrefs = append(spineHrefs, h)
		}
	}

	return &opfDetails{
		meta:           meta,
		spineHrefs:     spineHrefs,
		manifestImages: manifestImages,
	}, nil
}

// ParseEPUBMetadata reads only container.xml and the OPF from an EPUB zip (no full extraction).
func ParseEPUBMetadata(epubPath string) (*EPUBMeta, error) {
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return nil, fmt.Errorf("open epub zip: %w", err)
	}
	defer zr.Close()

	containerBytes, err := readZipEntryBounded(zr, "META-INF/container.xml", 1<<20)
	if err != nil {
		return nil, fmt.Errorf("read container.xml: %w", err)
	}
	opfPath := fsutil.ParseContainerOPFPath(containerBytes)
	if opfPath == "" || !isSafeZipHref(opfPath) {
		return nil, fmt.Errorf("invalid OPF path %q", opfPath)
	}
	opfBytes, err := readZipEntryBounded(zr, opfPath, 4<<20)
	if err != nil {
		return nil, fmt.Errorf("read OPF %q: %w", opfPath, err)
	}
	opfBase := path.Dir(opfPath)
	if opfBase == "." {
		opfBase = ""
	}
	meta, err := parseOPFBytes(opfBytes, opfBase)
	if err != nil {
		return nil, err
	}
	if meta.Title == "" {
		meta.Title = strings.TrimSuffix(filepath.Base(epubPath), filepath.Ext(epubPath))
	}
	if meta.Language == "" {
		meta.Language = "en"
	}
	return meta, nil
}

// EnrichFromCalibreOPF reads an adjacent Calibre metadata.opf (when present in a single-EPUB book folder
// and verified to reside inside rootPath without symlink escape).
func EnrichFromCalibreOPF(rootPath, bookDir string, meta *EPUBMeta) {
	opfPath := filepath.Join(bookDir, "metadata.opf")
	if ok, _ := fsutil.IsPathInsideDir(rootPath, opfPath); !ok {
		return
	}
	raw, err := fsutil.ReadFileBounded(opfPath, 4<<20)
	if err != nil || len(raw) == 0 {
		return
	}
	cal, err := parseOPFBytes(raw, "")
	if err != nil || cal == nil {
		return
	}
	epubGraphic := IsGraphicOrComicText(meta.Title) || IsGraphicOrComicText(meta.Author) || IsGraphicOrComicText(meta.Genre)
	if cal.Title != "" {
		meta.Title = cal.Title
	}
	if cal.Author != "" {
		meta.Author = cal.Author
	}
	if cal.Series != "" {
		meta.Series = cal.Series
		meta.SeriesIndex = cal.SeriesIndex
	}
	if cal.Year > 0 && meta.Year == 0 {
		meta.Year = cal.Year
	}
	if cal.ISBN != "" && meta.ISBN == "" {
		meta.ISBN = cal.ISBN
	}
	for _, id := range cal.Identifiers {
		meta.Identifiers = appendUnique(meta.Identifiers, id)
	}
	if cal.Description != "" && len(cal.Description) > len(meta.Description) {
		meta.Description = cal.Description
	}
	if cal.Genre != "" && meta.Genre == "" {
		meta.Genre = cal.Genre
	}
	// If the EPUB's own OPF identified a graphic novel/comic (e.g. dc:creator="Graphic Novel")
	// and Calibre's metadata.opf overwrote author/title with the novel's author/title, keep the
	// graphic-novel signal in Genre so the UI and audiobook matcher do not mistake it for the prose novel.
	if epubGraphic && !IsGraphicOrComicText(meta.Title) && !IsGraphicOrComicText(meta.Author) && !IsGraphicOrComicText(meta.Genre) {
		meta.Genre = "Graphic Novel"
	}
}

// countHTMLBodyWords estimates the number of readable body words in an XHTML/HTML document,
// skipping head/style/script/title blocks, tags, and HTML entities like &nbsp;.
func countHTMLBodyWords(raw []byte) int {
	s := string(raw)
	if idx := strings.Index(strings.ToLower(s), "<body"); idx >= 0 {
		s = s[idx:]
	}
	s = reHTMLHiddenBlocks.ReplaceAllString(s, " ")

	words := 0
	inTag := false
	inWord := false
	for i := 0; i < len(s); {
		b := s[i]
		if inTag {
			if b == '>' {
				inTag = false
			}
			i++
			continue
		}
		if b == '<' {
			inTag = true
			inWord = false
			i++
			continue
		}
		if b == '&' {
			// Skip HTML entities (e.g. &nbsp;, &#160;) so they don't count as words.
			end := i + 1
			limit := i + 14
			if limit > len(s) {
				limit = len(s)
			}
			foundSemi := false
			for end < limit {
				c := s[end]
				if c == ';' {
					foundSemi = true
					end++
					break
				}
				if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '#') {
					break
				}
				end++
			}
			if foundSemi {
				inWord = false
				i = end
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			words++
			inWord = false
		} else if unicode.IsLetter(r) {
			if !inWord {
				words++
				inWord = true
			}
		} else {
			inWord = false
		}
	}
	return words
}

// EPUBMatchProfile summarizes fast bounded inspection of an EPUB archive for cross-library matching:
// graphic-novel/image-only suitability, estimated prose word count, and detected translator credits.
type EPUBMatchProfile struct {
	Unsuitable     bool
	Reason         string
	EstimatedWords int
	Translators    []string
}

// InspectEPUBMatchability performs a fast bounded inspection of an EPUB archive to detect
// graphic-novel/comic editions or image-only EPUBs that cannot be aligned against a prose audiobook.
func InspectEPUBMatchability(epubPath string) (unsuitable bool, reason string) {
	prof := InspectEPUBProfile(epubPath)
	return prof.Unsuitable, prof.Reason
}

// InspectEPUBProfile performs a fast bounded inspection of an EPUB archive to detect
// graphic-novel/image-only editions, estimate total prose word count, and extract translator credits.
func InspectEPUBProfile(epubPath string) EPUBMatchProfile {
	var prof EPUBMatchProfile
	if epubPath == "" {
		return prof
	}
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return prof
	}
	defer zr.Close()

	containerBytes, err := readZipEntryBounded(zr, "META-INF/container.xml", 1<<20)
	if err != nil {
		return prof
	}
	opfPath := fsutil.ParseContainerOPFPath(containerBytes)
	if opfPath == "" || !isSafeZipHref(opfPath) {
		return prof
	}
	opfBytes, err := readZipEntryBounded(zr, opfPath, 4<<20)
	if err != nil {
		return prof
	}
	opfBase := path.Dir(opfPath)
	if opfBase == "." {
		opfBase = ""
	}
	det, err := parseOPFDetails(opfBytes, opfBase)
	if err != nil || det == nil || det.meta == nil {
		return prof
	}
	for _, tr := range det.meta.Translators {
		prof.Translators = appendUnique(prof.Translators, tr)
	}
	for _, fld := range []string{det.meta.Title, det.meta.Author, det.meta.Description} {
		for _, tr := range ExtractTranslatorNames(fld) {
			prof.Translators = appendUnique(prof.Translators, tr)
		}
	}
	if IsGraphicOrComicText(det.meta.Title) || IsGraphicOrComicText(det.meta.Author) || IsGraphicOrComicText(det.meta.Genre) {
		prof.Unsuitable = true
		prof.Reason = "Graphic Novel/Comic"
		return prof
	}

	zipByName := make(map[string]*zip.File, len(zr.File))
	zipImages := 0
	var fallbackHTML []string
	for _, f := range zr.File {
		clean := path.Clean(strings.TrimPrefix(f.Name, "/"))
		zipByName[clean] = f
		ext := strings.ToLower(path.Ext(clean))
		switch ext {
		case ".jpg", ".jpeg", ".png", ".webp", ".gif":
			zipImages++
		case ".xhtml", ".html", ".htm":
			base := strings.ToLower(path.Base(clean))
			if base != "nav.xhtml" && base != "toc.xhtml" && base != "toc.html" {
				fallbackHTML = append(fallbackHTML, clean)
			}
		}
	}
	imgCount := det.manifestImages
	if zipImages > imgCount {
		imgCount = zipImages
	}

	candidates := det.spineHrefs
	if len(candidates) == 0 {
		candidates = fallbackHTML
	}
	if len(candidates) == 0 {
		if imgCount >= 3 {
			prof.Unsuitable = true
			prof.Reason = "Image-only EPUB"
		}
		return prof
	}

	var totalSpineBytes uint64
	for _, href := range candidates {
		if zf := zipByName[path.Clean(strings.TrimPrefix(href, "/"))]; zf != nil {
			totalSpineBytes += zf.UncompressedSize64
		}
	}

	// Sample up to 40 spine documents (first 10 + 30 evenly spaced across the rest) so illustrated
	// novels, long classics, and 200-page manga all stay bounded and fast.
	var sampled []string
	const maxDocs = 40
	if len(candidates) <= maxDocs {
		sampled = candidates
	} else {
		sampled = make([]string, 0, maxDocs)
		sampled = append(sampled, candidates[:10]...)
		rest := candidates[10:]
		for i := 0; i < maxDocs-10; i++ {
			idx := i * len(rest) / (maxDocs - 10)
			sampled = append(sampled, rest[idx])
		}
	}

	const maxBytesPerDoc = 128 << 10
	const maxTotalBytes = 2 << 20
	const minProseWords = 40
	totalRead := 0
	totalWords := 0
	sparseDocs := 0
	docsRead := 0
	truncated := len(sampled) < len(candidates)

	for idx, href := range sampled {
		if totalRead >= maxTotalBytes {
			truncated = true
			break
		}
		zf := zipByName[path.Clean(strings.TrimPrefix(href, "/"))]
		if zf == nil {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			continue
		}
		limit := maxBytesPerDoc
		if rem := maxTotalBytes - totalRead; rem < limit {
			limit = rem
		}
		raw, _ := io.ReadAll(io.LimitReader(rc, int64(limit)))
		_ = rc.Close()
		if uint64(len(raw)) < zf.UncompressedSize64 {
			truncated = true
		}
		totalRead += len(raw)
		docsRead++
		w := countHTMLBodyWords(raw)
		totalWords += w
		if w < 15 {
			sparseDocs++
		}
		// Inspect early front-matter documents for explicit "Translated by ..." credits when OPF omitted them.
		if idx < 5 && len(prof.Translators) == 0 && len(raw) > 0 {
			snippet := raw
			if len(snippet) > 12<<10 {
				snippet = snippet[:12<<10]
			}
			plain := reHTMLTags.ReplaceAllString(reHTMLHiddenBlocks.ReplaceAllString(string(snippet), " "), " ")
			for _, tr := range ExtractTranslatorNames(plain) {
				prof.Translators = appendUnique(prof.Translators, tr)
			}
		}
	}

	estWords := totalWords
	if truncated && totalRead > 0 && totalSpineBytes > uint64(totalRead) {
		estWords = int(math.Round(float64(totalWords) * float64(totalSpineBytes) / float64(totalRead)))
	}
	prof.EstimatedWords = estWords

	if imgCount >= 3 && totalWords < minProseWords {
		prof.Unsuitable = true
		prof.Reason = "Image-only EPUB"
		return prof
	}
	// Catch heavily illustrated/scanned books (like comic/picture editions with only a handful of trailing text pages).
	if imgCount >= 10 && docsRead >= 5 && sparseDocs*4 >= docsRead*3 && estWords < 2000 {
		prof.Unsuitable = true
		prof.Reason = "Illustrated/Image-only EPUB"
		return prof
	}
	return prof
}

func coverCacheShortKey(baseFP, sidecarPath string) string {
	key := baseFP
	if sidecarPath != "" {
		if st, err := os.Stat(sidecarPath); err == nil {
			h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", baseFP, sidecarPath, st.Size(), st.ModTime().UnixNano())))
			key = hex.EncodeToString(h[:])
		}
	}
	if len(key) > 32 {
		return key[:32]
	}
	return key
}

func existingCachedCoverToken(coversDir, shortFP string) string {
	for _, ext := range []string{".jpg", ".webp"} {
		if st, err := os.Stat(filepath.Join(coversDir, shortFP+ext)); err == nil && st.Size() > 0 {
			return model.CacheCoverPrefix + shortFP + ext
		}
	}
	return ""
}

func findSidecarCoverFile(rootPath, sidecarDir string) string {
	if sidecarDir == "" {
		return ""
	}
	for _, cand := range fsutil.SidecarCoverNames {
		p := filepath.Join(sidecarDir, cand)
		if ok, _ := fsutil.IsPathInsideDir(rootPath, p); ok {
			return p
		}
	}
	return ""
}

func cacheCoverImage(cacheDir, rootPath, fingerprint, sidecarFile string, loadFallback func() []byte) string {
	if cacheDir == "" || fingerprint == "" {
		return ""
	}
	if sidecarFile != "" && rootPath != "" {
		if ok, _ := fsutil.IsPathInsideDir(rootPath, sidecarFile); !ok {
			sidecarFile = ""
		}
	}
	coversDir := filepath.Join(cacheDir, "covers")
	shortFP := coverCacheShortKey(fingerprint, sidecarFile)
	if tok := existingCachedCoverToken(coversDir, shortFP); tok != "" {
		return tok
	}

	var imgBytes []byte
	if sidecarFile != "" {
		if b, err := fsutil.ReadFileBounded(sidecarFile, 16<<20); err == nil && len(b) > 0 {
			imgBytes = b
		}
	}
	if len(imgBytes) == 0 && loadFallback != nil {
		if b := loadFallback(); len(b) > 0 && len(b) <= 16<<20 {
			imgBytes = b
		}
	}
	if len(imgBytes) == 0 {
		return ""
	}
	return writeCoverThumbnail(coversDir, shortFP, imgBytes)
}

// CacheEPUBCover extracts/copies and downscales a cover thumbnail to <cacheDir>/covers/<key>.jpg
// and returns the virtual CoverPath token "@cache/covers/<key>.jpg" (or "" if no cover found).
func CacheEPUBCover(cacheDir, rootPath, fingerprint, epubPath, coverZipHref, sidecarDir string) string {
	sidecarFile := findSidecarCoverFile(rootPath, sidecarDir)
	return cacheCoverImage(cacheDir, rootPath, fingerprint, sidecarFile, func() []byte {
		if coverZipHref == "" {
			return nil
		}
		zr, err := zip.OpenReader(epubPath)
		if err != nil {
			return nil
		}
		defer zr.Close()
		b, err := readZipEntryBounded(zr, coverZipHref, 16<<20)
		if err != nil {
			return nil
		}
		return b
	})
}

func isValidWebP(b []byte) bool {
	return len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}

const (
	maxCoverDimension = 16384
	maxCoverPixels    = 40_000_000
)

func writeCoverThumbnail(coversDir, shortFP string, rawBytes []byte) string {
	if err := os.MkdirAll(coversDir, 0o755); err != nil {
		return ""
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(rawBytes)); err == nil {
		if cfg.Width <= 0 || cfg.Height <= 0 ||
			cfg.Width > maxCoverDimension || cfg.Height > maxCoverDimension ||
			int64(cfg.Width)*int64(cfg.Height) > maxCoverPixels {
			return ""
		}
		if img, _, err := image.Decode(bytes.NewReader(rawBytes)); err == nil {
			resized := downscaleMaxWidth(img, 600)
			var out bytes.Buffer
			if err := jpeg.Encode(&out, resized, &jpeg.Options{Quality: 82}); err == nil && out.Len() > 0 {
				dst := filepath.Join(coversDir, shortFP+".jpg")
				if err := fsutil.AtomicWriteFile(dst, out.Bytes()); err == nil {
					return model.CacheCoverPrefix + shortFP + ".jpg"
				}
			}
		}
		return ""
	}
	// Never write arbitrary unvalidated bytes (prevents symlinked non-image file exfiltration):
	// only allow verified WebP magic bytes as a passthrough fallback.
	if isValidWebP(rawBytes) {
		dst := filepath.Join(coversDir, shortFP+".webp")
		if err := fsutil.AtomicWriteFile(dst, rawBytes); err == nil {
			return model.CacheCoverPrefix + shortFP + ".webp"
		}
	}
	return ""
}

func downscaleMaxWidth(src image.Image, maxW int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxW || w <= 0 || h <= 0 {
		return src
	}
	newW := maxW
	newH := int(float64(h) * float64(newW) / float64(w))
	if newH < 1 {
		newH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	// Fast bilinear-ish box/nearest sampling with zero external deps
	for y := 0; y < newH; y++ {
		sy := b.Min.Y + (y*h)/newH
		for x := 0; x < newW; x++ {
			sx := b.Min.X + (x*w)/newW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	// Ensure opaque background for transparent PNGs converted to JPEG
	bg := image.NewRGBA(dst.Bounds())
	draw.Draw(bg, bg.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(bg, bg.Bounds(), dst, image.Point{}, draw.Over)
	return bg
}

func hasWord(list, word string) bool {
	for _, w := range strings.Fields(list) {
		if w == word {
			return true
		}
	}
	return false
}

func appendUnique(items []string, val string) []string {
	for _, x := range items {
		if x == val {
			return items
		}
	}
	return append(items, val)
}
