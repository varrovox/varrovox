<script lang="ts">
  import { onDestroy } from 'svelte';
  import {
    api,
    type AuthorDetailResponse,
    type BookSummary,
  } from '../../lib/api';
  import { createCopyFeedback } from '../../lib/clipboard.svelte';
  import { covers } from '../../lib/covers.svelte';
  import { formatAuthorFacts, groupAuthorBooks, seriesCoverSlugs } from '../../lib/detail';
  import { createDetailLoader } from '../../lib/detailLoader.svelte';
  import { loadDensity, type ShelfDensity } from '../../lib/format';
  import { offline } from '../../lib/offline.svelte';
  import { buildEntitySharePayload } from '../../lib/share';
  import { computeBookTileStatus, computeSeriesTileInfo } from '../../lib/shelf';
  import { Button, Tabs, type TabItem } from '../../lib/ui';
  import BookTile from '../../components/BookTile.svelte';
  import EntityDetailShell from '../../shell/EntityDetailShell.svelte';
  import StackTile from '../../components/StackTile.svelte';

  const VIEW_TABS: readonly TabItem[] = [
    { id: 'by-series', label: 'By series' },
    { id: 'all-books', label: 'All books' },
  ];

  interface Props {
    slug: string;
    books?: BookSummary[];
    isAdmin?: boolean;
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
    isAdmin = false,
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

  type AuthorViewState = {
    showFlatAll: boolean;
    bioExpanded: boolean;
    bioOverflows: boolean;
  };

  let density = $state<ShelfDensity>(loadDensity());
  let shellRef = $state<EntityDetailShell | null>(null);

  const shareFeedback = createCopyFeedback({
    onNotify: (msg, isErr) => onNotify?.(msg, isErr),
  });

  const loader = createDetailLoader<AuthorDetailResponse, AuthorViewState>({
    kind: 'author',
    getSlug: () => slug,
    getNavPos: () => navPos,
    getRestoreViewState: () => restoreViewState,
    fetchDetail: async (reqSlug) => {
      const res = await api.getAuthor(reqSlug);
      return {
        author: res.author,
        series: Array.isArray(res.series) ? res.series : [],
        standalone_books: Array.isArray(res.standalone_books) ? res.standalone_books : [],
        all_books: Array.isArray(res.all_books) ? res.all_books : [],
      };
    },
    getEntitySlug: (d) => d.author?.slug,
    getEntityName: (d) => d.author?.name,
    defaultViewState: () => ({ showFlatAll: false, bioExpanded: false, bioOverflows: false }),
    onResetForSlug: () => shareFeedback.reset(),
    onContentReady: () => onContentReady?.(),
    focusHeading: () => shellRef?.focusHeading(),
    focusRetry: () => shellRef?.focusRetry(),
  });

  let author = $derived(loader.detail?.author ?? null);
  let authorSeries = $derived(loader.detail?.series ?? []);
  let standaloneBooks = $derived(loader.detail?.standalone_books ?? []);
  let allBooks = $derived(loader.detail?.all_books ?? []);
  let grouping = $derived(
    groupAuthorBooks(authorSeries, standaloneBooks, allBooks, loader.view.showFlatAll)
  );
  let factsLine = $derived(formatAuthorFacts(author));
  let bioText = $derived((author?.bio || '').trim());
  let canManage = $derived(Boolean(author && isAdmin && !offline.isOffline));
  let canShare = $derived(Boolean(author));

  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of books) map.set(b.slug, b);
    for (const b of allBooks) map.set(b.slug, b);
    return map;
  });

  $effect(() => {
    onChromeChange?.({ canManage, canShare });
  });

  $effect(() => {
    const slugs = grouping.books.map((b) => b.slug);
    for (const s of grouping.series) {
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
    if (!author) return;
    const payload = buildEntitySharePayload('authors', { slug: author.slug || slug, name: author.name });
    await shareFeedback.share(payload);
  }

  export function containsBook(bookSlug: string): boolean {
    if (!bookSlug || !loader.detail) return false;
    if (loader.detail.all_books.some((b) => b.slug === bookSlug)) return true;
    return (loader.detail.author.member_book_slugs || []).includes(bookSlug);
  }

  export async function reload(opts: { userInitiated?: boolean; force?: boolean } = {}) {
    await loader.reload(opts);
  }
</script>

<EntityDetailShell
  bind:this={shellRef}
  icon="authors"
  loadingLabel="Loading author"
  notFoundTitle="Author not found"
  notFoundMessage="This author doesn’t exist or is no longer in your library."
  errorTitle="Couldn’t load author"
  errorFallbackMessage="Couldn’t load this author."
  backLabel="Back to authors"
  heroAriaLabel="Author overview"
  loading={loader.loading}
  retrying={loader.retrying}
  loadError={loader.loadError}
  hasEntity={Boolean(author)}
  {density}
  title={author?.name || ''}
  {factsLine}
  {canShare}
  shareIcon={shareFeedback.shareIcon}
  shareLabel={shareFeedback.shareLabel}
  copied={shareFeedback.copied}
  {canManage}
  manageIcon="pencil"
  manageLabel="Edit author"
  description={bioText}
  descExpanded={loader.view.bioExpanded}
  descInitialOverflows={loader.view.bioOverflows}
  descResetKey={slug}
  hasCover={false}
  {onBack}
  onRetry={() => void reload({ userInitiated: true })}
  onShare={() => void shareCurrent()}
  onManage={() => author && onOpenManage(author.slug)}
  onToggleDesc={(expanded) => loader.updateView({ bioExpanded: expanded })}
  onDescOverflowChange={(overflows) => {
    if (loader.view.bioOverflows !== overflows) {
      loader.updateView({ bioOverflows: overflows });
    }
  }}
>
  {#if authorSeries.length > 0}
    <div class="detail-tabs-wrap">
      <Tabs
        items={VIEW_TABS}
        value={loader.view.showFlatAll ? 'all-books' : 'by-series'}
        label="View author books"
        borderless
        onchange={(id) => loader.updateView({ showFlatAll: id === 'all-books' })}
      />
    </div>
  {/if}

  {#if grouping.mode === 'by-series'}
    <section class="detail-section" aria-labelledby="author-series-heading">
      <div class="detail-group-head">
        <h2 id="author-series-heading" class="detail-group-heading">Series</h2>
        <span class="detail-group-count">{grouping.series.length}</span>
      </div>
      <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
        {#each grouping.series as s (s.slug)}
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

    {#if grouping.books.length > 0}
      <section class="detail-section detail-section-divider" aria-labelledby="author-standalone-heading">
        <div class="detail-group-head">
          <h2 id="author-standalone-heading" class="detail-group-heading">Standalone books</h2>
          <span class="detail-group-count">{grouping.books.length}</span>
        </div>
        <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
          {#each grouping.books as book (book.slug)}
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
  {:else if grouping.books.length > 0}
    <section class="detail-section" aria-label="Author books">
      <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
        {#each grouping.books as book (book.slug)}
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
  {:else}
    <section class="detail-section" aria-label="Author books">
      <div class="detail-empty">
        <p class="detail-empty-copy">No books by this author yet.</p>
        {#if canManage && author}
          <Button variant="secondary" icon="pencil" onclick={() => onOpenManage(author.slug)}>
            Edit author
          </Button>
        {/if}
      </div>
    </section>
  {/if}
</EntityDetailShell>
