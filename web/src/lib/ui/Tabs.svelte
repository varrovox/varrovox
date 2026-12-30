<script lang="ts">
  export interface TabItem {
    id: string;
    label: string;
    count?: number;
    danger?: boolean;
    panelId?: string;
  }

  interface Props {
    items: readonly TabItem[];
    value: string;
    label: string;
    /** Optional prefix used to generate tab id (`${idPrefix}-tab-${id}`) and aria-controls (`${idPrefix}-panel-${id}`). */
    idPrefix?: string;
    borderless?: boolean;
    onchange?: (id: string) => void;
  }

  let {
    items,
    value = $bindable(),
    label,
    idPrefix = '',
    borderless = false,
    onchange,
  }: Props = $props();

  let listEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    void value;
    if (!listEl) return;
    const activeBtn = listEl.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"]');
    if (activeBtn && typeof activeBtn.scrollIntoView === 'function') {
      activeBtn.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
  });

  function selectTab(id: string, focusIndex?: number) {
    if (value !== id) {
      value = id;
      onchange?.(id);
    }
    if (focusIndex !== undefined && listEl) {
      const buttons = listEl.querySelectorAll<HTMLButtonElement>('[role="tab"]');
      buttons[focusIndex]?.focus();
    }
  }

  function handleKeydown(e: KeyboardEvent, index: number) {
    const len = items.length;
    if (len === 0) return;
    // Alt+Left and friends belong to the browser.
    if (e.altKey || e.ctrlKey || e.metaKey) return;

    let nextIndex = -1;
    if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
      nextIndex = (index + 1) % len;
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
      nextIndex = (index - 1 + len) % len;
    } else if (e.key === 'Home') {
      nextIndex = 0;
    } else if (e.key === 'End') {
      nextIndex = len - 1;
    }

    if (nextIndex >= 0) {
      e.preventDefault();
      selectTab(items[nextIndex].id, nextIndex);
    }
  }
</script>

<div class={['vv-tabs', { 'vv-tabs-borderless': borderless }]} role="tablist" aria-label={label} bind:this={listEl}>
  {#each items as item, idx (item.id)}
    {@const active = value === item.id}
    <button
      type="button"
      role="tab"
      id={idPrefix ? `${idPrefix}-tab-${item.id}` : undefined}
      class={['vv-tab', { 'vv-tab-active': active }]}
      aria-selected={active}
      aria-controls={active
        ? item.panelId || (idPrefix ? `${idPrefix}-panel-${item.id}` : undefined)
        : undefined}
      tabindex={active ? 0 : -1}
      onclick={() => selectTab(item.id)}
      onkeydown={(e) => handleKeydown(e, idx)}
    >
      <span class="vv-tab-label">{item.label}</span>
      {#if item.count !== undefined}
        <span class={['vv-tab-count', { 'vv-tab-count-danger': item.danger }]}>{item.count}</span>
      {/if}
    </button>
  {/each}
</div>

<style>
  .vv-tabs {
    display: flex;
    flex-wrap: nowrap;
    align-items: stretch;
    gap: var(--space-4);
    overflow-x: auto;
    overflow-y: hidden;
    overscroll-behavior-x: contain;
    scrollbar-width: none;
    -webkit-overflow-scrolling: touch;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .vv-tabs-borderless {
    border-bottom: 0;
  }

  .vv-tabs::-webkit-scrollbar {
    display: none;
  }

  .vv-tab {
    position: relative;
    flex: 0 0 auto;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-1);
    border: 0;
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .vv-tab-active {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  .vv-tab-active::after {
    content: '';
    position: absolute;
    left: 0;
    right: 0;
    bottom: 0;
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .vv-tab-count {
    font-size: var(--text-xs);
    font-weight: var(--weight-regular);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .vv-tab-active .vv-tab-count {
    color: var(--color-ink-secondary);
  }

  .vv-tab-count-danger,
  .vv-tab-active .vv-tab-count-danger {
    color: var(--color-danger);
    font-weight: var(--weight-semibold);
  }

  .vv-tab:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: calc(var(--focus-offset) * -1);
    border-radius: var(--radius-sm);
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-tab:hover:not(.vv-tab-active) {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-tab {
      transition-duration: 0.01ms;
    }
  }
</style>
