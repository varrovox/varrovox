<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from './Icon.svelte';
  import type { IconName } from './icons';

  type Variant = 'primary' | 'secondary' | 'ghost' | 'danger';

  interface Props {
    variant?: Variant;
    icon?: IconName;
    iconPosition?: 'start' | 'end';
    iconSize?: 'sm' | 'md';
    fullWidth?: boolean;
    href?: string;
    download?: string | boolean;
    target?: string;
    rel?: string;
    type?: 'button' | 'submit' | 'reset';
    disabled?: boolean;
    busy?: boolean;
    pressed?: boolean;
    expanded?: boolean;
    controls?: string;
    ariaLabel?: string;
    title?: string;
    onclick?: (e: MouseEvent) => void;
    children: Snippet;
  }

  let {
    variant = 'secondary',
    icon,
    iconPosition = 'start',
    iconSize = 'md',
    fullWidth = false,
    href,
    download,
    target,
    rel,
    type = 'button',
    disabled = false,
    busy = false,
    pressed,
    expanded,
    controls,
    ariaLabel,
    title,
    onclick,
    children,
  }: Props = $props();

  let el = $state<HTMLAnchorElement | HTMLButtonElement | null>(null);
  let isBlocked = $derived(disabled || busy);
  let downloadAttr = $derived(download === true ? '' : download === false ? undefined : download);
  let resolvedRel = $derived(target === '_blank' && !rel ? 'noopener noreferrer' : rel);

  function handleClick(e: MouseEvent) {
    if (isBlocked) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    onclick?.(e);
  }

  export function focus(options?: FocusOptions) {
    el?.focus(options);
  }
</script>

{#if href && !isBlocked}
  <a
    bind:this={el}
    class={['vv-btn', `vv-btn-${variant}`, { 'vv-btn-full': fullWidth }]}
    {href}
    download={downloadAttr}
    {target}
    rel={resolvedRel}
    aria-label={ariaLabel}
    {title}
    onclick={handleClick}
  >
    {#if icon && iconPosition === 'start'}
      <Icon name={icon} size={iconSize} />
    {/if}
    <span>{@render children()}</span>
    {#if icon && iconPosition === 'end'}
      <Icon name={icon} size={iconSize} />
    {/if}
  </a>
{:else}
  <button
    bind:this={el}
    class={['vv-btn', `vv-btn-${variant}`, { 'vv-btn-full': fullWidth }]}
    {type}
    {disabled}
    aria-disabled={busy && !disabled ? 'true' : undefined}
    aria-busy={busy ? 'true' : undefined}
    aria-label={ariaLabel}
    {title}
    aria-pressed={pressed}
    aria-expanded={expanded}
    aria-controls={controls}
    onclick={handleClick}
  >
    {#if icon && iconPosition === 'start'}
      <Icon name={icon} size={iconSize} />
    {/if}
    <span>{@render children()}</span>
    {#if icon && iconPosition === 'end'}
      <Icon name={icon} size={iconSize} />
    {/if}
  </button>
{/if}

<style>
  .vv-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-4);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line-strong);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    text-decoration: none;
    cursor: pointer;
    white-space: nowrap;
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

  .vv-btn-full {
    width: 100%;
  }

  .vv-btn-primary {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
    color: var(--color-btn-ink);
    font-weight: var(--weight-semibold);
  }

  .vv-btn-ghost {
    border-color: transparent;
    color: var(--color-ink-secondary);
    padding: 0 var(--space-3);
  }

  .vv-btn-danger {
    border-color: var(--color-danger-line);
    color: var(--color-danger);
  }

  .vv-btn:active:not(:disabled):not([aria-disabled='true']) {
    transform: scale(var(--press-scale));
  }

  .vv-btn:disabled,
  .vv-btn[aria-disabled='true'] {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .vv-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-btn:hover:not(:disabled):not([aria-disabled='true']) {
      background: var(--color-surface-subtle);
      border-color: var(--color-ink-tertiary);
    }

    .vv-btn-primary:hover:not(:disabled):not([aria-disabled='true']) {
      background: var(--color-btn-bg-hover);
      border-color: var(--color-btn-bg-hover);
    }

    .vv-btn-ghost:hover:not(:disabled):not([aria-disabled='true']) {
      background: var(--color-surface-subtle);
      border-color: transparent;
      color: var(--color-ink);
    }

    .vv-btn-danger:hover:not(:disabled):not([aria-disabled='true']) {
      background: var(--color-danger-bg);
      border-color: var(--color-danger);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-btn {
      transition-duration: 0.01ms;
    }

    .vv-btn:active:not(:disabled):not([aria-disabled='true']) {
      transform: none;
    }
  }
</style>
