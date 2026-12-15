<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    bookCoverUrl,
    type BookSummary,
    type CollectionDetailResponse,
    type SeriesSummary,
  } from '../../lib/api';
  import {
    classifyDetailError,
    formatCollectionFacts,
    formatCollectionKind,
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
  import { Button, Skeleton, StackCover } from '../../lib/ui';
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

  interface CollectionViewState {
    descExpanded: boolean;
    descOverflows: boolean;
  }

  function cacheKeyFor(s: string): string {
    return `collection:${s}`;
  }

  const initialSlug = untrack(() => slug);
  const initialNavPos = untrack(() => navPos);
  const initialCached = detailResponseCache.get(cacheKeyFor(initialSlug)) as
    | CollectionDetailResponse
    | undefined;
  const initialView =
    untrack(() => restoreViewState) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as CollectionViewState | undefined)
      : undefined;

  let detail = $state<CollectionDetailResponse | null>(initialCached ?? null);
  let loading = $state(!initialCached);
  let retrying = $state(false);
  let loadError = $state<DetailLoadError | null>(null);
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

  function persistViewState() {
    if (navPos == null) return;
    viewStateCache.set(navPos, {
      descExpanded,
      descOverflows,
    } satisfies CollectionViewState);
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

  let col = $derived(detail?.collection ?? null);
  let memberSeries = $derived(detail?.series ?? []);
  let standaloneBooks = $derived(detail?.books ?? []);
  const routeSignals = getRouteSignals();

  $effect(() => {
    const name = col?.name?.trim();
    if (name && slug) {
      routeSignals?.reportTitle(`collection:${slug}`, name);
    }
  });
  let kindLabel = $derived(formatCollectionKind(col?.kind));
  let factsLine = $derived(formatCollectionFacts(col));
  let descriptionText = $derived((col?.description || '').trim());
  let canEdit = $derived(Boolean(col?.can_edit && !offline.isOffline));
  let canShare = $derived(Boolean(col && col.is_shared));
  let isEmpty = $derived(memberSeries.length === 0 && standaloneBooks.length === 0);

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
    if (!col || !col.is_shared) return;
    const payload = buildEntitySharePayload('collections', { slug: col.slug || slug, name: col.name });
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
    for (const b of standaloneBooks) map.set(b.slug, b);
    return map;
  });

  let heroCovers = $derived.by(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const c of col?.sample_covers || []) {
      if (c && !seen.has(c)) {
        seen.add(c);
        out.push(c);
        if (out.length >= 2) return out;
      }
    }
    for (const s of memberSeries) {
      for (const c of s.sample_covers || []) {
        if (c && !seen.has(c)) {
          seen.add(c);
          out.push(c);
          if (out.length >= 2) return out;
        }
      }
    }
    for (const b of standaloneBooks) {
      if (b.cover_path && !seen.has(b.slug)) {
        seen.add(b.slug);
        out.push(b.slug);
        if (out.length >= 2) return out;
      }
    }
    return out;
  });

  $effect(() => {
    onChromeChange?.({ canManage: canEdit, canShare });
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
    for (const s of memberSeries) {
      for (const cSlug of (s.sample_covers || []).slice(0, 2)) {
        if (cSlug && (offline.isOffline || failedCovers.has(cSlug)) && offline.savedBooks[cSlug]) {
          ensureOfflineCover(cSlug);
        }
      }
    }
    for (const b of standaloneBooks) {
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
    if (detail.books.some((b) => b.slug === bookSlug)) return true;
    if ((detail.collection.member_book_slugs || []).includes(bookSlug)) return true;
    return detail.series.some((s) => (s.member_book_slugs || []).includes(bookSlug));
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
    const hasLoadedCurrent = detail?.collection?.slug === reqSlug;
    const wasShowingError = Boolean(loadError && !hasLoadedCurrent);

    if (userInitiated) {
      failedCovers = new Set();
    }

    if (!userInitiated && isBrowserOffline()) {
      inFlightSlug = null;
      inFlightStartedAt = 0;
      if (!hasLoadedCurrent) {
        detail = null;
        loadError = classifyDetailError(null, 'collection', true);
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
      const res = await api.getCollection(reqSlug);
      if (destroyed || seq !== loadSeq || slug !== reqSlug) return;
      offline.setServerReachable(true);
      const normalized: CollectionDetailResponse = {
        collection: res.collection,
        series: Array.isArray(res.series) ? res.series : [],
        books: Array.isArray(res.books) ? res.books : [],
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
      const classified = classifyDetailError(err, 'collection', isBrowserOffline());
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
          | CollectionDetailResponse
          | undefined;
        const savedView =
          restoreViewState && navPos != null
            ? (viewStateCache.get(navPos) as CollectionViewState | undefined)
            : undefined;
        detail = cached ?? null;
        loading = !cached;
        retrying = false;
        loadError = null;
        descExpanded = savedView?.descExpanded ?? false;
        descOverflows = savedView?.descOverflows ?? false;
        failedCovers = new Set();
        copied = false;
        clearCopiedTimer();
      }
      if (detail?.collection?.slug === currentSlug) {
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

{#if loading && !col && !loadError}
  <div class="detail-page" role="status" aria-busy="true">
    <span class="sr-only">Loading collection</span>
    <section class="detail-hero">
      <div class="detail-hero-grid">
        <div class="detail-cover-slot">
          <Skeleton variant="cover" />
        </div>
        <div class="detail-hero-skeleton">
          <Skeleton variant="line" width="short" size="sm" />
          <Skeleton variant="line" width="full" size="md" />
          <Skeleton variant="line" width="title" size="sm" />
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
    icon="collections"
    title="Collection not found"
    message="This collection doesn’t exist or is no longer in your library."
    backLabel="Back to collections"
    {onBack}
  />
{:else if loadError || !col}
  <DetailState
    bind:this={errorStateRef}
    role="alert"
    icon={isBrowserOffline() ? 'wifi-off' : 'collections'}
    title="Couldn’t load collection"
    message={loadError?.message || 'Couldn’t load this collection.'}
    backLabel="Back to collections"
    {retrying}
    {onBack}
    onRetry={() => void reload({ userInitiated: true })}
  />
{:else}
  <div class="detail-page">
    <section class="detail-hero" aria-label="Collection overview">
      <div class="detail-hero-grid">
        <div class="detail-cover-slot">
          <StackCover
            primarySrc={coverSrcForSlug(heroCovers[0])}
            secondarySrc={coverSrcForSlug(heroCovers[1])}
            title={col.name}
            kind="collection"
            loading="eager"
            onerrorPrimary={() => markCoverFailed(heroCovers[0])}
            onerrorSecondary={() => markCoverFailed(heroCovers[1])}
          />
        </div>

        <div class="detail-hero-info">
          <p class="detail-kind">{kindLabel}</p>

          <div class="detail-title-row">
            <h1 bind:this={headingEl} tabindex="-1" class="detail-title">{col.name}</h1>
            {#if canShare || canEdit}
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
                {#if canEdit}
                  <Button variant="ghost" icon="pencil" onclick={() => onOpenManage(col.slug)}>
                    Edit collection
                  </Button>
                {/if}
              </div>
            {/if}
          </div>

          {#if factsLine}
            <p class="detail-facts">{factsLine}</p>
          {/if}

          {#if !col.is_shared}
            <p class="detail-status-plain">Personal</p>
          {/if}
        </div>

        {#if descriptionText}
          <div class="detail-about">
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
          </div>
        {/if}
      </div>
    </section>

    {#if isEmpty}
      <section class="detail-section" aria-label="Collection items">
        <div class="detail-empty">
          <p class="detail-empty-copy">Nothing here yet.</p>
          {#if canEdit}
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

  .detail-kind {
    margin: 0 0 var(--space-1);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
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

  .detail-status-plain {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .detail-about {
    grid-column: 1 / -1;
    grid-row: 2;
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
    .detail-hero-grid {
      grid-template-columns: var(--cover-min-w) minmax(0, 1fr);
      grid-template-rows: auto 1fr;
      column-gap: var(--space-6);
    }

    .detail-cover-slot {
      grid-row: 1 / span 2;
    }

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
    .detail-desc-toggle:hover {
      color: var(--color-ink);
      text-decoration-color: var(--color-ink);
    }
  }
</style>
