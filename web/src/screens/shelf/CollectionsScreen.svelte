<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { bookCoverUrl, type BookSummary, type CollectionSummary } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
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
    formatListPath,
    parseListQuery,
  } from '../../lib/shelfUrl';
  import {
    COLLECTION_SORT_OPTIONS,
    computeCollectionTileInfo,
    DENSITY_STORAGE,
    filterAndSortCollections,
    formatEntityCountLine,
    splitCollectionsBySharing,
    type CollectionSortKey,
    type ShelfDensity,
  } from '../../lib/shelf';
  import { Button, Field, IconButton, Skeleton } from '../../lib/ui';
  import NewCollectionDialog from './NewCollectionDialog.svelte';
  import StackTile from './StackTile.svelte';

  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;

  function loadDensity(): ShelfDensity {
    try {
      const saved = localStorage.getItem(DENSITY_STORAGE);
      if (saved === 'comfortable' || saved === 'compact') return saved;
    } catch {}
    return 'compact';
  }

  interface Props {
    collectionsList: CollectionSummary[];
    books?: BookSummary[];
    loading?: boolean;
    isAdmin?: boolean;
    navPos?: number;
    restoreViewState?: boolean;
    initialQueryString?: string;
    onUrlSynced?: (path: string) => void;
    onOpenCollection?: (slug: string) => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    collectionsList,
    books = [],
    loading = false,
    isAdmin = false,
    navPos,
    restoreViewState = false,
    initialQueryString = '',
    onUrlSynced,
    onOpenCollection,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  interface CollectionsListViewState {
    query: string;
    sortBy: CollectionSortKey;
  }

  const COLLECTION_SORT_VALUES = COLLECTION_SORT_OPTIONS.map((o) => o.value);
  const initialNavPos = untrack(() => navPos);
  const initialView =
    untrack(() => restoreViewState) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as CollectionsListViewState | undefined)
      : undefined;
  const initialUrl = parseListQuery(
    untrack(() => initialQueryString),
    COLLECTION_SORT_VALUES,
    'name'
  );

  let query = $state(initialView ? initialView.query : initialUrl.query);
  let sortBy = $state<CollectionSortKey>(initialView ? initialView.sortBy : initialUrl.sortBy);
  let density = $state<ShelfDensity>(loadDensity());
  let searchWrapEl = $state<HTMLDivElement | null>(null);
  let newCollectionOpen = $state(false);

  let failedCovers = $state<Set<string>>(new Set());
  let offlineCoverUrls = $state<Record<string, string>>({});
  let destroyed = false;
  const pendingCoverLoads = new Set<string>();
  const failedOfflineCovers = new Set<string>();

  let canCreate = $derived(!offline.isOffline);
  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));

  let filteredCollections = $derived(filterAndSortCollections(collectionsList, query, sortBy));
  let grouped = $derived(splitCollectionsBySharing(filteredCollections));
  let isFiltered = $derived(Boolean(query.trim()));
  let isShareableView = $derived(isFiltered || sortBy !== 'name');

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
    const path = formatListPath('/collections', { query, sortBy }, 'name');
    const payload = buildShelfSharePayload({ path, query, tabLabel: 'Collections' });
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
  let countLabel = $derived(
    loading && collectionsList.length === 0 && books.length === 0
      ? ''
      : formatEntityCountLine('collections', filteredCollections.length, collectionsList.length, isFiltered)
  );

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

  const urlSync = createRouteUrlSync({
    navPos: initialNavPos,
    getPath: () => formatListPath('/collections', { query, sortBy }, 'name'),
    onSynced: (path) => onUrlSynced?.(path),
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

  $effect(() => {
    if (!newCollectionOpen) return;
    return pushBackLayer(() => (newCollectionOpen = false));
  });

  $effect(() => {
    if (navPos == null) return;
    viewStateCache.set(navPos, {
      query,
      sortBy,
    } satisfies CollectionsListViewState);
  });

  onDestroy(() => {
    destroyed = true;
    clearCopiedTimer();
    urlSync.destroy();
    for (const url of Object.values(offlineCoverUrls)) {
      URL.revokeObjectURL(url);
    }
  });

  function ensureOfflineCover(slug: string) {
    if (
      destroyed ||
      offlineCoverUrls[slug] ||
      pendingCoverLoads.has(slug) ||
      failedOfflineCovers.has(slug)
    ) {
      return;
    }
    if (!offline.savedBooks[slug]) return;
    pendingCoverLoads.add(slug);
    offline
      .getCoverBlob(slug)
      .then((blob) => {
        pendingCoverLoads.delete(slug);
        if (destroyed) return;
        if (!blob) {
          failedOfflineCovers.add(slug);
          return;
        }
        offlineCoverUrls = { ...offlineCoverUrls, [slug]: URL.createObjectURL(blob) };
      })
      .catch(() => {
        pendingCoverLoads.delete(slug);
        failedOfflineCovers.add(slug);
      });
  }

  $effect(() => {
    if (!offline.isOffline && failedCovers.size === 0) return;
    for (const col of filteredCollections) {
      for (const slug of (col.sample_covers || []).slice(0, 2)) {
        if (!slug) continue;
        if ((offline.isOffline || failedCovers.has(slug)) && offline.savedBooks[slug]) {
          ensureOfflineCover(slug);
        }
      }
    }
  });

  function coverSrcForSlug(slug?: string): string | null {
    if (!slug) return null;
    if (offlineCoverUrls[slug]) return offlineCoverUrls[slug];
    if (offline.isOffline) return null;
    if (failedCovers.has(slug)) return null;
    const book = booksBySlug.get(slug);
    return bookCoverUrl(slug, book?.updated_at, book?.cover_path);
  }

  function markCoverFailed(slug?: string) {
    if (!slug) return;
    if (offline.savedBooks[slug] && !offlineCoverUrls[slug]) {
      ensureOfflineCover(slug);
    }
    if (!failedCovers.has(slug)) {
      const next = new Set(failedCovers);
      next.add(slug);
      failedCovers = next;
    }
  }

  export function resetCovers() {
    failedCovers = new Set();
  }
</script>

<div class="list-screen">
  <div class="list-controls">
    <div class="list-desktop-head">
      <h1 class="list-heading" tabindex="-1">Collections</h1>
      {#if countLabel}
        <span class="list-count">{countLabel}</span>
      {/if}
    </div>

    <div class={['list-search', { 'list-search-has-value': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label="Filter collections"
        hideLabel
        type="search"
        inputmode="search"
        enterkeyhint="search"
        leadingIcon="search"
        placeholder="Filter collections"
        bind:value={query}
      />
      {#if query}
        <span class="list-search-clear">
          <IconButton icon="x" label="Clear search" variant="ghost" onclick={() => (query = '')} />
        </span>
      {/if}
    </div>

    <div class="list-sort">
      <Field
        label="Sort collections"
        hideLabel
        as="select"
        options={COLLECTION_SORT_OPTIONS}
        bind:value={sortBy}
      />
    </div>

    {#if canCreate}
      <div class="list-desktop-action">
        <Button variant="secondary" icon="plus" onclick={() => (newCollectionOpen = true)}>
          New collection
        </Button>
      </div>
    {/if}
  </div>

  <div class="list-mobile-head">
    <div class="list-mobile-title-group">
      <h1 class="list-heading" tabindex="-1">Collections</h1>
      {#if countLabel}
        <span class="list-count">{countLabel}</span>
      {/if}
    </div>
    {#if canCreate}
      <Button variant="secondary" icon="plus" onclick={() => (newCollectionOpen = true)}>
        New collection
      </Button>
    {/if}
  </div>

  {#if isShareableView}
    <div class="list-share-row">
      <div class="list-share-action">
        <Button
          variant="ghost"
          icon={copied ? 'check' : shareIcon}
          onclick={() => void handleShareView()}
        >
          {copied ? 'Copied' : shareLabel}
        </Button>
      </div>
    </div>
  {/if}

  {#if loading && collectionsList.length === 0 && books.length === 0}
    <div
      class={['list-grid', { 'list-grid-comfortable': density === 'comfortable' }]}
      aria-busy="true"
      aria-label="Loading collections"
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
  {:else if filteredCollections.length === 0}
    <div class="empty-state">
      {#if isFiltered}
        <p class="empty-copy">No collections match “{query.trim()}”.</p>
        <Button variant="secondary" onclick={() => (query = '')}>Clear search</Button>
      {:else}
        <h2 class="empty-title">No collections yet</h2>
        <p class="empty-copy">
          Group books and entire series into universes (like Warhammer 40,000), catalogs, or personal reading lists.
        </p>
        {#if canCreate}
          <Button variant="primary" icon="plus" onclick={() => (newCollectionOpen = true)}>
            New collection
          </Button>
        {/if}
      {/if}
    </div>
  {:else}
    <div class="collection-groups">
      {#if grouped.shared.length > 0}
        <section class="collection-group" aria-label="Shared collections">
          <div class="group-head">
            <h2 class="group-heading">Shared collections</h2>
            <span class="group-count">{grouped.shared.length}</span>
          </div>
          <div class={['list-grid', { 'list-grid-comfortable': density === 'comfortable' }]}>
            {#each grouped.shared as col (col.slug)}
              {@const covers = col.sample_covers || []}
              <StackTile
                kind="collection"
                title={col.name}
                info={computeCollectionTileInfo(col)}
                {density}
                primaryCoverSrc={coverSrcForSlug(covers[0])}
                secondaryCoverSrc={coverSrcForSlug(covers[1])}
                href={`#/collections/${encodeURIComponent(col.slug)}`}
                onOpen={() => onOpenCollection?.(col.slug)}
                onPrimaryCoverError={() => markCoverFailed(covers[0])}
                onSecondaryCoverError={() => markCoverFailed(covers[1])}
              />
            {/each}
          </div>
        </section>
      {/if}

      {#if grouped.personal.length > 0}
        <section class="collection-group" aria-label="Personal collections">
          <div class="group-head">
            <h2 class="group-heading">Personal collections</h2>
            <span class="group-count">{grouped.personal.length}</span>
          </div>
          <div class={['list-grid', { 'list-grid-comfortable': density === 'comfortable' }]}>
            {#each grouped.personal as col (col.slug)}
              {@const covers = col.sample_covers || []}
              <StackTile
                kind="collection"
                title={col.name}
                info={computeCollectionTileInfo(col)}
                {density}
                primaryCoverSrc={coverSrcForSlug(covers[0])}
                secondaryCoverSrc={coverSrcForSlug(covers[1])}
                href={`#/collections/${encodeURIComponent(col.slug)}`}
                onOpen={() => onOpenCollection?.(col.slug)}
                onPrimaryCoverError={() => markCoverFailed(covers[0])}
                onSecondaryCoverError={() => markCoverFailed(covers[1])}
              />
            {/each}
          </div>
        </section>
      {/if}
    </div>
  {/if}
</div>

<NewCollectionDialog
  bind:open={newCollectionOpen}
  {isAdmin}
  onCreated={(created) => {
    onOrganizationChanged?.();
    onOpenCollection?.(created.slug);
  }}
  {onNotify}
/>

<style>
  .list-screen {
    display: flex;
    flex-direction: column;
    padding-bottom: var(--space-10);
  }

  .list-controls {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    padding: var(--space-3) 0;
  }

  .list-desktop-head {
    display: none;
    align-items: baseline;
    gap: var(--space-3);
    margin-right: auto;
  }

  .list-desktop-action {
    display: none;
    flex-shrink: 0;
  }

  .list-mobile-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2) var(--space-3);
    padding: var(--space-2) 0 var(--space-3);
  }

  .list-mobile-title-group {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0;
    min-width: 0;
  }

  .list-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .list-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .list-search {
    position: relative;
    flex: 1;
    min-width: 0;
  }

  .list-search-clear {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .list-search :global(.vv-control::-webkit-search-cancel-button),
  .list-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .list-search :global(.vv-control:focus-visible) {
    border-color: var(--color-line);
  }

  .list-search-has-value :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .list-sort {
    flex: 0 0 auto;
  }

  .list-share-row {
    display: flex;
    align-items: center;
    margin-bottom: var(--space-3);
  }

  .list-share-action {
    margin-left: calc(var(--space-3) * -1);
  }

  .collection-groups {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .collection-group {
    display: flex;
    flex-direction: column;
  }

  .collection-group + .collection-group {
    padding-top: var(--space-6);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .group-head {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
    margin-bottom: var(--space-3);
  }

  .group-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .group-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .list-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    column-gap: var(--space-3);
    row-gap: var(--space-5);
  }

  .list-grid-comfortable {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    column-gap: var(--space-4);
    row-gap: var(--space-6);
  }

  .skeleton-tile {
    display: flex;
    flex-direction: column;
  }

  .skeleton-meta {
    margin-top: var(--space-2);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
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

  @media (min-width: 640px) {
    .list-grid,
    .list-grid-comfortable {
      grid-template-columns: repeat(auto-fill, minmax(var(--cover-min-w), 1fr));
      column-gap: var(--space-5);
      row-gap: var(--space-7);
    }
  }

  @media (min-width: 960px) {
    .list-controls {
      padding: var(--space-6) 0 var(--space-4);
      gap: var(--space-3);
    }

    .list-desktop-head {
      display: inline-flex;
    }

    .list-desktop-action {
      display: inline-flex;
    }

    .list-mobile-head {
      display: none;
    }

    .list-search {
      flex: 0 1 var(--search-desktop-w);
    }

    .list-grid,
    .list-grid-comfortable {
      column-gap: var(--space-6);
      row-gap: var(--space-8);
    }
  }
</style>
