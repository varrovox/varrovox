<script lang="ts">
  import { onDestroy } from 'svelte';
  import { api, type BookSummary, type SeriesDetailResponse } from '../../lib/api';
  import { createCopyFeedback } from '../../lib/clipboard.svelte';
  import { covers } from '../../lib/covers.svelte';
  import {
    collectHeroCoverSlugs,
    computeSeriesNextUp,
    computeSeriesYearRange,
    formatAuthorLine,
    formatSequenceLabel,
    formatSeriesFacts,
    SERIES_BOOK_SORT_OPTIONS,
    sortSeriesBooks,
    type SeriesBookSortKey,
  } from '../../lib/detail';
  import { createDetailLoader } from '../../lib/detailLoader.svelte';
  import { displayBookTitle, loadDensity, type ShelfDensity } from '../../lib/format';
  import { offline } from '../../lib/offline.svelte';
  import { handleNavLink } from '../../lib/router';
  import { buildEntitySharePayload } from '../../lib/share';
  import { computeBookTileStatus } from '../../lib/shelf';
  import { Button, StackCover, Tabs, type TabItem } from '../../lib/ui';
  import BookTile from '../../components/BookTile.svelte';
  import EntityDetailShell from '../../shell/EntityDetailShell.svelte';

  const SORT_TABS: readonly TabItem[] = SERIES_BOOK_SORT_OPTIONS.map((opt) => ({
    id: opt.value,
    label: opt.label,
  }));

  interface Props {
    slug: string;
    books?: BookSummary[];
    isAdmin?: boolean;
    navPos?: number;
    restoreViewState?: boolean;
    onBack: () => void;
    onOpenBook: (slug: string) => void;
    onResumeBook: (slug: string) => void;
    onOpenCollection?: (slug: string) => void;
    onOpenManage: (slug: string) => void;
    onChromeChange?: (info: { canManage: boolean; canShare: boolean }) => void;
    onContentReady?: () => void;
    onNotify?: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    books = [],
    isAdmin = false,
    navPos,
    restoreViewState = false,
    onBack,
    onOpenBook,
    onResumeBook,
    onOpenCollection,
    onOpenManage,
    onChromeChange,
    onContentReady,
    onNotify,
  }: Props = $props();

  type SeriesViewState = {
    sortBy: SeriesBookSortKey;
    descExpanded: boolean;
    descOverflows: boolean;
  };

  let density = $state<ShelfDensity>(loadDensity());
  let shellRef = $state<EntityDetailShell | null>(null);

  const shareFeedback = createCopyFeedback({
    onNotify: (msg, isErr) => onNotify?.(msg, isErr),
  });

  const loader = createDetailLoader<SeriesDetailResponse, SeriesViewState>({
    kind: 'series',
    getSlug: () => slug,
    getNavPos: () => navPos,
    getRestoreViewState: () => restoreViewState,
    fetchDetail: async (reqSlug) => {
      const res = await api.getSeries(reqSlug);
      return {
        series: res.series,
        books: Array.isArray(res.books) ? res.books : [],
        collections: Array.isArray(res.collections) ? res.collections : [],
      };
    },
    getEntitySlug: (d) => d.series?.slug,
    getEntityName: (d) => d.series?.name,
    defaultViewState: () => ({ sortBy: 'sequence', descExpanded: false, descOverflows: false }),
    onResetForSlug: () => shareFeedback.reset(),
    onContentReady: () => onContentReady?.(),
    focusHeading: () => shellRef?.focusHeading(),
    focusRetry: () => shellRef?.focusRetry(),
  });

  let series = $derived(loader.detail?.series ?? null);
  let entries = $derived(loader.detail?.books ?? []);
  let collections = $derived(loader.detail?.collections ?? []);
  let sortedEntries = $derived(sortSeriesBooks(entries, loader.view.sortBy));
  let yearRange = $derived(computeSeriesYearRange(entries));
  let authorLine = $derived(formatAuthorLine(series?.authors));
  let factsLine = $derived(formatSeriesFacts(series, yearRange));
  let nextUpItem = $derived(computeSeriesNextUp(series, entries, displayBookTitle));
  let canManage = $derived(Boolean(series && isAdmin && !offline.isOffline));
  let canShare = $derived(Boolean(series));
  let descriptionText = $derived((series?.description || '').trim());
  let shelfTags = $derived((series?.tags || []).filter(Boolean));
  let hasContextRow = $derived(collections.length > 0 || shelfTags.length > 0);

  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of books) map.set(b.slug, b);
    for (const e of entries) {
      if (e.book?.slug) map.set(e.book.slug, e.book);
    }
    return map;
  });

  let heroCovers = $derived(
    collectHeroCoverSlugs([
      series?.sample_covers,
      entries.map((e) => (e.book?.cover_path ? e.book.slug : null)),
    ])
  );

  $effect(() => {
    onChromeChange?.({ canManage, canShare });
  });

  $effect(() => {
    covers.ensureOffline([
      ...heroCovers,
      ...sortedEntries.map((e) => e.book?.slug).filter((s): s is string => Boolean(s)),
    ]);
  });

  onDestroy(() => {
    onChromeChange?.({ canManage: false, canShare: false });
  });

  export async function shareCurrent() {
    if (!series) return;
    const payload = buildEntitySharePayload('series', { slug: series.slug || slug, name: series.name });
    await shareFeedback.share(payload);
  }

  export function containsBook(bookSlug: string): boolean {
    if (!bookSlug || !loader.detail) return false;
    if (loader.detail.books.some((e) => e.book?.slug === bookSlug)) return true;
    return (loader.detail.series.member_book_slugs || []).includes(bookSlug);
  }

  export async function reload(opts: { userInitiated?: boolean; force?: boolean } = {}) {
    await loader.reload(opts);
  }
</script>

<EntityDetailShell
  bind:this={shellRef}
  icon="series"
  loadingLabel="Loading series"
  notFoundTitle="Series not found"
  notFoundMessage="This series doesn’t exist or is no longer in your library."
  errorTitle="Couldn’t load series"
  errorFallbackMessage="Couldn’t load this series."
  backLabel="Back to series"
  heroAriaLabel="Series overview"
  loading={loader.loading}
  retrying={loader.retrying}
  loadError={loader.loadError}
  hasEntity={Boolean(series)}
  {density}
  title={series?.name || ''}
  subtitle={authorLine}
  {factsLine}
  {canShare}
  shareIcon={shareFeedback.shareIcon}
  shareLabel={shareFeedback.shareLabel}
  copied={shareFeedback.copied}
  {canManage}
  manageIcon="organize"
  manageLabel="Organize series"
  description={descriptionText}
  descExpanded={loader.view.descExpanded}
  descInitialOverflows={loader.view.descOverflows}
  descResetKey={slug}
  hasCover
  hasNextUpSlot={Boolean(nextUpItem)}
  {onBack}
  onRetry={() => void reload({ userInitiated: true })}
  onShare={() => void shareCurrent()}
  onManage={() => series && onOpenManage(series.slug)}
  onToggleDesc={(expanded) => loader.updateView({ descExpanded: expanded })}
  onDescOverflowChange={(overflows) => {
    if (loader.view.descOverflows !== overflows) {
      loader.updateView({ descOverflows: overflows });
    }
  }}
>
  {#snippet cover()}
    {#if series}
      {@const h0 = covers.forSlug(heroCovers[0], booksBySlug)}
      {@const h1 = covers.forSlug(heroCovers[1], booksBySlug)}
      <StackCover
        primarySrc={h0}
        secondarySrc={h1}
        title={series.name}
        kind="series"
        loading="eager"
        onerrorPrimary={() => heroCovers[0] && covers.markFailed(heroCovers[0], h0)}
        onerrorSecondary={() => heroCovers[1] && covers.markFailed(heroCovers[1], h1)}
      />
    {/if}
  {/snippet}

  {#snippet nextUp()}
    {#if nextUpItem}
      <Button variant="primary" icon="play" onclick={() => onResumeBook(nextUpItem.slug)}>
        {nextUpItem.buttonLabel}
      </Button>
      {#if nextUpItem.caption}
        <span class="detail-next-caption">{nextUpItem.caption}</span>
      {/if}
    {/if}
  {/snippet}

  {#snippet aboutExtra()}
    {#if hasContextRow}
      {#if collections.length > 0}
        <p class="detail-context-line">
          <span class="detail-context-label">Collections:</span>
          {#each collections as col, i (col.slug)}
            {#if i > 0}, {/if}
            {#if onOpenCollection && !offline.isOffline}
              <a
                href={`#/collections/${encodeURIComponent(col.slug)}`}
                class="inline-link inline-link-hit"
                onclick={(e) => handleNavLink(e, () => onOpenCollection?.(col.slug))}
              >
                {col.name}
              </a>
            {:else}
              <span>{col.name}</span>
            {/if}
          {/each}
        </p>
      {/if}

      {#if shelfTags.length > 0}
        <p class="detail-context-line">
          <span class="detail-context-label">Tags:</span>
          {shelfTags.join(', ')}
        </p>
      {/if}
    {/if}
  {/snippet}

  <section class="detail-section" aria-label="Series books">
    {#if entries.length === 0}
      <div class="detail-empty">
        <p class="detail-empty-copy">No books in this series yet.</p>
        {#if canManage && series}
          <Button variant="secondary" icon="organize" onclick={() => onOpenManage(series.slug)}>
            Organize series
          </Button>
        {/if}
      </div>
    {:else}
      {#if entries.length >= 2}
        <div class="detail-section-bar">
          <Tabs
            items={SORT_TABS}
            value={loader.view.sortBy}
            label="Sort series books"
            borderless
            onchange={(id) => loader.updateView({ sortBy: id as SeriesBookSortKey })}
          />
        </div>
      {/if}

      <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
        {#each sortedEntries as entry (entry.book.slug)}
          {@const book = entry.book}
          <BookTile
            {book}
            coverSrc={covers.forBook(book)}
            status={computeBookTileStatus(book, {
              activeDownload: offline.activeDownloads[book.slug],
              savedOffline: covers.isCompleteOffline(book.slug),
            })}
            {density}
            sequenceLabel={formatSequenceLabel(entry.sequence, entry.sequence_label)}
            seriesName={series?.name}
            {onOpenBook}
            onCoverError={(s) => covers.markFailed(s, covers.forSlug(s, booksBySlug))}
          />
        {/each}
      </div>
    {/if}
  </section>
</EntityDetailShell>

<style>
  .detail-next-caption {
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .detail-context-line {
    margin: 0;
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .detail-context-label {
    color: var(--color-ink-tertiary);
    margin-right: var(--space-1);
  }

  .inline-link {
    color: inherit;
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    transition: color var(--duration-press) var(--ease-out);
  }

  .inline-link-hit {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    min-width: var(--tap-min);
    padding: var(--space-3) var(--space-1);
    margin: calc(var(--space-3) * -1) calc(var(--space-1) * -1);
    vertical-align: middle;
    touch-action: manipulation;
  }

  .inline-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  @media (hover: hover) and (pointer: fine) {
    .inline-link:hover {
      color: var(--color-ink);
      text-decoration-color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .inline-link {
      transition-duration: 0.01ms;
    }
  }
</style>
