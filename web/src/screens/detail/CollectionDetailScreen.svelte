<script lang="ts">
  import { onDestroy } from 'svelte';
  import {
    api,
    type BookSummary,
    type CollectionDetailResponse,
  } from '../../lib/api';
  import { createCopyFeedback } from '../../lib/clipboard.svelte';
  import { covers } from '../../lib/covers.svelte';
  import {
    collectHeroCoverSlugs,
    formatCollectionFacts,
    formatCollectionKind,
    seriesCoverSlugs,
  } from '../../lib/detail';
  import { createDetailLoader } from '../../lib/detailLoader.svelte';
  import { loadDensity, type ShelfDensity } from '../../lib/format';
  import { offline } from '../../lib/offline.svelte';
  import { buildEntitySharePayload } from '../../lib/share';
  import { computeBookTileStatus, computeSeriesTileInfo } from '../../lib/shelf';
  import { Button, StackCover } from '../../lib/ui';
  import BookTile from '../../components/BookTile.svelte';
  import EntityDetailShell from '../../shell/EntityDetailShell.svelte';
  import StackTile from '../../components/StackTile.svelte';

  interface Props {
    slug: string;
    books?: BookSummary[];
    navPos?: number;
    restoreViewState?: boolean;
    onBack: () => void;
    onOpenBook: (slug: string) => void;
    onOpenSeries: (slug: string) => void;
    onOpenManage: (slug: string) => void;
    onChromeChange?: (info: { canManage: boolean; canShare: boolean }) => void;
    onContentReady?: () => void;
    onNotify?: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    books = [],
    navPos,
    restoreViewState = false,
    onBack,
    onOpenBook,
    onOpenSeries,
    onOpenManage,
    onChromeChange,
    onContentReady,
    onNotify,
  }: Props = $props();

  type CollectionViewState = {
    descExpanded: boolean;
    descOverflows: boolean;
  };

  let density = $state<ShelfDensity>(loadDensity());
  let shellRef = $state<EntityDetailShell | null>(null);

  const shareFeedback = createCopyFeedback({
    onNotify: (msg, isErr) => onNotify?.(msg, isErr),
  });

  const loader = createDetailLoader<CollectionDetailResponse, CollectionViewState>({
    kind: 'collection',
    getSlug: () => slug,
    getNavPos: () => navPos,
    getRestoreViewState: () => restoreViewState,
    fetchDetail: async (reqSlug) => {
      const res = await api.getCollection(reqSlug);
      return {
        collection: res.collection,
        series: Array.isArray(res.series) ? res.series : [],
        books: Array.isArray(res.books) ? res.books : [],
      };
    },
    getEntitySlug: (d) => d.collection?.slug,
    getEntityName: (d) => d.collection?.name,
    defaultViewState: () => ({ descExpanded: false, descOverflows: false }),
    onResetForSlug: () => shareFeedback.reset(),
    onContentReady: () => onContentReady?.(),
    focusHeading: () => shellRef?.focusHeading(),
    focusRetry: () => shellRef?.focusRetry(),
  });

  let col = $derived(loader.detail?.collection ?? null);
  let memberSeries = $derived(loader.detail?.series ?? []);
  let standaloneBooks = $derived(loader.detail?.books ?? []);
  let kindLabel = $derived(formatCollectionKind(col?.kind));
  let factsLine = $derived(formatCollectionFacts(col));
  let descriptionText = $derived((col?.description || '').trim());
  let canEdit = $derived(Boolean(col?.can_edit && !offline.isOffline));
  let canShare = $derived(Boolean(col && col.is_shared));
  let isEmpty = $derived(memberSeries.length === 0 && standaloneBooks.length === 0);

  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of books) map.set(b.slug, b);
    for (const b of standaloneBooks) map.set(b.slug, b);
    return map;
  });

  let heroCovers = $derived(
    collectHeroCoverSlugs([
      col?.sample_covers,
      memberSeries.flatMap((s) => s.sample_covers || []),
      standaloneBooks.filter((b) => Boolean(b.cover_path)).map((b) => b.slug),
    ])
  );

  $effect(() => {
    onChromeChange?.({ canManage: canEdit, canShare });
  });

  $effect(() => {
    const slugs = [...heroCovers, ...standaloneBooks.map((b) => b.slug)];
    for (const s of memberSeries) {
      for (const c of (s.sample_covers || []).slice(0, 2)) {
        if (c) slugs.push(c);
      }
    }
    covers.ensureOffline(slugs);
  });

  onDestroy(() => {
    onChromeChange?.({ canManage: false, canShare: false });
  });

  export async function shareCurrent() {
    if (!col || !col.is_shared) return;
    const payload = buildEntitySharePayload('collections', { slug: col.slug || slug, name: col.name });
    await shareFeedback.share(payload);
  }

  export function containsBook(bookSlug: string): boolean {
    if (!bookSlug || !loader.detail) return false;
    if (loader.detail.books.some((b) => b.slug === bookSlug)) return true;
    if ((loader.detail.collection.member_book_slugs || []).includes(bookSlug)) return true;
    return loader.detail.series.some((s) => (s.member_book_slugs || []).includes(bookSlug));
  }

  export async function reload(opts: { userInitiated?: boolean; force?: boolean } = {}) {
    await loader.reload(opts);
  }
</script>

<EntityDetailShell
  bind:this={shellRef}
  icon="collections"
  loadingLabel="Loading collection"
  notFoundTitle="Collection not found"
  notFoundMessage="This collection doesn’t exist or is no longer in your library."
  errorTitle="Couldn’t load collection"
  errorFallbackMessage="Couldn’t load this collection."
  backLabel="Back to collections"
  heroAriaLabel="Collection overview"
  loading={loader.loading}
  retrying={loader.retrying}
  loadError={loader.loadError}
  hasEntity={Boolean(col)}
  {density}
  title={col?.name || ''}
  eyebrow={kindLabel}
  {factsLine}
  statusLine={col && !col.is_shared ? 'Personal' : ''}
  {canShare}
  shareIcon={shareFeedback.shareIcon}
  shareLabel={shareFeedback.shareLabel}
  copied={shareFeedback.copied}
  canManage={canEdit}
  manageIcon="pencil"
  manageLabel="Edit collection"
  description={descriptionText}
  descExpanded={loader.view.descExpanded}
  descInitialOverflows={loader.view.descOverflows}
  descResetKey={slug}
  hasCover
  {onBack}
  onRetry={() => void reload({ userInitiated: true })}
  onShare={() => void shareCurrent()}
  onManage={() => col && onOpenManage(col.slug)}
  onToggleDesc={(expanded) => loader.updateView({ descExpanded: expanded })}
  onDescOverflowChange={(overflows) => {
    if (loader.view.descOverflows !== overflows) {
      loader.updateView({ descOverflows: overflows });
    }
  }}
>
  {#snippet cover()}
    {#if col}
      {@const h0 = covers.forSlug(heroCovers[0], booksBySlug)}
      {@const h1 = covers.forSlug(heroCovers[1], booksBySlug)}
      <StackCover
        primarySrc={h0}
        secondarySrc={h1}
        title={col.name}
        kind="collection"
        loading="eager"
        onerrorPrimary={() => heroCovers[0] && covers.markFailed(heroCovers[0], h0)}
        onerrorSecondary={() => heroCovers[1] && covers.markFailed(heroCovers[1], h1)}
      />
    {/if}
  {/snippet}

  {#if isEmpty}
    <section class="detail-section" aria-label="Collection items">
      <div class="detail-empty">
        <p class="detail-empty-copy">Nothing here yet.</p>
        {#if canEdit && col}
          <Button variant="secondary" icon="pencil" onclick={() => onOpenManage(col.slug)}>
            Edit collection
          </Button>
        {/if}
      </div>
    </section>
  {:else}
    {#if memberSeries.length > 0}
      <section class="detail-section" aria-labelledby="collection-series-heading">
        <div class="detail-group-head">
          <h2 id="collection-series-heading" class="detail-group-heading">Series</h2>
          <span class="detail-group-count">{memberSeries.length}</span>
        </div>
        <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
          {#each memberSeries as s (s.slug)}
            {@const [c1, c2] = seriesCoverSlugs(s)}
            {@const c1Src = covers.forSlug(c1, booksBySlug)}
            {@const c2Src = covers.forSlug(c2, booksBySlug)}
            <StackTile
              kind="series"
              title={s.name}
              info={computeSeriesTileInfo(s)}
              {density}
              primaryCoverSrc={c1Src}
              secondaryCoverSrc={c2Src}
              href={`#/series/${encodeURIComponent(s.slug)}`}
              onOpen={() => onOpenSeries(s.slug)}
              onPrimaryCoverError={() => c1 && covers.markFailed(c1, c1Src)}
              onSecondaryCoverError={() => c2 && covers.markFailed(c2, c2Src)}
            />
          {/each}
        </div>
      </section>
    {/if}

    {#if standaloneBooks.length > 0}
      <section
        class={['detail-section', { 'detail-section-divider': memberSeries.length > 0 }]}
        aria-labelledby={memberSeries.length > 0 ? 'collection-books-heading' : undefined}
        aria-label={memberSeries.length > 0 ? undefined : 'Collection books'}
      >
        {#if memberSeries.length > 0}
          <div class="detail-group-head">
            <h2 id="collection-books-heading" class="detail-group-heading">Books</h2>
            <span class="detail-group-count">{standaloneBooks.length}</span>
          </div>
        {/if}
        <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
          {#each standaloneBooks as book (book.slug)}
            <BookTile
              {book}
              coverSrc={covers.forBook(book)}
              status={computeBookTileStatus(book, {
                activeDownload: offline.activeDownloads[book.slug],
                savedOffline: covers.isCompleteOffline(book.slug),
              })}
              {density}
              {onOpenBook}
              onCoverError={(s) => covers.markFailed(s, covers.forSlug(s, booksBySlug))}
            />
          {/each}
        </div>
      </section>
    {/if}
  {/if}
</EntityDetailShell>
