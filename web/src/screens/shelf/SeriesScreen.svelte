<script lang="ts">
  import { untrack } from 'svelte';
  import type { BookSummary, SeriesSummary } from '../../lib/api';
  import { covers } from '../../lib/covers.svelte';
  import {
    createEntityListController,
    type EntityListController,
  } from '../../lib/listScreen.svelte';
  import { offline } from '../../lib/offline.svelte';
  import {
    computeSeriesTileInfo,
    filterAndSortSeries,
    formatEntityCountLine,
    SERIES_SORT_OPTIONS,
    type SeriesSortKey,
  } from '../../lib/shelf';
  import { Button, Skeleton } from '../../lib/ui';
  import StackTile from '../../components/StackTile.svelte';
  import EntityListShell from './EntityListShell.svelte';
  import NewSeriesDialog from './NewSeriesDialog.svelte';

  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;
  const SERIES_SORT_VALUES = SERIES_SORT_OPTIONS.map((o) => o.value);

  interface Props {
    seriesList: SeriesSummary[];
    books?: BookSummary[];
    loading?: boolean;
    authExpired?: boolean;
    isAdmin?: boolean;
    navPos?: number;
    restoreViewState?: boolean;
    initialQueryString?: string;
    onUrlSynced?: (path: string) => void;
    onOpenSeries?: (slug: string) => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    seriesList,
    books = [],
    loading = false,
    authExpired = false,
    isAdmin = false,
    navPos,
    restoreViewState = false,
    initialQueryString = '',
    onUrlSynced,
    onOpenSeries,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  let shellRef = $state<EntityListShell | null>(null);
  let newSeriesOpen = $state(false);

  let canCreate = $derived(isAdmin && !offline.isOffline && !authExpired);
  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));

  const list: EntityListController<SeriesSortKey> = createEntityListController<SeriesSortKey>({
    basePath: '/series',
    tabLabel: 'Series',
    sortValues: SERIES_SORT_VALUES,
    defaultSort: 'recent',
    getNavPos: () => navPos,
    restoreViewState: untrack(() => restoreViewState),
    initialQueryString: untrack(() => initialQueryString),
    paginate: true,
    getTotalCount: () => filteredSeries.length,
    onBlurSearch: () => shellRef?.blurSearch(),
    onUrlSynced: (path) => onUrlSynced?.(path),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
  });

  let filteredSeries = $derived(filterAndSortSeries(seriesList, list.query, list.sortBy));
  let visibleSeries = $derived(
    filteredSeries.slice(0, list.pagination?.visibleCount ?? filteredSeries.length)
  );
  let countLabel = $derived(
    loading && seriesList.length === 0 && books.length === 0
      ? ''
      : formatEntityCountLine('series', filteredSeries.length, seriesList.length, list.isFiltered)
  );
</script>

<EntityListShell
  bind:this={shellRef}
  title="Series"
  {countLabel}
  searchLabel="Filter series"
  sortLabel="Sort series"
  sortOptions={SERIES_SORT_OPTIONS}
  bind:query={list.query}
  bind:sortBy={list.sortBy}
  isShareableView={list.isShareableView}
  shareFeedback={list.shareFeedback}
  onShareView={() => void list.handleShareView()}
  actionLabel={canCreate ? 'New series' : ''}
  onAction={() => (newSeriesOpen = true)}
  hasMore={Boolean(list.pagination?.hasMore)}
  loadMoreLabel={`Showing ${visibleSeries.length} of ${filteredSeries.length} series`}
  bind:loadMoreEl={list.pagination!.loadMoreEl}
  onLoadMore={() => list.pagination?.loadMore()}
>
  {#if loading && seriesList.length === 0 && books.length === 0}
    <div
      class={['list-grid', { 'list-grid-comfortable': list.density === 'comfortable' }]}
      aria-busy="true"
      aria-label="Loading series"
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
  {:else if filteredSeries.length === 0}
    <div class="empty-state">
      {#if authExpired}
        <h2 class="empty-title">Session expired</h2>
        <p class="empty-copy">
          Your sign-in session has expired. Reload to sign in again and access your library.
        </p>
        <Button variant="primary" onclick={() => window.location.reload()}>
          Reload to sign in
        </Button>
      {:else if list.isFiltered}
        <p class="empty-copy">No series match “{list.query.trim()}”.</p>
        <Button variant="secondary" onclick={() => (list.query = '')}>Clear search</Button>
      {:else}
        <h2 class="empty-title">No series yet</h2>
        <p class="empty-copy">
          Series are detected automatically from book tags and numbered folders, or you can create one manually.
        </p>
        {#if canCreate}
          <Button variant="primary" icon="plus" onclick={() => (newSeriesOpen = true)}>
            New series
          </Button>
        {/if}
      {/if}
    </div>
  {:else}
    <div class={['list-grid', { 'list-grid-comfortable': list.density === 'comfortable' }]}>
      {#each visibleSeries as s (s.slug)}
        {@const sampleSlugs = s.sample_covers || []}
        <StackTile
          kind="series"
          title={s.name}
          info={computeSeriesTileInfo(s)}
          density={list.density}
          primaryCoverSrc={covers.forSlug(sampleSlugs[0], booksBySlug)}
          secondaryCoverSrc={covers.forSlug(sampleSlugs[1], booksBySlug)}
          href={`#/series/${encodeURIComponent(s.slug)}`}
          onOpen={() => onOpenSeries?.(s.slug)}
          onPrimaryCoverError={() => covers.markFailed(sampleSlugs[0])}
          onSecondaryCoverError={() => covers.markFailed(sampleSlugs[1])}
        />
      {/each}
    </div>
  {/if}
</EntityListShell>

<NewSeriesDialog
  bind:open={newSeriesOpen}
  onCreated={(created) => {
    onOrganizationChanged?.();
    onOpenSeries?.(created.slug);
  }}
  {onNotify}
/>
