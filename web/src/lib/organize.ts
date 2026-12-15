import type {
  AuthorSummary,
  BookSummary,
  CollectionDetailResponse,
  CollectionSummary,
  JobRow,
  SeriesBookEntry,
  SeriesOrderPreview,
  SeriesSummary,
} from './api';

export const DEFAULT_ORGANIZE_LIST_LIMIT = 40;

const SUGGESTED_SHELVES = ['kids', 'family', 'fiction', 'nonfiction'] as const;

export type CollectionKind = 'manual' | 'universe' | 'catalog';

export const COLLECTION_KIND_OPTIONS: ReadonlyArray<{
  value: CollectionKind;
  label: string;
  hint: string;
}> = [
  {
    value: 'manual',
    label: 'Collection',
    hint: 'Reading list or hand-picked set',
  },
  {
    value: 'universe',
    label: 'Universe',
    hint: 'Shared world spanning multiple series',
  },
  {
    value: 'catalog',
    label: 'Catalog',
    hint: 'Lectures, essays or anthologies',
  },
];

export interface SeriesDetailsDraft {
  name: string;
  description: string;
}

export interface SeriesDetailsPatch {
  name?: string;
  description?: string;
}

export interface SeriesOrderDraftItem {
  book_slug: string;
  title: string;
  cover_path?: string;
  updated_at?: string;
  year: number;
  origYear: number;
  origSeq: number;
  sequence: string;
  origSequenceText: string;
  sequence_label: string;
  syncNote?: string;
  syncStatus?: string;
}

export interface SeriesOrderPayloadEntry {
  book_slug: string;
  sequence: number;
  sequence_label?: string;
  year?: number;
}

export interface CollectionDetailsDraft {
  name: string;
  description: string;
  kind: CollectionKind;
}

export interface CollectionDetailsPatch {
  name?: string;
  description?: string;
  kind?: CollectionKind;
}

export interface AuthorDetailsDraft {
  name: string;
  bio: string;
}

export interface AuthorDetailsPatch {
  name?: string;
  bio?: string;
}

export interface ShelfCoverage {
  total: number;
  choices: string[];
  allOnTags: string[];
  hints: Record<string, string>;
}

/**
 * Strict series book number parser shared with Book settings:
 * empty -> 0 (unnumbered), "2", "2.5", "2,5" or "2." -> number, anything else -> null.
 */
export function parseOrderSequenceDraft(raw: string): number | null {
  const s = (raw || '').trim();
  if (!s) return 0;
  return /^\d{1,4}([.,]\d{0,2})?$/.test(s) ? Number(s.replace(',', '.')) : null;
}

export function formatOrderSequence(seq?: number): string {
  if (!seq || !Number.isFinite(seq) || seq <= 0) return '';
  return String(Number(seq.toFixed(2)));
}

export function formatOrderNumberDisplay(seq?: number): string {
  if (!seq || !Number.isFinite(seq) || seq <= 0) return '—';
  return `#${Number(seq.toFixed(2))}`;
}

export function normalizeCollectionKind(raw?: string): CollectionKind {
  if (raw === 'universe' || raw === 'catalog') return raw;
  return 'manual';
}

function carryText(current: string, prevSaved: string, nextSaved: string): string {
  if (current.trim() !== prevSaved.trim()) return current;
  return prevSaved === nextSaved ? current : nextSaved;
}

/* ── Series details ──────────────────────────────────────────────────────── */

export function draftFromSeries(
  series: Pick<SeriesSummary, 'name' | 'description'>
): SeriesDetailsDraft {
  return {
    name: series.name || '',
    description: series.description || '',
  };
}

export function buildSeriesDetailsPatch(
  saved: Pick<SeriesSummary, 'name' | 'description'>,
  draft: SeriesDetailsDraft
): SeriesDetailsPatch {
  const patch: SeriesDetailsPatch = {};
  const savedName = (saved.name || '').trim();
  const nextName = (draft.name || '').trim();
  if (nextName && nextName !== savedName) {
    patch.name = nextName;
  }
  const savedDesc = (saved.description || '').trim();
  const nextDesc = (draft.description || '').trim();
  if (nextDesc !== savedDesc) {
    patch.description = nextDesc;
  }
  return patch;
}

export function isSeriesDetailsDirty(
  saved: Pick<SeriesSummary, 'name' | 'description'>,
  draft: SeriesDetailsDraft
): boolean {
  return Object.keys(buildSeriesDetailsPatch(saved, draft)).length > 0;
}

export function rebaseSeriesDetailsDraft(
  draft: SeriesDetailsDraft,
  prev: Pick<SeriesSummary, 'name' | 'description'>,
  next: Pick<SeriesSummary, 'name' | 'description'>
): SeriesDetailsDraft {
  const was = draftFromSeries(prev);
  const now = draftFromSeries(next);
  return {
    name: carryText(draft.name, was.name, now.name),
    description: carryText(draft.description, was.description, now.description),
  };
}

/* ── Series book order ───────────────────────────────────────────────────── */

export function orderDraftFromSeriesBooks(
  entries: readonly SeriesBookEntry[]
): SeriesOrderDraftItem[] {
  return (entries || []).map((e) => {
    const seqText = formatOrderSequence(e.sequence);
    const yr = e.book.year || 0;
    return {
      book_slug: e.book.slug,
      title: e.book.title,
      cover_path: e.book.cover_path,
      updated_at: e.book.updated_at,
      year: yr,
      origYear: yr,
      origSeq: e.sequence > 0 ? e.sequence : 0,
      sequence: seqText,
      origSequenceText: seqText,
      sequence_label: e.sequence_label || '',
    };
  });
}

export function validateSeriesOrderDraft(
  draft: readonly SeriesOrderDraftItem[]
): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const item of draft) {
    const trimmed = (item.sequence || '').trim();
    if (trimmed === item.origSequenceText) continue;
    if (parseOrderSequenceDraft(item.sequence) === null) {
      errors[item.book_slug] = 'Enter a number, like 2 or 2.5';
    }
  }
  return errors;
}

/** The number a row stands for. An untouched row keeps its saved number exactly: the field shows
 * two decimals at most, and reading that text back would round a saved 1.125 to 1.13. */
function orderDraftSequence(item: SeriesOrderDraftItem): number {
  if ((item.sequence || '').trim() === item.origSequenceText) return item.origSeq;
  const parsed = parseOrderSequenceDraft(item.sequence);
  return parsed !== null ? parsed : item.origSeq;
}

export function isSeriesOrderDirty(
  savedEntries: readonly SeriesBookEntry[],
  draft: readonly SeriesOrderDraftItem[]
): boolean {
  if (Object.keys(validateSeriesOrderDraft(draft)).length > 0) return true;
  if (savedEntries.length !== draft.length) return true;
  for (let i = 0; i < draft.length; i++) {
    const item = draft[i];
    const saved = savedEntries[i];
    if (!saved || saved.book.slug !== item.book_slug) return true;
    const seq = orderDraftSequence(item);
    const savedSeq = saved.sequence > 0 ? saved.sequence : 0;
    if (Math.abs(seq - savedSeq) > 0.001) return true;
    const savedYr = saved.book.year || 0;
    if (item.year >= 1000 && item.year <= 2100 && item.year !== savedYr) return true;
  }
  return false;
}

export function buildSeriesOrderPayload(draft: readonly SeriesOrderDraftItem[]): {
  books: SeriesOrderPayloadEntry[];
  yearUpdates: number;
} {
  let yearUpdates = 0;
  const books: SeriesOrderPayloadEntry[] = draft.map((item) => {
    const seq = Math.max(0, orderDraftSequence(item));
    const yearChanged = item.year >= 1000 && item.year <= 2100 && item.year !== item.origYear;
    if (yearChanged) yearUpdates++;
    const entry: SeriesOrderPayloadEntry = {
      book_slug: item.book_slug,
      sequence: seq,
    };
    const lbl = item.sequence_label.trim();
    const seqChanged = Math.abs(seq - item.origSeq) > 0.001;
    const isPlainNumericLabel = /^#?\d+(?:\.\d+)?$/.test(lbl);
    if (lbl && !(seqChanged && isPlainNumericLabel)) {
      entry.sequence_label = lbl;
    }
    if (yearChanged) entry.year = item.year;
    return entry;
  });
  return { books, yearUpdates };
}

export function autoNumberOrderDraft(
  draft: readonly SeriesOrderDraftItem[]
): SeriesOrderDraftItem[] {
  return draft.map((item, i) => ({
    ...item,
    sequence: String(i + 1),
  }));
}

export function sortAndNumberOrderDraftByYear(
  draft: readonly SeriesOrderDraftItem[]
): SeriesOrderDraftItem[] {
  const sorted = [...draft].sort((a, b) => {
    const ya = a.year || 0;
    const yb = b.year || 0;
    if ((ya > 0) !== (yb > 0)) return ya > 0 ? -1 : 1;
    if (ya !== yb) return ya - yb;
    const pa = parseOrderSequenceDraft(a.sequence);
    const pb = parseOrderSequenceDraft(b.sequence);
    const sa = pa && pa > 0 ? pa : 99999;
    const sb = pb && pb > 0 ? pb : 99999;
    if (sa !== sb) return sa - sb;
    return a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' });
  });
  return sorted.map((item, i) => ({
    ...item,
    sequence: String(i + 1),
  }));
}

export function moveOrderDraftItem(
  draft: readonly SeriesOrderDraftItem[],
  index: number,
  delta: -1 | 1
): { items: SeriesOrderDraftItem[]; nextIndex: number } {
  const nextIndex = index + delta;
  if (index < 0 || index >= draft.length || nextIndex < 0 || nextIndex >= draft.length) {
    return { items: [...draft], nextIndex: index };
  }
  const copy = [...draft];
  const moved = copy[index];
  const neighbor = copy[nextIndex];
  // The server sorts series books by `sequence`, then unnumbered books by title, so a move only
  // persists if the numbers say the same thing as the rows. Two different numbers swap, which
  // keeps schemes like 0.5 and 2.5. Anything else (an unnumbered book, a shared number, junk)
  // has no number to trade: the rows swap and `settleOrderNumbers` gives numbers to the rows
  // that need one, and to no others.
  const movedSeq = positiveOrderSequence(moved.sequence);
  const neighborSeq = positiveOrderSequence(neighbor.sequence);
  const canSwap =
    movedSeq !== null && neighborSeq !== null && Math.abs(movedSeq - neighborSeq) > 0.001;
  if (canSwap) {
    copy[index] = { ...neighbor, sequence: moved.sequence };
    copy[nextIndex] = { ...moved, sequence: neighbor.sequence };
  } else {
    copy[index] = neighbor;
    copy[nextIndex] = moved;
  }
  return { items: settleOrderNumbers(copy, Math.min(index, nextIndex)), nextIndex };
}

function positiveOrderSequence(raw: string): number | null {
  const n = parseOrderSequenceDraft(raw);
  return n !== null && n > 0 ? n : null;
}

/**
 * Make the numbers agree with the rows after a move whose upper row is `upper`, changing as
 * little as possible. Above the move, numbers are left alone and only blanks are filled, since
 * an unnumbered book cannot sit above a numbered one. From the move down, a row keeps its number
 * if it is larger than the one before it and otherwise takes the next whole number, so gaps left
 * for books not in the library survive. Unnumbered books below the move stay unnumbered: they
 * were in title order and still are.
 */
function settleOrderNumbers(
  rows: readonly SeriesOrderDraftItem[],
  upper: number
): SeriesOrderDraftItem[] {
  let prev = 0;
  return rows.map((item, i) => {
    const n = positiveOrderSequence(item.sequence);
    if (n !== null && (i < upper || n > prev + 0.001)) {
      prev = Math.max(prev, n);
      return item;
    }
    if (n === null && i > upper) return item;
    prev = Math.floor(prev) + 1;
    return { ...item, sequence: String(prev) };
  });
}

export function removeOrderDraftItem(
  draft: readonly SeriesOrderDraftItem[],
  bookSlug: string
): SeriesOrderDraftItem[] {
  return draft.filter((item) => item.book_slug !== bookSlug);
}

export function syncPreviewMatchesCurrent(preview: SeriesOrderPreview): boolean {
  return (
    preview.changed_seq_count === 0 &&
    preview.changed_year_count === 0 &&
    preview.mismatch_count === 0
  );
}

export function syncPreviewHasActionableChanges(
  preview: SeriesOrderPreview,
  applyYears: boolean
): boolean {
  return preview.changed_seq_count > 0 || (applyYears && preview.changed_year_count > 0);
}

export function applySyncPreviewToOrderDraft(
  draft: readonly SeriesOrderDraftItem[],
  preview: SeriesOrderPreview,
  applyYears: boolean
): SeriesOrderDraftItem[] {
  const bySlug = new Map(preview.items.map((it) => [it.book_slug, it]));
  const updated = draft.map((item) => {
    const sug = bySlug.get(item.book_slug);
    if (!sug) return item;
    const nextSeq =
      sug.suggested_sequence && sug.suggested_sequence > 0
        ? formatOrderSequence(sug.suggested_sequence)
        : item.sequence;
    const nextYear =
      applyYears && sug.suggested_year && sug.suggested_year > 0 ? sug.suggested_year : item.year;
    const syncNote =
      sug.note ||
      (sug.status === 'series_mismatch' && sug.matched_series
        ? `Listed under ${sug.matched_series}`
        : undefined);
    return {
      ...item,
      sequence: nextSeq,
      year: nextYear,
      syncStatus: sug.status,
      syncNote,
    };
  });
  updated.sort((a, b) => {
    const pa = parseOrderSequenceDraft(a.sequence) || 0;
    const pb = parseOrderSequenceDraft(b.sequence) || 0;
    if ((pa > 0) !== (pb > 0)) return pa > 0 ? -1 : 1;
    if (pa !== pb) return pa - pb;
    const ya = a.year || 0;
    const yb = b.year || 0;
    if ((ya > 0) !== (yb > 0)) return ya > 0 ? -1 : 1;
    if (ya !== yb) return ya - yb;
    return a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' });
  });
  return updated;
}

/**
 * Rebase a series order draft when the server refreshes `books` (e.g. after adding a book
 * or an external library update). When the draft is clean, adopt the server order directly;
 * when dirty, keep the user's edited rows/order/removals and append newly added books.
 */
export function rebaseSeriesOrderDraft(
  draft: readonly SeriesOrderDraftItem[],
  prevEntries: readonly SeriesBookEntry[],
  nextEntries: readonly SeriesBookEntry[]
): SeriesOrderDraftItem[] {
  if (!isSeriesOrderDirty(prevEntries, draft)) {
    return orderDraftFromSeriesBooks(nextEntries);
  }
  const prevSlugs = new Set(prevEntries.map((e) => e.book.slug));
  const nextBySlug = new Map(nextEntries.map((e) => [e.book.slug, e]));
  const kept: SeriesOrderDraftItem[] = [];
  const keptSlugs = new Set<string>();

  for (const item of draft) {
    const fresh = nextBySlug.get(item.book_slug);
    if (!fresh) continue;
    const freshYear = fresh.book.year || 0;
    const freshSeq = fresh.sequence > 0 ? fresh.sequence : 0;
    const freshSeqText = formatOrderSequence(freshSeq);
    const seqTouched = item.sequence.trim() !== item.origSequenceText;
    const yearTouched = item.year !== item.origYear;
    kept.push({
      ...item,
      title: fresh.book.title,
      cover_path: fresh.book.cover_path,
      updated_at: fresh.book.updated_at,
      origYear: freshYear,
      year: yearTouched ? item.year : freshYear,
      origSeq: freshSeq,
      origSequenceText: freshSeqText,
      sequence: seqTouched ? item.sequence : freshSeqText,
      sequence_label: fresh.sequence_label || item.sequence_label,
    });
    keptSlugs.add(item.book_slug);
  }

  for (const fresh of nextEntries) {
    if (!prevSlugs.has(fresh.book.slug) && !keptSlugs.has(fresh.book.slug)) {
      kept.push(...orderDraftFromSeriesBooks([fresh]));
    }
  }
  return kept;
}

/* ── Collection details ──────────────────────────────────────────────────── */

export function draftFromCollection(
  col: Pick<CollectionSummary, 'name' | 'description' | 'kind'>
): CollectionDetailsDraft {
  return {
    name: col.name || '',
    description: col.description || '',
    kind: normalizeCollectionKind(col.kind),
  };
}

export function buildCollectionDetailsPatch(
  saved: Pick<CollectionSummary, 'name' | 'description' | 'kind'>,
  draft: CollectionDetailsDraft
): CollectionDetailsPatch {
  const patch: CollectionDetailsPatch = {};
  const savedName = (saved.name || '').trim();
  const nextName = (draft.name || '').trim();
  if (nextName && nextName !== savedName) {
    patch.name = nextName;
  }
  const savedDesc = (saved.description || '').trim();
  const nextDesc = (draft.description || '').trim();
  if (nextDesc !== savedDesc) {
    patch.description = nextDesc;
  }
  const savedKind = normalizeCollectionKind(saved.kind);
  const nextKind = normalizeCollectionKind(draft.kind);
  if (nextKind !== savedKind) {
    patch.kind = nextKind;
  }
  return patch;
}

export function isCollectionDetailsDirty(
  saved: Pick<CollectionSummary, 'name' | 'description' | 'kind'>,
  draft: CollectionDetailsDraft
): boolean {
  return Object.keys(buildCollectionDetailsPatch(saved, draft)).length > 0;
}

export function rebaseCollectionDetailsDraft(
  draft: CollectionDetailsDraft,
  prev: Pick<CollectionSummary, 'name' | 'description' | 'kind'>,
  next: Pick<CollectionSummary, 'name' | 'description' | 'kind'>
): CollectionDetailsDraft {
  const was = draftFromCollection(prev);
  const now = draftFromCollection(next);
  return {
    name: carryText(draft.name, was.name, now.name),
    description: carryText(draft.description, was.description, now.description),
    kind: draft.kind === was.kind ? now.kind : draft.kind,
  };
}

/* ── Author details ──────────────────────────────────────────────────────── */

export function draftFromAuthor(
  author: Pick<AuthorSummary, 'name' | 'bio'>
): AuthorDetailsDraft {
  return {
    name: author.name || '',
    bio: author.bio || '',
  };
}

export function buildAuthorDetailsPatch(
  saved: Pick<AuthorSummary, 'name' | 'bio'>,
  draft: AuthorDetailsDraft
): AuthorDetailsPatch {
  const patch: AuthorDetailsPatch = {};
  const savedName = (saved.name || '').trim();
  const nextName = (draft.name || '').trim();
  if (nextName && nextName !== savedName) {
    patch.name = nextName;
  }
  const savedBio = (saved.bio || '').trim();
  const nextBio = (draft.bio || '').trim();
  if (nextBio !== savedBio) {
    patch.bio = nextBio;
  }
  return patch;
}

export function isAuthorDetailsDirty(
  saved: Pick<AuthorSummary, 'name' | 'bio'>,
  draft: AuthorDetailsDraft
): boolean {
  return Object.keys(buildAuthorDetailsPatch(saved, draft)).length > 0;
}

export function rebaseAuthorDetailsDraft(
  draft: AuthorDetailsDraft,
  prev: Pick<AuthorSummary, 'name' | 'bio'>,
  next: Pick<AuthorSummary, 'name' | 'bio'>
): AuthorDetailsDraft {
  const was = draftFromAuthor(prev);
  const now = draftFromAuthor(next);
  return {
    name: carryText(draft.name, was.name, now.name),
    bio: carryText(draft.bio, was.bio, now.bio),
  };
}

/* ── Shelf coverage & member resolution ──────────────────────────────────── */

export function computeShelfCoverage(
  books: ReadonlyArray<{ tags?: readonly string[] }>,
  allTags: readonly string[] = []
): ShelfCoverage {
  const total = books.length;
  const counts = new Map<string, number>();
  const choiceSet = new Set<string>(SUGGESTED_SHELVES);

  for (const raw of allTags) {
    const t = raw.trim().toLowerCase();
    if (t) choiceSet.add(t);
  }

  for (const b of books) {
    const seenInBook = new Set<string>();
    for (const raw of b.tags || []) {
      const t = raw.trim().toLowerCase();
      if (!t || seenInBook.has(t)) continue;
      seenInBook.add(t);
      choiceSet.add(t);
      counts.set(t, (counts.get(t) || 0) + 1);
    }
  }

  const choices = Array.from(choiceSet).sort();
  const allOnTags: string[] = [];
  const hints: Record<string, string> = {};

  if (total > 0) {
    for (const t of choices) {
      const count = counts.get(t) || 0;
      if (count === total) {
        allOnTags.push(t);
      } else if (count > 0) {
        hints[t] = `${count} of ${total} books`;
      }
    }
  }

  return { total, choices, allOnTags, hints };
}

export function resolveCollectionMemberBooks(
  detail: CollectionDetailResponse,
  allBooks: readonly BookSummary[]
): BookSummary[] {
  const bySlug = new Map<string, BookSummary>();
  for (const b of allBooks) bySlug.set(b.slug, b);
  for (const b of detail.books || []) {
    if (!bySlug.has(b.slug)) bySlug.set(b.slug, b);
  }
  const memberSlugs = detail.collection.member_book_slugs || [];
  if (memberSlugs.length === 0) {
    return detail.books || [];
  }
  const out: BookSummary[] = [];
  const seen = new Set<string>();
  for (const s of memberSlugs) {
    if (seen.has(s)) continue;
    seen.add(s);
    const found = bySlug.get(s);
    if (found) out.push(found);
  }
  return out;
}

/* ── Search filters & job / copy helpers ─────────────────────────────────── */

export function filterBooksToAddToSeries(
  allBooks: readonly BookSummary[],
  memberSlugSet: ReadonlySet<string>,
  query: string
): BookSummary[] {
  const q = (query || '').trim().toLowerCase();
  if (!q) return [];
  return allBooks.filter(
    (b) =>
      !memberSlugSet.has(b.slug) &&
      (b.title.toLowerCase().includes(q) ||
        (b.author || '').toLowerCase().includes(q) ||
        (b.series || '').toLowerCase().includes(q))
  );
}

export function filterSeriesToAddToCollection(
  allSeries: readonly SeriesSummary[],
  memberSeriesSlugSet: ReadonlySet<string>,
  query: string
): SeriesSummary[] {
  const q = (query || '').trim().toLowerCase();
  if (!q) return [];
  return allSeries.filter(
    (s) =>
      !memberSeriesSlugSet.has(s.slug) &&
      (s.name.toLowerCase().includes(q) ||
        (s.authors || []).some((a) => a.toLowerCase().includes(q)))
  );
}

export function filterBooksToAddToCollection(
  allBooks: readonly BookSummary[],
  memberBookSlugSet: ReadonlySet<string>,
  query: string
): BookSummary[] {
  const q = (query || '').trim().toLowerCase();
  if (!q) return [];
  return allBooks.filter(
    (b) =>
      !memberBookSlugSet.has(b.slug) &&
      (b.title.toLowerCase().includes(q) || (b.author || '').toLowerCase().includes(q))
  );
}

export function findActiveSeriesEnrichJob(
  jobs: readonly JobRow[],
  seriesSlug: string
): { forThisSeries: JobRow | null; otherRunning: JobRow | null } {
  const active = jobs.find(
    (j) => j.kind === 'enrich_metadata' && (j.status === 'running' || j.status === 'queued')
  );
  if (!active) return { forThisSeries: null, otherRunning: null };
  if (active.book_slug === seriesSlug) {
    return { forThisSeries: active, otherRunning: null };
  }
  return { forThisSeries: null, otherRunning: active };
}

export function formatSwapNarratorConfirmMessage(
  authorName: string,
  bookCount: number,
  replacementAuthor: string
): string {
  const repl = (replacementAuthor || '').trim();
  const scope = bookCount === 1 ? 'this book' : `all ${bookCount} books`;
  if (repl) {
    return `Move “${authorName}” to Narrator and set Author to “${repl}” on ${scope}?`;
  }
  return `Move “${authorName}” to Narrator and clear Author on ${scope}?`;
}

export const IGNORED_CLEANUP_STORAGE_KEY = 'vv:ignoredCleanupSuggestions';

export interface MinimalStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

function defaultLocalStorage(): MinimalStorage | null {
  try {
    return typeof localStorage !== 'undefined' ? localStorage : null;
  } catch {
    return null;
  }
}

export function readIgnoredCleanupIds(storage: MinimalStorage | null = defaultLocalStorage()): Set<string> {
  if (!storage) return new Set();
  try {
    const raw = storage.getItem(IGNORED_CLEANUP_STORAGE_KEY);
    if (!raw) return new Set();
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return new Set();
    return new Set(
      parsed.filter((v): v is string => typeof v === 'string' && v.trim().length > 0)
    );
  } catch {
    return new Set();
  }
}

export function writeIgnoredCleanupIds(
  ids: ReadonlySet<string>,
  storage: MinimalStorage | null = defaultLocalStorage()
): void {
  if (!storage) return;
  try {
    const list = Array.from(ids).filter((v) => v.trim().length > 0);
    if (list.length === 0) {
      storage.removeItem(IGNORED_CLEANUP_STORAGE_KEY);
    } else {
      storage.setItem(IGNORED_CLEANUP_STORAGE_KEY, JSON.stringify(list));
    }
  } catch {
    // Ignore storage quota / private-mode write errors.
  }
}

/**
 * Drop stored ignore IDs that no longer match any active server cleanup suggestion,
 * keeping localStorage bounded and self-cleaning.
 */
export function pruneIgnoredCleanupIds(
  stored: ReadonlySet<string>,
  activeSuggestionIds: readonly string[]
): Set<string> {
  const active = new Set(activeSuggestionIds);
  const next = new Set<string>();
  for (const id of stored) {
    if (active.has(id)) next.add(id);
  }
  return next;
}
