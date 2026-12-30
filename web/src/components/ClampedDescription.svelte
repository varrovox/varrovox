<script lang="ts">
  import { untrack } from 'svelte';
  import { measureClamp } from '../lib/clamp';

  interface Props {
    text: string;
    /** Number of lines to clamp when collapsed (default 4). */
    lines?: number;
    /** Optional bindable expanded state (e.g. for route view-state persistence). */
    expanded?: boolean;
    /** Optional initial overflow hint when restoring cached view state. */
    initialOverflows?: boolean;
    /** Optional key that resets expanded state when changed (e.g. entity slug or item id). */
    resetKey?: string;
    /** Typography variant: 'prose' (normal size, max-width prose) or 'compact' (smaller muted copy). */
    variant?: 'prose' | 'compact';
    onToggle?: (expanded: boolean) => void;
    onOverflowChange?: (overflows: boolean) => void;
  }

  let {
    text,
    lines = 4,
    expanded = $bindable(false),
    initialOverflows = false,
    resetKey,
    variant = 'prose',
    onToggle,
    onOverflowChange,
  }: Props = $props();

  let overflows = $state(untrack(() => initialOverflows));
  let lastResetKey: string | undefined = untrack(() => resetKey);
  let lastText = untrack(() => text);

  $effect(() => {
    const keyChanged = resetKey !== undefined && resetKey !== lastResetKey;
    const textChanged = lastText !== '' && text !== lastText;
    lastResetKey = resetKey;
    lastText = text;
    if (keyChanged || textChanged) {
      expanded = false;
      overflows = false;
    }
  });

  function toggle() {
    expanded = !expanded;
    onToggle?.(expanded);
  }
</script>

<div class="cd-root">
  <p
    class={[
      'cd-text',
      variant === 'compact' && 'cd-text-compact',
      { 'cd-clamped': !expanded },
    ]}
    style={`--cd-lines: ${lines}`}
    use:measureClamp={{
      text,
      expanded,
      onChange: (over) => {
        overflows = over;
        onOverflowChange?.(over);
      },
    }}
  >
    {text}
  </p>
  {#if overflows || expanded}
    <button
      type="button"
      class="cd-toggle"
      aria-expanded={expanded}
      onclick={toggle}
    >
      {expanded ? 'Show less' : 'Read more'}
    </button>
  {/if}
</div>

<style>
  .cd-root {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
  }

  .cd-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
    white-space: pre-line;
    overflow-wrap: anywhere;
  }

  .cd-text-compact {
    font-size: var(--text-sm);
  }

  .cd-clamped {
    display: -webkit-box;
    line-clamp: var(--cd-lines, 4);
    -webkit-line-clamp: var(--cd-lines, 4);
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .cd-toggle {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    margin: calc(var(--space-1) * -1) 0 calc(var(--space-2) * -1);
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    cursor: pointer;
    touch-action: manipulation;
  }

  .cd-toggle:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  @media (hover: hover) and (pointer: fine) {
    .cd-toggle:hover {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
