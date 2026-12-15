package library

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/varrovox/varrovox/server/internal/db"
)

type Service struct {
	BooksDir     string
	LexiconsDir  string
	CacheDir     string
	ExportM4BDir string
	DB           *db.DB
}

type BookConfig struct {
	Title       string          `toml:"title" json:"title"`
	Subtitle    string          `toml:"subtitle" json:"subtitle"`
	Author      string          `toml:"author" json:"author"`
	Series      string          `toml:"series,omitempty" json:"series,omitempty"`
	SeriesIndex float64         `toml:"series_index,omitempty" json:"series_index,omitempty"`
	SourceEPUB         string          `toml:"source_epub,omitempty" json:"source_epub,omitempty"`
	SourceFormat       string          `toml:"source_format,omitempty" json:"source_format,omitempty"`
	ConversionWarnings []string        `toml:"conversion_warnings,omitempty" json:"conversion_warnings,omitempty"`
	Narrator           string          `toml:"narrator,omitempty" json:"narrator"`
	AudioSource    string          `toml:"audio_source,omitempty" json:"audio_source"`
	RawAudioSource string          `toml:"-" json:"-"`
	Year        int             `toml:"year" json:"year"`
	Genre       string          `toml:"genre" json:"genre"`
	Language    string          `toml:"language" json:"language"`
	ISBN        string          `toml:"isbn" json:"isbn"`
	Identifiers []string        `toml:"identifiers" json:"identifiers"`
	Description string          `toml:"description" json:"description"`
	Cover       string          `toml:"cover" json:"cover"`
	Voice       string          `toml:"voice" json:"voice"`
	Lang        string          `toml:"lang" json:"lang"`
	Speed       float64         `toml:"speed" json:"speed"`
	Lexicons    []string        `toml:"lexicons" json:"lexicons"`
	Tags        []string        `toml:"tags,omitempty" json:"tags"`
	Pauses      PauseConfig     `toml:"pauses" json:"pauses"`
	Chapters    []ChapterConfig `toml:"chapters" json:"chapters"`
}

type BookConfigPatch struct {
	Title          *string          `json:"title"`
	Subtitle       *string          `json:"subtitle"`
	Author         *string          `json:"author"`
	Series         *string          `json:"series"`
	SeriesIndex    *float64         `json:"series_index"`
	ClearSeries    bool             `json:"clear_series"`
	Narrator       *string          `json:"narrator"`
	Year           *int             `json:"year"`
	Genre          *string          `json:"genre"`
	ISBN           *string          `json:"isbn"`
	Description    *string          `json:"description"`
	CoverPath      *string          `json:"cover_path"`
	Voice          *string          `json:"voice"`
	Lang           *string          `json:"lang"`
	Speed          *float64         `json:"speed"`
	Lexicons       *[]string        `json:"lexicons"`
	Tags           *[]string        `json:"tags"`
	Pauses         *PauseConfig     `json:"pauses"`
	Chapters       *[]ChapterConfig `json:"chapters"`
	UnlockFields   []string         `json:"unlock_fields"`
	SkipFieldLocks bool             `json:"-"`
}

type PauseConfig struct {
	Heading      float64 `toml:"heading" json:"heading"`
	Subheading   float64 `toml:"subheading" json:"subheading"`
	Paragraph    float64 `toml:"paragraph" json:"paragraph"`
	Section      float64 `toml:"section" json:"section"`
	ChapterStart float64 `toml:"chapter_start" json:"chapter_start"`
	ChapterEnd   float64 `toml:"chapter_end" json:"chapter_end"`
}

type ChapterConfig struct {
	Title string `toml:"title" json:"title"`
	File  string `toml:"file" json:"file"`
}

type AlignmentTrack struct {
	ID             string `json:"id"`
	File           string `json:"file"`
	Codec          string `json:"codec,omitempty"`
	DurationMS     int64  `json:"duration_ms"`
	NeedsTranscode bool   `json:"needs_transcode,omitempty"`
}

type AlignmentClip struct {
	TrackID         string `json:"track_id"`
	TrackFile       string `json:"track_file"`
	TrackStartMS    int64  `json:"track_start_ms"`
	TrackEndMS      int64  `json:"track_end_ms"`
	ChapterOffsetMS int64  `json:"chapter_offset_ms"`
}

type AlignmentFile struct {
	Version    int                `json:"version"`
	Source     string             `json:"source,omitempty"`
	Narrator   string             `json:"narrator,omitempty"`
	SampleRate int                `json:"sample_rate"`
	Voice      string             `json:"voice"`
	Lang       string             `json:"lang"`
	Speed      float64            `json:"speed"`
	Tracks     []AlignmentTrack   `json:"tracks,omitempty"`
	Chapters   []AlignmentChapter `json:"chapters"`
}

type AlignmentChapter struct {
	Index         int                `json:"index"`
	Title         string             `json:"title"`
	File          string             `json:"file"`
	Stem          string             `json:"stem"`
	Audio         string             `json:"audio"`
	WavDurationMS int64              `json:"wav_duration_ms"`
	DurationMS    int64              `json:"duration_ms"`
	MatchPct      float64            `json:"match_pct,omitempty"`
	Clips         []AlignmentClip    `json:"clips,omitempty"`
	Segments      []AlignmentSegment `json:"segments"`
}

type AlignmentSegment struct {
	ID         *string  `json:"id"`
	Kind       string   `json:"kind"`
	StartMS    int64    `json:"start_ms"`
	EndMS      int64    `json:"end_ms"`
	SpokenOnly bool     `json:"spoken_only,omitempty"`
	SpineIndex *int     `json:"spine_index,omitempty"`
	SpineHref  string   `json:"spine_href,omitempty"`
	ExtraIDs   []string `json:"extra_ids,omitempty"`
}

type SpineSegRange struct {
	Spine    int `json:"spine"`
	FirstSeq int `json:"first_seq"`
	LastSeq  int `json:"last_seq"`
}

type ChapterStatus struct {
	Index        int             `json:"index"`
	Title        string          `json:"title"`
	File         string          `json:"file"`
	Stem         string          `json:"stem"`
	Enabled      bool            `json:"enabled"`
	Rendered     bool            `json:"rendered"`
	AudioFile    string          `json:"audio_file,omitempty"`
	DurationMS   int64           `json:"duration_ms"`
	Segments     int             `json:"segments"`
	MatchPct     float64         `json:"match_pct,omitempty"`
	SpineIndices []int           `json:"spine_indices,omitempty"`
	FirstSegID   string          `json:"first_seg_id,omitempty"`
	SegRanges    []SpineSegRange `json:"seg_ranges,omitempty"`
}

type SeriesNavSummary struct {
	SeriesSlug string      `json:"series_slug"`
	SeriesName string      `json:"series_name"`
	Position   int         `json:"position"`
	Total      int         `json:"total"`
	PrevBook   *db.BookRow `json:"prev_book,omitempty"`
	NextBook   *db.BookRow `json:"next_book,omitempty"`
}

type BookDetail struct {
	Summary             db.BookRow          `json:"summary"`
	Config              BookConfig          `json:"config"`
	Chapters            []ChapterStatus     `json:"chapters"`
	AllScripts          []string            `json:"all_scripts"`
	Sources             []db.BookSourceRow  `json:"sources,omitempty"`
	ExternalAudioTracks int                 `json:"external_audio_tracks,omitempty"`
	ZeroCopyAligned     bool                `json:"zero_copy_aligned,omitempty"`
	M4BPath             string              `json:"m4b_path,omitempty"`
	ReadaloudPath       string              `json:"readaloud_path,omitempty"`
	PublishedM4B        bool                `json:"published_m4b,omitempty"`
	PublishedM4BStale   bool                `json:"published_m4b_stale,omitempty"`
	PublishedM4BPath    string              `json:"published_m4b_path,omitempty"`
	Progress            *db.ProgressRow     `json:"progress,omitempty"`
	SampleText          string              `json:"sample_text,omitempty"`
	SampleSource        string              `json:"sample_source,omitempty"`
	SeriesLinks         []db.BookSeriesLink `json:"series_links,omitempty"`
	Authors             []db.BookAuthorLink `json:"authors,omitempty"`
	Collections         []db.CollectionRow  `json:"collections,omitempty"`
	SeriesNav           *SeriesNavSummary   `json:"series_nav,omitempty"`
}

type LexiconEntry struct {
	Word    string            `json:"word"`
	IPA     map[string]string `json:"ipa,omitempty"`
	IPAStr  string            `json:"ipa_str,omitempty"`
	PH      map[string]string `json:"ph,omitempty"`
	PHStr   string            `json:"ph_str,omitempty"`
	Say     string            `json:"say,omitempty"`
	Respell string            `json:"respell,omitempty"`
	Example string            `json:"example,omitempty"`
	Note    string            `json:"note,omitempty"`
	Case    bool              `json:"case,omitempty"`
}

type LexiconDoc struct {
	Name    string         `json:"name"`
	Lang    string         `json:"lang"`
	Entries []LexiconEntry `json:"entries"`
}

type SharedLexiconSummary struct {
	Name  string `json:"name"`
	Lang  string `json:"lang"`
	Count int    `json:"count"`
}

type ScriptSentence struct {
	SegID      string `json:"seg_id"`
	Kind       string `json:"kind"`
	SourceText string `json:"source_text"`
	ScriptText string `json:"script_text"`
	Skipped    bool   `json:"skipped"`
	Modified   bool   `json:"modified"`
	SpokenOnly bool   `json:"spoken_only"`
}

type ChapterScriptView struct {
	ChapterFile string           `json:"chapter_file"`
	RawScript   string           `json:"raw_script"`
	Sentences   []ScriptSentence `json:"sentences"`
}

var (
	segIDPrefixRe  = regexp.MustCompile(`^\[([A-Za-z]\d+-[A-Za-z]\d+(?:,[A-Za-z]\d+-[A-Za-z]\d+)*)\](?:\s+|$)`)
	segIDBracketRe = regexp.MustCompile(`(?m)^(?:#+\s*|>\s*)?\[([^\]]+)\]`)
	segIDItemRe    = regexp.MustCompile(`p(\d+)-s(\d+)`)
	safeSlugRe     = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	inlineLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	htmlCommentRe  = regexp.MustCompile(`(?s)<!--.*?-->`)
	multiSpaceRe   = regexp.MustCompile(`\s+`)
)

func chapterSegmentMetadata(scriptPath string) ([]int, string, []SpineSegRange) {
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, "", nil
	}
	rangesBySpine := map[int]*SpineSegRange{}
	firstSegID := ""
	for _, bm := range segIDBracketRe.FindAllSubmatch(raw, -1) {
		for _, im := range segIDItemRe.FindAllSubmatch(bm[1], -1) {
			var sp, seq int
			if _, err := fmt.Sscanf(string(im[1]), "%d", &sp); err != nil {
				continue
			}
			if _, err := fmt.Sscanf(string(im[2]), "%d", &seq); err != nil {
				continue
			}
			if firstSegID == "" {
				firstSegID = string(im[0])
			}
			r, ok := rangesBySpine[sp]
			if !ok {
				rangesBySpine[sp] = &SpineSegRange{Spine: sp, FirstSeq: seq, LastSeq: seq}
			} else {
				if seq < r.FirstSeq {
					r.FirstSeq = seq
				}
				if seq > r.LastSeq {
					r.LastSeq = seq
				}
			}
		}
	}
	if len(rangesBySpine) == 0 {
		return nil, "", nil
	}
	spines := make([]int, 0, len(rangesBySpine))
	for sp := range rangesBySpine {
		spines = append(spines, sp)
	}
	sort.Ints(spines)
	ranges := make([]SpineSegRange, 0, len(spines))
	for _, sp := range spines {
		ranges = append(ranges, *rangesBySpine[sp])
	}
	return spines, firstSegID, ranges
}

func ValidateSlug(slug string) error {
	if slug == "" || slug == "." || slug == ".." || !safeSlugRe.MatchString(slug) {
		return fmt.Errorf("invalid slug %q", slug)
	}
	return nil
}

func (s *Service) BookDir(slug string) (string, error) {
	if err := ValidateSlug(slug); err != nil {
		return "", err
	}
	return filepath.Join(s.BooksDir, slug), nil
}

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
			// Skip unreadable directories rather than crashing startup
			continue
		}
		keep[e.Name()] = true
	}
	return s.DB.PruneMissingBooks(keep)
}

func (s *Service) SyncBook(slug string) (*db.BookRow, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	cfg, err := readBookToml(filepath.Join(dir, "book.toml"))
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
	epubExtracted := hasOrigEPUB && fileExists(segPath)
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
		if existing != nil && existing.EpubSHA256 != "" {
			epubSHA = existing.EpubSHA256
		} else {
			epubSHA, _ = sha256File(origEPUB)
		}
		if existing != nil && existing.EpubMD5 != "" {
			epubMD5 = existing.EpubMD5
		} else {
			epubMD5, _ = FileMD5(origEPUB)
		}
		if existing != nil && existing.EpubPartialMD5 != "" {
			epubPartialMD5 = existing.EpubPartialMD5
		} else {
			epubPartialMD5, _ = KOReaderPartialMD5(origEPUB)
		}
	}

	addedAt := ""
	if existing != nil && existing.AddedAt != "" {
		addedAt = existing.AddedAt
	} else {
		addedAt = bookAddedAt(dir)
	}

	hasScan := fileExists(filepath.Join(dir, "scan.json"))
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
	hasAlign := fileExists(alignPath)
	renderedCount := 0
	var totalDur int64
	alignDurByFile := map[string]int64{}
	if hasAlign {
		if raw, err := os.ReadFile(alignPath); err == nil {
			var al AlignmentFile
			if json.Unmarshal(raw, &al) == nil {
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
			if fileExists(wav1) {
				wavPath = wav1
			} else if fileExists(wav2) {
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

	coverPath := ""
	if cfg.Cover != "" && isSafeSubpath(dir, cfg.Cover) && fileExists(filepath.Join(dir, cfg.Cover)) {
		coverPath = filepath.ToSlash(filepath.Clean(cfg.Cover))
	} else if existing != nil && strings.HasPrefix(existing.CoverPath, "@cache/covers/") {
		coverPath = existing.CoverPath
	}

	origin := "managed"
	title := cfg.Title
	subtitle := cfg.Subtitle
	author := cfg.Author
	series := strings.TrimSpace(cfg.Series)
	seriesIdx := cfg.SeriesIndex
	year := cfg.Year
	genre := cfg.Genre
	desc := cfg.Description
	tags := normalizeTags(cfg.Tags)
	hidden := false
	missing := false
	if existing != nil {
		if existing.Origin == "external" {
			origin = "external"
		}
		if db.HasLockedField(existing.LockedFields, "title") && existing.Title != "" {
			title = existing.Title
		}
		if db.HasLockedField(existing.LockedFields, "subtitle") {
			subtitle = existing.Subtitle
		}
		if db.HasLockedField(existing.LockedFields, "author") {
			author = existing.Author
		}
		if db.HasLockedField(existing.LockedFields, "narrator") {
			narrator = existing.Narrator
		}
		if db.HasLockedField(existing.LockedFields, "series") {
			series = existing.Series
			seriesIdx = existing.SeriesIndex
		} else if series == "" {
			series = existing.Series
			seriesIdx = existing.SeriesIndex
		}
		if db.HasLockedField(existing.LockedFields, "year") {
			year = existing.Year
		}
		if db.HasLockedField(existing.LockedFields, "genre") {
			genre = existing.Genre
		}
		if db.HasLockedField(existing.LockedFields, "description") {
			desc = existing.Description
		} else if desc == "" {
			desc = existing.Description
		}
		if db.HasLockedField(existing.LockedFields, "tags") {
			tags = existing.Tags
		}
		hidden = existing.Hidden
		missing = existing.Missing
	}

	// Only synthesize external track-level alignment for audio-only external books (never
	// pretend raw external audio tracks are EPUB-aligned chapters when `out/alignment.json` is absent,
	// and never override explicit `audio_source = "tts"` set by RevertBookToTTS).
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
		Title:            title,
		Subtitle:         subtitle,
		Author:           author,
		Series:           series,
		SeriesIndex:      seriesIdx,
		Narrator:         narrator,
		AudioSource:      audioSource,
		Origin:           origin,
		Year:             year,
		Genre:            genre,
		ISBN:             cfg.ISBN,
		Description:      desc,
		Voice:            cfg.Voice,
		Lang:             cfg.Lang,
		Speed:            cfg.Speed,
		CoverPath:        coverPath,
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
		Tags:             tags,
		ChaptersMeta:     chaptersMeta,
		AddedAt:          addedAt,
	}
	if existing != nil && existing.UpdatedAt != "" && bookRowUnchanged(*existing, row) && !s.coverModifiedAfter(slug, coverPath, existing.UpdatedAt) {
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
	effDesc := db.TruncateRunes(strings.TrimSpace(next.Description), 4000)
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
	if !fileExists(tomlPath) {
		// Unenriched external library book (no sidecar books/<slug>/book.toml yet)
		if s.DB == nil {
			return nil, os.ErrNotExist
		}
		row, err := s.DB.GetBook(slug)
		if err != nil || row == nil {
			return nil, os.ErrNotExist
		}
		tags := row.Tags
		if tags == nil {
			tags = []string{}
		}
		voice := row.Voice
		if voice == "" && row.HasEPUB {
			voice = "bm_lewis"
		}
		lang := row.Lang
		if lang == "" && row.HasEPUB {
			lang = "b"
		}
		speed := row.Speed
		if speed <= 0 {
			speed = 1.0
		}
		cfg := BookConfig{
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
			Cover:       row.CoverPath,
			Voice:       voice,
			Lang:        lang,
			Speed:       speed,
			Lexicons:    []string{},
			Tags:        tags,
			Pauses:      DefaultPauseConfig(),
			Chapters:    []ChapterConfig{},
		}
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
		prog, _ := s.DB.GetProgress("default", slug)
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
	cfg, err := readBookToml(tomlPath)
	if err != nil {
		return nil, err
	}

	alignByFile := map[string]AlignmentChapter{}
	zeroCopyAligned := false
	if raw, err := os.ReadFile(filepath.Join(dir, "out", "alignment.json")); err == nil {
		var al AlignmentFile
		if json.Unmarshal(raw, &al) == nil {
			if al.Version >= 2 && (al.Source == "external" || len(al.Tracks) > 0) {
				zeroCopyAligned = true
			}
			for _, ch := range al.Chapters {
				alignByFile[ch.File] = ch
			}
		}
	} else if !row.HasEPUB && row.AudioSource != "tts" {
		if extAl, err := s.BuildExternalAlignment(slug); err == nil && extAl != nil {
			zeroCopyAligned = true
			for _, ch := range extAl.Chapters {
				alignByFile[ch.File] = ch
			}
		}
	}

	enabledMap := map[string]bool{}
	chapters := make([]ChapterStatus, 0, len(cfg.Chapters))
	for i, ch := range cfg.Chapters {
		enabledMap[ch.File] = true
		stem := strings.TrimSuffix(ch.File, filepath.Ext(ch.File))
		spines, firstSegID, segRanges := chapterSegmentMetadata(filepath.Join(dir, "script", ch.File))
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
			if fileExists(wav1) {
				cs.Rendered = true
				cs.DurationMS = wavDurationMS(wav1)
			} else if fileExists(wav2) {
				cs.Rendered = true
				cs.DurationMS = wavDurationMS(wav2)
			}
		}
		chapters = append(chapters, cs)
	}

	// List all script files on disk so UI can re-enable disabled chapters
	allScripts := []string{}
	if entries, err := os.ReadDir(filepath.Join(dir, "script")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				allScripts = append(allScripts, e.Name())
			}
		}
		sort.Strings(allScripts)
	}

	sampleText, sampleSource := extractSampleText(dir, cfg.Chapters)
	prog, _ := s.DB.GetProgress("default", slug)
	var seriesLinks []db.BookSeriesLink
	var authorLinks []db.BookAuthorLink
	if s.DB != nil {
		seriesLinks, _ = s.DB.ListBookSeriesLinksForBook(slug)
		authorLinks, _ = s.DB.ListBookAuthorsForBook(slug)
	}
	// Reflect authoritative locked DB values in Config so UI sees edited series/author/tags consistently.
	if db.HasLockedField(row.LockedFields, "title") && row.Title != "" {
		cfg.Title = row.Title
	}
	if db.HasLockedField(row.LockedFields, "subtitle") {
		cfg.Subtitle = row.Subtitle
	}
	if db.HasLockedField(row.LockedFields, "author") {
		cfg.Author = row.Author
	}
	if db.HasLockedField(row.LockedFields, "narrator") {
		cfg.Narrator = row.Narrator
	}
	if db.HasLockedField(row.LockedFields, "series") {
		cfg.Series = row.Series
		cfg.SeriesIndex = row.SeriesIndex
	}
	if db.HasLockedField(row.LockedFields, "year") {
		cfg.Year = row.Year
	}
	if db.HasLockedField(row.LockedFields, "genre") {
		cfg.Genre = row.Genre
	}
	if db.HasLockedField(row.LockedFields, "description") || (cfg.Description == "" && row.Description != "") {
		cfg.Description = row.Description
	}
	if db.HasLockedField(row.LockedFields, "tags") {
		cfg.Tags = row.Tags
	}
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

func (s *Service) FindExportPaths(slug string) (m4bPath, readaloudPath, mp3Dir string, err error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return "", "", "", err
	}
	m4bPath, _, _ = s.ResolveM4BExportPath(slug)
	readaloudPath = findFirstFile(filepath.Join(dir, "out", "readaloud"), ".epub")
	if firstMP3 := findFirstFile(filepath.Join(dir, "out", "mp3"), ".mp3"); firstMP3 != "" {
		mp3Dir = filepath.Dir(firstMP3)
	}
	return m4bPath, readaloudPath, mp3Dir, nil
}

func (s *Service) DeleteBook(slug string) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	// External books NEVER have their source media deleted from disk: live ones are hidden and
	// sidecar-cleaned; already-missing ones have only their dead DB state and sidecar dir purged.
	if s.DB != nil {
		if existing, err := s.DB.GetBook(slug); err == nil && existing != nil && existing.Origin == "external" {
			if _, statErr := os.Stat(dir); statErr == nil {
				if err := os.RemoveAll(dir); err != nil {
					return fmt.Errorf("remove sidecar directory: %w", err)
				}
			}
			if existing.Missing {
				return s.DB.DeleteBookData(slug)
			}
			return s.DB.SetBookHidden(slug, true)
		}
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return s.DB.DeleteBookData(slug)
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove book directory: %w", err)
	}
	return s.DB.DeleteBookData(slug)
}

func patchTouchesTTSOrScript(patch BookConfigPatch) bool {
	return patch.Voice != nil || patch.Lang != nil || patch.Speed != nil ||
		patch.Lexicons != nil || patch.Pauses != nil || patch.Chapters != nil
}

// EnsureBookToml creates a minimal book.toml sidecar for an unextracted external EPUB so voice
// previews and pre-extraction voice config work seamlessly without marking EpubExtracted true.
func (s *Service) EnsureBookToml(slug string) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	if fileExists(tomlPath) {
		return nil
	}
	if s.DB == nil {
		return os.ErrNotExist
	}
	row, gErr := s.DB.GetBook(slug)
	if gErr != nil || row == nil || row.Origin != "external" || !row.HasEPUB {
		return os.ErrNotExist
	}
	tags := row.Tags
	if tags == nil {
		tags = []string{}
	}
	voice := row.Voice
	if voice == "" {
		voice = "bm_lewis"
	}
	lang := row.Lang
	if lang == "" {
		lang = "b"
	}
	speed := row.Speed
	if speed <= 0 {
		speed = 1.0
	}
	cur := BookConfig{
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
		Pauses:      DefaultPauseConfig(),
	}
	if src, _ := s.DB.GetBookSource(slug, "epub"); src != nil && !src.Missing && IsEPUBExt(src.SourcePath) {
		cur.SourceEPUB = src.SourcePath
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cur); err != nil {
		return err
	}
	return atomicWriteFile(tomlPath, buf.Bytes())
}

func (s *Service) UpdateBookConfig(slug string, patch BookConfigPatch) (*BookDetail, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := readBookToml(tomlPath)
	if err != nil {
		if os.IsNotExist(err) && s.DB != nil {
			if row, gErr := s.DB.GetBook(slug); gErr == nil && row != nil && row.Origin == "external" {
				// Metadata-only edits on unenriched external books save cleanly in SQLite without
				// creating empty sidecar books/<slug>/ directories on disk!
				if !patchTouchesTTSOrScript(patch) {
					upd := db.BookMetadataUpdate{
						Title:          patch.Title,
						Subtitle:       patch.Subtitle,
						Author:         patch.Author,
						Narrator:       patch.Narrator,
						Series:         patch.Series,
						SeriesIndex:    patch.SeriesIndex,
						ClearSeries:    patch.ClearSeries,
						Year:           patch.Year,
						Genre:          patch.Genre,
						ISBN:           patch.ISBN,
						Description:    patch.Description,
						CoverPath:      patch.CoverPath,
						Tags:           patch.Tags,
						UnlockFields:   patch.UnlockFields,
						SkipFieldLocks: patch.SkipFieldLocks,
					}
					if err := s.DB.UpdateBookMetadataInDB(slug, upd); err != nil {
						return nil, err
					}
					return s.GetBookDetail(slug)
				}
				tags := row.Tags
				if tags == nil {
					tags = []string{}
				}
				voice := row.Voice
				if voice == "" && row.HasEPUB {
					voice = "bm_lewis"
				}
				lang := row.Lang
				if lang == "" && row.HasEPUB {
					lang = "b"
				}
				speed := row.Speed
				if speed <= 0 {
					speed = 1.0
				}
				cur = BookConfig{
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
					Pauses:      DefaultPauseConfig(),
				}
				if src, _ := s.DB.GetBookSource(slug, "epub"); src != nil && !src.Missing && IsEPUBExt(src.SourcePath) {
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
		if norm := db.NormalizeISBN(*patch.ISBN); norm != "" {
			cur.ISBN = norm
		} else {
			cur.ISBN = strings.TrimSpace(*patch.ISBN)
		}
	}
	if patch.Description != nil {
		cur.Description = db.TruncateRunes(strings.TrimSpace(*patch.Description), 4000)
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
			if err := ValidateSlug(lex); err != nil {
				return nil, fmt.Errorf("invalid lexicon %q: %w", lex, err)
			}
		}
		cur.Lexicons = *patch.Lexicons
	}
	if patch.Tags != nil {
		cur.Tags = normalizeTags(*patch.Tags)
	}
	if patch.Pauses != nil && *patch.Pauses != (PauseConfig{}) {
		cur.Pauses = *patch.Pauses
	}
	if patch.Chapters != nil && len(*patch.Chapters) > 0 {
		for _, ch := range *patch.Chapters {
			if err := ValidateSlug(ch.File); err != nil {
				return nil, fmt.Errorf("invalid chapter file %q: %w", ch.File, err)
			}
		}
		cur.Chapters = *patch.Chapters
	}

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cur); err != nil {
		return nil, err
	}
	if err := atomicWriteFile(tomlPath, buf.Bytes()); err != nil {
		return nil, err
	}
	if s.DB != nil {
		upd := db.BookMetadataUpdate{
			Title:          patch.Title,
			Subtitle:       patch.Subtitle,
			Author:         patch.Author,
			Narrator:       patch.Narrator,
			Series:         patch.Series,
			SeriesIndex:    patch.SeriesIndex,
			ClearSeries:    patch.ClearSeries || (patch.Series != nil && strings.TrimSpace(*patch.Series) == ""),
			Year:           patch.Year,
			Genre:          patch.Genre,
			ISBN:           patch.ISBN,
			Description:    patch.Description,
			CoverPath:      patch.CoverPath,
			Tags:           patch.Tags,
			UnlockFields:   patch.UnlockFields,
			SkipFieldLocks: patch.SkipFieldLocks,
		}
		_ = s.DB.UpdateBookMetadataInDB(slug, upd)
	}
	return s.GetBookDetail(slug)
}

// SaveBookCover stores validated image bytes for a book without ever modifying external library media.
// Managed books (with a local book.toml) store their cover inside books/<slug>/; unenriched external
// books store their cover under <CacheDir>/covers/ referenced as `@cache/covers/<file>`.
func (s *Service) SaveBookCover(slug string, data []byte, ext string, lockCover bool) (*BookDetail, error) {
	if err := ValidateSlug(slug); err != nil {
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
	if fileExists(tomlPath) {
		fileName := fmt.Sprintf("cover-%s%s", tag, ext)
		dest := filepath.Join(dir, fileName)
		if err := atomicWriteFile(dest, data); err != nil {
			return nil, err
		}
		// Clean up older cover files in this book dir
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() || e.Name() == fileName {
					continue
				}
				lower := strings.ToLower(e.Name())
				if lower == "cover.jpg" || lower == "cover.jpeg" || lower == "cover.png" || lower == "cover.webp" ||
					strings.HasPrefix(lower, "cover-") {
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
		if err := atomicWriteFile(dest, data); err != nil {
			return nil, err
		}
		// Clean up only this book's previous cached cover file (never collides with sibling slugs like dune vs dune-messiah).
		if strings.HasPrefix(prevCoverPath, "@cache/covers/") {
			oldName := strings.TrimPrefix(prevCoverPath, "@cache/covers/")
			if oldName != fileName && ValidateSlug(oldName) == nil && isSafeSubpath(coversRoot, oldName) {
				_ = os.Remove(filepath.Join(coversRoot, oldName))
			}
		}
		coverRef = "@cache/covers/" + fileName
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
	cur, err := readBookToml(tomlPath)
	if err != nil {
		return nil, err
	}
	origPath, origErr := s.ResolveOriginalEPUB(slug)
	hasEPUB := origErr == nil && origPath != "" && fileExists(filepath.Join(dir, "segments.json"))
	if !hasEPUB {
		return nil, fmt.Errorf("audio-only books have no EPUB text to narrate with AI")
	}

	isImported := strings.EqualFold(strings.TrimSpace(cur.AudioSource), "imported")
	if !isImported {
		if raw, err := os.ReadFile(filepath.Join(dir, "out", "alignment.json")); err == nil {
			var al AlignmentFile
			if json.Unmarshal(raw, &al) == nil {
				src := strings.ToLower(strings.TrimSpace(al.Source))
				if src == "imported" || src == "external" {
					isImported = true
				}
			}
		}
	}
	if !isImported {
		return nil, fmt.Errorf("book %q is already using AI narration", slug)
	}

	// Remove imported chapter audio, alignment, transcript cache, source audio, and packaged exports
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
		cur.Voice = "bm_lewis"
	}
	if strings.TrimSpace(cur.Lang) == "" {
		cur.Lang = "b"
	}
	if cur.Speed <= 0 {
		cur.Speed = 1.0
	}

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cur); err != nil {
		return nil, err
	}
	if err := atomicWriteFile(tomlPath, buf.Bytes()); err != nil {
		return nil, err
	}
	return s.GetBookDetail(slug)
}

// AttachExternalAudioOnDisk updates an existing book.toml to audio_source = "imported" and clears
// stale TTS alignment/audio artifacts so SyncBook and book.toml stay consistent after linking an external audiobook.
func (s *Service) AttachExternalAudioOnDisk(slug, narrator string) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return
	}
	tomlPath := filepath.Join(dir, "book.toml")
	cur, err := readBookToml(tomlPath)
	if err != nil {
		return
	}
	// Remove stale TTS alignment/audio so the book cleanly shows "Ready to sync" until aligned.
	alignPath := filepath.Join(dir, "out", "alignment.json")
	if raw, err := os.ReadFile(alignPath); err == nil {
		var al AlignmentFile
		if json.Unmarshal(raw, &al) == nil {
			src := strings.ToLower(strings.TrimSpace(al.Source))
			if src != "external" && src != "imported" {
				_ = os.Remove(alignPath)
				_ = os.RemoveAll(filepath.Join(dir, "out", "audio"))
				_ = os.RemoveAll(filepath.Join(dir, "out", "wav"))
			}
		}
	}
	cur.AudioSource = "imported"
	if strings.TrimSpace(cur.Narrator) == "" && strings.TrimSpace(narrator) != "" {
		cur.Narrator = strings.TrimSpace(narrator)
	}
	var buf bytes.Buffer
	if toml.NewEncoder(&buf).Encode(cur) == nil {
		_ = atomicWriteFile(tomlPath, buf.Bytes())
	}
}

// ClearExternalAlignmentOnDisk removes zero-copy external alignment files and resets book.toml
// audio_source back to "tts" when unlinking an external audiobook from an EPUB book.
func (s *Service) ClearExternalAlignmentOnDisk(slug string) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return
	}
	alignPath := filepath.Join(dir, "out", "alignment.json")
	if raw, err := os.ReadFile(alignPath); err == nil {
		var al AlignmentFile
		if json.Unmarshal(raw, &al) == nil {
			src := strings.ToLower(strings.TrimSpace(al.Source))
			if src == "external" || (src == "imported" && al.Version >= 2) {
				_ = os.Remove(alignPath)
				_ = os.Remove(filepath.Join(dir, "out", "external_tracks.json"))
				_ = os.Remove(filepath.Join(dir, "out", "align_transcript_cache.json"))
				_ = os.RemoveAll(filepath.Join(dir, "out", "audio"))
				_ = os.RemoveAll(filepath.Join(dir, "out", "readaloud"))
			}
		}
	}
	tomlPath := filepath.Join(dir, "book.toml")
	if cur, err := readBookToml(tomlPath); err == nil {
		if strings.EqualFold(strings.TrimSpace(cur.AudioSource), "imported") {
			cur.AudioSource = "tts"
			cur.Narrator = ""
			var buf bytes.Buffer
			if toml.NewEncoder(&buf).Encode(cur) == nil {
				_ = atomicWriteFile(tomlPath, buf.Bytes())
			}
		}
		_, _ = s.SyncBook(slug)
	}
}

// Lexicon reading & writing (book lexicon.toml and shared lexicons/*.toml)

// SeedBundledLexicons copies bundled *.toml shared lexicons (e.g. /app/lexicons in Docker)
// into s.LexiconsDir on first boot when s.LexiconsDir is missing or has no *.toml files yet.
// Existing user lexicons and intentional deletions after first boot are never overwritten.
func (s *Service) SeedBundledLexicons(bundledDir string) (int, error) {
	if s.LexiconsDir == "" || bundledDir == "" {
		return 0, nil
	}
	absSrc, err := filepath.Abs(bundledDir)
	if err != nil {
		return 0, err
	}
	absDst, err := filepath.Abs(s.LexiconsDir)
	if err != nil {
		return 0, err
	}
	if absSrc == absDst {
		return 0, nil
	}
	srcEntries, err := os.ReadDir(absSrc)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if dstEntries, err := os.ReadDir(absDst); err == nil {
		for _, e := range dstEntries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".toml") {
				return 0, nil
			}
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	var toCopy []string
	for _, e := range srcEntries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".toml") {
			toCopy = append(toCopy, e.Name())
		}
	}
	if len(toCopy) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(absDst, 0o755); err != nil {
		return 0, err
	}
	seeded := 0
	for _, name := range toCopy {
		data, err := os.ReadFile(filepath.Join(absSrc, name))
		if err != nil {
			return seeded, err
		}
		dstPath := filepath.Join(absDst, name)
		f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return seeded, err
		}
		_, werr := f.Write(data)
		cerr := f.Close()
		if werr != nil {
			return seeded, werr
		}
		if cerr != nil {
			return seeded, cerr
		}
		seeded++
	}
	return seeded, nil
}

func (s *Service) ListSharedLexicons() ([]SharedLexiconSummary, error) {
	entries, err := os.ReadDir(s.LexiconsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []SharedLexiconSummary{}, nil
		}
		return nil, err
	}
	out := []SharedLexiconSummary{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".toml")
		doc, err := s.ReadLexiconFile(name, filepath.Join(s.LexiconsDir, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, SharedLexiconSummary{Name: name, Lang: doc.Lang, Count: len(doc.Entries)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Service) ReadBookLexicon(slug string) (*LexiconDoc, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "lexicon.toml")
	if !fileExists(path) {
		cfg, _ := readBookToml(filepath.Join(dir, "book.toml"))
		lang := cfg.Lang
		if lang == "" {
			lang = "b"
		}
		return &LexiconDoc{Name: slug, Lang: lang, Entries: []LexiconEntry{}}, nil
	}
	return s.ReadLexiconFile(slug, path)
}

func (s *Service) WriteBookLexicon(slug string, doc LexiconDoc) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return s.WriteLexiconFile(filepath.Join(dir, "lexicon.toml"), doc)
}

func (s *Service) ReadSharedLexicon(name string) (*LexiconDoc, error) {
	if err := ValidateSlug(name); err != nil {
		return nil, err
	}
	return s.ReadLexiconFile(name, filepath.Join(s.LexiconsDir, name+".toml"))
}

func (s *Service) WriteSharedLexicon(name string, doc LexiconDoc) error {
	if err := ValidateSlug(name); err != nil {
		return err
	}
	if err := os.MkdirAll(s.LexiconsDir, 0o755); err != nil {
		return err
	}
	return s.WriteLexiconFile(filepath.Join(s.LexiconsDir, name+".toml"), doc)
}

func (s *Service) ReadLexiconFile(name, path string) (*LexiconDoc, error) {
	raw := map[string]any{}
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, err
	}
	doc := &LexiconDoc{Name: name, Entries: []LexiconEntry{}}
	if l, ok := raw["lang"].(string); ok {
		doc.Lang = l
	}
	keys := make([]string, 0, len(raw))
	for k, v := range raw {
		if k == "lang" {
			continue
		}
		if _, ok := v.(map[string]any); ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := raw[k].(map[string]any)
		e := LexiconEntry{Word: k}
		if v, ok := m["ipa"].(string); ok {
			e.IPAStr = v
		} else if vm, ok := m["ipa"].(map[string]any); ok {
			e.IPA = mapStringString(vm)
		}
		if v, ok := m["ph"].(string); ok {
			e.PHStr = v
		} else if vm, ok := m["ph"].(map[string]any); ok {
			e.PH = mapStringString(vm)
		}
		if v, ok := m["say"].(string); ok {
			e.Say = v
		}
		if v, ok := m["respell"].(string); ok {
			e.Respell = v
		}
		if v, ok := m["example"].(string); ok {
			e.Example = v
		}
		if v, ok := m["note"].(string); ok {
			e.Note = v
		}
		if v, ok := m["case"].(bool); ok {
			e.Case = v
		}
		doc.Entries = append(doc.Entries, e)
	}
	return doc, nil
}

func (s *Service) WriteLexiconFile(path string, doc LexiconDoc) error {
	var b strings.Builder
	if doc.Lang != "" {
		fmt.Fprintf(&b, "lang = %s\n\n", tomlString(doc.Lang))
	}
	// Deduplicate by exact word key (TOML forbids duplicate [word] tables; last wins).
	dedup := make(map[string]LexiconEntry, len(doc.Entries))
	for _, e := range doc.Entries {
		w := strings.TrimSpace(e.Word)
		if w == "" {
			continue
		}
		e.Word = w
		dedup[w] = e
	}
	entries := make([]LexiconEntry, 0, len(dedup))
	for _, e := range dedup {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		li, lj := strings.ToLower(entries[i].Word), strings.ToLower(entries[j].Word)
		if li != lj {
			return li < lj
		}
		return entries[i].Word < entries[j].Word
	})
	for _, e := range entries {
		fmt.Fprintf(&b, "[%s]\n", tomlKey(e.Word))
		if len(e.IPA) > 0 {
			fmt.Fprintf(&b, "ipa = %s\n", inlineTable(e.IPA))
		} else if e.IPAStr != "" {
			fmt.Fprintf(&b, "ipa = %s\n", tomlString(e.IPAStr))
		}
		if len(e.PH) > 0 {
			fmt.Fprintf(&b, "ph = %s\n", inlineTable(e.PH))
		} else if e.PHStr != "" {
			fmt.Fprintf(&b, "ph = %s\n", tomlString(e.PHStr))
		}
		if e.Say != "" {
			fmt.Fprintf(&b, "say = %s\n", tomlString(e.Say))
		}
		if e.Respell != "" {
			fmt.Fprintf(&b, "respell = %s\n", tomlString(e.Respell))
		}
		if e.Case {
			b.WriteString("case = true\n")
		}
		if e.Example != "" {
			fmt.Fprintf(&b, "example = %s\n", tomlString(e.Example))
		}
		if e.Note != "" {
			fmt.Fprintf(&b, "note = %s\n", tomlString(e.Note))
		}
		b.WriteString("\n")
	}
	return atomicWriteFile(path, []byte(b.String()))
}

func (s *Service) UpsertBookLexiconEntry(slug string, entry LexiconEntry) error {
	doc, err := s.ReadBookLexicon(slug)
	if err != nil {
		return err
	}
	entry.Word = strings.TrimSpace(entry.Word)
	replaced := false
	for i, cur := range doc.Entries {
		exactMatch := cur.Word == entry.Word
		ciMatch := !cur.Case && !entry.Case && strings.EqualFold(cur.Word, entry.Word)
		if exactMatch || ciMatch {
			doc.Entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		doc.Entries = append(doc.Entries, entry)
	}
	return s.WriteBookLexicon(slug, *doc)
}

// Chapter script view & surgical sentence patching (preserving [pXXX-sYYYY] anchors)

func (s *Service) ReadChapterScript(slug, chapterFile string) (*ChapterScriptView, error) {
	if err := ValidateSlug(chapterFile); err != nil {
		return nil, err
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	scriptBytes, err := os.ReadFile(filepath.Join(dir, "script", chapterFile))
	if err != nil {
		return nil, err
	}
	sourceBytes, _ := os.ReadFile(filepath.Join(dir, "source", chapterFile))

	srcLines := parseIDLines(string(sourceBytes))
	scrLines := parseIDLines(string(scriptBytes))
	scrByID := map[string]parsedLine{}
	for _, l := range scrLines {
		if l.segID != "" {
			scrByID[l.segID] = l
		}
	}

	view := &ChapterScriptView{
		ChapterFile: chapterFile,
		RawScript:   string(scriptBytes),
		Sentences:   []ScriptSentence{},
	}

	// Preserve spoken-only lines present in script before/among anchored sentences
	seenIDs := map[string]bool{}
	for _, sl := range srcLines {
		if sl.segID == "" {
			continue
		}
		seenIDs[sl.segID] = true
		if cur, ok := scrByID[sl.segID]; ok {
			view.Sentences = append(view.Sentences, ScriptSentence{
				SegID:      sl.segID,
				Kind:       cur.kind,
				SourceText: sl.text,
				ScriptText: cur.text,
				Skipped:    false,
				Modified:   cur.text != sl.text,
			})
		} else {
			view.Sentences = append(view.Sentences, ScriptSentence{
				SegID:      sl.segID,
				Kind:       sl.kind,
				SourceText: sl.text,
				ScriptText: "",
				Skipped:    true,
				Modified:   true,
			})
		}
	}
	// Append any spoken-only lines (or legacy untagged lines) from script
	for _, cl := range scrLines {
		if cl.segID == "" {
			view.Sentences = append(view.Sentences, ScriptSentence{
				Kind:       cl.kind,
				ScriptText: cl.text,
				SpokenOnly: true,
			})
		} else if !seenIDs[cl.segID] {
			view.Sentences = append(view.Sentences, ScriptSentence{
				SegID:      cl.segID,
				Kind:       cl.kind,
				ScriptText: cl.text,
				Modified:   true,
			})
		}
	}
	return view, nil
}

type SentencePatch struct {
	SegID   string `json:"seg_id"`
	Text    string `json:"text"`
	Skip    bool   `json:"skip"`
	Restore bool   `json:"restore"`
	Raw     string `json:"raw,omitempty"` // if set, replaces entire script markdown
}

// lineSegTagSpan returns the byte indices `[start, end)` of the leading `[id1,id2,...]` anchor
// on a script line (after optional `#`, `##`, `>` prefix) and the list of IDs inside it.
func lineSegTagSpan(line string) (int, int, []string, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i < len(line) && (line[i] == '#' || line[i] == '>') {
		ch := line[i]
		for i < len(line) && line[i] == ch {
			i++
		}
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}
	m := segIDPrefixRe.FindStringSubmatchIndex(line[i:])
	if m == nil {
		return 0, 0, nil, false
	}
	ids := strings.Split(line[i+m[2]:i+m[3]], ",")
	// end points just past the closing `]`
	closeBracket := i + m[3] + 1
	return i + m[0], closeBracket, ids, true
}

func lineHasSegID(line, target string) (int, int, bool) {
	s, e, ids, ok := lineSegTagSpan(line)
	if !ok {
		return 0, 0, false
	}
	for _, id := range ids {
		if id == target {
			return s, e, true
		}
	}
	return 0, 0, false
}

func (s *Service) PatchChapterScript(slug, chapterFile string, patch SentencePatch) (*ChapterScriptView, error) {
	if err := ValidateSlug(chapterFile); err != nil || !strings.HasSuffix(strings.ToLower(chapterFile), ".md") {
		return nil, fmt.Errorf("invalid chapter script file %q", chapterFile)
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	scriptPath := filepath.Join(dir, "script", chapterFile)
	if patch.Raw != "" {
		if !fileExists(scriptPath) {
			return nil, fmt.Errorf("script %s not found", chapterFile)
		}
		if err := atomicWriteFile(scriptPath, []byte(patch.Raw)); err != nil {
			return nil, err
		}
		return s.ReadChapterScript(slug, chapterFile)
	}
	if patch.SegID == "" {
		return nil, fmt.Errorf("seg_id or raw is required")
	}

	rawBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(rawBytes), "\n")

	if patch.Restore {
		srcBytes, err := os.ReadFile(filepath.Join(dir, "source", chapterFile))
		if err != nil {
			return nil, err
		}
		srcLines := strings.Split(string(srcBytes), "\n")
		srcIdx := -1
		for i, ln := range srcLines {
			if _, _, ok := lineHasSegID(ln, patch.SegID); ok {
				srcIdx = i
				break
			}
		}
		if srcIdx == -1 {
			return nil, fmt.Errorf("segment %s not found in source", patch.SegID)
		}
		srcLine := srcLines[srcIdx]
		found := false
		for i, ln := range lines {
			if _, _, ok := lineHasSegID(ln, patch.SegID); ok {
				lines[i] = srcLine
				found = true
				break
			}
		}
		if !found {
			// Insert back into original position relative to neighboring source segments.
			insertAt := -1
			for k := srcIdx - 1; k >= 0 && insertAt == -1; k-- {
				if _, _, ids, ok := lineSegTagSpan(srcLines[k]); ok && len(ids) > 0 {
					for i, ln := range lines {
						if _, _, hit := lineHasSegID(ln, ids[0]); hit {
							insertAt = i + 1
							break
						}
					}
				}
			}
			if insertAt == -1 {
				for k := srcIdx + 1; k < len(srcLines) && insertAt == -1; k++ {
					if _, _, ids, ok := lineSegTagSpan(srcLines[k]); ok && len(ids) > 0 {
						for i, ln := range lines {
							if _, _, hit := lineHasSegID(ln, ids[0]); hit {
								insertAt = i
								break
							}
						}
					}
				}
			}
			if insertAt >= 0 && insertAt <= len(lines) {
				lines = append(lines[:insertAt], append([]string{srcLine}, lines[insertAt:]...)...)
			} else {
				lines = append(lines, "", srcLine)
			}
		}
		if err := atomicWriteFile(scriptPath, []byte(strings.Join(lines, "\n"))); err != nil {
			return nil, err
		}
		return s.ReadChapterScript(slug, chapterFile)
	}

	foundIdx := -1
	tagEnd := 0
	for i, ln := range lines {
		if _, endPos, ok := lineHasSegID(ln, patch.SegID); ok {
			foundIdx = i
			tagEnd = endPos
			break
		}
	}
	if foundIdx == -1 {
		return nil, fmt.Errorf("segment %s not found in script %s", patch.SegID, chapterFile)
	}

	if patch.Skip {
		lines = append(lines[:foundIdx], lines[foundIdx+1:]...)
	} else {
		// Preserve markdown prefix (`# `, `## `, `> `) + exact `[seg_id,...]` anchor, and strip embedded newlines.
		prefix := lines[foundIdx][:tagEnd]
		cleanText := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(patch.Text))
		lines[foundIdx] = prefix + " " + cleanText
	}
	if err := atomicWriteFile(scriptPath, []byte(strings.Join(lines, "\n"))); err != nil {
		return nil, err
	}
	return s.ReadChapterScript(slug, chapterFile)
}

// Helpers

type parsedLine struct {
	segID string
	kind  string
	text  string
}

func parseIDLines(md string) []parsedLine {
	out := []parsedLine{}
	for _, raw := range strings.Split(md, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" || strings.HasPrefix(ln, "<!--") || ln == "---" || ln == "***" {
			continue
		}
		kind := "para"
		body := ln
		if strings.HasPrefix(ln, "##") {
			kind = "subheading"
			body = strings.TrimSpace(strings.TrimLeft(ln, "#"))
		} else if strings.HasPrefix(ln, "#") {
			kind = "heading"
			body = strings.TrimSpace(strings.TrimLeft(ln, "#"))
		} else if strings.HasPrefix(ln, ">") {
			kind = "caption"
			body = strings.TrimSpace(strings.TrimPrefix(ln, ">"))
		}
		if m := segIDPrefixRe.FindStringSubmatchIndex(body); m != nil {
			id := strings.Split(body[m[2]:m[3]], ",")[0]
			out = append(out, parsedLine{segID: id, kind: kind, text: strings.TrimSpace(body[m[1]:])})
		} else {
			out = append(out, parsedLine{kind: kind, text: body})
		}
	}
	return out
}

func normalizeAudioSource(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "imported", "paired":
		return "imported"
	default:
		return "tts"
	}
}

// ReadBookToml loads and normalizes a book.toml file.
func ReadBookToml(path string) (BookConfig, error) {
	return readBookToml(path)
}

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

func readBookToml(path string) (BookConfig, error) {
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
	if cfg.Speed <= 0 {
		cfg.Speed = 1.0
	}
	if cfg.Voice == "" && cfg.AudioSource != "imported" {
		cfg.Voice = "bm_lewis"
	}
	if cfg.Lang == "" {
		cfg.Lang = "b"
	}
	if cfg.Lexicons == nil {
		cfg.Lexicons = []string{}
	}
	cfg.Tags = normalizeTags(cfg.Tags)
	if cfg.Identifiers == nil {
		cfg.Identifiers = []string{}
	}
	return cfg, nil
}

func normalizeTags(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		v := strings.ToLower(strings.TrimSpace(t))
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// AtomicWriteFile writes data to a temp file in the destination directory and renames it atomically.
func AtomicWriteFile(path string, data []byte) error {
	return atomicWriteFile(path, data)
}

func atomicWriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".varrovox-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileMD5 computes the full lowercase hex MD5 of a file.
func FileMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// KOReaderPartialMD5 computes KOReader's partial MD5 hash (util.partialMD5):
// reads up to 1024 bytes at offsets 0, 1024, 4096, 16384, ..., 1024<<(2*10).
func KOReaderPartialMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	buf := make([]byte, 1024)
	for i := -1; i <= 10; i++ {
		var offset int64
		if i >= 0 {
			offset = int64(1024) << (2 * uint(i))
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			break
		}
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func findFirstFile(dir, ext string) string {
	var found string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ext) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func mapStringString(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

var bareKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// IsSafeSubpath reports whether rel resolves strictly inside root without traversal.
func IsSafeSubpath(root, rel string) bool {
	return isSafeSubpath(root, rel)
}

func isSafeSubpath(root, rel string) bool {
	if rel == "" || filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) {
		return false
	}
	cleaned := filepath.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return false
	}
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(filepath.Join(root, cleaned))
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.HasPrefix(absTarget, absRoot+string(filepath.Separator))
}

// tomlString encodes s as a strictly valid TOML basic string (avoiding Go %q's \xNN / \a / \v).
func tomlString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlKey(s string) string {
	if bareKeyRe.MatchString(s) {
		return s
	}
	return tomlString(s)
}

func inlineTable(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s = %s", tomlKey(k), tomlString(m[k])))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

var frontMatterTokens = []string{
	"dedication", "copyright", "title page", "half title", "contents",
	"cover", "acknowledg", "bibliography", "timeline", "chronology",
	"maps", "colophon", "epigraph", "also by", "about the author",
	"endnotes", "footnotes", "index",
}

func isFrontMatterChapter(ch ChapterConfig) bool {
	hay := strings.ToLower(ch.Title + " " + ch.File)
	for _, tok := range frontMatterTokens {
		if strings.Contains(hay, tok) {
			return true
		}
	}
	return false
}

// extractSampleText picks a natural 1-3 sentence prose excerpt (~120-280 chars)
// from the book's narration scripts for voice auditioning.
func extractSampleText(dir string, chapters []ChapterConfig) (string, string) {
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
		if ch.File == "" || ValidateSlug(ch.File) != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "script", ch.File))
		if err != nil {
			continue
		}
		paras := extractProseParagraphs(string(raw))
		for i, p := range paras {
			n := utf8.RuneCountInString(p)
			if n >= 60 {
				chosen := p
				// If the first prose paragraph is brief, append the next paragraph to stay in Kokoro's long-context sweet spot.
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
		text = strings.TrimSpace(multiSpaceRe.ReplaceAllString(text, " "))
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
	// Find clean sentence endings (., !, ?) optionally followed by closing quotes/parens.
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

func wavDurationMS(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	var hdr [12]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return 0
	}

	var byteRate uint32
	var dataSize uint32
	for i := 0; i < 32; i++ {
		var chunkHdr [8]byte
		if _, err := io.ReadFull(f, chunkHdr[:]); err != nil {
			break
		}
		id := string(chunkHdr[0:4])
		size := binary.LittleEndian.Uint32(chunkHdr[4:8])
		switch id {
		case "fmt ":
			pad := int64(size % 2)
			if size >= 16 {
				var fmtBuf [16]byte
				if _, err := io.ReadFull(f, fmtBuf[:]); err != nil {
					return 0
				}
				byteRate = binary.LittleEndian.Uint32(fmtBuf[8:12])
				if rem := int64(size-16) + pad; rem > 0 {
					if _, err := f.Seek(rem, io.SeekCurrent); err != nil {
						return 0
					}
				}
			} else if _, err := f.Seek(int64(size)+pad, io.SeekCurrent); err != nil {
				return 0
			}
		case "data":
			dataSize = size
			if byteRate > 0 {
				return int64(dataSize) * 1000 / int64(byteRate)
			}
			skip := int64(size) + int64(size%2)
			if _, err := f.Seek(skip, io.SeekCurrent); err != nil {
				return 0
			}
		default:
			skip := int64(size)
			if skip%2 == 1 {
				skip++
			}
			if _, err := f.Seek(skip, io.SeekCurrent); err != nil {
				return 0
			}
		}
		if byteRate > 0 && dataSize > 0 {
			return int64(dataSize) * 1000 / int64(byteRate)
		}
	}
	return 0
}
