package library

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
	"github.com/varrovox/varrovox/server/internal/textnorm"
)

func (s *Service) SyncAll() error {
	if err := os.MkdirAll(s.BooksDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.BooksDir)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
			continue
		}
		tomlPath := filepath.Join(s.BooksDir, e.Name(), "book.toml")
		if _, err := os.Stat(tomlPath); err != nil {
			continue
		}
		if _, err := s.SyncBook(e.Name()); err != nil {
			// Skip unreadable directories rather than crashing startup.
			continue
		}
		keep[e.Name()] = true
	}
	return s.DB.PruneMissingBooks(keep)
}

func overlayLockedBookFields(dst *BookConfig, existing *db.BookRow, fallbackEmpty bool) {
	if dst == nil || existing == nil {
		return
	}
	if db.HasLockedField(existing.LockedFields, "title") && existing.Title != "" {
		dst.Title = existing.Title
	}
	if db.HasLockedField(existing.LockedFields, "subtitle") {
		dst.Subtitle = existing.Subtitle
	}
	if db.HasLockedField(existing.LockedFields, "author") {
		dst.Author = existing.Author
	}
	if db.HasLockedField(existing.LockedFields, "narrator") {
		dst.Narrator = existing.Narrator
	}
	if db.HasLockedField(existing.LockedFields, "series") {
		dst.Series = existing.Series
		dst.SeriesIndex = existing.SeriesIndex
	} else if fallbackEmpty && dst.Series == "" {
		dst.Series = existing.Series
		dst.SeriesIndex = existing.SeriesIndex
	}
	if db.HasLockedField(existing.LockedFields, "year") {
		dst.Year = existing.Year
	}
	if db.HasLockedField(existing.LockedFields, "genre") {
		dst.Genre = existing.Genre
	}
	if db.HasLockedField(existing.LockedFields, "isbn") {
		dst.ISBN = existing.ISBN
	}
	if db.HasLockedField(existing.LockedFields, "description") {
		dst.Description = existing.Description
	} else if fallbackEmpty && dst.Description == "" {
		dst.Description = existing.Description
	}
	if db.HasLockedField(existing.LockedFields, "cover") && existing.CoverPath != "" {
		dst.Cover = existing.CoverPath
	}
	if db.HasLockedField(existing.LockedFields, "tags") {
		dst.Tags = existing.Tags
	}
}

func validateCoverRef(dir, coverRef string) string {
	if coverRef == "" {
		return ""
	}
	if strings.HasPrefix(coverRef, model.CacheCoverPrefix) {
		name := strings.TrimPrefix(coverRef, model.CacheCoverPrefix)
		if !fsutil.IsCoverExt(name) {
			return ""
		}
		return coverRef
	}
	if fsutil.IsCoverExt(coverRef) && fsutil.IsSafeSubpath(dir, coverRef) && fsutil.FileExists(filepath.Join(dir, coverRef)) {
		return filepath.ToSlash(filepath.Clean(coverRef))
	}
	return ""
}

func (s *Service) SyncBook(slug string) (*db.BookRow, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	cfg, err := ReadBookToml(filepath.Join(dir, "book.toml"))
	if err != nil {
		return nil, err
	}

	origEPUB, origErr := s.ResolveOriginalEPUB(slug)
	hasOrigEPUB := origErr == nil && origEPUB != ""
	hasSourceEbook := hasOrigEPUB
	if !hasSourceEbook {
		if srcEbook, srcErr := s.ResolveSourceEbook(slug); srcErr == nil && srcEbook != "" {
			hasSourceEbook = true
		}
	}
	segPath := filepath.Join(dir, "segments.json")
	epubExtracted := hasOrigEPUB && fsutil.FileExists(segPath)
	hasEPUB := hasSourceEbook
	audioSource := normalizeAudioSource(cfg.AudioSource)
	isLegacy := !epubExtracted && !hasEPUB && audioSource != "imported"
	narrator := strings.TrimSpace(cfg.Narrator)

	existing, _ := s.DB.GetBook(slug)
	hasExternalTracks := existing != nil && existing.HasExternalAudio
	if !hasExternalTracks && s.DB != nil {
		if trs, tErr := s.DB.ListBookAudioTracks(slug); tErr == nil && len(trs) > 0 {
			hasExternalTracks = true
		}
	}
	// Preserve linked external audiobook state when book.toml hasn't explicitly set audio_source = "tts".
	if strings.TrimSpace(cfg.RawAudioSource) == "" && existing != nil && existing.AudioSource == "imported" && hasExternalTracks {
		audioSource = "imported"
		isLegacy = false
		if narrator == "" {
			narrator = existing.Narrator
		}
	}

	var epubSHA, epubMD5, epubPartialMD5 string
	if hasOrigEPUB {
		// KOReaderPartialMD5 reads at most 12 KiB, so always verify it against the canonical
		// EPUB served by ResolveOriginalEPUB and refresh full-file hashes whenever it changes.
		if computed, err := KOReaderPartialMD5(origEPUB); err == nil && computed != "" {
			epubPartialMD5 = computed
		} else if existing != nil {
			epubPartialMD5 = existing.EpubPartialMD5
		}
		epubChanged := existing == nil || (epubPartialMD5 != "" && existing.EpubPartialMD5 != epubPartialMD5)
		if !epubChanged && existing.EpubSHA256 != "" {
			epubSHA = existing.EpubSHA256
		} else {
			epubSHA, _ = fsutil.SHA256File(origEPUB)
		}
		if !epubChanged && existing.EpubMD5 != "" {
			epubMD5 = existing.EpubMD5
		} else {
			epubMD5, _ = FileMD5(origEPUB)
		}
	}

	addedAt := ""
	if existing != nil && existing.AddedAt != "" {
		addedAt = existing.AddedAt
	} else {
		addedAt = bookAddedAt(dir)
	}

	hasScan := fsutil.FileExists(filepath.Join(dir, "scan.json"))
	scanUnknowns := 0
	if hasScan {
		if raw, err := os.ReadFile(filepath.Join(dir, "scan.json")); err == nil {
			var parsed struct {
				Unknown []json.RawMessage `json:"unknown"`
			}
			if json.Unmarshal(raw, &parsed) == nil {
				scanUnknowns = len(parsed.Unknown)
			}
		}
	}

	alignPath := filepath.Join(dir, "out", "alignment.json")
	hasAlign := fsutil.FileExists(alignPath)
	renderedCount := 0
	var totalDur int64
	alignDurByFile := map[string]int64{}
	if hasAlign {
		if al, err := ReadAlignmentFile(alignPath); err == nil {
			alSrc := strings.ToLower(strings.TrimSpace(al.Source))
			// Ignore stale TTS alignment if this book is linked to external audiobook tracks and awaiting alignment.
			if hasExternalTracks && audioSource == "imported" && alSrc != "imported" && alSrc != "external" {
				hasAlign = false
			} else {
				if (alSrc == "imported" || alSrc == "external") && audioSource == "tts" {
					audioSource = "imported"
					isLegacy = false
				}
				if narrator == "" && strings.TrimSpace(al.Narrator) != "" {
					narrator = strings.TrimSpace(al.Narrator)
				}
				for _, ch := range al.Chapters {
					if ch.DurationMS > 0 {
						renderedCount++
						totalDur += ch.DurationMS
						alignDurByFile[ch.File] = ch.DurationMS
					}
				}
			}
		}
	}
	if !hasAlign && hasExternalTracks && audioSource == "imported" && existing != nil && existing.TotalDurationMS > 0 {
		totalDur = existing.TotalDurationMS
	}

	chaptersMeta := make([]db.BookChapterMeta, 0, len(cfg.Chapters))
	for i, ch := range cfg.Chapters {
		dur := alignDurByFile[ch.File]
		if !hasAlign && !(hasExternalTracks && audioSource == "imported") {
			stem := strings.TrimSuffix(ch.File, filepath.Ext(ch.File))
			wav1 := filepath.Join(dir, "out", "wav", stem+".wav")
			wav2 := filepath.Join(dir, "out", "wav", fmt.Sprintf("%02d.wav", i+1))
			wavPath := ""
			if fsutil.FileExists(wav1) {
				wavPath = wav1
			} else if fsutil.FileExists(wav2) {
				wavPath = wav2
			}
			if wavPath != "" {
				renderedCount++
				dur = wavDurationMS(wavPath)
				totalDur += dur
			}
		}
		chaptersMeta = append(chaptersMeta, db.BookChapterMeta{
			File:       ch.File,
			Title:      ch.Title,
			DurationMS: dur,
		})
	}

	m4bPath, _, _ := s.ResolveM4BExportPath(slug)
	raPath := findFirstFile(filepath.Join(dir, "out", "readaloud"), ".epub")

	coverPath := validateCoverRef(dir, cfg.Cover)
	if coverPath == "" && existing != nil && strings.HasPrefix(existing.CoverPath, model.CacheCoverPrefix) {
		coverPath = existing.CoverPath
	}

	meta := BookConfig{
		Title:       cfg.Title,
		Subtitle:    cfg.Subtitle,
		Author:      cfg.Author,
		Narrator:    narrator,
		Series:      strings.TrimSpace(cfg.Series),
		SeriesIndex: cfg.SeriesIndex,
		Year:        cfg.Year,
		Genre:       cfg.Genre,
		ISBN:        cfg.ISBN,
		Description: cfg.Description,
		Cover:       coverPath,
		Tags:        textnorm.NormalizeTags(cfg.Tags),
	}
	origin := "managed"
	hidden := false
	missing := false
	if existing != nil {
		if existing.Origin == "external" {
			origin = "external"
		}
		overlayLockedBookFields(&meta, existing, true)
		meta.Cover = validateCoverRef(dir, meta.Cover)
		hidden = existing.Hidden
		missing = existing.Missing
	}

	// Only synthesize external track-level alignment for audio-only external books (never
	// pretend raw external audio tracks are EPUB-aligned chapters when out/alignment.json is absent,
	// and never override explicit audio_source = "tts" set by RevertBookToTTS).
	if !hasAlign && origin == "external" && !hasEPUB && strings.TrimSpace(cfg.AudioSource) != "tts" {
		if extAl, err := s.BuildExternalAlignment(slug); err == nil && extAl != nil && len(extAl.Chapters) > 0 {
			hasAlign = true
			if audioSource == "tts" {
				audioSource = "imported"
			}
			renderedCount = len(extAl.Chapters)
			totalDur = 0
			if len(chaptersMeta) == 0 {
				chaptersMeta = make([]db.BookChapterMeta, 0, len(extAl.Chapters))
				for _, ch := range extAl.Chapters {
					totalDur += ch.DurationMS
					chaptersMeta = append(chaptersMeta, db.BookChapterMeta{
						File: ch.File, Title: ch.Title, DurationMS: ch.DurationMS,
					})
				}
			} else {
				for _, ch := range extAl.Chapters {
					totalDur += ch.DurationMS
				}
			}
		}
	}

	chapterCount := len(cfg.Chapters)
	if chapterCount == 0 && len(chaptersMeta) > 0 {
		chapterCount = len(chaptersMeta)
	}

	row := db.BookRow{
		Slug:             slug,
		Title:            meta.Title,
		Subtitle:         meta.Subtitle,
		Author:           meta.Author,
		Series:           meta.Series,
		SeriesIndex:      meta.SeriesIndex,
		Narrator:         meta.Narrator,
		AudioSource:      audioSource,
		Origin:           origin,
		Year:             meta.Year,
		Genre:            meta.Genre,
		ISBN:             meta.ISBN,
		Description:      meta.Description,
		Voice:            cfg.Voice,
		Lang:             cfg.Lang,
		Speed:            cfg.Speed,
		CoverPath:        meta.Cover,
		EpubSHA256:       epubSHA,
		EpubMD5:          epubMD5,
		EpubPartialMD5:   epubPartialMD5,
		HasEPUB:          hasEPUB,
		EpubExtracted:    epubExtracted,
		IsLegacy:         isLegacy,
		HasScan:          hasScan,
		HasAlignment:     hasAlign,
		HasM4B:           m4bPath != "",
		HasReadaloud:     raPath != "",
		Hidden:           hidden,
		Missing:          missing,
		ChapterCount:     chapterCount,
		RenderedChapters: renderedCount,
		TotalDurationMS:  totalDur,
		ScanUnknowns:     scanUnknowns,
		Tags:             meta.Tags,
		ChaptersMeta:     chaptersMeta,
		AddedAt:          addedAt,
	}
	if existing != nil && existing.UpdatedAt != "" && bookRowUnchanged(*existing, row) && !s.coverModifiedAfter(slug, meta.Cover, existing.UpdatedAt) {
		row.UpdatedAt = existing.UpdatedAt
	}
	if err := s.DB.UpsertBook(row); err != nil {
		return nil, err
	}
	if tracks, tErr := s.DB.ListBookAudioTracks(slug); tErr == nil {
		row.HasExternalAudio = len(tracks) > 0
	}
	if fresh, gErr := s.DB.GetBook(slug); gErr == nil && fresh != nil {
		row.SeriesSlug = fresh.SeriesSlug
		row.LockedFields = fresh.LockedFields
		row.AddedAt = fresh.AddedAt
		row.UpdatedAt = fresh.UpdatedAt
	}
	return &row, nil
}

func (s *Service) GetBookDetail(slug string) (*BookDetail, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	var sources []db.BookSourceRow
	extTrackCount := 0
	if s.DB != nil {
		sources, _ = s.DB.ListBookSourcesForBook(slug)
		if tracks, tErr := s.DB.ListBookAudioTracks(slug); tErr == nil {
			extTrackCount = len(tracks)
		}
	}

	tomlPath := filepath.Join(dir, "book.toml")
	if !fsutil.FileExists(tomlPath) {
		// Unenriched external library book (no sidecar books/<slug>/book.toml yet).
		if s.DB == nil {
			return nil, os.ErrNotExist
		}
		row, err := s.DB.GetBook(slug)
		if err != nil || row == nil {
			return nil, os.ErrNotExist
		}
		cfg := bookConfigFromRow(row, false)
		cfg.Cover = row.CoverPath
		cfg.Chapters = []ChapterConfig{}
		chapters := []ChapterStatus{}
		if !row.HasEPUB {
			if extAl, err := s.BuildExternalAlignment(slug); err == nil && extAl != nil {
				for _, ac := range extAl.Chapters {
					cfg.Chapters = append(cfg.Chapters, ChapterConfig{Title: ac.Title, File: ac.File})
					chapters = append(chapters, ChapterStatus{
						Index:      ac.Index,
						Title:      ac.Title,
						File:       ac.File,
						Stem:       ac.Stem,
						Enabled:    true,
						Rendered:   ac.DurationMS > 0,
						AudioFile:  filepath.Base(ac.Audio),
						DurationMS: ac.DurationMS,
						Segments:   len(ac.Segments),
					})
				}
			}
		}
		prog, _ := s.DB.GetProgress(model.DefaultUserID, slug)
		seriesLinks, _ := s.DB.ListBookSeriesLinksForBook(slug)
		authorLinks, _ := s.DB.ListBookAuthorsForBook(slug)
		return &BookDetail{
			Summary:             *row,
			Config:              cfg,
			Chapters:            chapters,
			AllScripts:          []string{},
			Sources:             sources,
			ExternalAudioTracks: extTrackCount,
			ZeroCopyAligned:     !row.HasEPUB && extTrackCount > 0,
			Progress:            prog,
			SeriesLinks:         seriesLinks,
			Authors:             authorLinks,
		}, nil
	}

	row, err := s.SyncBook(slug)
	if err != nil {
		return nil, err
	}
	cfg, err := ReadBookToml(tomlPath)
	if err != nil {
		return nil, err
	}

	alignByFile := map[string]AlignmentChapter{}
	zeroCopyAligned := false
	if al, err := s.ReadAlignment(slug); err == nil {
		if al.Version >= 2 && (al.Source == "external" || len(al.Tracks) > 0) {
			zeroCopyAligned = true
		}
		for _, ch := range al.Chapters {
			alignByFile[ch.File] = ch
		}
	} else if !row.HasEPUB && row.AudioSource != "tts" {
		if extAl, err := s.BuildExternalAlignment(slug); err == nil && extAl != nil {
			zeroCopyAligned = true
			for _, ch := range extAl.Chapters {
				alignByFile[ch.File] = ch
			}
		}
	}

	scriptCache := make(map[string][]byte, len(cfg.Chapters))
	chapters := make([]ChapterStatus, 0, len(cfg.Chapters))
	for i, ch := range cfg.Chapters {
		stem := strings.TrimSuffix(ch.File, filepath.Ext(ch.File))
		var rawScript []byte
		if ch.File != "" && fsutil.ValidateSlug(ch.File) == nil {
			if raw, rErr := os.ReadFile(filepath.Join(dir, "script", ch.File)); rErr == nil {
				rawScript = raw
				scriptCache[ch.File] = raw
			}
		}
		spines, firstSegID, segRanges := chapterSegmentMetadataFromBytes(rawScript)
		cs := ChapterStatus{
			Index:        i + 1,
			Title:        ch.Title,
			File:         ch.File,
			Stem:         stem,
			Enabled:      true,
			SpineIndices: spines,
			FirstSegID:   firstSegID,
			SegRanges:    segRanges,
		}
		if ac, ok := alignByFile[ch.File]; ok {
			cs.Rendered = ac.DurationMS > 0
			cs.AudioFile = filepath.Base(ac.Audio)
			cs.DurationMS = ac.DurationMS
			cs.Segments = len(ac.Segments)
			cs.MatchPct = ac.MatchPct
		} else {
			wav1 := filepath.Join(dir, "out", "wav", stem+".wav")
			wav2 := filepath.Join(dir, "out", "wav", fmt.Sprintf("%02d.wav", i+1))
			if fsutil.FileExists(wav1) {
				cs.Rendered = true
				cs.DurationMS = wavDurationMS(wav1)
			} else if fsutil.FileExists(wav2) {
				cs.Rendered = true
				cs.DurationMS = wavDurationMS(wav2)
			}
		}
		chapters = append(chapters, cs)
	}

	// List all script files on disk so UI can re-enable disabled chapters.
	allScripts := []string{}
	if entries, err := os.ReadDir(filepath.Join(dir, "script")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				allScripts = append(allScripts, e.Name())
			}
		}
		sort.Strings(allScripts)
	}

	sampleText, sampleSource := extractSampleTextFromScripts(cfg.Chapters, scriptCache)
	prog, _ := s.DB.GetProgress(model.DefaultUserID, slug)
	var seriesLinks []db.BookSeriesLink
	var authorLinks []db.BookAuthorLink
	if s.DB != nil {
		seriesLinks, _ = s.DB.ListBookSeriesLinksForBook(slug)
		authorLinks, _ = s.DB.ListBookAuthorsForBook(slug)
	}
	overlayLockedBookFields(&cfg, row, true)
	m4bPath, pubM4B, pubM4BStale := s.ResolveM4BExportPath(slug)
	pubM4BPath := ""
	if pubM4B {
		pubM4BPath = m4bPath
	}
	return &BookDetail{
		Summary:             *row,
		Config:              cfg,
		Chapters:            chapters,
		AllScripts:          allScripts,
		Sources:             sources,
		ExternalAudioTracks: extTrackCount,
		ZeroCopyAligned:     zeroCopyAligned,
		M4BPath:             m4bPath,
		ReadaloudPath:       findFirstFile(filepath.Join(dir, "out", "readaloud"), ".epub"),
		PublishedM4B:        pubM4B,
		PublishedM4BStale:   pubM4BStale,
		PublishedM4BPath:    pubM4BPath,
		Progress:            prog,
		SampleText:          sampleText,
		SampleSource:        sampleSource,
		SeriesLinks:         seriesLinks,
		Authors:             authorLinks,
	}, nil
}

func (s *Service) coverModifiedAfter(slug, coverPath, updatedAt string) bool {
	if coverPath == "" || strings.TrimSpace(updatedAt) == "" {
		return false
	}
	updatedTS, err := time.Parse(time.RFC3339, strings.TrimSpace(updatedAt))
	if err != nil {
		return false
	}
	coverFile, err := s.ResolveCoverPath(slug, coverPath)
	if err != nil {
		return false
	}
	st, err := os.Stat(coverFile)
	if err != nil || st.IsDir() {
		return false
	}
	return st.ModTime().UTC().Truncate(time.Second).After(updatedTS.UTC())
}

func bookRowUnchanged(existing, next db.BookRow) bool {
	effDesc := textnorm.TruncateRunes(strings.TrimSpace(next.Description), 4000)
	if effDesc == "" {
		effDesc = existing.Description
	}
	effSeries := next.Series
	effSeriesIdx := next.SeriesIndex
	if effSeries == "" {
		effSeries = existing.Series
		effSeriesIdx = existing.SeriesIndex
	}
	effOrigin := next.Origin
	if existing.Origin == "external" {
		effOrigin = "external"
	} else if effOrigin == "" {
		effOrigin = "managed"
	}
	effAudioSource := next.AudioSource
	effHasEPUB := next.HasEPUB
	if effAudioSource == "" {
		effAudioSource = "tts"
		effHasEPUB = !next.IsLegacy
	}
	effSHA := next.EpubSHA256
	if effSHA == "" {
		effSHA = existing.EpubSHA256
	}
	effMD5 := next.EpubMD5
	if effMD5 == "" {
		effMD5 = existing.EpubMD5
	}
	effPartialMD5 := next.EpubPartialMD5
	if effPartialMD5 == "" {
		effPartialMD5 = existing.EpubPartialMD5
	}
	return existing.Title == next.Title &&
		existing.Subtitle == next.Subtitle &&
		existing.Author == next.Author &&
		existing.Series == effSeries &&
		existing.SeriesIndex == effSeriesIdx &&
		existing.Narrator == next.Narrator &&
		existing.AudioSource == effAudioSource &&
		existing.Origin == effOrigin &&
		existing.Year == next.Year &&
		existing.Genre == next.Genre &&
		existing.ISBN == next.ISBN &&
		existing.Description == effDesc &&
		existing.Voice == next.Voice &&
		existing.Lang == next.Lang &&
		existing.Speed == next.Speed &&
		existing.CoverPath == next.CoverPath &&
		existing.EpubSHA256 == effSHA &&
		existing.EpubMD5 == effMD5 &&
		existing.EpubPartialMD5 == effPartialMD5 &&
		existing.HasEPUB == effHasEPUB &&
		existing.EpubExtracted == next.EpubExtracted &&
		existing.IsLegacy == next.IsLegacy &&
		existing.HasScan == next.HasScan &&
		existing.HasAlignment == next.HasAlignment &&
		existing.HasM4B == next.HasM4B &&
		existing.HasReadaloud == next.HasReadaloud &&
		existing.Hidden == next.Hidden &&
		existing.Missing == next.Missing &&
		existing.ChapterCount == next.ChapterCount &&
		existing.RenderedChapters == next.RenderedChapters &&
		existing.TotalDurationMS == next.TotalDurationMS &&
		existing.ScanUnknowns == next.ScanUnknowns &&
		slices.Equal(existing.Tags, next.Tags) &&
		slices.Equal(existing.ChaptersMeta, next.ChaptersMeta)
}

func bookAddedAt(dir string) string {
	var earliest time.Time
	for _, p := range []string{
		filepath.Join(dir, "source"),
		filepath.Join(dir, "segments.json"),
		filepath.Join(dir, "book.toml"),
		dir,
	} {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		mt := st.ModTime().UTC()
		if !mt.IsZero() && (earliest.IsZero() || mt.Before(earliest)) {
			earliest = mt
		}
	}
	if earliest.IsZero() {
		return time.Now().UTC().Format(time.RFC3339)
	}
	return earliest.Format(time.RFC3339)
}
