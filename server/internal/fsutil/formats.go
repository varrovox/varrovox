package fsutil

import (
	"path/filepath"
	"strings"
)

// ebookExts maps supported upload/import ebook and document extensions to sibling dedup preference rank (1 = best).
var ebookExts = map[string]int{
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

// externalEbookExts are real ebook container formats that external library mounts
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

// audioExts maps supported audiobook extensions to format preference rank (1 = best).
var audioExts = map[string]int{
	".m4b":  1,
	".m4a":  2,
	".flac": 3,
	".opus": 4,
	".mp3":  5,
	".ogg":  6,
	".oga":  6,
	".aac":  7,
	".wav":  8,
	".wma":  9,
}

var coverExts = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
	".gif":  true,
}

var SidecarCoverNames = []string{"cover.jpg", "cover.jpeg", "cover.png", "cover.webp"}

const SupportedUploadEbookHint = ".epub, .azw3, .kf8, .mobi, .fb2, .docx, .md, .txt, .html, .rtf, or .pdf"

// AllowedAudioDemuxers restricts FFmpeg/FFprobe container auto-detection to single-file
// audio containers (excluding playlist/segment demuxers like hls, concat, dash, and sdp).
const AllowedAudioDemuxers = "mov,mp4,m4a,3gp,3g2,mj2,mp3,ogg,flac,wav,asf,aac,matroska,webm,aiff"

var allowedAudioDemuxerSet = map[string]bool{
	"mov": true, "mp4": true, "m4a": true, "3gp": true, "3g2": true, "mj2": true,
	"mp3": true, "ogg": true, "flac": true, "wav": true, "asf": true,
	"aac": true, "matroska": true, "webm": true, "aiff": true,
}

// IsAllowedAudioFormatName verifies that an ffprobe format.format_name string contains
// only whitelisted single-file audio container names (defense-in-depth alongside -format_whitelist).
func IsAllowedAudioFormatName(formatName string) bool {
	trimmed := strings.TrimSpace(formatName)
	if trimmed == "" {
		return false
	}
	for _, tok := range strings.Split(trimmed, ",") {
		name := strings.ToLower(strings.TrimSpace(tok))
		if name == "" || !allowedAudioDemuxerSet[name] {
			return false
		}
	}
	return true
}

func IsEPUBExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".epub")
}

func IsPDFExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".pdf")
}

func IsExternalEbookExt(name string) bool {
	return externalEbookExts[strings.ToLower(filepath.Ext(name))]
}

func IsUploadEbookExt(name string) bool {
	_, ok := ebookExts[strings.ToLower(filepath.Ext(name))]
	return ok
}

func IsConvertibleEbookExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".epub" {
		return false
	}
	_, ok := ebookExts[ext]
	return ok
}

func EbookFormatRank(name string) int {
	if r, ok := ebookExts[strings.ToLower(filepath.Ext(name))]; ok {
		return r
	}
	return 999
}

func IsAudioExt(name string) bool {
	_, ok := audioExts[strings.ToLower(filepath.Ext(name))]
	return ok
}

func AudioExtRank(name string) int {
	if r, ok := audioExts[strings.ToLower(filepath.Ext(name))]; ok {
		return r
	}
	return 999
}

func IsCoverExt(name string) bool {
	return coverExts[strings.ToLower(filepath.Ext(name))]
}

// AllowsCompatAAC reports whether an audio extension may be lazily transcoded to AAC for browser playback (e.g. Safari/iOS).
func AllowsCompatAAC(ext string) bool {
	switch strings.ToLower(ext) {
	case ".ogg", ".oga", ".opus", ".flac", ".wav", ".wma", ".aac":
		return true
	default:
		return false
	}
}
