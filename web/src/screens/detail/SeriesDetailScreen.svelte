<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    bookCoverUrl,
    type BookSummary,
    type SeriesDetailResponse,
  } from '../../lib/api';
  import {
    classifyDetailError,
    computeSeriesNextUp,
    computeSeriesYearRange,
    formatAuthorLine,
    formatSequenceLabel,
    formatSeriesFacts,
    SERIES_BOOK_SORT_OPTIONS,
    sortSeriesBooks,
    type DetailLoadError,
    type SeriesBookSortKey,
  } from '../../lib/detail';
  import { detailResponseCache, viewStateCache } from '../../lib/navMemory';
  import { offline } from '../../lib/offline.svelte';
  import { getRouteSignals } from '../../lib/routeSignals';
  import {
    buildEntitySharePayload,
    preferNativeShare,
    shareActionIcon,
    shareActionLabel,
    shareLink,
  } from '../../lib/share';
  import {
    computeBookTileStatus,
    DENSITY_STORAGE,
    displayBookTitle,
    type ShelfDensity,
  } from '../../lib/shelf';
  import { Button, Skeleton, StackCover } from '../../lib/ui';
  import BookTile from '../shelf/BookTile.svelte';
  import { measureClamp } from './clamp';
  import DetailState from './DetailState.svelte';

  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;
  const COALESCE_WINDOW_MS = 10_000;

  function loadDensity(): ShelfDensity {
    try {
      const saved = localStorage.getItem(DENSITY_STORAGE);
      if (saved === 'comfortable' || saved === 'compact') return saved;
    } catch {}
    return 'compact';
  }

  function isBrowserOffline(): boolean {
    return typeof navigator !== 'undefined' && navigator.onLine === false;
  }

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

  interface SeriesViewState {
    sortBy: SeriesBookSortKey;
    descExpanded: boolean;
    descOverflows: boolean;
  }

  function cacheKeyFor(s: string): string {
    return `series:${s}`;
  }

  const initialSlug = untrack(() => slug);
  const initialNavPos = untrack(() => navPos);
  const initialCached = detailResponseCache.get(cacheKeyFor(initialSlug)) as
    | SeriesDetailResponse
    | undefined;
  const initialView =
    untrack(() => restoreViewState) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as SeriesViewState | undefined)
      : undefined;

  let detail = $state<SeriesDetailResponse | null>(initialCached ?? null);
  let loading = $state(!initialCached);
  let retrying = $state(false);
  let loadError = $state<DetailLoadError | null>(null);
  let sortBy = $state<SeriesBookSortKey>(initialView?.sortBy ?? 'sequence');
  let descExpanded = $state(initialView?.descExpanded ?? false);
  let descOverflows = $state(initialView?.descOverflows ?? false);
  let density = $state<ShelfDensity>(loadDensity());

  let headingEl = $state<HTMLHeadingElement | null>(null);
  let errorStateRef = $state<DetailState | null>(null);

  let failedCovers = $state<Set<string>>(new Set());
  let offlineCoverUrls = $state<Record<string, string>>({});
  const pendingCoverLoads = new Set<string>();
  const failedOfflineCovers = new Set<string>();

  let destroyed = false;
  let loadSeq = 0;
  let inFlightSlug: string | null = null;
  let inFlightStartedAt = 0;
  let queuedReload = false;
  let initializedSlug: string | null = null;
  let readySignaledForSlug = '';
  const routeSignals = getRouteSignals();

  $effect(() => {
    const name = detail?.series?.name?.trim();
    if (name && slug) {
      routeSignals?.reportTitle(`series:${slug}`, name);
    }
  });

  function persistViewState() {
    if (navPos == null) return;
    viewStateCache.set(navPos, {
      sortBy,
      descExpanded,
      descOverflows,
    } satisfies SeriesViewState);
  }

  function setSortBy(next: SeriesBookSortKey) {
    sortBy = next;
    persistViewState();
  }

  function toggleDescription() {
    descExpanded = !descExpanded;
    persistViewState();
  }

  function handleDescOverflowChange(next: boolean) {
    if (descOverflows !== next) {
      descOverflows = next;
      persistViewState();
    }
  }

  async function signalContentReady(reqSlug: string) {
    if (readySignaledForSlug === reqSlug) return;
    readySignaledForSlug = reqSlug;
    await tick();
    if (!destroyed && slug === reqSlug) {
      onContentReady?.();
    }
  }

  let series = $derived(detail?.series ?? null);
  let entries = $derived(detail?.books ?? []);
  let collections = $derived(detail?.collections ?? []);
  let sortedEntries = $derived(sortSeriesBooks(entries, sortBy));
  let yearRange = $derived(computeSeriesYearRange(entries));
  let authorLine = $derived(formatAuthorLine(series?.authors));
  let factsLine = $derived(formatSeriesFacts(series, yearRange));
  let nextUp = $derived(computeSeriesNextUp(series, entries, displayBookTitle));
  let canManage = $derived(Boolean(series && isAdmin && !offline.isOffline));
  let canShare = $derived(Boolean(series));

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

  export async function shareCurrent() {
    if (!series) return;
    const payload = buildEntitySharePayload('series', { slug: series.slug || slug, name: series.name });
    const res = await shareLink(payload, { preferNative: nativeShare });
    if (destroyed) return;
    if (res.outcome === 'copied') {
      copied = true;
      clearCopiedTimer();
      copiedTimer = setTimeout(() => {
        copiedTimer = null;
        copied = false;
      }, 2000);
      onNotify?.('Link copied');
    } else if (res.outcome === 'error') {
      onNotify?.(res.error || 'Could not copy link', true);
    }
  }

  let booksBySlug = $derived.by(() => {
    const map = new Map<string, BookSummary>();
    for (const b of books) map.set(b.slug, b);
    for (const e of entries) {
      if (e.book?.slug) map.set(e.book.slug, e.book);
    }
    return map;
  });

  let heroCovers = $derived.by(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const c of series?.sample_covers || []) {
      if (c && !seen.has(c)) {
        seen.add(c);
        out.push(c);
        if (out.length >= 2) return out;
      }
    }
    for (const e of entries) {
      const b = e.book;
      if (b?.slug && b.cover_path && !seen.has(b.slug)) {
        seen.add(b.slug);
        out.push(b.slug);
        if (out.length >= 2) return out;
      }
    }
    return out;
  });

  let descriptionText = $derived((series?.description || '').trim());
  let shelfTags = $derived((series?.tags || []).filter(Boolean));
  let hasContextRow = $derived(collections.length > 0 || shelfTags.length > 0);

  $effect(() => {
    onChromeChange?.({ canManage, canShare });
  });

  function ensureOfflineCover(bookSlug: string) {
    if (
      destroyed ||
      offlineCoverUrls[bookSlug] ||
      pendingCoverLoads.has(bookSlug) ||
      failedOfflineCovers.has(bookSlug)
    ) {
      return;
    }
    if (!offline.savedBooks[bookSlug]) return;
    pendingCoverLoads.add(bookSlug);
    offline
      .getCoverBlob(bookSlug)
      .then((blob) => {
        pendingCoverLoads.delete(bookSlug);
        if (destroyed) return;
        if (!blob) {
          failedOfflineCovers.add(bookSlug);
          return;
        }
        offlineCoverUrls = { ...offlineCoverUrls, [bookSlug]: URL.createObjectURL(blob) };
      })
      .catch(() => {
        pendingCoverLoads.delete(bookSlug);
        failedOfflineCovers.add(bookSlug);
      });
  }

  $effect(() => {
    if (!offline.isOffline && failedCovers.size === 0) return;
    for (const cSlug of heroCovers) {
      if ((offline.isOffline || failedCovers.has(cSlug)) && offline.savedBooks[cSlug]) {
        ensureOfflineCover(cSlug);
      }
    }
    for (const e of sortedEntries) {
      const bSlug = e.book?.slug;
      if (bSlug && (offline.isOffline || failedCovers.has(bSlug)) && offline.savedBooks[bSlug]) {
        ensureOfflineCover(bSlug);
      }
    }
  });

  function coverSrcForBook(book: BookSummary): string | null {
    if (offlineCoverUrls[book.slug]) return offlineCoverUrls[book.slug];
    if (offline.isOffline) return null;
    if (!book.cover_path || failedCovers.has(book.slug)) return null;
    return bookCoverUrl(book.slug, book.updated_at, book.cover_path);
  }

  function coverSrcForSlug(bookSlug?: string): string | null {
    if (!bookSlug) return null;
    const b = booksBySlug.get(bookSlug);
    if (b) return coverSrcForBook(b);
    if (offlineCoverUrls[bookSlug]) return offlineCoverUrls[bookSlug];
    if (offline.isOffline || failedCovers.has(bookSlug)) return null;
    return bookCoverUrl(bookSlug);
  }

  function markCoverFailed(bookSlug?: string) {
    if (!bookSlug) return;
    if (offline.savedBooks[bookSlug] && !offlineCoverUrls[bookSlug]) {
      ensureOfflineCover(bookSlug);
    }
    if (!failedCovers.has(bookSlug)) {
      const next = new Set(failedCovers);
      next.add(bookSlug);
      failedCovers = next;
    }
  }

  function handleNavLink(e: MouseEvent, fn?: () => void) {
    if (!fn || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    fn();
  }

  export function containsBook(bookSlug: string): boolean {
    if (!bookSlug || !detail) return false;
    if (detail.books.some((e) => e.book?.slug === bookSlug)) return true;
    return (detail.series.member_book_slugs || []).includes(bookSlug);
  }

  export async function reload(opts: { userInitiated?: boolean; force?: boolean } = {}) {
    const reqSlug = slug;
    const userInitiated = Boolean(opts.userInitiated);
    const force = Boolean(opts.force) || userInitiated;

    const inFlightAgeMs = inFlightSlug === reqSlug ? Date.now() - inFlightStartedAt : Infinity;
    if (!force && inFlightSlug === reqSlug && inFlightAgeMs < COALESCE_WINDOW_MS) {
      queuedReload = true;
      return;
    }

    const seq = ++loadSeq;
    queuedReload = false;
    const hasLoadedCurrent = detail?.series?.slug === reqSlug;
    const wasShowingError = Boolean(loadError && !hasLoadedCurrent);

    if (userInitiated) {
      failedCovers = new Set();
    }

    if (!userInitiated && isBrowserOffline()) {
      inFlightSlug = null;
      inFlightStartedAt = 0;
      if (!hasLoadedCurrent) {
        detail = null;
        loadError = classifyDetailError(null, 'series', true);
      }
      loading = false;
      retrying = false;
      return;
    }

    inFlightSlug = reqSlug;
    inFlightStartedAt = Date.now();
    if (wasShowingError) {
      if (userInitiated) {
        retrying = true;
      }
    } else if (!hasLoadedCurrent) {
      loading = true;
      loadError = null;
    }

    try {
      const res = await api.getSeries(reqSlug);
      if (destroyed || seq !== loadSeq || slug !== reqSlug) return;
      offline.setServerReachable(true);
      const normalized: SeriesDetailResponse = {
        series: res.series,
        books: Array.isArray(res.books) ? res.books : [],
        collections: Array.isArray(res.collections) ? res.collections : [],
      };
      detail = normalized;
      detailResponseCache.set(cacheKeyFor(reqSlug), normalized);
      loadError = null;
      loading = false;
      retrying = false;
      void signalContentReady(reqSlug);
      if (wasShowingError && userInitiated) {
        await tick();
        if (!destroyed && slug === reqSlug) {
          headingEl?.focus({ preventScroll: true });
        }
      }
    } catch (err: unknown) {
      if (destroyed || seq !== loadSeq || slug !== reqSlug) return;
      const classified = classifyDetailError(err, 'series', isBrowserOffline());
      if (classified.replaceLoaded) {
        detailResponseCache.delete(cacheKeyFor(reqSlug));
        detail = null;
        loadError = classified;
      } else if (!hasLoadedCurrent) {
        detail = null;
        loadError = classified;
      }
      loading = false;
      retrying = false;
      if (wasShowingError && userInitiated && loadError?.kind === 'error') {
        await tick();
        if (!destroyed && slug === reqSlug && document.activeElement === document.body) {
          errorStateRef?.focusRetry();
        }
      }
    } finally {
      if (seq === loadSeq) {
        if (inFlightSlug === reqSlug) {
          inFlightSlug = null;
          inFlightStartedAt = 0;
        }
        if (!destroyed && slug === reqSlug && queuedReload) {
          queuedReload = false;
          void reload();
        }
      }
    }
  }

  $effect(() => {
    const currentSlug = slug;
    untrack(() => {
      const isInitialMount = initializedSlug === null && currentSlug === initialSlug;
      initializedSlug = currentSlug;
      if (!isInitialMount) {
        inFlightSlug = null;
        inFlightStartedAt = 0;
        queuedReload = false;
        readySignaledForSlug = '';
        const cached = detailResponseCache.get(cacheKeyFor(currentSlug)) as
          | SeriesDetailResponse
          | undefined;
        const savedView =
          restoreViewState && navPos != null
            ? (viewStateCache.get(navPos) as SeriesViewState | undefined)
            : undefined;
        detail = cached ?? null;
        loading = !cached;
        retrying = false;
        loadError = null;
        sortBy = savedView?.sortBy ?? 'sequence';
        descExpanded = savedView?.descExpanded ?? false;
        descOverflows = savedView?.descOverflows ?? false;
        failedCovers = new Set();
        copied = false;
        clearCopiedTimer();
      }
      if (detail?.series?.slug === currentSlug) {
        void signalContentReady(currentSlug);
      }
      reload();
    });
  });

  onDestroy(() => {
    destroyed = true;
    clearCopiedTimer();
    loadSeq++;
    inFlightSlug = null;
    queuedReload = false;
    onChromeChange?.({ canManage: false, canShare: false });
    for (const url of Object.values(offlineCoverUrls)) {
      URL.revokeObjectURL(url);
    }
  });
</script>

{#if loading && !series && !loadError}
  <div class="detail-page" role="status" aria-busy="true">
    <span class="sr-only">Loading series</span>
    <section class="detail-hero">
      <div class="detail-hero-grid">
        <div class="detail-cover-slot">
          <Skeleton variant="cover" />
        </div>
        <div class="detail-hero-skeleton">
          <Skeleton variant="line" width="full" size="md" />
          <Skeleton variant="line" width="title" size="sm" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      </div>
    </section>

    <section class="detail-section">
      <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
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
    </section>
  </div>
{:else if loadError?.kind === 'not-found'}
  <DetailState
    icon="series"
    title="Series not found"
    message="This series doesn’t exist or is no longer in your library."
    backLabel="Back to series"
    {onBack}
  />
{:else if loadError || !series}
  <DetailState
    bind:this={errorStateRef}
    role="alert"
    icon={isBrowserOffline() ? 'wifi-off' : 'series'}
    title="Couldn’t load series"
    message={loadError?.message || 'Couldn’t load this series.'}
    backLabel="Back to series"
    {retrying}
    {onBack}
    onRetry={() => void reload({ userInitiated: true })}
  />
{:else}
  <div class="detail-page">
    <section class="detail-hero" aria-label="Series overview">
      <div class="detail-hero-grid">
        <div class="detail-cover-slot">
          <StackCover
            primarySrc={coverSrcForSlug(heroCovers[0])}
            secondarySrc={coverSrcForSlug(heroCovers[1])}
            title={series.name}
            kind="series"
            loading="eager"
            onerrorPrimary={() => markCoverFailed(heroCovers[0])}
            onerrorSecondary={() => markCoverFailed(heroCovers[1])}
          />
        </div>

        <div class="detail-hero-info">
          <div class="detail-title-row">
            <h1 bind:this={headingEl} tabindex="-1" class="detail-title">{series.name}</h1>
            {#if canShare || canManage}
              <div class="detail-desktop-action">
                {#if canShare}
                  <Button
                    variant="ghost"
                    icon={copied ? 'check' : shareIcon}
                    onclick={() => void shareCurrent()}
                  >
                    {copied ? 'Copied' : shareLabel}
                  </Button>
                {/if}
                {#if canManage}
                  <Button variant="ghost" icon="organize" onclick={() => onOpenManage(series.slug)}>
                    Organize series
                  </Button>
                {/if}
              </div>
            {/if}
          </div>

          {#if authorLine}
            <p class="detail-author">{authorLine}</p>
          {/if}

          {#if factsLine}
            <p class="detail-facts">{factsLine}</p>
          {/if}
        </div>

        {#if nextUp}
          <div class="detail-next-up">
            <Button variant="primary" icon="play" onclick={() => onResumeBook(nextUp.slug)}>
              {nextUp.buttonLabel}
            </Button>
            {#if nextUp.caption}
              <span class="detail-next-caption">{nextUp.caption}</span>
            {/if}
          </div>
        {/if}

        {#if descriptionText || hasContextRow}
          <div class="detail-about">
            {#if descriptionText}
              <p
                class={['detail-desc', { 'detail-desc-clamped': !descExpanded }]}
                use:measureClamp={{
                  text: descriptionText,
                  expanded: descExpanded,
                  onChange: handleDescOverflowChange,
                }}
              >
                {descriptionText}
              </p>
              {#if descOverflows || descExpanded}
                <button
                  type="button"
                  class="detail-desc-toggle"
                  aria-expanded={descExpanded}
                  onclick={toggleDescription}
                >
                  {descExpanded ? 'Show less' : 'Read more'}
                </button>
              {/if}
            {/if}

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
          </div>
        {/if}
      </div>
    </section>

    <section class="detail-section" aria-label="Series books">
      {#if entries.length === 0}
        <div class="detail-empty">
          <p class="detail-empty-copy">No books in this series yet.</p>
          {#if canManage}
            <Button variant="secondary" icon="organize" onclick={() => onOpenManage(series.slug)}>
              Organize series
            </Button>
          {/if}
        </div>
      {:else}
        {#if entries.length >= 2}
          <div class="detail-section-bar">
            <div class="detail-tabs" role="group" aria-label="Sort series books">
              {#each SERIES_BOOK_SORT_OPTIONS as opt (opt.value)}
                {@const active = sortBy === opt.value}
                <button
                  type="button"
                  class={['detail-tab', { 'is-active': active }]}
                  aria-pressed={active}
                  onclick={() => setSortBy(opt.value)}
                >
                  {opt.label}
                </button>
              {/each}
            </div>
          </div>
        {/if}

        <div class={['detail-grid', { 'detail-grid-comfortable': density === 'comfortable' }]}>
          {#each sortedEntries as entry (entry.book.slug)}
            {@const book = entry.book}
            <BookTile
              {book}
              coverSrc={coverSrcForBook(book)}
              status={computeBookTileStatus(book, {
                activeDownload: offline.activeDownloads[book.slug],
                savedOffline: Boolean(offline.savedBooks[book.slug]),
              })}
              {density}
              sequenceLabel={formatSequenceLabel(entry.sequence, entry.sequence_label)}
              seriesName={series.name}
              {onOpenBook}
              onCoverError={markCoverFailed}
            />
          {/each}
        </div>
      {/if}
    </section>
  </div>
{/if}

<style>
  .sr-only {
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

  .detail-page {
    padding-top: var(--space-4);
    padding-bottom: var(--space-10);
  }

  .detail-hero {
    padding-bottom: var(--space-5);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .detail-hero-grid {
    display: grid;
    grid-template-columns: var(--cover-hero-sm) minmax(0, 1fr);
    column-gap: var(--space-4);
    align-items: start;
  }

  .detail-cover-slot {
    grid-column: 1;
    grid-row: 1;
    width: 100%;
  }

  .detail-hero-skeleton {
    grid-column: 2;
    grid-row: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-top: var(--space-1);
  }

  .detail-hero-info {
    grid-column: 2;
    grid-row: 1;
    min-width: 0;
  }

  .detail-title-row {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-4);
  }

  .detail-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
    text-wrap: balance;
    overflow-wrap: anywhere;
    min-width: 0;
  }

  .detail-title:focus {
    outline: none;
  }

  .detail-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .detail-desktop-action {
    display: none;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
  }

  .detail-author {
    margin: var(--space-2) 0 0;
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .detail-facts {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .detail-next-up {
    grid-column: 1 / -1;
    grid-row: 2;
    margin-top: var(--space-4);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2) var(--space-3);
  }

  .detail-next-caption {
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .detail-about {
    grid-column: 1 / -1;
    grid-row: 3;
    margin-top: var(--space-4);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    max-width: var(--prose-max);
  }

  .detail-desc {
    margin: 0;
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .detail-desc-clamped {
    display: -webkit-box;
    line-clamp: 3;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .detail-desc-toggle {
    align-self: flex-start;
    min-height: var(--tap-min);
    padding: 0;
    margin: calc(var(--space-2) * -1) 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    cursor: pointer;
    touch-action: manipulation;
  }

  .detail-desc-toggle:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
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

  .detail-section {
    padding-top: var(--space-4);
  }

  .detail-section-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    margin-bottom: var(--space-3);
  }

  .detail-tabs {
    display: flex;
    flex-wrap: wrap;
    align-items: stretch;
    gap: 0 var(--space-4);
  }

  .detail-tab {
    position: relative;
    appearance: none;
    background: transparent;
    border: 0;
    padding: 0;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .detail-tab.is-active {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  .detail-tab.is-active::after {
    content: '';
    position: absolute;
    left: 0;
    right: 0;
    bottom: var(--space-1);
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .detail-tab:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .detail-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    column-gap: var(--space-3);
    row-gap: var(--space-5);
  }

  .detail-grid-comfortable {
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

  .detail-empty {
    padding: var(--space-6) 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .detail-empty-copy {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  @media (min-width: 640px) {
    .detail-hero-grid {
      grid-template-columns: var(--cover-min-w) minmax(0, 1fr);
      grid-template-rows: auto auto 1fr;
      column-gap: var(--space-6);
    }

    .detail-cover-slot {
      grid-row: 1 / span 3;
    }

    .detail-next-up,
    .detail-about {
      grid-column: 2;
    }

    .detail-grid,
    .detail-grid-comfortable {
      grid-template-columns: repeat(auto-fill, minmax(var(--cover-min-w), 1fr));
      column-gap: var(--space-5);
      row-gap: var(--space-7);
    }
  }

  @media (min-width: 960px) {
    .detail-page {
      padding-top: var(--space-8);
    }

    .detail-hero {
      padding-bottom: var(--space-6);
    }

    .detail-title {
      font-size: var(--text-xl);
    }

    .detail-author {
      font-size: var(--text-base);
    }

    .detail-desktop-action {
      display: inline-flex;
    }

    .detail-section {
      padding-top: var(--space-6);
    }

    .detail-grid,
    .detail-grid-comfortable {
      column-gap: var(--space-6);
      row-gap: var(--space-8);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .inline-link:hover,
    .detail-desc-toggle:hover,
    .detail-tab:hover {
      color: var(--color-ink);
    }

    .inline-link:hover,
    .detail-desc-toggle:hover {
      text-decoration-color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .inline-link,
    .detail-tab {
      transition-duration: 0.01ms;
    }
  }
</style>
