<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    bookCoverUrl,
    type AuthorDetailResponse,
    type BookSummary,
    type SeriesSummary,
  } from '../../lib/api';
  import {
    classifyDetailError,
    formatAuthorFacts,
    groupAuthorBooks,
    type DetailLoadError,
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
    computeSeriesTileInfo,
    DENSITY_STORAGE,
    type ShelfDensity,
  } from '../../lib/shelf';
  import { Button, Skeleton } from '../../lib/ui';
  import BookTile from '../shelf/BookTile.svelte';
  import StackTile from '../shelf/StackTile.svelte';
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

  interface AuthorViewState {
    showFlatAll: boolean;
    bioExpanded: boolean;
    bioOverflows: boolean;
  }

  function cacheKeyFor(s: string): string {
    return `author:${s}`;
  }

  const initialSlug = untrack(() => slug);
  const initialNavPos = untrack(() => navPos);
  const initialCached = detailResponseCache.get(cacheKeyFor(initialSlug)) as
    | AuthorDetailResponse
    | undefined;
  const initialView =
    untrack(() => restoreViewState) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as AuthorViewState | undefined)
      : undefined;

  let detail = $state<AuthorDetailResponse | null>(initialCached ?? null);
  let loading = $state(!initialCached);
  let retrying = $state(false);
  let loadError = $state<DetailLoadError | null>(null);
  let showFlatAll = $state(initialView?.showFlatAll ?? false);
  let bioExpanded = $state(initialView?.bioExpanded ?? false);
  let bioOverflows = $state(initialView?.bioOverflows ?? false);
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

  function persistViewState() {
    if (navPos == null) return;
    viewStateCache.set(navPos, {
      showFlatAll,
      bioExpanded,
      bioOverflows,
    } satisfies AuthorViewState);
  }

  function setShowFlatAll(next: boolean) {
    showFlatAll = next;
    persistViewState();
  }

  function toggleBio() {
    bioExpanded = !bioExpanded;
    persistViewState();
  }

  function handleBioOverflowChange(next: boolean) {
    if (bioOverflows !== next) {
      bioOverflows = next;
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

  let author = $derived(detail?.author ?? null);
  let authorSeries = $derived(detail?.series ?? []);
  let standaloneBooks = $derived(detail?.standalone_books ?? []);
  const routeSignals = getRouteSignals();

  $effect(() => {
    const name = author?.name?.trim();
    if (name && slug) {
      routeSignals?.reportTitle(`author:${slug}`, name);
    }
  });
  let allBooks = $derived(detail?.all_books ?? []);
  let grouping = $derived(groupAuthorBooks(authorSeries, standaloneBooks, allBooks, showFlatAll));
  let factsLine = $derived(formatAuthorFacts(author));
  let bioText = $derived((author?.bio || '').trim());
  let canManage = $derived(Boolean(author && isAdmin && !offline.isOffline));
  let canShare = $derived(Boolean(author));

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
    if (!author) return;
    const payload = buildEntitySharePayload('authors', { slug: author.slug || slug, name: author.name });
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
    for (const b of allBooks) map.set(b.slug, b);
    return map;
  });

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
    for (const s of grouping.series) {
      for (const cSlug of (s.sample_covers || []).slice(0, 2)) {
        if (cSlug && (offline.isOffline || failedCovers.has(cSlug)) && offline.savedBooks[cSlug]) {
          ensureOfflineCover(cSlug);
        }
      }
    }
    for (const b of grouping.books) {
      if ((offline.isOffline || failedCovers.has(b.slug)) && offline.savedBooks[b.slug]) {
        ensureOfflineCover(b.slug);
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

  function seriesCoverSlugs(s: SeriesSummary): [string | undefined, string | undefined] {
    const covers = (s.sample_covers || []).filter(Boolean);
    return [covers[0], covers[1]];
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

  export function containsBook(bookSlug: string): boolean {
    if (!bookSlug || !detail) return false;
    if (detail.all_books.some((b) => b.slug === bookSlug)) return true;
    return (detail.author.member_book_slugs || []).includes(bookSlug);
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
    const hasLoadedCurrent = detail?.author?.slug === reqSlug;
    const wasShowingError = Boolean(loadError && !hasLoadedCurrent);

    if (userInitiated) {
      failedCovers = new Set();
    }

    if (!userInitiated && isBrowserOffline()) {
      inFlightSlug = null;
      inFlightStartedAt = 0;
      if (!hasLoadedCurrent) {
        detail = null;
        loadError = classifyDetailError(null, 'author', true);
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
      const res = await api.getAuthor(reqSlug);
      if (destroyed || seq !== loadSeq || slug !== reqSlug) return;
      offline.setServerReachable(true);
      const normalized: AuthorDetailResponse = {
        author: res.author,
        series: Array.isArray(res.series) ? res.series : [],
        standalone_books: Array.isArray(res.standalone_books) ? res.standalone_books : [],
        all_books: Array.isArray(res.all_books) ? res.all_books : [],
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
      const classified = classifyDetailError(err, 'author', isBrowserOffline());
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
          | AuthorDetailResponse
          | undefined;
        const savedView =
          restoreViewState && navPos != null
            ? (viewStateCache.get(navPos) as AuthorViewState | undefined)
            : undefined;
        detail = cached ?? null;
        loading = !cached;
        retrying = false;
        loadError = null;
        showFlatAll = savedView?.showFlatAll ?? false;
        bioExpanded = savedView?.bioExpanded ?? false;
        bioOverflows = savedView?.bioOverflows ?? false;
        failedCovers = new Set();
        copied = false;
        clearCopiedTimer();
      }
      if (detail?.author?.slug === currentSlug) {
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

{#if loading && !author && !loadError}
  <div class="detail-page" role="status" aria-busy="true">
    <span class="sr-only">Loading author</span>
    <section class="detail-hero">
      <div class="detail-hero-skeleton">
        <Skeleton variant="line" width="title" size="md" />
        <Skeleton variant="line" width="short" size="sm" />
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
    icon="authors"
    title="Author not found"
    message="This author doesn’t exist or is no longer in your library."
    backLabel="Back to authors"
    {onBack}
  />
{:else if loadError || !author}
  <DetailState
    bind:this={errorStateRef}
    role="alert"
    icon={isBrowserOffline() ? 'wifi-off' : 'authors'}
    title="Couldn’t load author"
    message={loadError?.message || 'Couldn’t load this author.'}
    backLabel="Back to authors"
    {retrying}
    {onBack}
    onRetry={() => void reload({ userInitiated: true })}
  />
{:else}
  <div class="detail-page">
    <section class="detail-hero" aria-label="Author overview">
      <div class="detail-title-row">
        <h1 bind:this={headingEl} tabindex="-1" class="detail-title">{author.name}</h1>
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
              <Button variant="ghost" icon="pencil" onclick={() => onOpenManage(author.slug)}>
                Edit author
              </Button>
            {/if}
          </div>
        {/if}
      </div>

      {#if factsLine}
        <p class="detail-facts">{factsLine}</p>
      {/if}

      {#if bioText}
        <div class="detail-about">
          <p
            class={['detail-desc', { 'detail-desc-clamped': !bioExpanded }]}
            use:measureClamp={{
              text: bioText,
              expanded: bioExpanded,
              onChange: handleBioOverflowChange,
            }}
          >
            {bioText}
          </p>
          {#if bioOverflows || bioExpanded}
            <button
              type="button"
              class="detail-desc-toggle"
              aria-expanded={bioExpanded}
              onclick={toggleBio}
            >
              {bioExpanded ? 'Show less' : 'Read more'}
            </button>
          {/if}
        </div>
      {/if}
    </section>

    {#if authorSeries.length > 0}
      <div class="detail-tabs-wrap">
        <div class="detail-tabs" role="group" aria-label="View author books">
          <button
            type="button"
            class={['detail-tab', { 'is-active': !showFlatAll }]}
            aria-pressed={!showFlatAll}
            onclick={() => setShowFlatAll(false)}
          >
            By series
          </button>
          <button
            type="button"
            class={['detail-tab', { 'is-active': showFlatAll }]}
            aria-pressed={showFlatAll}
            onclick={() => setShowFlatAll(true)}
          >
            All books
          </button>
        </div>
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
            <StackTile
              kind="series"
              title={s.name}
              info={computeSeriesTileInfo(s)}
              {density}
              primaryCoverSrc={coverSrcForSlug(c1)}
              secondaryCoverSrc={coverSrcForSlug(c2)}
              href={`#/series/${encodeURIComponent(s.slug)}`}
              onOpen={() => onOpenSeries(s.slug)}
              onPrimaryCoverError={() => markCoverFailed(c1)}
              onSecondaryCoverError={() => markCoverFailed(c2)}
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
                coverSrc={coverSrcForBook(book)}
                status={computeBookTileStatus(book, {
                  activeDownload: offline.activeDownloads[book.slug],
                  savedOffline: Boolean(offline.savedBooks[book.slug]),
                })}
                {density}
                {onOpenBook}
                onCoverError={markCoverFailed}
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
              coverSrc={coverSrcForBook(book)}
              status={computeBookTileStatus(book, {
                activeDownload: offline.activeDownloads[book.slug],
                savedOffline: Boolean(offline.savedBooks[book.slug]),
              })}
              {density}
              {onOpenBook}
              onCoverError={markCoverFailed}
            />
          {/each}
        </div>
      </section>
    {:else}
      <section class="detail-section" aria-label="Author books">
        <div class="detail-empty">
          <p class="detail-empty-copy">No books by this author yet.</p>
          {#if canManage}
            <Button variant="secondary" icon="pencil" onclick={() => onOpenManage(author.slug)}>
              Edit author
            </Button>
          {/if}
        </div>
      </section>
    {/if}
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

  .detail-hero-skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    max-width: var(--prose-max);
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

  .detail-facts {
    margin: var(--space-2) 0 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .detail-about {
    margin-top: var(--space-3);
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

  .detail-tabs-wrap {
    padding-top: var(--space-2);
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

  .detail-section {
    padding-top: var(--space-4);
  }

  .detail-section-divider {
    margin-top: var(--space-8);
    padding-top: var(--space-6);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .detail-group-head {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
    margin-bottom: var(--space-3);
  }

  .detail-group-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .detail-group-count {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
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
    .detail-desc-toggle:hover,
    .detail-tab:hover {
      color: var(--color-ink);
    }

    .detail-desc-toggle:hover {
      text-decoration-color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .detail-tab {
      transition-duration: 0.01ms;
    }
  }
</style>
