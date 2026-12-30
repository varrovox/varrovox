import { onDestroy, untrack } from 'svelte';
import { pushBackLayer } from './backStack';
import { createCopyFeedback, type CopyFeedback } from './clipboard.svelte';
import { loadDensity, type ShelfDensity } from './format';
import { readNavStamp, viewStateCache } from './navMemory';
import { buildShelfSharePayload } from './share';
import {
  createRouteUrlSync,
  flushPendingRouteUrlSync,
  formatListPath,
  parseListQuery,
} from './shelfUrl';

export const LIST_PAGE_SIZE = 60;

/**
 * Push a history back-layer while a list screen's search query is non-empty,
 * clearing it on browser Back only when the current history entry still belongs
 * to the same navPos stamp.
 */
export function useSearchBackLayer(opts: {
  navPos?: number;
  isActive: () => boolean;
  onClear: () => void;
}) {
  // Memoize via $derived so typing further characters keeps active === true instead of
  // tearing down and re-pushing the back layer (whose async history.back() pops the new layer).
  const active = $derived(Boolean(opts.isActive()));
  $effect(() => {
    if (!active) return;
    return pushBackLayer(() => {
      if (opts.navPos != null && readNavStamp(window.history.state) !== opts.navPos) return;
      opts.onClear();
    });
  });
}

export interface WindowedPagination {
  visibleCount: number;
  loadMoreEl: HTMLDivElement | null;
  readonly hasMore: boolean;
  loadMore: () => void;
}

/**
 * Windowed list pagination (60 items at a time) backed by IntersectionObserver,
 * automatically resetting to one page whenever `getResetKey()` changes.
 */
export function createWindowedPagination(opts: {
  pageSize?: number;
  initialVisibleCount?: number;
  getTotalCount: () => number;
  getResetKey: () => string;
}): WindowedPagination {
  const pageSize = opts.pageSize ?? LIST_PAGE_SIZE;
  let visibleCount = $state(Math.max(pageSize, opts.initialVisibleCount ?? pageSize));
  let loadMoreEl = $state<HTMLDivElement | null>(null);
  let hasMore = $derived(opts.getTotalCount() > visibleCount);

  let prevResetKey = untrack(() => opts.getResetKey());
  $effect(() => {
    const nextKey = opts.getResetKey();
    if (nextKey !== prevResetKey) {
      prevResetKey = nextKey;
      visibleCount = pageSize;
    }
  });

  function loadMore() {
    visibleCount = Math.min(opts.getTotalCount(), visibleCount + pageSize);
  }

  $effect(() => {
    const sentinel = loadMoreEl;
    void visibleCount;
    if (!sentinel || !hasMore || typeof IntersectionObserver === 'undefined') return;
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          loadMore();
        }
      },
      { rootMargin: '400px 0px' }
    );
    obs.observe(sentinel);
    return () => obs.disconnect();
  });

  return {
    get visibleCount() {
      return visibleCount;
    },
    set visibleCount(v: number) {
      visibleCount = v;
    },
    get loadMoreEl() {
      return loadMoreEl;
    },
    set loadMoreEl(el: HTMLDivElement | null) {
      loadMoreEl = el;
    },
    get hasMore() {
      return hasMore;
    },
    loadMore,
  };
}

interface EntityListViewState<TSort extends string> {
  query: string;
  sortBy: TSort;
  visibleCount?: number;
}

export interface EntityListController<TSort extends string> {
  query: string;
  sortBy: TSort;
  readonly density: ShelfDensity;
  readonly isFiltered: boolean;
  readonly isShareableView: boolean;
  readonly shareFeedback: CopyFeedback;
  readonly pagination: WindowedPagination | null;
  handleShareView: () => Promise<void>;
}

/**
 * Shared state controller for Series, Collections, and Authors list screens:
 * URL query/sort hydration & sync, viewStateCache persistence, search back-layer,
 * share-view feedback, density preference, and optional windowed pagination.
 */
export function createEntityListController<TSort extends string>(opts: {
  basePath: '/series' | '/collections' | '/authors';
  tabLabel: 'Series' | 'Collections' | 'Authors';
  sortValues: readonly TSort[];
  defaultSort: TSort;
  getNavPos: () => number | undefined;
  restoreViewState: boolean;
  initialQueryString: string;
  paginate?: boolean;
  pageSize?: number;
  getTotalCount?: () => number;
  onBlurSearch: () => void;
  onUrlSynced?: (path: string) => void;
  onNotify?: (msg: string, isErr?: boolean) => void;
}): EntityListController<TSort> {
  const initialNavPos = untrack(() => opts.getNavPos());
  const initialView =
    opts.restoreViewState && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as EntityListViewState<TSort> | undefined)
      : undefined;
  const initialUrl = parseListQuery(opts.initialQueryString, opts.sortValues, opts.defaultSort);

  let query = $state(initialView ? initialView.query : initialUrl.query);
  let sortBy = $state<TSort>(initialView ? initialView.sortBy : initialUrl.sortBy);
  const density = $state<ShelfDensity>(loadDensity());

  let isFiltered = $derived(Boolean(query.trim()));
  let isShareableView = $derived(isFiltered || sortBy !== opts.defaultSort);

  const shareFeedback = createCopyFeedback({
    onNotify: (msg, isErr) => opts.onNotify?.(msg, isErr),
  });

  async function handleShareView() {
    flushPendingRouteUrlSync();
    const path = formatListPath(opts.basePath, { query, sortBy }, opts.defaultSort);
    const payload = buildShelfSharePayload({ path, query, tabLabel: opts.tabLabel });
    await shareFeedback.share(payload);
  }

  useSearchBackLayer({
    navPos: initialNavPos,
    isActive: () => query.length > 0,
    onClear: () => {
      query = '';
      opts.onBlurSearch();
    },
  });

  const urlSync = createRouteUrlSync({
    navPos: initialNavPos,
    getPath: () => formatListPath(opts.basePath, { query, sortBy }, opts.defaultSort),
    onSynced: (path) => opts.onUrlSynced?.(path),
  });

  let prevUrlQuery = untrack(() => query.trim());
  let prevUrlSort = untrack(() => sortBy);
  let urlSyncInitialized = false;
  $effect(() => {
    const trimmedQuery = query.trim();
    const currentSort = sortBy;
    if (urlSyncInitialized && trimmedQuery === prevUrlQuery && currentSort === prevUrlSort) {
      return;
    }
    const immediate = !urlSyncInitialized || currentSort !== prevUrlSort || trimmedQuery === '';
    urlSyncInitialized = true;
    prevUrlQuery = trimmedQuery;
    prevUrlSort = currentSort;
    urlSync.sync({ immediate });
  });

  const pagination = opts.paginate
    ? createWindowedPagination({
        pageSize: opts.pageSize ?? LIST_PAGE_SIZE,
        initialVisibleCount: initialView?.visibleCount,
        getTotalCount: () => opts.getTotalCount?.() ?? 0,
        getResetKey: () => `${query}\0${sortBy}`,
      })
    : null;

  $effect(() => {
    const pos = opts.getNavPos();
    if (pos == null) return;
    const state: EntityListViewState<TSort> = pagination
      ? { query, sortBy, visibleCount: pagination.visibleCount }
      : { query, sortBy };
    viewStateCache.set(pos, state);
  });

  onDestroy(() => {
    urlSync.destroy();
  });

  return {
    get query() {
      return query;
    },
    set query(v: string) {
      query = v;
    },
    get sortBy() {
      return sortBy;
    },
    set sortBy(v: TSort) {
      sortBy = v;
    },
    get density() {
      return density;
    },
    get isFiltered() {
      return isFiltered;
    },
    get isShareableView() {
      return isShareableView;
    },
    shareFeedback,
    pagination,
    handleShareView,
  };
}
