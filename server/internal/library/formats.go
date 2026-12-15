package library

import (
	"path/filepath"
	"strings"
)

// Ebook format priority order (lower number = preferred when deduplicating siblings).
var ebookExtRank = map[string]int{
	".epub":     1,
	".azw3":     2,
	".kf8":      3,
	".mobi":     4,
	".fb2":      5,
	".docx":     6,
	".html":     7,
	".htm":      7,
	".md":       8,
	".markdown": 8,
	".rtf":      9,
	".txt":      10,
	".pdf":      11,
}

// ExternalEbookExts are real ebook container formats that external library mounts
// (Calibre / Plex / NAS) index automatically. Prose documents (.txt, .html, .md,
// .docx, .rtf) and fixed-layout .pdf files are intentionally excluded from external
// library auto-scanning so READMEs, manuals, and liner-note booklets never pollute
// a mounted library; users can still upload or import them explicitly.
var externalEbookExts = map[string]bool{
	".epub": true,
	".azw3": true,
	".kf8":  true,
	".mobi": true,
	".fb2":  true,
}

// SupportedUploadEbookHint is a human-readable list of accepted ebook/document formats.
const SupportedUploadEbookHint = ".epub, .azw3, .kf8, .mobi, .fb2, .docx, .md, .txt, .html, .rtf, or .pdf"

// IsEPUBExt reports whether name has a native .epub extension.
func IsEPUBExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".epub")
}

// IsPDFExt reports whether name has a .pdf extension.
func IsPDFExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".pdf")
}

// IsExternalEbookExt reports whether name is an ebook format indexed by external library roots
// and eligible for automatic folder pairing alongside audio files.
func IsExternalEbookExt(name string) bool {
	return externalEbookExts[strings.ToLower(filepath.Ext(name))]
}

// IsUploadEbookExt reports whether name is an accepted ebook, prose document, or PDF for explicit import.
func IsUploadEbookExt(name string) bool {
	_, ok := ebookExtRank[strings.ToLower(filepath.Ext(name))]
	return ok
}

// IsConvertibleEbookExt reports whether name is a supported non-EPUB format that converts to EPUB on ingest.
func IsConvertibleEbookExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".epub" {
		return false
	}
	_, ok := ebookExtRank[ext]
	return ok
}

// EbookFormatRank returns the preference rank for deduplicating sibling ebook files (1 = best).
// Unknown extensions receive 999.
func EbookFormatRank(name string) int {
	if r, ok := ebookExtRank[strings.ToLower(filepath.Ext(name))]; ok {
		return r
	}
	return 999
}
