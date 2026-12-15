<script lang="ts">
  import { untrack } from 'svelte';
  import type { SeriesOrderPreview, SeriesOrderSuggestion } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    DEFAULT_ORGANIZE_LIST_LIMIT,
    formatOrderNumberDisplay,
    syncPreviewHasActionableChanges,
  } from '../../lib/organize';
  import { Button, Dialog, ToggleRow } from '../../lib/ui';

  interface Props {
    open?: boolean;
    seriesName: string;
    preview: SeriesOrderPreview | null;
    onApply: (applyYears: boolean) => void;
  }

  let {
    open = $bindable(false),
    seriesName,
    preview,
    onApply,
  }: Props = $props();

  let applyYears = $state(true);
  let expanded = $state(false);
  let wasOpen = false;

  $effect(() => {
    if (open && !wasOpen) {
      wasOpen = true;
      untrack(() => {
        applyYears = Boolean(preview && preview.changed_year_count > 0);
        expanded = false;
      });
    } else if (!open && wasOpen) {
      wasOpen = false;
    }
  });

  $effect(() => {
    if (!open) return;
    return pushBackLayer(() => {
      open = false;
    });
  });

  let summaryLine = $derived.by(() => {
    if (!preview) return '';
    const parts = [`${preview.matched_count} of ${preview.items.length} matched`];
    if (preview.changed_seq_count > 0) {
      parts.push(`${preview.changed_seq_count} renumbered`);
    }
    if (preview.changed_year_count > 0) {
      parts.push(
        `${preview.changed_year_count} year ${preview.changed_year_count === 1 ? 'update' : 'updates'}`
      );
    }
    if (preview.mismatch_count > 0) {
      parts.push(`${preview.mismatch_count} in another series`);
    }
    if (preview.unmatched_count > 0) {
      parts.push(`${preview.unmatched_count} not found`);
    }
    return parts.join(' · ');
  });

  let canApply = $derived(
    Boolean(preview && syncPreviewHasActionableChanges(preview, applyYears))
  );

  let visibleItems = $derived.by(() => {
    const items = preview?.items || [];
    if (expanded || items.length <= DEFAULT_ORGANIZE_LIST_LIMIT) return items;
    return items.slice(0, DEFAULT_ORGANIZE_LIST_LIMIT);
  });

  let hasMore = $derived(
    Boolean(preview && !expanded && preview.items.length > DEFAULT_ORGANIZE_LIST_LIMIT)
  );

  function noteForItem(item: SeriesOrderSuggestion): string {
    if (item.status === 'series_mismatch') {
      if (item.note) return item.note;
      if (item.matched_series) return `Listed under ${item.matched_series}`;
      return 'Listed under another series';
    }
    if (item.status === 'unmatched') {
      return item.note || 'Not found online';
    }
    return '';
  }

  function handleApplyClick() {
    if (!preview || !canApply) return;
    const includeYears = applyYears;
    open = false;
    onApply(includeYears);
  }
</script>

{#snippet dialogFooter()}
  <div class="sos-foot">
    <Button variant="ghost" onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" disabled={!canApply} onclick={handleApplyClick}>
      Apply to the list
    </Button>
  </div>
{/snippet}

<div class="sos-scope">
  <Dialog
    bind:open
    title="Order found online"
    subtitle={seriesName}
    placement="end"
    footer={dialogFooter}
  >
    {#if preview}
      <div class="sos-body">
        <p class="sos-summary">{summaryLine}</p>

        {#if preview.changed_year_count > 0}
          <div class="sos-toggle-wrap">
            <ToggleRow
              label="Also update years"
              hint={`${preview.changed_year_count} publication ${preview.changed_year_count === 1 ? 'year differs' : 'years differ'}`}
              bind:checked={applyYears}
            />
          </div>
        {/if}

        <div class="sos-list">
          {#each visibleItems as item (item.book_slug)}
            {@const seqDiff = Boolean(
              item.suggested_sequence &&
                Math.abs(item.suggested_sequence - item.current_sequence) > 0.001
            )}
            {@const yrDiff = Boolean(
              item.suggested_year && item.suggested_year !== (item.current_year || 0)
            )}
            {@const note = noteForItem(item)}
            <div class="sos-row">
              <div class="sos-main">
                <span class="sos-title">{item.title}</span>
                <span class="sos-meta">
                  <span class="sos-seq">
                    {#if seqDiff}
                      <span class="sos-old">{formatOrderNumberDisplay(item.current_sequence)}</span>
                      <span aria-hidden="true"> → </span>
                      <span class="sos-new">{formatOrderNumberDisplay(item.suggested_sequence)}</span>
                    {:else if item.suggested_sequence}
                      <span>{formatOrderNumberDisplay(item.suggested_sequence)}</span>
                    {:else}
                      <span>{formatOrderNumberDisplay(item.current_sequence)}</span>
                    {/if}
                  </span>
                  {#if yrDiff && applyYears}
                    <span aria-hidden="true"> · </span>
                    <span class="sos-yr">
                      <span class="sos-old">{item.current_year || '—'}</span>
                      <span aria-hidden="true"> → </span>
                      <span class="sos-new">{item.suggested_year}</span>
                    </span>
                  {:else if yrDiff}
                    <span aria-hidden="true"> · </span>
                    <span class="sos-yr">{item.current_year || '—'} (online: {item.suggested_year})</span>
                  {:else if item.current_year}
                    <span aria-hidden="true"> · </span>
                    <span class="sos-yr">{item.current_year}</span>
                  {/if}
                </span>
                {#if note}
                  <span class="sos-note">{note}</span>
                {/if}
              </div>
            </div>
          {/each}
        </div>

        {#if hasMore && preview}
          <div class="sos-more">
            <Button variant="secondary" onclick={() => (expanded = true)}>
              Show all {preview.items.length}
            </Button>
          </div>
        {/if}
      </div>
    {/if}
  </Dialog>
</div>

<style>
  .sos-scope {
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .sos-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .sos-summary {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .sos-toggle-wrap {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sos-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sos-row {
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .sos-row:last-child {
    border-bottom: 0;
  }

  .sos-main {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .sos-title {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .sos-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .sos-old {
    color: var(--color-ink-tertiary);
    text-decoration: line-through;
  }

  .sos-new {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  .sos-note {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .sos-more {
    display: flex;
    align-items: center;
  }

  .sos-foot {
    display: flex;
    flex-wrap: wrap;
    justify-content: flex-end;
    gap: var(--space-2);
  }
</style>
