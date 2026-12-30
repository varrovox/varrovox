import type {
  ActiveImportState,
  AdminDashboardResponse,
  AdminUserActivityResponse,
  AlignmentFile,
  AnnotationRow,
  APITokenInfo,
  AuthInviteInfo,
  AuthStatusResponse,
  AuthorDetailResponse,
  AuthorSummary,
  BookConfig,
  BookDetail,
  BookRequestRow,
  BookSummary,
  ChapterScriptView,
  CleanupSuggestion,
  ClearableJobStatus,
  CollectionDetailResponse,
  CollectionRow,
  CollectionSummary,
  CreatedAPIToken,
  CreatedAuthInvite,
  CurrentUser,
  DiscoverDetail,
  DiscoverSearchResponse,
  EPUBManifest,
  HotfixRequest,
  JobRow,
  LexiconDoc,
  LibraryRootRow,
  MatchSuggestionRow,
  MetadataCandidate,
  MetadataStats,
  ParsedJobParams,
  ProgressRow,
  ProposalRow,
  ReorganizeSummary,
  SayOverride,
  ScanReport,
  SeriesDetailResponse,
  SeriesOrderPreview,
  SeriesSummary,
  ServerMeta,
  SharedLexiconRecommendation,
  SyncConfig,
  UserRow,
} from './types.ts';

export function makeClientId(prefix = 'tab'): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return prefix === 'tab' ? crypto.randomUUID() : `${prefix}-${crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

export const CLIENT_ID = makeClientId('tab');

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

export function isAuthExpired(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401;
}

type UnauthorizedHandler = (url: string, err: ApiError) => void;
let unauthorizedHandler: UnauthorizedHandler | null = null;

export function setOnUnauthorized(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

function isCredentialCheckPath(url: string): boolean {
  return (
    url === '/api/auth/status' ||
    url === '/api/auth/login' ||
    url === '/api/auth/setup' ||
    url === '/api/auth/logout' ||
    url === '/api/auth/password' ||
    url.startsWith('/api/auth/invite/')
  );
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
  try {
    return parseApiResponse<T>(res.status, res.ok, res.headers.get('content-type') || '', text);
  } catch (e: unknown) {
    if (unauthorizedHandler && isAuthExpired(e) && !isCredentialCheckPath(url)) {
      unauthorizedHandler(url, e as ApiError);
    }
    throw e;
  }
}

function jsonReq<T>(url: string, method: 'POST' | 'PUT' | 'PATCH' | 'DELETE', body: unknown): Promise<T> {
  return req<T>(url, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
}

function bookCoverVersion(updatedAt?: string, coverPath?: string): string {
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

export function parseJobParams(job: Pick<JobRow, 'params_json'>): ParsedJobParams {
  if (!job.params_json) return { hasParams: false, slugs: [] };
  try {
    const p = JSON.parse(job.params_json);
    if (!p || typeof p !== 'object') return { hasParams: false, slugs: [] };
    const source_title = typeof p.source_title === 'string' && p.source_title.trim() ? p.source_title.trim() : undefined;
    const source_author = typeof p.source_author === 'string' && p.source_author.trim() ? p.source_author.trim() : undefined;
    const series_slug = typeof p.series_slug === 'string' && p.series_slug.trim() ? p.series_slug.trim() : undefined;
    const slugs = Array.isArray(p.slugs)
      ? p.slugs
          .filter((s: unknown): s is string => typeof s === 'string' && s.trim().length > 0)
          .map((s: string) => s.trim())
      : [];
    return {
      hasParams: true,
      gutenberg_id: typeof p.gutenberg_id === 'number' && p.gutenberg_id > 0 ? p.gutenberg_id : undefined,
      request_id: typeof p.request_id === 'string' && p.request_id ? p.request_id : undefined,
      source_title,
      source_author,
      series_slug,
      slugs,
    };
  } catch {
    return { hasParams: false, slugs: [] };
  }
}

export function formatImportLabel(state: ActiveImportState, long = false): string {
  if (state.phase === 'downloading') return long ? 'Downloading EPUB…' : 'Downloading…';
  if (state.phase === 'queued') return long ? 'Queued for library…' : 'Queued…';
  return state.pct > 0 ? `Importing ${state.pct}%…` : 'Importing…';
}

const JOB_KIND_LABELS: Record<string, [active: string, noun: string]> = {
  extract: ['Importing', 'Import'],
  import_audio: ['Importing audiobook', 'Audiobook import'],
  align: ['Syncing audiobook', 'Audiobook sync'],
  scan: ['Checking pronunciation', 'Pronunciation check'],
  prep_ai: ['Preparing text', 'Text prep'],
  render: ['Generating audio', 'Audio'],
  package: ['Building downloads', 'Download build'],
  enrich_metadata: ['Enriching metadata', 'Metadata enrich'],
};

export function jobKindLabel(kind: string, active = false): string {
  const hit = JOB_KIND_LABELS[kind];
  if (hit) return active ? hit[0] : hit[1];
  const cleaned = kind.replace(/[_-]+/g, ' ').trim();
  if (!cleaned) return 'Job';
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1);
}

export const api = {
  authStatus: () => req<AuthStatusResponse>('/api/auth/status'),
  authSetup: (body: {
    id: string;
    display_name?: string;
    password: string;
    setup_code: string;
    migrate_default?: boolean;
  }) => jsonReq<{ ok: boolean; user: CurrentUser; migrated_default?: boolean }>('/api/auth/setup', 'POST', body),
  authLogin: (body: { id: string; password: string }) =>
    jsonReq<{ ok: boolean; user: CurrentUser }>('/api/auth/login', 'POST', body),
  authLogout: () => req<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  authLogoutAll: (keepCurrent = true) =>
    jsonReq<{ ok: boolean; kept_current: boolean }>('/api/auth/logout-all', 'POST', {
      keep_current: keepCurrent,
    }),
  authChangePassword: (body: { current_password: string; new_password: string }) =>
    jsonReq<{ ok: boolean }>('/api/auth/password', 'POST', body),
  inspectAuthInvite: (token: string) =>
    jsonReq<AuthInviteInfo>('/api/auth/invite/inspect', 'POST', { token }),
  acceptAuthInvite: (body: { token: string; password: string; display_name?: string }) =>
    jsonReq<{ ok: boolean; user: CurrentUser }>('/api/auth/invite/accept', 'POST', body),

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
  ) => jsonReq<BookDetail>(`/api/books/${encodeURIComponent(slug)}/config`, 'PATCH', config),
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
    jsonReq<{ ok: boolean; updated: number; series_slug?: string; collection_slug?: string }>(
      '/api/books/bulk',
      'POST',
      body
    ),

  listSeries: () => req<{ series: SeriesSummary[] }>('/api/series'),
  getSeries: (slug: string) => req<SeriesDetailResponse>(`/api/series/${encodeURIComponent(slug)}`),
  createSeries: (body: { name: string; description?: string }) =>
    jsonReq<{ id: string; slug: string; name: string }>('/api/series', 'POST', body),
  updateSeries: (slug: string, body: { name?: string; description?: string; cover_path?: string }) =>
    jsonReq<{ id: string; slug: string; name: string }>(
      `/api/series/${encodeURIComponent(slug)}`,
      'PATCH',
      body
    ),
  deleteSeries: (slug: string) =>
    req<{ ok: boolean }>(`/api/series/${encodeURIComponent(slug)}`, { method: 'DELETE' }),
  mergeSeries: (targetSlug: string, sourceSlug: string) =>
    jsonReq<{ id: string; slug: string; name: string }>(
      `/api/series/${encodeURIComponent(targetSlug)}/merge`,
      'POST',
      { source_slug: sourceSlug }
    ),
  setSeriesBooks: (
    slug: string,
    books: Array<{ book_slug: string; sequence: number; sequence_label?: string; year?: number }>,
    replaceAll = false
  ) =>
    jsonReq<{ ok: boolean }>(`/api/series/${encodeURIComponent(slug)}/books`, 'PUT', {
      books,
      replace_all: replaceAll,
    }),
  syncSeriesOrder: (slug: string) =>
    req<SeriesOrderPreview>(`/api/series/${encodeURIComponent(slug)}/sync-order`, {
      method: 'POST',
    }),
  bulkTagSeries: (slug: string, body: { add_tags?: string[]; remove_tags?: string[] }) =>
    jsonReq<{ ok: boolean; updated: number }>(`/api/series/${encodeURIComponent(slug)}/tags`, 'POST', body),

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
  }) => jsonReq<CollectionRow>('/api/collections', 'POST', body),
  updateCollection: (
    slug: string,
    body: {
      name?: string;
      description?: string;
      kind?: 'manual' | 'universe' | 'catalog';
      cover_path?: string;
      collapse_on_shelf?: boolean;
    }
  ) => jsonReq<CollectionRow>(`/api/collections/${encodeURIComponent(slug)}`, 'PATCH', body),
  deleteCollection: (slug: string) =>
    req<{ ok: boolean }>(`/api/collections/${encodeURIComponent(slug)}`, { method: 'DELETE' }),
  addCollectionItems: (slug: string, body: { books?: string[]; series?: string[] }) =>
    jsonReq<{ ok: boolean }>(`/api/collections/${encodeURIComponent(slug)}/items`, 'POST', body),
  removeCollectionItems: (slug: string, body: { books?: string[]; series?: string[] }) =>
    jsonReq<{ ok: boolean }>(`/api/collections/${encodeURIComponent(slug)}/items`, 'DELETE', body),
  bulkTagCollection: (slug: string, body: { add_tags?: string[]; remove_tags?: string[] }) =>
    jsonReq<{ ok: boolean; updated: number }>(
      `/api/collections/${encodeURIComponent(slug)}/tags`,
      'POST',
      body
    ),

  listAuthors: () => req<{ authors: AuthorSummary[] }>('/api/authors'),
  getAuthor: (slug: string) => req<AuthorDetailResponse>(`/api/authors/${encodeURIComponent(slug)}`),
  updateAuthor: (slug: string, body: { name?: string; bio?: string }) =>
    jsonReq<{ id: string; slug: string; name: string }>(
      `/api/authors/${encodeURIComponent(slug)}`,
      'PATCH',
      body
    ),
  mergeAuthor: (targetSlug: string, sourceSlug: string) =>
    jsonReq<{ id: string; slug: string; name: string }>(
      `/api/authors/${encodeURIComponent(targetSlug)}/merge`,
      'POST',
      { source_slug: sourceSlug }
    ),
  swapAuthorToNarrator: (slug: string, replacementAuthor: string) =>
    jsonReq<{ ok: boolean; updated: number }>(
      `/api/authors/${encodeURIComponent(slug)}/swap-narrator`,
      'POST',
      { replacement_author: replacementAuthor }
    ),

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
    jsonReq<{ candidate: MetadataCandidate }>('/api/metadata/candidate-detail', 'POST', cand),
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
  ) => jsonReq<BookDetail>(`/api/books/${encodeURIComponent(slug)}/metadata/apply`, 'POST', payload),
  uploadBookCoverFile: (slug: string, file: File) => {
    const fd = new FormData();
    fd.append('file', file);
    return req<BookDetail>(`/api/books/${encodeURIComponent(slug)}/cover`, {
      method: 'POST',
      body: fd,
    });
  },
  uploadBookCoverURL: (slug: string, url: string) =>
    jsonReq<BookDetail>(`/api/books/${encodeURIComponent(slug)}/cover`, 'POST', { url }),
  getMetadataStats: () => req<MetadataStats>('/api/metadata/stats'),
  startMetadataEnrich: (opts: {
    slugs?: string[];
    series_slug?: string;
    scope?: 'missing_cover' | 'missing_meta' | 'missing_any' | 'all';
    provider?: 'auto' | 'audible' | 'apple' | 'openlibrary';
    overwrite?: boolean;
    fields?: string[];
  }) => jsonReq<JobRow>('/api/metadata/enrich', 'POST', opts),
  fetchBookSummary: (slug: string) =>
    req<{ detail: BookDetail; source: string }>(`/api/books/${encodeURIComponent(slug)}/fetch-summary`, {
      method: 'POST',
    }),
  getScan: (slug: string) => req<ScanReport>(`/api/books/${encodeURIComponent(slug)}/scan`),
  runScan: (slug: string) => req<JobRow>(`/api/books/${encodeURIComponent(slug)}/scan`, { method: 'POST' }),
  getBookLexicon: (slug: string) => req<LexiconDoc>(`/api/books/${encodeURIComponent(slug)}/lexicon`),
  putBookLexicon: (slug: string, doc: LexiconDoc) =>
    jsonReq<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}/lexicon`, 'PUT', doc),
  getRecommendedLexicons: (slug: string) =>
    req<{ recommendations: SharedLexiconRecommendation[] }>(
      `/api/books/${encodeURIComponent(slug)}/recommended-lexicons`
    ),
  getSharedLexicon: (name: string) => req<LexiconDoc>(`/api/lexicons/${encodeURIComponent(name)}`),
  putSharedLexicon: (name: string, doc: LexiconDoc) =>
    jsonReq<{ ok: boolean }>(`/api/lexicons/${encodeURIComponent(name)}`, 'PUT', doc),
  getScript: (slug: string, file: string) =>
    req<ChapterScriptView>(`/api/books/${encodeURIComponent(slug)}/chapters/${encodeURIComponent(file)}/script`),
  patchScript: (
    slug: string,
    file: string,
    patch: { seg_id?: string; text?: string; skip?: boolean; restore?: boolean; raw?: string }
  ) =>
    jsonReq<ChapterScriptView>(
      `/api/books/${encodeURIComponent(slug)}/chapters/${encodeURIComponent(file)}/script`,
      'PATCH',
      patch
    ),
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
    jsonReq<{ phonemes: string; duration_ms: number; audio_url: string }>(
      `/api/books/${encodeURIComponent(slug)}/say`,
      'POST',
      body
    ),
  proof: (slug: string, compare = true) =>
    req<{ duration_ms: number; audio_url: string; entries: Array<{ word: string; example: string; phonemes: string }> }>(
      `/api/books/${encodeURIComponent(slug)}/proof?compare=${compare}`,
      { method: 'POST' }
    ),
  startPrep: (slug: string) => req<JobRow>(`/api/books/${encodeURIComponent(slug)}/prep`, { method: 'POST' }),
  listProposals: (slug: string) => req<{ proposals: ProposalRow[] }>(`/api/books/${encodeURIComponent(slug)}/proposals`),
  applyProposal: (slug: string, id: string, action: 'accept' | 'reject') =>
    jsonReq<{ ok: boolean }>(
      `/api/books/${encodeURIComponent(slug)}/proposals/${encodeURIComponent(id)}/apply`,
      'POST',
      { action }
    ),
  applyAllProposals: (slug: string, action: 'accept' | 'reject') =>
    jsonReq<{ ok: boolean; applied: number; failed: number; proposals: ProposalRow[] }>(
      `/api/books/${encodeURIComponent(slug)}/proposals/apply-all`,
      'POST',
      { action }
    ),
  startRender: (slug: string, only?: number[], priority = false, opts?: { autoPrep?: boolean }) =>
    jsonReq<JobRow>(`/api/books/${encodeURIComponent(slug)}/render`, 'POST', {
      ...(only && only.length ? { only } : {}),
      priority,
      ...(opts?.autoPrep ? { auto_prep: true } : {}),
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
    // 32 MB chunks stay well under Cloudflare's 100 MB request cap.
    const CHUNK_BYTES = 32 * 1024 * 1024;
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
          const text = await res.text();
          parseApiResponse(res.status, res.ok, res.headers.get('content-type') || '', text);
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
  }) => jsonReq<JobRow>('/api/books/import-audio', 'POST', body),
  alignBook: (slug: string, body: { upload_id?: string; narrator?: string; force?: boolean; use_cache?: boolean }) =>
    jsonReq<JobRow>(`/api/books/${encodeURIComponent(slug)}/align`, 'POST', body),
  bulkAlignBooks: (body: { slugs?: string[]; all_ready?: boolean; force?: boolean; use_cache?: boolean }) =>
    jsonReq<{
      ok: boolean;
      queued: number;
      already_active: number;
      already_synced: number;
      skipped: number;
      jobs: JobRow[];
      errors: Array<{ slug: string; error: string }>;
    }>('/api/books/align-bulk', 'POST', body),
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
    opts?.sync
      ? jsonReq<{
          ok: boolean;
          epub_slug: string;
          audio_slug: string;
          book?: BookDetail;
          job?: JobRow;
          sync_error?: string;
        }>(`/api/libraries/matches/${encodeURIComponent(id)}/accept`, 'POST', { sync: true })
      : req<{
          ok: boolean;
          epub_slug: string;
          audio_slug: string;
          book?: BookDetail;
          job?: JobRow;
          sync_error?: string;
        }>(`/api/libraries/matches/${encodeURIComponent(id)}/accept`, { method: 'POST' }),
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
    jsonReq<{
      ok: boolean;
      epub_slug: string;
      audio_slug: string;
      book?: BookDetail;
      job?: JobRow;
      sync_error?: string;
    }>(`/api/books/${encodeURIComponent(slug)}/link`, 'POST', body),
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
    jsonReq<{
      ok: boolean;
      auto_publish_m4b: boolean;
      active_publish_dir?: string;
      active_publish_label?: string;
    }>('/api/libraries/settings', 'PATCH', body),
  createLibrary: (body: {
    name?: string;
    path: string;
    kind: 'ebooks' | 'audiobooks' | 'mixed';
    exclude_globs?: string[];
    publish_target?: boolean;
    scan_now?: boolean;
  }) => jsonReq<LibraryRootRow>('/api/libraries', 'POST', body),
  updateLibrary: (
    id: string,
    body: {
      name?: string;
      kind?: 'ebooks' | 'audiobooks' | 'mixed';
      enabled?: boolean;
      exclude_globs?: string[];
      publish_target?: boolean;
    }
  ) => jsonReq<LibraryRootRow>(`/api/libraries/${encodeURIComponent(id)}`, 'PATCH', body),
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
    jsonReq<{ ok: boolean; removed: number; skipped: number; remaining: BookSummary[] }>(
      '/api/libraries/missing/prune',
      'POST',
      slugs && slugs.length > 0 ? { slugs } : {}
    ),
  scanLibraries: (body?: { root_id?: string; sync?: boolean }) =>
    jsonReq<{ ok: boolean; status?: string }>('/api/libraries/scan', 'POST', body || {}),
  hotfix: (slug: string, body: HotfixRequest) =>
    jsonReq<{ ok: boolean; job?: JobRow | null }>(`/api/books/${encodeURIComponent(slug)}/hotfix`, 'POST', body),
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
  ) => jsonReq<AnnotationRow>(`/api/books/${encodeURIComponent(slug)}/annotations`, 'POST', body),
  updateAnnotation: (
    slug: string,
    id: string,
    body: { note?: string; color?: string; resolved?: boolean }
  ) =>
    jsonReq<AnnotationRow>(
      `/api/books/${encodeURIComponent(slug)}/annotations/${encodeURIComponent(id)}`,
      'PATCH',
      body
    ),
  deleteAnnotation: (slug: string, id: string) =>
    req<{ ok: boolean }>(`/api/books/${encodeURIComponent(slug)}/annotations/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  startPackage: (
    slug: string,
    opts: { m4b?: boolean; mp3?: boolean; readaloud?: boolean; auto_export?: boolean; publish?: boolean }
  ) => jsonReq<JobRow>(`/api/books/${encodeURIComponent(slug)}/package`, 'POST', opts),
  exportToDir: (slug: string, format: 'm4b' | 'readaloud') =>
    jsonReq<{ exported_to: string }>(`/api/books/${encodeURIComponent(slug)}/export-dir`, 'POST', { format }),
  getAlignment: (slug: string) => req<AlignmentFile>(`/api/books/${encodeURIComponent(slug)}/alignment`),
  getEPUBManifest: (slug: string, signal?: AbortSignal) =>
    req<EPUBManifest>(`/api/books/${encodeURIComponent(slug)}/epub/manifest`, signal ? { signal } : undefined),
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
      mode?: 'reading' | 'listening';
    }
  ) =>
    jsonReq<{ ok: boolean; skipped?: boolean; progress?: ProgressRow | null }>(
      `/api/books/${encodeURIComponent(slug)}/progress`,
      'PUT',
      { ...p, client_id: CLIENT_ID }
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
    const q = statuses && statuses.length > 0 ? `?status=${encodeURIComponent(statuses.join(','))}` : '';
    return req<{ ok: boolean; removed: number }>(`/api/jobs${q}`, { method: 'DELETE' });
  },
  listUsers: () => req<{ users: UserRow[]; all_tags: string[]; auth_mode: string }>('/api/users'),
  upsertUser: (u: {
    id: string;
    display_name: string;
    role: 'admin' | 'reader';
    allowed_tags: string[];
    can_discover?: boolean | null;
    password?: string;
    create_only?: boolean;
  }) => jsonReq<UserRow>('/api/users', 'PUT', u),
  deleteUser: (id: string) => req<{ ok: boolean }>(`/api/users/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  createUserInvite: (id: string, body?: { purpose?: 'invite' | 'reset'; expires_in_days?: number }) =>
    jsonReq<CreatedAuthInvite>(`/api/users/${encodeURIComponent(id)}/invite`, 'POST', body || {}),
  setUserPassword: (id: string, password: string) =>
    jsonReq<{ ok: boolean }>(`/api/users/${encodeURIComponent(id)}/password`, 'POST', { password }),
  revokeUserSessions: (id: string) =>
    req<{ ok: boolean }>(`/api/users/${encodeURIComponent(id)}/sessions`, { method: 'DELETE' }),
  getAdminDashboard: (opts?: { user_id?: string; limit?: number }) => {
    const sp = new URLSearchParams();
    if (opts?.user_id) sp.set('user_id', opts.user_id);
    if (opts?.limit) sp.set('limit', String(opts.limit));
    const qs = sp.toString();
    return req<AdminDashboardResponse>(`/api/admin/dashboard${qs ? `?${qs}` : ''}`);
  },
  getAdminUserActivity: (userId: string) =>
    req<AdminUserActivityResponse>(`/api/admin/users/${encodeURIComponent(userId)}/activity`),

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
    jsonReq<JobRow>('/api/discover/import', 'POST', body),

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
  }) => jsonReq<BookRequestRow>('/api/requests', 'POST', body),
  updateRequest: (id: string, body: { status: 'pending' | 'fulfilled' | 'dismissed'; book_slug?: string }) =>
    jsonReq<BookRequestRow>(`/api/requests/${encodeURIComponent(id)}`, 'PATCH', body),
  deleteRequest: (id: string) =>
    req<{ ok: boolean }>(`/api/requests/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  getMySync: () => req<SyncConfig>('/api/me/sync'),
  rotateMySync: () => req<SyncConfig>('/api/me/sync/rotate', { method: 'POST' }),
  listMyTokens: async (): Promise<APITokenInfo[]> => {
    const res = await req<{ tokens: APITokenInfo[] }>('/api/me/tokens');
    return res.tokens || [];
  },
  createMyToken: (body: { name: string; scope: 'read' | 'write'; expires_in_days: number }) =>
    jsonReq<CreatedAPIToken>('/api/me/tokens', 'POST', body),
  revokeMyToken: async (id: string): Promise<void> => {
    await req<{ ok: boolean }>(`/api/me/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },
  getBookKobo: (slug: string) =>
    req<{ on_kobo: boolean }>(`/api/books/${encodeURIComponent(slug)}/kobo`),
  setBookKobo: (slug: string, on_kobo: boolean) =>
    jsonReq<{ on_kobo: boolean }>(`/api/books/${encodeURIComponent(slug)}/kobo`, 'PUT', { on_kobo }),
};
