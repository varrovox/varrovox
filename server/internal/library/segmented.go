package library

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	maxEPUBInlineBootstrapBytes = 512 << 10 // 512 KiB max per inlined XML bootstrap file
	maxEPUBEntryReadBytes       = 64 << 20  // 64 MiB cap per single entry read
)

// ErrInvalidEPUBPath reports an invalid or traversal-attempting EPUB internal entry path.
var ErrInvalidEPUBPath = errors.New("invalid epub entry path")

// EPUBManifest describes the entry sizes and small bootstrap XML documents inside a book's
// segmented.epub so foliate-js can initialize in 0 extra round-trips and fetch chapters/images lazily.
type EPUBManifest struct {
	Version string            `json:"version"`
	Sizes   map[string]uint64 `json:"sizes"`
	Inline  map[string]string `json:"inline"`
}

// EnsureSegmentedEPUB builds (or returns cached) an audio-free EPUB containing original assets
// plus Milestone 1's pre-segmented `xhtml/` spine files (`<span id="pXXX-sYYYY">`) so `foliate-js`
// can render authentic publisher layout while streaming `.m4a` chapter audio independently.
func (s *Service) EnsureSegmentedEPUB(slug string) (string, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return "", err
	}
	origPath, origErr := s.ResolveOriginalEPUB(slug)
	xhtmlDir := filepath.Join(dir, "xhtml")
	segJSON := filepath.Join(dir, "segments.json")
	if origErr != nil || !fileExists(origPath) || !fileExists(segJSON) {
		return "", fmt.Errorf("book %q does not have segmented XHTML (re-extract with varrovox extract)", slug)
	}

	// Collect all pre-segmented XHTML files keyed by their zip-relative POSIX path,
	// tracking the newest mtime so edits inside xhtml/ invalidate the cached segmented.epub.
	replacements := map[string]string{}
	newestXHTML := int64(0)
	_ = filepath.WalkDir(xhtmlDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(xhtmlDir, p)
		if err != nil {
			return nil
		}
		replacements[filepath.ToSlash(rel)] = p
		if info, err := d.Info(); err == nil {
			if mt := info.ModTime().UnixNano(); mt > newestXHTML {
				newestXHTML = mt
			}
		}
		return nil
	})

	outPath := filepath.Join(dir, "out", "segmented.epub")
	if outSt, err := os.Stat(outPath); err == nil {
		origSt, err1 := os.Stat(origPath)
		segSt, err2 := os.Stat(segJSON)
		outMT := outSt.ModTime()
		if err1 == nil && err2 == nil &&
			!outMT.Before(origSt.ModTime()) &&
			!outMT.Before(segSt.ModTime()) &&
			(newestXHTML == 0 || outMT.UnixNano() >= newestXHTML) {
			return outPath, nil
		}
	}

	srcZip, err := zip.OpenReader(origPath)
	if err != nil {
		return "", fmt.Errorf("open original.epub: %w", err)
	}
	defer srcZip.Close()

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(outPath), ".segmented-*.epub")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	zw := zip.NewWriter(tmp)

	// 1. mimetype MUST be first and uncompressed per OCF spec
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, err := zw.CreateHeader(mh)
	if err != nil {
		zw.Close()
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if _, err := mw.Write([]byte("application/epub+zip")); err != nil {
		zw.Close()
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}

	// 2. Copy remaining entries, substituting pre-segmented XHTML where present
	for _, f := range srcZip.File {
		if f.Name == "mimetype" || strings.HasSuffix(f.Name, "/") {
			continue
		}
		hdr := &zip.FileHeader{
			Name:   f.Name,
			Method: zip.Deflate,
		}
		if f.Method == zip.Store {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			zw.Close()
			tmp.Close()
			os.Remove(tmpName)
			return "", err
		}
		if replPath, ok := replacements[f.Name]; ok {
			raw, err := os.ReadFile(replPath)
			if err != nil {
				zw.Close()
				tmp.Close()
				os.Remove(tmpName)
				return "", err
			}
			if _, err := w.Write(raw); err != nil {
				zw.Close()
				tmp.Close()
				os.Remove(tmpName)
				return "", err
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			zw.Close()
			tmp.Close()
			os.Remove(tmpName)
			return "", err
		}
		_, copyErr := io.Copy(w, rc)
		rc.Close()
		if copyErr != nil {
			zw.Close()
			tmp.Close()
			os.Remove(tmpName)
			return "", copyErr
		}
	}

	if err := zw.Close(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	return outPath, nil
}

func validateEPUBEntryPath(entryPath string) error {
	if entryPath == "" || strings.ContainsRune(entryPath, '\x00') ||
		strings.HasPrefix(entryPath, "/") || strings.Contains(entryPath, "\\") {
		return ErrInvalidEPUBPath
	}
	for _, seg := range strings.Split(entryPath, "/") {
		if seg == ".." {
			return ErrInvalidEPUBPath
		}
	}
	return nil
}

func epubFileVersion(epubPath string) (string, error) {
	st, err := os.Stat(epubPath)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x-%x", st.ModTime().UnixNano(), st.Size()), nil
}

func readZipFileLimited(f *zip.File, maxBytes int64) ([]byte, bool, error) {
	if f.UncompressedSize64 > uint64(maxBytes) {
		return nil, false, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, false, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, false, nil
	}
	return data, true, nil
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func decodeUTF16Bytes(raw []byte, littleEndian bool) string {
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
	return string(utf16.Decode(u16))
}

// decodeInlineEPUBText decodes a bootstrap XML entry into a BOM-free UTF-8 string matching
// WHATWG TextDecoder / Blob.text() semantics. Preserving a raw UTF-8 BOM in manifest.inline
// JSON causes WebKit's DOMParser (Safari / iOS) to reject <?xml ...?> with
// "XML declaration allowed only at the start of the document".
func decodeInlineEPUBText(raw []byte) (string, bool) {
	var s string
	switch {
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		s = decodeUTF16Bytes(raw[2:], true)
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		s = decodeUTF16Bytes(raw[2:], false)
	default:
		raw = bytes.TrimPrefix(raw, utf8BOM)
		if !utf8.Valid(raw) {
			return "", false
		}
		s = string(raw)
	}
	s = strings.TrimLeft(s, "\uFEFF")
	if trimmed := strings.TrimLeft(s, " \t\r\n"); strings.HasPrefix(trimmed, "<?xml") {
		s = trimmed
	}
	return s, true
}

func newUTF8XMLDecoder(raw []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		return input, nil
	}
	return dec
}

func parseContainerOPFPath(containerXML []byte) string {
	dec := newUTF8XMLDecoder(containerXML)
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
		for _, attr := range se.Attr {
			switch attr.Name.Local {
			case "full-path":
				fullPath = strings.TrimSpace(attr.Value)
			case "media-type":
				mediaType = strings.TrimSpace(attr.Value)
			}
		}
		if fullPath != "" && (mediaType == "" || mediaType == "application/oebps-package+xml") {
			return fullPath
		}
	}
}

func resolveOPFHref(opfPath, href string) (rawResolved, unescapedResolved string) {
	href = strings.TrimSpace(href)
	if href == "" {
		return "", ""
	}
	if i := strings.IndexByte(href, '#'); i >= 0 {
		href = href[:i]
	}
	baseDir := path.Dir(opfPath)
	joinClean := func(h string) string {
		if baseDir == "." || baseDir == "" {
			return strings.TrimPrefix(path.Clean(h), "/")
		}
		return strings.TrimPrefix(path.Clean(baseDir+"/"+h), "/")
	}
	rawResolved = joinClean(href)
	if unesc, err := url.PathUnescape(href); err == nil && unesc != href {
		unescapedResolved = joinClean(unesc)
	} else {
		unescapedResolved = rawResolved
	}
	return rawResolved, unescapedResolved
}

func parseOPFBootstrapHrefs(opfPath string, opfXML []byte) []string {
	type manifestItem struct {
		id         string
		href       string
		mediaType  string
		properties string
	}
	var items []manifestItem
	var spineTocID string

	dec := newUTF8XMLDecoder(opfXML)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "item":
			var it manifestItem
			for _, attr := range se.Attr {
				switch attr.Name.Local {
				case "id":
					it.id = attr.Value
				case "href":
					it.href = attr.Value
				case "media-type":
					it.mediaType = attr.Value
				case "properties":
					it.properties = attr.Value
				}
			}
			if it.href != "" {
				items = append(items, it)
			}
		case "spine":
			for _, attr := range se.Attr {
				if attr.Name.Local == "toc" {
					spineTocID = attr.Value
				}
			}
		}
	}

	seen := map[string]bool{}
	var out []string
	addHref := func(href string) {
		r1, r2 := resolveOPFHref(opfPath, href)
		for _, candidate := range []string{r2, r1} {
			if candidate != "" && !seen[candidate] {
				seen[candidate] = true
				out = append(out, candidate)
			}
		}
	}
	for _, it := range items {
		for _, prop := range strings.Fields(it.properties) {
			if prop == "nav" {
				addHref(it.href)
				break
			}
		}
		if (spineTocID != "" && it.id == spineTocID) || it.mediaType == "application/x-dtbncx+xml" {
			addHref(it.href)
		}
	}
	return out
}

// BuildEPUBManifest returns entry sizes and small bootstrap XML files from a book's segmented.epub.
func (s *Service) BuildEPUBManifest(slug string) (*EPUBManifest, error) {
	epubPath, err := s.EnsureSegmentedEPUB(slug)
	if err != nil {
		return nil, err
	}
	version, err := epubFileVersion(epubPath)
	if err != nil {
		return nil, err
	}
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return nil, fmt.Errorf("open segmented.epub: %w", err)
	}
	defer zr.Close()

	sizes := make(map[string]uint64, len(zr.File))
	byName := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		sizes[f.Name] = f.UncompressedSize64
		byName[f.Name] = f
	}

	inline := map[string]string{}
	tryInline := func(name string, maxBytes int64) []byte {
		f, ok := byName[name]
		if !ok {
			return nil
		}
		if existing, done := inline[name]; done {
			return []byte(existing)
		}
		raw, fit, err := readZipFileLimited(f, maxBytes)
		if err != nil || !fit {
			return nil
		}
		text, ok := decodeInlineEPUBText(raw)
		if !ok {
			return nil
		}
		inline[name] = text
		return []byte(text)
	}

	if containerRaw := tryInline("META-INF/container.xml", 64<<10); len(containerRaw) > 0 {
		if opfPath := parseContainerOPFPath(containerRaw); opfPath != "" {
			if opfRaw := tryInline(opfPath, maxEPUBInlineBootstrapBytes); len(opfRaw) > 0 {
				for _, tocCandidate := range parseOPFBootstrapHrefs(opfPath, opfRaw) {
					tryInline(tocCandidate, maxEPUBInlineBootstrapBytes)
				}
			}
		}
	}
	tryInline("META-INF/encryption.xml", 64<<10)
	tryInline("META-INF/com.apple.ibooks.display-options.xml", 32<<10)
	tryInline("META-INF/com.kobobooks.display-options.xml", 32<<10)

	return &EPUBManifest{
		Version: version,
		Sizes:   sizes,
		Inline:  inline,
	}, nil
}

// ReadEPUBEntry reads a single entry from a book's segmented.epub by exact zip path.
func (s *Service) ReadEPUBEntry(slug, entryPath string) ([]byte, string, error) {
	if err := validateEPUBEntryPath(entryPath); err != nil {
		return nil, "", err
	}
	epubPath, err := s.EnsureSegmentedEPUB(slug)
	if err != nil {
		return nil, "", err
	}
	version, err := epubFileVersion(epubPath)
	if err != nil {
		return nil, "", err
	}
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return nil, "", fmt.Errorf("open segmented.epub: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") || f.Name != entryPath {
			continue
		}
		data, fit, err := readZipFileLimited(f, maxEPUBEntryReadBytes)
		if err != nil {
			return nil, "", err
		}
		if !fit {
			return nil, "", fmt.Errorf("epub entry %q exceeds size limit", entryPath)
		}
		return data, version, nil
	}
	return nil, "", os.ErrNotExist
}
