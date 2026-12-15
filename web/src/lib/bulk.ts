import type { BookSummary, CollectionSummary } from './api';
import { formatGenres, parseGenres } from './genre.ts';
import { isReadyToSyncBook, type ShelfItem } from './shelf.ts';

export type BulkActionKind =
  | 'set_series'
  | 'clear_series'
  | 'add_collection'
  | 'set_author'
  | 'swap_author_narrator'
  | 'set_genre'
  | 'add_genres'
  | 'remove_genres'
  | 'clear_genre'
  | 'add_tags'
  | 'remove_tags';

export interface BulkOrganizeBody {
  slugs: string[];
  action: BulkActionKind;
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
}

export interface BulkEnrichBody {
  slugs: string[];
  scope: 'missing_any';
}

export type BulkBodyResult<T> = { ok: true; body: T } | { ok: false; error: string };

export interface StackSelectionInfo {
  chosen: number;
  total: number;
  state: 'none' | 'partial' | 'all';
  label: string;
}

export interface BulkShelfCoverage {
  allOnTags: string[];
  hints: Record<string, string>;
  choices: string[];
}

export const NEW_COLLECTION_OPTION = '__new__';

const SUGGESTED_SHELVES = ['kids', 'family', 'fiction', 'nonfiction'] as const;

export function toggleSlugSelection(selected: ReadonlySet<string>, slug: string): Set<string> {
  const next = new Set(selected);
  if (next.has(slug)) next.delete(slug);
  else next.add(slug);
  return next;
}

export function toggleStackSelection(
  selected: ReadonlySet<string>,
  memberSlugs: readonly string[]
): Set<string> {
  const next = new Set(selected);
  if (memberSlugs.length === 0) return next;
  const allChosen = memberSlugs.every((s) => next.has(s));
  if (allChosen) {
    for (const s of memberSlugs) next.delete(s);
  } else {
    for (const s of memberSlugs) next.add(s);
  }
  return next;
}

export function selectAllShowing(
  selected: ReadonlySet<string>,
  showingSlugs: readonly string[]
): Set<string> {
  const next = new Set(selected);
  for (const s of showingSlugs) next.add(s);
  return next;
}

export function clearShowingSelection(
  selected: ReadonlySet<string>,
  showingSlugs: readonly string[]
): Set<string> {
  const next = new Set(selected);
  for (const s of showingSlugs) next.delete(s);
  return next;
}

export function areAllShowingChosen(
  selected: ReadonlySet<string>,
  showingSlugs: readonly string[]
): boolean {
  return showingSlugs.length > 0 && showingSlugs.every((s) => selected.has(s));
}

export function pruneSelectionToBooks(
  selected: ReadonlySet<string>,
  books: readonly BookSummary[]
): Set<string> {
  if (selected.size === 0) return new Set();
  const known = new Set(books.map((b) => b.slug));
  let changed = false;
  for (const slug of selected) {
    if (!known.has(slug)) {
      changed = true;
      break;
    }
  }
  if (!changed) return new Set(selected);
  const next = new Set<string>();
  for (const slug of selected) {
    if (known.has(slug)) next.add(slug);
  }
  return next;
}

export function flattenShelfItemBooks(items: readonly ShelfItem[]): BookSummary[] {
  const out: BookSummary[] = [];
  const seen = new Set<string>();
  for (const item of items) {
    if (item.kind === 'book') {
      if (!seen.has(item.book.slug)) {
        seen.add(item.book.slug);
        out.push(item.book);
      }
    } else {
      for (const b of item.books) {
        if (!seen.has(b.slug)) {
          seen.add(b.slug);
          out.push(b);
        }
      }
    }
  }
  return out;
}

/**
 * Return chosen slugs in the order they currently show on the shelf, followed by
 * any chosen books hidden by the active search or filters (in `allBooks` order, then set order).
 */
export function orderedChosenSlugs(
  selected: ReadonlySet<string>,
  shelfOrderBooks: readonly BookSummary[],
  allBooks: readonly BookSummary[] = []
): string[] {
  if (selected.size === 0) return [];
  const out: string[] = [];
  const seen = new Set<string>();
  for (const b of shelfOrderBooks) {
    if (selected.has(b.slug) && !seen.has(b.slug)) {
      seen.add(b.slug);
      out.push(b.slug);
    }
  }
  for (const b of allBooks) {
    if (selected.has(b.slug) && !seen.has(b.slug)) {
      seen.add(b.slug);
      out.push(b.slug);
    }
  }
  for (const slug of selected) {
    if (!seen.has(slug)) {
      seen.add(slug);
      out.push(slug);
    }
  }
  return out;
}

export function computeStackSelection(
  selected: ReadonlySet<string>,
  memberSlugs: readonly string[]
): StackSelectionInfo {
  const total = memberSlugs.length;
  if (total === 0) {
    return { chosen: 0, total: 0, state: 'none', label: '' };
  }
  let chosen = 0;
  for (const s of memberSlugs) {
    if (selected.has(s)) chosen++;
  }
  if (chosen === 0) {
    return { chosen: 0, total, state: 'none', label: '' };
  }
  const state = chosen === total ? 'all' : 'partial';
  return {
    chosen,
    total,
    state,
    label: `${chosen} of ${total} chosen`,
  };
}

/**
 * Strict positive number parsing for "Start at" (supports decimals like 2.5).
 * Blank defaults to 1; rejects 0, negatives, trailing text, and malformed decimals.
 */
export function parseBulkStartIndex(raw: string): number | null {
  const t = raw.trim();
  if (!t) return 1;
  // A decimal keypad in a comma locale types "2,5".
  if (!/^\d+(?:[.,]\d+)?$/.test(t)) return null;
  const n = Number(t.replace(',', '.'));
  if (!Number.isFinite(n) || n <= 0) return null;
  return n;
}

export function buildBulkSetSeriesBody(
  slugs: readonly string[],
  seriesName: string,
  autoNumber: boolean,
  startIndexRaw: string
): BulkBodyResult<BulkOrganizeBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  const name = seriesName.trim();
  if (!name) {
    return { ok: false, error: 'Enter a series name.' };
  }
  let startIndex = 1;
  if (autoNumber) {
    const parsed = parseBulkStartIndex(startIndexRaw);
    if (parsed === null) {
      return { ok: false, error: 'Enter a number greater than 0, like 1 or 2.5.' };
    }
    startIndex = parsed;
  }
  return {
    ok: true,
    body: {
      slugs: [...slugs],
      action: 'set_series',
      series_name: name,
      auto_number: autoNumber,
      start_index: startIndex,
    },
  };
}

export function buildBulkAddCollectionBody(
  slugs: readonly string[],
  selectedValue: string,
  newCollectionName: string
): BulkBodyResult<BulkOrganizeBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  const slug = selectedValue.trim();
  if (slug && slug !== NEW_COLLECTION_OPTION) {
    return {
      ok: true,
      body: {
        slugs: [...slugs],
        action: 'add_collection',
        collection_slug: slug,
      },
    };
  }
  const name = newCollectionName.trim();
  if (!name) {
    return { ok: false, error: 'Enter a collection name.' };
  }
  return {
    ok: true,
    body: {
      slugs: [...slugs],
      action: 'add_collection',
      collection_name: name,
    },
  };
}

export function buildBulkAuthorBody(
  slugs: readonly string[],
  mode: 'set' | 'swap',
  author: string,
  narrator: string
): BulkBodyResult<BulkOrganizeBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  const auth = author.trim();
  const narr = narrator.trim();
  if (mode === 'swap') {
    const body: BulkOrganizeBody = {
      slugs: [...slugs],
      action: 'swap_author_narrator',
    };
    if (auth) body.author = auth;
    return { ok: true, body };
  }
  if (!auth) {
    return { ok: false, error: 'Enter an author name.' };
  }
  const body: BulkOrganizeBody = {
    slugs: [...slugs],
    action: 'set_author',
    author: auth,
  };
  if (narr) body.narrator = narr;
  return { ok: true, body };
}

export function buildBulkGenreBody(
  slugs: readonly string[],
  mode: 'add' | 'replace' | 'clear',
  rawGenre: string
): BulkBodyResult<BulkOrganizeBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  if (mode === 'clear') {
    return {
      ok: true,
      body: {
        slugs: [...slugs],
        action: 'clear_genre',
      },
    };
  }
  const parsed = parseGenres(rawGenre);
  if (parsed.length === 0) {
    return { ok: false, error: 'Enter at least one genre.' };
  }
  if (mode === 'add') {
    return {
      ok: true,
      body: {
        slugs: [...slugs],
        action: 'add_genres',
        genres: parsed,
      },
    };
  }
  return {
    ok: true,
    body: {
      slugs: [...slugs],
      action: 'set_genre',
      genre: formatGenres(parsed),
    },
  };
}

export function buildBulkTagsBody(
  slugs: readonly string[],
  action: 'add_tags' | 'remove_tags',
  tags: readonly string[]
): BulkBodyResult<BulkOrganizeBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  const clean = Array.from(
    new Set(tags.map((t) => t.trim().toLowerCase()).filter(Boolean))
  );
  if (clean.length === 0) {
    return { ok: false, error: 'Enter a shelf name.' };
  }
  return {
    ok: true,
    body: {
      slugs: [...slugs],
      action,
      tags: clean,
    },
  };
}

export function buildBulkClearSeriesBody(
  slugs: readonly string[]
): BulkBodyResult<BulkOrganizeBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  return {
    ok: true,
    body: {
      slugs: [...slugs],
      action: 'clear_series',
    },
  };
}

export function buildBulkEnrichBody(
  slugs: readonly string[]
): BulkBodyResult<BulkEnrichBody> {
  if (slugs.length === 0) {
    return { ok: false, error: 'Choose at least one book.' };
  }
  return {
    ok: true,
    body: {
      slugs: [...slugs],
      scope: 'missing_any',
    },
  };
}

export function computeBulkShelfCoverage(
  chosenBooks: readonly BookSummary[],
  allKnownTags: readonly string[]
): BulkShelfCoverage {
  const total = chosenBooks.length;
  const counts = new Map<string, number>();
  const allSet = new Set<string>(SUGGESTED_SHELVES);

  for (const raw of allKnownTags) {
    const t = raw.trim().toLowerCase();
    if (t) allSet.add(t);
  }

  for (const book of chosenBooks) {
    const bookTags = new Set<string>();
    for (const raw of book.tags || []) {
      const t = raw.trim().toLowerCase();
      if (t) {
        bookTags.add(t);
        allSet.add(t);
      }
    }
    for (const t of bookTags) {
      counts.set(t, (counts.get(t) ?? 0) + 1);
    }
  }

  const allOnTags: string[] = [];
  const hints: Record<string, string> = {};

  if (total > 0) {
    for (const [tag, count] of counts.entries()) {
      if (count === total) {
        allOnTags.push(tag);
      } else if (count > 0) {
        hints[tag] = `${count} of ${total} books`;
      }
    }
  }

  allOnTags.sort();
  return {
    allOnTags,
    hints,
    choices: Array.from(allSet).sort(),
  };
}

export function buildEditableCollectionOptions(
  collections: readonly CollectionSummary[]
): Array<{ value: string; label: string }> {
  const editable = collections.filter((c) => c.can_edit);
  return [
    ...editable.map((c) => ({ value: c.slug, label: c.name })),
    { value: NEW_COLLECTION_OPTION, label: 'New collection…' },
  ];
}

export function formatChosenBarLabel(count: number): string {
  return count === 0 ? 'Choose books' : `${count} chosen`;
}

export function formatBulkSheetTitle(count: number): string {
  return count === 1 ? '1 book' : `${count} books`;
}

export function formatBulkRemoveSeriesConfirm(count: number): string {
  if (count === 1) {
    return 'Remove 1 book from its series? The book stays in your library.';
  }
  return `Remove ${count} books from their series? The books stay in your library.`;
}

export function formatBulkSwapConfirmMessage(
  count: number,
  replacementAuthor: string
): string {
  const repl = replacementAuthor.trim();
  const scope = count === 1 ? 'this book' : `all ${count} books`;
  if (repl) {
    return `Move the current author to Narrator and set Author to “${repl}” on ${scope}?`;
  }
  return `Swap Author and Narrator on ${scope}? Each author moves to Narrator, and each narrator to Author.`;
}

export interface BulkSyncTargets {
  readySlugs: string[];
  queueableSlugs: string[];
  alreadyActiveCount: number;
}

export function computeBulkSyncTargets(
  books: readonly BookSummary[],
  activeJobSlugs: ReadonlySet<string>
): BulkSyncTargets {
  const readySlugs: string[] = [];
  const queueableSlugs: string[] = [];
  let alreadyActiveCount = 0;
  const seen = new Set<string>();
  for (const b of books) {
    if (seen.has(b.slug)) continue;
    seen.add(b.slug);
    if (!isReadyToSyncBook(b)) continue;
    readySlugs.push(b.slug);
    if (activeJobSlugs.has(b.slug)) {
      alreadyActiveCount++;
    } else {
      queueableSlugs.push(b.slug);
    }
  }
  return { readySlugs, queueableSlugs, alreadyActiveCount };
}

export function formatBulkSyncConfirmMessage(
  queueableCount: number,
  alreadyActiveCount = 0
): string {
  const base =
    queueableCount === 1
      ? 'Sync 1 audiobook in the background?'
      : `Sync ${queueableCount} audiobooks in the background? Books sync one at a time on the server while you keep reading.`;
  if (alreadyActiveCount > 0) {
    const activeNote =
      alreadyActiveCount === 1
        ? '1 other book is already syncing.'
        : `${alreadyActiveCount} other books are already syncing.`;
    return `${base} ${activeNote}`;
  }
  return base;
}

export function formatBulkSyncToast(res: {
  queued: number;
  already_active: number;
  already_synced: number;
  skipped: number;
  errors?: readonly { slug: string; error: string }[];
}): string {
  const errCount = res.errors?.length ?? 0;
  if (res.queued > 0) {
    const base =
      res.queued === 1
        ? 'Queued 1 audiobook to sync'
        : `Queued ${res.queued} audiobooks to sync`;
    const notes: string[] = [];
    if (res.already_active > 0) notes.push(`${res.already_active} already syncing`);
    if (errCount > 0) notes.push(`${errCount} could not be queued`);
    return notes.length > 0 ? `${base} (${notes.join(', ')}).` : `${base}.`;
  }
  if (res.already_active > 0) {
    return res.already_active === 1
      ? 'That audiobook is already syncing.'
      : 'Those audiobooks are already syncing.';
  }
  if (errCount > 0) {
    return res.errors?.[0]?.error || 'Could not queue audiobook sync.';
  }
  return 'No audiobooks ready to sync.';
}
