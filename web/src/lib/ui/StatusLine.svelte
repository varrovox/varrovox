<script lang="ts">
  import Icon from './Icon.svelte';
  import type { IconName } from './icons';

  interface Props {
    icon: IconName;
    /** Full status label (used in comfortable and >=640px tiles). */
    text: string;
    /** Optional shorter status label when compact is true. */
    compactText?: string;
    compact?: boolean;
  }

  let { icon, text, compactText, compact = false }: Props = $props();

  let displayText = $derived(compact && compactText ? compactText : text);
</script>

<span class="vv-status" title={compact && compactText ? text : undefined}>
  <Icon name={icon} size="sm" />
  <span class="vv-status-text">{displayText}</span>
</span>

<style>
  .vv-status {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    min-width: 0;
    max-width: 100%;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .vv-status-text {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }
</style>
