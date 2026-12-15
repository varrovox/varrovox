<script lang="ts">
  import {
    formatImportLabel,
    type ActiveImportState,
    type DiscoverItem,
  } from '../../lib/api';
  import { coverImageAttrs, evictLoadedCover, markCoverLoaded } from '../../lib/coverCache';
  import { Button, Icon, Skeleton } from '../../lib/ui';

  interface Props {
    query: string;
    discoverQuery: string;
    freeItems: readonly DiscoverItem[];
    moreItems: readonly DiscoverItem[];
    libraryMatchesCount: number;
    loadingMore: boolean;
    error: string;
    openLibraryFailed: boolean;
    isAdmin: boolean;
    activeGutenbergImports: Record<number, ActiveImportState>;
    failedCovers: ReadonlySet<string>;
    showAllFree: boolean;
    showAllMore: boolean;
    previewLimit: number;
    onToggleShowAllFree: () => void;
    onToggleShowAllMore: () => void;
    onPreview: (item: DiscoverItem) => void;
    onImportGutenberg: (item: DiscoverItem) => void;
    onCoverError: (id: string) => void;
  }

  let {
    query,
    discoverQuery,
    freeItems,
    moreItems,
    libraryMatchesCount,
    loadingMore,
    error,
    openLibraryFailed,
    isAdmin,
    activeGutenbergImports,
    failedCovers,
    showAllFree,
    showAllMore,
    previewLimit,
    onToggleShowAllFree,
    onToggleShowAllMore,
    onPreview,
    onImportGutenberg,
    onCoverError,
  }: Props = $props();

  let visibleFree = $derived(showAllFree ? freeItems : freeItems.slice(0, previewLimit));
  let visibleMore = $derived(showAllMore ? moreItems : moreItems.slice(0, previewLimit));
  let showMoreBlock = $derived(
    loadingMore || Boolean(error) || moreItems.length > 0 || (freeItems.length === 0 && libraryMatchesCount > 0)
  );

  function itemMeta(item: DiscoverItem): string {
    const parts: string[] = [];
    parts.push(item.author || 'Unknown author');
    if (item.year) parts.push(String(item.year));
    if (item.pages) parts.push(`${item.pages}p`);
    if (item.requested_by_me) parts.push('Requested');
    else if (isAdmin && (item.pending_requests || 0) > 0) parts.push(`${item.pending_requests} requested`);
    return parts.join(' · ');
  }
</script>

{#if freeItems.length > 0}
  <section class="discover-section" aria-label="Free from Project Gutenberg">
    <div class="discover-head">
      <h2 class="discover-heading">
        Free from Project Gutenberg
        <span class="discover-count">({freeItems.length})</span>
      </h2>
      <span class="discover-note">
        {isAdmin ? 'Public-domain EPUBs · add directly to your library' : 'Public-domain EPUBs'}
      </span>
    </div>

    <div class="discover-list">
      {#each visibleFree as item (item.id)}
        {@const impState = item.gutenberg_id ? activeGutenbergImports[item.gutenberg_id] : undefined}
        {@const showCover = Boolean(item.cover_url) && !failedCovers.has(item.id)}
        <div class="discover-row">
          <button
            type="button"
            class="discover-row-main"
            onclick={() => onPreview(item)}
          >
            <span class="discover-thumb" aria-hidden="true">
              {#if showCover && item.cover_url}
                {@const imgAttrs = coverImageAttrs(item.cover_url)}
                <img
                  class="discover-thumb-img"
                  src={item.cover_url}
                  alt=""
                  loading={imgAttrs.loading}
                  decoding={imgAttrs.decoding}
                  onload={() => markCoverLoaded(item.cover_url)}
                  onerror={() => {
                    evictLoadedCover(item.cover_url);
                    onCoverError(item.id);
                  }}
                />
              {:else}
                <Icon name="library" size="sm" />
              {/if}
            </span>
            <span class="discover-copy">
              <span class="discover-title">{item.title}</span>
              <span class="discover-sub">{itemMeta(item)}</span>
            </span>
          </button>

          <div class="discover-action">
            {#if isAdmin && item.gutenberg_id}
              <Button
                variant="secondary"
                disabled={Boolean(impState)}
                onclick={() => onImportGutenberg(item)}
              >
                {impState ? formatImportLabel(impState, false) : 'Add to library'}
              </Button>
            {:else}
              <Button variant="ghost" onclick={() => onPreview(item)}>Preview</Button>
            {/if}
          </div>
        </div>
      {/each}
    </div>

    {#if freeItems.length > previewLimit}
      <div class="discover-more">
        <Button variant="ghost" onclick={onToggleShowAllFree}>
          {showAllFree ? 'Show fewer' : `Show ${freeItems.length - previewLimit} more`}
        </Button>
      </div>
    {/if}
  </section>
{/if}

{#if showMoreBlock}
  <section class="discover-section" aria-label="More books">
    <div class="discover-head">
      <h2 class="discover-heading">
        More books
        {#if !loadingMore && moreItems.length > 0}
          <span class="discover-count">({moreItems.length})</span>
        {/if}
      </h2>
      {#if loadingMore}
        <span class="discover-note">Searching Open Library…</span>
      {:else if openLibraryFailed}
        <span class="discover-note">Open Library temporarily unavailable</span>
      {/if}
    </div>

    {#if loadingMore && moreItems.length === 0}
      <div class="discover-list" aria-busy="true" aria-label="Searching more books">
        {#each [1, 2, 3] as idx (idx)}
          <div class="discover-row discover-row-skeleton" aria-hidden="true">
            <span class="discover-thumb"><Skeleton variant="cover" /></span>
            <span class="discover-copy">
              <Skeleton variant="line" width="title" size="md" />
              <Skeleton variant="line" width="short" size="sm" />
            </span>
          </div>
        {/each}
      </div>
    {:else if error}
      <p class="discover-msg">{error}</p>
    {:else if moreItems.length > 0}
      <div class="discover-list">
        {#each visibleMore as item (item.id)}
          {@const showCover = Boolean(item.cover_url) && !failedCovers.has(item.id)}
          <div class="discover-row">
            <button
              type="button"
              class="discover-row-main"
              onclick={() => onPreview(item)}
            >
              <span class="discover-thumb" aria-hidden="true">
                {#if showCover && item.cover_url}
                  {@const imgAttrs = coverImageAttrs(item.cover_url)}
                  <img
                    class="discover-thumb-img"
                    src={item.cover_url}
                    alt=""
                    loading={imgAttrs.loading}
                    decoding={imgAttrs.decoding}
                    onload={() => markCoverLoaded(item.cover_url)}
                    onerror={() => {
                      evictLoadedCover(item.cover_url);
                      onCoverError(item.id);
                    }}
                  />
                {:else}
                  <Icon name="library" size="sm" />
                {/if}
              </span>
              <span class="discover-copy">
                <span class="discover-title">{item.title}</span>
                <span class="discover-sub">{itemMeta(item)}</span>
              </span>
            </button>

            <div class="discover-action">
              <Button variant="ghost" onclick={() => onPreview(item)}>Preview</Button>
            </div>
          </div>
        {/each}
      </div>

      {#if moreItems.length > previewLimit}
        <div class="discover-more">
          <Button variant="ghost" onclick={onToggleShowAllMore}>
            {showAllMore ? 'Show fewer' : `Show ${moreItems.length - previewLimit} more`}
          </Button>
        </div>
      {/if}
    {:else if !loadingMore && discoverQuery === query.trim() && freeItems.length === 0 && libraryMatchesCount > 0}
      <p class="discover-msg">No additional titles found outside your library.</p>
    {/if}
  </section>
{/if}

<style>
  .discover-section {
    padding-top: var(--space-6);
  }

  .discover-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2) var(--space-4);
    margin: 0 0 var(--space-2);
  }

  .discover-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .discover-count {
    font-weight: var(--weight-regular);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .discover-note {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .discover-list {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .discover-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .discover-row:last-child {
    border-bottom: 0;
  }

  .discover-row-skeleton {
    justify-content: flex-start;
  }

  .discover-row-main {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    flex: 1;
    min-width: 0;
    min-height: var(--tap-min);
    padding: 0;
    border: 0;
    background: transparent;
    color: inherit;
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
  }

  .discover-row-main:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .discover-thumb {
    width: var(--space-10);
    aspect-ratio: 2 / 3;
    border-radius: var(--radius-sm);
    border: var(--border-hairline) solid var(--color-line-cover);
    background: var(--color-surface-subtle);
    color: var(--color-ink-tertiary);
    overflow: hidden;
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .discover-thumb-img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
  }

  .discover-copy {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .discover-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 2;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .discover-sub {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .discover-action {
    flex-shrink: 0;
  }

  .discover-more {
    padding-top: var(--space-2);
  }

  .discover-msg {
    margin: var(--space-3) 0 0;
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }

  @media (hover: hover) and (pointer: fine) {
    .discover-row-main:hover .discover-title {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
