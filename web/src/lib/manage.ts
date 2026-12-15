import type {
  BookConfig,
  BookDetail,
  JobRow,
  MetadataCandidate,
  ServerMeta,
} from './api';
import { parseGenres } from './genre.ts';

function isImported(b?: { audio_source?: string } | null): boolean {
  return b?.audio_source === 'imported';
}

function normalizeTags(tags?: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of tags || []) {
    const t = raw.trim().toLowerCase();
    if (!t || seen.has(t)) continue;
    seen.add(t);
    out.push(t);
  }
  return out;
}

function fmtSeqValue(n?: number): string {
  if (!n || n <= 0) return '';
  return String(Number(n.toFixed(2)));
}

export interface BookDetailsDraft {
  title: string;
  author: string;
  narrator: string;
  series: string;
  series_index: string;
  year: string;
  genre: string;
  isbn: string;
  tags: string[];
}

export interface BookSettingsPatch {
  title?: string;
  author?: string;
  narrator?: string;
  series?: string;
  series_index?: number;
  clear_series?: boolean;
  year?: number;
  genre?: string;
  isbn?: string;
  tags?: string[];
}

export interface ManageReadaloudRowState {
  visible: boolean;
  hasFile: boolean;
  canBuild: boolean;
  buildLabel: 'Build' | 'Rebuild';
  disabledReason: string;
  canSendToFolder: boolean;
  downloadHref: string;
  buildOpts: { m4b: false; readaloud: true };
}

export interface ManageM4bRowState {
  visible: boolean;
  hasFile: boolean;
  canShowBuild: boolean;
  isOutOfDate: boolean;
  canBuild: boolean;
  buildLabel: 'Build' | 'Rebuild' | 'Republish';
  stateText: string;
  disabledReason: string;
  canSendToFolder: boolean;
  downloadHref: string;
  buildOpts: { m4b: true; readaloud: boolean; publish: true };
}

export interface ManageOriginalRowState {
  visible: boolean;
  downloadHref: string;
}

export interface ManageFilesState {
  hasAny: boolean;
  readaloud: ManageReadaloudRowState;
  m4b: ManageM4bRowState;
  original: ManageOriginalRowState;
}

export interface ActivePackageJobs {
  readaloud: JobRow | null;
  m4b: JobRow | null;
}

export interface MatchFieldChecks {
  cover: boolean;
  title: boolean;
  author: boolean;
  narrator: boolean;
  series: boolean;
  year: boolean;
  genre: boolean;
  isbn: boolean;
  description: boolean;
}

export interface MatchReviewRow {
  key: keyof MatchFieldChecks;
  label: string;
  hint: string;
  mono?: boolean;
}

export function normalizeYearInput(raw: string | number | null | undefined): number {
  if (raw === null || raw === undefined) return 0;
  const s = typeof raw === 'number' ? String(raw) : raw.trim();
  if (!s) return 0;
  const n = Number(s);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.max(0, Math.round(n));
}

export function normalizeSeriesIndexInput(raw: string | number | null | undefined): number {
  if (raw === null || raw === undefined) return 0;
  const s = typeof raw === 'number' ? String(raw) : raw.trim();
  if (!s) return 0;
  const n = Number(s);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.max(0, n);
}

/**
 * What the Year field holds, read strictly: empty is 0 (no year), one to four digits is that year,
 * anything else is not a year (null). The lenient `Number()` reading turned "20x1" into 0, which
 * a save then wrote and locked.
 */
export function parseYearDraft(raw: string): number | null {
  const s = (raw || '').trim();
  if (!s) return 0;
  return /^\d{1,4}$/.test(s) ? Number(s) : null;
}

/**
 * What the Book number field holds, read strictly: empty is 0, "2", "2.5" or "2,5" is a number,
 * anything else null. "2." reads as 2 so the field does not complain halfway through "2.5".
 */
export function parseSeriesIndexDraft(raw: string): number | null {
  const s = (raw || '').trim();
  if (!s) return 0;
  return /^\d{1,4}([.,]\d{0,2})?$/.test(s) ? Number(s.replace(',', '.')) : null;
}

export interface BookDetailsDraftErrors {
  year?: string;
  series_index?: string;
}

/**
 * Messages for fields that cannot be saved as typed. A draft with errors is not saved.
 * With `saved`, a field that still shows the saved value is never flagged: an odd number that
 * came from the library (a five-digit year, say) must not block saving the other fields.
 */
export function validateBookDetailsDraft(
  draft: BookDetailsDraft,
  saved?: BookConfig
): BookDetailsDraftErrors {
  const errors: BookDetailsDraftErrors = {};
  const was = saved ? draftFromBookConfig(saved) : null;
  const untouched = (k: 'year' | 'series_index') =>
    was !== null && (draft[k] || '').trim() === was[k];
  if (!untouched('year') && parseYearDraft(draft.year) === null) {
    errors.year = 'Enter the year as digits, like 2016';
  }
  if (
    (draft.series || '').trim() &&
    !untouched('series_index') &&
    parseSeriesIndexDraft(draft.series_index) === null
  ) {
    errors.series_index = 'Enter a number, like 2 or 2.5';
  }
  return errors;
}

/** Order-independent list equality matching BookDetail.svelte's `sameList`. */
export function sameList(a?: readonly string[], b?: readonly string[]): boolean {
  const la = [...(a || [])].sort();
  const lb = [...(b || [])].sort();
  if (la.length !== lb.length) return false;
  for (let i = 0; i < la.length; i++) {
    if (la[i] !== lb[i]) return false;
  }
  return true;
}

export function draftFromBookConfig(cfg: BookConfig): BookDetailsDraft {
  const series = (cfg.series || '').trim();
  const idx = series ? normalizeSeriesIndexInput(cfg.series_index) : 0;
  const year = normalizeYearInput(cfg.year);
  return {
    title: cfg.title || '',
    author: cfg.author || '',
    narrator: cfg.narrator || '',
    series: cfg.series || '',
    series_index: idx > 0 ? fmtSeqValue(idx) : '',
    year: year > 0 ? String(year) : '',
    genre: cfg.genre || '',
    isbn: cfg.isbn || '',
    tags: normalizeTags(cfg.tags || []),
  };
}

/**
 * Carry a draft over to a newer saved config. Fields the user has not touched (still equal to
 * what `prev` showed) take the new saved value; touched fields keep what was typed. Without this,
 * a background reload under a dirty draft made every field the server had since changed look
 * edited, and Save wrote the stale values back and locked them.
 */
export function rebaseBookDetailsDraft(
  draft: BookDetailsDraft,
  prev: BookConfig,
  next: BookConfig
): BookDetailsDraft {
  const was = draftFromBookConfig(prev);
  const now = draftFromBookConfig(next);
  // Text that differs from the saved value only by surrounding spaces is untouched, but while the
  // saved value itself has not moved it is kept as typed: a reload must not eat the space the
  // user has just typed between two words.
  const carry = (k: Exclude<keyof BookDetailsDraft, 'tags'>): string => {
    if ((draft[k] || '').trim() !== (was[k] || '').trim()) return draft[k];
    return was[k] === now[k] ? draft[k] : now[k];
  };
  return {
    title: carry('title'),
    author: carry('author'),
    narrator: carry('narrator'),
    series: carry('series'),
    series_index: carry('series_index'),
    year: carry('year'),
    genre: carry('genre'),
    isbn: carry('isbn'),
    tags: sameList(normalizeTags(draft.tags || []), was.tags) ? now.tags : [...draft.tags],
  };
}

/**
 * Build a minimal PATCH body containing ONLY fields whose normalized values
 * differ from `saved`. Never emits narration/TTS/script keys so edits stay
 * in SQLite for external books and lock only the fields actually edited.
 */
export function buildBookSettingsPatch(
  saved: BookConfig,
  draft: BookDetailsDraft
): BookSettingsPatch {
  const patch: BookSettingsPatch = {};

  const savedTitle = (saved.title || '').trim();
  const nextTitle = (draft.title || '').trim();
  // An emptied title counts as unchanged; the field restores the saved title.
  if (nextTitle && nextTitle !== savedTitle) {
    patch.title = nextTitle;
  }

  const savedAuthor = (saved.author || '').trim();
  const nextAuthor = (draft.author || '').trim();
  if (nextAuthor !== savedAuthor) {
    patch.author = nextAuthor;
  }

  const savedNarrator = (saved.narrator || '').trim();
  const nextNarrator = (draft.narrator || '').trim();
  if (nextNarrator !== savedNarrator) {
    patch.narrator = nextNarrator;
  }

  const savedSeries = (saved.series || '').trim();
  const nextSeries = (draft.series || '').trim();
  const savedIdx = savedSeries ? normalizeSeriesIndexInput(saved.series_index) : 0;
  // The field shows the saved number rounded to two places; text that still reads that way is
  // untouched (a saved 1.555 must not look edited). A number that cannot be read is left alone.
  const idxText = (draft.series_index || '').trim();
  const idxParsed =
    idxText === (savedIdx > 0 ? fmtSeqValue(savedIdx) : '') ? savedIdx : parseSeriesIndexDraft(idxText);
  const nextIdx = nextSeries ? (idxParsed ?? savedIdx) : 0;

  if (savedSeries && !nextSeries) {
    patch.series = '';
    patch.series_index = 0;
    patch.clear_series = true;
  } else if (nextSeries !== savedSeries) {
    patch.series = nextSeries;
    if (Math.abs(nextIdx - savedIdx) > 0.0001) {
      patch.series_index = nextIdx;
    }
  } else if (nextSeries && Math.abs(nextIdx - savedIdx) > 0.0001) {
    patch.series_index = nextIdx;
  }

  const savedYear = normalizeYearInput(saved.year);
  const nextYear = parseYearDraft(draft.year);
  if (nextYear !== null && nextYear !== savedYear) {
    patch.year = nextYear;
  }

  const savedGenre = (saved.genre || '').trim();
  const nextGenre = (draft.genre || '').trim();
  if (nextGenre !== savedGenre) {
    patch.genre = nextGenre;
  }

  const savedIsbn = (saved.isbn || '').trim();
  const nextIsbn = (draft.isbn || '').trim();
  if (nextIsbn !== savedIsbn) {
    patch.isbn = nextIsbn;
  }

  const savedTags = normalizeTags(saved.tags || []);
  const nextTags = normalizeTags(draft.tags || []);
  if (!sameList(nextTags, savedTags)) {
    patch.tags = nextTags;
  }

  return patch;
}

/**
 * True when there is something to save or to discard. A field holding text that cannot be saved
 * counts: it produces no patch, but the bar with Discard must stay while it is there.
 */
export function isBookSettingsDirty(saved: BookConfig, draft: BookDetailsDraft): boolean {
  return (
    Object.keys(buildBookSettingsPatch(saved, draft)).length > 0 ||
    Object.keys(validateBookDetailsDraft(draft, saved)).length > 0
  );
}

/**
 * Compute admin Files / Exports section state matching legacy BookDetail.svelte:2626-2729.
 */
export function computeManageFilesState(
  detail: BookDetail,
  meta: Pick<ServerMeta, 'export_readaloud_enabled' | 'export_m4b_enabled'> | null
): ManageFilesState {
  const slug = detail.summary.slug;
  const enc = encodeURIComponent(slug);
  const imported = isImported(detail.summary) || isImported(detail.config);
  const hasEPUB = detail.summary.has_epub !== false && !detail.summary.is_legacy;
  const isExternal = detail.summary.origin === 'external';
  const needsExtract = Boolean(detail.summary.has_epub && detail.summary.epub_extracted === false);
  const hasExternalAudio = Boolean(
    detail.summary.has_external_audio || (detail.external_audio_tracks || 0) > 0
  );

  const readaloudVisible = hasEPUB;
  const readaloudHasFile = Boolean(detail.readaloud_path);
  const readaloudCanBuild = Boolean(detail.summary.has_alignment);
  const readaloud: ManageReadaloudRowState = {
    visible: readaloudVisible,
    hasFile: readaloudHasFile,
    canBuild: readaloudCanBuild,
    buildLabel: readaloudHasFile ? 'Rebuild' : 'Build',
    disabledReason: readaloudCanBuild ? '' : 'Generate or sync audio first',
    canSendToFolder: readaloudHasFile && Boolean(meta?.export_readaloud_enabled),
    downloadHref: `/api/books/${enc}/exports/readaloud`,
    buildOpts: { m4b: false, readaloud: true },
  };

  const m4bVisible = Boolean(
    detail.m4b_path || (!needsExtract && !hasExternalAudio && !(isExternal && !hasEPUB))
  );
  const m4bHasFile = Boolean(detail.m4b_path);
  const m4bReady =
    detail.chapters.length > 0 &&
    (imported
      ? detail.summary.rendered_chapters > 0
      : detail.summary.rendered_chapters >= detail.chapters.length);
  const isOutOfDate = Boolean(detail.published_m4b_stale);
  const canShowBuild = !hasExternalAudio;

  let stateText = 'For Audiobookshelf, Plex and Apple Books';
  if (isOutOfDate) {
    stateText = 'Out of date. Audio or details changed since it was published.';
  } else if (detail.published_m4b) {
    stateText = detail.published_m4b_path
      ? `Published to ${detail.published_m4b_path}`
      : 'Published to external library';
  }

  const m4b: ManageM4bRowState = {
    visible: m4bVisible,
    hasFile: m4bHasFile,
    canShowBuild,
    isOutOfDate,
    canBuild: m4bReady,
    buildLabel: isOutOfDate ? 'Republish' : m4bHasFile ? 'Rebuild' : 'Build',
    stateText,
    disabledReason: canShowBuild && !m4bReady ? 'Generate audio for every chapter first' : '',
    canSendToFolder: m4bHasFile && Boolean(meta?.export_m4b_enabled),
    downloadHref: `/api/books/${enc}/exports/m4b`,
    buildOpts: isOutOfDate
      ? { m4b: true, readaloud: false, publish: true }
      : { m4b: true, readaloud: hasEPUB, publish: true },
  };

  const original: ManageOriginalRowState = {
    visible: hasEPUB,
    downloadHref: `/api/books/${enc}/exports/original`,
  };

  return {
    hasAny: readaloud.visible || m4b.visible || original.visible,
    readaloud,
    m4b,
    original,
  };
}

/**
 * Find active (queued or running) `package` jobs for a given book slug,
 * mapped to Read-along EPUB and Audiobook (M4B) rows via params_json.
 */
export function findActivePackageJobs(
  jobs: readonly JobRow[],
  slug: string
): ActivePackageJobs {
  let readaloud: JobRow | null = null;
  let m4b: JobRow | null = null;
  for (const j of jobs) {
    if (j.kind !== 'package' || j.book_slug !== slug) continue;
    if (j.status !== 'running' && j.status !== 'queued') continue;
    let params: { m4b?: boolean; readaloud?: boolean } = {};
    try {
      if (j.params_json) params = JSON.parse(j.params_json);
    } catch {}
    const wantsM4b = Boolean(params.m4b);
    const wantsReadaloud = Boolean(params.readaloud);
    if (wantsReadaloud && !readaloud) readaloud = j;
    if (wantsM4b && !m4b) m4b = j;
    if (!wantsReadaloud && !wantsM4b && !m4b) m4b = j;
  }
  return { readaloud, m4b };
}

/**
 * Default checked fields for a metadata candidate (matches MatchMetadataModal.svelte:135-175).
 */
export function defaultMatchFieldChecks(
  detail: BookDetail,
  cand: MetadataCandidate,
  missingOnly = true
): MatchFieldChecks {
  const cur = detail.config;
  const sum = detail.summary;
  const hasCover = Boolean(sum.cover_path);
  const hasAuthor = Boolean((cur.author || '').trim());
  const hasNarrator = Boolean((cur.narrator || '').trim());
  const hasSeries = Boolean((cur.series || '').trim());
  const hasSeriesIdx = Boolean(cur.series_index && cur.series_index > 0);
  const hasYear = Boolean(cur.year && cur.year > 0);
  const hasGenre = parseGenres(cur.genre).length > 0;
  const hasISBN = Boolean((cur.isbn || '').trim());
  const hasDesc = Boolean((cur.description || '').trim());
  const isAudio = sum.audio_source === 'imported' || sum.has_epub === false;
  const swapFix = Boolean(cand.author_was_narrator);

  if (!missingOnly) {
    return {
      cover: Boolean(cand.cover_url),
      title: Boolean(cand.title),
      author: Boolean(cand.author),
      narrator: Boolean(cand.narrator && isAudio),
      series: Boolean(cand.series),
      year: Boolean(cand.year && cand.year > 0),
      genre: Boolean(cand.genre),
      isbn: Boolean(cand.isbn),
      description: Boolean(cand.description),
    };
  }

  return {
    cover: Boolean(cand.cover_url) && !hasCover,
    title: false,
    author: Boolean(cand.author) && (!hasAuthor || swapFix),
    narrator: Boolean(cand.narrator) && isAudio && (!hasNarrator || swapFix),
    series: Boolean(cand.series) && (!hasSeries || !hasSeriesIdx),
    year: Boolean(cand.year && cand.year > 0) && !hasYear,
    genre: Boolean(cand.genre) && !hasGenre,
    isbn: Boolean(cand.isbn) && !hasISBN,
    description: Boolean(cand.description) && !hasDesc,
  };
}

export function buildApplyMetadataPayload(
  cand: MetadataCandidate,
  checks: MatchFieldChecks
): {
  source?: string;
  asin?: string;
  ol_work_id?: string;
  title?: string;
  author?: string;
  narrator?: string;
  series?: string;
  series_index?: number;
  year?: number;
  genre?: string;
  isbn?: string;
  description?: string;
  cover_url?: string;
} {
  const payload: {
    source?: string;
    asin?: string;
    ol_work_id?: string;
    title?: string;
    author?: string;
    narrator?: string;
    series?: string;
    series_index?: number;
    year?: number;
    genre?: string;
    isbn?: string;
    description?: string;
    cover_url?: string;
  } = {
    source: cand.source,
    asin: cand.asin,
    ol_work_id: cand.ol_work_id,
  };
  if (checks.cover && cand.cover_url) payload.cover_url = cand.cover_url;
  if (checks.title && cand.title) payload.title = cand.title;
  if (checks.author && cand.author) payload.author = cand.author;
  if (checks.narrator && cand.narrator) payload.narrator = cand.narrator;
  if (checks.series && cand.series) {
    payload.series = cand.series;
    if (cand.series_index && cand.series_index > 0) {
      payload.series_index = cand.series_index;
    }
  }
  if (checks.year && cand.year && cand.year > 0) payload.year = cand.year;
  if (checks.genre && cand.genre) payload.genre = cand.genre;
  if (checks.isbn && cand.isbn) payload.isbn = cand.isbn;
  if (checks.description && cand.description) payload.description = cand.description;
  return payload;
}

export function formatCandidateMeta(cand: MetadataCandidate): string {
  return [
    cand.source_label || cand.source,
    cand.author || 'Unknown author',
    cand.narrator ? `narrated by ${cand.narrator}` : '',
    cand.year && cand.year > 0 ? String(cand.year) : '',
  ]
    .filter(Boolean)
    .join(' · ');
}

export function formatCandidateSeries(cand: Pick<MetadataCandidate, 'series' | 'series_index'>): string {
  const name = (cand.series || '').trim();
  if (!name) return '';
  const seq = fmtSeqValue(cand.series_index);
  return seq ? `${name}, book ${seq}` : name;
}

function hintWithCurrent(nextVal: string, currentVal?: string): string {
  const cur = (currentVal || '').trim();
  if (cur && cur !== nextVal.trim()) {
    return `${nextVal}\nNow: ${cur}`;
  }
  return nextVal;
}

export function buildMatchReviewRows(
  detail: BookDetail,
  cand: MetadataCandidate
): MatchReviewRow[] {
  const rows: MatchReviewRow[] = [];
  const cur = detail.config;

  if (cand.cover_url) {
    rows.push({
      key: 'cover',
      label: 'Cover',
      hint: detail.summary.cover_path ? 'Replace existing cover' : 'Download and save cover',
    });
  }
  if (cand.title) {
    rows.push({
      key: 'title',
      label: 'Title',
      hint: hintWithCurrent(cand.title, cur.title),
    });
  }
  if (cand.author) {
    rows.push({
      key: 'author',
      label: 'Author',
      hint: hintWithCurrent(cand.author, cur.author),
    });
  }
  if (cand.narrator) {
    rows.push({
      key: 'narrator',
      label: 'Narrator',
      hint: hintWithCurrent(cand.narrator, cur.narrator),
    });
  }
  if (cand.series) {
    const nextSeries = formatCandidateSeries(cand);
    const curSeries = formatCandidateSeries({ series: cur.series, series_index: cur.series_index });
    rows.push({
      key: 'series',
      label: 'Series',
      hint: hintWithCurrent(nextSeries, curSeries),
    });
  }
  if (cand.year && cand.year > 0) {
    const curYear = cur.year && cur.year > 0 ? String(cur.year) : '';
    rows.push({
      key: 'year',
      label: 'Year',
      hint: hintWithCurrent(String(cand.year), curYear),
    });
  }
  if (cand.genre) {
    rows.push({
      key: 'genre',
      label: 'Genre',
      hint: hintWithCurrent(cand.genre, cur.genre),
    });
  }
  if (cand.isbn) {
    rows.push({
      key: 'isbn',
      label: 'ISBN',
      hint: hintWithCurrent(cand.isbn, cur.isbn),
      mono: true,
    });
  }
  if (cand.description) {
    rows.push({
      key: 'description',
      label: 'Summary',
      hint: hintWithCurrent(cand.description, cur.description),
    });
  }

  return rows;
}
