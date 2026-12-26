<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    title: string;
    subtitle?: string;
    meta?: string;
    metaMono?: boolean;
    href?: string;
    download?: boolean | string;
    target?: string;
    rel?: string;
    disabled?: boolean;
    onclick?: (e: MouseEvent) => void;
    leading?: Snippet;
    trailing?: Snippet;
  }

  let {
    title,
    subtitle,
    meta,
    metaMono = false,
    href,
    download,
    target,
    rel,
    disabled = false,
    onclick,
    leading,
    trailing,
  }: Props = $props();

  let hasLeading = $derived(Boolean(leading));
  let hasRightCol = $derived(Boolean(trailing));
</script>

{#snippet rowContent()}
  {#if hasLeading}
    <span class="vv-row-leading">
      {#if leading}
        {@render leading()}
      {/if}
    </span>
  {/if}

  {#if hasRightCol}
    <span class="vv-row-body">
      <span class="vv-row-title">{title}</span>
      {#if subtitle}
        <span class="vv-row-sub">{subtitle}</span>
      {/if}
    </span>

    {#if trailing}
      <span class="vv-row-trailing">
        {@render trailing()}
      </span>
    {/if}
  {:else}
    <span class="vv-row-main">
      <span class="vv-row-body">
        <span class="vv-row-title">{title}</span>
        {#if subtitle}
          <span class="vv-row-sub">{subtitle}</span>
        {/if}
      </span>

      {#if meta}
        <span class={['vv-row-meta', { 'vv-row-meta-mono': metaMono }]}>{meta}</span>
      {/if}
    </span>
  {/if}
{/snippet}

{#if href && !disabled}
  <a
    class={[
      'vv-row',
      'vv-row-interactive',
      {
        'vv-row-with-leading': hasLeading,
        'vv-row-with-right': hasRightCol,
      },
    ]}
    {href}
    download={download === true ? '' : download || undefined}
    {target}
    {rel}
    {onclick}
  >
    {@render rowContent()}
  </a>
{:else if onclick}
  <button
    type="button"
    class={[
      'vv-row',
      'vv-row-interactive',
      {
        'vv-row-with-leading': hasLeading,
        'vv-row-with-right': hasRightCol,
      },
    ]}
    {disabled}
    {onclick}
  >
    {@render rowContent()}
  </button>
{:else}
  <div
    class={[
      'vv-row',
      {
        'vv-row-with-leading': hasLeading,
        'vv-row-with-right': hasRightCol,
      },
    ]}
  >
    {@render rowContent()}
  </div>
{/if}

<style>
  .vv-row {
    position: relative;
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    align-items: center;
    gap: var(--space-3);
    text-align: left;
    text-decoration: none;
  }

  .vv-row:last-child {
    border-bottom: 0;
  }

  .vv-row-with-right {
    grid-template-columns: minmax(0, 1fr) auto;
  }

  .vv-row-with-leading {
    grid-template-columns: var(--space-7) minmax(0, 1fr);
  }

  .vv-row-with-leading.vv-row-with-right {
    grid-template-columns: var(--space-7) minmax(0, 1fr) auto;
  }

  .vv-row-interactive {
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: background var(--duration-press) var(--ease-out);
  }

  .vv-row-interactive:active:not(:disabled) {
    background: var(--color-surface-subtle);
  }

  .vv-row-interactive:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .vv-row-interactive:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .vv-row-leading {
    display: inline-flex;
    align-items: center;
    justify-content: flex-start;
    color: var(--color-ink-tertiary);
    font-size: var(--text-xs);
  }

  .vv-row-main {
    min-width: 0;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    column-gap: var(--space-3);
    row-gap: var(--space-1);
  }

  .vv-row-body {
    min-width: 0;
    max-width: 100%;
    flex: 0 1 auto;
    display: flex;
    flex-direction: column;
  }

  .vv-row-title {
    display: block;
    font-size: var(--text-base);
    font-weight: var(--weight-regular);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    hyphens: none;
    overflow-wrap: normal;
    word-break: normal;
  }

  .vv-row-sub {
    display: block;
    margin-top: var(--space-1);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .vv-row-meta {
    flex: 0 0 auto;
    max-width: 100%;
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    font-variant-numeric: tabular-nums;
  }

  .vv-row-meta-mono {
    font-family: var(--font-mono);
  }

  .vv-row-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-row-interactive:hover:not(:disabled) {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-row-interactive {
      transition-duration: 0.01ms;
    }
  }
</style>
