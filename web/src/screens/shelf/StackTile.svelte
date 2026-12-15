<script lang="ts">
  import type { ShelfDensity, StackTileInfo } from '../../lib/shelf';
  import { Icon, StackCover, StatusLine } from '../../lib/ui';

  interface Props {
    kind: 'series' | 'collection';
    title: string;
    info: StackTileInfo;
    density?: ShelfDensity;
    primaryCoverSrc: string | null;
    secondaryCoverSrc: string | null;
    href: string | null;
    choosing?: boolean;
    chosenCount?: number;
    totalCount?: number;
    onOpen: () => void;
    onToggleChoose?: () => void;
    onPrimaryCoverError?: () => void;
    onSecondaryCoverError?: () => void;
  }

  let {
    kind,
    title,
    info,
    density = 'compact',
    primaryCoverSrc,
    secondaryCoverSrc,
    href,
    choosing = false,
    chosenCount = 0,
    totalCount = 0,
    onOpen,
    onToggleChoose,
    onPrimaryCoverError,
    onSecondaryCoverError,
  }: Props = $props();

  let allChosen = $derived(choosing && totalCount > 0 && chosenCount >= totalCount);
  let partlyChosen = $derived(choosing && chosenCount > 0 && chosenCount < totalCount);
  let chosenMeta = $derived(
    choosing && chosenCount > 0 && totalCount > 0 ? `${chosenCount} of ${totalCount} chosen` : ''
  );
  let ariaChecked = $derived<'true' | 'mixed' | 'false'>(
    allChosen ? 'true' : partlyChosen ? 'mixed' : 'false'
  );
  let ariaLabel = $derived(
    choosing
      ? chosenMeta
        ? `${title}, ${chosenMeta}`
        : [title, info.countMeta].filter(Boolean).join(', ')
      : [title, info.countMeta, info.statusText].filter(Boolean).join(', ')
  );

  function handleLinkClick(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpen();
  }
</script>

{#snippet tileInner()}
  <span class="stack-tile-cover" aria-hidden="true">
    <StackCover
      primarySrc={primaryCoverSrc}
      secondarySrc={secondaryCoverSrc}
      {title}
      {kind}
      decorative
      hoverZoom={!choosing}
      onerrorPrimary={onPrimaryCoverError}
      onerrorSecondary={onSecondaryCoverError}
    />
    {#if choosing}
      <span class="stack-tile-check">
        {#if allChosen}
          <Icon name="check" size="sm" />
        {:else if partlyChosen}
          <span class="stack-tile-dash"></span>
        {/if}
      </span>
    {/if}
  </span>

  <span class="stack-tile-title" aria-hidden="true">{title}</span>

  {#if chosenMeta}
    <span class="stack-tile-count stack-tile-count-chosen" aria-hidden="true">
      {chosenMeta}
    </span>
  {:else}
    <span class="stack-tile-count stack-tile-count-compact" aria-hidden="true">
      {info.compactCountMeta}
    </span>
    <span class="stack-tile-count stack-tile-count-full" aria-hidden="true">
      {info.countMeta}
    </span>
  {/if}

  {#if info.statusText && info.statusIcon}
    <span class="stack-tile-status" aria-hidden="true">
      <StatusLine icon={info.statusIcon} text={info.statusText} />
    </span>
  {/if}
{/snippet}

{#if choosing}
  <button
    type="button"
    role="checkbox"
    aria-checked={ariaChecked}
    class={[
      'stack-tile',
      'stack-tile-choosing',
      { 'stack-tile-comfortable': density === 'comfortable' },
    ]}
    aria-label={ariaLabel}
    onclick={() => onToggleChoose?.()}
  >
    {@render tileInner()}
  </button>
{:else if href}
  <a
    {href}
    class={['stack-tile', { 'stack-tile-comfortable': density === 'comfortable' }]}
    aria-label={ariaLabel}
    onclick={handleLinkClick}
  >
    {@render tileInner()}
  </a>
{:else}
  <button
    type="button"
    class={['stack-tile', { 'stack-tile-comfortable': density === 'comfortable' }]}
    aria-label={ariaLabel}
    onclick={onOpen}
  >
    {@render tileInner()}
  </button>
{/if}

<style>
  .stack-tile {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    min-width: 0;
    width: 100%;
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    text-align: left;
    text-decoration: none;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .stack-tile-choosing {
    scroll-margin-top: calc(var(--topbar-height) + var(--space-4));
    scroll-margin-bottom: calc(
      var(--tabbar-height) + var(--space-14) + var(--space-8) + env(safe-area-inset-bottom, 0px)
    );
  }

  .stack-tile:active {
    opacity: var(--opacity-press);
  }

  .stack-tile:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .stack-tile-cover {
    position: relative;
    display: block;
    width: 100%;
  }

  .stack-tile-check {
    position: absolute;
    top: var(--space-4);
    right: var(--space-2);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: var(--space-6);
    height: var(--space-6);
    border-radius: var(--radius-sm);
    background: var(--color-surface);
    color: var(--color-ink);
    border: var(--border-hairline) solid var(--color-line-strong);
    box-shadow: var(--shadow-overlay);
    pointer-events: none;
  }

  .stack-tile-dash {
    width: var(--space-3);
    height: var(--border-indicator);
    background: currentColor;
  }

  .stack-tile-title {
    margin: var(--space-2) 0 0;
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 2;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .stack-tile-comfortable .stack-tile-title {
    font-size: var(--text-sm);
  }

  .stack-tile-count {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .stack-tile-count-chosen {
    display: block;
    color: var(--color-ink);
    font-weight: var(--weight-medium);
  }

  .stack-tile-count-compact {
    display: block;
  }

  .stack-tile-count-full {
    display: none;
  }

  .stack-tile-comfortable .stack-tile-count-compact {
    display: none;
  }

  .stack-tile-comfortable .stack-tile-count-full {
    display: block;
  }

  .stack-tile-status {
    margin: var(--space-1) 0 0;
    display: block;
    min-width: 0;
  }

  .stack-tile-status :global(.vv-status) {
    align-items: flex-start;
  }

  .stack-tile-status :global(.vv-status svg) {
    margin-top: var(--focus-offset);
    flex-shrink: 0;
  }

  .stack-tile-status :global(.vv-status-text) {
    white-space: normal;
    overflow: visible;
    text-overflow: clip;
    overflow-wrap: break-word;
  }

  @media (min-width: 640px) {
    .stack-tile-title {
      font-size: var(--text-sm);
    }

    .stack-tile-count-compact {
      display: none;
    }

    .stack-tile-count-full {
      display: block;
    }
  }

  @media (min-width: 960px) {
    .stack-tile-choosing {
      scroll-margin-bottom: calc(
        var(--space-14) + var(--space-8) + env(safe-area-inset-bottom, 0px)
      );
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .stack-tile:hover .stack-tile-title {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .stack-tile {
      transition-duration: 0.01ms;
    }
  }
</style>
