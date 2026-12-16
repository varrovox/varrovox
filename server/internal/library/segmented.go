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
	"sync"
	"unicode/utf8"

	"github.com/varrovox/varrovox/server/internal/fsutil"
)

const (
	maxEPUBInlineBootstrapBytes = 512 << 10 // 512 KiB max per inlined XML bootstrap file
	maxEPUBInlineTotalBytes     = 2 << 20   // 2 MiB cumulative inline budget per manifest
	maxEPUBBootstrapNavItems    = 2         // cap OPF nav documents inlined per manifest
	maxEPUBBootstrapNCXItems    = 1         // cap NCX documents inlined per manifest
	maxEPUBEntryReadBytes       = 64 << 20  // 64 MiB cap per single entry read
)

var ErrInvalidEPUBPath = errors.New("invalid epub entry path")

// EPUBManifest describes the entry sizes and small bootstrap XML documents inside a book's
// segmented.epub so foliate-js can initialize in 0 extra round-trips and fetch chapters/images lazily.
type EPUBManifest struct {
	Version string            `json:"version"`
	Sizes   map[string]uint64 `json:"sizes"`
	Inline  map[string]string `json:"inline"`
}

func (s *Service) slugSegLock(slug string) *sync.Mutex {
	s.segMu.Lock()
	defer s.segMu.Unlock()
	if s.segLocks == nil {
		s.segLocks = map[string]*sync.Mutex{}
	}
	mu, ok := s.segLocks[slug]
	if !ok {
		mu = &sync.Mutex{}
		s.segLocks[slug] = mu
	}
	return mu
}

// EnsureSegmentedEPUB builds (or returns cached) an audio-free EPUB containing original assets
// plus pre-segmented `xhtml/` spine files (`<span id="pXXX-sYYYY">`) so `foliate-js`
// can render authentic publisher layout while streaming `.m4a` chapter audio independently.
func (s *Service) EnsureSegmentedEPUB(slug string) (string, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return "", err
	}
	mu := s.slugSegLock(slug)
	mu.Lock()
	defer mu.Unlock()
	origPath, origErr := s.ResolveOriginalEPUB(slug)
	xhtmlDir := filepath.Join(dir, "xhtml")
	segJSON := filepath.Join(dir, "segments.json")
	if origErr != nil || !fsutil.FileExists(origPath) || !fsutil.FileExists(segJSON) {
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
	zwClosed := false
	tmpClosed := false
	committed := false
	defer func() {
		if !zwClosed {
			_ = zw.Close()
		}
		if !tmpClosed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	// 1. mimetype MUST be first and uncompressed per OCF spec.
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, err := zw.CreateHeader(mh)
	if err != nil {
		return "", err
	}
	if _, err := mw.Write([]byte("application/epub+zip")); err != nil {
		return "", err
	}

	const (
		maxSegmentedEntries          = 10_000    // matches Python MAX_ZIP_ENTRIES
		maxSegmentedEntryBytes int64 = 64 << 20  // 64 MiB single EPUB member cap
		maxSegmentedTotalBytes int64 = 512 << 20 // 512 MiB cumulative archive cap
	)
	if len(srcZip.File) > maxSegmentedEntries {
		return "", fmt.Errorf("epub exceeds maximum entry count (%d > %d)", len(srcZip.File), maxSegmentedEntries)
	}
	var totalWritten int64
	seenNames := map[string]bool{"mimetype": true}

	for _, f := range srcZip.File {
		if f.Name == "mimetype" || strings.HasSuffix(f.Name, "/") {
			continue
		}
		normName := path.Clean(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		if normName == "." || normName == ".." || strings.HasPrefix(normName, "../") || seenNames[normName] {
			continue
		}
		seenNames[normName] = true
		hdr := &zip.FileHeader{
			Name:   normName,
			Method: zip.Deflate,
		}
		if f.Method == zip.Store {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return "", err
		}
		replPath, ok := replacements[f.Name]
		if !ok {
			replPath, ok = replacements[normName]
		}
		if ok {
			raw, err := os.ReadFile(replPath)
			if err != nil {
				return "", err
			}
			if int64(len(raw)) > maxSegmentedEntryBytes || totalWritten+int64(len(raw)) > maxSegmentedTotalBytes {
				return "", fmt.Errorf("epub entry %q exceeds uncompressed safety limit", f.Name)
			}
			if _, err := w.Write(raw); err != nil {
				return "", err
			}
			totalWritten += int64(len(raw))
			continue
		}
		remaining := maxSegmentedTotalBytes - totalWritten
		if remaining <= 0 {
			return "", fmt.Errorf("epub uncompressed content exceeds %d MiB safety limit", maxSegmentedTotalBytes>>20)
		}
		entryCap := maxSegmentedEntryBytes
		if remaining < entryCap {
			entryCap = remaining
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		n, copyErr := io.Copy(w, io.LimitReader(rc, entryCap+1))
		rc.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if n > entryCap {
			return "", fmt.Errorf("epub entry %q exceeds uncompressed safety limit", f.Name)
		}
		totalWritten += n
	}

	zwClosed = true
	if err := zw.Close(); err != nil {
		return "", err
	}
	tmpClosed = true
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return "", err
	}
	committed = true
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

// decodeInlineEPUBText decodes a bootstrap XML entry into a BOM-free UTF-8 string matching
// WHATWG TextDecoder / Blob.text() semantics. Preserving a raw UTF-8 BOM in manifest.inline
// JSON causes WebKit's DOMParser (Safari / iOS) to reject <?xml ...?> with
// "XML declaration allowed only at the start of the document".
func decodeInlineEPUBText(raw []byte) (string, bool) {
	var s string
	switch {
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		s = string(fsutil.DecodeUTF16Bytes(raw[2:], true))
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		s = string(fsutil.DecodeUTF16Bytes(raw[2:], false))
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

	dec := fsutil.NewLenientXMLDecoder(opfXML)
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
	navCount := 0
	ncxCount := 0
	for _, it := range items {
		isNav := false
		for _, prop := range strings.Fields(it.properties) {
			if prop == "nav" {
				isNav = true
				break
			}
		}
		if isNav && navCount < maxEPUBBootstrapNavItems {
			addHref(it.href)
			navCount++
		}
		if ((spineTocID != "" && it.id == spineTocID) || it.mediaType == "application/x-dtbncx+xml") && ncxCount < maxEPUBBootstrapNCXItems {
			addHref(it.href)
			ncxCount++
		}
	}
	return out
}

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
	inlineTotal := 0
	tryInline := func(name string, maxBytes int64) []byte {
		f, ok := byName[name]
		if !ok {
			return nil
		}
		raw, fit, err := readZipFileLimited(f, maxBytes)
		if err != nil || !fit {
			return nil
		}
		if _, done := inline[name]; !done {
			if text, ok := decodeInlineEPUBText(raw); ok && inlineTotal+len(text) <= maxEPUBInlineTotalBytes {
				inline[name] = text
				inlineTotal += len(text)
			}
		}
		return raw
	}

	if containerRaw := tryInline("META-INF/container.xml", 64<<10); len(containerRaw) > 0 {
		if opfPath := fsutil.ParseContainerOPFPath(containerRaw); opfPath != "" {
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

func readZipEntryFromPath(zipPath, entryPath string, maxBytes int64) ([]byte, error) {
	if err := validateEPUBEntryPath(entryPath); err != nil {
		return nil, err
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") || f.Name != entryPath {
			continue
		}
		data, fit, err := readZipFileLimited(f, maxBytes)
		if err != nil {
			return nil, err
		}
		if !fit {
			return nil, fmt.Errorf("epub entry %q exceeds size limit", entryPath)
		}
		return data, nil
	}
	return nil, os.ErrNotExist
}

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
	data, err := readZipEntryFromPath(epubPath, entryPath, maxEPUBEntryReadBytes)
	if err != nil {
		return nil, "", err
	}
	return data, version, nil
}
