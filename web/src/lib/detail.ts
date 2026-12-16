import type {
  AuthorSummary,
  BookSummary,
  CollectionSummary,
  SeriesBookEntry,
  SeriesSummary,
} from './api';
import { collectionKindLabel, fmtDurationCompact, fmtSeq } from './format.ts';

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

export function formatSequenceLabel(
  sequence: number | null | undefined,
  label?: string | null
): string {
  if (typeof label === 'string' && label.trim()) {
    const num = parseNumericLabel(label);
    if (num !== null) return `#${fmtSeq(num)}`;
    return label.trim();
  }
  const formatted = fmtSeq(sequence ?? undefined);
  return formatted ? `#${formatted}` : '';
}

export function formatSeriesFacts(
  series: Pick<SeriesSummary, 'book_count' | 'total_duration_ms' | 'read_count'> | null | undefined,
  yearRange = ''
): string {
  if (!series) return '';
  const count = Math.max(0, series.book_count || 0);
  const parts = [`${count} ${count === 1 ? 'book' : 'books'}`];
  const dur = fmtDurationCompact(series.total_duration_ms);
  if (dur) parts.push(dur);
  if (yearRange.trim()) parts.push(yearRange.trim());
  if (series.read_count > 0) parts.push(`${series.read_count} of ${count} finished`);
  return parts.join(' · ');
}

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
  const dur = fmtDurationCompact(author.total_duration_ms);
  if (dur) parts.push(dur);
  if (author.read_count > 0) parts.push(`${author.read_count} finished`);
  return parts.join(' · ');
}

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
  const dur = fmtDurationCompact(col.total_duration_ms);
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

export { collectionKindLabel as formatCollectionKind };

export function seriesCoverSlugs(
  s: Pick<SeriesSummary, 'sample_covers'> | null | undefined
): [string | undefined, string | undefined] {
  const list = (s?.sample_covers || []).filter(Boolean);
  return [list[0], list[1]];
}

export function collectHeroCoverSlugs(
  sources: ReadonlyArray<Iterable<string | null | undefined> | null | undefined>,
  limit = 2
): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const src of sources) {
    if (!src) continue;
    for (const c of src) {
      if (c && !seen.has(c)) {
        seen.add(c);
        out.push(c);
        if (out.length >= limit) return out;
      }
    }
  }
  return out;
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
