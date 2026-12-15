<script lang="ts">
  import { Icon } from '../../lib/ui';

  interface Props {
    /** 1-based chapter index displayed padded to 2 digits when inactive. */
    index: number;
    title: string;
    durationText: string;
    monoDuration?: boolean;
    current?: boolean;
    earlier?: boolean;
    /** Amber narrator state wording shown under the title when current (e.g. "Paused at 12:40 of 17:35"). */
    stateLine?: string;
    /** 0..100 bottom amber hairline progress shown when current. */
    progressPct?: number;
    savedLocally?: boolean;
    unavailableText?: string;
    /** Renders an <a> when set; a <button> when onclick is set without href; a static <div> otherwise. */
    href?: string;
    disabled?: boolean;
    onclick?: (e: MouseEvent) => void;
  }

  let {
    index,
    title,
    durationText,
    monoDuration = false,
    current = false,
    earlier = false,
    stateLine = '',
    progressPct = 0,
    savedLocally = false,
    unavailableText = '',
    href,
    disabled = false,
    onclick,
  }: Props = $props();

  let idxLabel = $derived(String(index).padStart(2, '0'));
  let clampedPct = $derived(Math.max(0, Math.min(100, progressPct)));
</script>

{#snippet rowInner()}
  <span class={['ch-num', { 'ch-num-current': current }]} aria-hidden="true">
    {#if current}
      <Icon name="narrator" size="md" />
    {:else}
      {idxLabel}
    {/if}
  </span>

  <span class="ch-body">
    <span class={['ch-title', { 'ch-title-current': current, 'ch-title-earlier': earlier }]}>
      {title}
    </span>
    {#if stateLine}
      <span class="ch-state">{stateLine}</span>
    {/if}
    {#if unavailableText}
      <span class="ch-unavail">{unavailableText}</span>
    {/if}
  </span>

  <span class="ch-trailing">
    {#if savedLocally}
      <span class="ch-saved-mark" title="Saved offline">
        <Icon name="download" size="sm" label="Saved offline" />
      </span>
    {/if}
    <span class={['ch-dur', { 'ch-dur-mono': monoDuration }]}>
      {durationText}
    </span>
  </span>

  {#if current && clampedPct > 0}
    <span class="ch-progress" style={`width: ${clampedPct}%`} aria-hidden="true"></span>
  {/if}
{/snippet}

{#if href && !disabled}
  <a
    {href}
    class={['chapter-row', 'chapter-row-interactive', 'chapter-row-link', { 'is-current': current }]}
    aria-current={current ? 'location' : undefined}
    {onclick}
  >
    {@render rowInner()}
  </a>
{:else if onclick}
  <button
    type="button"
    class={[
      'chapter-row',
      'chapter-row-interactive',
      'chapter-row-btn',
      { 'is-current': current, 'is-unavailable': disabled },
    ]}
    aria-current={current ? 'true' : undefined}
    {disabled}
    onclick={disabled ? undefined : onclick}
  >
    {@render rowInner()}
  </button>
{:else}
  <div
    class={[
      'chapter-row',
      'chapter-row-static',
      { 'is-current': current, 'is-unavailable': Boolean(unavailableText) || disabled },
    ]}
    aria-disabled={Boolean(unavailableText) || disabled ? 'true' : undefined}
  >
    {@render rowInner()}
  </div>
{/if}

<style>
  .chapter-row {
    position: relative;
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3);
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    display: grid;
    grid-template-columns: var(--space-7) minmax(0, 1fr) auto;
    align-items: center;
    gap: var(--space-3);
    text-align: left;
    text-decoration: none;
  }

  .chapter-row-interactive {
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: background var(--duration-press) var(--ease-out);
  }

  .chapter-row-interactive:active:not(:disabled) {
    background: var(--color-surface-subtle);
  }

  .chapter-row-interactive:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: calc(var(--focus-offset) * -1);
    border-radius: var(--radius-sm);
  }

  .chapter-row-btn:disabled {
    cursor: not-allowed;
  }

  .chapter-row.is-unavailable {
    opacity: var(--opacity-disabled);
  }

  .ch-num {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
    display: inline-flex;
    align-items: center;
    justify-content: flex-start;
  }

  /* Narrator position mark — the only amber permitted in the chapter index. */
  .ch-num-current {
    color: var(--color-narrator);
  }

  .ch-body {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ch-title {
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .ch-title-current {
    font-weight: var(--weight-semibold);
  }

  .ch-title-earlier {
    color: var(--color-ink-secondary);
  }

  .ch-state {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-narrator);
    font-variant-numeric: tabular-nums;
  }

  .ch-unavail {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .ch-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  .ch-saved-mark {
    display: inline-flex;
    align-items: center;
    color: var(--color-ink-tertiary);
  }

  .ch-dur {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    white-space: nowrap;
  }

  .ch-dur-mono {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  /* Active chapter progress hairline anchored cleanly along the bottom border. */
  .ch-progress {
    position: absolute;
    left: 0;
    bottom: calc(var(--border-hairline) * -1);
    height: var(--border-indicator);
    background: var(--color-narrator);
    pointer-events: none;
  }

  @media (min-width: 640px) {
    .chapter-row {
      padding: var(--space-3) var(--space-4);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .chapter-row-interactive:hover:not(:disabled) {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .chapter-row-interactive {
      transition-duration: 0.01ms;
    }
  }
</style>
