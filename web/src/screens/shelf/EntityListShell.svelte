<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { CopyFeedback } from '../../lib/clipboard.svelte';
  import { Button, Field, type FieldOption, type IconName } from '../../lib/ui';
  import SearchInput from '../../components/SearchInput.svelte';

  interface Props {
    title: string;
    countLabel?: string;
    searchLabel: string;
    sortLabel: string;
    sortOptions: readonly FieldOption[];
    query: string;
    sortBy: string;
    isShareableView: boolean;
    shareFeedback: CopyFeedback;
    onShareView: () => void;
    actionLabel?: string;
    actionIcon?: IconName;
    onAction?: () => void;
    hasMore?: boolean;
    loadMoreLabel?: string;
    loadMoreEl?: HTMLDivElement | null;
    onLoadMore?: () => void;
    children: Snippet;
  }

  let {
    title,
    countLabel = '',
    searchLabel,
    sortLabel,
    sortOptions,
    query = $bindable(''),
    sortBy = $bindable(''),
    isShareableView,
    shareFeedback,
    onShareView,
    actionLabel = '',
    actionIcon = 'plus',
    onAction,
    hasMore = false,
    loadMoreLabel = '',
    loadMoreEl = $bindable<HTMLDivElement | null>(null),
    onLoadMore,
    children,
  }: Props = $props();

  let hasAction = $derived(Boolean(actionLabel && onAction));

  let searchRef = $state<SearchInput | null>(null);

  export function blurSearch() {
    searchRef?.blur();
  }
</script>

<div class="list-screen">
  <div class="list-header">
    <div class={['list-head', { 'list-head-has-action': hasAction }]}>
      <h1 class="list-heading" tabindex="-1">{title}</h1>
      {#if countLabel}
        <span class="list-count">{countLabel}</span>
      {/if}
    </div>

    <div class="list-search">
      <SearchInput
        bind:this={searchRef}
        label={searchLabel}
        placeholder={searchLabel}
        focusOnClear={false}
        bind:value={query}
      />
    </div>

    <div class="list-sort">
      <Field
        label={sortLabel}
        hideLabel
        as="select"
        options={sortOptions}
        bind:value={sortBy}
      />
    </div>

    {#if hasAction && onAction}
      <div class="list-action">
        <Button variant="secondary" icon={actionIcon} onclick={onAction}>
          {actionLabel}
        </Button>
      </div>
    {/if}
  </div>

  {#if isShareableView}
    <div class="list-share-row">
      <div class="list-share-action">
        <Button
          variant="ghost"
          icon={shareFeedback.copied ? 'check' : shareFeedback.shareIcon}
          onclick={onShareView}
        >
          {shareFeedback.copied ? 'Copied' : shareFeedback.shareLabel}
        </Button>
      </div>
    </div>
  {/if}

  {@render children()}

  {#if hasMore && onLoadMore}
    <div class="load-more-row" bind:this={loadMoreEl}>
      {#if loadMoreLabel}
        <span class="load-more-label">{loadMoreLabel}</span>
      {/if}
      <Button variant="secondary" onclick={onLoadMore}>Load more</Button>
    </div>
  {/if}
</div>

<style>
  .list-screen {
    display: flex;
    flex-direction: column;
    padding-bottom: var(--space-10);
  }

  /* Single responsive header grid:
     - Mobile (<960px): row 1 = search + sort; row 2 = single <h1>/count + optional action
     - Desktop (>=960px): single row = <h1>/count | search | sort | optional action */
  .list-header {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas:
      'search sort'
      'head action';
    align-items: center;
    column-gap: var(--space-2);
    row-gap: var(--space-4);
    padding: var(--space-3) 0 var(--space-3);
  }

  .list-head {
    grid-area: head;
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
    min-width: 0;
  }

  .list-head:not(.list-head-has-action) {
    grid-column: 1 / -1;
  }

  .list-head-has-action {
    flex-direction: column;
    align-items: flex-start;
    gap: 0;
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
    grid-area: search;
    min-width: 0;
  }

  .list-sort {
    grid-area: sort;
    flex: 0 0 auto;
  }

  .list-action {
    grid-area: action;
    justify-self: end;
    flex-shrink: 0;
  }

  .list-share-row {
    display: flex;
    align-items: center;
    margin-bottom: var(--space-3);
  }

  .list-share-action {
    margin-left: calc(var(--space-3) * -1);
  }

  .list-screen :global(.list-grid) {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    column-gap: var(--space-3);
    row-gap: var(--space-5);
  }

  .list-screen :global(.list-grid-comfortable) {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    column-gap: var(--space-4);
    row-gap: var(--space-6);
  }

  .list-screen :global(.skeleton-tile) {
    display: flex;
    flex-direction: column;
  }

  .list-screen :global(.skeleton-meta) {
    margin-top: var(--space-2);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .list-screen :global(.empty-state) {
    padding: var(--space-10) var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .list-screen :global(.empty-title) {
    margin: 0;
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .list-screen :global(.empty-copy) {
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
    .list-screen :global(.list-grid),
    .list-screen :global(.list-grid-comfortable) {
      grid-template-columns: repeat(auto-fill, minmax(var(--cover-min-w), 1fr));
      column-gap: var(--space-5);
      row-gap: var(--space-7);
    }
  }

  @media (min-width: 960px) {
    .list-header {
      display: flex;
      align-items: center;
      gap: var(--space-3);
      padding: var(--space-6) 0 var(--space-4);
    }

    .list-head,
    .list-head-has-action {
      flex-direction: row;
      align-items: baseline;
      justify-content: flex-start;
      gap: var(--space-3);
      margin-right: auto;
    }

    .list-search {
      flex: 0 1 var(--search-desktop-w);
    }

    .list-screen :global(.list-grid),
    .list-screen :global(.list-grid-comfortable) {
      column-gap: var(--space-6);
      row-gap: var(--space-8);
    }
  }
</style>
