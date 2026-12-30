<script lang="ts">
  import { normalizeGenreKey, parseGenres, toggleGenreInString } from '../lib/genre';

  export interface GenreChoice {
    key?: string;
    name: string;
    count?: number;
  }

  interface Props {
    /** Either strings (from meta.all_genres) or { key, name, count } items. */
    choices: readonly (string | GenreChoice)[];
    /** Current comma-separated genre string (for multi-select editors) OR single active genre key. */
    value?: string;
    /** Mode: 'multi' toggles inside comma-separated `value`; 'single' calls `onSelect(key)`. */
    mode?: 'multi' | 'single';
    activeKey?: string;
    maxInline?: number;
    disabled?: boolean;
    /** Reset "Show more" state when this key changes (e.g. slug or dialog open). */
    resetKey?: string | boolean;
    label?: string;
    /** Optional uncategorized chip at the end (used in ViewOptionsSheet). */
    uncategorizedCount?: number;
    uncategorizedActive?: boolean;
    onToggleUncategorized?: () => void;
    onChange?: (nextValue: string) => void;
    onSelect?: (choice: { key: string; name: string }) => void;
  }

  let {
    choices,
    value = $bindable(''),
    mode = 'multi',
    activeKey = '',
    maxInline = 10,
    disabled = false,
    resetKey,
    label = 'Available genres',
    uncategorizedCount = 0,
    uncategorizedActive = false,
    onToggleUncategorized,
    onChange,
    onSelect,
  }: Props = $props();

  let showAll = $state(false);

  $effect(() => {
    void resetKey;
    showAll = false;
  });

  let normalizedChoices = $derived.by(() =>
    choices.map((item) =>
      typeof item === 'string'
        ? { key: normalizeGenreKey(item), name: item, count: undefined as number | undefined }
        : { key: item.key ?? normalizeGenreKey(item.name), name: item.name, count: item.count }
    )
  );

  let selectedKeys = $derived.by(() => {
    if (mode === 'single') {
      const k = activeKey ? normalizeGenreKey(activeKey) : '';
      return k ? new Set([k]) : new Set<string>();
    }
    return new Set(parseGenres(value).map((g) => normalizeGenreKey(g)));
  });

  let visibleChoices = $derived.by(() => {
    if (showAll || normalizedChoices.length <= maxInline) return normalizedChoices;
    const top = normalizedChoices.slice(0, maxInline);
    const extras = normalizedChoices.slice(maxInline).filter((g) => selectedKeys.has(g.key));
    return extras.length > 0 ? [...top, ...extras] : top;
  });

  let hiddenCount = $derived(Math.max(0, normalizedChoices.length - visibleChoices.length));

  function handleChipClick(choice: { key: string; name: string }) {
    if (disabled) return;
    if (mode === 'single') {
      onSelect?.(choice);
      return;
    }
    const next = toggleGenreInString(value, choice.name);
    value = next;
    onChange?.(next);
  }
</script>

{#if normalizedChoices.length > 0 || uncategorizedCount > 0}
  <div class="gp-chips" role="group" aria-label={label}>
    {#each visibleChoices as choice (choice.key)}
      {@const active = selectedKeys.has(choice.key)}
      <button
        type="button"
        class={['gp-chip', { 'gp-chip-active': active }]}
        aria-pressed={active}
        {disabled}
        onclick={() => handleChipClick(choice)}
      >
        <span>{choice.name}</span>
        {#if typeof choice.count === 'number'}
          <span class="gp-chip-count">{choice.count}</span>
        {/if}
      </button>
    {/each}

    {#if hiddenCount > 0}
      <button
        type="button"
        class="gp-chip gp-chip-more"
        {disabled}
        onclick={() => (showAll = true)}
      >
        +{hiddenCount} more
      </button>
    {:else if showAll && normalizedChoices.length > maxInline}
      <button
        type="button"
        class="gp-chip gp-chip-more"
        {disabled}
        onclick={() => (showAll = false)}
      >
        Show fewer
      </button>
    {/if}

    {#if uncategorizedCount > 0 && onToggleUncategorized}
      <button
        type="button"
        class={['gp-chip', { 'gp-chip-active': uncategorizedActive }]}
        aria-pressed={uncategorizedActive}
        {disabled}
        onclick={onToggleUncategorized}
      >
        <span>No genre</span>
        <span class="gp-chip-count">{uncategorizedCount}</span>
      </button>
    {/if}
  </div>
{/if}

<style>
  .gp-chips {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .gp-chip {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface);
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      color var(--duration-press) var(--ease-out);
  }

  .gp-chip-active {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
    color: var(--color-btn-ink);
  }

  .gp-chip-more {
    color: var(--color-ink-secondary);
  }

  .gp-chip-count {
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    opacity: 0.72;
  }

  .gp-chip:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .gp-chip:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  @media (hover: hover) and (pointer: fine) {
    .gp-chip:hover:not(:disabled):not(.gp-chip-active) {
      border-color: var(--color-line-strong);
      background: var(--color-surface-subtle);
    }

    .gp-chip-active:hover:not(:disabled) {
      background: var(--color-btn-bg-hover);
      border-color: var(--color-btn-bg-hover);
    }
  }
</style>
