package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

func sanitizeTOMLControlBytes(raw []byte) []byte {
	hasBad := false
	for _, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\n' && b != '\r') || b == 0x7f {
			hasBad = true
			break
		}
	}
	if !hasBad {
		return raw
	}
	out := make([]byte, 0, len(raw))
	for _, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\n' && b != '\r') || b == 0x7f {
			continue
		}
		out = append(out, b)
	}
	return out
}

func ReadBookToml(path string) (BookConfig, error) {
	var cfg BookConfig
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if _, err := toml.Decode(string(sanitizeTOMLControlBytes(raw)), &cfg); err != nil {
		return cfg, err
	}
	cfg.RawAudioSource = strings.TrimSpace(cfg.AudioSource)
	cfg.AudioSource = normalizeAudioSource(cfg.AudioSource)
	cfg.Narrator = strings.TrimSpace(cfg.Narrator)
	if math.IsNaN(cfg.SeriesIndex) || math.IsInf(cfg.SeriesIndex, 0) || cfg.SeriesIndex < 0 {
		cfg.SeriesIndex = 0
	}
	if math.IsNaN(cfg.Speed) || math.IsInf(cfg.Speed, 0) || cfg.Speed <= 0 {
		cfg.Speed = model.DefaultSpeed
	}
	if cfg.Voice == "" && cfg.AudioSource != "imported" {
		cfg.Voice = model.DefaultVoice
	}
	if cfg.Lang == "" {
		cfg.Lang = model.DefaultLang
	}
	if cfg.Lexicons == nil {
		cfg.Lexicons = []string{}
	}
	cfg.Tags = textnorm.NormalizeTags(cfg.Tags)
	if cfg.Identifiers == nil {
		cfg.Identifiers = []string{}
	}
	return cfg, nil
}

func writeBookToml(path string, cfg BookConfig) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(path, buf.Bytes())
}

func bookConfigFromRow(row *db.BookRow, forceTTSDefaults bool) BookConfig {
	tags := row.Tags
	if tags == nil {
		tags = []string{}
	}
	voice := row.Voice
	if voice == "" && (forceTTSDefaults || row.HasEPUB) {
		voice = model.DefaultVoice
	}
	lang := row.Lang
	if lang == "" && (forceTTSDefaults || row.HasEPUB) {
		lang = model.DefaultLang
	}
	speed := row.Speed
	if speed <= 0 {
		speed = model.DefaultSpeed
	}
	return BookConfig{
		Title:       row.Title,
		Subtitle:    row.Subtitle,
		Author:      row.Author,
		Series:      row.Series,
		SeriesIndex: row.SeriesIndex,
		Narrator:    row.Narrator,
		AudioSource: row.AudioSource,
		Year:        row.Year,
		Genre:       row.Genre,
		ISBN:        row.ISBN,
		Description: row.Description,
		Voice:       voice,
		Lang:        lang,
		Speed:       speed,
		Lexicons:    []string{},
		Tags:        tags,
		Pauses:      model.DefaultPauseConfig(),
	}
}

func patchTouchesTTSOrScript(patch BookConfigPatch) bool {
	return patch.Voice != nil || patch.Lang != nil || patch.Speed != nil ||
		patch.Lexicons != nil || patch.Pauses != nil || patch.Chapters != nil
}

func metadataUpdateFromPatch(patch BookConfigPatch, clearBlankSeries bool) db.BookMetadataUpdate {
	clearSeries := patch.ClearSeries
	if clearBlankSeries && patch.Series != nil && strings.TrimSpace(*patch.Series) == "" {
		clearSeries = true
	}
	return db.BookMetadataUpdate{
		Title:          patch.Title,
		Subtitle:       patch.Subtitle,
		Author:         patch.Author,
		Narrator:       patch.Narrator,
		Series:         patch.Series,
		SeriesIndex:    patch.SeriesIndex,
		ClearSeries:    clearSeries,
		Year:           patch.Year,
		Genre:          patch.Genre,
		ISBN:           patch.ISBN,
		Description:    patch.Description,
		CoverPath:      patch.CoverPath,
		Tags:           patch.Tags,
		UnlockFields:   patch.UnlockFields,
		SkipFieldLocks: patch.SkipFieldLocks,
	}
}

// EnsureBookToml creates a minimal book.toml sidecar for an unextracted external EPUB so voice
// previews and pre-extraction voice config work seamlessly without marking EpubExtracted true.
func (s *Service) EnsureBookToml(slug string) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	if fsutil.FileExists(tomlPath) {
		return nil
	}
	if s.DB == nil {
		return os.ErrNotExist
	}
	row, gErr := s.DB.GetBook(slug)
	if gErr != nil || row == nil || row.Origin != "external" || !row.HasEPUB {
		return os.ErrNotExist
	}
	cur := bookConfigFromRow(row, true)
	if src, _ := s.DB.GetBookSource(slug, "epub"); src != nil && !src.Missing && fsutil.IsEPUBExt(src.SourcePath) {
		cur.SourceEPUB = src.SourcePath
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeBookToml(tomlPath, cur)
}

func (s *Service) UpdateBookConfig(slug string, patch BookConfigPatch) (*BookDetail, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := ReadBookToml(tomlPath)
	if err != nil {
		if os.IsNotExist(err) && s.DB != nil {
			if row, gErr := s.DB.GetBook(slug); gErr == nil && row != nil && row.Origin == "external" {
				// Metadata-only edits on unenriched external books save cleanly in SQLite without
				// creating empty sidecar books/<slug>/ directories on disk.
				if !patchTouchesTTSOrScript(patch) {
					if err := s.DB.UpdateBookMetadataInDB(slug, metadataUpdateFromPatch(patch, false)); err != nil {
						return nil, err
					}
					return s.GetBookDetail(slug)
				}
				cur = bookConfigFromRow(row, false)
				if src, _ := s.DB.GetBookSource(slug, "epub"); src != nil && !src.Missing && fsutil.IsEPUBExt(src.SourcePath) {
					cur.SourceEPUB = src.SourcePath
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return nil, err
				}
				err = nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if patch.Title != nil && strings.TrimSpace(*patch.Title) != "" {
		cur.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Subtitle != nil {
		cur.Subtitle = strings.TrimSpace(*patch.Subtitle)
	}
	if patch.Author != nil {
		cur.Author = strings.TrimSpace(*patch.Author)
	}
	if patch.ClearSeries {
		cur.Series = ""
		cur.SeriesIndex = 0
	} else {
		if patch.Series != nil {
			cur.Series = strings.TrimSpace(*patch.Series)
			if cur.Series == "" {
				cur.SeriesIndex = 0
			}
		}
		if patch.SeriesIndex != nil {
			si := *patch.SeriesIndex
			if si < 0 {
				si = 0
			}
			cur.SeriesIndex = si
		}
	}
	if patch.Narrator != nil {
		cur.Narrator = strings.TrimSpace(*patch.Narrator)
	}
	if patch.Year != nil {
		cur.Year = *patch.Year
	}
	if patch.Genre != nil {
		cur.Genre = strings.TrimSpace(*patch.Genre)
	}
	if patch.ISBN != nil {
		if norm := textnorm.NormalizeISBN(*patch.ISBN); norm != "" {
			cur.ISBN = norm
		} else {
			cur.ISBN = strings.TrimSpace(*patch.ISBN)
		}
	}
	if patch.Description != nil {
		cur.Description = textnorm.TruncateRunes(strings.TrimSpace(*patch.Description), 4000)
	}
	if patch.CoverPath != nil {
		cur.Cover = strings.TrimSpace(*patch.CoverPath)
	}
	if patch.Voice != nil && strings.TrimSpace(*patch.Voice) != "" {
		cur.Voice = strings.TrimSpace(*patch.Voice)
	}
	if patch.Lang != nil && strings.TrimSpace(*patch.Lang) != "" {
		cur.Lang = strings.TrimSpace(*patch.Lang)
	}
	if patch.Speed != nil && *patch.Speed > 0 {
		cur.Speed = *patch.Speed
	}
	if patch.Lexicons != nil {
		for _, lex := range *patch.Lexicons {
			if err := fsutil.ValidateSlug(lex); err != nil {
				return nil, fmt.Errorf("invalid lexicon %q: %w", lex, err)
			}
		}
		cur.Lexicons = *patch.Lexicons
	}
	if patch.Tags != nil {
		cur.Tags = textnorm.NormalizeTags(*patch.Tags)
	}
	if patch.Pauses != nil && *patch.Pauses != (PauseConfig{}) {
		p, err := sanitizePauseConfig(*patch.Pauses)
		if err != nil {
			return nil, err
		}
		cur.Pauses = p
	}
	if patch.Chapters != nil && len(*patch.Chapters) > 0 {
		for _, ch := range *patch.Chapters {
			if err := fsutil.ValidateSlug(ch.File); err != nil {
				return nil, fmt.Errorf("invalid chapter file %q: %w", ch.File, err)
			}
		}
		cur.Chapters = *patch.Chapters
	}

	if err := writeBookToml(tomlPath, cur); err != nil {
		return nil, err
	}
	if s.DB != nil {
		if err := s.DB.UpdateBookMetadataInDB(slug, metadataUpdateFromPatch(patch, true)); err != nil {
			return nil, err
		}
	}
	return s.GetBookDetail(slug)
}

// SyncBookTomlOrgFields updates author, narrator, series, and series_index in an existing book.toml
// to stay in sync with SQLite after series/author organization mutations, without modifying DB tables.
func (s *Service) SyncBookTomlOrgFields(slug, author, narrator, series string, seriesIndex float64) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	if _, err := os.Stat(tomlPath); err != nil {
		return nil // external unextracted book without local book.toml
	}
	cur, err := ReadBookToml(tomlPath)
	if err != nil {
		return err
	}
	cur.Author = strings.TrimSpace(author)
	cur.Narrator = strings.TrimSpace(narrator)
	cur.Series = strings.TrimSpace(series)
	if cur.Series == "" || seriesIndex < 0 {
		cur.SeriesIndex = 0
	} else {
		cur.SeriesIndex = seriesIndex
	}
	return writeBookToml(tomlPath, cur)
}

// SaveBookCover stores validated image bytes for a book without ever modifying external library media.
// Managed books (with a local book.toml) store their cover inside books/<slug>/; unenriched external
// books store their cover under <CacheDir>/covers/ referenced as `@cache/covers/<file>`.
func (s *Service) SaveBookCover(slug string, data []byte, ext string, lockCover bool) (*BookDetail, error) {
	if err := fsutil.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("empty cover image")
	}
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != ".jpg" && ext != ".png" && ext != ".webp" {
		return nil, fmt.Errorf("unsupported cover extension %q", ext)
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	tag := hex.EncodeToString(sum[:4])
	tomlPath := filepath.Join(dir, "book.toml")

	var prevCoverPath string
	if s.DB != nil {
		if existing, gErr := s.DB.GetBook(slug); gErr == nil && existing != nil {
			prevCoverPath = existing.CoverPath
		}
	}

	var coverRef string
	if fsutil.FileExists(tomlPath) {
		fileName := fmt.Sprintf("cover-%s%s", tag, ext)
		dest := filepath.Join(dir, fileName)
		if err := fsutil.AtomicWriteFile(dest, data); err != nil {
			return nil, err
		}
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() || e.Name() == fileName {
					continue
				}
				lower := strings.ToLower(e.Name())
				if slices.Contains(fsutil.SidecarCoverNames, lower) || strings.HasPrefix(lower, "cover-") {
					_ = os.Remove(filepath.Join(dir, e.Name()))
				}
			}
		}
		coverRef = fileName
	} else {
		cacheDir := s.CacheDir
		if cacheDir == "" && s.BooksDir != "" {
			cacheDir = filepath.Join(filepath.Dir(s.BooksDir), "cache")
		}
		if cacheDir == "" {
			return nil, fmt.Errorf("cache directory not configured")
		}
		coversRoot := filepath.Join(cacheDir, "covers")
		if err := os.MkdirAll(coversRoot, 0o755); err != nil {
			return nil, err
		}
		fileName := fmt.Sprintf("%s-%s%s", slug, tag, ext)
		dest := filepath.Join(coversRoot, fileName)
		if err := fsutil.AtomicWriteFile(dest, data); err != nil {
			return nil, err
		}
		// Clean up only this book's previous cached cover file (never collides with sibling slugs like dune vs dune-messiah).
		if strings.HasPrefix(prevCoverPath, model.CacheCoverPrefix) {
			oldName := strings.TrimPrefix(prevCoverPath, model.CacheCoverPrefix)
			if oldName != fileName && fsutil.ValidateSlug(oldName) == nil && fsutil.IsSafeSubpath(coversRoot, oldName) {
				_ = os.Remove(filepath.Join(coversRoot, oldName))
			}
		}
		coverRef = model.CacheCoverPrefix + fileName
	}

	return s.UpdateBookConfig(slug, BookConfigPatch{
		CoverPath:      &coverRef,
		SkipFieldLocks: !lockCover,
	})
}

// RevertBookToTTS clears an imported audiobook from an EPUB-backed book and switches it back to
// Kokoro TTS narration, preserving the EPUB, script, highlights, bookmarks, and reading progress.
func (s *Service) RevertBookToTTS(slug string) (*BookDetail, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := ReadBookToml(tomlPath)
	if err != nil {
		return nil, err
	}
	origPath, origErr := s.ResolveOriginalEPUB(slug)
	hasEPUB := origErr == nil && origPath != "" && fsutil.FileExists(filepath.Join(dir, "segments.json"))
	if !hasEPUB {
		return nil, fmt.Errorf("audio-only books have no EPUB text to narrate with AI")
	}

	isImported := strings.EqualFold(strings.TrimSpace(cur.AudioSource), "imported")
	if !isImported {
		if al, err := s.ReadAlignment(slug); err == nil {
			src := strings.ToLower(strings.TrimSpace(al.Source))
			if src == "imported" || src == "external" {
				isImported = true
			}
		}
	}
	if !isImported {
		return nil, fmt.Errorf("book %q is already using AI narration", slug)
	}

	for _, rel := range []string{
		filepath.Join("out", "audio"),
		filepath.Join("out", "alignment.json"),
		filepath.Join("out", "external_tracks.json"),
		filepath.Join("out", "align_transcript_cache.json"),
		filepath.Join("out", "m4b"),
		filepath.Join("out", "mp3"),
		filepath.Join("out", "readaloud"),
		"source_audio",
	} {
		_ = os.RemoveAll(filepath.Join(dir, rel))
	}
	if s.DB != nil {
		_ = s.DB.DeletePublishedExport(slug, "m4b")
	}

	cur.AudioSource = "tts"
	cur.Narrator = ""
	if strings.TrimSpace(cur.Voice) == "" {
		cur.Voice = model.DefaultVoice
	}
	if strings.TrimSpace(cur.Lang) == "" {
		cur.Lang = model.DefaultLang
	}
	if cur.Speed <= 0 {
		cur.Speed = model.DefaultSpeed
	}

	if err := writeBookToml(tomlPath, cur); err != nil {
		return nil, err
	}
	return s.GetBookDetail(slug)
}

// AttachExternalAudioOnDisk updates an existing book.toml to audio_source = "imported" and clears
// stale TTS alignment/audio artifacts so SyncBook and book.toml stay consistent after linking an external audiobook.
func (s *Service) AttachExternalAudioOnDisk(slug, narrator string) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := ReadBookToml(tomlPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	alignPath := filepath.Join(dir, "out", "alignment.json")
	if al, err := ReadAlignmentFile(alignPath); err == nil {
		src := strings.ToLower(strings.TrimSpace(al.Source))
		if src != "external" && src != "imported" {
			_ = os.Remove(alignPath)
			_ = os.RemoveAll(filepath.Join(dir, "out", "audio"))
			_ = os.RemoveAll(filepath.Join(dir, "out", "wav"))
		}
	}
	cur.AudioSource = "imported"
	if strings.TrimSpace(cur.Narrator) == "" && strings.TrimSpace(narrator) != "" {
		cur.Narrator = strings.TrimSpace(narrator)
	}
	return writeBookToml(tomlPath, cur)
}

// ClearExternalAlignmentOnDisk removes zero-copy external alignment files and resets book.toml
// audio_source back to "tts" when unlinking an external audiobook from an EPUB book.
func (s *Service) ClearExternalAlignmentOnDisk(slug string) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	alignPath := filepath.Join(dir, "out", "alignment.json")
	if al, err := ReadAlignmentFile(alignPath); err == nil {
		src := strings.ToLower(strings.TrimSpace(al.Source))
		if src == "external" || (src == "imported" && al.Version >= 2) {
			_ = os.Remove(alignPath)
			_ = os.Remove(filepath.Join(dir, "out", "external_tracks.json"))
			_ = os.Remove(filepath.Join(dir, "out", "align_transcript_cache.json"))
			_ = os.RemoveAll(filepath.Join(dir, "out", "audio"))
			_ = os.RemoveAll(filepath.Join(dir, "out", "readaloud"))
		}
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := ReadBookToml(tomlPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if strings.EqualFold(strings.TrimSpace(cur.AudioSource), "imported") {
		cur.AudioSource = "tts"
		cur.Narrator = ""
		if err := writeBookToml(tomlPath, cur); err != nil {
			return err
		}
	}
	if s.DB != nil {
		if _, err := s.SyncBook(slug); err != nil {
			return err
		}
	}
	return nil
}

// ClearBorrowedSeriesOnDisk removes a series value from book.toml when it matches
// a series that was copied onto an EPUB from a now-unlinked external audiobook.
func (s *Service) ClearBorrowedSeriesOnDisk(slug, borrowedSeries string) error {
	if strings.TrimSpace(borrowedSeries) == "" {
		return nil
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := ReadBookToml(tomlPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(cur.Series), strings.TrimSpace(borrowedSeries)) {
		return nil
	}
	cur.Series = ""
	cur.SeriesIndex = 0
	return writeBookToml(tomlPath, cur)
}

const maxPauseSeconds = 30.0

func sanitizePauseConfig(p PauseConfig) (PauseConfig, error) {
	check := func(name string, v float64) (float64, error) {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > maxPauseSeconds {
			return 0, fmt.Errorf("invalid %s pause %.2f (must be between 0 and %.0f seconds)", name, v, maxPauseSeconds)
		}
		return v, nil
	}
	var err error
	if p.Heading, err = check("heading", p.Heading); err != nil {
		return PauseConfig{}, err
	}
	if p.Subheading, err = check("subheading", p.Subheading); err != nil {
		return PauseConfig{}, err
	}
	if p.Paragraph, err = check("paragraph", p.Paragraph); err != nil {
		return PauseConfig{}, err
	}
	if p.Section, err = check("section", p.Section); err != nil {
		return PauseConfig{}, err
	}
	if p.ChapterStart, err = check("chapter_start", p.ChapterStart); err != nil {
		return PauseConfig{}, err
	}
	if p.ChapterEnd, err = check("chapter_end", p.ChapterEnd); err != nil {
		return PauseConfig{}, err
	}
	return p, nil
}
