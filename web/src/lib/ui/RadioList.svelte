<script lang="ts">
  import Icon from './Icon.svelte';

  export interface RadioOption {
    value: string;
    label: string;
    count?: number;
    hint?: string;
    disabled?: boolean;
  }

  interface Props {
    /** Required accessible group heading rendered as the fieldset legend. */
    legend: string;
    hideLegend?: boolean;
    hint?: string;
    options: readonly RadioOption[];
    value?: string;
    name?: string;
    layout?: 'list' | 'inline';
    onchange?: (value: string) => void;
  }

  let {
    legend,
    hideLegend = false,
    hint,
    options,
    value = $bindable(''),
    name,
    layout = 'list',
    onchange,
  }: Props = $props();

  const uid = $props.id();
  const hintId = `${uid}-hint`;
  let groupName = $derived(name ?? `${uid}-radio`);

  function handleSelect(next: string) {
    value = next;
    onchange?.(next);
  }
</script>

<fieldset class="vv-radio-group" aria-describedby={hint ? hintId : undefined}>
  <legend class={['vv-radio-legend', { 'vv-sr-only': hideLegend }]}>{legend}</legend>
  {#if hint}
    <p id={hintId} class="vv-radio-group-hint">{hint}</p>
  {/if}

  {#if layout === 'inline'}
    <div class="vv-radio-inline">
      {#each options as opt (opt.value)}
        <label
          class={[
            'vv-radio-seg',
            { 'vv-radio-seg-active': value === opt.value, 'vv-radio-disabled': opt.disabled },
          ]}
        >
          <input
            class="vv-radio-input"
            type="radio"
            name={groupName}
            value={opt.value}
            checked={value === opt.value}
            disabled={opt.disabled}
            onchange={() => handleSelect(opt.value)}
          />
          <span class="vv-radio-seg-label">{opt.label}</span>
          {#if typeof opt.count === 'number'}
            <span class="vv-radio-seg-count">{opt.count}</span>
          {/if}
        </label>
      {/each}
    </div>
  {:else}
    <div class="vv-radio-list">
      {#each options as opt (opt.value)}
        <label
          class={[
            'vv-radio-row',
            { 'vv-radio-row-active': value === opt.value, 'vv-radio-disabled': opt.disabled },
          ]}
        >
          <input
            class="vv-radio-input"
            type="radio"
            name={groupName}
            value={opt.value}
            checked={value === opt.value}
            disabled={opt.disabled}
            onchange={() => handleSelect(opt.value)}
          />
          <span class="vv-radio-copy">
            <span class="vv-radio-label">{opt.label}</span>
            {#if opt.hint}
              <span class="vv-radio-hint">{opt.hint}</span>
            {/if}
          </span>
          <span class="vv-radio-right">
            {#if typeof opt.count === 'number'}
              <span class="vv-radio-count">{opt.count}</span>
            {/if}
            <span class="vv-radio-mark" aria-hidden="true">
              {#if value === opt.value}
                <Icon name="check" size="sm" />
              {/if}
            </span>
          </span>
        </label>
      {/each}
    </div>
  {/if}
</fieldset>

<style>
  .vv-radio-group {
    margin: 0;
    padding: 0;
    border: 0;
    min-width: 0;
  }

  .vv-radio-legend {
    display: block;
    width: 100%;
    padding: 0;
    margin: 0 0 var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .vv-radio-group-hint {
    margin: calc(var(--space-1) * -1) 0 var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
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

  .vv-radio-input {
    position: absolute;
    opacity: 0;
    width: var(--border-hairline);
    height: var(--border-hairline);
    margin: 0;
    pointer-events: none;
  }

  /* List variant: hairline-divided 44px rows */
  .vv-radio-list {
    display: flex;
    flex-direction: column;
  }

  .vv-radio-row {
    position: relative;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    color: var(--color-ink);
    font-family: var(--font-sans);
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: background var(--duration-press) var(--ease-out);
  }

  .vv-radio-row:last-child {
    border-bottom: 0;
  }

  .vv-radio-row:active:not(.vv-radio-disabled) {
    background: var(--color-surface-subtle);
  }

  .vv-radio-row:has(.vv-radio-input:focus-visible) {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .vv-radio-copy {
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .vv-radio-label {
    font-size: var(--text-base);
    font-weight: var(--weight-regular);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .vv-radio-row-active .vv-radio-label {
    font-weight: var(--weight-semibold);
  }

  .vv-radio-hint {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .vv-radio-right {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    flex-shrink: 0;
  }

  .vv-radio-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .vv-radio-mark {
    width: var(--space-4);
    height: var(--space-4);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    color: var(--color-ink);
  }

  /* Inline variant: quiet neutral segmented bar for 2–3 choices */
  .vv-radio-inline {
    display: grid;
    grid-auto-flow: column;
    grid-auto-columns: minmax(0, 1fr);
    gap: var(--space-1);
    padding: var(--space-1);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface-subtle);
  }

  .vv-radio-seg {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-1);
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border-radius: var(--radius-sm);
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
    transition:
      background var(--duration-press) var(--ease-out),
      color var(--duration-press) var(--ease-out);
  }

  .vv-radio-seg-active {
    background: var(--color-btn-bg);
    color: var(--color-btn-ink);
    font-weight: var(--weight-semibold);
  }

  .vv-radio-seg:has(.vv-radio-input:focus-visible) {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .vv-radio-seg-count {
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .vv-radio-seg-active .vv-radio-seg-count {
    color: inherit;
    opacity: var(--opacity-press);
  }

  .vv-radio-disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-radio-row:hover:not(.vv-radio-disabled) {
      background: var(--color-surface-subtle);
    }

    .vv-radio-seg:hover:not(.vv-radio-seg-active):not(.vv-radio-disabled) {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-radio-row,
    .vv-radio-seg {
      transition-duration: 0.01ms;
    }
  }
</style>
