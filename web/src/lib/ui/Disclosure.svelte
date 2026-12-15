<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from './Icon.svelte';

  interface Props {
    /** Required accessible summary label. */
    label: string;
    open?: boolean;
    children: Snippet;
  }

  let { label, open = $bindable(false), children }: Props = $props();
</script>

<details class="vv-disclosure" bind:open>
  <summary class="vv-disclosure-summary">
    <span>{label}</span>
    <span class="vv-disclosure-chevron" aria-hidden="true">
      <Icon name="chevron-down" size="sm" />
    </span>
  </summary>
  <div class="vv-disclosure-body">
    {@render children()}
  </div>
</details>

<style>
  .vv-disclosure {
    min-width: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .vv-disclosure:last-child {
    border-bottom: 0;
  }

  .vv-disclosure-summary {
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    cursor: pointer;
    list-style: none;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .vv-disclosure-summary::-webkit-details-marker {
    display: none;
  }

  .vv-disclosure-summary:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .vv-disclosure-chevron {
    display: inline-flex;
    flex-shrink: 0;
    transition: transform var(--duration-ui) var(--ease-out);
  }

  .vv-disclosure[open] > .vv-disclosure-summary .vv-disclosure-chevron {
    transform: rotate(180deg);
  }

  .vv-disclosure-body {
    padding: var(--space-1) 0 var(--space-4);
  }

  .vv-disclosure:last-child .vv-disclosure-body {
    padding-bottom: 0;
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-disclosure-summary:hover {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-disclosure-summary,
    .vv-disclosure-chevron {
      transition-duration: 0.01ms;
    }
  }
</style>
