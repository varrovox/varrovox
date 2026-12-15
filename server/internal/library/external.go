package library

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/varrovox/varrovox/server/internal/db"
)

// DefaultPauseConfig returns the standard TTS narration pause defaults so unextracted
// external books never serialize all-zero pauses when edited in Book Settings.
func DefaultPauseConfig() PauseConfig {
	return PauseConfig{
		Heading:      1.0,
		Subheading:   0.8,
		Paragraph:    0.5,
		Section:      1.4,
		ChapterStart: 0.5,
		ChapterEnd:   2.0,
	}
}

// ExternalChapterFile returns the canonical chapter filename key shared between
// scanner.BuildChapterMetaFromTracks and library.BuildExternalAlignment so progress % matches.
func ExternalChapterFile(idx int, title string) string {
	return fmt.Sprintf("%02d-%s.clip", idx, slugifyTitle(title))
}

// UpdateBookSourceEPUBPath updates `source_epub` in `books/<slug>/book.toml` when an
// already-extracted external EPUB is moved/renamed on disk so Python workers resolve the new path.
func UpdateBookSourceEPUBPath(booksDir, slug, newPath string) error {
	if booksDir == "" || slug == "" || newPath == "" {
		return nil
	}
	if err := ValidateSlug(slug); err != nil {
		return err
	}
	tomlPath := filepath.Join(booksDir, slug, "book.toml")
	cur, err := readBookToml(tomlPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if cur.SourceEPUB == newPath {
		return nil
	}
	cur.SourceEPUB = newPath
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cur); err != nil {
		return err
	}
	return atomicWriteFile(tomlPath, buf.Bytes())
}

// IsPathInsideEnabledRoot resolves symlinks on both absPath and every enabled library root
// and verifies that absPath is a regular file strictly inside an enabled external root.
func (s *Service) IsPathInsideEnabledRoot(absPath string) (bool, error) {
	if s.DB == nil || strings.TrimSpace(absPath) == "" {
		return false, nil
	}
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return false, err
	}
	roots, err := s.DB.ListLibraryRoots()
	if err != nil {
		return false, err
	}
	for _, r := range roots {
		if !r.Enabled || strings.TrimSpace(r.Path) == "" {
			continue
		}
		rootRes, err := filepath.EvalSymlinks(r.Path)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(rootRes, resolved)
		if err != nil {
			continue
		}
		if rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true, nil
		}
	}
	return false, nil
}

// ResolveOriginalEPUB returns the path to a book's canonical `.epub` archive:
//  1. Managed or lazily converted `books/<slug>/original.epub` if present
//  2. External `book_sources` (`media_kind = 'epub'`) ONLY when it is a native `.epub` inside an enabled library root
//  3. `book.toml` `source_epub` ONLY when it is a native `.epub` inside an enabled library root
//
// External non-EPUB books (`.azw3`, `.mobi`, `.fb2`) return os.ErrNotExist here until prepared
// (at which point `books/<slug>/original.epub` exists), so callers like archive/zip never try to
// open a raw MOBI/AZW3 file as a ZIP. Use ResolveSourceEbook when locating input for conversion.
func (s *Service) ResolveOriginalEPUB(slug string) (string, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return "", err
	}
	local := filepath.Join(dir, "original.epub")
	if fileExists(local) {
		return local, nil
	}
	if s.DB != nil {
		if src, err := s.DB.GetBookSource(slug, "epub"); err == nil && src != nil && !src.Missing && src.SourcePath != "" && IsEPUBExt(src.SourcePath) {
			if ok, _ := s.IsPathInsideEnabledRoot(src.SourcePath); ok {
				return src.SourcePath, nil
			}
		}
	}
	if cfg, err := readBookToml(filepath.Join(dir, "book.toml")); err == nil && strings.TrimSpace(cfg.SourceEPUB) != "" && IsEPUBExt(cfg.SourceEPUB) {
		if ok, _ := s.IsPathInsideEnabledRoot(cfg.SourceEPUB); ok {
			return cfg.SourceEPUB, nil
		}
	}
	return "", os.ErrNotExist
}

// ResolveSourceEbook returns the path to a book's canonical EPUB if present, OR its
// external convertible source ebook (`.azw3`, `.kf8`, `.mobi`, `.fb2`) inside an enabled root.
func (s *Service) ResolveSourceEbook(slug string) (string, error) {
	if ep, err := s.ResolveOriginalEPUB(slug); err == nil && ep != "" {
		return ep, nil
	}
	if s.DB != nil {
		if src, err := s.DB.GetBookSource(slug, "epub"); err == nil && src != nil && !src.Missing && src.SourcePath != "" && IsExternalEbookExt(src.SourcePath) {
			if ok, _ := s.IsPathInsideEnabledRoot(src.SourcePath); ok {
				return src.SourcePath, nil
			}
		}
	}
	return "", os.ErrNotExist
}

// ResolveCoverPath resolves either a book-relative cover (`cover.jpg`) or a cached external cover (`@cache/covers/<file>`).
func (s *Service) ResolveCoverPath(slug, coverPath string) (string, error) {
	coverPath = strings.TrimSpace(coverPath)
	if coverPath == "" {
		return "", os.ErrNotExist
	}
	if strings.HasPrefix(coverPath, "@cache/covers/") {
		name := strings.TrimPrefix(coverPath, "@cache/covers/")
		if err := ValidateSlug(name); err != nil {
			return "", err
		}
		cacheDir := s.CacheDir
		if cacheDir == "" && s.BooksDir != "" {
			cacheDir = filepath.Join(filepath.Dir(s.BooksDir), "cache")
		}
		if cacheDir == "" {
			return "", os.ErrNotExist
		}
		coversRoot := filepath.Join(cacheDir, "covers")
		if !isSafeSubpath(coversRoot, name) {
			return "", os.ErrNotExist
		}
		full := filepath.Join(coversRoot, name)
		if !fileExists(full) {
			return "", os.ErrNotExist
		}
		return full, nil
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return "", err
	}
	if !isSafeSubpath(dir, coverPath) {
		return "", os.ErrNotExist
	}
	full := filepath.Join(dir, coverPath)
	if !fileExists(full) {
		return "", os.ErrNotExist
	}
	return full, nil
}

// BuildExternalAlignment synthesizes an `AlignmentFile` v2 dynamically from `book_audio_tracks`
// for zero-copy external audiobooks that do not have a disk `out/alignment.json`.
func (s *Service) BuildExternalAlignment(slug string) (*AlignmentFile, error) {
	if s.DB == nil {
		return nil, os.ErrNotExist
	}
	tracks, err := s.DB.ListBookAudioTracks(slug)
	if err != nil || len(tracks) == 0 {
		return nil, os.ErrNotExist
	}
	row, _ := s.DB.GetBook(slug)
	narrator := ""
	lang := "en"
	if row != nil {
		narrator = row.Narrator
		if row.Lang != "" {
			lang = row.Lang
		}
	}

	alTracks := make([]AlignmentTrack, 0, len(tracks))
	for _, t := range tracks {
		alTracks = append(alTracks, AlignmentTrack{
			ID:             t.TrackID,
			File:           t.TrackID + t.Ext,
			Codec:          t.Codec,
			DurationMS:     t.DurationMS,
			NeedsTranscode: t.NeedsTranscode,
		})
	}

	useEmbedded := false
	if len(tracks) == 1 && len(tracks[0].Chapters) >= 1 {
		useEmbedded = true
	} else {
		for _, t := range tracks {
			if len(t.Chapters) >= 2 {
				useEmbedded = true
				break
			}
		}
	}

	chapters := []AlignmentChapter{}
	idx := 0
	for _, t := range tracks {
		trackFile := t.TrackID + t.Ext
		if useEmbedded && len(t.Chapters) > 0 {
			for _, ech := range t.Chapters {
				idx++
				dur := ech.EndMS - ech.StartMS
				if dur < 0 {
					dur = 0
				}
				title := strings.TrimSpace(ech.Title)
				if title == "" {
					title = fmt.Sprintf("Chapter %d", idx)
				}
				fileKey := ExternalChapterFile(idx, title)
				stem := strings.TrimSuffix(fileKey, ".clip")
				chapters = append(chapters, AlignmentChapter{
					Index:      idx,
					Title:      title,
					File:       fileKey,
					Stem:       stem,
					Audio:      "tracks/" + trackFile,
					DurationMS: dur,
					Clips: []AlignmentClip{
						{
							TrackID:         t.TrackID,
							TrackFile:       trackFile,
							TrackStartMS:    ech.StartMS,
							TrackEndMS:      ech.EndMS,
							ChapterOffsetMS: 0,
						},
					},
					Segments: []AlignmentSegment{},
				})
			}
		} else {
			idx++
			stem := strings.TrimSuffix(filepath.Base(t.SourcePath), filepath.Ext(t.SourcePath))
			title := strings.TrimSpace(stem)
			if title == "" {
				title = fmt.Sprintf("Track %d", idx)
			}
			chapters = append(chapters, AlignmentChapter{
				Index:      idx,
				Title:      title,
				File:       trackFile,
				Stem:       t.TrackID,
				Audio:      "tracks/" + trackFile,
				DurationMS: t.DurationMS,
				Clips: []AlignmentClip{
					{
						TrackID:         t.TrackID,
						TrackFile:       trackFile,
						TrackStartMS:    0,
						TrackEndMS:      t.DurationMS,
						ChapterOffsetMS: 0,
					},
				},
				Segments: []AlignmentSegment{},
			})
		}
	}

	sr := 24000
	if tracks[0].SampleRate > 0 {
		sr = tracks[0].SampleRate
	}
	return &AlignmentFile{
		Version:    2,
		Source:     "external",
		Narrator:   narrator,
		SampleRate: sr,
		Lang:       lang,
		Speed:      1.0,
		Tracks:     alTracks,
		Chapters:   chapters,
	}, nil
}

// ResetExternalBookState removes Varrovox's sidecar folder (`books/<slug>/`) for an external book
// while keeping its mounted external sources and tracks intact (never touching user media files).
func (s *Service) ResetExternalBookState(slug string) (*BookDetail, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	row, err := s.DB.GetBook(slug)
	if err != nil || row == nil {
		return nil, os.ErrNotExist
	}
	if row.Origin != "external" {
		return nil, fmt.Errorf("book %q is not an external library book", slug)
	}
	if _, err := os.Stat(dir); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return nil, fmt.Errorf("remove sidecar state: %w", err)
		}
	}
	_ = s.DB.DeletePublishedExport(slug, "m4b")

	tracks, _ := s.DB.ListBookAudioTracks(slug)
	row.EpubExtracted = false
	row.HasScan = false
	row.HasM4B = false
	row.HasReadaloud = false
	row.ScanUnknowns = 0
	// If the external ebook source is not a native .epub (.azw3/.mobi/.fb2), clear cached hashes
	// from the deleted converted original.epub so re-preparing recomputes fresh hashes for KoSync.
	clearConvertedHashes := false
	if src, _ := s.DB.GetBookSource(slug, "epub"); src != nil && !IsEPUBExt(src.SourcePath) {
		clearConvertedHashes = true
		row.EpubSHA256 = ""
		row.EpubMD5 = ""
		row.EpubPartialMD5 = ""
	}
	if len(tracks) > 0 && !row.HasEPUB {
		row.AudioSource = "imported"
		row.HasAlignment = true
		if al, err := s.BuildExternalAlignment(slug); err == nil && al != nil {
			row.ChapterCount = len(al.Chapters)
			row.RenderedChapters = len(al.Chapters)
			var tot int64
			meta := make([]db.BookChapterMeta, 0, len(al.Chapters))
			for _, ch := range al.Chapters {
				tot += ch.DurationMS
				meta = append(meta, db.BookChapterMeta{File: ch.File, Title: ch.Title, DurationMS: ch.DurationMS})
			}
			row.TotalDurationMS = tot
			row.ChaptersMeta = meta
		}
	} else if len(tracks) > 0 && row.HasEPUB {
		// Paired external EPUB + external audiobook: reset back to unextracted "Ready to sync" state.
		var tot int64
		for _, tr := range tracks {
			tot += tr.DurationMS
		}
		row.AudioSource = "imported"
		row.HasAlignment = false
		row.ChapterCount = 0
		row.RenderedChapters = 0
		row.TotalDurationMS = tot
		row.ChaptersMeta = nil
	} else {
		row.AudioSource = "tts"
		row.HasAlignment = false
		row.ChapterCount = 0
		row.RenderedChapters = 0
		row.TotalDurationMS = 0
		row.ChaptersMeta = nil
	}
	if err := s.DB.UpsertBook(*row); err != nil {
		return nil, err
	}
	if clearConvertedHashes {
		if err := s.DB.ClearBookEPUBHashes(slug); err != nil {
			return nil, err
		}
	}
	return s.GetBookDetail(slug)
}

func slugifyTitle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if r != '\'' && r != '’' && !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "chapter"
	}
	if len(out) > 48 {
		out = strings.TrimRight(out[:48], "-")
	}
	return out
}
