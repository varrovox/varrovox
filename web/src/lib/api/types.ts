export interface BookProgressSummary {
  chapter_file: string;
  chapter_index: number;
  chapter_title: string;
  sentence_id?: string;
  position_ms: number;
  percent: number;
  finished_at?: string;
  updated_at: string;
}

export interface BookSummary {
  slug: string;
  title: string;
  subtitle: string;
  author: string;
  series?: string;
  series_slug?: string;
  series_index?: number;
  narrator?: string;
  audio_source?: 'tts' | 'imported' | string;
  origin?: 'managed' | 'external' | string;
  year: number;
  genre: string;
  isbn: string;
  locked_fields?: string[];
  voice: string;
  lang: string;
  speed: number;
  cover_path: string;
  has_epub?: boolean;
  epub_extracted?: boolean;
  has_external_audio?: boolean;
  is_legacy: boolean;
  has_scan: boolean;
  has_alignment: boolean;
  has_m4b: boolean;
  has_readaloud: boolean;
  hidden?: boolean;
  dedup_state?: string;
  missing?: boolean;
  chapter_count: number;
  rendered_chapters: number;
  total_duration_ms: number;
  scan_unknowns: number;
  tags: string[];
  added_at: string;
  updated_at: string;
  progress?: BookProgressSummary | null;
}

export interface BookSourceRow {
  id: string;
  book_slug: string;
  root_id: string;
  media_kind: 'epub' | 'audiobook' | string;
  source_path: string;
  fast_fingerprint: string;
  size_bytes: number;
  mtime_ns: number;
  manual_link: boolean;
  missing: boolean;
  scanned_at: string;
}

export interface ScanSummary {
  epubs_indexed: number;
  audiobooks_indexed: number;
  paired_indexed: number;
  unchanged_skipped: number;
  moved_relocated: number;
  missing_marked: number;
  published_skipped: number;
  auto_merged?: number;
  suggestions_created?: number;
  errors: number;
  skipped_by_ext?: Record<string, number>;
  duration_ms: number;
}

export interface LibraryRootRow {
  id: string;
  name: string;
  path: string;
  kind: 'ebooks' | 'audiobooks' | 'mixed' | string;
  from_env: boolean;
  enabled: boolean;
  writable: boolean;
  publish_target: boolean;
  exclude_globs: string[];
  status: string;
  last_error?: string;
  last_scan_at?: string;
  last_scan_summary: ScanSummary;
}

export interface PauseConfig {
  heading: number;
  subheading: number;
  paragraph: number;
  section: number;
  chapter_start: number;
  chapter_end: number;
}

export interface ChapterConfig {
  title: string;
  file: string;
}

export interface BookConfig {
  title: string;
  subtitle: string;
  author: string;
  series?: string;
  series_index?: number;
  source_format?: string;
  conversion_warnings?: string[];
  narrator?: string;
  audio_source?: 'tts' | 'imported' | string;
  year: number;
  genre: string;
  language: string;
  isbn: string;
  identifiers: string[];
  description: string;
  cover: string;
  voice: string;
  lang: string;
  speed: number;
  lexicons: string[];
  tags: string[];
  pauses: PauseConfig;
  chapters: ChapterConfig[];
}

export interface SpineSegRange {
  spine: number;
  first_seq: number;
  last_seq: number;
}

export interface ChapterStatus {
  index: number;
  title: string;
  file: string;
  stem: string;
  enabled: boolean;
  rendered: boolean;
  audio_file?: string;
  duration_ms: number;
  segments: number;
  match_pct?: number;
  spine_indices?: number[];
  first_seg_id?: string;
  seg_ranges?: SpineSegRange[];
}

export interface ProgressRow {
  book_slug: string;
  chapter_file: string;
  sentence_id: string;
  position_ms: number;
  percentage?: number;
  device?: string;
  finished_at?: string;
  updated_at: string;
}

export interface MatchSuggestionRow {
  id: string;
  epub_slug: string;
  audio_slug: string;
  score: number;
  reason: string;
  status: 'pending' | 'accepted' | 'rejected' | string;
  created_at: string;
  updated_at: string;
  epub_book?: BookSummary;
  audio_book?: BookSummary;
}

export interface BookSeriesLink {
  book_slug: string;
  series_id: string;
  series_slug: string;
  series_name: string;
  sequence: number;
  sequence_label?: string;
  is_primary: boolean;
  source?: string;
}

export interface BookAuthorLink {
  book_slug: string;
  author_id: string;
  author_slug: string;
  author_name: string;
  role: string;
  position: number;
}

export interface CollectionRow {
  id: string;
  slug: string;
  name: string;
  sort_name: string;
  description?: string;
  cover_path?: string;
  kind: 'manual' | 'universe' | 'catalog' | string;
  collapse_on_shelf: boolean;
  owner_user_id?: string;
  auto_created?: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface SeriesNavSummary {
  series_slug: string;
  series_name: string;
  position: number;
  total: number;
  prev_book?: BookSummary | null;
  next_book?: BookSummary | null;
}

export interface SeriesSummary {
  id: string;
  slug: string;
  name: string;
  sort_name: string;
  description?: string;
  cover_path?: string;
  book_count: number;
  read_count: number;
  in_progress_count: number;
  total_duration_ms: number;
  authors: string[];
  sample_covers: string[];
  sample_book_slugs: string[];
  member_book_slugs: string[];
  next_book_slug?: string;
  next_book_title?: string;
  next_book_sequence?: number;
  next_book_in_progress?: boolean;
  last_read_at?: string;
  latest_added_at?: string;
  tags: string[];
}

export interface SeriesBookEntry {
  book: BookSummary;
  sequence: number;
  sequence_label?: string;
  is_primary: boolean;
}

export interface SeriesDetailResponse {
  series: SeriesSummary;
  books: SeriesBookEntry[];
  collections: CollectionRow[];
}

export interface SeriesOrderSuggestion {
  book_slug: string;
  title: string;
  author: string;
  current_sequence: number;
  suggested_sequence?: number;
  current_year?: number;
  suggested_year?: number;
  matched_title?: string;
  matched_series?: string;
  source?: string;
  confidence?: number;
  status: 'matched' | 'unchanged' | 'series_mismatch' | 'year_only' | 'unmatched' | string;
  note?: string;
}

export interface SeriesOrderPreview {
  series_name: string;
  items: SeriesOrderSuggestion[];
  matched_count: number;
  changed_seq_count: number;
  changed_year_count: number;
  mismatch_count: number;
  unmatched_count: number;
}

export interface CollectionSummary {
  id: string;
  slug: string;
  name: string;
  sort_name: string;
  description?: string;
  cover_path?: string;
  kind: 'manual' | 'universe' | 'catalog' | string;
  collapse_on_shelf: boolean;
  owner_user_id?: string;
  is_shared: boolean;
  can_edit: boolean;
  book_count: number;
  direct_book_count: number;
  series_count: number;
  read_count: number;
  total_duration_ms: number;
  sample_covers: string[];
  member_book_slugs: string[];
  member_series_slugs: string[];
  last_read_at?: string;
  latest_added_at?: string;
  tags: string[];
}

export interface CollectionDetailResponse {
  collection: CollectionSummary;
  series: SeriesSummary[];
  books: BookSummary[];
}

export interface AuthorSummary {
  id: string;
  slug: string;
  name: string;
  sort_name: string;
  bio?: string;
  book_count: number;
  series_count: number;
  read_count: number;
  total_duration_ms: number;
  series_names: string[];
  series_slugs: string[];
  sample_covers: string[];
  member_book_slugs: string[];
}

export interface AuthorDetailResponse {
  author: AuthorSummary;
  series: SeriesSummary[];
  standalone_books: BookSummary[];
  all_books: BookSummary[];
}

export interface CleanupSuggestion {
  id: string;
  kind: 'merge_series' | 'merge_author' | 'swap_narrator' | 'catalog_collection' | string;
  title: string;
  description: string;
  target_slug?: string;
  target_name?: string;
  source_slug?: string;
  source_name?: string;
  book_count?: number;
  book_slugs?: string[];
}

export interface ReorganizeSummary {
  books_updated: number;
  series_assigned: number;
  authors_cleaned: number;
  collections_created: number;
}

export interface MetadataCandidate {
  id: string;
  source: 'audible' | 'apple' | 'openlibrary' | string;
  source_label: string;
  title: string;
  subtitle?: string;
  author?: string;
  narrator?: string;
  series?: string;
  series_index?: number;
  year?: number;
  genre?: string;
  isbn?: string;
  asin?: string;
  ol_work_id?: string;
  description?: string;
  cover_url?: string;
  preview_url?: string;
  duration_min?: number;
  score?: number;
  author_was_narrator?: boolean;
}

export interface MetadataStats {
  total_books: number;
  missing_cover: number;
  missing_author: number;
  missing_narrator: number;
  total_audiobooks: number;
  missing_year: number;
  missing_description: number;
  missing_any: number;
}

export interface BookDetail {
  summary: BookSummary;
  config: BookConfig;
  chapters: ChapterStatus[];
  all_scripts: string[];
  sources?: BookSourceRow[];
  external_audio_tracks?: number;
  zero_copy_aligned?: boolean;
  m4b_path?: string;
  readaloud_path?: string;
  published_m4b?: boolean;
  published_m4b_stale?: boolean;
  published_m4b_path?: string;
  progress?: ProgressRow | null;
  sample_text?: string;
  sample_source?: string;
  series_links?: BookSeriesLink[];
  authors?: BookAuthorLink[];
  collections?: CollectionRow[];
  series_nav?: SeriesNavSummary | null;
}

export interface VoiceOption {
  id: string;
  name?: string;
  label: string;
  lang: string;
  gender?: string;
}

export interface VoicePreviewEntry {
  audio_url: string;
  duration_ms: number;
  phonemes: string;
  voice: string;
  lang: string;
  speed: number;
  text: string;
  raw: boolean;
}

export interface SharedLexiconSummary {
  name: string;
  lang: string;
  count: number;
}

export interface SharedLexiconRecommendation {
  name: string;
  lang: string;
  entry_count: number;
  match_count: number;
  total_occurrences: number;
  sample_words: string[];
}

export interface CurrentUser {
  id: string;
  display_name: string;
  role: 'admin' | 'reader';
  is_admin: boolean;
  allowed_tags: string[];
  can_discover?: boolean;
  env_admin?: boolean;
}

export type AuthMode = 'local' | 'none' | 'cloudflare' | 'proxy';

export interface AuthStatusResponse {
  auth_mode: AuthMode;
  authenticated: boolean;
  setup_required: boolean;
  recovery_required: boolean;
  can_migrate_default?: boolean;
  user?: CurrentUser;
}

export interface AuthInviteInfo {
  valid: boolean;
  user_id: string;
  display_name: string;
  purpose: 'invite' | 'reset';
  expires_at: string;
}

export interface CreatedAuthInvite {
  id: string;
  user_id: string;
  purpose: 'invite' | 'reset';
  expires_at: string;
  invite_url: string;
  token: string;
}

export interface UserRow {
  id: string;
  display_name: string;
  role: 'admin' | 'reader';
  allowed_tags: string[];
  can_discover: boolean;
  discover_override?: boolean | null;
  env_admin?: boolean;
  has_password?: boolean;
  password_updated_at?: string;
  invite_expires_at?: string;
  in_progress_count?: number;
  finished_count?: number;
  last_activity_at?: string;
  created_at: string;
  last_seen_at: string;
}

export interface RemoteWorkerInfo {
  worker_id: string;
  name: string;
  capabilities?: string[];
  state: 'idle' | 'busy' | string;
  active_slug?: string;
  active_chapter?: number;
  last_seen_at: string;
}

export interface ServerMeta {
  voices: VoiceOption[];
  shared_lexicons: SharedLexiconSummary[];
  llm_enabled: boolean;
  llm_provider: string;
  watch_dir_enabled: boolean;
  export_m4b_enabled: boolean;
  export_readaloud_enabled: boolean;
  external_libraries_count?: number;
  pending_matches_count?: number;
  missing_books_count?: number;
  auto_publish_m4b?: boolean;
  discover_enabled?: boolean;
  pending_requests_count?: number;
  unresolved_flags_count?: number;
  gutenberg_catalog_count?: number;
  auth_mode: AuthMode;
  current_user: CurrentUser;
  all_tags: string[];
  all_genres?: string[];
  worker: { running: boolean; pid?: number; idle_sec?: number; mode: string; remote?: RemoteWorkerInfo[] };
  source_url?: string;
}

export interface DiscoverItem {
  id: string;
  title: string;
  author: string;
  year?: number;
  isbn?: string;
  ol_work_id?: string;
  cover_id?: number;
  gutenberg_id?: number;
  cover_url?: string;
  has_free_epub: boolean;
  language?: string;
  subjects?: string[];
  pages?: number;
  requested_by_me?: boolean;
  my_request_id?: string;
  pending_requests?: number;
}

export interface DiscoverSearchResponse {
  query: string;
  items: DiscoverItem[];
  gutenberg_indexed: number;
  openlibrary_failed?: boolean;
}

export interface DiscoverLink {
  id: string;
  label: string;
  kind: 'free' | 'borrow' | 'buy' | 'info';
  url: string;
}

export interface DiscoverDetail extends DiscoverItem {
  description?: string;
  bookshelves?: string[];
  large_cover_url?: string;
  in_library_slug?: string;
  links: DiscoverLink[];
}

export interface BookRequestRow {
  id: string;
  user_id: string;
  user_name: string;
  title: string;
  author: string;
  year: number;
  isbn: string;
  ol_work_id: string;
  gutenberg_id: number;
  cover_url: string;
  note: string;
  status: 'pending' | 'fulfilled' | 'dismissed';
  book_slug: string;
  created_at: string;
  updated_at: string;
  links: DiscoverLink[];
}

export type ClearableJobStatus = 'done' | 'failed' | 'cancelled';

export interface JobRow {
  id: string;
  book_slug: string;
  kind: string;
  status: 'queued' | 'running' | 'done' | 'failed' | 'cancelled';
  params_json: string;
  progress_pct: number;
  progress_msg: string;
  result_json: string;
  error: string;
  priority?: boolean;
  created_at: string;
  started_at: string;
  finished_at: string;
}

export interface ParsedJobParams {
  hasParams: boolean;
  gutenberg_id?: number;
  request_id?: string;
  source_title?: string;
  source_author?: string;
  series_slug?: string;
  slugs: string[];
}

export interface ActiveImportState {
  phase: 'downloading' | 'queued' | 'running';
  pct: number;
  jobId?: string;
}

export interface LexiconEntry {
  word: string;
  ipa?: Record<string, string>;
  ipa_str?: string;
  ph?: Record<string, string>;
  ph_str?: string;
  say?: string;
  respell?: string;
  example?: string;
  note?: string;
  case?: boolean;
}

export interface LexiconDoc {
  name: string;
  lang: string;
  entries: LexiconEntry[];
}

export interface ScanOccurrence {
  chapter_file: string;
  sentence_id: string | null;
  text: string;
  phonemes: string;
  context: string;
}

export interface ScanReport {
  exists?: boolean;
  title?: string;
  voice?: string;
  lang?: string;
  lexicon_entries?: number;
  unknown?: Array<{ word: string; count: number; phonemes: string[]; occurrences: ScanOccurrence[] }>;
  heteronyms?: Array<{
    word: string;
    variants: Array<{ phonemes: string; count: number; occurrences: ScanOccurrence[] }>;
  }>;
  numeric?: Array<{ word: string; count: number; phonemes: string; occurrences: ScanOccurrence[] }>;
  refs?: Array<{ chapter_file: string; sentence_id: string | null; match: string; context: string }>;
  symbols?: Array<{ chapter_file: string; sentence_id: string | null; match: string; context: string }>;
  id_issues?: Array<{ kind: string; id: string; chapter_file: string }>;
}

export interface ScriptSentence {
  seg_id: string;
  kind: string;
  source_text: string;
  script_text: string;
  skipped: boolean;
  modified: boolean;
  spoken_only: boolean;
}

export interface ChapterScriptView {
  chapter_file: string;
  raw_script: string;
  sentences: ScriptSentence[];
}

export interface ProposalRow {
  id: string;
  book_slug: string;
  kind: 'lexicon' | 'sentence_edit' | 'sentence_skip';
  target: string;
  payload_json: string;
  rationale: string;
  status: 'pending' | 'accepted' | 'rejected';
  created_at: string;
}

export interface AlignmentSegment {
  id: string | null;
  kind: string;
  start_ms: number;
  end_ms: number;
  spoken_only?: boolean;
  spine_index?: number;
  spine_href?: string;
}

export interface AlignmentTrack {
  id: string;
  file: string;
  codec?: string;
  duration_ms: number;
  needs_transcode?: boolean;
}

export interface AlignmentClip {
  track_id: string;
  track_file: string;
  track_start_ms: number;
  track_end_ms: number;
  chapter_offset_ms: number;
}

export interface AlignmentChapter {
  index: number;
  title: string;
  file: string;
  stem: string;
  audio: string;
  duration_ms: number;
  match_pct?: number;
  clips?: AlignmentClip[];
  segments: AlignmentSegment[];
}

export interface AlignmentFile {
  version: number;
  source?: 'tts' | 'imported' | 'external' | string;
  narrator?: string;
  voice: string;
  lang: string;
  speed: number;
  tracks?: AlignmentTrack[];
  chapters: AlignmentChapter[];
}

export interface EPUBManifest {
  version: string;
  sizes: Record<string, number>;
  inline: Record<string, string>;
}

export interface AnnotationRow {
  id: string;
  user_id?: string;
  book_slug: string;
  kind: 'highlight' | 'bookmark' | 'pronunciation_flag';
  chapter_file: string;
  sentence_id: string;
  quote_text: string;
  note: string;
  color: string;
  resolved: boolean;
  created_at: string;
  updated_at: string;
}

export interface SayOverride {
  word: string;
  ipa?: Record<string, string>;
  ipa_str?: string;
  ph?: Record<string, string>;
  ph_str?: string;
  say?: string;
  respell?: string;
  case?: boolean;
}

export interface HotfixRequest {
  mode: 'lexicon' | 'sentence' | 'skip';
  chapter_file: string;
  chapter_index: number;
  seg_id: string;
  text?: string;
  lexicon_entry?: LexiconEntry;
  rerender?: boolean;
}

export interface SyncConfig {
  user_id: string;
  sync_token: string;
  opds_url: string;
  kosync_url: string;
  kobo_endpoint: string;
}

export interface APITokenInfo {
  id: string;
  user_id: string;
  name: string;
  token_prefix: string;
  scope: 'read' | 'write';
  created_at: string;
  last_used_at?: string;
  expires_at?: string;
}

export interface CreatedAPIToken extends APITokenInfo {
  token: string;
}

export interface AdminActivityEntry {
  user_id: string;
  user_name: string;
  book_slug: string;
  book_title: string;
  book_subtitle?: string;
  book_series?: string;
  book_author: string;
  cover_path: string;
  book_updated_at: string;
  chapter_file: string;
  chapter_index: number;
  chapter_title: string;
  position_ms: number;
  percent: number;
  device: string;
  mode?: 'reading' | 'listening' | string;
  finished_at?: string;
  updated_at: string;
}

export interface AdminPopularBook {
  book_slug: string;
  title: string;
  subtitle?: string;
  series?: string;
  author: string;
  cover_path: string;
  updated_at: string;
  active_readers: number;
  finished_readers: number;
  total_readers: number;
  last_activity_at: string;
}

export interface AdminPronunciationFlag {
  id: string;
  book_slug: string;
  book_title: string;
  book_subtitle?: string;
  book_series?: string;
  user_id: string;
  user_name: string;
  chapter_file: string;
  chapter_title: string;
  sentence_id: string;
  quote_text: string;
  note: string;
  created_at: string;
}

export interface AdminLibraryStats {
  total_books: number;
  synced_books: number;
  ready_to_sync_books: number;
  ebook_only_books: number;
  audio_only_books: number;
  missing_books: number;
  hidden_books: number;
  total_duration_ms: number;
  series_count: number;
  authors_count: number;
  collections_count: number;
}

export interface AdminSystemInfo {
  auth_mode: AuthMode | string;
  watch_dir_enabled: boolean;
  export_m4b_enabled: boolean;
  export_readaloud_enabled: boolean;
  auto_publish_m4b: boolean;
  discover_enabled: boolean;
  llm_enabled: boolean;
  llm_provider: string;
  worker: { running: boolean; pid?: number; idle_sec?: number; mode: string; remote?: RemoteWorkerInfo[] };
  source_url: string;
}

export interface AdminDashboardResponse {
  active_now: AdminActivityEntry[];
  recent_activity: AdminActivityEntry[];
  popular_books: AdminPopularBook[];
  unresolved_flags: AdminPronunciationFlag[];
  unresolved_flags_count: number;
  library_stats: AdminLibraryStats;
  users_count: number;
  pending_requests_count: number;
  pending_matches_count: number;
  system: AdminSystemInfo;
}

export interface AdminUserActivityResponse {
  user_id: string;
  items: AdminActivityEntry[];
}
