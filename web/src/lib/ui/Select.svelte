<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from './Icon.svelte';

  export interface SelectOption {
    value: string;
    label: string;
    disabled?: boolean;
  }

  interface Props {
    /** Required accessible label wired to the select via for/id. */
    label: string;
    hideLabel?: boolean;
    value?: string;
    id?: string;
    name?: string;
    hint?: string;
    error?: string;
    options?: readonly SelectOption[];
    disabled?: boolean;
    required?: boolean;
    autofocus?: boolean;
    onchange?: (e: Event) => void;
    children?: Snippet;
  }

  let {
    label,
    hideLabel = false,
    value = $bindable(''),
    id,
    name,
    hint,
    error,
    options = [],
    disabled = false,
    required = false,
    autofocus = false,
    onchange,
    children,
  }: Props = $props();

  const uid = $props.id();

  let controlId = $derived(id ?? `${uid}-select`);
  let hintId = `${uid}-hint`;
  let errorId = `${uid}-error`;
  let describedBy = $derived(
    [hint ? hintId : null, error ? errorId : null].filter(Boolean).join(' ') || undefined
  );
</script>

<div class="vv-select-field">
  <label class={['vv-select-label', { 'vv-sr-only': hideLabel }]} for={controlId}>
    {label}
  </label>

  <div class="vv-select-wrap">
    <!-- svelte-ignore a11y_autofocus -->
    <select
      id={controlId}
      {name}
      class={['vv-select-control', { 'vv-select-error-border': Boolean(error) }]}
      bind:value
      {disabled}
      {required}
      autofocus={autofocus || undefined}
      aria-invalid={error ? 'true' : undefined}
      aria-describedby={describedBy}
      {onchange}
    >
      {#if children}
        {@render children()}
      {:else}
        {#each options as opt (opt.value)}
          <option value={opt.value} disabled={opt.disabled}>{opt.label}</option>
        {/each}
      {/if}
    </select>
    <span class="vv-select-chevron" aria-hidden="true">
      <Icon name="chevron-down" size="sm" />
    </span>
  </div>

  {#if hint}
    <p id={hintId} class="vv-select-hint">{hint}</p>
  {/if}

  {#if error}
    <p id={errorId} class="vv-select-error" role="alert">{error}</p>
  {/if}
</div>

<style>
  .vv-select-field {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .vv-select-label {
    display: block;
    margin-bottom: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .vv-sr-only {
    position: absolute;
    width: var(--border-hairline);
    height: var(--border-hairline);
    padding: 0;
    margin: calc(var(--border-hairline) * -1);
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
    border: 0;
  }

  .vv-select-wrap {
    position: relative;
    display: flex;
    align-items: center;
    min-width: 0;
  }

  .vv-select-control {
    appearance: none;
    width: 100%;
    min-width: 0;
    min-height: var(--tap-min);
    padding: 0 var(--space-8) 0 var(--space-3);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    cursor: pointer;
    touch-action: manipulation;
    transition:
      border-color var(--duration-ui) var(--ease-out),
      background var(--duration-ui) var(--ease-out);
  }

  .vv-select-chevron {
    position: absolute;
    right: var(--space-3);
    display: inline-flex;
    color: var(--color-ink-secondary);
    pointer-events: none;
  }

  .vv-select-control:focus {
    border-color: var(--color-ink);
    background: var(--color-surface);
  }

  .vv-select-control:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .vv-select-control:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .vv-select-error-border {
    border-color: var(--color-danger);
  }

  .vv-select-hint {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .vv-select-error {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }

  @media (min-width: 960px) {
    .vv-select-control {
      font-size: var(--text-sm);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-select-control:hover:not(:disabled):not(:focus) {
      border-color: var(--color-line-strong);
    }

    .vv-select-error-border:hover:not(:disabled):not(:focus) {
      border-color: var(--color-danger);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-select-control {
      transition-duration: 0.01ms;
    }
  }
</style>
