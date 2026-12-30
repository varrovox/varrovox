<script lang="ts">
  import { untrack } from 'svelte';
  import type { BookSummary, CollectionSummary } from '../../lib/api';
  import { covers } from '../../lib/covers.svelte';
  import { createEntityListController } from '../../lib/listScreen.svelte';
  import { offline } from '../../lib/offline.svelte';
  import {
    COLLECTION_SORT_OPTIONS,
    computeCollectionTileInfo,
    filterAndSortCollections,
    formatEntityCountLine,
    splitCollectionsBySharing,
    type CollectionSortKey,
  } from '../../lib/shelf';
  import { Button, Skeleton } from '../../lib/ui';
  import StackTile from '../../components/StackTile.svelte';
  import EntityListShell from './EntityListShell.svelte';
  import NewCollectionDialog from './NewCollectionDialog.svelte';

  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;
  const COLLECTION_SORT_VALUES = COLLECTION_SORT_OPTIONS.map((o) => o.value);

  interface Props {
    collectionsList: CollectionSummary[];
    books?: BookSummary[];
    loading?: boolean;
    authExpired?: boolean;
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
    authExpired = false,
    isAdmin = false,
    navPos,
    restoreViewState = false,
    initialQueryString = '',
    onUrlSynced,
    onOpenCollection,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  let shellRef = $state<EntityListShell | null>(null);
  let newCollectionOpen = $state(false);

  let canCreate = $derived(!offline.isOffline && !authExpired);
  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));

  const list = createEntityListController<CollectionSortKey>({
    basePath: '/collections',
    tabLabel: 'Collections',
    sortValues: COLLECTION_SORT_VALUES,
    defaultSort: 'name',
    getNavPos: () => navPos,
    restoreViewState: untrack(() => restoreViewState),
    initialQueryString: untrack(() => initialQueryString),
    onBlurSearch: () => shellRef?.blurSearch(),
    onUrlSynced: (path) => onUrlSynced?.(path),
    onNotify: (msg, isErr) => onNotify(msg, isErr),
  });

  let filteredCollections = $derived(filterAndSortCollections(collectionsList, list.query, list.sortBy));
  let grouped = $derived(splitCollectionsBySharing(filteredCollections));
  let countLabel = $derived(
    loading && collectionsList.length === 0 && books.length === 0
      ? ''
      : formatEntityCountLine(
          'collections',
          filteredCollections.length,
          collectionsList.length,
          list.isFiltered
        )
  );
</script>

<EntityListShell
  bind:this={shellRef}
  title="Collections"
  {countLabel}
  searchLabel="Filter collections"
  sortLabel="Sort collections"
  sortOptions={COLLECTION_SORT_OPTIONS}
  bind:query={list.query}
  bind:sortBy={list.sortBy}
  isShareableView={list.isShareableView}
  shareFeedback={list.shareFeedback}
  onShareView={() => void list.handleShareView()}
  actionLabel={canCreate ? 'New collection' : ''}
  onAction={() => (newCollectionOpen = true)}
>
  {#if loading && collectionsList.length === 0 && books.length === 0}
    <div
      class={['list-grid', { 'list-grid-comfortable': list.density === 'comfortable' }]}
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
      {#if authExpired}
        <h2 class="empty-title">Session expired</h2>
        <p class="empty-copy">
          Your sign-in session has expired. Reload to sign in again and access your library.
        </p>
        <Button variant="primary" onclick={() => window.location.reload()}>
          Reload to sign in
        </Button>
      {:else if list.isFiltered}
        <p class="empty-copy">No collections match “{list.query.trim()}”.</p>
        <Button variant="secondary" onclick={() => (list.query = '')}>Clear search</Button>
      {:else}
        <h2 class="empty-title">No collections yet</h2>
        <p class="empty-copy">
          Group books and entire series into universes, catalogs, or personal reading lists (like Classical History or Summer Reads).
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
          <div class={['list-grid', { 'list-grid-comfortable': list.density === 'comfortable' }]}>
            {#each grouped.shared as col (col.slug)}
              {@const sampleSlugs = col.sample_covers || []}
              <StackTile
                kind="collection"
                title={col.name}
                info={computeCollectionTileInfo(col)}
                density={list.density}
                primaryCoverSrc={covers.forSlug(sampleSlugs[0], booksBySlug)}
                secondaryCoverSrc={covers.forSlug(sampleSlugs[1], booksBySlug)}
                href={`#/collections/${encodeURIComponent(col.slug)}`}
                onOpen={() => onOpenCollection?.(col.slug)}
                onPrimaryCoverError={() => covers.markFailed(sampleSlugs[0])}
                onSecondaryCoverError={() => covers.markFailed(sampleSlugs[1])}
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
          <div class={['list-grid', { 'list-grid-comfortable': list.density === 'comfortable' }]}>
            {#each grouped.personal as col (col.slug)}
              {@const sampleSlugs = col.sample_covers || []}
              <StackTile
                kind="collection"
                title={col.name}
                info={computeCollectionTileInfo(col)}
                density={list.density}
                primaryCoverSrc={covers.forSlug(sampleSlugs[0], booksBySlug)}
                secondaryCoverSrc={covers.forSlug(sampleSlugs[1], booksBySlug)}
                href={`#/collections/${encodeURIComponent(col.slug)}`}
                onOpen={() => onOpenCollection?.(col.slug)}
                onPrimaryCoverError={() => covers.markFailed(sampleSlugs[0])}
                onSecondaryCoverError={() => covers.markFailed(sampleSlugs[1])}
              />
            {/each}
          </div>
        </section>
      {/if}
    </div>
  {/if}
</EntityListShell>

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
</style>
