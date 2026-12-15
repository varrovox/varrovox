import type {
  AuthorSummary,
  BookSummary,
  CollectionSummary,
  SeriesBookEntry,
  SeriesSummary,
} from './api';

export type SeriesBookSortKey = 'sequence' | 'year' | 'title';

export const SERIES_BOOK_SORT_OPTIONS: readonly { value: SeriesBookSortKey; label: string }[] = [
  { value: 'sequence', label: 'Series order' },
  { value: 'year', label: 'Published' },
  { value: 'title', label: 'Title' },
] as const;

export interface SeriesNextUp {
  slug: string;
  buttonLabel: 'Continue' | 'Start';
  caption: string;
}

export interface AuthorBookGrouping {
  mode: 'by-series' | 'all-books' | 'books-only';
  series: SeriesSummary[];
  books: BookSummary[];
}

export type DetailEntityNoun = 'series' | 'author' | 'collection';

export interface DetailLoadError {
  kind: 'not-found' | 'error';
  message: string;
  replaceLoaded?: boolean;
}

const TITLE_COLLATOR = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
const NUMERIC_LABEL_RE = /^\d+(?:\.\d+)?$/;
const RAW_NETWORK_ERR_RE =
  /^(?:failed to fetch|load failed|networkerror\b|network request failed|network unavailable)/i;

function parseNumericLabel(label?: string | null): number | null {
  if (typeof label !== 'string') return null;
  const trimmed = label.trim();
  if (!NUMERIC_LABEL_RE.test(trimmed)) return null;
  const n = Number(trimmed);
  return Number.isFinite(n) && n > 0 ? n : null;
}

function compareDetailTitles(a?: string | null, b?: string | null): number {
  return TITLE_COLLATOR.compare((a ?? '').trim(), (b ?? '').trim());
}

/**
 * Sort series books identically to legacy SeriesDetail.svelte (lines 143–161),
 * safely handling null/missing book titles or years.
 */
export function sortSeriesBooks(
  entries: readonly SeriesBookEntry[] | null | undefined,
  sortBy: SeriesBookSortKey
): SeriesBookEntry[] {
  const list = Array.isArray(entries) ? [...entries] : [];
  if (sortBy === 'sequence') return list;
  if (sortBy === 'year') {
    list.sort((a, b) => {
      const ya = a.book?.year || 0;
      const yb = b.book?.year || 0;
      if ((ya > 0) !== (yb > 0)) return ya > 0 ? -1 : 1;
      if (ya !== yb) return ya - yb;
      if (a.sequence !== b.sequence) return (a.sequence || 99999) - (b.sequence || 99999);
      return compareDetailTitles(a.book?.title, b.book?.title);
    });
    return list;
  }
  list.sort((a, b) => compareDetailTitles(a.book?.title, b.book?.title));
  return list;
}

/**
 * Compute publication year span across a series's books (SeriesDetail.svelte:162–168).
 */
export function computeSeriesYearRange(
  entries: readonly SeriesBookEntry[] | null | undefined
): string {
  const list = Array.isArray(entries) ? entries : [];
  const yrs = list
    .map((e) => e.book?.year || 0)
    .filter((y) => Number.isFinite(y) && y >= 1400);
  if (yrs.length === 0) return '';
  const min = Math.min(...yrs);
  const max = Math.max(...yrs);
  return min === max ? String(min) : `${min}\u2013${max}`;
}

/**
 * Unified author line formatter (SeriesDetail.svelte:172–177, also replacing inline
 * duplicates in AuthorDetail.svelte:267 and CollectionDetail.svelte:434).
 * Null-safe against missing/null author entries.
 */
export function formatAuthorLine(
  authors: readonly (string | null | undefined)[] | null | undefined
): string {
  const clean = (Array.isArray(authors) ? authors : [])
    .map((a) => (typeof a === 'string' ? a.trim() : ''))
    .filter(Boolean);
  if (clean.length === 0) return '';
  if (clean.length <= 2) return clean.join(' · ');
  return `${clean[0]}, ${clean[1]} & ${clean.length - 2} more`;
}

/**
 * Format a book's sequence caption inside a series (SeriesDetail.svelte:195–199).
 * Plain numeric custom labels (e.g. "2.5") are prefixed with "#" like numeric sequences;
 * descriptive labels ("Prologue") stay as-is; unnumbered books return ''.
 */
export function formatSequenceLabel(
  sequence: number | null | undefined,
  label?: string | null
): string {
  if (typeof label === 'string' && label.trim()) {
    const num = parseNumericLabel(label);
    if (num !== null) return `#${Number(num.toFixed(2))}`;
    return label.trim();
  }
  if (typeof sequence === 'number' && Number.isFinite(sequence) && sequence > 0) {
    return `#${Number(sequence.toFixed(2))}`;
  }
  return '';
}

/**
 * Compact duration for hero facts ("62h", "19h 12m", "45m", "4m 30s", "30s").
 */
export function formatDetailDuration(ms: number | null | undefined): string {
  if (!ms || !Number.isFinite(ms) || ms <= 0) return '';
  const totalSec = Math.round(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  if (m > 0) return s > 0 ? `${m}m ${s}s` : `${m}m`;
  return `${s}s`;
}

/**
 * Series hero facts line: "7 books · 62h · 2001–2011 · 3 of 7 finished".
 */
export function formatSeriesFacts(
  series: Pick<SeriesSummary, 'book_count' | 'total_duration_ms' | 'read_count'> | null | undefined,
  yearRange = ''
): string {
  if (!series) return '';
  const count = Math.max(0, series.book_count || 0);
  const parts = [`${count} ${count === 1 ? 'book' : 'books'}`];
  const dur = formatDetailDuration(series.total_duration_ms);
  if (dur) parts.push(dur);
  if (yearRange.trim()) parts.push(yearRange.trim());
  if (series.read_count > 0) parts.push(`${series.read_count} of ${count} finished`);
  return parts.join(' · ');
}

/**
 * Author hero facts line: "24 books · 5 series · 310h · 12 finished".
 */
export function formatAuthorFacts(
  author:
    | Pick<AuthorSummary, 'book_count' | 'series_count' | 'total_duration_ms' | 'read_count'>
    | null
    | undefined
): string {
  if (!author) return '';
  const count = Math.max(0, author.book_count || 0);
  const parts = [`${count} ${count === 1 ? 'book' : 'books'}`];
  if (author.series_count > 0) parts.push(`${author.series_count} series`);
  const dur = formatDetailDuration(author.total_duration_ms);
  if (dur) parts.push(dur);
  if (author.read_count > 0) parts.push(`${author.read_count} finished`);
  return parts.join(' · ');
}

/**
 * Collection hero facts line: "3 series · 18 books · 120h · 5 finished".
 */
export function formatCollectionFacts(
  col:
    | Pick<CollectionSummary, 'series_count' | 'book_count' | 'total_duration_ms' | 'read_count'>
    | null
    | undefined
): string {
  if (!col) return '';
  const count = Math.max(0, col.book_count || 0);
  const parts: string[] = [];
  if (col.series_count > 0) parts.push(`${col.series_count} series`);
  parts.push(`${count} ${count === 1 ? 'book' : 'books'}`);
  const dur = formatDetailDuration(col.total_duration_ms);
  if (dur) parts.push(dur);
  if (col.read_count > 0) parts.push(`${col.read_count} finished`);
  return parts.join(' · ');
}

/**
 * Primary action & caption for the next book in a series.
 * Null-safe on next_book_title and book titles; handles series-prefixed titles
 * ("Mistborn: The Final Empire" -> "The Final Empire") and numeric custom labels
 * ("2.5" -> "Book 2.5").
 */
export function computeSeriesNextUp(
  series:
    | (Pick<
        SeriesSummary,
        'next_book_slug' | 'next_book_title' | 'next_book_sequence' | 'next_book_in_progress'
      > & { name?: string })
    | null
    | undefined,
  books?: readonly SeriesBookEntry[] | null,
  titleFormatter?: (rawTitle?: string | null, explicitSubtitle?: string, seriesName?: string | null) => string
): SeriesNextUp | null {
  const slug = typeof series?.next_book_slug === 'string' ? series.next_book_slug.trim() : '';
  if (!series || !slug) return null;

  const entry = Array.isArray(books) ? books.find((e) => e.book?.slug === slug) : undefined;
  const rawTitle =
    (typeof series.next_book_title === 'string' && series.next_book_title.trim()) ||
    (typeof entry?.book?.title === 'string' ? entry.book.title.trim() : '');
  // On a series page, the page's own series name wins over book.series.
  const seriesName = series.name || entry?.book?.series || '';
  const mainTitle = rawTitle
    ? titleFormatter
      ? titleFormatter(rawTitle, entry?.book?.subtitle || '', seriesName)
      : rawTitle.trim()
    : '';

  const customLabel =
    typeof entry?.sequence_label === 'string' ? entry.sequence_label.trim() : '';
  const customNumeric = parseNumericLabel(customLabel);
  const seq = series.next_book_sequence ?? entry?.sequence ?? 0;
  const prefix =
    customNumeric !== null
      ? `Book ${Number(customNumeric.toFixed(2))}`
      : customLabel ||
        (typeof seq === 'number' && Number.isFinite(seq) && seq > 0
          ? `Book ${Number(seq.toFixed(2))}`
          : '');

  return {
    slug,
    buttonLabel: series.next_book_in_progress ? 'Continue' : 'Start',
    caption: [prefix, mainTitle].filter(Boolean).join(' · '),
  };
}

/**
 * Author page book grouping (AuthorDetail.svelte:282).
 * When an author has no series, shows all books directly without tabs.
 * Otherwise toggles between "By series" (series stacks + standalone books) and "All books".
 */
export function groupAuthorBooks(
  authorSeries: readonly SeriesSummary[] | null | undefined,
  standaloneBooks: readonly BookSummary[] | null | undefined,
  allBooks: readonly BookSummary[] | null | undefined,
  showFlatAll: boolean
): AuthorBookGrouping {
  const series = Array.isArray(authorSeries) ? [...authorSeries] : [];
  const standalone = Array.isArray(standaloneBooks) ? [...standaloneBooks] : [];
  const all = Array.isArray(allBooks) ? [...allBooks] : [];

  if (series.length === 0) {
    return { mode: 'books-only', series: [], books: all };
  }
  if (showFlatAll) {
    return { mode: 'all-books', series: [], books: all };
  }
  return { mode: 'by-series', series, books: standalone };
}

/**
 * Collection kind label (CollectionDetail.svelte:128–132).
 */
export function formatCollectionKind(kind?: string | null): 'Universe' | 'Catalog' | 'Collection' {
  if (kind === 'universe') return 'Universe';
  if (kind === 'catalog') return 'Catalog';
  return 'Collection';
}

/**
 * Distinguish 404 Not Found from offline, unreachable-server, and server errors so
 * detail screens show "Not found" for 404, "You're offline" only when the browser
 * is offline, and a retryable server/connection message otherwise.
 */
export function classifyDetailError(
  err: unknown,
  entityNoun: DetailEntityNoun,
  isBrowserOffline: boolean
): DetailLoadError {
  const status =
    err && typeof err === 'object' && 'status' in err
      ? Number((err as { status?: unknown }).status)
      : 0;
  if (status === 404) {
    const label = entityNoun[0].toUpperCase() + entityNoun.slice(1);
    return { kind: 'not-found', message: `${label} not found.`, replaceLoaded: true };
  }
  const msg = err instanceof Error && err.message.trim() ? err.message.trim() : '';
  if (status === 401) {
    return {
      kind: 'error',
      message: msg || `Sign in again to load this ${entityNoun}.`,
      replaceLoaded: true,
    };
  }
  if (status === 403) {
    return {
      kind: 'error',
      message: msg || `You don’t have access to this ${entityNoun}.`,
      replaceLoaded: true,
    };
  }
  if (isBrowserOffline) {
    return {
      kind: 'error',
      message: `You’re offline. Reconnect to load this ${entityNoun}.`,
    };
  }
  const isNet =
    (err &&
      typeof err === 'object' &&
      'isNetwork' in err &&
      Boolean((err as { isNetwork?: unknown }).isNetwork)) ||
    err instanceof TypeError ||
    RAW_NETWORK_ERR_RE.test(msg);
  if (isNet) {
    return {
      kind: 'error',
      message: 'Couldn’t reach the server. Check your connection and try again.',
    };
  }
  return {
    kind: 'error',
    message: msg || `Couldn’t load this ${entityNoun}.`,
  };
}
