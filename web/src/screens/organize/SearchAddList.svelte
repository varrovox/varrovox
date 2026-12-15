<script lang="ts">
  import { DEFAULT_ORGANIZE_LIST_LIMIT } from '../../lib/organize';
  import { Button, Cover, Field, StackCover } from '../../lib/ui';

  export interface SearchAddItem {
    slug: string;
    title: string;
    subtitle: string;
    kind: 'book' | 'series';
    coverSrc?: string;
    secondaryCoverSrc?: string;
  }

  interface Props {
    label: string;
    placeholder: string;
    query?: string;
    items: readonly SearchAddItem[];
    addingSlug?: string;
    disabled?: boolean;
    emptyPrefix?: string;
    onAdd: (item: SearchAddItem, index: number) => void;
  }

  let {
    label,
    placeholder,
    query = $bindable(''),
    items,
    addingSlug = '',
    disabled = false,
    emptyPrefix = 'No matches for',
    onAdd,
  }: Props = $props();

  let expanded = $state(false);
  let rootEl = $state<HTMLDivElement | null>(null);

  let trimmedQuery = $derived(query.trim());
  let visibleItems = $derived(
    expanded || items.length <= DEFAULT_ORGANIZE_LIST_LIMIT
      ? items
      : items.slice(0, DEFAULT_ORGANIZE_LIST_LIMIT)
  );
  let hasMore = $derived(!expanded && items.length > DEFAULT_ORGANIZE_LIST_LIMIT);

  $effect(() => {
    void trimmedQuery;
    expanded = false;
  });

  export function focusSearch() {
    rootEl?.querySelector<HTMLElement>('input')?.focus({ preventScroll: true });
  }

  export function getListEl(): HTMLDivElement | null {
    return rootEl;
  }
</script>

<div class="sal-root" bind:this={rootEl}>
  <Field
    type="text"
    inputmode="search"
    leadingIcon="search"
    {label}
    {placeholder}
    readonly={disabled}
    bind:value={query}
    onkeydown={(e) => {
      if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
        e.preventDefault();
      }
    }}
  />

  {#if trimmedQuery}
    {#if items.length === 0}
      <p class="sal-empty">{emptyPrefix} “{trimmedQuery}”.</p>
    {:else}
      <div class="sal-list">
        {#each visibleItems as item, idx (item.slug)}
          {@const isAdding = addingSlug === item.slug}
          <div class="sal-row">
            <div class="sal-thumb">
              {#if item.kind === 'series'}
                <StackCover
                  primarySrc={item.coverSrc}
                  secondarySrc={item.secondaryCoverSrc}
                  title={item.title}
                  kind="series"
                  decorative
                />
              {:else}
                <Cover src={item.coverSrc} title={item.title} size="thumb" decorative />
              {/if}
            </div>
            <div class="sal-copy">
              <span class="sal-title">{item.title}</span>
              {#if item.subtitle}
                <span class="sal-sub">{item.subtitle}</span>
              {/if}
            </div>
            <div class="sal-action" data-focus-action="sal-add">
              <Button
                variant="secondary"
                busy={isAdding}
                disabled={disabled || (Boolean(addingSlug) && !isAdding)}
                ariaLabel={`Add ${item.title}`}
                onclick={() => onAdd(item, idx)}
              >
                {isAdding ? 'Adding…' : 'Add'}
              </Button>
            </div>
          </div>
        {/each}
      </div>

      {#if hasMore}
        <div class="sal-more">
          <Button variant="secondary" onclick={() => (expanded = true)}>
            Show all {items.length}
          </Button>
        </div>
      {/if}
    {/if}
  {/if}
</div>

<style>
  .sal-root {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .sal-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .sal-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sal-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .sal-thumb {
    width: var(--cover-thumb);
    flex-shrink: 0;
  }

  .sal-copy {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .sal-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .sal-sub {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .sal-action {
    flex-shrink: 0;
  }

  .sal-more {
    display: flex;
    align-items: center;
  }
</style>
