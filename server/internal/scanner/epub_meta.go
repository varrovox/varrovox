package scanner

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"html"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type EPUBMeta struct {
	Title       string
	Author      string
	Series      string
	SeriesIndex float64
	Year        int
	Genre       string
	Language    string
	ISBN        string
	Identifiers []string
	Description string
	Tags        []string
	CoverHref   string // zip-relative path inside EPUB
	CoverBytes  []byte // raw embedded cover image bytes (e.g. MOBI/AZW3/FB2)
}

var (
	isbn13Re     = regexp.MustCompile(`(?:^|[^0-9])(97[89][0-9]{10})(?:[^0-9]|$)`)
	isbn10Re     = regexp.MustCompile(`(?:^|[^0-9])([0-9]{9}[0-9Xx])(?:[^0-9]|$)`)
	year4Re      = regexp.MustCompile(`\b((?:1[0-9]|20)[0-9]{2})\b`)
	htmlTagRe    = regexp.MustCompile(`<[^>]+>`)
	multiSpaceRe = regexp.MustCompile(`\s+`)
	slugNonAlnum = regexp.MustCompile(`[^a-z0-9]+`)
	xmlVer11Re   = regexp.MustCompile(`(?i)\bversion\s*=\s*["']1\.1["']`)
	xmlEncAttrRe = regexp.MustCompile(`(?i)\bencoding\s*=\s*["'][^"']+["']`)
	bisacCodeRe  = regexp.MustCompile(`(?i)^[a-z]{3}\d{6}$`)
	dateOnlyRe   = regexp.MustCompile(`^[\d\s\-–—./c,]+$`)
)

var junkGenres = map[string]bool{
	"ebook": true, "ebooks": true, "internet ebook": true, "amazon.com": true,
	"general": true, "book": true, "books": true, "collection": true,
	"audiobooks on cassette": true, "audiobook": true, "fiction": false,
}

func pickCleanGenre(subjects []string) string {
	for _, raw := range subjects {
		s := cleanWhitespace(raw)
		if s == "" {
			continue
		}
		// Strip Library-of-Congress subheadings like "Historical fiction -- England" or "Fantasy; American"
		for _, sep := range []string{" -- ", ";", " / "} {
			if idx := strings.Index(s, sep); idx >= 3 {
				s = strings.TrimSpace(s[:idx])
			}
		}
		low := strings.ToLower(s)
		if len(s) < 3 || len(s) > 40 || bisacCodeRe.MatchString(s) || dateOnlyRe.MatchString(s) || junkGenres[low] {
			continue
		}
		return s
	}
	return ""
}

var cp1252Extra = [32]rune{
	0x20AC, 0xFFFD, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0xFFFD, 0x017D, 0xFFFD,
	0xFFFD, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0xFFFD, 0x017E, 0x0178,
}

type singleByteUTF8Reader struct {
	src     io.Reader
	mapByte func(byte) rune
	inBuf   [1024]byte
	outBuf  []byte
}

func (r *singleByteUTF8Reader) Read(p []byte) (int, error) {
	if len(r.outBuf) == 0 {
		n, err := r.src.Read(r.inBuf[:])
		if n > 0 {
			r.outBuf = r.outBuf[:0]
			var enc [utf8.UTFMax]byte
			for i := 0; i < n; i++ {
				rn := r.mapByte(r.inBuf[i])
				w := utf8.EncodeRune(enc[:], rn)
				r.outBuf = append(r.outBuf, enc[:w]...)
			}
		}
		if len(r.outBuf) == 0 {
			return 0, err
		}
	}
	copied := copy(p, r.outBuf)
	r.outBuf = r.outBuf[copied:]
	return copied, nil
}

func decodeUTF16Bytes(raw []byte, littleEndian bool) []byte {
	if len(raw)%2 == 1 {
		raw = raw[:len(raw)-1]
	}
	u16 := make([]uint16, len(raw)/2)
	for i := 0; i < len(u16); i++ {
		if littleEndian {
			u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
		} else {
			u16[i] = uint16(raw[2*i])<<8 | uint16(raw[2*i+1])
		}
	}
	return []byte(string(utf16.Decode(u16)))
}

func xmlCharsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "us-ascii", "ascii", "ansi_x3.4-1968":
		return input, nil
	case "iso-8859-1", "iso8859-1", "iso_8859-1", "latin1", "latin-1", "l1":
		// Many older EPUBs declare iso-8859-1 while containing Windows-1252 smart quotes in 0x80..0x9F.
		return &singleByteUTF8Reader{
			src: input,
			mapByte: func(b byte) rune {
				if b >= 0x80 && b <= 0x9F {
					if rn := cp1252Extra[b-0x80]; rn != 0xFFFD {
						return rn
					}
				}
				return rune(b)
			},
		}, nil
	case "windows-1252", "cp1252", "win-1252", "x-cp1252":
		return &singleByteUTF8Reader{
			src: input,
			mapByte: func(b byte) rune {
				if b >= 0x80 && b <= 0x9F {
					return cp1252Extra[b-0x80]
				}
				return rune(b)
			},
		}, nil
	case "iso-8859-15", "iso8859-15", "latin9", "latin-9":
		return &singleByteUTF8Reader{
			src: input,
			mapByte: func(b byte) rune {
				switch b {
				case 0xA4:
					return 0x20AC
				case 0xA6:
					return 0x0160
				case 0xA8:
					return 0x0161
				case 0xB4:
					return 0x017D
				case 0xB8:
					return 0x017E
				case 0xBC:
					return 0x0152
				case 0xBD:
					return 0x0153
				case 0xBE:
					return 0x0178
				default:
					return rune(b)
				}
			},
		}, nil
	case "utf-16", "utf-16le", "utf-16be":
		data, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		le := strings.ToLower(strings.TrimSpace(charset)) != "utf-16be"
		if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
			le = false
			data = data[2:]
		} else if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
			le = true
			data = data[2:]
		}
		return bytes.NewReader(decodeUTF16Bytes(data, le)), nil
	default:
		// Fallback to Latin-1/CP1252 so unusual legacy encodings still parse metadata safely.
		return &singleByteUTF8Reader{
			src: input,
			mapByte: func(b byte) rune {
				if b >= 0x80 && b <= 0x9F {
					if rn := cp1252Extra[b-0x80]; rn != 0xFFFD {
						return rn
					}
				}
				return rune(b)
			},
		}, nil
	}
}

func normalizeXMLProlog(raw []byte) []byte {
	// Convert UTF-16 with BOM upfront and strip encoding attribute so xml.Decoder reads UTF-8.
	convertedUTF16 := false
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		raw = decodeUTF16Bytes(raw[2:], true)
		convertedUTF16 = true
	} else if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		raw = decodeUTF16Bytes(raw[2:], false)
		convertedUTF16 = true
	} else {
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	}
	trimmed := bytes.TrimLeft(raw, " \t\r\n")
	if !bytes.HasPrefix(trimmed, []byte("<?xml")) {
		return raw
	}
	limit := len(trimmed)
	if limit > 256 {
		limit = 256
	}
	endIdx := bytes.Index(trimmed[:limit], []byte("?>"))
	if endIdx < 0 {
		return raw
	}
	decl := trimmed[:endIdx+2]
	rest := trimmed[endIdx+2:]
	fixedDecl := xmlVer11Re.ReplaceAll(decl, []byte(`version="1.0"`))
	if convertedUTF16 {
		fixedDecl = xmlEncAttrRe.ReplaceAll(fixedDecl, []byte(`encoding="utf-8"`))
	}
	if bytes.Equal(fixedDecl, decl) && len(trimmed) == len(raw) {
		return raw
	}
	out := make([]byte, 0, len(fixedDecl)+len(rest))
	out = append(out, fixedDecl...)
	out = append(out, rest...)
	return out
}

func newLenientXMLDecoder(raw []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(normalizeXMLProlog(raw)))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = xmlCharsetReader
	return dec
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

// FastFingerprintFile hashes file size + first 64 KB + last 64 KB so gigabyte media files
// fingerprint in milliseconds while reliably identifying moved/renamed files.
func FastFingerprintFile(filePath string) (string, int64, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, 0, err
	}
	size := st.Size()
	mtimeNS := st.ModTime().UnixNano()

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v1:%d:", size)
	const sampleBytes = 64 * 1024
	if size <= sampleBytes*2 {
		if _, err := io.Copy(h, f); err != nil {
			return "", 0, 0, err
		}
		return hex.EncodeToString(h.Sum(nil)), size, mtimeNS, nil
	}
	buf := make([]byte, sampleBytes)
	if n, err := io.ReadFull(f, buf); err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", 0, 0, err
	} else {
		_, _ = h.Write(buf[:n])
	}
	if _, err := f.Seek(size-sampleBytes, io.SeekStart); err != nil {
		return "", 0, 0, err
	}
	if n, err := io.ReadFull(f, buf); err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", 0, 0, err
	} else {
		_, _ = h.Write(buf[:n])
	}
	return hex.EncodeToString(h.Sum(nil)), size, mtimeNS, nil
}

// FastFingerprintFiles builds a stable directory/multi-file fingerprint based on ordered
// track basenames and their individual file fingerprints (location-independent so moves match).
func FastFingerprintFiles(paths []string) (string, int64, int64, error) {
	h := sha256.New()
	_, _ = fmt.Fprint(h, "tracks-v1:")
	var totalSize int64
	var maxMtime int64
	for _, p := range paths {
		fp, sz, mt, err := FastFingerprintFile(p)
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

func parseContainerOPFPath(containerXML []byte) string {
	dec := newLenientXMLDecoder(containerXML)
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "rootfile" {
			continue
		}
		var fullPath, mediaType string
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "full-path":
				fullPath = strings.TrimSpace(a.Value)
			case "media-type":
				mediaType = strings.TrimSpace(a.Value)
			}
		}
		if fullPath != "" && (mediaType == "" || mediaType == "application/oebps-package+xml") {
			return fullPath
		}
	}
}

func parseOPFBytes(opfBytes []byte, opfBase string) (*EPUBMeta, error) {
	dec := newLenientXMLDecoder(opfBytes)
	meta := &EPUBMeta{}
	var coverID string
	var subjects []string
	var inMetadata, inManifest bool
	var currentTag string
	var currentMetaProp string
	var textBuf strings.Builder

	type manifestItem struct {
		id        string
		href      string
		mediaType string
		props     string
	}
	var manifest []manifestItem

	flushText := func(local string, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		switch local {
		case "title":
			if meta.Title == "" {
				meta.Title = cleanWhitespace(val)
			}
		case "creator":
			if meta.Author == "" {
				meta.Author = cleanWhitespace(val)
			}
		case "language":
			if meta.Language == "" {
				meta.Language = cleanWhitespace(val)
			}
		case "date":
			if meta.Year == 0 {
				if m := year4Re.FindStringSubmatch(val); len(m) == 2 {
					if y, err := strconv.Atoi(m[1]); err == nil && y >= 1000 && y <= 2100 {
						meta.Year = y
					}
				}
			}
		case "description":
			if meta.Description == "" {
				meta.Description = stripHTMLToText(val)
			}
		case "subject":
			s := cleanWhitespace(val)
			if s != "" {
				subjects = append(subjects, s)
			}
		case "identifier":
			meta.Identifiers = appendUnique(meta.Identifiers, val)
		case "meta":
			switch currentMetaProp {
			case "belongs-to-collection":
				if meta.Series == "" {
					meta.Series = cleanWhitespace(val)
				}
			case "group-position":
				if meta.SeriesIndex == 0 {
					if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && f > 0 {
						meta.SeriesIndex = f
					}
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
			return meta, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			loc := strings.ToLower(t.Name.Local)
			switch loc {
			case "metadata":
				inMetadata = true
			case "manifest":
				inManifest = true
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
					var nameAttr, contentAttr, propAttr string
					for _, a := range t.Attr {
						switch a.Name.Local {
						case "name":
							nameAttr = strings.TrimSpace(a.Value)
						case "content":
							contentAttr = strings.TrimSpace(a.Value)
						case "property":
							propAttr = strings.TrimSpace(a.Value)
						}
					}
					switch strings.ToLower(nameAttr) {
					case "cover":
						if contentAttr != "" {
							coverID = contentAttr
						}
					case "calibre:series":
						if contentAttr != "" {
							meta.Series = cleanWhitespace(contentAttr)
						}
					case "calibre:series_index":
						if contentAttr != "" {
							if f, err := strconv.ParseFloat(contentAttr, 64); err == nil && f > 0 {
								meta.SeriesIndex = f
							}
						}
					}
					if propAttr != "" {
						currentTag = "meta"
						currentMetaProp = strings.ToLower(propAttr)
						textBuf.Reset()
					}
				}
			default:
				if inMetadata {
					switch loc {
					case "title", "creator", "language", "date", "description", "subject", "identifier":
						currentTag = loc
						currentMetaProp = ""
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
			}
			if currentTag != "" && loc == currentTag {
				flushText(currentTag, textBuf.String())
				currentTag = ""
				currentMetaProp = ""
				textBuf.Reset()
			}
		}
	}

	meta.ISBN = extractISBN(meta.Identifiers)
	if len(subjects) > 0 {
		// Keep books.tags reserved for curated Varrovox shelf & access-control tags (matching varrovox/epub.py);
		// use <dc:subject> only to derive a single clean genre label.
		meta.Genre = pickCleanGenre(subjects)
	}

	// Resolve cover href from manifest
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

	return meta, nil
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
	opfPath := parseContainerOPFPath(containerBytes)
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

// IsPathInsideDir resolves symlinks on both rootDir and targetPath and verifies targetPath
// is a regular file strictly inside rootDir.
func IsPathInsideDir(rootDir, targetPath string) (bool, error) {
	if strings.TrimSpace(rootDir) == "" || strings.TrimSpace(targetPath) == "" {
		return false, nil
	}
	rootRes, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return false, err
	}
	targetRes, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(targetRes)
	if err != nil || !st.Mode().IsRegular() {
		return false, err
	}
	rel, err := filepath.Rel(rootRes, targetRes)
	if err != nil {
		return false, err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false, nil
	}
	return true, nil
}

// EnrichFromCalibreOPF reads an adjacent Calibre metadata.opf (when present in a single-EPUB book folder
// and verified to reside inside rootPath without symlink escape).
func EnrichFromCalibreOPF(rootPath, bookDir string, meta *EPUBMeta) {
	opfPath := filepath.Join(bookDir, "metadata.opf")
	if ok, _ := IsPathInsideDir(rootPath, opfPath); !ok {
		return
	}
	raw, err := os.ReadFile(opfPath)
	if err != nil || len(raw) == 0 || len(raw) > 4<<20 {
		return
	}
	cal, err := parseOPFBytes(raw, "")
	if err != nil || cal == nil {
		return
	}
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
			return "@cache/covers/" + shortFP + ext
		}
	}
	return ""
}

// CacheEPUBCover extracts/copies and downscales a cover thumbnail to <cacheDir>/covers/<key>.jpg
// and returns the virtual CoverPath token "@cache/covers/<key>.jpg" (or "" if no cover found).
func CacheEPUBCover(cacheDir, rootPath, fingerprint, epubPath, coverZipHref, sidecarDir string) string {
	if cacheDir == "" || fingerprint == "" {
		return ""
	}
	coversDir := filepath.Join(cacheDir, "covers")
	sidecarFile := ""
	if sidecarDir != "" {
		for _, cand := range []string{"cover.jpg", "cover.jpeg", "cover.png", "cover.webp"} {
			p := filepath.Join(sidecarDir, cand)
			if ok, _ := IsPathInsideDir(rootPath, p); ok {
				sidecarFile = p
				break
			}
		}
	}
	shortFP := coverCacheShortKey(fingerprint, sidecarFile)
	if tok := existingCachedCoverToken(coversDir, shortFP); tok != "" {
		return tok
	}

	var imgBytes []byte
	var rawExt string
	if sidecarFile != "" {
		if b, err := os.ReadFile(sidecarFile); err == nil && len(b) > 0 && len(b) <= 16<<20 {
			imgBytes = b
			rawExt = strings.ToLower(filepath.Ext(sidecarFile))
		}
	}
	if len(imgBytes) == 0 && coverZipHref != "" {
		if zr, err := zip.OpenReader(epubPath); err == nil {
			if b, err := readZipEntryBounded(zr, coverZipHref, 16<<20); err == nil && len(b) > 0 {
				imgBytes = b
				rawExt = strings.ToLower(path.Ext(coverZipHref))
			}
			_ = zr.Close()
		}
	}
	if len(imgBytes) == 0 {
		return ""
	}
	return writeCoverThumbnail(coversDir, shortFP, imgBytes, rawExt)
}

func isValidWebP(b []byte) bool {
	return len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}

func writeCoverThumbnail(coversDir, shortFP string, rawBytes []byte, _ string) string {
	if err := os.MkdirAll(coversDir, 0o755); err != nil {
		return ""
	}
	// Try standard JPEG/PNG decode & downscale to max 600px wide JPEG.
	if img, _, err := image.Decode(bytes.NewReader(rawBytes)); err == nil {
		resized := downscaleMaxWidth(img, 600)
		var out bytes.Buffer
		if err := jpeg.Encode(&out, resized, &jpeg.Options{Quality: 82}); err == nil && out.Len() > 0 {
			dst := filepath.Join(coversDir, shortFP+".jpg")
			if err := atomicWriteBytes(dst, out.Bytes()); err == nil {
				return "@cache/covers/" + shortFP + ".jpg"
			}
		}
		return ""
	}
	// Never write arbitrary unvalidated bytes (prevents symlinked non-image file exfiltration):
	// only allow verified WebP magic bytes as a passthrough fallback.
	if isValidWebP(rawBytes) {
		dst := filepath.Join(coversDir, shortFP+".webp")
		if err := atomicWriteBytes(dst, rawBytes); err == nil {
			return "@cache/covers/" + shortFP + ".webp"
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

func atomicWriteBytes(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".varrovox-cover-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func extractISBN(identifiers []string) string {
	isbn10 := ""
	for _, raw := range identifiers {
		cleaned := strings.NewReplacer("-", "", " ", "").Replace(raw)
		if m := isbn13Re.FindStringSubmatch(cleaned); len(m) == 2 {
			return m[1]
		}
		if isbn10 == "" && (strings.Contains(strings.ToLower(raw), "isbn") || len(cleaned) == 10) {
			if m := isbn10Re.FindStringSubmatch(cleaned); len(m) == 2 {
				isbn10 = strings.ToUpper(m[1])
			}
		}
	}
	return isbn10
}

func stripHTMLToText(raw string) string {
	s := html.UnescapeString(raw)
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return cleanWhitespace(s)
}

func cleanWhitespace(s string) string {
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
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
