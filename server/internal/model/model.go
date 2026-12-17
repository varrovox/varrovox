package model

type BookChapterMeta struct {
	File       string `json:"file"`
	Title      string `json:"title"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

type BookProgressSummary struct {
	ChapterFile  string `json:"chapter_file"`
	ChapterIndex int    `json:"chapter_index"`
	ChapterTitle string `json:"chapter_title"`
	SentenceID   string `json:"sentence_id,omitempty"`
	PositionMS   int64  `json:"position_ms"`
	Percent      int    `json:"percent"`
	FinishedAt   string `json:"finished_at,omitempty"`
	UpdatedAt    string `json:"updated_at"`
}

type BookRow struct {
	Slug             string               `json:"slug"`
	Title            string               `json:"title"`
	Subtitle         string               `json:"subtitle"`
	Author           string               `json:"author"`
	Series           string               `json:"series,omitempty"`
	SeriesSlug       string               `json:"series_slug,omitempty"`
	SeriesIndex      float64              `json:"series_index,omitempty"`
	Narrator         string               `json:"narrator"`
	AudioSource      string               `json:"audio_source"`
	Origin           string               `json:"origin,omitempty"`
	Year             int                  `json:"year"`
	Genre            string               `json:"genre"`
	ISBN             string               `json:"isbn"`
	Description      string               `json:"-"`
	LockedFields     []string             `json:"locked_fields,omitempty"`
	Voice            string               `json:"voice"`
	Lang             string               `json:"lang"`
	Speed            float64              `json:"speed"`
	CoverPath        string               `json:"cover_path"`
	EpubSHA256       string               `json:"epub_sha256"`
	EpubMD5          string               `json:"epub_md5,omitempty"`
	EpubPartialMD5   string               `json:"epub_partial_md5,omitempty"`
	HasEPUB          bool                 `json:"has_epub"`
	EpubExtracted    bool                 `json:"epub_extracted"`
	HasExternalAudio bool                 `json:"has_external_audio,omitempty"`
	IsLegacy         bool                 `json:"is_legacy"`
	HasScan          bool                 `json:"has_scan"`
	HasAlignment     bool                 `json:"has_alignment"`
	HasM4B           bool                 `json:"has_m4b"`
	HasReadaloud     bool                 `json:"has_readaloud"`
	Hidden           bool                 `json:"hidden,omitempty"`
	DedupState       string               `json:"dedup_state,omitempty"`
	Missing          bool                 `json:"missing,omitempty"`
	ChapterCount     int                  `json:"chapter_count"`
	RenderedChapters int                  `json:"rendered_chapters"`
	TotalDurationMS  int64                `json:"total_duration_ms"`
	ScanUnknowns     int                  `json:"scan_unknowns"`
	Tags             []string             `json:"tags"`
	ChaptersMeta     []BookChapterMeta    `json:"-"`
	AddedAt          string               `json:"added_at"`
	UpdatedAt        string               `json:"updated_at"`
	Progress         *BookProgressSummary `json:"progress,omitempty"`
}

type UserRow struct {
	ID                string   `json:"id"`
	DisplayName       string   `json:"display_name"`
	Role              string   `json:"role"` // "admin" | "reader"
	AllowedTags       []string `json:"allowed_tags"`
	CanDiscover       bool     `json:"can_discover"`
	DiscoverOverride  *bool    `json:"discover_override,omitempty"`
	SyncToken         string   `json:"-"`
	PasswordHash      string   `json:"-"`
	PasswordUpdatedAt string   `json:"password_updated_at,omitempty"`
	HasPassword       bool     `json:"has_password"`
	CreatedAt         string   `json:"created_at"`
	LastSeenAt        string   `json:"last_seen_at"`
}

type SessionRow struct {
	ID         string `json:"id"`
	UserID     string `json:"user_id"`
	TokenHash  string `json:"-"`
	UserAgent  string `json:"user_agent,omitempty"`
	CreatedAt  string `json:"created_at"`
	LastSeenAt string `json:"last_seen_at"`
	ExpiresAt  string `json:"expires_at"`
}

type AuthInviteRow struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id"`
	Purpose   string `json:"purpose"` // "invite" | "reset"
	TokenHash string `json:"-"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	UsedAt    string `json:"used_at,omitempty"`
}

type CurrentUserInfo struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Role        string   `json:"role"`
	IsAdmin     bool     `json:"is_admin"`
	AllowedTags []string `json:"allowed_tags"`
	CanDiscover bool     `json:"can_discover"`
	EnvAdmin    bool     `json:"env_admin,omitempty"`
	TokenID     string   `json:"token_id,omitempty"`
	TokenScope  string   `json:"token_scope,omitempty"`
}

type JobRow struct {
	ID          string `json:"id"`
	BookSlug    string `json:"book_slug"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	ParamsJSON  string `json:"params_json"`
	ProgressPct int    `json:"progress_pct"`
	ProgressMsg string `json:"progress_msg"`
	ResultJSON  string `json:"result_json"`
	Error       string `json:"error"`
	Priority    bool   `json:"priority"`
	Attempts    int    `json:"attempts"`
	CreatedAt   string `json:"created_at"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at"`
}

type ProposalRow struct {
	ID          string `json:"id"`
	BookSlug    string `json:"book_slug"`
	Kind        string `json:"kind"` // lexicon | sentence_edit | sentence_skip
	Target      string `json:"target"`
	PayloadJSON string `json:"payload_json"`
	Rationale   string `json:"rationale"`
	Status      string `json:"status"` // pending | accepted | rejected
	CreatedAt   string `json:"created_at"`
}

type ProgressRow struct {
	UserID           string  `json:"user_id"`
	BookSlug         string  `json:"book_slug"`
	ChapterFile      string  `json:"chapter_file"`
	SentenceID       string  `json:"sentence_id"`
	PositionMS       int64   `json:"position_ms"`
	Percentage       float64 `json:"percentage,omitempty"`
	ExternalProgress string  `json:"external_progress,omitempty"`
	Device           string  `json:"device,omitempty"`
	FinishedAt       string  `json:"finished_at,omitempty"`
	UpdatedAt        string  `json:"updated_at"`
}

type AnnotationRow struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	BookSlug    string `json:"book_slug"`
	Kind        string `json:"kind"` // highlight | bookmark | pronunciation_flag
	ChapterFile string `json:"chapter_file"`
	SentenceID  string `json:"sentence_id"`
	QuoteText   string `json:"quote_text"`
	Note        string `json:"note"`
	Color       string `json:"color"`
	Resolved    bool   `json:"resolved"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type SeriesRow struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	SortName    string `json:"sort_name"`
	NormKey     string `json:"norm_key,omitempty"`
	Description string `json:"description"`
	CoverPath   string `json:"cover_path"`
	AutoCreated bool   `json:"auto_created"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type BookSeriesLink struct {
	BookSlug      string  `json:"book_slug"`
	SeriesID      string  `json:"series_id"`
	SeriesSlug    string  `json:"series_slug"`
	SeriesName    string  `json:"series_name"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	IsPrimary     bool    `json:"is_primary"`
	Source        string  `json:"source,omitempty"`
}

type BookSeriesInput struct {
	SeriesName    string  `json:"series_name"`
	SeriesSlug    string  `json:"series_slug,omitempty"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	IsPrimary     bool    `json:"is_primary"`
}

type SeriesBookOrderEntry struct {
	BookSlug      string  `json:"book_slug"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	Year          *int    `json:"year,omitempty"`
}

type CollectionRow struct {
	ID              string `json:"id"`
	Slug            string `json:"slug"`
	Name            string `json:"name"`
	SortName        string `json:"sort_name"`
	Description     string `json:"description"`
	CoverPath       string `json:"cover_path"`
	Kind            string `json:"kind"` // "manual" | "universe" | "catalog"
	CollapseOnShelf bool   `json:"collapse_on_shelf"`
	OwnerUserID     string `json:"owner_user_id"` // "" = shared
	AutoCreated     bool   `json:"auto_created"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type CollectionItemRow struct {
	CollectionID string `json:"collection_id"`
	ItemType     string `json:"item_type"` // "book" | "series"
	ItemID       string `json:"item_id"`   // book_slug or series_id
	Position     int    `json:"position"`
	AddedAt      string `json:"added_at"`
}

type AuthorRow struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	SortName  string `json:"sort_name"`
	NormKey   string `json:"norm_key,omitempty"`
	Bio       string `json:"bio"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type BookAuthorLink struct {
	BookSlug   string `json:"book_slug"`
	AuthorID   string `json:"author_id"`
	AuthorSlug string `json:"author_slug"`
	AuthorName string `json:"author_name"`
	Role       string `json:"role"` // "author" | "translator" | "editor"
	Position   int    `json:"position"`
}

type BookMetadataUpdate struct {
	Title          *string
	Subtitle       *string
	Author         *string
	Narrator       *string
	Series         *string
	SeriesIndex    *float64
	ClearSeries    bool
	Year           *int
	Genre          *string
	ISBN           *string
	Description    *string
	CoverPath      *string
	Tags           *[]string
	UnlockFields   []string
	SkipFieldLocks bool
}

type MetadataStats struct {
	TotalBooks         int `json:"total_books"`
	MissingCover       int `json:"missing_cover"`
	MissingAuthor      int `json:"missing_author"`
	MissingNarrator    int `json:"missing_narrator"`
	TotalAudiobooks    int `json:"total_audiobooks"`
	MissingYear        int `json:"missing_year"`
	MissingDescription int `json:"missing_description"`
	MissingAny         int `json:"missing_any"`
}

type ScanSummary struct {
	EPUBsIndexed       int            `json:"epubs_indexed"`
	AudiobooksIndexed  int            `json:"audiobooks_indexed"`
	PairedIndexed      int            `json:"paired_indexed"`
	UnchangedSkipped   int            `json:"unchanged_skipped"`
	MovedRelocated     int            `json:"moved_relocated"`
	MissingMarked      int            `json:"missing_marked"`
	PublishedSkipped   int            `json:"published_skipped"`
	AutoMerged         int            `json:"auto_merged,omitempty"`
	SuggestionsCreated int            `json:"suggestions_created,omitempty"`
	Errors             int            `json:"errors"`
	SkippedByExt       map[string]int `json:"skipped_by_ext,omitempty"`
	DurationMS         int64          `json:"duration_ms"`
}

type LibraryRootRow struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Path            string      `json:"path"`
	Kind            string      `json:"kind"` // "ebooks" | "audiobooks" | "mixed"
	FromEnv         bool        `json:"from_env"`
	Enabled         bool        `json:"enabled"`
	Writable        bool        `json:"writable"`
	PublishTarget   bool        `json:"publish_target"`
	ExcludeGlobs    []string    `json:"exclude_globs"`
	Status          string      `json:"status"` // "idle" | "scanning" | "ok" | "offline" | "error"
	LastError       string      `json:"last_error,omitempty"`
	LastScanAt      string      `json:"last_scan_at,omitempty"`
	LastScanSummary ScanSummary `json:"last_scan_summary"`
}

type LibraryScanProgressEvent struct {
	RootID  string       `json:"root_id"`
	Name    string       `json:"name,omitempty"`
	Status  string       `json:"status"` // "scanning" | "ok" | "offline" | "error"
	Error   string       `json:"error,omitempty"`
	Summary *ScanSummary `json:"summary,omitempty"`
}

type BookSourceRow struct {
	ID              string `json:"id"`
	BookSlug        string `json:"book_slug"`
	RootID          string `json:"root_id"`
	MediaKind       string `json:"media_kind"` // "epub" | "audiobook"
	SourcePath      string `json:"source_path"`
	FastFingerprint string `json:"fast_fingerprint"`
	SizeBytes       int64  `json:"size_bytes"`
	MtimeNS         int64  `json:"mtime_ns"`
	ManualLink      bool   `json:"manual_link"`
	Missing         bool   `json:"missing"`
	ScannedAt       string `json:"scanned_at"`
}

type EmbeddedChapterMeta struct {
	Title   string `json:"title"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
}

type BookAudioTrackRow struct {
	BookSlug        string                `json:"book_slug"`
	TrackID         string                `json:"track_id"` // e.g. "t000"
	TrackIndex      int                   `json:"track_index"`
	SourcePath      string                `json:"source_path"`
	Ext             string                `json:"ext"` // e.g. ".mp3", ".m4b"
	Codec           string                `json:"codec"`
	SampleRate      int                   `json:"sample_rate"`
	Channels        int                   `json:"channels"`
	BitRate         int                   `json:"bit_rate"`
	DurationMS      int64                 `json:"duration_ms"`
	TimelineStartMS int64                 `json:"timeline_start_ms"`
	TimelineEndMS   int64                 `json:"timeline_end_ms"`
	Chapters        []EmbeddedChapterMeta `json:"chapters,omitempty"`
	FastFingerprint string                `json:"fast_fingerprint"`
	SizeBytes       int64                 `json:"size_bytes"`
	MtimeNS         int64                 `json:"mtime_ns"`
	NeedsTranscode  bool                  `json:"needs_transcode"`
}

type MatchSuggestionRow struct {
	ID        string  `json:"id"`
	EPUBSlug  string  `json:"epub_slug"`
	AudioSlug string  `json:"audio_slug"`
	Score     float64 `json:"score"`
	Reason    string  `json:"reason"`
	Status    string  `json:"status"` // "pending" | "accepted" | "rejected"
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

type PublishedExportRow struct {
	BookSlug        string `json:"book_slug"`
	Format          string `json:"format"` // "m4b" | "readaloud"
	DestPath        string `json:"dest_path"`
	FastFingerprint string `json:"fast_fingerprint"`
	Stale           bool   `json:"stale"`
	PublishedAt     string `json:"published_at"`
}

type GutenbergEntry struct {
	GutenbergID int    `json:"gutenberg_id"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	Language    string `json:"language"`
	Issued      string `json:"issued"`
	Subjects    string `json:"subjects"`
	Bookshelves string `json:"bookshelves"`
	NormKey     string `json:"-"`
	BaseNormKey string `json:"-"`
}

type BookRequestRow struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	UserName    string `json:"user_name"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	Year        int    `json:"year"`
	ISBN        string `json:"isbn"`
	OLWorkID    string `json:"ol_work_id"`
	GutenbergID int    `json:"gutenberg_id"`
	CoverURL    string `json:"cover_url"`
	Note        string `json:"note"`
	Status      string `json:"status"` // "pending" | "fulfilled" | "dismissed"
	BookSlug    string `json:"book_slug"`
	NormKey     string `json:"-"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type APITokenRow struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	Name        string `json:"name"`
	TokenPrefix string `json:"token_prefix"`
	TokenHash   string `json:"-"`
	Scope       string `json:"scope"` // "read" | "write"
	CreatedAt   string `json:"created_at"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	RevokedAt   string `json:"-"`
}

type VoiceOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Label  string `json:"label"`
	Lang   string `json:"lang"`
	Gender string `json:"gender"`
}

type SeriesSummary struct {
	ID               string   `json:"id"`
	Slug             string   `json:"slug"`
	Name             string   `json:"name"`
	SortName         string   `json:"sort_name"`
	Description      string   `json:"description,omitempty"`
	CoverPath        string   `json:"cover_path,omitempty"`
	BookCount        int      `json:"book_count"`
	ReadCount        int      `json:"read_count"`
	InProgressCount  int      `json:"in_progress_count"`
	TotalDurationMS  int64    `json:"total_duration_ms"`
	Authors          []string `json:"authors"`
	SampleCovers     []string `json:"sample_covers"`
	SampleBookSlugs  []string `json:"sample_book_slugs"`
	MemberBookSlugs  []string `json:"member_book_slugs"`
	NextBookSlug     string   `json:"next_book_slug,omitempty"`
	NextBookTitle    string   `json:"next_book_title,omitempty"`
	NextBookSequence float64  `json:"next_book_sequence,omitempty"`
	NextBookInProg   bool     `json:"next_book_in_progress,omitempty"`
	LastReadAt       string   `json:"last_read_at,omitempty"`
	LatestAddedAt    string   `json:"latest_added_at,omitempty"`
	Tags             []string `json:"tags"`
}

type SeriesBookEntry struct {
	Book          BookRow `json:"book"`
	Sequence      float64 `json:"sequence"`
	SequenceLabel string  `json:"sequence_label,omitempty"`
	IsPrimary     bool    `json:"is_primary"`
}

type SeriesDetailResponse struct {
	Series      SeriesSummary     `json:"series"`
	Books       []SeriesBookEntry `json:"books"`
	Collections []CollectionRow   `json:"collections"`
}

type CollectionSummary struct {
	ID                string   `json:"id"`
	Slug              string   `json:"slug"`
	Name              string   `json:"name"`
	SortName          string   `json:"sort_name"`
	Description       string   `json:"description,omitempty"`
	CoverPath         string   `json:"cover_path,omitempty"`
	Kind              string   `json:"kind"`
	CollapseOnShelf   bool     `json:"collapse_on_shelf"`
	OwnerUserID       string   `json:"owner_user_id,omitempty"`
	IsShared          bool     `json:"is_shared"`
	CanEdit           bool     `json:"can_edit"`
	BookCount         int      `json:"book_count"`
	DirectBookCount   int      `json:"direct_book_count"`
	SeriesCount       int      `json:"series_count"`
	ReadCount         int      `json:"read_count"`
	TotalDurationMS   int64    `json:"total_duration_ms"`
	SampleCovers      []string `json:"sample_covers"`
	MemberBookSlugs   []string `json:"member_book_slugs"`
	MemberSeriesSlugs []string `json:"member_series_slugs"`
	LastReadAt        string   `json:"last_read_at,omitempty"`
	LatestAddedAt     string   `json:"latest_added_at,omitempty"`
	Tags              []string `json:"tags"`
}

type CollectionDetailResponse struct {
	Collection CollectionSummary `json:"collection"`
	Series     []SeriesSummary   `json:"series"`
	Books      []BookRow         `json:"books"`
}

type AuthorSummary struct {
	ID              string   `json:"id"`
	Slug            string   `json:"slug"`
	Name            string   `json:"name"`
	SortName        string   `json:"sort_name"`
	Bio             string   `json:"bio,omitempty"`
	BookCount       int      `json:"book_count"`
	SeriesCount     int      `json:"series_count"`
	ReadCount       int      `json:"read_count"`
	TotalDurationMS int64    `json:"total_duration_ms"`
	SeriesNames     []string `json:"series_names"`
	SeriesSlugs     []string `json:"series_slugs"`
	SampleCovers    []string `json:"sample_covers"`
	MemberBookSlugs []string `json:"member_book_slugs"`
}

type AuthorDetailResponse struct {
	Author          AuthorSummary   `json:"author"`
	Series          []SeriesSummary `json:"series"`
	StandaloneBooks []BookRow       `json:"standalone_books"`
	AllBooks        []BookRow       `json:"all_books"`
}

type BookConfig struct {
	Title              string          `toml:"title" json:"title"`
	Subtitle           string          `toml:"subtitle" json:"subtitle"`
	Author             string          `toml:"author" json:"author"`
	Series             string          `toml:"series,omitempty" json:"series,omitempty"`
	SeriesIndex        float64         `toml:"series_index,omitempty" json:"series_index,omitempty"`
	SourceEPUB         string          `toml:"source_epub,omitempty" json:"source_epub,omitempty"`
	SourceFormat       string          `toml:"source_format,omitempty" json:"source_format,omitempty"`
	ConversionWarnings []string        `toml:"conversion_warnings,omitempty" json:"conversion_warnings,omitempty"`
	Narrator           string          `toml:"narrator,omitempty" json:"narrator"`
	AudioSource        string          `toml:"audio_source,omitempty" json:"audio_source"`
	RawAudioSource     string          `toml:"-" json:"-"`
	Year               int             `toml:"year" json:"year"`
	Genre              string          `toml:"genre" json:"genre"`
	Language           string          `toml:"language" json:"language"`
	ISBN               string          `toml:"isbn" json:"isbn"`
	Identifiers        []string        `toml:"identifiers" json:"identifiers"`
	Description        string          `toml:"description" json:"description"`
	Cover              string          `toml:"cover" json:"cover"`
	Voice              string          `toml:"voice" json:"voice"`
	Lang               string          `toml:"lang" json:"lang"`
	Speed              float64         `toml:"speed" json:"speed"`
	Lexicons           []string        `toml:"lexicons" json:"lexicons"`
	Tags               []string        `toml:"tags,omitempty" json:"tags"`
	Pauses             PauseConfig     `toml:"pauses" json:"pauses"`
	Chapters           []ChapterConfig `toml:"chapters" json:"chapters"`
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
	CoverPath      *string          `json:"-"`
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
	SeriesSlug string   `json:"series_slug"`
	SeriesName string   `json:"series_name"`
	Position   int      `json:"position"`
	Total      int      `json:"total"`
	PrevBook   *BookRow `json:"prev_book,omitempty"`
	NextBook   *BookRow `json:"next_book,omitempty"`
}

type BookDetail struct {
	Summary             BookRow           `json:"summary"`
	Config              BookConfig        `json:"config"`
	Chapters            []ChapterStatus   `json:"chapters"`
	AllScripts          []string          `json:"all_scripts"`
	Sources             []BookSourceRow   `json:"sources,omitempty"`
	ExternalAudioTracks int               `json:"external_audio_tracks,omitempty"`
	ZeroCopyAligned     bool              `json:"zero_copy_aligned,omitempty"`
	M4BPath             string            `json:"m4b_path,omitempty"`
	ReadaloudPath       string            `json:"readaloud_path,omitempty"`
	PublishedM4B        bool              `json:"published_m4b,omitempty"`
	PublishedM4BStale   bool              `json:"published_m4b_stale,omitempty"`
	PublishedM4BPath    string            `json:"published_m4b_path,omitempty"`
	Progress            *ProgressRow      `json:"progress,omitempty"`
	SampleText          string            `json:"sample_text,omitempty"`
	SampleSource        string            `json:"sample_source,omitempty"`
	SeriesLinks         []BookSeriesLink  `json:"series_links,omitempty"`
	Authors             []BookAuthorLink  `json:"authors,omitempty"`
	Collections         []CollectionRow   `json:"collections,omitempty"`
	SeriesNav           *SeriesNavSummary `json:"series_nav,omitempty"`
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

type SentencePatch struct {
	SegID   string `json:"seg_id"`
	Text    string `json:"text"`
	Skip    bool   `json:"skip"`
	Restore bool   `json:"restore"`
	Raw     string `json:"raw,omitempty"`
}

type CandidateSeriesRef struct {
	Name     string  `json:"name"`
	Sequence float64 `json:"sequence,omitempty"`
}

type MetadataCandidate struct {
	ID                string               `json:"id"`
	Source            string               `json:"source"`       // "audible" | "apple" | "openlibrary"
	SourceLabel       string               `json:"source_label"` // "Audible" | "Apple Books" | "Open Library"
	Title             string               `json:"title"`
	Subtitle          string               `json:"subtitle,omitempty"`
	Author            string               `json:"author,omitempty"`
	Narrator          string               `json:"narrator,omitempty"`
	Series            string               `json:"series,omitempty"`
	SeriesIndex       float64              `json:"series_index,omitempty"`
	SeriesEntries     []CandidateSeriesRef `json:"series_entries,omitempty"`
	Year              int                  `json:"year,omitempty"`
	Genre             string               `json:"genre,omitempty"`
	ISBN              string               `json:"isbn,omitempty"`
	ASIN              string               `json:"asin,omitempty"`
	OLWorkID          string               `json:"ol_work_id,omitempty"`
	Description       string               `json:"description,omitempty"`
	CoverURL          string               `json:"cover_url,omitempty"`
	PreviewURL        string               `json:"preview_url,omitempty"`
	DurationMin       int                  `json:"duration_min,omitempty"`
	Score             float64              `json:"score,omitempty"`
	AuthorWasNarrator bool                 `json:"author_was_narrator,omitempty"`
}

type SeriesOrderBookInput struct {
	BookSlug        string
	Title           string
	Author          string
	CurrentSequence float64
	CurrentYear     int
}

type SeriesOrderSuggestion struct {
	BookSlug          string  `json:"book_slug"`
	Title             string  `json:"title"`
	Author            string  `json:"author"`
	CurrentSequence   float64 `json:"current_sequence"`
	SuggestedSequence float64 `json:"suggested_sequence,omitempty"`
	CurrentYear       int     `json:"current_year,omitempty"`
	SuggestedYear     int     `json:"suggested_year,omitempty"`
	MatchedTitle      string  `json:"matched_title,omitempty"`
	MatchedSeries     string  `json:"matched_series,omitempty"`
	Source            string  `json:"source,omitempty"`
	Confidence        float64 `json:"confidence,omitempty"`
	Status            string  `json:"status"` // "matched" | "unchanged" | "series_mismatch" | "year_only" | "unmatched"
	Note              string  `json:"note,omitempty"`
}

type SeriesOrderPreview struct {
	SeriesName       string                  `json:"series_name"`
	Items            []SeriesOrderSuggestion `json:"items"`
	MatchedCount     int                     `json:"matched_count"`
	ChangedSeqCount  int                     `json:"changed_seq_count"`
	ChangedYearCount int                     `json:"changed_year_count"`
	MismatchCount    int                     `json:"mismatch_count"`
	UnmatchedCount   int                     `json:"unmatched_count"`
}

type AdminActivityEntry struct {
	UserID        string `json:"user_id"`
	UserName      string `json:"user_name"`
	BookSlug      string `json:"book_slug"`
	BookTitle     string `json:"book_title"`
	BookSubtitle  string `json:"book_subtitle,omitempty"`
	BookSeries    string `json:"book_series,omitempty"`
	BookAuthor    string `json:"book_author"`
	CoverPath     string `json:"cover_path"`
	BookUpdatedAt string `json:"book_updated_at"`
	ChapterFile   string `json:"chapter_file"`
	ChapterIndex  int    `json:"chapter_index"`
	ChapterTitle  string `json:"chapter_title"`
	PositionMS    int64  `json:"position_ms"`
	Percent       int    `json:"percent"`
	Device        string `json:"device"`
	Mode          string `json:"mode,omitempty"` // "reading" | "listening"
	FinishedAt    string `json:"finished_at,omitempty"`
	UpdatedAt     string `json:"updated_at"`
}

type AdminPopularBook struct {
	BookSlug        string `json:"book_slug"`
	Title           string `json:"title"`
	Subtitle        string `json:"subtitle,omitempty"`
	Series          string `json:"series,omitempty"`
	Author          string `json:"author"`
	CoverPath       string `json:"cover_path"`
	UpdatedAt       string `json:"updated_at"`
	ActiveReaders   int    `json:"active_readers"`
	FinishedReaders int    `json:"finished_readers"`
	TotalReaders    int    `json:"total_readers"`
	LastActivityAt  string `json:"last_activity_at"`
}

type AdminPronunciationFlag struct {
	ID           string `json:"id"`
	BookSlug     string `json:"book_slug"`
	BookTitle    string `json:"book_title"`
	BookSubtitle string `json:"book_subtitle,omitempty"`
	BookSeries   string `json:"book_series,omitempty"`
	UserID       string `json:"user_id"`
	UserName     string `json:"user_name"`
	ChapterFile  string `json:"chapter_file"`
	ChapterTitle string `json:"chapter_title"`
	SentenceID   string `json:"sentence_id"`
	QuoteText    string `json:"quote_text"`
	Note         string `json:"note"`
	CreatedAt    string `json:"created_at"`
}

type AdminLibraryStats struct {
	TotalBooks       int   `json:"total_books"`
	SyncedBooks      int   `json:"synced_books"`
	ReadyToSyncBooks int   `json:"ready_to_sync_books"`
	EbookOnlyBooks   int   `json:"ebook_only_books"`
	AudioOnlyBooks   int   `json:"audio_only_books"`
	MissingBooks     int   `json:"missing_books"`
	HiddenBooks      int   `json:"hidden_books"`
	TotalDurationMS  int64 `json:"total_duration_ms"`
	SeriesCount      int   `json:"series_count"`
	AuthorsCount     int   `json:"authors_count"`
	CollectionsCount int   `json:"collections_count"`
}

type AdminUserProgressStats struct {
	UserID         string `json:"user_id"`
	InProgress     int    `json:"in_progress_count"`
	Finished       int    `json:"finished_count"`
	LastActivityAt string `json:"last_activity_at,omitempty"`
}
