export const NAV_STATE_KEY = '__vvNav';

export type ArrivalKind = 'push' | 'history';

export type NavDirection = 'none' | 'back' | 'forward' | 'push';

export type BookBackLabel = 'Library' | 'Series' | 'Author' | 'Collection';

export type DetailBackLabel =
  | 'Library'
  | 'Series'
  | 'Authors'
  | 'Author'
  | 'Collections'
  | 'Collection'
  | 'Book';

export interface NavEntry {
  pos: number;
  path: string;
}

export interface NavPushOutcome {
  kind: 'same' | 'push';
  pos: number;
  path: string;
}

export interface NavArrivalOutcome {
  kind: 'same' | 'history' | 'push';
  direction: NavDirection;
  pos: number;
  path: string;
  needsStamp: boolean;
}

export interface NavMemoryOptions {
  initialStamp?: number | null;
  maxHistory?: number;
  maxScrollEntries?: number;
  maxViewStateEntries?: number;
}

/**
 * Extract a valid positive integer navigation stamp from a browser history.state object.
 */
export function readNavStamp(state: unknown): number | null {
  if (!state || typeof state !== 'object') return null;
  const raw = (state as Record<string, unknown>)[NAV_STATE_KEY];
  return typeof raw === 'number' && Number.isInteger(raw) && raw >= 1 ? raw : null;
}

/**
 * Normalize a hash or route path into a canonical leading-slash path without trailing slash,
 * preserving any non-empty hash query string intact (e.g. `#/series/?q=foo` -> `/series?q=foo`).
 */
export function normalizeNavPath(raw?: string | null): string {
  const stripped = (raw || '').replace(/^#/, '').trim();
  if (!stripped || stripped === '/') return '/';
  const qIdx = stripped.indexOf('?');
  const rawPath = qIdx >= 0 ? stripped.slice(0, qIdx) : stripped;
  const rawQuery = qIdx >= 0 ? stripped.slice(qIdx + 1) : '';
  let normPath = '/';
  if (rawPath && rawPath !== '/') {
    const withSlash = rawPath.startsWith('/') ? rawPath : `/${rawPath}`;
    normPath = withSlash.length > 1 ? withSlash.replace(/\/+$/, '') || '/' : '/';
  }
  return rawQuery ? `${normPath}?${rawQuery}` : normPath;
}

/**
 * Return only the normalized pathname portion of a hash or route path (stripping any `?query`).
 */
export function navPathname(raw?: string | null): string {
  const norm = normalizeNavPath(raw);
  const qIdx = norm.indexOf('?');
  return qIdx >= 0 ? norm.slice(0, qIdx) || '/' : norm;
}

/**
 * Map a book's return path to the concise label shown on the book page's back button.
 */
export function bookBackLabelForPath(returnPath?: string | null): BookBackLabel {
  const p = navPathname(returnPath);
  if (p === '/series' || p.startsWith('/series/')) return 'Series';
  if (p === '/authors' || p.startsWith('/authors/')) return 'Author';
  if (p === '/collections' || p.startsWith('/collections/')) return 'Collection';
  return 'Library';
}

function isBookOriginPath(path: string): boolean {
  const p = navPathname(path);
  if (p === '/' || p === '/series' || p === '/authors' || p === '/collections') {
    return true;
  }
  if (/^\/(series|authors|collections)\/[^/]+$/.test(p)) {
    return true;
  }
  return false;
}

function isDetailOriginPath(path: string): boolean {
  const p = navPathname(path);
  if (isBookOriginPath(p)) return true;
  if (/^\/books\/[^/]+$/.test(p)) return true;
  return false;
}

/**
 * Map a detail page's return path to a concise label for its back button.
 */
export function detailBackLabelForPath(
  returnPath: string | null | undefined,
  fallback: 'Series' | 'Authors' | 'Collections'
): DetailBackLabel {
  const p = navPathname(returnPath);
  if (p === '/') return 'Library';
  if (p === '/series' || p.startsWith('/series/')) return 'Series';
  if (p === '/authors') return 'Authors';
  if (p.startsWith('/authors/')) return 'Author';
  if (p === '/collections') return 'Collections';
  if (p.startsWith('/collections/')) return 'Collection';
  if (p.startsWith('/books/')) return 'Book';
  return fallback;
}

export interface ReturnTarget<L extends string = string> {
  path: string;
  label: L;
}

function sameBookSubpath(prevPath: string | null | undefined, slug: string, suffix = ''): boolean {
  if (!prevPath || !slug) return false;
  const p = navPathname(prevPath);
  const encoded = `/books/${encodeURIComponent(slug)}${suffix}`;
  const raw = `/books/${slug}${suffix}`;
  return p === encoded || p === raw;
}

/**
 * Resolve Back target for Narration and audio: returns straight to the Book page
 * when opened from BookSheet, or to Narration studio when opened from there,
 * otherwise to Book settings.
 */
export function resolveAudioReturnTarget(
  prevPath: string | null | undefined,
  slug: string
): ReturnTarget<'Book' | 'Book settings' | 'Narration studio'> {
  const enc = encodeURIComponent(slug);
  if (sameBookSubpath(prevPath, slug, '')) {
    return { path: `/books/${enc}`, label: 'Book' };
  }
  if (sameBookSubpath(prevPath, slug, '/studio')) {
    return { path: `/books/${enc}/studio`, label: 'Narration studio' };
  }
  return { path: `/books/${enc}/manage`, label: 'Book settings' };
}

/**
 * Resolve Back target for Narration studio: returns to Book or Book settings
 * when opened directly from there, otherwise to Narration and audio.
 */
export function resolveStudioReturnTarget(
  prevPath: string | null | undefined,
  slug: string
): ReturnTarget<'Book' | 'Book settings' | 'Narration and audio'> {
  const enc = encodeURIComponent(slug);
  if (sameBookSubpath(prevPath, slug, '')) {
    return { path: `/books/${enc}`, label: 'Book' };
  }
  if (sameBookSubpath(prevPath, slug, '/manage')) {
    return { path: `/books/${enc}/manage`, label: 'Book settings' };
  }
  return { path: `/books/${enc}/manage/audio`, label: 'Narration and audio' };
}

/**
 * Small bounded LRU map for in-memory session caches (scroll positions, view state, detail payloads).
 */
export class BoundedCache<K, V> {
  private readonly max: number;
  private readonly map = new Map<K, V>();

  constructor(max: number) {
    this.max = Math.max(1, max);
  }

  get(key: K): V | undefined {
    if (!this.map.has(key)) return undefined;
    const val = this.map.get(key)!;
    // Refresh recency
    this.map.delete(key);
    this.map.set(key, val);
    return val;
  }

  set(key: K, value: V): void {
    if (this.map.has(key)) {
      this.map.delete(key);
    }
    this.map.set(key, value);
    while (this.map.size > this.max) {
      const oldest = this.map.keys().next().value;
      if (oldest === undefined) break;
      this.map.delete(oldest);
    }
  }

  delete(key: K): boolean {
    return this.map.delete(key);
  }

  deleteWhere(predicate: (key: K, value: V) => boolean): number {
    let removed = 0;
    for (const [k, v] of Array.from(this.map.entries())) {
      if (predicate(k, v)) {
        this.map.delete(k);
        removed++;
      }
    }
    return removed;
  }

  clear(): void {
    this.map.clear();
  }

  get size(): number {
    return this.map.size;
  }
}

/**
 * Pure session navigation memory backed by per-entry monotonic history stamps (__vvNav):
 * - Direction on arrival comes strictly from comparing entry stamps (lower = back,
 *   higher = forward, none = new entry), never path equality.
 * - Keeps a contiguous slice of entries recorded in this session so duplicate paths in
 *   history track accurately and post-reload Back into an earlier stamped entry resets the
 *   mirror rather than fabricating a fake previous entry.
 * - `canGoBackTo(target)` is true only for an entry this mirror itself recorded directly
 *   under the current entry.
 * - Scroll positions and view state are keyed by entry stamp so duplicate paths keep
 *   independent positions and forward opens always start clean.
 */
export class NavMemory {
  private readonly maxHistory: number;
  private entries: NavEntry[];
  private index: number;
  private nextPos: number;
  readonly initialNeedsStamp: boolean;
  private readonly scrollMap: BoundedCache<number, number>;
  private readonly viewStateMap: BoundedCache<number, unknown>;
  private readonly focusMap: BoundedCache<number, unknown>;

  constructor(initialPath = '/', opts: NavMemoryOptions = {}) {
    // Stay below Chrome's 50-entry session history cap so the mirror never believes in
    // a phantom entry older than what the browser still retains.
    this.maxHistory = Math.max(4, opts.maxHistory ?? 40);
    const validStamp =
      typeof opts.initialStamp === 'number' &&
      Number.isInteger(opts.initialStamp) &&
      opts.initialStamp >= 1
        ? opts.initialStamp
        : null;
    const startPos = validStamp ?? 1;
    this.initialNeedsStamp = validStamp === null;
    this.entries = [{ pos: startPos, path: normalizeNavPath(initialPath) }];
    this.index = 0;
    this.nextPos = startPos + 1;
    this.scrollMap = new BoundedCache<number, number>(opts.maxScrollEntries ?? 48);
    this.viewStateMap = new BoundedCache<number, unknown>(opts.maxViewStateEntries ?? 48);
    this.focusMap = new BoundedCache<number, unknown>(opts.maxScrollEntries ?? 48);
  }

  currentEntry(): NavEntry {
    return this.entries[this.index];
  }

  currentPath(): string {
    return this.entries[this.index]?.path ?? '/';
  }

  currentPos(): number {
    return this.entries[this.index]?.pos ?? 1;
  }

  previousEntry(): NavEntry | null {
    return this.index > 0 ? this.entries[this.index - 1] : null;
  }

  previousPath(): string | null {
    return this.index > 0 ? this.entries[this.index - 1].path : null;
  }

  previousPos(): number | null {
    return this.index > 0 ? this.entries[this.index - 1].pos : null;
  }

  /**
   * True only when this mirror itself recorded `target` directly under the current entry.
   */
  canGoBackTo(target: string): boolean {
    if (this.index <= 0) return false;
    return this.entries[this.index - 1].path === normalizeNavPath(target);
  }

  /**
   * Resolve the nearest shelf / series / author / collection entry recorded behind the
   * current history position for a book page's back target. Defaults to '/'.
   */
  resolveBookReturnPath(): string {
    for (let i = this.index - 1; i >= 0; i--) {
      const p = this.entries[i].path;
      if (isBookOriginPath(p)) return p;
    }
    return '/';
  }

  /**
   * Resolve the return path for a series, author, or collection detail page.
   * Uses the immediate previous recorded entry when it is a normal navigable screen,
   * otherwise falls back to the section index.
   */
  resolveDetailReturnPath(fallback: '/series' | '/authors' | '/collections'): string {
    const cur = this.currentPath();
    if (this.index > 0) {
      const prev = this.entries[this.index - 1].path;
      if (prev && prev !== cur && isDetailOriginPath(prev)) {
        return prev;
      }
    }
    return fallback;
  }

  /**
   * Record an in-app forward navigation (navigate()). Returns the monotonic stamp to write
   * onto the newly created history entry.
   */
  recordPush(path: string): NavPushOutcome {
    const p = normalizeNavPath(path);
    const cur = this.entries[this.index];
    if (cur.path === p) {
      return { kind: 'same', pos: cur.pos, path: p };
    }
    const pos = this.nextPos++;
    this.entries.length = this.index + 1;
    this.entries.push({ pos, path: p });
    this.index = this.entries.length - 1;
    if (this.entries.length > this.maxHistory) {
      const overflow = this.entries.length - this.maxHistory;
      this.entries.splice(0, overflow);
      this.index = Math.max(0, this.index - overflow);
    }
    return { kind: 'push', pos, path: p };
  }

  /**
   * Update the current history entry's path in place without altering its stamp
   * (e.g., one-shot chapter URL normalization).
   */
  replaceCurrent(path: string): string {
    const p = normalizeNavPath(path);
    this.entries[this.index] = { pos: this.entries[this.index].pos, path: p };
    return p;
  }

  /**
   * Rewrite recorded paths in place, keeping stamps (e.g. after a rename changed a slug).
   * `map` returns the new path, or null to leave an entry as it is.
   */
  rewritePaths(map: (path: string) => string | null): void {
    this.entries = this.entries.map((e) => {
      const next = map(e.path);
      return next ? { pos: e.pos, path: normalizeNavPath(next) } : e;
    });
  }

  /**
   * Reconcile a browser arrival (popstate / hashchange not caused by navigate()) using the
   * entry's __vvNav stamp:
   * - No stamp: treat as a new forward entry (e.g. manual URL edit) and allocate a fresh stamp.
   * - Equal stamp: same entry (e.g. backStack layer dismissed).
   * - Stamp found in mirror: move index to that exact entry; direction is lower=back, higher=forward.
   * - Stamp unseen in mirror (after a reload): direction comes from stamp comparison and the mirror
   *   restarts cleanly at that entry while keeping nextPos strictly above all observed stamps.
   */
  recordArrival(path: string, incomingStamp: number | null | undefined): NavArrivalOutcome {
    const p = normalizeNavPath(path);
    const cur = this.entries[this.index];
    const stamp =
      typeof incomingStamp === 'number' && Number.isInteger(incomingStamp) && incomingStamp >= 1
        ? incomingStamp
        : null;

    if (stamp === null) {
      const pos = this.nextPos++;
      this.entries.length = this.index + 1;
      this.entries.push({ pos, path: p });
      this.index = this.entries.length - 1;
      if (this.entries.length > this.maxHistory) {
        const overflow = this.entries.length - this.maxHistory;
        this.entries.splice(0, overflow);
        this.index = Math.max(0, this.index - overflow);
      }
      return { kind: 'push', direction: 'push', pos, path: p, needsStamp: true };
    }

    if (stamp >= this.nextPos) {
      this.nextPos = stamp + 1;
    }

    if (stamp === cur.pos) {
      this.entries[this.index] = { pos: stamp, path: p };
      return { kind: 'same', direction: 'none', pos: stamp, path: p, needsStamp: false };
    }

    const direction: 'back' | 'forward' = stamp < cur.pos ? 'back' : 'forward';
    const foundIdx = this.entries.findIndex((e) => e.pos === stamp);
    if (foundIdx >= 0) {
      this.index = foundIdx;
      this.entries[foundIdx] = { pos: stamp, path: p };
      return { kind: 'history', direction, pos: stamp, path: p, needsStamp: false };
    }

    // Arrived at a stamped entry outside the mirror (e.g. stepping back below a reloaded entry):
    // restart the mirror from this entry so we never assume unverified adjacency below it.
    this.entries = [{ pos: stamp, path: p }];
    this.index = 0;
    return { kind: 'history', direction, pos: stamp, path: p, needsStamp: false };
  }

  saveScroll(pos: number, y: number): void {
    const cleanY = Number.isFinite(y) ? Math.max(0, Math.round(y)) : 0;
    this.scrollMap.set(pos, cleanY);
  }

  getScroll(pos: number): number {
    return this.scrollMap.get(pos) ?? 0;
  }

  saveViewState<T>(pos: number, state: T): void {
    this.viewStateMap.set(pos, state);
  }

  getViewState<T>(pos: number): T | undefined {
    return this.viewStateMap.get(pos) as T | undefined;
  }

  clearViewState(pos: number): void {
    this.viewStateMap.delete(pos);
  }

  saveFocus<T>(pos: number, descriptor: T | null): void {
    if (descriptor === null || descriptor === undefined) {
      this.focusMap.delete(pos);
    } else {
      this.focusMap.set(pos, descriptor);
    }
  }

  getFocus<T>(pos: number): T | undefined {
    return this.focusMap.get(pos) as T | undefined;
  }

  snapshot(): { entries: NavEntry[]; index: number; nextPos: number } {
    return {
      entries: this.entries.map((e) => ({ ...e })),
      index: this.index,
      nextPos: this.nextPos,
    };
  }
}

/**
 * Shared in-memory response cache for detail screens (cap 24) so returning to a
 * previously visited series, author, or collection paints immediately without a skeleton.
 */
export const detailResponseCache = new BoundedCache<string, unknown>(24);

/**
 * Shared in-memory view-state cache (cap 48) keyed by history entry stamp (__vvNav),
 * used by detail screens and shelf tab screens (Series, Authors, Collections).
 */
export const viewStateCache = new BoundedCache<number, unknown>(48);

function arrayIncludesSlug(arr: unknown, bookSlug: string): boolean {
  return Array.isArray(arr) && arr.includes(bookSlug);
}

/**
 * Return true if a cached series, author, or collection detail payload references `bookSlug`.
 */
export function detailPayloadContainsBook(
  key: string,
  payload: unknown,
  bookSlug: string
): boolean {
  if (!bookSlug || !payload || typeof payload !== 'object') return false;
  const p = payload as Record<string, unknown>;

  if (key.startsWith('series:')) {
    const series = p.series as Record<string, unknown> | undefined;
    if (
      series &&
      (series.next_book_slug === bookSlug ||
        series.in_progress_book_slug === bookSlug ||
        arrayIncludesSlug(series.member_book_slugs, bookSlug))
    ) {
      return true;
    }
    const books = p.books as Array<{ book?: { slug?: string } }> | undefined;
    return Array.isArray(books) && books.some((e) => e?.book?.slug === bookSlug);
  }

  if (key.startsWith('author:')) {
    const author = p.author as Record<string, unknown> | undefined;
    if (author && arrayIncludesSlug(author.member_book_slugs, bookSlug)) return true;
    const allBooks = p.all_books as Array<{ slug?: string }> | undefined;
    if (Array.isArray(allBooks) && allBooks.some((b) => b?.slug === bookSlug)) return true;
    const standalone = p.standalone_books as Array<{ slug?: string }> | undefined;
    if (Array.isArray(standalone) && standalone.some((b) => b?.slug === bookSlug)) return true;
    const seriesList = p.series as Array<Record<string, unknown>> | undefined;
    return (
      Array.isArray(seriesList) &&
      seriesList.some(
        (s) =>
          s?.next_book_slug === bookSlug ||
          s?.in_progress_book_slug === bookSlug ||
          arrayIncludesSlug(s?.member_book_slugs, bookSlug)
      )
    );
  }

  if (key.startsWith('collection:')) {
    const col = p.collection as Record<string, unknown> | undefined;
    if (col && arrayIncludesSlug(col.member_book_slugs, bookSlug)) return true;
    const books = p.books as Array<{ slug?: string }> | undefined;
    if (Array.isArray(books) && books.some((b) => b?.slug === bookSlug)) return true;
    const seriesList = p.series as Array<Record<string, unknown>> | undefined;
    return (
      Array.isArray(seriesList) &&
      seriesList.some(
        (s) =>
          s?.next_book_slug === bookSlug ||
          s?.in_progress_book_slug === bookSlug ||
          arrayIncludesSlug(s?.member_book_slugs, bookSlug)
      )
    );
  }

  return false;
}

/**
 * Evict every cached detail response containing `bookSlug` (leaving view state and scroll intact).
 */
export function evictDetailCacheForBook(
  bookSlug: string,
  cache: BoundedCache<string, unknown> = detailResponseCache
): number {
  const slug = (bookSlug || '').trim();
  if (!slug) return 0;
  return cache.deleteWhere((key, val) => detailPayloadContainsBook(key, val, slug));
}

/**
 * Drop all cached detail responses (used on library/organization updates).
 */
export function evictAllDetailCache(
  cache: BoundedCache<string, unknown> = detailResponseCache
): void {
  cache.clear();
}
