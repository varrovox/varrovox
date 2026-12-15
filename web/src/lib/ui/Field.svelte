<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from './Icon.svelte';
  import type { IconName } from './icons';

  export interface FieldOption {
    value: string;
    label: string;
    disabled?: boolean;
  }

  type InputType = 'text' | 'search' | 'number' | 'email' | 'url' | 'password';
  type InputMode = 'none' | 'text' | 'decimal' | 'numeric' | 'tel' | 'search' | 'email' | 'url';
  type EnterKeyHint = 'enter' | 'done' | 'go' | 'next' | 'previous' | 'search' | 'send';

  interface Props {
    /** Required accessible label wired to the control via for/id. */
    label: string;
    hideLabel?: boolean;
    as?: 'input' | 'select' | 'textarea';
    value?: string;
    id?: string;
    name?: string;
    type?: InputType;
    placeholder?: string;
    hint?: string;
    error?: string;
    options?: readonly FieldOption[];
    leadingIcon?: IconName;
    mono?: boolean;
    rows?: number;
    disabled?: boolean;
    readonly?: boolean;
    required?: boolean;
    /** Opt-in autofocus for the primary input inside a modal dialog. */
    autofocus?: boolean;
    min?: string | number;
    max?: string | number;
    step?: string | number;
    maxlength?: number;
    inputmode?: InputMode;
    enterkeyhint?: EnterKeyHint;
    autocomplete?: AutoFill;
    /** Optional `<datalist>` id for input suggestions. */
    list?: string;
    oninput?: (e: Event) => void;
    onchange?: (e: Event) => void;
    onkeydown?: (e: KeyboardEvent) => void;
    /** Optional trailing control (e.g. Browse or Add button) aligned with the input above hint/error. */
    action?: Snippet;
    children?: Snippet;
  }

  let {
    label,
    hideLabel = false,
    as = 'input',
    value = $bindable(''),
    id,
    name,
    type = 'text',
    placeholder,
    hint,
    error,
    options = [],
    leadingIcon,
    mono = false,
    rows = 3,
    disabled = false,
    readonly = false,
    required = false,
    autofocus = false,
    min,
    max,
    step,
    maxlength,
    inputmode,
    enterkeyhint,
    autocomplete,
    list,
    oninput,
    onchange,
    onkeydown,
    action,
    children,
  }: Props = $props();

  const uid = $props.id();

  let controlId = $derived(id ?? `${uid}-control`);
  let hintId = `${uid}-hint`;
  let errorId = `${uid}-error`;
  let describedBy = $derived(
    [hint ? hintId : null, error ? errorId : null].filter(Boolean).join(' ') || undefined
  );
</script>

<div class="vv-field">
  <label class={['vv-label', { 'vv-sr-only': hideLabel }]} for={controlId}>
    {label}
  </label>

  <div class={['vv-field-row', { 'vv-field-row-with-action': Boolean(action) }]}>
    <div class="vv-control-wrap">
      {#if leadingIcon && as === 'input'}
      <span class="vv-leading-icon" aria-hidden="true">
        <Icon name={leadingIcon} size="md" />
      </span>
    {/if}

    {#if as === 'select'}
      <!-- svelte-ignore a11y_autofocus -->
      <select
        id={controlId}
        {name}
        class={['vv-control', 'vv-select', { 'vv-mono': mono, 'vv-error-border': Boolean(error) }]}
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
    {:else if as === 'textarea'}
      <!-- svelte-ignore a11y_autofocus -->
      <textarea
        id={controlId}
        {name}
        class={['vv-control', 'vv-textarea', { 'vv-mono': mono, 'vv-error-border': Boolean(error) }]}
        bind:value
        {rows}
        {placeholder}
        {disabled}
        {readonly}
        {required}
        autofocus={autofocus || undefined}
        {maxlength}
        {enterkeyhint}
        aria-invalid={error ? 'true' : undefined}
        aria-describedby={describedBy}
        {oninput}
        {onchange}
        {onkeydown}
      ></textarea>
    {:else}
      <!-- svelte-ignore a11y_autofocus -->
      <input
        id={controlId}
        {name}
        {type}
        class={[
          'vv-control',
          {
            'vv-with-leading': Boolean(leadingIcon),
            'vv-mono': mono,
            'vv-error-border': Boolean(error),
          },
        ]}
        bind:value
        {placeholder}
        {disabled}
        {readonly}
        {required}
        autofocus={autofocus || undefined}
        {min}
        {max}
        {step}
        {maxlength}
        {inputmode}
        {enterkeyhint}
        {autocomplete}
        {list}
        aria-invalid={error ? 'true' : undefined}
        aria-describedby={describedBy}
        {oninput}
        {onchange}
        {onkeydown}
      />
      {/if}
    </div>
    {#if action}
      <div class="vv-field-action">
        {@render action()}
      </div>
    {/if}
  </div>

  {#if hint}
    <p id={hintId} class="vv-hint">{hint}</p>
  {/if}

  {#if error}
    <p id={errorId} class="vv-error" role="alert">{error}</p>
  {/if}
</div>

<style>
  .vv-field {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .vv-label {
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

  .vv-field-row {
    min-width: 0;
  }

  .vv-field-row-with-action {
    display: flex;
    align-items: center;
    gap: var(--space-2);
  }

  .vv-field-action {
    flex-shrink: 0;
  }

  .vv-control-wrap {
    position: relative;
    flex: 1 1 auto;
    display: flex;
    align-items: center;
    min-width: 0;
  }

  .vv-leading-icon {
    position: absolute;
    left: var(--space-3);
    display: inline-flex;
    color: var(--color-ink-tertiary);
    pointer-events: none;
  }

  .vv-control {
    width: 100%;
    min-width: 0;
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    caret-color: var(--color-ink);
    transition:
      border-color var(--duration-ui) var(--ease-out),
      background var(--duration-ui) var(--ease-out);
  }

  .vv-with-leading {
    padding-left: var(--space-10);
  }

  .vv-select {
    appearance: none;
    padding-right: var(--space-8);
    cursor: pointer;
    touch-action: manipulation;
  }

  .vv-select-chevron {
    position: absolute;
    right: var(--space-3);
    display: inline-flex;
    color: var(--color-ink-secondary);
    pointer-events: none;
  }

  .vv-textarea {
    min-height: var(--textarea-min-h);
    padding: var(--space-3);
    resize: vertical;
  }

  .vv-mono {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .vv-control::placeholder {
    color: var(--color-ink-tertiary);
  }

  .vv-control::-webkit-search-cancel-button,
  .vv-control::-webkit-search-decoration {
    -webkit-appearance: none;
    appearance: none;
  }

  .vv-control:focus {
    border-color: var(--color-ink);
    background: var(--color-surface);
  }

  .vv-control:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .vv-control:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .vv-error-border {
    border-color: var(--color-danger);
  }

  .vv-hint {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .vv-error {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }

  @media (min-width: 960px) {
    .vv-control {
      font-size: var(--text-sm);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .vv-control:hover:not(:disabled):not(:focus) {
      border-color: var(--color-line-strong);
    }

    .vv-error-border:hover:not(:disabled):not(:focus) {
      border-color: var(--color-danger);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vv-control {
      transition-duration: 0.01ms;
    }
  }
</style>
