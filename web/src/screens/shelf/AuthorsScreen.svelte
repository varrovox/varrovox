<script lang="ts">
  import { untrack } from 'svelte';
  import type { AuthorSummary, BookSummary } from '../../lib/api';
  import { coverImageAttrs, evictLoadedCover, markCoverLoaded } from '../../lib/coverCache';
  import { covers } from '../../lib/covers.svelte';
  import { fmtDuration } from '../../lib/format';
  import {
    createEntityListController,
    type EntityListController,
  } from '../../lib/listScreen.svelte';
  import { handleNavLink } from '../../lib/router';
  import {
    AUTHOR_SORT_OPTIONS,
    filterAndSortAuthors,
    formatAuthorSubtitle,
    formatEntityCountLine,
    type AuthorSortKey,
  } from '../../lib/shelf';
  import { Button, Icon, Skeleton } from '../../lib/ui';
  import EntityListShell from './EntityListShell.svelte';

  const SKELETON_SLOTS = [1, 2, 3, 4, 5, 6] as const;
  const AUTHOR_SORT_VALUES = AUTHOR_SORT_OPTIONS.map((o) => o.value);

  interface Props {
    authorsList: AuthorSummary[];
    books?: BookSummary[];
    loading?: boolean;
    authExpired?: boolean;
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
    authExpired = false,
    navPos,
    restoreViewState = false,
    initialQueryString = '',
    onUrlSynced,
    onOpenAuthor,
    onNotify,
  }: Props = $props();

  let shellRef = $state<EntityListShell | null>(null);
  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));

  const list: EntityListController<AuthorSortKey> = createEntityListController<AuthorSortKey>({
    basePath: '/authors',
    tabLabel: 'Authors',
    sortValues: AUTHOR_SORT_VALUES,
    defaultSort: 'count',
    getNavPos: () => navPos,
    restoreViewState: untrack(() => restoreViewState),
    initialQueryString: untrack(() => initialQueryString),
    paginate: true,
    getTotalCount: () => filteredAuthors.length,
    onBlurSearch: () => shellRef?.blurSearch(),
    onUrlSynced: (path) => onUrlSynced?.(path),
    onNotify: (msg, isErr) => onNotify?.(msg, isErr),
  });

  let filteredAuthors = $derived(filterAndSortAuthors(authorsList, list.query, list.sortBy));
  let visibleAuthors = $derived(
    filteredAuthors.slice(0, list.pagination?.visibleCount ?? filteredAuthors.length)
  );
  let countLabel = $derived(
    loading && authorsList.length === 0 && books.length === 0
      ? ''
      : formatEntityCountLine('authors', filteredAuthors.length, authorsList.length, list.isFiltered)
  );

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
</script>

<EntityListShell
  bind:this={shellRef}
  title="Authors"
  {countLabel}
  searchLabel="Filter authors"
  sortLabel="Sort authors"
  sortOptions={AUTHOR_SORT_OPTIONS}
  bind:query={list.query}
  bind:sortBy={list.sortBy}
  isShareableView={list.isShareableView}
  shareFeedback={list.shareFeedback}
  onShareView={() => void list.handleShareView()}
  hasMore={Boolean(list.pagination?.hasMore)}
  loadMoreLabel={`Showing ${visibleAuthors.length} of ${filteredAuthors.length} authors`}
  bind:loadMoreEl={list.pagination!.loadMoreEl}
  onLoadMore={() => list.pagination?.loadMore()}
>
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
      {#if authExpired}
        <h2 class="empty-title">Session expired</h2>
        <p class="empty-copy">
          Your sign-in session has expired. Reload to sign in again and access your library.
        </p>
        <Button variant="primary" onclick={() => window.location.reload()}>
          Reload to sign in
        </Button>
      {:else if list.isFiltered}
        <p class="empty-copy">No authors match “{list.query.trim()}”.</p>
        <Button variant="secondary" onclick={() => (list.query = '')}>Clear search</Button>
      {:else}
        <h2 class="empty-title">No authors yet</h2>
        <p class="empty-copy">Authors appear automatically as books are added to your library.</p>
      {/if}
    </div>
  {:else}
    <div class="author-list">
      {#each visibleAuthors as a (a.slug)}
        {@const subtitle = formatAuthorSubtitle(a)}
        {@const duration = a.total_duration_ms > 0 ? fmtDuration(a.total_duration_ms) : ''}
        {@const coverEntries = authorCoverSlugs(a)
          .map((slug) => ({ slug, src: covers.forSlug(slug, booksBySlug) }))
          .filter((entry): entry is { slug: string; src: string } => Boolean(entry.src))}
        {@const ariaLabel = [a.name, subtitle, duration].filter(Boolean).join(', ')}
        <a
          href={`#/authors/${encodeURIComponent(a.slug)}`}
          class="author-row"
          aria-label={ariaLabel}
          onclick={(e) => handleNavLink(e, () => onOpenAuthor?.(a.slug))}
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
                      covers.markFailed(entry.slug);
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
  {/if}
</EntityListShell>

<style>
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

  @media (min-width: 640px) {
    .author-list {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      column-gap: var(--space-8);
    }
  }

  @media (min-width: 960px) {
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
