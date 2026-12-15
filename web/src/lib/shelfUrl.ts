import type { FormatFilter, ReadFilter, ShelfFilters } from './shelf';

const VALID_FORMAT_FILTERS = new Set<Exclude<FormatFilter, 'all'>>([
  'synced',
  'ready',
  'ebooks',
  'audiobooks',
  'ai',
]);

const VALID_READ_FILTERS = new Set<Exclude<ReadFilter, 'all'>>(['unread', 'read']);

export const SHELF_URL_DEBOUNCE_MS = 250;

/**
 * Extract the raw query string (without leading `?`) from a route hash or path
 * such as `#/?q=dune&format=synced` or `/series?q=cradle`.
 */
export function extractHashQuery(hash?: string | null): string {
  const raw = (hash || '').replace(/^#/, '');
  const qIdx = raw.indexOf('?');
  return qIdx >= 0 ? raw.slice(qIdx + 1) : '';
}

/**
 * Parse Library (`#/`) search query and filter parameters from a hash query string.
 * Unknown or invalid values fall back cleanly to defaults.
 */
export function parseShelfFiltersFromQuery(queryString?: string | null): ShelfFilters {
  const clean = (queryString || '').replace(/^\?/, '');
  const params = new URLSearchParams(clean);

  const rawQ = params.get('q') ?? '';
  const query = rawQ.trim();

  const rawFormat = (params.get('format') ?? '').trim().toLowerCase();
  const formatFilter: FormatFilter = VALID_FORMAT_FILTERS.has(
    rawFormat as Exclude<FormatFilter, 'all'>
  )
    ? (rawFormat as Exclude<FormatFilter, 'all'>)
    : 'all';

  const rawRead = (params.get('read') ?? '').trim().toLowerCase();
  const readFilter: ReadFilter = VALID_READ_FILTERS.has(rawRead as Exclude<ReadFilter, 'all'>)
    ? (rawRead as Exclude<ReadFilter, 'all'>)
    : 'all';

  const rawOffline = (params.get('offline') ?? '').trim().toLowerCase();
  const offlineOnly = rawOffline === '1' || rawOffline === 'true';

  const activeGenre = (params.get('genre') ?? '').trim();
  const activeTag = (params.get('tag') ?? '').trim();
  const activeAuthor = (params.get('author') ?? '').trim();
  const activeSeries = (params.get('series') ?? '').trim();

  return {
    query,
    formatFilter,
    readFilter,
    offlineOnly,
    activeGenre,
    activeTag,
    activeAuthor,
    activeSeries,
  };
}

/**
 * Serialize Library (`#/`) search query and filters into a canonical normalized hash path
 * (omitting empty/default values so an unfiltered library stays `/`).
 */
export function formatShelfPath(filters: ShelfFilters): string {
  const params = new URLSearchParams();
  const q = (filters.query || '').trim();
  if (q) params.set('q', q);
  if (filters.formatFilter !== 'all' && VALID_FORMAT_FILTERS.has(filters.formatFilter)) {
    params.set('format', filters.formatFilter);
  }
  if (filters.readFilter !== 'all' && VALID_READ_FILTERS.has(filters.readFilter)) {
    params.set('read', filters.readFilter);
  }
  if (filters.offlineOnly) params.set('offline', '1');
  const genre = (filters.activeGenre || '').trim();
  if (genre) params.set('genre', genre);
  const tag = (filters.activeTag || '').trim();
  if (tag) params.set('tag', tag);
  const author = (filters.activeAuthor || '').trim();
  if (author) params.set('author', author);
  const series = (filters.activeSeries || '').trim();
  if (series) params.set('series', series);

  const qs = params.toString();
  return qs ? `/?${qs}` : '/';
}

/**
 * Parse search query and sort selection for secondary shelf tabs
 * (`#/series`, `#/authors`, `#/collections`).
 */
export function parseListQuery<S extends string>(
  queryString: string | null | undefined,
  validSorts: readonly S[],
  defaultSort: S
): { query: string; sortBy: S } {
  const clean = (queryString || '').replace(/^\?/, '');
  const params = new URLSearchParams(clean);
  const query = (params.get('q') ?? '').trim();
  const rawSort = (params.get('sort') ?? '').trim() as S;
  const sortBy = validSorts.includes(rawSort) ? rawSort : defaultSort;
  return { query, sortBy };
}

/**
 * Serialize search query and non-default sort for secondary shelf tabs
 * (`#/series`, `#/authors`, `#/collections`).
 */
export function formatListPath<S extends string>(
  basePath: '/series' | '/authors' | '/collections',
  state: { query: string; sortBy: S },
  defaultSort: S
): string {
  const params = new URLSearchParams();
  const q = (state.query || '').trim();
  if (q) params.set('q', q);
  if (state.sortBy !== defaultSort) params.set('sort', state.sortBy);
  const qs = params.toString();
  return qs ? `${basePath}?${qs}` : basePath;
}

export interface RouteUrlSyncEnv {
  isBackLayerOrphaned: () => boolean;
  readNavStamp: (state: unknown) => number | null;
  normalizePath: (raw?: string | null) => string;
}

function defaultNormalizePath(raw?: string | null): string {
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

function defaultReadNavStamp(state: unknown): number | null {
  if (!state || typeof state !== 'object') return null;
  const raw = (state as Record<string, unknown>).__vvNav;
  return typeof raw === 'number' && Number.isInteger(raw) && raw >= 1 ? raw : null;
}

let syncEnv: RouteUrlSyncEnv = {
  isBackLayerOrphaned: () => false,
  readNavStamp: defaultReadNavStamp,
  normalizePath: defaultNormalizePath,
};

export function configureRouteUrlSync(partial: Partial<RouteUrlSyncEnv>): void {
  syncEnv = { ...syncEnv, ...partial };
}

export interface RouteUrlSyncOptions {
  navPos?: number;
  debounceMs?: number;
  getPath: () => string;
  onSynced?: (path: string) => void;
}

export interface RouteUrlSync {
  sync: (opts?: { immediate?: boolean }) => void;
  flush: () => void;
  resync: () => void;
  destroy: () => void;
}

let activeSync: RouteUrlSync | null = null;

/**
 * Synchronously flush any pending debounced URL write (call before navigating away
 * or on unload so the outgoing history entry keeps the complete search query).
 */
export function flushPendingRouteUrlSync(): void {
  activeSync?.flush();
}

/**
 * Re-apply the active shelf screen's live query/filter URL after a same-entry popstate
 * (e.g. closing ViewOptionsSheet or clearing a search back layer).
 */
export function resyncActiveRouteUrl(): void {
  activeSync?.resync();
}

/** Reset module-level state; exported for unit tests only. */
export function _resetRouteUrlSyncForTests(): void {
  activeSync?.destroy();
  activeSync = null;
  syncEnv = {
    isBackLayerOrphaned: () => false,
    readNavStamp: defaultReadNavStamp,
    normalizePath: defaultNormalizePath,
  };
}

/**
 * Keeps the active history entry's hash URL synchronized with a shelf screen's
 * search query and filter state using `history.replaceState`:
 * - Debounces rapid query typing to respect Safari's replaceState rate limit while
 *   flushing synchronously before route navigation or page reload.
 * - Never writes onto a different history entry (guards on `navPos` stamp) or onto
 *   an orphaned `backStack` entry that is mid-skip.
 * - Avoids mutating `""` to `"#/"` when the desired path is already `'/'`.
 */
export function createRouteUrlSync(opts: RouteUrlSyncOptions): RouteUrlSync {
  const debounceMs = opts.debounceMs ?? SHELF_URL_DEBOUNCE_MS;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let dirty = false;
  let destroyed = false;

  const clearTimer = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
  };

  const applyNow = (forceNotify = false) => {
    if (destroyed) return;
    clearTimer();
    dirty = false;
    if (typeof window === 'undefined' || !window.history?.replaceState) return;
    if (opts.navPos != null && syncEnv.readNavStamp(window.history.state) !== opts.navPos) return;
    if (syncEnv.isBackLayerOrphaned()) return;

    const desired = syncEnv.normalizePath(opts.getPath());
    const current = syncEnv.normalizePath(window.location.hash);
    if (current !== desired) {
      const targetUrl = `${window.location.pathname}${window.location.search}#${desired}`;
      try {
        window.history.replaceState(window.history.state, '', targetUrl);
      } catch {
        return;
      }
      opts.onSynced?.(desired);
    } else if (forceNotify) {
      opts.onSynced?.(desired);
    }
  };

  const flush = () => {
    if (destroyed || !dirty) return;
    applyNow(false);
  };

  const sync = (syncOpts?: { immediate?: boolean }) => {
    if (destroyed) return;
    if (syncOpts?.immediate) {
      applyNow(false);
      return;
    }
    dirty = true;
    clearTimer();
    timer = setTimeout(() => {
      timer = null;
      applyNow(false);
    }, debounceMs);
  };

  const resync = () => {
    applyNow(true);
  };

  const onUnload = () => flush();
  if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
    window.addEventListener('beforeunload', onUnload);
    window.addEventListener('pagehide', onUnload);
  }

  const controller: RouteUrlSync = {
    sync,
    flush,
    resync,
    destroy() {
      if (destroyed) return;
      destroyed = true;
      clearTimer();
      dirty = false;
      if (typeof window !== 'undefined' && typeof window.removeEventListener === 'function') {
        window.removeEventListener('beforeunload', onUnload);
        window.removeEventListener('pagehide', onUnload);
      }
      if (activeSync === controller) {
        activeSync = null;
      }
    },
  };

  activeSync = controller;
  return controller;
}
