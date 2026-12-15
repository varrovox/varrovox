<script lang="ts">
  import Icon from './Icon.svelte';
  import type { IconName } from './icons';

  type Variant = 'secondary' | 'ghost' | 'danger';

  interface Props {
    icon: IconName;
    /** Required accessible name for icon-only controls. */
    label: string;
    variant?: Variant;
    size?: 'sm' | 'md' | 'lg';
    href?: string;
    type?: 'button' | 'submit' | 'reset';
    disabled?: boolean;
    pressed?: boolean;
    expanded?: boolean;
    controls?: string;
    title?: string;
    onclick?: (e: MouseEvent) => void;
  }

  let {
    icon,
    label,
    variant = 'ghost',
    size = 'md',
    href,
    type = 'button',
    disabled = false,
    pressed,
    expanded,
    controls,
    title,
    onclick,
  }: Props = $props();

  let tooltip = $derived(title ?? label);
</script>

{#if href && !disabled}
  <a
    class={['vv-icon-btn', `vv-icon-btn-${variant}`]}
    {href}
    aria-label={label}
    title={tooltip}
    {onclick}
  >
    <Icon name={icon} {size} />
  </a>
{:else}
  <button
    class={['vv-icon-btn', `vv-icon-btn-${variant}`]}
    {type}
    {disabled}
    aria-label={label}
    aria-pressed={pressed}
    aria-expanded={expanded}
    aria-controls={controls}
    title={tooltip}
    {onclick}
  >
    <Icon name={icon} {size} />
  </button>
{/if}

<style>
  .vv-icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    width: var(--tap-min);
    height: var(--tap-min);
    padding: 0;
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid transparent;
    background: transparent;
    color: var(--color-ink-secondary);
    text-decoration: none;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      color var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }

  .vv-icon-btn-secondary {
    border-color: var(--color-line-strong);
    color: var(--color-ink);
  }

  .vv-icon-btn-danger {
    border-color: var(--color-danger-line);
    color: var(--color-danger);
  }

  .vv-icon-btn:active:not(:disabled) {
    transform: scale(var(--press-scale));
  }

  .vv-icon-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .vv-icon-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-icon-btn:hover:not(:disabled) {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }

    .vv-icon-btn-secondary:hover:not(:disabled) {
      border-color: var(--color-ink-tertiary);
    }

    .vv-icon-btn-danger:hover:not(:disabled) {
      background: var(--color-danger-bg);
      border-color: var(--color-danger);
      color: var(--color-danger);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-icon-btn {
      transition-duration: 0.01ms;
    }

    .vv-icon-btn:active:not(:disabled) {
      transform: none;
    }
  }
</style>
