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

export function isImportedBook(b?: { audio_source?: string } | null): boolean {
  return b?.audio_source === 'imported';
}

export function isAudioOnlyBook(b?: { has_epub?: boolean; is_legacy?: boolean; audio_source?: string } | null): boolean {
  return Boolean(b && b.has_epub === false && !b.is_legacy && b.audio_source === 'imported');
}

export function isFinishedBook(b?: { progress?: { finished_at?: string } | null } | null): boolean {
  return Boolean(b?.progress?.finished_at);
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

export const CLIENT_ID =
  typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
    ? crypto.randomUUID()
    : `tab-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;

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

export function bookCoverVersion(updatedAt?: string, coverPath?: string): string {
  const updated = (updatedAt || '').trim();
  const norm = (coverPath || '').trim().replace(/\\/g, '/');
  const slashIdx = norm.lastIndexOf('/');
  const base = slashIdx >= 0 ? norm.slice(slashIdx + 1) : norm;
  const cleanBase = base && base !== '.' && base !== '..' ? base : '';
  if (updated && cleanBase) return `${updated}|${cleanBase}`;
  return updated || cleanBase;
}

export function bookCoverUrl(slug: string, version?: string, coverPath?: string): string {
  const base = `/api/books/${encodeURIComponent(slug)}/cover`;
  const v =
    coverPath !== undefined ? bookCoverVersion(version, coverPath) : (version || '').trim();
  return v ? `${base}?v=${encodeURIComponent(v)}` : base;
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

export function voicePreviewKey(p: {
  voice: string;
  lang: string;
  speed: number;
  text: string;
  raw: boolean;
}): string {
  return `${p.voice}|${p.lang}|${p.speed.toFixed(2)}|${p.raw ? '1' : '0'}|${p.text.trim()}`;
}

export function clampVoiceSpeed(speed: number): number {
  if (!Number.isFinite(speed) || speed <= 0) return 1.0;
  return Math.min(2.0, Math.max(0.5, Math.round(speed * 100) / 100));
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

export interface UserRow {
  id: string;
  display_name: string;
  role: 'admin' | 'reader';
  allowed_tags: string[];
  can_discover: boolean;
  discover_override?: boolean | null;
  env_admin?: boolean;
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
  gutenberg_catalog_count?: number;
  auth_mode: 'none' | 'cloudflare' | 'proxy';
  current_user: CurrentUser;
  all_tags: string[];
  all_genres?: string[];
  worker: { running: boolean; pid?: number; idle_sec?: number; mode: string; remote?: RemoteWorkerInfo[] };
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

export interface ExtractJobMeta {
  gutenberg_id?: number;
  request_id?: string;
  source_title?: string;
  source_author?: string;
}

export interface ActiveImportState {
  phase: 'downloading' | 'queued' | 'running';
  pct: number;
  jobId?: string;
}

export function parseJobParams(job: JobRow): ExtractJobMeta {
  if (!job.params_json) return {};
  try {
    const p = JSON.parse(job.params_json);
    if (!p || typeof p !== 'object') return {};
    return {
      gutenberg_id: typeof p.gutenberg_id === 'number' && p.gutenberg_id > 0 ? p.gutenberg_id : undefined,
      request_id: typeof p.request_id === 'string' && p.request_id ? p.request_id : undefined,
      source_title: typeof p.source_title === 'string' && p.source_title ? p.source_title : undefined,
      source_author: typeof p.source_author === 'string' && p.source_author ? p.source_author : undefined,
    };
  } catch {
    return {};
  }
}

export function formatImportLabel(state: ActiveImportState, long = false): string {
  if (state.phase === 'downloading') return long ? 'Downloading EPUB…' : 'Downloading…';
  if (state.phase === 'queued') return long ? 'Queued for library…' : 'Queued…';
  return state.pct > 0 ? `Importing ${state.pct}%…` : 'Importing…';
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

export interface SegmentsFile {
  version: number;
  epub_version: string;
  opf_path: string;
  title: string;
  author: string;
  spine: Array<{ index: number; id: string; href: string; media_type: string }>;
  segments: Array<{
    id: string;
    spine_index: number;
    spine_href: string;
    block_index: number;
    paragraph_index: number;
    kind: string;
    text: string;
    text_sha1: string;
  }>;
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

export class ApiError extends Error {
  status: number;
  isNetwork: boolean;
  constructor(message: string, status = 0, isNetwork = false) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.isNetwork = isNetwork;
  }
}

export function isNetworkError(err: unknown): boolean {
  if (err instanceof ApiError) return err.isNetwork;
  if (err instanceof TypeError) return true;
  if (typeof navigator !== 'undefined' && !navigator.onLine) return true;
  return false;
}

export function parseApiResponse<T>(status: number, ok: boolean, contentType: string, text: string): T {
  const ct = (contentType || '').toLowerCase();
  const trimmed = (text || '').trimStart();
  const looksHtml =
    ct.includes('text/html') ||
    trimmed.startsWith('<!doctype html') ||
    trimmed.startsWith('<!DOCTYPE html') ||
    trimmed.startsWith('<html');
  if (looksHtml) {
    throw new ApiError(
      'Authentication session expired — please reload and sign in again.',
      status === 200 ? 401 : status,
      false
    );
  }
  let data: any = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    if (ok) {
      throw new ApiError('Unexpected non-JSON response from server', status === 200 ? 502 : status || 502, false);
    }
    data = { error: text };
  }
  if (!ok) {
    throw new ApiError(data?.error || `HTTP ${status}`, status, false);
  }
  return data as T;
}

async function req<T>(url: string, init?: RequestInit): Promise<T> {
  let res: Response;
  try {
    res = await fetch(url, init);
  } catch (e: any) {
    if (e?.name === 'AbortError') throw e;
    throw new ApiError(e?.message || 'Network unavailable', 0, true);
  }
  const text = await res.text();
  return parseApiResponse<T>(res.status, res.ok, res.headers.get('content-type') || '', text);
}

export const api = {
  meta: () => req<ServerMeta>('/api/meta'),
  listBooks: () => req<{ books: BookSummary[] }>('/api/books'),
  syncBooks: () => req<{ books: BookSummary[] }>('/api/books/sync', { method: 'POST' }),
  importBook: (file: File, slug?: string, requestId?: string) => {
    const fd = new FormData();
    fd.append('file', file);
    if (slug) fd.append('slug', slug);
    if (requestId) fd.append('request_id', requestId);
    return req<JobRow>('/api/books/import', { method: 'POST', body: fd });
  },
  getBook: (slug: string) => req<BookDetail>(`/api/books/${encodeURIComponent(slug)}`),
  deleteBook: (slug: string) =>
    req<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}`, { method: 'DELETE' }),
  patchConfig: (
    slug: string,
    config: Partial<BookConfig> & { clear_series?: boolean; unlock_fields?: string[] }
  ) =>
    req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/config`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(config),
    }),
  setBookSeries: (
    slug: string,
    series: Array<{ series_name: string; series_slug?: string; sequence?: number; sequence_label?: string; is_primary?: boolean }>
  ) =>
    req<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}/series`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ series }),
    }),
  bulkOrganizeBooks: (body: {
    slugs: string[];
    action:
      | 'set_series'
      | 'clear_series'
      | 'add_collection'
      | 'remove_collection'
      | 'set_author'
      | 'swap_author_narrator'
      | 'set_genre'
      | 'add_genres'
      | 'remove_genres'
      | 'clear_genre'
      | 'add_tags'
      | 'remove_tags';
    series_name?: string;
    auto_number?: boolean;
    start_index?: number;
    collection_slug?: string;
    collection_name?: string;
    author?: string;
    narrator?: string;
    genre?: string;
    genres?: string[];
    tags?: string[];
  }) =>
    req<{ ok: boolean; updated: number; series_slug?: string; collection_slug?: string }>('/api/books/bulk', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),

  listSeries: () => req<{ series: SeriesSummary[] }>('/api/series'),
  getSeries: (slug: string) => req<SeriesDetailResponse>(`/api/series/${encodeURIComponent(slug)}`),
  createSeries: (body: { name: string; description?: string }) =>
    req<{ id: string; slug: string; name: string }>('/api/series', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  updateSeries: (slug: string, body: { name?: string; description?: string; cover_path?: string }) =>
    req<{ id: string; slug: string; name: string }>(`/api/series/${encodeURIComponent(slug)}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  deleteSeries: (slug: string) =>
    req<{ ok: boolean }>(`/api/series/${encodeURIComponent(slug)}`, { method: 'DELETE' }),
  mergeSeries: (targetSlug: string, sourceSlug: string) =>
    req<{ id: string; slug: string; name: string }>(`/api/series/${encodeURIComponent(targetSlug)}/merge`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source_slug: sourceSlug }),
    }),
  setSeriesBooks: (
    slug: string,
    books: Array<{ book_slug: string; sequence: number; sequence_label?: string; year?: number }>,
    replaceAll = false
  ) =>
    req<{ ok: boolean }>(`/api/series/${encodeURIComponent(slug)}/books`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ books, replace_all: replaceAll }),
    }),
  syncSeriesOrder: (slug: string) =>
    req<SeriesOrderPreview>(`/api/series/${encodeURIComponent(slug)}/sync-order`, {
      method: 'POST',
    }),
  bulkTagSeries: (slug: string, body: { add_tags?: string[]; remove_tags?: string[] }) =>
    req<{ ok: boolean; updated: number }>(`/api/series/${encodeURIComponent(slug)}/tags`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),

  listCollections: () => req<{ collections: CollectionSummary[] }>('/api/collections'),
  getCollection: (slug: string) => req<CollectionDetailResponse>(`/api/collections/${encodeURIComponent(slug)}`),
  createCollection: (body: {
    name: string;
    description?: string;
    kind?: 'manual' | 'universe' | 'catalog';
    collapse_on_shelf?: boolean;
    shared?: boolean;
    book_slugs?: string[];
    series_slugs?: string[];
  }) =>
    req<CollectionRow>('/api/collections', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  updateCollection: (
    slug: string,
    body: {
      name?: string;
      description?: string;
      kind?: 'manual' | 'universe' | 'catalog';
      cover_path?: string;
      collapse_on_shelf?: boolean;
    }
  ) =>
    req<CollectionRow>(`/api/collections/${encodeURIComponent(slug)}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  deleteCollection: (slug: string) =>
    req<{ ok: boolean }>(`/api/collections/${encodeURIComponent(slug)}`, { method: 'DELETE' }),
  addCollectionItems: (slug: string, body: { books?: string[]; series?: string[] }) =>
    req<{ ok: boolean }>(`/api/collections/${encodeURIComponent(slug)}/items`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  removeCollectionItems: (slug: string, body: { books?: string[]; series?: string[] }) =>
    req<{ ok: boolean }>(`/api/collections/${encodeURIComponent(slug)}/items`, {
      method: 'DELETE',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  bulkTagCollection: (slug: string, body: { add_tags?: string[]; remove_tags?: string[] }) =>
    req<{ ok: boolean; updated: number }>(`/api/collections/${encodeURIComponent(slug)}/tags`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),

  listAuthors: () => req<{ authors: AuthorSummary[] }>('/api/authors'),
  getAuthor: (slug: string) => req<AuthorDetailResponse>(`/api/authors/${encodeURIComponent(slug)}`),
  updateAuthor: (slug: string, body: { name?: string; bio?: string }) =>
    req<{ id: string; slug: string; name: string }>(`/api/authors/${encodeURIComponent(slug)}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  mergeAuthor: (targetSlug: string, sourceSlug: string) =>
    req<{ id: string; slug: string; name: string }>(`/api/authors/${encodeURIComponent(targetSlug)}/merge`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ source_slug: sourceSlug }),
    }),
  swapAuthorToNarrator: (slug: string, replacementAuthor: string) =>
    req<{ ok: boolean; updated: number }>(`/api/authors/${encodeURIComponent(slug)}/swap-narrator`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ replacement_author: replacementAuthor }),
    }),

  listCleanupSuggestions: () => req<{ suggestions: CleanupSuggestion[] }>('/api/libraries/cleanup'),
  reorganizeLibraries: () =>
    req<{ ok: boolean; summary: ReorganizeSummary }>('/api/libraries/reorganize', { method: 'POST' }),
  searchBookMetadata: (
    slug: string,
    opts?: { q?: string; author?: string; provider?: 'all' | 'audible' | 'apple' | 'openlibrary' }
  ) => {
    const sp = new URLSearchParams();
    if (opts?.q) sp.set('q', opts.q);
    if (opts?.author) sp.set('author', opts.author);
    if (opts?.provider && opts.provider !== 'all') sp.set('provider', opts.provider);
    const qs = sp.toString();
    return req<{ candidates: MetadataCandidate[] }>(
      `/api/books/${encodeURIComponent(slug)}/metadata/search${qs ? `?${qs}` : ''}`
    );
  },
  enrichMetadataCandidate: (cand: MetadataCandidate) =>
    req<{ candidate: MetadataCandidate }>('/api/metadata/candidate-detail', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(cand),
    }),
  applyBookMetadata: (
    slug: string,
    payload: {
      source?: string;
      asin?: string;
      ol_work_id?: string;
      title?: string;
      subtitle?: string;
      author?: string;
      narrator?: string;
      series?: string;
      series_index?: number;
      year?: number;
      genre?: string;
      isbn?: string;
      description?: string;
      cover_url?: string;
    }
  ) =>
    req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/metadata/apply`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  uploadBookCoverFile: (slug: string, file: File) => {
    const fd = new FormData();
    fd.append('file', file);
    return req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/cover`, {
      method: 'POST',
      body: fd,
    });
  },
  uploadBookCoverURL: (slug: string, url: string) =>
    req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/cover`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url }),
    }),
  getMetadataStats: () => req<MetadataStats>('/api/metadata/stats'),
  startMetadataEnrich: (opts: {
    slugs?: string[];
    series_slug?: string;
    scope?: 'missing_cover' | 'missing_meta' | 'missing_any' | 'all';
    provider?: 'auto' | 'audible' | 'apple' | 'openlibrary';
    overwrite?: boolean;
    fields?: string[];
  }) =>
    req<JobRow>('/api/metadata/enrich', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(opts),
    }),
  fetchBookSummary: (slug: string) =>
    req<{ detail: BookDetail; source: string }>(`/api/books/${encodeURIComponent(slug)}/fetch-summary`, {
      method: 'POST',
    }),
  getScan: (slug: string) => req<ScanReport>(`/api/books/${encodeURIComponent(slug)}/scan`),
  runScan: (slug: string) => req<JobRow>(`/api/books/${encodeURIComponent(slug)}/scan`, { method: 'POST' }),
  getBookLexicon: (slug: string) => req<LexiconDoc>(`/api/books/${encodeURIComponent(slug)}/lexicon`),
  putBookLexicon: (slug: string, doc: LexiconDoc) =>
    req<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}/lexicon`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(doc),
    }),
  getRecommendedLexicons: (slug: string) =>
    req<{ recommendations: SharedLexiconRecommendation[] }>(
      `/api/books/${encodeURIComponent(slug)}/recommended-lexicons`
    ),
  getSharedLexicon: (name: string) => req<LexiconDoc>(`/api/lexicons/${encodeURIComponent(name)}`),
  putSharedLexicon: (name: string, doc: LexiconDoc) =>
    req<{ ok: boolean }>(`/api/lexicons/${encodeURIComponent(name)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(doc),
    }),
  getScript: (slug: string, file: string) =>
    req<ChapterScriptView>(`/api/books/${encodeURIComponent(slug)}/chapters/${encodeURIComponent(file)}/script`),
  patchScript: (
    slug: string,
    file: string,
    patch: { seg_id?: string; text?: string; skip?: boolean; restore?: boolean; raw?: string }
  ) =>
    req<ChapterScriptView>(`/api/books/${encodeURIComponent(slug)}/chapters/${encodeURIComponent(file)}/script`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }),
  say: (
    slug: string,
    body: {
      text: string;
      raw?: boolean;
      voice?: string;
      lang?: string;
      speed?: number;
      override?: SayOverride;
    }
  ) =>
    req<{ phonemes: string; duration_ms: number; audio_url: string }>(`/api/books/${encodeURIComponent(slug)}/say`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  proof: (slug: string, compare = true) =>
    req<{ duration_ms: number; audio_url: string; entries: Array<{ word: string; example: string; phonemes: string }> }>(
      `/api/books/${encodeURIComponent(slug)}/proof?compare=${compare}`,
      { method: 'POST' }
    ),
  startPrep: (slug: string) => req<JobRow>(`/api/books/${encodeURIComponent(slug)}/prep`, { method: 'POST' }),
  listProposals: (slug: string) => req<{ proposals: ProposalRow[] }>(`/api/books/${encodeURIComponent(slug)}/proposals`),
  applyProposal: (slug: string, id: string, action: 'accept' | 'reject') =>
    req<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}/proposals/${encodeURIComponent(id)}/apply`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action }),
    }),
  applyAllProposals: (slug: string, action: 'accept' | 'reject') =>
    req<{ ok: boolean; applied: number; failed: number; proposals: ProposalRow[] }>(
      `/api/books/${encodeURIComponent(slug)}/proposals/apply-all`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action }),
      }
    ),
  startRender: (
    slug: string,
    only?: number[],
    priority = false,
    opts?: { autoPrep?: boolean }
  ) =>
    req<JobRow>(`/api/books/${encodeURIComponent(slug)}/render`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        ...(only && only.length ? { only } : {}),
        priority,
        ...(opts?.autoPrep ? { auto_prep: true } : {}),
      }),
    }),
  initUpload: () =>
    req<{ upload_id: string; max_chunk_bytes: number }>('/api/uploads/init', {
      method: 'POST',
    }),
  deleteUpload: (uploadId: string) =>
    req<{ ok: boolean }>(`/api/uploads/${encodeURIComponent(uploadId)}`, {
      method: 'DELETE',
    }),
  uploadFilesChunked: async (
    files: File[],
    onProgress?: (p: { uploadedBytes: number; totalBytes: number; percent: number; currentFile: string }) => void
  ): Promise<string> => {
    const CHUNK_BYTES = 32 * 1024 * 1024; // 32 MB chunks stay well under Cloudflare's 100 MB request cap
    const { upload_id } = await api.initUpload();
    const totalBytes = files.reduce((acc, f) => acc + Math.max(1, f.size), 0);
    let uploadedBytes = 0;
    try {
      for (const file of files) {
        const size = file.size;
        let offset = 0;
        do {
          const end = Math.min(size, offset + CHUNK_BYTES);
          const slice = file.slice(offset, end);
          const sp = new URLSearchParams({ filename: file.name, offset: String(offset) });
          const res = await fetch(`/api/uploads/${encodeURIComponent(upload_id)}/chunk?${sp.toString()}`, {
            method: 'POST',
            body: slice,
          });
          if (!res.ok) {
            let msg = `${res.status} ${res.statusText}`;
            try {
              const j = await res.json();
              if (j?.error) msg = j.error;
            } catch {}
            throw new ApiError(msg, res.status);
          }
          uploadedBytes += Math.max(size === 0 ? 1 : 0, end - offset);
          offset = end;
          onProgress?.({
            uploadedBytes,
            totalBytes,
            percent: Math.min(100, Math.round((uploadedBytes / Math.max(1, totalBytes)) * 100)),
            currentFile: file.name,
          });
        } while (offset < size);
      }
      return upload_id;
    } catch (e) {
      api.deleteUpload(upload_id).catch(() => {});
      throw e;
    }
  },
  importAudio: (body: {
    upload_id: string;
    slug?: string;
    title?: string;
    source_title?: string;
    author?: string;
    narrator?: string;
    force?: boolean;
  }) =>
    req<JobRow>('/api/books/import-audio', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  alignBook: (slug: string, body: { upload_id?: string; narrator?: string; force?: boolean; use_cache?: boolean }) =>
    req<JobRow>(`/api/books/${encodeURIComponent(slug)}/align`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  bulkAlignBooks: (body: { slugs?: string[]; all_ready?: boolean; force?: boolean; use_cache?: boolean }) =>
    req<{
      ok: boolean;
      queued: number;
      already_active: number;
      already_synced: number;
      skipped: number;
      jobs: JobRow[];
      errors: Array<{ slug: string; error: string }>;
    }>('/api/books/align-bulk', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  revertToTTS: (slug: string) =>
    req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/revert-tts`, {
      method: 'POST',
    }),
  prepareBook: (slug: string) =>
    req<{ ready: boolean; slug?: string; job?: JobRow }>(`/api/books/${encodeURIComponent(slug)}/prepare`, {
      method: 'POST',
    }),
  hideBook: (slug: string) =>
    req<{ ok: boolean; hidden: boolean }>(`/api/books/${encodeURIComponent(slug)}/hide`, {
      method: 'POST',
    }),
  unhideBook: (slug: string) =>
    req<{ ok: boolean; hidden: boolean }>(`/api/books/${encodeURIComponent(slug)}/unhide`, {
      method: 'POST',
    }),
  listMatches: (slug?: string) =>
    req<{ matches: MatchSuggestionRow[] }>(
      `/api/libraries/matches${slug ? `?slug=${encodeURIComponent(slug)}` : ''}`
    ),
  acceptMatch: (id: string, opts?: { sync?: boolean }) =>
    req<{
      ok: boolean;
      epub_slug: string;
      audio_slug: string;
      book?: BookDetail;
      job?: JobRow;
      sync_error?: string;
    }>(`/api/libraries/matches/${encodeURIComponent(id)}/accept`, {
      method: 'POST',
      ...(opts?.sync
        ? { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ sync: true }) }
        : {}),
    }),
  acceptAllMatches: () =>
    req<{ ok: boolean; merged: number; skipped: number; remaining: MatchSuggestionRow[] }>(
      '/api/libraries/matches/accept-all',
      { method: 'POST' }
    ),
  dismissMatch: (id: string) =>
    req<{ ok: boolean; status: string }>(
      `/api/libraries/matches/${encodeURIComponent(id)}/dismiss`,
      { method: 'POST' }
    ),
  linkBook: (slug: string, body: { audio_slug?: string; epub_slug?: string; sync?: boolean }) =>
    req<{
      ok: boolean;
      epub_slug: string;
      audio_slug: string;
      book?: BookDetail;
      job?: JobRow;
      sync_error?: string;
    }>(`/api/books/${encodeURIComponent(slug)}/link`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  unlinkBook: (slug: string) =>
    req<{ ok: boolean; epub_slug: string; audio_slug: string; book?: BookDetail }>(
      `/api/books/${encodeURIComponent(slug)}/unlink`,
      { method: 'POST' }
    ),
  resetExternalBookState: (slug: string) =>
    req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/reset-state`, {
      method: 'POST',
    }),
  listLibraries: () =>
    req<{
      roots: LibraryRootRow[];
      media_root: string;
      auto_publish_m4b: boolean;
      export_m4b_dir: string;
      active_publish_dir?: string;
      active_publish_label?: string;
      hidden_count: number;
      missing_count?: number;
      pending_matches_count?: number;
    }>('/api/libraries'),
  updateLibrarySettings: (body: { auto_publish_m4b: boolean }) =>
    req<{
      ok: boolean;
      auto_publish_m4b: boolean;
      active_publish_dir?: string;
      active_publish_label?: string;
    }>('/api/libraries/settings', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  createLibrary: (body: {
    name?: string;
    path: string;
    kind: 'ebooks' | 'audiobooks' | 'mixed';
    exclude_globs?: string[];
    publish_target?: boolean;
    scan_now?: boolean;
  }) =>
    req<LibraryRootRow>('/api/libraries', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  updateLibrary: (
    id: string,
    body: {
      name?: string;
      kind?: 'ebooks' | 'audiobooks' | 'mixed';
      enabled?: boolean;
      exclude_globs?: string[];
      publish_target?: boolean;
    }
  ) =>
    req<LibraryRootRow>(`/api/libraries/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  deleteLibrary: (id: string) =>
    req<{ ok: boolean }>(`/api/libraries/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  browseLibraryDirs: (path?: string) =>
    req<{
      path: string;
      parent: string;
      media_root: string;
      writable: boolean;
      dirs: Array<{ name: string; path: string }>;
    }>(`/api/libraries/browse${path ? `?path=${encodeURIComponent(path)}` : ''}`),
  listHiddenBooks: () => req<{ books: BookSummary[] }>('/api/libraries/hidden'),
  listMissingBooks: () => req<{ books: BookSummary[] }>('/api/libraries/missing'),
  pruneMissingBooks: (slugs?: string[]) =>
    req<{ ok: boolean; removed: number; skipped: number; remaining: BookSummary[] }>(
      '/api/libraries/missing/prune',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(slugs && slugs.length > 0 ? { slugs } : {}),
      }
    ),
  scanLibraries: (body?: { root_id?: string; sync?: boolean }) =>
    req<{ ok: boolean; status?: string }>('/api/libraries/scan', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}),
    }),
  hotfix: (slug: string, body: HotfixRequest) =>
    req<{ ok: boolean; job?: JobRow | null }>(`/api/books/${encodeURIComponent(slug)}/hotfix`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  getSegments: (slug: string) => req<SegmentsFile>(`/api/books/${encodeURIComponent(slug)}/segments`),
  listAnnotations: (slug: string) =>
    req<{ annotations: AnnotationRow[] }>(`/api/books/${encodeURIComponent(slug)}/annotations`),
  createAnnotation: (
    slug: string,
    body: {
      kind: 'highlight' | 'bookmark' | 'pronunciation_flag';
      chapter_file: string;
      sentence_id: string;
      quote_text: string;
      note?: string;
      color?: string;
    }
  ) =>
    req<AnnotationRow>(`/api/books/${encodeURIComponent(slug)}/annotations`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  updateAnnotation: (
    slug: string,
    id: string,
    body: { note?: string; color?: string; resolved?: boolean }
  ) =>
    req<AnnotationRow>(`/api/books/${encodeURIComponent(slug)}/annotations/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  deleteAnnotation: (slug: string, id: string) =>
    req<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}/annotations/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  startPackage: (
    slug: string,
    opts: { m4b?: boolean; mp3?: boolean; readaloud?: boolean; auto_export?: boolean; publish?: boolean }
  ) =>
    req<JobRow>(`/api/books/${encodeURIComponent(slug)}/package`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(opts),
    }),
  exportToDir: (slug: string, format: 'm4b' | 'readaloud') =>
    req<{ exported_to: string }>(`/api/books/${encodeURIComponent(slug)}/export-dir`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ format }),
    }),
  getAlignment: (slug: string) => req<AlignmentFile>(`/api/books/${encodeURIComponent(slug)}/alignment`),
  getEPUBManifest: (slug: string, signal?: AbortSignal) =>
    req<{ version: string; sizes: Record<string, number>; inline: Record<string, string> }>(
      `/api/books/${encodeURIComponent(slug)}/epub/manifest`,
      signal ? { signal } : undefined
    ),
  getProgress: (slug: string) => req<{ progress: ProgressRow | null }>(`/api/books/${encodeURIComponent(slug)}/progress`),
  putProgress: (
    slug: string,
    p: {
      chapter_file: string;
      sentence_id: string;
      position_ms: number;
      finished?: boolean;
      finished_at?: string;
      updated_at?: string;
      only_if_newer?: boolean;
    }
  ) =>
    req<{ ok: boolean; skipped?: boolean; progress?: ProgressRow | null }>(
      `/api/books/${encodeURIComponent(slug)}/progress`,
      {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...p, client_id: CLIENT_ID }),
      }
    ),
  deleteProgress: (slug: string) =>
    req<{ ok: boolean; progress: null }>(
      `/api/books/${encodeURIComponent(slug)}/progress?client_id=${encodeURIComponent(CLIENT_ID)}`,
      { method: 'DELETE' }
    ),
  listJobs: () => req<{ jobs: JobRow[] }>('/api/jobs'),
  retryJob: (id: string) => req<JobRow>(`/api/jobs/${encodeURIComponent(id)}/retry`, { method: 'POST' }),
  cancelJob: (id: string) => req<{ ok: boolean }>(`/api/jobs/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  cancelQueuedJobs: () =>
    req<{ ok: boolean; cancelled: number }>('/api/jobs/cancel-queued', { method: 'POST' }),
  removeJob: (id: string) =>
    req<{ ok: boolean }>(`/api/jobs/${encodeURIComponent(id)}/remove`, { method: 'POST' }),
  clearJobs: (statuses?: readonly ClearableJobStatus[]) => {
    const q =
      statuses && statuses.length > 0
        ? `?status=${encodeURIComponent(statuses.join(','))}`
        : '';
    return req<{ ok: boolean; removed: number }>(`/api/jobs${q}`, { method: 'DELETE' });
  },
  listUsers: () => req<{ users: UserRow[]; all_tags: string[]; auth_mode: string }>('/api/users'),
  upsertUser: (u: {
    id: string;
    display_name: string;
    role: 'admin' | 'reader';
    allowed_tags: string[];
    can_discover?: boolean | null;
  }) =>
    req<UserRow>('/api/users', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(u),
    }),
  deleteUser: (id: string) => req<{ ok: boolean }>(`/api/users/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  discoverSearch: (q: string, signal?: AbortSignal, source?: 'all' | 'gutenberg' | 'openlibrary') => {
    const sp = new URLSearchParams({ q });
    if (source && source !== 'all') sp.set('source', source);
    return req<DiscoverSearchResponse>(`/api/discover/search?${sp.toString()}`, { signal });
  },
  discoverDetail: (
    params: {
      ol_work_id?: string;
      gutenberg_id?: number;
      cover_id?: number;
      title?: string;
      author?: string;
      year?: number;
      isbn?: string;
      pages?: number;
    },
    signal?: AbortSignal
  ) => {
    const sp = new URLSearchParams();
    if (params.ol_work_id) sp.set('ol_work_id', params.ol_work_id);
    if (params.gutenberg_id) sp.set('gutenberg_id', String(params.gutenberg_id));
    if (params.cover_id) sp.set('cover_id', String(params.cover_id));
    if (params.title) sp.set('title', params.title);
    if (params.author) sp.set('author', params.author);
    if (params.year) sp.set('year', String(params.year));
    if (params.isbn) sp.set('isbn', params.isbn);
    if (params.pages) sp.set('pages', String(params.pages));
    return req<DiscoverDetail>(`/api/discover/detail?${sp.toString()}`, { signal });
  },
  discoverImport: (body: { gutenberg_id: number; title?: string; author?: string; request_id?: string }) =>
    req<JobRow>('/api/discover/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  syncDiscoverCatalog: () => req<{ ok: boolean }>('/api/discover/sync-catalog', { method: 'POST' }),

  listRequests: () => req<{ requests: BookRequestRow[]; pending_count: number }>('/api/requests'),
  createRequest: (body: {
    title: string;
    author?: string;
    year?: number;
    isbn?: string;
    ol_work_id?: string;
    gutenberg_id?: number;
    cover_url?: string;
    note?: string;
  }) =>
    req<BookRequestRow>('/api/requests', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  updateRequest: (id: string, body: { status: 'pending' | 'fulfilled' | 'dismissed'; book_slug?: string }) =>
    req<BookRequestRow>(`/api/requests/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
  deleteRequest: (id: string) =>
    req<{ ok: boolean }>(`/api/requests/${encodeURIComponent(id)}`, { method: 'DELETE' }),
};

const JOB_KIND_LABELS: Record<string, [active: string, noun: string]> = {
  extract: ['Importing', 'Import'],
  import_audio: ['Importing audiobook', 'Audiobook import'],
  align: ['Syncing audiobook', 'Audiobook sync'],
  scan: ['Checking pronunciation', 'Pronunciation check'],
  prep_ai: ['Preparing text', 'Text prep'],
  render: ['Generating audio', 'Audio'],
  package: ['Building downloads', 'Download build'],
  enrich_metadata: ['Enriching metadata', 'Metadata enrich'],
  voice_design: ['Designing voice', 'Voice design'],
  cast_analyze: ['Analyzing cast', 'Cast analysis'],
};

/** Plain-language label for a job kind: "Generating audio" while active, "Audio" as a noun. */
export function jobKindLabel(kind: string, active = false): string {
  const hit = JOB_KIND_LABELS[kind];
  if (hit) return active ? hit[0] : hit[1];
  const cleaned = kind.replace(/[_-]+/g, ' ').trim();
  if (!cleaned) return 'Job';
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1);
}

export function fmtDuration(ms: number): string {
  if (!ms || ms <= 0) return '0m';
  const totalSec = Math.round(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

export function fmtClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '0:00';
  const total = Math.floor(sec);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}

export function fmtBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${kb.toFixed(kb < 10 ? 1 : 0)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${mb.toFixed(mb < 10 ? 1 : 0)} MB`;
  const gb = mb / 1024;
  return `${gb.toFixed(2)} GB`;
}

export interface SyncConfig {
  user_id: string;
  sync_token: string;
  opds_url: string;
  kosync_url: string;
  kobo_endpoint: string;
}

export async function getMySync(): Promise<SyncConfig> {
  return req<SyncConfig>('/api/me/sync');
}

export async function rotateMySync(): Promise<SyncConfig> {
  return req<SyncConfig>('/api/me/sync/rotate', { method: 'POST' });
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

export async function listMyTokens(): Promise<APITokenInfo[]> {
  const res = await req<{ tokens: APITokenInfo[] }>('/api/me/tokens');
  return res.tokens || [];
}

export async function createMyToken(body: {
  name: string;
  scope: 'read' | 'write';
  expires_in_days: number;
}): Promise<CreatedAPIToken> {
  return req<CreatedAPIToken>('/api/me/tokens', {
    method: 'POST',
    body: JSON.stringify(body),
  });
}

export async function revokeMyToken(id: string): Promise<void> {
  await req<{ ok: boolean }>(`/api/me/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

export async function getBookKobo(slug: string): Promise<{ on_kobo: boolean }> {
  return req<{ on_kobo: boolean }>(`/api/books/${encodeURIComponent(slug)}/kobo`);
}

export async function setBookKobo(slug: string, on_kobo: boolean): Promise<{ on_kobo: boolean }> {
  return req<{ on_kobo: boolean }>(`/api/books/${encodeURIComponent(slug)}/kobo`, {
    method: 'PUT',
    body: JSON.stringify({ on_kobo }),
  });
}

export function fmtRelativeTime(iso: string): string {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.round((Date.now() - ts) / 1000));
  if (diffSec < 60) return 'Just now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay === 1) return 'Yesterday';
  if (diffDay < 7) return `${diffDay}d ago`;
  const d = new Date(ts);
  const sameYear = d.getFullYear() === new Date().getFullYear();
  return d.toLocaleDateString(undefined, sameYear
    ? { month: 'short', day: 'numeric' }
    : { month: 'short', day: 'numeric', year: 'numeric' });
}

/** Lower-case relative time for use inside a sentence ("Requested yesterday", "saved just now"). */
export function fmtRelativeTimeInline(iso: string): string {
  const rel = fmtRelativeTime(iso);
  if (rel === 'Just now' || rel === 'Yesterday') return rel.toLowerCase();
  return rel;
}
