import type { AuthorSummary, BookSummary, CollectionSummary, SeriesSummary } from './api';
import {
  bookMatchesGenre,
  computeAvailableGenres,
  countUncategorizedGenreBooks,
  parseGenres,
  resolveGenreDisplayName,
  UNCATEGORIZED_GENRE,
  type GenreOption,
} from './genre.ts';
import type { IconName } from './ui/icons';

export {
  computeAvailableGenres,
  countUncategorizedGenreBooks,
  resolveGenreDisplayName,
  UNCATEGORIZED_GENRE,
  type GenreOption,
};

export type SortKey = 'recent' | 'added' | 'title' | 'author' | 'series' | 'duration';
export type SeriesSortKey = 'recent' | 'name' | 'count' | 'duration';
export type AuthorSortKey = 'count' | 'name' | 'duration';
export type CollectionSortKey = 'name' | 'count' | 'recent';
export type FormatFilter = 'all' | 'synced' | 'ready' | 'ebooks' | 'audiobooks' | 'ai';
export type ReadFilter = 'all' | 'unread' | 'read';
export type ShelfDensity = 'compact' | 'comfortable';

export type ShelfItem =
  | { kind: 'book'; key: string; book: BookSummary }
  | { kind: 'series'; key: string; series: SeriesSummary; books: BookSummary[] }
  | { kind: 'collection'; key: string; collection: CollectionSummary; books: BookSummary[] };

export interface FormatCounts {
  synced: number;
  ready: number;
  ebooks: number;
  audiobooks: number;
  ai: number;
  showBar: boolean;
}

export interface ShelfFilters {
  query: string;
  formatFilter: FormatFilter;
  readFilter: ReadFilter;
  offlineOnly: boolean;
  activeGenre: string;
  activeTag: string;
  activeAuthor: string;
  activeSeries: string;
}

export interface SearchEntityMatches {
  series: SeriesSummary[];
  collections: CollectionSummary[];
  authors: AuthorSummary[];
}

export interface TileStatus {
  icon: IconName;
  text: string;
  compactText?: string;
  savedOffline: boolean;
}

export interface StackTileInfo {
  kindLabel: string;
  countMeta: string;
  compactCountMeta: string;
  statusText: string;
  statusIcon: IconName | null;
}

export const SORT_KEY_STORAGE = 'varrovox_shelf_sort_v1';
export const LEGACY_SORT_KEY_STORAGE = 'e2a_shelf_sort_v1';
export const COLLAPSE_STORAGE = 'varrovox_collapse_series_v1';
export const DENSITY_STORAGE = 'varrovox_shelf_density_v1';

export const SORT_OPTIONS: readonly { value: SortKey; label: string; shortLabel: string }[] = [
  { value: 'recent', label: 'Recently read', shortLabel: 'Recent' },
  { value: 'added', label: 'Recently added', shortLabel: 'Added' },
  { value: 'title', label: 'Title (A–Z)', shortLabel: 'Title' },
  { value: 'author', label: 'Author (A–Z)', shortLabel: 'Author' },
  { value: 'series', label: 'Series', shortLabel: 'Series' },
  { value: 'duration', label: 'Duration', shortLabel: 'Duration' },
] as const;

export const SERIES_SORT_OPTIONS: readonly { value: SeriesSortKey; label: string }[] = [
  { value: 'recent', label: 'Recently read' },
  { value: 'name', label: 'Name (A–Z)' },
  { value: 'count', label: 'Most books' },
  { value: 'duration', label: 'Duration' },
] as const;

export const AUTHOR_SORT_OPTIONS: readonly { value: AuthorSortKey; label: string }[] = [
  { value: 'count', label: 'Most books' },
  { value: 'name', label: 'Name (A–Z)' },
  { value: 'duration', label: 'Duration' },
] as const;

export const COLLECTION_SORT_OPTIONS: readonly { value: CollectionSortKey; label: string }[] = [
  { value: 'name', label: 'Name (A–Z)' },
  { value: 'count', label: 'Most books' },
  { value: 'recent', label: 'Recently active' },
] as const;

const TITLE_COLLATOR = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });
const TEXT_COLLATOR = new Intl.Collator(undefined, { sensitivity: 'base' });
const LEADING_ARTICLE_RE = /^(?:the|a|an)\s+/i;

function normalizeTitleCompare(s?: string | null): string {
  return (s || '')
    .trim()
    .toLowerCase()
    .replace(LEADING_ARTICLE_RE, '')
    .replace(/\s+/g, ' ')
    .trim();
}

export function tsOf(iso?: string): number {
  if (!iso) return 0;
  const ms = Date.parse(iso);
  return Number.isFinite(ms) ? ms : 0;
}

function cmpTitle(a: BookSummary, b: BookSummary): number {
  return TITLE_COLLATOR.compare(a.title, b.title);
}

function isImported(b?: { audio_source?: string } | null): boolean {
  return b?.audio_source === 'imported';
}

function isAudioOnly(b?: { has_epub?: boolean; is_legacy?: boolean; audio_source?: string } | null): boolean {
  return Boolean(b && b.has_epub === false && !b.is_legacy && b.audio_source === 'imported');
}

export function isReadBook(b?: { progress?: { finished_at?: string } | null } | null): boolean {
  return Boolean(b?.progress?.finished_at);
}

export function isReadyToSyncBook(b: BookSummary): boolean {
  return Boolean(b.has_epub !== false && b.has_external_audio && !b.has_alignment);
}

export function isSyncedBook(b: BookSummary): boolean {
  return Boolean(b.has_epub !== false && !b.is_legacy && (b.has_alignment || b.rendered_chapters > 0));
}

export function isEbookOnlyBook(b: BookSummary): boolean {
  return Boolean(
    b.has_epub !== false &&
      !b.is_legacy &&
      !b.has_alignment &&
      b.rendered_chapters === 0 &&
      !b.has_external_audio
  );
}

export function isAudiobookOnlyBook(b: BookSummary): boolean {
  return Boolean(b.is_legacy || isAudioOnly(b));
}

export function isAIGeneratedBook(b: BookSummary): boolean {
  return Boolean(
    !isImported(b) && b.has_epub !== false && !b.is_legacy && (b.has_alignment || b.rendered_chapters > 0)
  );
}

export function computeFormatCounts(books: readonly BookSummary[]): FormatCounts {
  let synced = 0;
  let ready = 0;
  let ebooks = 0;
  let audiobooks = 0;
  let ai = 0;
  for (const b of books) {
    if (isSyncedBook(b)) synced++;
    if (isReadyToSyncBook(b)) ready++;
    if (isEbookOnlyBook(b)) ebooks++;
    if (isAudiobookOnlyBook(b)) audiobooks++;
    if (isAIGeneratedBook(b)) ai++;
  }
  const nonZeroKinds = [synced > 0, ready > 0, ebooks > 0, audiobooks > 0].filter(Boolean).length;
  return {
    synced,
    ready,
    ebooks,
    audiobooks,
    ai,
    showBar: nonZeroKinds >= 2 || ready > 0 || (ai > 0 && ai < books.length),
  };
}

export function computeReadCounts(books: readonly BookSummary[]): { read: number; unread: number } {
  let read = 0;
  for (const b of books) {
    if (isReadBook(b)) read++;
  }
  return { read, unread: books.length - read };
}

export function computeAvailableTags(books: readonly BookSummary[]): string[] {
  const counts = new Map<string, number>();
  for (const b of books) {
    for (const t of b.tags || []) counts.set(t, (counts.get(t) ?? 0) + 1);
  }
  return Array.from(counts.entries())
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([tag]) => tag);
}

export function countActiveFilters(filters: Omit<ShelfFilters, 'query'>): number {
  let n = 0;
  if (filters.formatFilter !== 'all') n++;
  if (filters.readFilter !== 'all') n++;
  if (filters.offlineOnly) n++;
  if (filters.activeGenre) n++;
  if (filters.activeTag) n++;
  if (filters.activeAuthor) n++;
  if (filters.activeSeries) n++;
  return n;
}

const FORMAT_LABELS: Record<Exclude<FormatFilter, 'all'>, string> = {
  synced: 'Synced',
  ready: 'Ready to sync',
  ebooks: 'Ebooks',
  audiobooks: 'Audiobooks',
  ai: 'AI-generated',
};

export function describeActiveFilters(
  filters: Omit<ShelfFilters, 'query'>,
  availableGenres: readonly GenreOption[] = []
): string[] {
  const parts: string[] = [];
  if (filters.formatFilter !== 'all') parts.push(FORMAT_LABELS[filters.formatFilter]);
  if (filters.readFilter === 'unread') parts.push('Unread');
  else if (filters.readFilter === 'read') parts.push('Read');
  if (filters.offlineOnly) parts.push('Saved offline');
  if (filters.activeGenre) {
    parts.push(
      filters.activeGenre === UNCATEGORIZED_GENRE
        ? 'No genre'
        : `Genre: ${resolveGenreDisplayName(filters.activeGenre, availableGenres)}`
    );
  }
  if (filters.activeTag) parts.push(filters.activeTag);
  if (filters.activeSeries) parts.push(`Series: ${filters.activeSeries}`);
  if (filters.activeAuthor) parts.push(`Author: ${filters.activeAuthor}`);
  return parts;
}

export function sortShortLabel(sortBy: SortKey): string {
  return SORT_OPTIONS.find((o) => o.value === sortBy)?.shortLabel ?? 'Recent';
}

export function filterAndSortBooks(
  books: readonly BookSummary[],
  filters: ShelfFilters,
  sortBy: SortKey,
  savedSlugs: Readonly<Record<string, unknown>> = {}
): BookSummary[] {
  const q = filters.query.trim().toLowerCase();
  const list = books.filter((b) => {
    if (filters.offlineOnly && !savedSlugs[b.slug]) return false;
    if (filters.readFilter === 'read' && !isReadBook(b)) return false;
    if (filters.readFilter === 'unread' && isReadBook(b)) return false;
    if (filters.activeGenre && !bookMatchesGenre(b.genre, filters.activeGenre)) return false;
    if (filters.activeTag && !(b.tags || []).includes(filters.activeTag)) return false;
    if (filters.activeAuthor && (b.author || '').trim() !== filters.activeAuthor) return false;
    if (filters.activeSeries && (b.series || '').trim() !== filters.activeSeries) return false;
    if (filters.formatFilter === 'synced' && !isSyncedBook(b)) return false;
    if (filters.formatFilter === 'ready' && !isReadyToSyncBook(b)) return false;
    if (filters.formatFilter === 'ebooks' && !isEbookOnlyBook(b)) return false;
    if (filters.formatFilter === 'audiobooks' && !isAudiobookOnlyBook(b)) return false;
    if (filters.formatFilter === 'ai' && !isAIGeneratedBook(b)) return false;
    if (!q) return true;
    return (
      b.title.toLowerCase().includes(q) ||
      b.author.toLowerCase().includes(q) ||
      (b.series || '').toLowerCase().includes(q) ||
      (b.genre || '').toLowerCase().includes(q) ||
      parseGenres(b.genre).some((g) => g.toLowerCase().includes(q)) ||
      b.slug.toLowerCase().includes(q) ||
      (b.tags || []).some((t) => t.toLowerCase().includes(q))
    );
  });

  const progTs = new Map<string, number>();
  const addedTs = new Map<string, number>();
  if (sortBy === 'recent' || sortBy === 'added') {
    for (const b of list) {
      if (sortBy === 'recent') progTs.set(b.slug, tsOf(b.progress?.updated_at));
      addedTs.set(b.slug, tsOf(b.added_at || b.updated_at));
    }
  }

  return [...list].sort((a, b) => {
    switch (sortBy) {
      case 'recent': {
        const aActive = Boolean(a.progress?.updated_at) && !isReadBook(a);
        const bActive = Boolean(b.progress?.updated_at) && !isReadBook(b);
        if (aActive !== bActive) return aActive ? -1 : 1;
        const pa = progTs.get(a.slug) || 0;
        const pb = progTs.get(b.slug) || 0;
        if (pa !== pb) return pb - pa;
        const aa = addedTs.get(a.slug) || 0;
        const ab = addedTs.get(b.slug) || 0;
        if (aa !== ab) return ab - aa;
        return cmpTitle(a, b);
      }
      case 'added': {
        const aa = addedTs.get(a.slug) || 0;
        const ab = addedTs.get(b.slug) || 0;
        if (aa !== ab) return ab - aa;
        return cmpTitle(a, b);
      }
      case 'author': {
        const au = (a.author || '').trim();
        const bu = (b.author || '').trim();
        if (au && !bu) return -1;
        if (!au && bu) return 1;
        const c = TEXT_COLLATOR.compare(au, bu);
        return c !== 0 ? c : cmpTitle(a, b);
      }
      case 'series': {
        const sa = (a.series || '').trim();
        const sb = (b.series || '').trim();
        if (sa && !sb) return -1;
        if (!sa && sb) return 1;
        if (sa && sb) {
          const sc = TEXT_COLLATOR.compare(sa, sb);
          if (sc !== 0) return sc;
          const ia = a.series_index && a.series_index > 0 ? a.series_index : Number.MAX_SAFE_INTEGER;
          const ib = b.series_index && b.series_index > 0 ? b.series_index : Number.MAX_SAFE_INTEGER;
          if (ia !== ib) return ia - ib;
          return cmpTitle(a, b);
        }
        const au = (a.author || '').trim();
        const bu = (b.author || '').trim();
        const c = TEXT_COLLATOR.compare(au, bu);
        return c !== 0 ? c : cmpTitle(a, b);
      }
      case 'duration': {
        const da = a.total_duration_ms || 0;
        const db = b.total_duration_ms || 0;
        if (da !== db) return db - da;
        return cmpTitle(a, b);
      }
      case 'title':
      default:
        return cmpTitle(a, b);
    }
  });
}

export function buildShelfItems(
  filteredAndSorted: readonly BookSummary[],
  opts: {
    collapse: boolean;
    seriesList: readonly SeriesSummary[];
    collectionsList: readonly CollectionSummary[];
    sortBy: SortKey;
  }
): ShelfItem[] {
  if (!opts.collapse) {
    return filteredAndSorted.map((book) => ({ kind: 'book' as const, key: `bk:${book.slug}`, book }));
  }

  const filteredBySlug = new Map<string, BookSummary>();
  for (const b of filteredAndSorted) filteredBySlug.set(b.slug, b);

  const consumed = new Set<string>();
  const items: ShelfItem[] = [];

  // 1. Collapse collections marked collapse_on_shelf (e.g., The Teaching Company)
  for (const col of opts.collectionsList) {
    if (!col.collapse_on_shelf) continue;
    const matched: BookSummary[] = [];
    for (const slug of col.member_book_slugs || []) {
      if (consumed.has(slug)) continue;
      const b = filteredBySlug.get(slug);
      if (b) matched.push(b);
    }
    if (matched.length < 2) continue;
    for (const b of matched) consumed.add(b.slug);
    items.push({ kind: 'collection', key: `col:${col.slug}`, collection: col, books: matched });
  }

  // 2. Collapse primary series with >= 2 matching books
  const seriesBySlug = new Map<string, SeriesSummary>();
  for (const s of opts.seriesList) seriesBySlug.set(s.slug, s);

  const seriesGroups = new Map<string, { slug: string; name: string; books: BookSummary[] }>();
  for (const b of filteredAndSorted) {
    if (consumed.has(b.slug)) continue;
    const key =
      (b.series_slug || '').trim() ||
      (opts.seriesList.length === 0 ? (b.series || '').trim().toLowerCase() : '');
    if (!key) continue;
    let grp = seriesGroups.get(key);
    if (!grp) {
      grp = { slug: (b.series_slug || '').trim() || key, name: (b.series || '').trim() || key, books: [] };
      seriesGroups.set(key, grp);
    }
    grp.books.push(b);
  }

  for (const grp of seriesGroups.values()) {
    if (grp.books.length < 2) continue;
    for (const b of grp.books) consumed.add(b.slug);
    const existing = seriesBySlug.get(grp.slug);
    const summary: SeriesSummary = existing ?? {
      id: grp.slug,
      slug: grp.slug,
      name: grp.name,
      sort_name: grp.name,
      book_count: grp.books.length,
      read_count: grp.books.filter((b) => isReadBook(b)).length,
      in_progress_count: grp.books.filter((b) => Boolean(b.progress) && !isReadBook(b)).length,
      total_duration_ms: grp.books.reduce((acc, b) => acc + (b.total_duration_ms || 0), 0),
      authors: Array.from(new Set(grp.books.map((b) => (b.author || '').trim()).filter(Boolean))),
      sample_covers: grp.books.filter((b) => b.cover_path).slice(0, 3).map((b) => b.slug),
      sample_book_slugs: grp.books.slice(0, 3).map((b) => b.slug),
      member_book_slugs: grp.books.map((b) => b.slug),
      tags: [],
    };
    items.push({ kind: 'series', key: `ser:${summary.slug}`, series: summary, books: grp.books });
  }

  // 3. Remaining standalone books
  for (const b of filteredAndSorted) {
    if (consumed.has(b.slug)) continue;
    items.push({ kind: 'book', key: `bk:${b.slug}`, book: b });
  }

  // 4. Unified sort across books, series stacks, and collection stacks
  type SortMeta = {
    active: boolean;
    progTs: number;
    addedTs: number;
    title: string;
    author: string;
    duration: number;
    isGroup: boolean;
  };
  const metaMap = new Map<string, SortMeta>();
  for (const it of items) {
    if (it.kind === 'book') {
      const b = it.book;
      metaMap.set(it.key, {
        active: Boolean(b.progress?.updated_at) && !isReadBook(b),
        progTs: tsOf(b.progress?.updated_at),
        addedTs: tsOf(b.added_at || b.updated_at),
        title: b.title,
        author: (b.author || '').trim(),
        duration: b.total_duration_ms || 0,
        isGroup: false,
      });
    } else {
      let active = false;
      let progTs = 0;
      let addedTs = 0;
      let duration = 0;
      for (const b of it.books) {
        if (Boolean(b.progress?.updated_at) && !isReadBook(b)) active = true;
        const pt = tsOf(b.progress?.updated_at);
        if (pt > progTs) progTs = pt;
        const at = tsOf(b.added_at || b.updated_at);
        if (at > addedTs) addedTs = at;
        duration += b.total_duration_ms || 0;
      }
      const title =
        it.kind === 'series'
          ? it.series.sort_name || it.series.name
          : it.collection.sort_name || it.collection.name;
      const author =
        it.kind === 'series'
          ? (it.series.authors?.[0] || it.books[0]?.author || '').trim()
          : (it.books[0]?.author || '').trim();
      metaMap.set(it.key, { active, progTs, addedTs, title, author, duration, isGroup: true });
    }
  }

  items.sort((a, b) => {
    const ma = metaMap.get(a.key)!;
    const mb = metaMap.get(b.key)!;
    switch (opts.sortBy) {
      case 'recent': {
        if (ma.active !== mb.active) return ma.active ? -1 : 1;
        if (ma.progTs !== mb.progTs) return mb.progTs - ma.progTs;
        if (ma.addedTs !== mb.addedTs) return mb.addedTs - ma.addedTs;
        return TITLE_COLLATOR.compare(ma.title, mb.title);
      }
      case 'added': {
        if (ma.addedTs !== mb.addedTs) return mb.addedTs - ma.addedTs;
        return TITLE_COLLATOR.compare(ma.title, mb.title);
      }
      case 'author': {
        if (ma.author && !mb.author) return -1;
        if (!ma.author && mb.author) return 1;
        const c = TEXT_COLLATOR.compare(ma.author, mb.author);
        return c !== 0 ? c : TITLE_COLLATOR.compare(ma.title, mb.title);
      }
      case 'series': {
        if (ma.isGroup !== mb.isGroup) return ma.isGroup ? -1 : 1;
        return TITLE_COLLATOR.compare(ma.title, mb.title);
      }
      case 'duration': {
        if (ma.duration !== mb.duration) return mb.duration - ma.duration;
        return TITLE_COLLATOR.compare(ma.title, mb.title);
      }
      case 'title':
      default:
        return TITLE_COLLATOR.compare(ma.title, mb.title);
    }
  });

  return items;
}

export function findResumeBook(books: readonly BookSummary[]): BookSummary | null {
  let best: BookSummary | null = null;
  let bestTs = 0;
  for (const b of books) {
    if (b.is_legacy || !b.progress?.updated_at || isReadBook(b)) continue;
    const ts = tsOf(b.progress.updated_at);
    if (ts > bestTs) {
      bestTs = ts;
      best = b;
    }
  }
  return best;
}

export function findUpNextSeries(
  seriesList: readonly SeriesSummary[],
  resumeBook: BookSummary | null
): SeriesSummary | null {
  const candidates = seriesList.filter(
    (s) =>
      s.read_count > 0 &&
      Boolean(s.next_book_slug) &&
      !s.next_book_in_progress &&
      (!resumeBook || s.next_book_slug !== resumeBook.slug)
  );
  candidates.sort((a, b) => tsOf(b.last_read_at) - tsOf(a.last_read_at) || b.read_count - a.read_count);
  return candidates[0] ?? null;
}

export function findSearchEntityMatches(
  query: string,
  seriesList: readonly SeriesSummary[],
  collectionsList: readonly CollectionSummary[],
  authorsList: readonly AuthorSummary[]
): SearchEntityMatches {
  const q = query.trim().toLowerCase();
  if (!q) {
    return { series: [], collections: [], authors: [] };
  }
  return {
    series: seriesList.filter((s) => s.name.toLowerCase().includes(q)).slice(0, 5),
    collections: collectionsList.filter((c) => c.name.toLowerCase().includes(q)).slice(0, 4),
    authors: authorsList.filter((a) => a.name.toLowerCase().includes(q)).slice(0, 5),
  };
}

export function splitTitle(rawTitle: string, explicitSubtitle = ''): { main: string; sub: string } {
  const trimmed = (rawTitle || '').trim();
  const explicit = (explicitSubtitle || '').trim();
  const split = splitSubtitleOutsideBrackets(trimmed);
  if (split) {
    return {
      main: split.main,
      sub: explicit || split.sub,
    };
  }
  return { main: trimmed, sub: explicit };
}

// Well-formed Roman numerals 1..39 only so words like "Mid", "Mix", "Civil" never match.
const ROMAN_1_TO_39 = '(?:x{1,3}(?:ix|iv|v?i{0,3})|ix|iv|v?i{1,3}|v)';
const NUMBER_WORD = `(?:\\d+(?:\\.\\d+)?|${ROMAN_1_TO_39}|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|first|second|third|fourth|fifth)`;

const LABELLED_PART_RE = new RegExp(
  `^(?:` +
    `(?:book|volume|vol|part|pt|episode|ep|installment|chapter|act|season|number|no)\\s+${NUMBER_WORD}` +
    `|(?:vol|pt|ep|no)\\.\\s*${NUMBER_WORD}` +
    `|#\\s*(?:\\d+(?:\\.\\d+)?|${ROMAN_1_TO_39})` +
    `|(?:\\d+(?:st|nd|rd|th)?|first|second|third|fourth|fifth)\\s+(?:book|volume|vol\\.?|part|edition)` +
  `)$`,
  'i'
);

const BARE_PART_NUMBER_RE = new RegExp(
  `^(?:${ROMAN_1_TO_39}|\\d{1,3}(?:\\.\\d+)?)$`,
  'i'
);

const UNNUMBERED_DESCRIPTOR_RE =
  /^(?:(?:a|an|the)\s+)?(?:novel|novella|memoir|biography|autobiography|history|story|stories|short stories|essays|poems|anthology|omnibus|trilogy|duology|quartet|saga|chronicle|chronicles|collection|companion|guide|reader|edition|revised edition|expanded edition|unabridged|audiobook)$/i;

const TRAILING_GROUP_RE = /^(.+?)\s*(\(([^()]+)\)|\[([^\[\]]+)\])$/;
const TRAILING_SERIES_SEQ_RE = new RegExp(
  `(?:[,;:\\-–—]\\s*|\\s+)(?:` +
    `(?:(?:book|volume|vol|part|pt|episode|ep|installment|no|number)\\s+|(?:vol|pt|ep|no)\\.\\s*|#\\s*)${NUMBER_WORD}` +
    `|(?:\\d+(?:st|nd|rd|th)|first|second|third|fourth|fifth)\\s+(?:book|volume|vol\\.?|part)` +
    `|\\d+(?:\\.\\d+)?` +
  `)$`,
  'i'
);

const SERIES_SEP_AT_RE = /^(?:\s*:\s+|\s+[·—–-]\s+)/;
const SUBTITLE_SEP_AT_RE = /^(?:\s*:\s+|\s+[·—]\s+)/;

function isNumberedPart(text: string): boolean {
  const cleaned = text.trim();
  return Boolean(cleaned) && (LABELLED_PART_RE.test(cleaned) || BARE_PART_NUMBER_RE.test(cleaned));
}

function isUnnumberedDescriptor(text: string): boolean {
  const cleaned = text.trim();
  return Boolean(cleaned) && UNNUMBERED_DESCRIPTOR_RE.test(cleaned);
}

function isNonStandaloneRemainder(text: string): boolean {
  return isNumberedPart(text) || isUnnumberedDescriptor(text);
}

/**
 * "4: A New Hope", "IV: A New Hope", "01: Origins": a one or two digit number or a small roman
 * numeral before the colon is a volume number, not a title, so the title stays whole.
 * "300: Rise of an Empire" and "1984: A Novel" are titles and split.
 */
const SMALL_VOLUME_NUMBER_RE = new RegExp(`^(?:${ROMAN_1_TO_39}|\\d{1,2}(?:\\.\\d)?)$`, 'i');

function isDescriptorMain(text: string): boolean {
  const cleaned = text.trim();
  return Boolean(cleaned) && (LABELLED_PART_RE.test(cleaned) || isUnnumberedDescriptor(cleaned));
}

/**
 * Find every separator position outside (...) and [...] brackets.
 */
function findSeparatorsOutsideBrackets(
  text: string,
  sepAtRe: RegExp
): Array<{ index: number; end: number }> {
  const out: Array<{ index: number; end: number }> = [];
  let parenDepth = 0;
  let bracketDepth = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '(') {
      parenDepth++;
      continue;
    }
    if (ch === ')') {
      if (parenDepth > 0) parenDepth--;
      continue;
    }
    if (ch === '[') {
      bracketDepth++;
      continue;
    }
    if (ch === ']') {
      if (bracketDepth > 0) bracketDepth--;
      continue;
    }
    if (parenDepth === 0 && bracketDepth === 0 && i > 0) {
      const m = text.slice(i).match(sepAtRe);
      if (m) {
        out.push({ index: i, end: i + m[0].length });
        i += m[0].length - 1;
      }
    }
  }
  return out;
}

function seriesPrefixCandidates(seriesName?: string | null): string[] {
  const raw = (seriesName || '').trim();
  const fullNorm = normalizeTitleCompare(raw);
  if (!fullNorm) return [];
  const candidates = [raw];
  const seps = findSeparatorsOutsideBrackets(raw, SERIES_SEP_AT_RE);
  if (seps.length > 0) {
    const first = raw.slice(0, seps[0].index).trim();
    if (first && normalizeTitleCompare(first) !== fullNorm) {
      candidates.push(first);
    }
  }
  return candidates;
}

function matchesSeriesOrFirstSegment(candidate: string, seriesName?: string | null): boolean {
  const candNorm = normalizeTitleCompare(candidate);
  if (!candNorm) return false;
  for (const s of seriesPrefixCandidates(seriesName)) {
    if (normalizeTitleCompare(s) === candNorm) return true;
  }
  return false;
}

function matchLeadingCandidateWithSeparator(
  text: string,
  candidate: string
): { matchedPrefix: string; rest: string } | null {
  const candNorm = normalizeTitleCompare(candidate);
  if (!candNorm) return null;
  for (const sep of findSeparatorsOutsideBrackets(text, SERIES_SEP_AT_RE)) {
    const before = text.slice(0, sep.index).trim();
    const after = text.slice(sep.end).trim();
    if (before && after && normalizeTitleCompare(before) === candNorm) {
      return { matchedPrefix: before, rest: after };
    }
  }
  return null;
}

function isSeriesTrailingGroup(groupText: string, seriesName?: string | null): boolean {
  const trimmed = groupText.trim();
  if (!trimmed || !normalizeTitleCompare(seriesName)) return false;
  if (matchesSeriesOrFirstSegment(trimmed, seriesName)) return true;
  const stripped = trimmed.replace(TRAILING_SERIES_SEQ_RE, '').replace(/[,;:\-–—]+$/, '').trim();
  if (stripped && matchesSeriesOrFirstSegment(stripped, seriesName)) return true;
  for (const cand of seriesPrefixCandidates(seriesName)) {
    if (matchLeadingCandidateWithSeparator(trimmed, cand)) return true;
  }
  return false;
}

/**
 * Step 1: Peel trailing (...) and [...] groups right-to-left.
 * - Drops every group that names the book's series (exact, minus trailing sequence marker, or
 *   starting with the series name followed by a separator).
 * - First remaining non-numbered group becomes `trailingSub`; numbered parts and any further
 *   non-series groups stay in the title.
 */
export function peelTrailingTitleGroups(
  rawTitle: string,
  seriesName?: string | null
): { text: string; trailingSub: string; trailingRaw: string } {
  let working = (rawTitle || '').trim();
  let trailingSub = '';
  let trailingRaw = '';

  while (working) {
    const m = working.match(TRAILING_GROUP_RE);
    if (!m) break;
    const base = m[1].trim();
    const rawGroup = (m[2] ?? '').trim();
    const inner = (m[3] ?? m[4] ?? '').trim();
    if (!base || !inner) break;

    if (isSeriesTrailingGroup(inner, seriesName)) {
      if (isDescriptorMain(base)) break;
      working = base;
      continue;
    }

    if (isNumberedPart(inner)) {
      break;
    }

    if (!trailingSub) {
      if (isDescriptorMain(base)) break;
      trailingSub = inner;
      trailingRaw = rawGroup;
      working = base;
      continue;
    }

    break;
  }

  return { text: working, trailingSub, trailingRaw };
}

/**
 * Step 2: Strip a leading series prefix (whole series name first, then its first segment),
 * each followed by a separator outside brackets. Keeps titles equal to the series name whole,
 * and refuses to strip when the remainder equals the explicit subtitle or is only a numbered
 * part / generic descriptor.
 */
export function stripLeadingSeriesPrefix(
  text: string,
  seriesName?: string | null,
  explicitSubtitle = ''
): { text: string; blockedSplit?: { main: string; sub: string } } {
  const working = (text || '').trim();
  const seriesNorm = normalizeTitleCompare(seriesName);
  if (!working || !seriesNorm) return { text: working };

  // A title equal to the series name stays whole (e.g. "Star Wars: Thrawn").
  if (normalizeTitleCompare(working) === seriesNorm) {
    return { text: working };
  }

  const explicitNorm = normalizeTitleCompare(explicitSubtitle);
  for (const cand of seriesPrefixCandidates(seriesName)) {
    const m = matchLeadingCandidateWithSeparator(working, cand);
    if (!m) continue;
    const blocked =
      (Boolean(explicitNorm) && normalizeTitleCompare(m.rest) === explicitNorm) ||
      isNonStandaloneRemainder(m.rest);
    if (blocked) {
      return { text: working, blockedSplit: { main: m.matchedPrefix, sub: m.rest } };
    }
    return { text: m.rest };
  }

  return { text: working };
}

/**
 * Step 3: Split at the first subtitle separator (`: `, ` · `, ` — `) that is outside brackets.
 */
export function splitSubtitleOutsideBrackets(text: string): { main: string; sub: string } | null {
  const working = (text || '').trim();
  if (!working) return null;
  for (const sep of findSeparatorsOutsideBrackets(working, SUBTITLE_SEP_AT_RE)) {
    const before = working.slice(0, sep.index).trim();
    const after = working.slice(sep.end).trim();
    if (before && after) {
      return { main: before, sub: after };
    }
  }
  return null;
}

/**
 * Split a book title into display main title and subtitle in three ordered steps:
 * 1. Peel trailing parenthetical/bracket groups (drop series groups; keep first non-numbered group as subtitle).
 * 2. Strip a leading series prefix (whole series name first, then its first segment) with standalone guards.
 * 3. Split any remaining subtitle at the first separator outside brackets.
 */
export function splitDisplayTitle(
  rawTitle?: string | null,
  explicitSubtitle = '',
  seriesName?: string | null
): { main: string; sub: string } {
  const trimmed = (rawTitle || '').trim();
  const explicit = (explicitSubtitle || '').trim();
  if (!trimmed) return { main: '', sub: explicit };

  // 1. Trailing groups
  const { text: afterTrailing, trailingSub, trailingRaw } = peelTrailingTitleGroups(
    trimmed,
    seriesName
  );

  // Title equal to the series name stays whole after trailing-group peeling.
  const seriesNorm = normalizeTitleCompare(seriesName);
  if (seriesNorm && normalizeTitleCompare(afterTrailing) === seriesNorm) {
    return { main: afterTrailing, sub: explicit || trailingSub };
  }

  // 2. Leading series prefix
  const step2 = stripLeadingSeriesPrefix(afterTrailing, seriesName, explicit);
  if (step2.blockedSplit) {
    const blockedSub = trailingRaw
      ? `${step2.blockedSplit.sub} ${trailingRaw}`
      : step2.blockedSplit.sub;
    return {
      main: step2.blockedSplit.main,
      sub: explicit || blockedSub,
    };
  }

  // 3. Subtitle split outside brackets
  const split = splitSubtitleOutsideBrackets(step2.text);
  if (split && !isDescriptorMain(split.main) && !SMALL_VOLUME_NUMBER_RE.test(split.main.trim())) {
    const splitSub = trailingRaw ? `${split.sub} ${trailingRaw}` : split.sub;
    return {
      main: split.main,
      sub: explicit || splitSub,
    };
  }

  return {
    main: step2.text,
    sub: explicit || trailingSub,
  };
}

/**
 * Resolve the concise display main title for a book (tiles, captions, headings, player, reader).
 */
export function displayBookTitle(
  rawTitle?: string | null,
  explicitSubtitle = '',
  seriesName?: string | null
): string {
  return splitDisplayTitle(rawTitle, explicitSubtitle, seriesName).main;
}

export function fmtSeq(n?: number): string {
  if (!n || n <= 0) return '';
  return String(Number(n.toFixed(2)));
}

export function formatShelfDuration(ms: number): string {
  if (!ms || ms <= 0) return '0m';
  const totalSec = Math.round(ms / 1000);
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = totalSec % 60;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

export function pickSampleCovers(
  preferred: readonly string[] | undefined,
  memberBooks: readonly BookSummary[]
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const memberSet = new Set(memberBooks.map((b) => b.slug));
  for (const slug of preferred || []) {
    if (memberSet.has(slug) && !seen.has(slug)) {
      seen.add(slug);
      out.push(slug);
      if (out.length >= 3) return out;
    }
  }
  for (const b of memberBooks) {
    if (b.cover_path && !seen.has(b.slug)) {
      seen.add(b.slug);
      out.push(b.slug);
      if (out.length >= 3) return out;
    }
  }
  return out;
}

export function computeBookTileStatus(
  book: BookSummary,
  opts: {
    activeDownload?: { completedChapters: number; totalChapters: number } | null;
    savedOffline?: boolean;
    activeRenderJob?: boolean;
  } = {}
): TileStatus {
  const savedOffline = Boolean(opts.savedOffline);

  // 1. Actively saving offline
  if (opts.activeDownload) {
    const { completedChapters, totalChapters } = opts.activeDownload;
    const pct = totalChapters > 0 ? Math.round((completedChapters / totalChapters) * 100) : 0;
    const text = totalChapters > 0 ? `Saving ${pct}%` : 'Saving…';
    return { icon: 'download', text, compactText: text, savedOffline };
  }

  // 2. In progress
  if (book.progress && !isReadBook(book)) {
    const pct = Math.max(0, Math.min(100, Math.round(book.progress.percent)));
    const icon: IconName = isEbookOnlyBook(book) ? 'library' : 'headphones';
    return {
      icon,
      text: `In progress · ${pct}%`,
      compactText: `${pct}%`,
      savedOffline,
    };
  }

  // 3. Finished
  if (isReadBook(book)) {
    return { icon: 'check', text: 'Finished', compactText: 'Finished', savedOffline };
  }

  // 4. Rendering (partial TTS render or active render job)
  const partialRender =
    !isImported(book) &&
    book.chapter_count > 0 &&
    book.rendered_chapters < book.chapter_count &&
    (book.rendered_chapters > 0 || Boolean(opts.activeRenderJob));
  if (partialRender) {
    return {
      icon: 'clock',
      text: `Rendering · ${book.rendered_chapters} of ${book.chapter_count}`,
      compactText: `Audio ${book.rendered_chapters}/${book.chapter_count}`,
      savedOffline,
    };
  }

  // 5. Ready to sync
  if (isReadyToSyncBook(book)) {
    return { icon: 'refresh', text: 'Ready to sync', compactText: 'Ready to sync', savedOffline };
  }

  // 6. Synced
  if (isSyncedBook(book)) {
    if (book.total_duration_ms > 0) {
      const dur = formatShelfDuration(book.total_duration_ms);
      return { icon: 'headphones', text: `Synced · ${dur}`, compactText: dur, savedOffline };
    }
    return { icon: 'headphones', text: 'Synced', compactText: 'Synced', savedOffline };
  }

  // 7. Audiobook only
  if (isAudiobookOnlyBook(book)) {
    if (book.chapter_count > 0) {
      const chWord = book.chapter_count === 1 ? 'chapter' : 'chapters';
      const compactText =
        book.total_duration_ms > 0 ? formatShelfDuration(book.total_duration_ms) : `${book.chapter_count} ch`;
      return {
        icon: 'headphones',
        text: `Audio · ${book.chapter_count} ${chWord}`,
        compactText,
        savedOffline,
      };
    }
    if (book.total_duration_ms > 0) {
      const dur = formatShelfDuration(book.total_duration_ms);
      return { icon: 'headphones', text: `Audio · ${dur}`, compactText: dur, savedOffline };
    }
    return { icon: 'headphones', text: 'Audiobook', compactText: 'Audiobook', savedOffline };
  }

  // 8. Text only
  if (isEbookOnlyBook(book)) {
    return { icon: 'library', text: 'Text only', compactText: 'Text only', savedOffline };
  }

  // 9. Duration / chapter fallbacks
  if (book.total_duration_ms > 0) {
    const dur = formatShelfDuration(book.total_duration_ms);
    return { icon: 'headphones', text: dur, compactText: dur, savedOffline };
  }
  if (book.chapter_count > 0) {
    const ch = `${book.chapter_count} ch`;
    return { icon: 'library', text: ch, compactText: ch, savedOffline };
  }
  const fallback = book.has_epub === false ? 'Audiobook' : 'EPUB';
  return {
    icon: book.has_epub === false ? 'headphones' : 'library',
    text: fallback,
    compactText: fallback,
    savedOffline,
  };
}

export function computeStackTileInfo(
  item: Extract<ShelfItem, { kind: 'series' | 'collection' }>
): StackTileInfo {
  const n = item.books.length;
  const bookWord = n === 1 ? 'book' : 'books';
  const readCount = item.books.filter((b) => isReadBook(b)).length;
  const totalDurationMs = item.books.reduce((acc, b) => acc + (b.total_duration_ms || 0), 0);

  if (item.kind === 'series') {
    const s = item.series;
    let statusText = '';
    let statusIcon: IconName | null = null;
    if (s.read_count > 0 && s.next_book_slug) {
      const seq = s.next_book_sequence ? fmtSeq(s.next_book_sequence) : '';
      if (s.next_book_in_progress) {
        statusText = seq ? `On book ${seq}` : 'In progress';
        statusIcon = 'headphones';
      } else {
        statusText = seq ? `Next #${seq}` : 'Next';
        statusIcon = 'series';
      }
    } else if (readCount > 0) {
      statusText = readCount >= n ? 'Finished' : `${readCount} of ${n} finished`;
      statusIcon = readCount >= n ? 'check' : 'series';
    } else if (s.in_progress_count > 0 && s.next_book_slug && s.next_book_in_progress) {
      const seq = s.next_book_sequence ? fmtSeq(s.next_book_sequence) : '';
      statusText = seq ? `On book ${seq}` : 'In progress';
      statusIcon = 'headphones';
    } else if (totalDurationMs > 0) {
      statusText = formatShelfDuration(totalDurationMs);
      statusIcon = 'headphones';
    }
    return {
      kindLabel: 'Series',
      countMeta: n === 0 ? 'Series · empty' : `Series · ${n} ${bookWord}`,
      compactCountMeta: n === 0 ? 'Series · empty' : `Series · ${n}`,
      statusText,
      statusIcon,
    };
  }

  const col = item.collection;
  const kindLabel = col.kind === 'universe' ? 'Universe' : col.kind === 'catalog' ? 'Catalog' : 'Collection';
  let statusText = '';
  let statusIcon: IconName | null = null;
  if (readCount > 0) {
    statusText = readCount >= n ? 'Finished' : `${readCount} of ${n} finished`;
    statusIcon = readCount >= n ? 'check' : 'collections';
  } else if (totalDurationMs > 0) {
    statusText = formatShelfDuration(totalDurationMs);
    statusIcon = 'headphones';
  }
  return {
    kindLabel,
    countMeta: n === 0 ? `${kindLabel} · empty` : `${kindLabel} · ${n} ${bookWord}`,
    compactCountMeta: n === 0 ? `${kindLabel} · empty` : `${kindLabel} · ${n}`,
    statusText,
    statusIcon,
  };
}

// =========================================================================
// Series, Authors, and Collections list logic
// =========================================================================

export function filterAndSortSeries(
  seriesList: readonly SeriesSummary[],
  query: string,
  sortBy: SeriesSortKey
): SeriesSummary[] {
  const q = query.trim().toLowerCase();
  const list = q
    ? seriesList.filter(
        (s) =>
          s.name.toLowerCase().includes(q) ||
          (s.authors || []).some((a) => a.toLowerCase().includes(q)) ||
          (s.tags || []).some((t) => t.toLowerCase().includes(q))
      )
    : [...seriesList];

  return list.sort((a, b) => {
    switch (sortBy) {
      case 'recent': {
        const ra = tsOf(a.last_read_at);
        const rb = tsOf(b.last_read_at);
        if (ra !== rb) return rb - ra;
        if (a.book_count !== b.book_count) return b.book_count - a.book_count;
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      }
      case 'count':
        if (a.book_count !== b.book_count) return b.book_count - a.book_count;
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      case 'duration':
        if (a.total_duration_ms !== b.total_duration_ms) return b.total_duration_ms - a.total_duration_ms;
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      case 'name':
      default:
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
    }
  });
}

export function filterAndSortAuthors(
  authorsList: readonly AuthorSummary[],
  query: string,
  sortBy: AuthorSortKey
): AuthorSummary[] {
  const q = query.trim().toLowerCase();
  const list = q
    ? authorsList.filter(
        (a) =>
          a.name.toLowerCase().includes(q) ||
          (a.series_names || []).some((s) => s.toLowerCase().includes(q))
      )
    : [...authorsList];

  return list.sort((a, b) => {
    switch (sortBy) {
      case 'name':
        return TEXT_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      case 'duration':
        if (a.total_duration_ms !== b.total_duration_ms) return b.total_duration_ms - a.total_duration_ms;
        return TEXT_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      case 'count':
      default:
        if (a.book_count !== b.book_count) return b.book_count - a.book_count;
        return TEXT_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
    }
  });
}

export function filterAndSortCollections(
  collectionsList: readonly CollectionSummary[],
  query: string,
  sortBy: CollectionSortKey
): CollectionSummary[] {
  const q = query.trim().toLowerCase();
  const list = q
    ? collectionsList.filter(
        (c) =>
          c.name.toLowerCase().includes(q) ||
          (c.description || '').toLowerCase().includes(q) ||
          c.kind.toLowerCase().includes(q)
      )
    : [...collectionsList];

  return list.sort((a, b) => {
    switch (sortBy) {
      case 'count':
        if (a.book_count !== b.book_count) return b.book_count - a.book_count;
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      case 'recent': {
        const ra = tsOf(a.last_read_at || a.latest_added_at);
        const rb = tsOf(b.last_read_at || b.latest_added_at);
        if (ra !== rb) return rb - ra;
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
      }
      case 'name':
      default:
        return TITLE_COLLATOR.compare(a.sort_name || a.name, b.sort_name || b.name);
    }
  });
}

export function splitCollectionsBySharing(collections: readonly CollectionSummary[]): {
  shared: CollectionSummary[];
  personal: CollectionSummary[];
} {
  return {
    shared: collections.filter((c) => c.is_shared),
    personal: collections.filter((c) => !c.is_shared),
  };
}

export function formatEntityCountLine(
  kind: 'series' | 'authors' | 'collections',
  filteredCount: number,
  totalCount: number,
  isFiltered: boolean
): string {
  const prefix = isFiltered ? `${filteredCount} of ${totalCount}` : `${filteredCount}`;
  if (kind === 'series') {
    return `${prefix} series`;
  }
  if (kind === 'authors') {
    return `${prefix} ${totalCount === 1 ? 'author' : 'authors'}`;
  }
  return `${prefix} ${totalCount === 1 ? 'collection' : 'collections'}`;
}

export function computeSeriesTileInfo(series: SeriesSummary): StackTileInfo {
  const n = series.book_count;
  const bookWord = n === 1 ? 'book' : 'books';
  const countMeta = n === 0 ? 'Empty' : `${n} ${bookWord}`;
  let statusText = '';
  let statusIcon: IconName | null = null;

  if (series.read_count > 0 && series.next_book_slug) {
    const seq = series.next_book_sequence ? fmtSeq(series.next_book_sequence) : '';
    if (series.next_book_in_progress) {
      statusText = seq ? `On book ${seq}` : 'In progress';
      statusIcon = 'headphones';
    } else {
      statusText = seq ? `Next #${seq}` : 'Next';
      statusIcon = 'series';
    }
  } else if (series.read_count > 0) {
    statusText = series.read_count >= n ? 'Finished' : `${series.read_count} of ${n} finished`;
    statusIcon = series.read_count >= n ? 'check' : 'series';
  } else if (series.in_progress_count > 0 && series.next_book_slug && series.next_book_in_progress) {
    const seq = series.next_book_sequence ? fmtSeq(series.next_book_sequence) : '';
    statusText = seq ? `On book ${seq}` : 'In progress';
    statusIcon = 'headphones';
  } else if (series.total_duration_ms > 0) {
    statusText = formatShelfDuration(series.total_duration_ms);
    statusIcon = 'headphones';
  }

  return {
    kindLabel: 'Series',
    countMeta,
    compactCountMeta: countMeta,
    statusText,
    statusIcon,
  };
}

export function computeCollectionTileInfo(col: CollectionSummary): StackTileInfo {
  const n = col.book_count;
  const bookWord = n === 1 ? 'book' : 'books';
  const kindLabel = col.kind === 'universe' ? 'Universe' : col.kind === 'catalog' ? 'Catalog' : 'Collection';
  let statusText = '';
  let statusIcon: IconName | null = null;

  if (col.read_count > 0) {
    statusText = col.read_count >= n ? 'Finished' : `${col.read_count} of ${n} finished`;
    statusIcon = col.read_count >= n ? 'check' : 'collections';
  } else if (col.total_duration_ms > 0) {
    statusText = formatShelfDuration(col.total_duration_ms);
    statusIcon = 'headphones';
  }

  return {
    kindLabel,
    countMeta: n === 0 ? `${kindLabel} · empty` : `${kindLabel} · ${n} ${bookWord}`,
    compactCountMeta: n === 0 ? `${kindLabel} · empty` : `${kindLabel} · ${n}`,
    statusText,
    statusIcon,
  };
}

export function formatAuthorSubtitle(author: AuthorSummary, maxSeries = 2): string {
  const count = `${author.book_count} ${author.book_count === 1 ? 'book' : 'books'}`;
  const names = (author.series_names || []).filter(Boolean);
  if (names.length === 0) return count;
  const shown = names.slice(0, maxSeries).join(', ');
  const extra = names.length > maxSeries ? ` +${names.length - maxSeries}` : '';
  return `${count} · ${shown}${extra}`;
}
