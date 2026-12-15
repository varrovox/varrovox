<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    bookCoverUrl,
    type ActiveImportState,
    type AuthorSummary,
    type BookSummary,
    type CollectionSummary,
    type DiscoverItem,
    type JobRow,
    type SeriesSummary,
  } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    areAllShowingChosen,
    buildBulkClearSeriesBody,
    buildBulkEnrichBody,
    clearShowingSelection,
    computeBulkSyncTargets,
    computeStackSelection,
    flattenShelfItemBooks,
    formatBulkRemoveSeriesConfirm,
    formatBulkSyncConfirmMessage,
    formatBulkSyncToast,
    formatChosenBarLabel,
    orderedChosenSlugs,
    pruneSelectionToBooks,
    selectAllShowing,
    toggleSlugSelection,
    toggleStackSelection,
  } from '../../lib/bulk';
  import { readNavStamp, viewStateCache } from '../../lib/navMemory';
  import { offline } from '../../lib/offline.svelte';
  import {
    buildShelfSharePayload,
    preferNativeShare,
    shareActionIcon,
    shareActionLabel,
    shareLink,
  } from '../../lib/share';
  import {
    createRouteUrlSync,
    flushPendingRouteUrlSync,
    formatShelfPath,
    parseShelfFiltersFromQuery,
  } from '../../lib/shelfUrl';
  import {
    buildShelfItems,
    COLLAPSE_STORAGE,
    computeAvailableGenres,
    computeAvailableTags,
    computeBookTileStatus,
    computeFormatCounts,
    computeReadCounts,
    computeStackTileInfo,
    countActiveFilters,
    countUncategorizedGenreBooks,
    DENSITY_STORAGE,
    describeActiveFilters,
    displayBookTitle,
    filterAndSortBooks,
    findResumeBook,
    findSearchEntityMatches,
    findUpNextSeries,
    fmtSeq,
    LEGACY_SORT_KEY_STORAGE,
    pickSampleCovers,
    SORT_KEY_STORAGE,
    SORT_OPTIONS,
    sortShortLabel,
    UNCATEGORIZED_GENRE,
    type FormatFilter,
    type ReadFilter,
    type ShelfDensity,
    type SortKey,
  } from '../../lib/shelf';
  import { normalizeGenreKey } from '../../lib/genre';
  import {
    Button,
    ConfirmDialog,
    Field,
    Icon,
    IconButton,
    ListRow,
    Skeleton,
    focusIsLost,
  } from '../../lib/ui';
  import SaveBar from '../../shell/SaveBar.svelte';
  import BulkActionsSheet, { type BulkActionChoice } from './BulkActionsSheet.svelte';
  import BulkAuthorDialog from './BulkAuthorDialog.svelte';
  import BulkCollectionDialog from './BulkCollectionDialog.svelte';
  import BulkGenreDialog from './BulkGenreDialog.svelte';
  import BulkSeriesDialog from './BulkSeriesDialog.svelte';
  import BulkShelvesDialog from './BulkShelvesDialog.svelte';
  import DiscoverBookDialog from './DiscoverBookDialog.svelte';
  import BookTile from './BookTile.svelte';
  import ContinueStrip from './ContinueStrip.svelte';
  import DiscoverSection from './DiscoverSection.svelte';
  import StackTile from './StackTile.svelte';
  import ViewOptionsSheet from './ViewOptionsSheet.svelte';

  const PAGE_SIZE = 60;
  const DISCOVER_PREVIEW_LIMIT = 6;
  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;

  function loadSort(): SortKey {
    try {
      const saved = (localStorage.getItem(SORT_KEY_STORAGE) ??
        localStorage.getItem(LEGACY_SORT_KEY_STORAGE)) as SortKey | null;
      if (saved && SORT_OPTIONS.some((o) => o.value === saved)) return saved;
    } catch {}
    return 'recent';
  }

  function loadCollapseSeries(): boolean {
    try {
      const saved = localStorage.getItem(COLLAPSE_STORAGE);
      if (saved === '0' || saved === 'false') return false;
      if (saved === '1' || saved === 'true') return true;
    } catch {}
    return true;
  }

  function loadDensity(): ShelfDensity {
    try {
      const saved = localStorage.getItem(DENSITY_STORAGE);
      if (saved === 'comfortable' || saved === 'compact') return saved;
    } catch {}
    return 'compact';
  }

  interface Props {
    books: BookSummary[];
    seriesList?: SeriesSummary[];
    collectionsList?: CollectionSummary[];
    authorsList?: AuthorSummary[];
    allTags?: readonly string[];
    jobs?: JobRow[];
    activeGutenbergImports?: Record<number, ActiveImportState>;
    loading?: boolean;
    isAdmin?: boolean;
    discoverEnabled?: boolean;
    requestsVersion?: number;
    choosing?: boolean;
    navPos?: number;
    restoreViewState?: boolean;
    initialQueryString?: string;
    onUrlSynced?: (path: string) => void;
    onImportGutenberg?: (req: {
      gutenberg_id: number;
      title?: string;
      author?: string;
      request_id?: string;
    }) => Promise<boolean>;
    onJobCreated?: (job: JobRow) => void;
    onJobsCreated?: (jobs: readonly JobRow[]) => void;
    onOrganizationChanged?: () => void;
    onOpenBook: (slug: string) => void;
    onResumeBook: (slug: string, chapterFile?: string) => void;
    onOpenSeries?: (slug: string) => void;
    onOpenCollection?: (slug: string) => void;
    onOpenAuthor?: (slug: string) => void;
    onReconnect: () => Promise<void>;
    onOpenOffline: () => void;
    onOpenAddBook?: (files?: File[]) => void;
    onRequestChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    books,
    seriesList = [],
    collectionsList = [],
    authorsList = [],
    allTags = [],
    jobs = [],
    activeGutenbergImports = {},
    loading = false,
    isAdmin = false,
    discoverEnabled = false,
    requestsVersion = 0,
    choosing = $bindable(false),
    navPos,
    restoreViewState = false,
    initialQueryString = '',
    onUrlSynced,
    onImportGutenberg,
    onJobCreated,
    onJobsCreated,
    onOrganizationChanged,
    onOpenBook,
    onResumeBook,
    onOpenSeries,
    onOpenCollection,
    onOpenAuthor,
    onReconnect,
    onOpenOffline,
    onOpenAddBook,
    onRequestChanged,
    onNotify,
  }: Props = $props();

  interface ShelfViewState {
    query: string;
    formatFilter: FormatFilter;
    readFilter: ReadFilter;
    offlineOnly: boolean;
    activeGenre: string;
    activeTag: string;
    activeAuthor: string;
    activeSeries: string;
    visibleCount: number;
    showAllFree: boolean;
    showAllMore: boolean;
  }

  const initialNavPos = untrack(() => navPos);
  const initialView =
    untrack(() => restoreViewState) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as ShelfViewState | undefined)
      : undefined;
  const initialUrlFilters = parseShelfFiltersFromQuery(untrack(() => initialQueryString));

  let query = $state(initialView ? initialView.query : initialUrlFilters.query);
  let formatFilter = $state<FormatFilter>(
    initialView ? initialView.formatFilter : initialUrlFilters.formatFilter
  );
  let readFilter = $state<ReadFilter>(
    initialView ? initialView.readFilter : initialUrlFilters.readFilter
  );
  let offlineOnly = $state(initialView ? initialView.offlineOnly : initialUrlFilters.offlineOnly);
  let activeGenre = $state(initialView ? initialView.activeGenre : initialUrlFilters.activeGenre);
  let activeTag = $state(initialView ? initialView.activeTag : initialUrlFilters.activeTag);
  let activeAuthor = $state(
    initialView ? initialView.activeAuthor : initialUrlFilters.activeAuthor
  );
  let activeSeries = $state(
    initialView ? initialView.activeSeries : initialUrlFilters.activeSeries
  );
  let sortBy = $state<SortKey>(loadSort());
  let collapseSeries = $state<boolean>(loadCollapseSeries());
  let density = $state<ShelfDensity>(loadDensity());
  let viewOptionsOpen = $state(false);
  let selectedSlugs = $state<Set<string>>(new Set());
  let actionsSheetOpen = $state(false);
  let seriesDialogOpen = $state(false);
  let collectionDialogOpen = $state(false);
  let authorDialogOpen = $state(false);
  let genreDialogOpen = $state(false);
  let shelvesDialogOpen = $state(false);
  let removeSeriesOpen = $state(false);
  let enrichConfirmOpen = $state(false);
  let syncConfirmOpen = $state(false);
  let syncConfirmSource = $state<'bulk' | 'ready_filter'>('bulk');
  let syncConfirmSlugs = $state<string[]>([]);
  let syncConfirmAlreadyActive = $state(0);
  let pendingRemoveMsg = '';
  let pendingEnrichMsg = '';
  let pendingSyncMsg = '';
  let pendingSyncIsErr = false;
  let visibleCount = $state(Math.max(PAGE_SIZE, initialView?.visibleCount ?? PAGE_SIZE));
  let loadMoreEl = $state<HTMLDivElement | null>(null);
  let searchWrapEl = $state<HTMLDivElement | null>(null);
  let desktopHeadingEl = $state<HTMLHeadingElement | null>(null);
  let mobileHeadingEl = $state<HTMLHeadingElement | null>(null);
  let saveBarWrapEl = $state<HTMLDivElement | null>(null);

  let dragging = $state(false);
  let dragDepth = 0;

  let failedCovers = $state<Set<string>>(new Set());
  let offlineCoverUrls = $state<Record<string, string>>({});
  let destroyed = false;
  const pendingCoverLoads = new Set<string>();
  const failedOfflineCovers = new Set<string>();

  let copied = $state(false);
  let copiedTimer: ReturnType<typeof setTimeout> | null = null;
  const nativeShare = preferNativeShare();
  const shareLabel = shareActionLabel(nativeShare);
  const shareIcon = shareActionIcon(nativeShare);

  function clearCopiedTimer() {
    if (copiedTimer) {
      clearTimeout(copiedTimer);
      copiedTimer = null;
    }
  }

  async function handleShareView() {
    flushPendingRouteUrlSync();
    const path = formatShelfPath({
      query,
      formatFilter,
      readFilter,
      offlineOnly,
      activeGenre,
      activeTag,
      activeAuthor,
      activeSeries,
    });
    const payload = buildShelfSharePayload({
      path,
      query,
      filterLabels: activeFilterParts,
    });
    const res = await shareLink(payload, { preferNative: nativeShare });
    if (destroyed) return;
    if (res.outcome === 'copied') {
      copied = true;
      clearCopiedTimer();
      copiedTimer = setTimeout(() => {
        copiedTimer = null;
        copied = false;
      }, 2000);
      onNotify('Link copied');
    } else if (res.outcome === 'error') {
      onNotify(res.error || 'Could not copy link', true);
    }
  }

  // Catalogue discovery state (identical two-stage search, debounce, abort handling as legacy)
  let discoverItems = $state<DiscoverItem[]>([]);
  let discoverLoading = $state(false);
  let discoverMoreLoading = $state(false);
  let discoverQuery = $state('');
  let discoverError = $state('');
  let discoverOpenLibraryFailed = $state(false);
  let failedDiscoverCovers = $state<Set<string>>(new Set());
  let selectedDiscover = $state<DiscoverItem | null>(null);
  let showAllFree = $state(initialView?.showAllFree ?? false);
  let showAllMore = $state(initialView?.showAllMore ?? false);

  let canImport = $derived(isAdmin && !offline.isOffline);
  let canChoose = $derived(isAdmin && !offline.isOffline);
  let isChoosing = $derived(choosing && canChoose);
  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of books) map.set(b.slug, b);
    return map;
  });
  let activeRenderSlugs = $derived.by(() => {
    const set = new Set<string>();
    for (const j of jobs) {
      if (j.kind === 'render' && (j.status === 'running' || j.status === 'queued') && j.book_slug) {
        set.add(j.book_slug);
      }
    }
    return set;
  });

  // Persist user view preferences
  $effect(() => {
    try {
      localStorage.setItem(SORT_KEY_STORAGE, sortBy);
    } catch {}
  });
  $effect(() => {
    try {
      localStorage.setItem(COLLAPSE_STORAGE, collapseSeries ? '1' : '0');
    } catch {}
  });
  $effect(() => {
    try {
      localStorage.setItem(DENSITY_STORAGE, density);
    } catch {}
  });

  // Back-button layers for search, view options, and preview modal
  let searchActive = $derived(query.length > 0);
  $effect(() => {
    if (!searchActive) return;
    return pushBackLayer(() => {
      if (initialNavPos != null && readNavStamp(window.history.state) !== initialNavPos) return;
      query = '';
      const input = searchWrapEl?.querySelector('input');
      if (input instanceof HTMLElement) input.blur();
    });
  });

  // Keep search query & filters in the hash URL for sharing and reloads
  // (declared after searchActive so the search back layer pushes before URL sync writes to it).
  const urlSync = createRouteUrlSync({
    navPos: initialNavPos,
    getPath: () =>
      formatShelfPath({
        query,
        formatFilter,
        readFilter,
        offlineOnly,
        activeGenre,
        activeTag,
        activeAuthor,
        activeSeries,
      }),
    onSynced: (path) => onUrlSynced?.(path),
  });
  let prevUrlQuery = untrack(() => query.trim());
  let prevUrlNonQueryKey = untrack(() =>
    formatShelfPath({
      query: '',
      formatFilter,
      readFilter,
      offlineOnly,
      activeGenre,
      activeTag,
      activeAuthor,
      activeSeries,
    })
  );
  let urlSyncInitialized = false;
  $effect(() => {
    const trimmedQuery = query.trim();
    const nonQueryKey = formatShelfPath({
      query: '',
      formatFilter,
      readFilter,
      offlineOnly,
      activeGenre,
      activeTag,
      activeAuthor,
      activeSeries,
    });
    if (
      urlSyncInitialized &&
      trimmedQuery === prevUrlQuery &&
      nonQueryKey === prevUrlNonQueryKey
    ) {
      return;
    }
    const immediate =
      !urlSyncInitialized || nonQueryKey !== prevUrlNonQueryKey || trimmedQuery === '';
    urlSyncInitialized = true;
    prevUrlQuery = trimmedQuery;
    prevUrlNonQueryKey = nonQueryKey;
    urlSync.sync({ immediate });
  });
  $effect(() => {
    if (!viewOptionsOpen) return;
    return pushBackLayer(() => (viewOptionsOpen = false));
  });
  let discoverPreviewOpen = $derived(selectedDiscover !== null);
  $effect(() => {
    if (!discoverPreviewOpen) return;
    return pushBackLayer(() => (selectedDiscover = null));
  });

  let activeEnrichJob = $derived(
    jobs.find((j) => j.kind === 'enrich_metadata' && (j.status === 'running' || j.status === 'queued')) ?? null
  );
  let activeJobSlugs = $derived(
    new Set(
      jobs
        .filter((j) => (j.status === 'running' || j.status === 'queued') && j.book_slug)
        .map((j) => j.book_slug)
    )
  );

  let prevChoosing = untrack(() => choosing);
  $effect(() => {
    const active = choosing;
    const allowed = canChoose;
    if (active && !allowed) {
      choosing = false;
      return;
    }
    if (!active && prevChoosing) {
      untrack(() => {
        selectedSlugs = new Set();
        closeAllBulkDialogs();
        void restoreShelfFocus();
      });
    }
    prevChoosing = active;
  });

  function closeAllBulkDialogs() {
    actionsSheetOpen = false;
    seriesDialogOpen = false;
    collectionDialogOpen = false;
    authorDialogOpen = false;
    genreDialogOpen = false;
    shelvesDialogOpen = false;
    removeSeriesOpen = false;
    enrichConfirmOpen = false;
    if (syncConfirmSource === 'bulk') syncConfirmOpen = false;
    pendingRemoveMsg = '';
    pendingEnrichMsg = '';
    pendingSyncMsg = '';
    pendingSyncIsErr = false;
  }

  // Drop slugs that leave the library while choosing is active.
  $effect(() => {
    const currentBooks = books;
    if (!isChoosing) return;
    untrack(() => {
      const pruned = pruneSelectionToBooks(selectedSlugs, currentBooks);
      if (pruned.size !== selectedSlugs.size) {
        selectedSlugs = pruned;
      }
    });
  });

  async function restoreShelfFocus() {
    await tick();
    if (!focusIsLost()) return;
    const targets: Array<HTMLElement | null | undefined> = [
      desktopHeadingEl,
      mobileHeadingEl,
      searchWrapEl?.querySelector<HTMLElement>('input'),
    ];
    for (const el of targets) {
      if (el && el.offsetParent !== null) {
        el.focus({ preventScroll: true });
        return;
      }
    }
  }

  function exitChoosing() {
    choosing = false;
    selectedSlugs = new Set();
    closeAllBulkDialogs();
  }

  async function restoreOrganizeFocus() {
    await tick();
    if (!focusIsLost()) return;
    const btn = saveBarWrapEl?.querySelector<HTMLButtonElement>('.sb-actions button:last-child');
    if (btn && !btn.disabled) {
      btn.focus({ preventScroll: true });
      return;
    }
    void restoreShelfFocus();
  }

  function handleBulkActionSelect(action: BulkActionChoice) {
    if (chosenSlugsOrdered.length === 0) return;
    if (action === 'series') seriesDialogOpen = true;
    else if (action === 'collection') collectionDialogOpen = true;
    else if (action === 'author') authorDialogOpen = true;
    else if (action === 'genre') genreDialogOpen = true;
    else if (action === 'shelves') shelvesDialogOpen = true;
    else if (action === 'clear_series') removeSeriesOpen = true;
    else if (action === 'sync') {
      syncConfirmSource = 'bulk';
      syncConfirmSlugs = [...chosenSyncInfo.queueableSlugs];
      syncConfirmAlreadyActive = chosenSyncInfo.alreadyActiveCount;
      syncConfirmOpen = true;
    } else if (action === 'enrich') enrichConfirmOpen = true;
  }

  function finishBulkAction(msg: string) {
    onNotify(msg);
    exitChoosing();
    onOrganizationChanged?.();
  }

  async function confirmRemoveFromSeries() {
    const built = buildBulkClearSeriesBody(chosenSlugsOrdered);
    if (!built.ok) throw new Error(built.error);
    const res = await api.bulkOrganizeBooks(built.body);
    const count = res.updated;
    pendingRemoveMsg =
      count === 1
        ? 'Removed 1 book from its series.'
        : `Removed ${count} books from their series.`;
  }

  function handleAfterRemoveFromSeries() {
    const msg = pendingRemoveMsg;
    pendingRemoveMsg = '';
    if (msg) finishBulkAction(msg);
  }

  async function confirmBulkEnrich() {
    const built = buildBulkEnrichBody(chosenSlugsOrdered);
    if (!built.ok) throw new Error(built.error);
    const job = await api.startMetadataEnrich(built.body);
    onJobCreated?.(job);
    const count = built.body.slugs.length;
    pendingEnrichMsg = `Filling missing covers and details for ${count} ${count === 1 ? 'book' : 'books'}.`;
  }

  function handleAfterBulkEnrich() {
    const msg = pendingEnrichMsg;
    pendingEnrichMsg = '';
    if (msg) finishBulkAction(msg);
  }

  function requestSyncAllReady() {
    if (!isAdmin || offline.isOffline || showingReadySyncInfo.queueableSlugs.length === 0) return;
    syncConfirmSource = 'ready_filter';
    syncConfirmSlugs = [...showingReadySyncInfo.queueableSlugs];
    syncConfirmAlreadyActive = showingReadySyncInfo.alreadyActiveCount;
    syncConfirmOpen = true;
  }

  async function confirmBulkSync() {
    if (syncConfirmSlugs.length === 0) {
      throw new Error('No audiobooks ready to sync.');
    }
    const res = await api.bulkAlignBooks({ slugs: syncConfirmSlugs });
    if (res.jobs && res.jobs.length > 0) {
      if (onJobsCreated) {
        onJobsCreated(res.jobs);
      } else {
        for (const j of res.jobs) onJobCreated?.(j);
      }
    }
    pendingSyncMsg = formatBulkSyncToast(res);
    pendingSyncIsErr = res.queued === 0 && res.already_active === 0 && (res.errors?.length ?? 0) > 0;
  }

  function handleAfterBulkSync() {
    const msg = pendingSyncMsg;
    const isErr = pendingSyncIsErr;
    const wasBulk = syncConfirmSource === 'bulk';
    pendingSyncMsg = '';
    pendingSyncIsErr = false;
    if (msg) onNotify(msg, isErr);
    if (wasBulk) exitChoosing();
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (!isChoosing || e.key !== 'Escape') return;
    if (e.defaultPrevented || e.isComposing) return;
    if (document.querySelector('dialog[open]')) return;
    // Escape in the search field belongs to the field. Ending here would drop the whole choice.
    const target = e.target instanceof Element ? e.target : null;
    if (target?.closest('input, textarea, select, [contenteditable="true"]')) return;
    e.preventDefault();
    exitChoosing();
  }

  // Derived filter counts & auto-reset effects
  let availableGenres = $derived(computeAvailableGenres(books));
  let uncategorizedGenreCount = $derived(countUncategorizedGenreBooks(books));
  let availableTags = $derived(computeAvailableTags(books));
  let formatCounts = $derived(computeFormatCounts(books));
  let readCounts = $derived(computeReadCounts(books));

  $effect(() => {
    if (books.length === 0) return;
    if (readFilter !== 'all' && readCounts.read === 0) readFilter = 'all';
  });
  $effect(() => {
    if (!offline.ready) return;
    if (offlineOnly && offline.savedCount === 0) offlineOnly = false;
  });
  $effect(() => {
    if (books.length === 0 || !activeGenre) return;
    if (activeGenre === UNCATEGORIZED_GENRE) {
      if (uncategorizedGenreCount === 0) activeGenre = '';
      return;
    }
    const key = normalizeGenreKey(activeGenre);
    if (!availableGenres.some((g) => g.key === key)) activeGenre = '';
  });
  $effect(() => {
    if (books.length === 0) return;
    if (activeTag && !availableTags.includes(activeTag)) activeTag = '';
  });
  $effect(() => {
    if (books.length === 0) return;
    if (activeAuthor && !books.some((b) => (b.author || '').trim() === activeAuthor)) activeAuthor = '';
  });
  $effect(() => {
    if (books.length === 0) return;
    if (activeSeries && !books.some((b) => (b.series || '').trim() === activeSeries)) activeSeries = '';
  });
  $effect(() => {
    if (books.length === 0) return;
    if (formatFilter === 'synced' && formatCounts.synced === 0) formatFilter = 'all';
    if (formatFilter === 'ready' && formatCounts.ready === 0) formatFilter = 'all';
    if (formatFilter === 'ebooks' && formatCounts.ebooks === 0) formatFilter = 'all';
    if (formatFilter === 'audiobooks' && formatCounts.audiobooks === 0) formatFilter = 'all';
    if (formatFilter === 'ai' && formatCounts.ai === 0) formatFilter = 'all';
  });

  // Filtering, sorting, collapsing, Continue, Up Next, and search entity matches
  let activeFilterCount = $derived(
    countActiveFilters({
      formatFilter,
      readFilter,
      offlineOnly,
      activeGenre,
      activeTag,
      activeAuthor,
      activeSeries,
    })
  );
  let activeFilterParts = $derived(
    describeActiveFilters(
      { formatFilter, readFilter, offlineOnly, activeGenre, activeTag, activeAuthor, activeSeries },
      availableGenres
    )
  );
  let hasNonSearchFilter = $derived(activeFilterCount > 0);
  let isFiltered = $derived(Boolean(query.trim() || hasNonSearchFilter));

  let viewButtonLabel = $derived(
    activeFilterCount > 0
      ? `${sortShortLabel(sortBy)} · ${activeFilterCount}`
      : sortShortLabel(sortBy)
  );

  let resumeBook = $derived(findResumeBook(books));
  let upNextSeries = $derived(findUpNextSeries(seriesList, resumeBook));
  let upNextBook = $derived(
    upNextSeries?.next_book_slug ? booksBySlug.get(upNextSeries.next_book_slug) ?? null : null
  );

  let filteredAndSorted = $derived(
    filterAndSortBooks(
      books,
      { query, formatFilter, readFilter, offlineOnly, activeGenre, activeTag, activeAuthor, activeSeries },
      sortBy,
      offline.savedBooks
    )
  );

  let shouldCollapse = $derived(collapseSeries && !query.trim() && !activeSeries);
  let shelfItems = $derived(
    buildShelfItems(filteredAndSorted, {
      collapse: shouldCollapse,
      seriesList,
      collectionsList,
      sortBy,
    })
  );

  let shelfOrderBooks = $derived(flattenShelfItemBooks(shelfItems));
  let showingSlugs = $derived(shelfOrderBooks.map((b) => b.slug));
  let allShowingChosen = $derived(areAllShowingChosen(selectedSlugs, showingSlugs));
  // Chosen books the search or a filter hides still go out in the shelf's sort order.
  let unfilteredSorted = $derived(
    isChoosing
      ? filterAndSortBooks(
          books,
          {
            query: '',
            formatFilter: 'all',
            readFilter: 'all',
            offlineOnly: false,
            activeGenre: '',
            activeTag: '',
            activeAuthor: '',
            activeSeries: '',
          },
          sortBy,
          offline.savedBooks
        )
      : books
  );
  let chosenSlugsOrdered = $derived(
    orderedChosenSlugs(selectedSlugs, shelfOrderBooks, unfilteredSorted)
  );
  let chosenBooksOrdered = $derived(
    chosenSlugsOrdered
      .map((s) => booksBySlug.get(s))
      .filter((b): b is BookSummary => Boolean(b))
  );
  let enrichConfirmMessage = $derived(
    chosenSlugsOrdered.length === 1
      ? 'Look up missing covers and details for 1 book? Existing details are kept.'
      : `Look up missing covers and details for ${chosenSlugsOrdered.length} books? Existing details are kept.`
  );
  let chosenSyncInfo = $derived(computeBulkSyncTargets(chosenBooksOrdered, activeJobSlugs));
  let showingReadySyncInfo = $derived(
    formatFilter === 'ready'
      ? computeBulkSyncTargets(filteredAndSorted, activeJobSlugs)
      : { readySlugs: [] as string[], queueableSlugs: [] as string[], alreadyActiveCount: 0 }
  );
  let syncConfirmTitle = $derived(
    syncConfirmSlugs.length === 1
      ? 'Sync 1 audiobook?'
      : `Sync ${syncConfirmSlugs.length} audiobooks?`
  );
  let syncConfirmMessage = $derived(
    formatBulkSyncConfirmMessage(syncConfirmSlugs.length, syncConfirmAlreadyActive)
  );
  let showReadySyncButton = $derived(
    isAdmin &&
      !offline.isOffline &&
      !isChoosing &&
      formatFilter === 'ready' &&
      showingReadySyncInfo.readySlugs.length > 0
  );
  let readySyncButtonLabel = $derived.by(() => {
    const q = showingReadySyncInfo.queueableSlugs.length;
    if (q === 0) return 'Syncing…';
    if (q === formatCounts.ready) return q === 1 ? 'Sync' : `Sync all (${q})`;
    return q === 1 ? 'Sync 1' : `Sync ${q}`;
  });

  function toggleChooseBook(slug: string) {
    if (!isChoosing) return;
    selectedSlugs = toggleSlugSelection(selectedSlugs, slug);
  }

  function toggleChooseStack(memberSlugs: readonly string[]) {
    if (!isChoosing) return;
    selectedSlugs = toggleStackSelection(selectedSlugs, memberSlugs);
  }

  function toggleAllShowing() {
    if (!isChoosing || showingSlugs.length === 0) return;
    selectedSlugs = allShowingChosen
      ? clearShowingSelection(selectedSlugs, showingSlugs)
      : selectAllShowing(selectedSlugs, showingSlugs);
  }

  let searchEntityMatches = $derived(
    findSearchEntityMatches(query, seriesList, collectionsList, authorsList)
  );
  let hasSearchEntities = $derived(
    searchEntityMatches.series.length > 0 ||
      searchEntityMatches.collections.length > 0 ||
      searchEntityMatches.authors.length > 0
  );

  // Windowed pagination (60 at a time + IntersectionObserver)
  let prevQuery = untrack(() => query);
  let prevActiveGenre = untrack(() => activeGenre);
  let prevActiveTag = untrack(() => activeTag);
  let prevFormatFilter = untrack(() => formatFilter);
  let prevActiveAuthor = untrack(() => activeAuthor);
  let prevActiveSeries = untrack(() => activeSeries);
  let prevOfflineOnly = untrack(() => offlineOnly);
  let prevReadFilter = untrack(() => readFilter);
  let prevSortBy = untrack(() => sortBy);
  let prevCollapseSeries = untrack(() => collapseSeries);
  $effect(() => {
    if (
      query !== prevQuery ||
      activeGenre !== prevActiveGenre ||
      activeTag !== prevActiveTag ||
      formatFilter !== prevFormatFilter ||
      activeAuthor !== prevActiveAuthor ||
      activeSeries !== prevActiveSeries ||
      offlineOnly !== prevOfflineOnly ||
      readFilter !== prevReadFilter ||
      sortBy !== prevSortBy ||
      collapseSeries !== prevCollapseSeries
    ) {
      prevQuery = query;
      prevActiveGenre = activeGenre;
      prevActiveTag = activeTag;
      prevFormatFilter = formatFilter;
      prevActiveAuthor = activeAuthor;
      prevActiveSeries = activeSeries;
      prevOfflineOnly = offlineOnly;
      prevReadFilter = readFilter;
      prevSortBy = sortBy;
      prevCollapseSeries = collapseSeries;
      visibleCount = PAGE_SIZE;
    }
  });

  $effect(() => {
    if (navPos == null) return;
    viewStateCache.set(navPos, {
      query,
      formatFilter,
      readFilter,
      offlineOnly,
      activeGenre,
      activeTag,
      activeAuthor,
      activeSeries,
      visibleCount,
      showAllFree,
      showAllMore,
    } satisfies ShelfViewState);
  });

  let visibleShelfItems = $derived(shelfItems.slice(0, visibleCount));
  let hasMoreItems = $derived(shelfItems.length > visibleCount);

  $effect(() => {
    const sentinel = loadMoreEl;
    void visibleCount;
    if (!sentinel || !hasMoreItems || typeof IntersectionObserver === 'undefined') return;
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          visibleCount = Math.min(shelfItems.length, visibleCount + PAGE_SIZE);
        }
      },
      { rootMargin: '400px 0px' }
    );
    obs.observe(sentinel);
    return () => obs.disconnect();
  });

  // Offline cover blob loading & cleanup
  $effect(() => {
    const saved = offline.savedBooks;
    const isOffline = offline.isOffline;
    const failed = failedCovers;

    untrack(() => {
      let pruned: Record<string, string> | null = null;
      for (const [slug, url] of Object.entries(offlineCoverUrls)) {
        if (!saved[slug] || !saved[slug].has_cover) {
          URL.revokeObjectURL(url);
          if (!pruned) pruned = { ...offlineCoverUrls };
          delete pruned[slug];
          failedOfflineCovers.delete(slug);
        }
      }
      if (pruned) {
        offlineCoverUrls = pruned;
      }

      if (!isOffline && failed.size === 0) return;

      for (const [slug, info] of Object.entries(saved)) {
        if (!info?.has_cover) continue;
        if (offlineCoverUrls[slug] || pendingCoverLoads.has(slug) || failedOfflineCovers.has(slug)) continue;
        if (isOffline || failed.has(slug)) {
          pendingCoverLoads.add(slug);
          offline
            .getCoverBlob(slug)
            .then((blob) => {
              if (destroyed || !blob || !offline.savedBooks[slug] || offlineCoverUrls[slug]) return;
              const url = URL.createObjectURL(blob);
              offlineCoverUrls = { ...offlineCoverUrls, [slug]: url };
            })
            .finally(() => {
              pendingCoverLoads.delete(slug);
            });
        }
      }
    });
  });

  onDestroy(() => {
    destroyed = true;
    clearCopiedTimer();
    urlSync.destroy();
    for (const url of Object.values(offlineCoverUrls)) {
      URL.revokeObjectURL(url);
    }
  });

  function coverSrcFor(book: BookSummary): string | null {
    if (offlineCoverUrls[book.slug]) return offlineCoverUrls[book.slug];
    if (offline.isOffline) return null;
    if (!book.cover_path || failedCovers.has(book.slug)) return null;
    return bookCoverUrl(book.slug, book.updated_at, book.cover_path);
  }

  function coverSrcForSlug(slug: string | undefined): string | null {
    if (!slug) return null;
    const book = booksBySlug.get(slug);
    if (book) return coverSrcFor(book);
    if (offlineCoverUrls[slug]) return offlineCoverUrls[slug];
    if (offline.isOffline || failedCovers.has(slug)) return null;
    return bookCoverUrl(slug);
  }

  function markCoverFailed(slug: string) {
    if (offlineCoverUrls[slug]) {
      URL.revokeObjectURL(offlineCoverUrls[slug]);
      const next = { ...offlineCoverUrls };
      delete next[slug];
      offlineCoverUrls = next;
      failedOfflineCovers.add(slug);
      return;
    }
    if (failedCovers.has(slug)) return;
    const next = new Set(failedCovers);
    next.add(slug);
    failedCovers = next;
  }

  /** Retry covers that failed to load (called by App after a library rescan). */
  export function resetCovers() {
    failedCovers = new Set();
  }

  // Two-stage Catalogue Discovery
  let booksVersion = $derived(`${books.length}:${books.map((b) => b.slug).join(',')}`);
  let shouldDiscover = $derived(
    !isChoosing && discoverEnabled && !offline.isOffline && !offlineOnly && query.trim().length >= 2
  );
  let freeDiscoverItems = $derived(discoverItems.filter((it) => it.has_free_epub));
  let moreDiscoverItems = $derived(discoverItems.filter((it) => !it.has_free_epub));
  let showDiscoverSection = $derived(
    shouldDiscover &&
      (discoverLoading ||
        discoverMoreLoading ||
        Boolean(discoverError) ||
        discoverItems.length > 0 ||
        filteredAndSorted.length > 0)
  );

  $effect(() => {
    const q = query.trim();
    const active = shouldDiscover;
    void booksVersion;
    void requestsVersion;

    if (!active) {
      discoverItems = [];
      discoverLoading = false;
      discoverMoreLoading = false;
      discoverQuery = '';
      discoverError = '';
      discoverOpenLibraryFailed = false;
      showAllFree = false;
      showAllMore = false;
      if (offline.isOffline) {
        selectedDiscover = null;
      }
      return;
    }

    if (q !== untrack(() => discoverQuery)) {
      showAllFree = false;
      showAllMore = false;
    }

    const ac = new AbortController();
    discoverLoading = true;
    discoverMoreLoading = true;
    discoverError = '';
    discoverOpenLibraryFailed = false;

    const timer = setTimeout(() => {
      let fullDone = false;

      api
        .discoverSearch(q, ac.signal, 'gutenberg')
        .then((gtRes) => {
          if (ac.signal.aborted || fullDone) return;
          discoverItems = gtRes.items || [];
          discoverQuery = q;
          failedDiscoverCovers = new Set();
          if (discoverItems.length > 0) {
            discoverLoading = false;
          }
        })
        .catch(() => {});

      api
        .discoverSearch(q, ac.signal, 'all')
        .then((res) => {
          if (ac.signal.aborted) return;
          fullDone = true;
          discoverItems = res.items || [];
          discoverQuery = q;
          discoverOpenLibraryFailed = Boolean(res.openlibrary_failed);
          failedDiscoverCovers = new Set();
        })
        .catch((e: any) => {
          if (ac.signal.aborted || e?.name === 'AbortError') return;
          fullDone = true;
          discoverQuery = q;
          if (discoverItems.length > 0) {
            discoverOpenLibraryFailed = true;
          } else {
            discoverItems = [];
            discoverError = e?.message || 'Could not search external catalogs';
          }
        })
        .finally(() => {
          if (!ac.signal.aborted) {
            discoverLoading = false;
            discoverMoreLoading = false;
          }
        });
    }, 240);

    return () => {
      clearTimeout(timer);
      ac.abort();
    };
  });

  async function quickImportGutenberg(item: DiscoverItem) {
    const gtId = item.gutenberg_id;
    if (!gtId || activeGutenbergImports[gtId]) return;
    if (onImportGutenberg) {
      await onImportGutenberg({
        gutenberg_id: gtId,
        title: item.title,
        author: item.author,
      });
      return;
    }
    try {
      const job = await api.discoverImport({
        gutenberg_id: gtId,
        title: item.title,
        author: item.author,
      });
      onJobCreated?.(job);
      onNotify(`Adding "${item.title}" from Project Gutenberg…`);
    } catch (e: any) {
      onNotify(e?.message || 'Import from Project Gutenberg failed', true);
    }
  }

  function markDiscoverCoverFailed(id: string) {
    if (failedDiscoverCovers.has(id)) return;
    const next = new Set(failedDiscoverCovers);
    next.add(id);
    failedDiscoverCovers = next;
  }

  function handleDiscoverRequestChanged(itemId: string, requested: boolean, requestId?: string) {
    discoverItems = discoverItems.map((it) =>
      it.id === itemId ? { ...it, requested_by_me: requested, my_request_id: requestId || '' } : it
    );
    onRequestChanged?.();
  }

  function clearNonSearchFilters() {
    formatFilter = 'all';
    readFilter = 'all';
    offlineOnly = false;
    activeGenre = '';
    activeTag = '';
    activeAuthor = '';
    activeSeries = '';
  }

  function clearAllFilters() {
    query = '';
    clearNonSearchFilters();
  }

  function dragHasFiles(e: DragEvent): boolean {
    return (
      canImport &&
      !isChoosing &&
      Boolean(onOpenAddBook) &&
      Array.from(e.dataTransfer?.types || []).includes('Files')
    );
  }

  let countLabel = $derived.by(() => {
    if (loading && books.length === 0) return '';
    const bookWord = books.length === 1 ? 'book' : 'books';
    if (isFiltered) {
      return `${filteredAndSorted.length} of ${books.length} ${bookWord}`;
    }
    if (shouldCollapse && shelfItems.length !== books.length) {
      const itemWord = shelfItems.length === 1 ? 'item' : 'items';
      return `${books.length} ${bookWord} · ${shelfItems.length} ${itemWord}`;
    }
    return `${books.length} ${bookWord}`;
  });

  function handleEntityLink(e: MouseEvent, fn: () => void) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    fn();
  }
</script>

<svelte:window
  onkeydown={handleWindowKeydown}
  ondragenter={(e) => {
    if (!dragHasFiles(e)) return;
    dragDepth++;
    dragging = true;
  }}
  ondragover={(e) => {
    if (dragHasFiles(e)) e.preventDefault();
  }}
  ondragleave={(e) => {
    if (!dragHasFiles(e)) return;
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) dragging = false;
  }}
  ondrop={(e) => {
    if (!dragHasFiles(e)) return;
    e.preventDefault();
    dragDepth = 0;
    dragging = false;
    const dropped = e.dataTransfer?.files ? Array.from(e.dataTransfer.files) : [];
    if (dropped.length > 0) {
      onOpenAddBook?.(dropped);
    }
  }}
/>

{#if dragging}
  <div class="drop-overlay" aria-hidden="true">
    <div class="drop-overlay-box">
      <Icon name="upload" size="lg" />
      <p class="drop-overlay-title">Drop to add to your library</p>
      <p class="drop-overlay-sub">
        DRM-free ebooks (.epub, .azw3, .mobi, .fb2), documents &amp; PDFs, audiobooks, or both together
      </p>
    </div>
  </div>
{/if}

<div class={['shelf-screen', { 'shelf-screen-choosing': isChoosing }]}>
  <!-- Single 44px controls row on phones; desktop toolbar row with Library · count -->
  <div class="shelf-controls">
    <div class="shelf-desktop-head">
      <h1 class="shelf-heading" tabindex="-1" bind:this={desktopHeadingEl}>Library</h1>
      {#if countLabel}
        <span class="shelf-count">{countLabel}</span>
      {/if}
    </div>

    <div class={['shelf-search', { 'shelf-search-has-value': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label="Search library"
        hideLabel
        type="search"
        inputmode="search"
        enterkeyhint="search"
        leadingIcon="search"
        placeholder="Search library"
        bind:value={query}
      />
      {#if query}
        <span class="shelf-search-clear">
          <IconButton icon="x" label="Clear search" variant="ghost" onclick={() => (query = '')} />
        </span>
      {/if}
    </div>

    <div class="shelf-view-trigger">
      <Button
        variant="secondary"
        icon="sort"
        onclick={() => (viewOptionsOpen = true)}
      >
        {viewButtonLabel}
      </Button>
    </div>
  </div>

  {#if offline.isOffline}
    <div class="offline-notice" role="status">
      <div class="offline-notice-copy">
        <Icon name="wifi-off" size="sm" />
        <span>
          {books.length > 0
            ? `Offline · showing ${books.length} ${books.length === 1 ? 'book' : 'books'} saved on this device.`
            : 'You are offline and have no books saved on this device yet.'}
        </span>
      </div>
      <div class="offline-notice-actions">
        {#if offline.savedCount > 0}
          <Button variant="ghost" onclick={onOpenOffline}>Storage</Button>
        {/if}
        <Button variant="secondary" onclick={() => void onReconnect()}>Reconnect</Button>
      </div>
    </div>
  {/if}

  {#if !isChoosing && resumeBook && resumeBook.progress && !isFiltered}
    <ContinueStrip
      book={resumeBook}
      coverSrc={coverSrcFor(resumeBook)}
      {onOpenBook}
      onResumeBook={(slug) => onResumeBook(slug)}
      onCoverError={markCoverFailed}
    />
  {/if}

  {#if !isChoosing && upNextSeries && upNextBook && !isFiltered}
    {@const nextSlug = upNextBook.slug}
    {@const nextTitle = displayBookTitle(
      upNextSeries.next_book_title || upNextBook.title || '',
      upNextBook.subtitle,
      upNextSeries.name || upNextBook.series
    )}
    {@const nextSeq = upNextSeries.next_book_sequence ? `#${fmtSeq(upNextSeries.next_book_sequence)} ` : ''}
    <section class="up-next-row" aria-label="Up next in series">
      <p class="up-next-copy">
        <span>Up next in</span>
        <a
          href={`#/series/${encodeURIComponent(upNextSeries.slug)}`}
          class="up-next-series"
          onclick={(e) => handleEntityLink(e, () => onOpenSeries?.(upNextSeries.slug))}
        >
          {upNextSeries.name}
        </a>
        <span class="up-next-meta">· {upNextSeries.read_count} of {upNextSeries.book_count} read —</span>
        <a
          href={`#/books/${encodeURIComponent(nextSlug)}`}
          class="up-next-book"
          onclick={(e) => handleEntityLink(e, () => onOpenBook(nextSlug))}
        >
          {nextSeq}{nextTitle}
        </a>
      </p>
      <div class="up-next-action">
        <Button variant="secondary" onclick={() => onResumeBook(nextSlug)}>Start</Button>
      </div>
    </section>
  {/if}

  {#if !isChoosing && hasSearchEntities}
    <section class="entity-section" aria-label="Matching series, collections, and authors">
      {#each searchEntityMatches.series as s (s.slug)}
        <ListRow
          title={s.name}
          meta={`Series · ${s.book_count} ${s.book_count === 1 ? 'book' : 'books'}`}
          href={`#/series/${encodeURIComponent(s.slug)}`}
          onclick={(e) => handleEntityLink(e, () => onOpenSeries?.(s.slug))}
        >
          {#snippet leading()}<Icon name="series" size="md" />{/snippet}
        </ListRow>
      {/each}
      {#each searchEntityMatches.collections as c (c.slug)}
        {@const kindLabel = c.kind === 'universe' ? 'Universe' : c.kind === 'catalog' ? 'Catalog' : 'Collection'}
        <ListRow
          title={c.name}
          meta={`${kindLabel} · ${c.book_count} ${c.book_count === 1 ? 'book' : 'books'}`}
          href={`#/collections/${encodeURIComponent(c.slug)}`}
          onclick={(e) => handleEntityLink(e, () => onOpenCollection?.(c.slug))}
        >
          {#snippet leading()}<Icon name="collections" size="md" />{/snippet}
        </ListRow>
      {/each}
      {#each searchEntityMatches.authors as a (a.slug)}
        <ListRow
          title={a.name}
          meta={`Author · ${a.book_count} ${a.book_count === 1 ? 'book' : 'books'}`}
          href={`#/authors/${encodeURIComponent(a.slug)}`}
          onclick={(e) => handleEntityLink(e, () => onOpenAuthor?.(a.slug))}
        >
          {#snippet leading()}<Icon name="authors" size="md" />{/snippet}
        </ListRow>
      {/each}
    </section>
  {/if}

  <section class="shelf-section" aria-label="Library books">
    <div
      class={[
        'section-head',
        { 'section-head-filtered': isFiltered, 'section-head-choosing': isChoosing },
      ]}
    >
      <div class="section-head-main">
        <h2 class="section-title" tabindex="-1" bind:this={mobileHeadingEl}>
          {shouldDiscover && filteredAndSorted.length > 0 ? 'In your library' : 'Library'}
        </h2>
        {#if countLabel}
          <span class="section-count">{countLabel}</span>
        {/if}
      </div>

      {#if hasNonSearchFilter || isFiltered || (isChoosing && showingSlugs.length > 0)}
        <div class="active-filter-row">
          {#if activeFilterParts.length > 0}
            <span class="active-filter-summary">{activeFilterParts.join(' · ')}</span>
          {/if}
          <div class={['section-head-actions', { 'section-head-actions-flush': activeFilterParts.length === 0 }]}>
            {#if showReadySyncButton}
              <Button
                variant="secondary"
                icon="refresh"
                disabled={showingReadySyncInfo.queueableSlugs.length === 0}
                onclick={requestSyncAllReady}
              >
                {readySyncButtonLabel}
              </Button>
            {/if}
            {#if hasNonSearchFilter}
              <Button variant="ghost" onclick={clearAllFilters}>Clear filters</Button>
            {/if}
            {#if isFiltered && !isChoosing}
              <Button
                variant="ghost"
                icon={copied ? 'check' : shareIcon}
                onclick={() => void handleShareView()}
              >
                {copied ? 'Copied' : shareLabel}
              </Button>
            {/if}
            {#if isChoosing && showingSlugs.length > 0}
              <Button variant="ghost" onclick={toggleAllShowing}>
                {allShowingChosen ? 'Clear all showing' : 'Choose all showing'}
              </Button>
            {/if}
          </div>
        </div>
      {/if}
    </div>

    <ConfirmDialog
  bind:open={syncConfirmOpen}
  title={syncConfirmTitle}
  message={syncConfirmMessage}
  confirmLabel={syncConfirmSlugs.length === 1 ? 'Start sync' : 'Sync all'}
  onconfirm={confirmBulkSync}
  onafterconfirm={handleAfterBulkSync}
  oncancel={() => {
    if (syncConfirmSource === 'bulk') void restoreOrganizeFocus();
  }}
/>

{#if isChoosing}
      <div class="shelf-choose-bar" bind:this={saveBarWrapEl}>
        <SaveBar
          ariaLabel="Organize chosen books"
          label={formatChosenBarLabel(selectedSlugs.size)}
          secondaryLabel="Cancel"
          primaryLabel="Organize"
          primaryDisabled={selectedSlugs.size === 0}
          onSecondary={exitChoosing}
          onPrimary={() => {
            if (selectedSlugs.size > 0) actionsSheetOpen = true;
          }}
        />
      </div>
    {/if}

    {#if loading && books.length === 0}
      <div
        class={['shelf-grid', { 'shelf-grid-comfortable': density === 'comfortable' }]}
        aria-busy="true"
        aria-label="Loading library"
      >
        {#each SKELETON_SLOTS as slot (slot)}
          <div class="skeleton-tile" aria-hidden="true">
            <Skeleton variant="cover" />
            <div class="skeleton-meta">
              <Skeleton variant="line" width="title" size="md" />
              <Skeleton variant="line" width="short" size="sm" />
            </div>
          </div>
        {/each}
      </div>
    {:else if filteredAndSorted.length === 0}
      {#if shouldDiscover && (discoverLoading || discoverMoreLoading || discoverItems.length > 0)}
        <div class="not-in-lib-row">
          <span class="not-in-lib-text">
            {hasNonSearchFilter
              ? 'No matches in the active library filter'
              : 'Not in your library yet'}
          </span>
          {#if hasNonSearchFilter}
            <Button variant="ghost" onclick={clearNonSearchFilters}>Show all books</Button>
          {/if}
        </div>
      {:else}
        <div class="empty-state">
          {#if isFiltered}
            <p class="empty-copy">No books match your current search or filters.</p>
            <Button variant="secondary" onclick={clearAllFilters}>Clear filters</Button>
          {:else if offline.isOffline}
            <p class="empty-copy">Save books for offline reading while online to open them here without a connection.</p>
          {:else if canImport}
            <h2 class="empty-title">Your library is empty</h2>
            <p class="empty-copy">
              Add an EPUB or audiobook and it becomes a book you can read and listen to.
            </p>
            <Button variant="primary" icon="plus" onclick={() => onOpenAddBook?.()}>
              Add your first book
            </Button>
            <p class="empty-hint">Or drop EPUB or audiobook files anywhere on this page.</p>
          {:else}
            <p class="empty-copy">No books on your shelf yet.</p>
          {/if}
        </div>
      {/if}
    {:else}
      <div class={['shelf-grid', { 'shelf-grid-comfortable': density === 'comfortable' }]}>
        {#each visibleShelfItems as item (item.key)}
          {#if item.kind === 'series'}
            {@const s = item.series}
            {@const covers = pickSampleCovers(s.sample_covers, item.books)}
            {@const hasPage = Boolean(onOpenSeries && seriesList.some((x) => x.slug === s.slug))}
            {@const memberSlugs = item.books.map((b) => b.slug)}
            {@const stackSel = isChoosing ? computeStackSelection(selectedSlugs, memberSlugs) : null}
            <StackTile
              kind="series"
              title={s.name}
              info={computeStackTileInfo(item)}
              {density}
              primaryCoverSrc={coverSrcForSlug(covers[0])}
              secondaryCoverSrc={coverSrcForSlug(covers[1])}
              href={hasPage ? `#/series/${encodeURIComponent(s.slug)}` : null}
              choosing={isChoosing}
              chosenCount={stackSel?.chosen ?? 0}
              totalCount={stackSel?.total ?? memberSlugs.length}
              onToggleChoose={() => toggleChooseStack(memberSlugs)}
              onOpen={() => {
                if (hasPage) {
                  onOpenSeries?.(s.slug);
                } else {
                  activeSeries = s.name;
                }
              }}
              onPrimaryCoverError={() => {
                if (covers[0]) markCoverFailed(covers[0]);
              }}
              onSecondaryCoverError={() => {
                if (covers[1]) markCoverFailed(covers[1]);
              }}
            />
          {:else if item.kind === 'collection'}
            {@const col = item.collection}
            {@const covers = pickSampleCovers(col.sample_covers, item.books)}
            {@const memberSlugs = item.books.map((b) => b.slug)}
            {@const stackSel = isChoosing ? computeStackSelection(selectedSlugs, memberSlugs) : null}
            <StackTile
              kind="collection"
              title={col.name}
              info={computeStackTileInfo(item)}
              {density}
              primaryCoverSrc={coverSrcForSlug(covers[0])}
              secondaryCoverSrc={coverSrcForSlug(covers[1])}
              href={`#/collections/${encodeURIComponent(col.slug)}`}
              choosing={isChoosing}
              chosenCount={stackSel?.chosen ?? 0}
              totalCount={stackSel?.total ?? memberSlugs.length}
              onToggleChoose={() => toggleChooseStack(memberSlugs)}
              onOpen={() => onOpenCollection?.(col.slug)}
              onPrimaryCoverError={() => {
                if (covers[0]) markCoverFailed(covers[0]);
              }}
              onSecondaryCoverError={() => {
                if (covers[1]) markCoverFailed(covers[1]);
              }}
            />
          {:else}
            {@const book = item.book}
            {@const offInfo = offline.savedBooks[book.slug]}
            {@const offDl = offline.activeDownloads[book.slug] ?? null}
            {@const status = computeBookTileStatus(book, {
              activeDownload: offDl,
              savedOffline: offInfo?.status === 'complete',
              activeRenderJob: activeRenderSlugs.has(book.slug),
            })}
            <BookTile
              {book}
              coverSrc={coverSrcFor(book)}
              {status}
              {density}
              choosing={isChoosing}
              chosen={isChoosing && selectedSlugs.has(book.slug)}
              onToggleChoose={toggleChooseBook}
              {onOpenBook}
              onCoverError={markCoverFailed}
            />
          {/if}
        {/each}
      </div>

      {#if hasMoreItems}
        <div class="load-more-row" bind:this={loadMoreEl}>
          <span class="load-more-label">
            Showing {visibleShelfItems.length} of {shelfItems.length} {shouldCollapse ? 'items' : 'books'}
          </span>
          <Button
            variant="secondary"
            onclick={() => (visibleCount = Math.min(shelfItems.length, visibleCount + PAGE_SIZE))}
          >
            Load more
          </Button>
        </div>
      {/if}
    {/if}
  </section>

  {#if showDiscoverSection}
    <div class="shelf-discover">
      <DiscoverSection
        {query}
        {discoverQuery}
        freeItems={freeDiscoverItems}
        moreItems={moreDiscoverItems}
        libraryMatchesCount={filteredAndSorted.length}
        loadingMore={discoverMoreLoading}
        error={discoverError}
        openLibraryFailed={discoverOpenLibraryFailed}
        {isAdmin}
        {activeGutenbergImports}
        failedCovers={failedDiscoverCovers}
        {showAllFree}
        {showAllMore}
        previewLimit={DISCOVER_PREVIEW_LIMIT}
        onToggleShowAllFree={() => (showAllFree = !showAllFree)}
        onToggleShowAllMore={() => (showAllMore = !showAllMore)}
        onPreview={(item) => (selectedDiscover = item)}
        onImportGutenberg={quickImportGutenberg}
        onCoverError={markDiscoverCoverFailed}
      />
    </div>
  {/if}
</div>

<ViewOptionsSheet
  bind:open={viewOptionsOpen}
  bind:sortBy
  bind:formatFilter
  bind:readFilter
  bind:offlineOnly
  bind:activeGenre
  bind:activeTag
  bind:collapseSeries
  bind:density
  totalBooks={books.length}
  {formatCounts}
  readCount={readCounts.read}
  unreadCount={readCounts.unread}
  savedOfflineCount={offline.savedCount}
  isOffline={offline.isOffline}
  {availableGenres}
  {uncategorizedGenreCount}
  {availableTags}
  hasActiveFilters={hasNonSearchFilter}
  onClearFilters={clearNonSearchFilters}
/>

<DiscoverBookDialog
  bind:item={selectedDiscover}
  {books}
  {jobs}
  {activeGutenbergImports}
  {isAdmin}
  {onImportGutenberg}
  {onJobCreated}
  {onOpenBook}
  {onNotify}
  onRequestChanged={handleDiscoverRequestChanged}
/>

{#if isAdmin}
  <BulkSeriesDialog
    bind:open={seriesDialogOpen}
    slugs={chosenSlugsOrdered}
    {seriesList}
    onComplete={finishBulkAction}
    onCancel={() => void restoreOrganizeFocus()}
  />

  <BulkCollectionDialog
    bind:open={collectionDialogOpen}
    slugs={chosenSlugsOrdered}
    {collectionsList}
    onComplete={finishBulkAction}
    onCancel={() => void restoreOrganizeFocus()}
  />

  <BulkAuthorDialog
    bind:open={authorDialogOpen}
    slugs={chosenSlugsOrdered}
    onComplete={finishBulkAction}
    onCancel={() => void restoreOrganizeFocus()}
  />

  <BulkGenreDialog
    bind:open={genreDialogOpen}
    slugs={chosenSlugsOrdered}
    {availableGenres}
    onComplete={finishBulkAction}
    onCancel={() => void restoreOrganizeFocus()}
  />

  <BulkShelvesDialog
    bind:open={shelvesDialogOpen}
    slugs={chosenSlugsOrdered}
    chosenBooks={chosenBooksOrdered}
    allTags={allTags.length > 0 ? allTags : availableTags}
    {onOrganizationChanged}
    {onNotify}
    onDone={(didChange) => {
      if (didChange) {
        exitChoosing();
      } else {
        void restoreOrganizeFocus();
      }
    }}
    onCancel={() => void restoreOrganizeFocus()}
  />

  <ConfirmDialog
    bind:open={removeSeriesOpen}
    title="Remove from series?"
    message={formatBulkRemoveSeriesConfirm(chosenSlugsOrdered.length)}
    confirmLabel="Remove from series"
    onconfirm={confirmRemoveFromSeries}
    onafterconfirm={handleAfterRemoveFromSeries}
    oncancel={() => void restoreOrganizeFocus()}
  />

  <ConfirmDialog
    bind:open={enrichConfirmOpen}
    title="Fill missing covers and details?"
    message={enrichConfirmMessage}
    confirmLabel="Start fill"
    onconfirm={confirmBulkEnrich}
    onafterconfirm={handleAfterBulkEnrich}
    oncancel={() => void restoreOrganizeFocus()}
  />

  <!-- Mounted after destination dialogs so handoff pushes the destination Back layer first -->
  <BulkActionsSheet
    bind:open={actionsSheetOpen}
    count={chosenSlugsOrdered.length}
    {discoverEnabled}
    isOffline={offline.isOffline}
    {activeEnrichJob}
    syncReadyCount={chosenSyncInfo.readySlugs.length}
    syncQueueableCount={chosenSyncInfo.queueableSlugs.length}
    onSelect={handleBulkActionSelect}
  />
{/if}

<style>
  .shelf-screen {
    display: flex;
    flex-direction: column;
    padding-bottom: var(--space-10);
  }

  .shelf-screen-choosing {
    padding-bottom: calc(
      var(--tabbar-height) + var(--space-14) + var(--space-10) + env(safe-area-inset-bottom, 0px)
    );
  }

  .shelf-controls {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    padding: var(--space-3) 0;
  }

  .shelf-desktop-head {
    position: absolute;
    width: var(--border-hairline);
    height: var(--border-hairline);
    padding: 0;
    margin: calc(var(--border-hairline) * -1);
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
    border: 0;
  }

  .shelf-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .section-title:focus {
    outline: none;
  }

  .shelf-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .shelf-search {
    position: relative;
    flex: 1;
    min-width: 0;
  }

  .shelf-search-clear {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .shelf-search :global(.vv-control::-webkit-search-cancel-button),
  .shelf-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .shelf-search :global(.vv-control:focus-visible) {
    border-color: var(--color-line);
  }

  .shelf-search-has-value :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .shelf-view-trigger {
    flex-shrink: 0;
  }

  /* Offline banner */
  .offline-notice {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2) var(--space-4);
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .offline-notice-copy {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .offline-notice-actions {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  /* Up next quiet row */
  .up-next-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .up-next-copy {
    margin: 0;
    min-width: 0;
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .up-next-series,
  .up-next-book {
    color: var(--color-ink);
    font-weight: var(--weight-medium);
    text-decoration: none;
  }

  .up-next-series:focus-visible,
  .up-next-book:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .up-next-meta {
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .up-next-action {
    flex-shrink: 0;
  }

  /* Search entity matches */
  .entity-section {
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  /* Main shelf heading & grid */
  .shelf-section {
    padding-top: var(--space-4);
  }

  .section-head {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    margin: 0 0 var(--space-3);
  }

  .section-head-main {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .section-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .active-filter-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .active-filter-summary {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .section-head-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .section-head-actions-flush {
    margin-left: calc(var(--space-3) * -1);
  }

  .shelf-choose-bar :global(.sb-col) {
    max-width: none;
  }

  /* Phone grid: Compact (3 across, default) or Comfortable (2 across) */
  .shelf-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    column-gap: var(--space-3);
    row-gap: var(--space-5);
  }

  .shelf-grid-comfortable {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    column-gap: var(--space-4);
    row-gap: var(--space-6);
  }

  .skeleton-tile {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .skeleton-meta {
    margin-top: var(--space-2);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .not-in-lib-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .not-in-lib-text {
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }

  .empty-state {
    padding: var(--space-10) var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .empty-title {
    margin: 0;
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .empty-copy {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .empty-hint {
    margin: 0;
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .load-more-row {
    margin-top: var(--space-6);
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .load-more-label {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  /* Drag-and-drop overlay */
  .drop-overlay {
    position: fixed;
    inset: 0;
    z-index: var(--z-toast);
    background: var(--color-scrim);
    display: grid;
    place-items: center;
    padding: var(--space-6);
    pointer-events: none;
  }

  .drop-overlay-box {
    max-width: var(--dialog-max-w);
    width: 100%;
    padding: var(--space-8);
    border-radius: var(--radius-lg);
    border: var(--border-indicator) solid var(--color-line-strong);
    background: var(--color-surface);
    color: var(--color-ink);
    box-shadow: var(--shadow-overlay);
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: var(--space-2);
  }

  .drop-overlay-title {
    margin: 0;
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    color: var(--color-ink);
  }

  .drop-overlay-sub {
    margin: 0;
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }

  @media (min-width: 640px) {
    .shelf-grid,
    .shelf-grid-comfortable {
      grid-template-columns: repeat(auto-fill, minmax(var(--cover-min-w), 1fr));
      column-gap: var(--space-5);
      row-gap: var(--space-7);
    }
  }

  @media (min-width: 960px) {
    /* Desktop order matches approved mock: Continue & Up next lead, then Library toolbar directly above grid */
    .offline-notice {
      order: 0;
    }

    .shelf-screen > :global(.continue-block) {
      order: 1;
      padding: var(--space-6) 0;
    }

    .up-next-row {
      order: 2;
    }

    .shelf-controls {
      order: 3;
      padding: var(--space-6) 0 var(--space-4);
      gap: var(--space-3);
    }

    .entity-section {
      order: 4;
    }

    .shelf-desktop-head {
      position: static;
      width: auto;
      height: auto;
      margin: 0 auto 0 0;
      overflow: visible;
      clip-path: none;
      white-space: normal;
      display: inline-flex;
      align-items: baseline;
      gap: var(--space-3);
    }

    .shelf-search {
      flex: 0 1 var(--search-desktop-w);
    }

    .shelf-screen-choosing {
      padding-bottom: calc(
        var(--space-14) + var(--space-10) + env(safe-area-inset-bottom, 0px)
      );
    }

    .section-head:not(.section-head-filtered):not(.section-head-choosing) {
      display: none;
    }

    .section-head-filtered .section-head-main,
    .section-head-choosing .section-head-main {
      display: none;
    }

    .shelf-section {
      order: 5;
      padding-top: 0;
    }

    .shelf-discover {
      order: 6;
    }

    .shelf-grid,
    .shelf-grid-comfortable {
      column-gap: var(--space-6);
      row-gap: var(--space-8);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .up-next-series:hover,
    .up-next-book:hover {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
