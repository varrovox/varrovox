<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { JobRow } from '../lib/api';
  import { ProgressBar } from '../lib/ui';

  interface Props {
    job: JobRow;
    fallbackMessage: string;
    label?: string;
    queuedMessage?: string;
    actions?: Snippet;
  }

  let {
    job,
    fallbackMessage,
    label,
    queuedMessage,
    actions,
  }: Props = $props();

  let isQueued = $derived(job.status === 'queued');
  let rawPct = $derived(Math.max(0, Math.min(100, Math.round(job.progress_pct || 0))));
  let indeterminate = $derived(isQueued || rawPct <= 0);
  let message = $derived(
    isQueued && queuedMessage ? queuedMessage : job.progress_msg || fallbackMessage
  );
  let ariaLabel = $derived(label || message);
</script>

<div class="jpc-root" role="status" aria-live="polite">
  <div class="jpc-head">
    <span class="jpc-msg">{message}</span>
    {#if !indeterminate}
      <span class="jpc-pct">{rawPct}%</span>
    {/if}
  </div>
  <ProgressBar value={rawPct} {indeterminate} tone="neutral" label={ariaLabel} />
  {#if actions}
    <div class="jpc-actions">
      {@render actions()}
    </div>
  {/if}
</div>

<style>
  .jpc-root {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    min-width: 0;
  }

  .jpc-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .jpc-msg {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .jpc-pct {
    flex-shrink: 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .jpc-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-top: var(--space-1);
  }
</style>
