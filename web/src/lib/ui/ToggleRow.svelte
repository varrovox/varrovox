<script lang="ts">
  interface Props {
    /** Required accessible switch label. */
    label: string;
    hint?: string;
    checked?: boolean;
    /** When true, the parent owns `checked` and ToggleRow does not flip it optimistically. */
    controlled?: boolean;
    disabled?: boolean;
    /** Keeps the switch focusable while an async save runs (`aria-disabled` + `aria-busy`). */
    busy?: boolean;
    onchange?: (checked: boolean) => void;
  }

  let {
    label,
    hint,
    checked = $bindable(false),
    controlled = false,
    disabled = false,
    busy = false,
    onchange,
  }: Props = $props();

  const uid = $props.id();
  const labelId = `${uid}-label`;
  const hintId = `${uid}-hint`;
  let isBlocked = $derived(disabled || busy);

  function toggle() {
    if (isBlocked) return;
    const next = !checked;
    if (!controlled) {
      checked = next;
    }
    onchange?.(next);
  }
</script>

<button
  type="button"
  role="switch"
  class="vv-toggle-row"
  aria-checked={checked}
  aria-labelledby={labelId}
  aria-describedby={hint ? hintId : undefined}
  {disabled}
  aria-disabled={busy && !disabled ? 'true' : undefined}
  aria-busy={busy ? 'true' : undefined}
  onclick={toggle}
>
  <span class="vv-toggle-copy">
    <span id={labelId} class="vv-toggle-label">{label}</span>
    {#if hint}
      <span id={hintId} class="vv-toggle-hint">{hint}</span>
    {/if}
  </span>
  <span class={['vv-toggle-track', { 'vv-toggle-track-on': checked }]} aria-hidden="true">
    <span class="vv-toggle-thumb"></span>
  </span>
</button>

<style>
  .vv-toggle-row {
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-4);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: background var(--duration-press) var(--ease-out);
  }

  .vv-toggle-row:last-child {
    border-bottom: 0;
  }

  .vv-toggle-row:active:not(:disabled):not([aria-disabled='true']) {
    background: var(--color-surface-subtle);
  }

  .vv-toggle-row:disabled,
  .vv-toggle-row[aria-disabled='true'] {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .vv-toggle-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .vv-toggle-copy {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .vv-toggle-label {
    font-size: var(--text-base);
    font-weight: var(--weight-regular);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .vv-toggle-hint {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .vv-toggle-track {
    position: relative;
    flex-shrink: 0;
    width: var(--space-10);
    height: var(--space-6);
    border-radius: var(--radius-lg);
    background: var(--color-surface-subtle);
    border: var(--border-hairline) solid var(--color-line-strong);
    display: inline-flex;
    align-items: center;
    padding: var(--space-1);
    transition:
      background var(--duration-ui) var(--ease-out),
      border-color var(--duration-ui) var(--ease-out);
  }

  .vv-toggle-track-on {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
  }

  .vv-toggle-thumb {
    width: var(--space-4);
    height: var(--space-4);
    border-radius: var(--radius-lg);
    background: var(--color-ink-secondary);
    transition:
      transform var(--duration-ui) var(--ease-out),
      background var(--duration-ui) var(--ease-out);
  }

  .vv-toggle-track-on .vv-toggle-thumb {
    transform: translateX(var(--space-4));
    background: var(--color-btn-ink);
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-toggle-row:hover:not(:disabled):not([aria-disabled='true']) {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-toggle-row,
    .vv-toggle-track,
    .vv-toggle-thumb {
      transition-duration: 0.01ms;
    }
  }
</style>
