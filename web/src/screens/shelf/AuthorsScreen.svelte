<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { bookCoverUrl, type AuthorSummary, type BookSummary } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { coverImageAttrs, evictLoadedCover, markCoverLoaded } from '../../lib/coverCache';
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
    AUTHOR_SORT_OPTIONS,
    filterAndSortAuthors,
    formatAuthorSubtitle,
    formatEntityCountLine,
    formatShelfDuration,
    type AuthorSortKey,
  } from '../../lib/shelf';
  import { Button, Field, Icon, IconButton, Skeleton } from '../../lib/ui';

  const PAGE_SIZE = 60;
  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;

  interface Props {
    authorsList: AuthorSummary[];
    books?: BookSummary[];
    loading?: boolean;
    navPos?: number;
    restoreViewState?: boolean;
    initialQueryString?: string;
    onUrlSynced?: (path: string) => void;
    onOpenAuthor?: (slug: string) => void;
    onNotify?: (msg: string, isErr?: boolean) => void;
  }

  let {
    authorsList,
    books = [],
    loading = false,
    navPos,
    restoreViewState = false,
    initialQueryString = '',
    onUrlSynced,
    onOpenAuthor,
    onNotify,
  }: Props = $props();

  interface AuthorsListViewState {
    query: string;
    sortBy: AuthorSortKey;
    visibleCount: number;
  }

  const AUTHOR_SORT_VALUES = AUTHOR_SORT_OPTIONS.map((o) => o.value);
  const initialNavPos = untrack(() => navPos);
  const initialView =
    untrack(() => restoreViewState) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as AuthorsListViewState | undefined)
      : undefined;
  const initialUrl = parseListQuery(
    untrack(() => initialQueryString),
    AUTHOR_SORT_VALUES,
    'count'
  );

  let query = $state(initialView ? initialView.query : initialUrl.query);
  let sortBy = $state<AuthorSortKey>(initialView ? initialView.sortBy : initialUrl.sortBy);
  let visibleCount = $state(Math.max(PAGE_SIZE, initialView?.visibleCount ?? PAGE_SIZE));
  let loadMoreEl = $state<HTMLDivElement | null>(null);
  let searchWrapEl = $state<HTMLDivElement | null>(null);

  let failedCovers = $state<Set<string>>(new Set());
  let offlineCoverUrls = $state<Record<string, string>>({});
  let destroyed = false;
  const pendingCoverLoads = new Set<string>();
  const failedOfflineCovers = new Set<string>();

  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));

  let filteredAuthors = $derived(filterAndSortAuthors(authorsList, query, sortBy));
  let visibleAuthors = $derived(filteredAuthors.slice(0, visibleCount));
  let hasMore = $derived(filteredAuthors.length > visibleCount);
  let isFiltered = $derived(Boolean(query.trim()));
  let isShareableView = $derived(isFiltered || sortBy !== 'count');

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
    const path = formatListPath('/authors', { query, sortBy }, 'count');
    const payload = buildShelfSharePayload({ path, query, tabLabel: 'Authors' });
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
  let countLabel = $derived(
    loading && authorsList.length === 0 && books.length === 0
      ? ''
      : formatEntityCountLine('authors', filteredAuthors.length, authorsList.length, isFiltered)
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
    getPath: () => formatListPath('/authors', { query, sortBy }, 'count'),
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

  let prevQuery = untrack(() => query);
  let prevSortBy = untrack(() => sortBy);
  $effect(() => {
    if (query !== prevQuery || sortBy !== prevSortBy) {
      prevQuery = query;
      prevSortBy = sortBy;
      visibleCount = PAGE_SIZE;
    }
  });

  $effect(() => {
    if (navPos == null) return;
    viewStateCache.set(navPos, {
      query,
      sortBy,
      visibleCount,
    } satisfies AuthorsListViewState);
  });

  $effect(() => {
    const el = loadMoreEl;
    if (!el || !hasMore || typeof IntersectionObserver === 'undefined') return;
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          visibleCount = Math.min(filteredAuthors.length, visibleCount + PAGE_SIZE);
        }
      },
      { rootMargin: '400px 0px' }
    );
    obs.observe(el);
    return () => obs.disconnect();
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

  function authorCoverSlugs(author: AuthorSummary): string[] {
    const raw = author.sample_covers?.length ? author.sample_covers : author.member_book_slugs || [];
    const seen = new Set<string>();
    const out: string[] = [];
    for (const slug of raw) {
      if (!slug || seen.has(slug)) continue;
      seen.add(slug);
      out.push(slug);
      if (out.length >= 3) break;
    }
    return out;
  }

  $effect(() => {
    if (!offline.isOffline && failedCovers.size === 0) return;
    for (const a of visibleAuthors) {
      for (const slug of authorCoverSlugs(a)) {
        if ((offline.isOffline || failedCovers.has(slug)) && offline.savedBooks[slug]) {
          ensureOfflineCover(slug);
        }
      }
    }
  });

  function coverSrcForSlug(slug: string): string | null {
    if (offlineCoverUrls[slug]) return offlineCoverUrls[slug];
    if (offline.isOffline) return null;
    if (failedCovers.has(slug)) return null;
    const book = booksBySlug.get(slug);
    return bookCoverUrl(slug, book?.updated_at, book?.cover_path);
  }

  function markCoverFailed(slug: string) {
    if (offline.savedBooks[slug] && !offlineCoverUrls[slug]) {
      ensureOfflineCover(slug);
    }
    if (!failedCovers.has(slug)) {
      const next = new Set(failedCovers);
      next.add(slug);
      failedCovers = next;
    }
  }

  function handleOpen(e: MouseEvent, slug: string) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpenAuthor?.(slug);
  }

  export function resetCovers() {
    failedCovers = new Set();
  }
</script>

<div class="list-screen">
  <div class="list-controls">
    <div class="list-desktop-head">
      <h1 class="list-heading" tabindex="-1">Authors</h1>
      {#if countLabel}
        <span class="list-count">{countLabel}</span>
      {/if}
    </div>

    <div class={['list-search', { 'list-search-has-value': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label="Filter authors"
        hideLabel
        type="search"
        inputmode="search"
        enterkeyhint="search"
        leadingIcon="search"
        placeholder="Filter authors"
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
        label="Sort authors"
        hideLabel
        as="select"
        options={AUTHOR_SORT_OPTIONS}
        bind:value={sortBy}
      />
    </div>
  </div>

  <div class="list-mobile-head">
    <h1 class="list-heading" tabindex="-1">Authors</h1>
    {#if countLabel}
      <span class="list-count">{countLabel}</span>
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

  {#if loading && authorsList.length === 0 && books.length === 0}
    <div class="author-list" aria-busy="true" aria-label="Loading authors">
      {#each SKELETON_SLOTS as slot (slot)}
        <div class="author-skeleton-row" aria-hidden="true">
          <span class="author-covers">
            <span class="author-mini-fallback"></span>
          </span>
          <span class="author-skeleton-body">
            <Skeleton variant="line" width="title" size="md" />
            <Skeleton variant="line" width="short" size="sm" />
          </span>
        </div>
      {/each}
    </div>
  {:else if filteredAuthors.length === 0}
    <div class="empty-state">
      {#if isFiltered}
        <p class="empty-copy">No authors match “{query.trim()}”.</p>
        <Button variant="secondary" onclick={() => (query = '')}>Clear search</Button>
      {:else}
        <h2 class="empty-title">No authors yet</h2>
        <p class="empty-copy">Authors appear automatically as books are added to your library.</p>
      {/if}
    </div>
  {:else}
    <div class="author-list">
      {#each visibleAuthors as a (a.slug)}
        {@const subtitle = formatAuthorSubtitle(a)}
        {@const duration = a.total_duration_ms > 0 ? formatShelfDuration(a.total_duration_ms) : ''}
        {@const coverEntries = authorCoverSlugs(a)
          .map((slug) => ({ slug, src: coverSrcForSlug(slug) }))
          .filter((entry): entry is { slug: string; src: string } => Boolean(entry.src))}
        {@const ariaLabel = [a.name, subtitle, duration].filter(Boolean).join(', ')}
        <a
          href={`#/authors/${encodeURIComponent(a.slug)}`}
          class="author-row"
          aria-label={ariaLabel}
          onclick={(e) => handleOpen(e, a.slug)}
        >
          <span class="author-covers" aria-hidden="true">
            {#if coverEntries.length > 0}
              {#each coverEntries as entry (entry.slug)}
                {@const imgAttrs = coverImageAttrs(entry.src)}
                <span class="author-mini-cover">
                  <img
                    class="author-mini-img"
                    src={entry.src}
                    alt=""
                    loading={imgAttrs.loading}
                    decoding={imgAttrs.decoding}
                    onload={() => markCoverLoaded(entry.src)}
                    onerror={() => {
                      evictLoadedCover(entry.src);
                      markCoverFailed(entry.slug);
                    }}
                  />
                </span>
              {/each}
            {:else}
              <span class="author-mini-fallback">
                <Icon name="authors" size="sm" />
              </span>
            {/if}
          </span>

          <span class="author-body" aria-hidden="true">
            <span class="author-name">{a.name}</span>
            <span class="author-sub">{subtitle}</span>
          </span>

          {#if duration}
            <span class="author-duration" aria-hidden="true">{duration}</span>
          {/if}
        </a>
      {/each}
    </div>

    {#if hasMore}
      <div class="load-more-row" bind:this={loadMoreEl}>
        <span class="load-more-label">
          Showing {visibleAuthors.length} of {filteredAuthors.length} authors
        </span>
        <Button
          variant="secondary"
          onclick={() => (visibleCount = Math.min(filteredAuthors.length, visibleCount + PAGE_SIZE))}
        >
          Load more
        </Button>
      </div>
    {/if}
  {/if}
</div>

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

  .list-mobile-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
    padding: var(--space-2) 0 var(--space-3);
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

  /* Hairline ledger list: 1 column on phones, 2 from 640px, 3 from 960px */
  .author-list {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .author-row,
  .author-skeleton-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .author-row {
    color: var(--color-ink);
    font-family: var(--font-sans);
    text-decoration: none;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .author-row:active {
    opacity: var(--opacity-press);
  }

  .author-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  /* Fixed-width leading slot so all author names share a single vertical axis */
  .author-covers {
    display: inline-flex;
    align-items: center;
    width: var(--space-14);
    flex-shrink: 0;
  }

  .author-mini-cover,
  .author-mini-fallback {
    width: var(--space-8);
    aspect-ratio: 2 / 3;
    border-radius: var(--radius-sm);
    flex-shrink: 0;
    overflow: hidden;
    background: var(--color-surface-subtle);
  }

  .author-mini-cover {
    position: relative;
    border: var(--border-hairline) solid var(--color-line-cover);
  }

  .author-mini-cover + .author-mini-cover {
    margin-left: calc(var(--space-5) * -1);
    outline: var(--border-hairline) solid var(--color-bg);
  }

  .author-mini-img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
  }

  .author-mini-fallback {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: var(--border-hairline) solid var(--color-line);
    color: var(--color-ink-tertiary);
  }

  .author-body,
  .author-skeleton-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .author-name {
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 2;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .author-sub {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .author-duration {
    flex-shrink: 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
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

  @media (min-width: 640px) {
    .author-list {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      column-gap: var(--space-8);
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

    .list-mobile-head {
      display: none;
    }

    .list-search {
      flex: 0 1 var(--search-desktop-w);
    }

    .author-list {
      grid-template-columns: repeat(3, minmax(0, 1fr));
      column-gap: var(--space-8);
    }

    .author-name {
      font-size: var(--text-sm);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .author-row:hover .author-name {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .author-row {
      transition-duration: 0.01ms;
    }
  }
</style>
