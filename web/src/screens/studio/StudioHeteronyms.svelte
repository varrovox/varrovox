<script lang="ts">
  import { tick } from 'svelte';
  import type { ScanReport } from '../../lib/api';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import {
    formatOccurrencesCount,
    sliceStudioWindow,
    stripContextEllipses,
    STUDIO_PAGE_SIZE,
  } from '../../lib/studio';
  import { Button, Field, IconButton } from '../../lib/ui';
  import ScanRow from './ScanRow.svelte';

  type HeteronymItem = NonNullable<ScanReport['heteronyms']>[number];

  interface Props {
    scanned: boolean;
    scanBusy: boolean;
    items: readonly HeteronymItem[];
    totalBeforeFilter: number;
    query: string;
    preview: AudioPreviewController;
    onScan: () => void;
    onListen: (key: string, text: string) => void;
    onJumpToSentence: (chapterFile: string, segId: string | null) => void;
  }

  let {
    scanned,
    scanBusy,
    items,
    totalBeforeFilter,
    query = $bindable(''),
    preview,
    onScan,
    onListen,
    onJumpToSentence,
  }: Props = $props();

  let expanded = $state(false);
  let searchWrapEl = $state<HTMLDivElement | null>(null);

  async function clearQuery() {
    query = '';
    await tick();
    searchWrapEl?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true });
  }

  $effect(() => {
    void query;
    expanded = false;
  });

  let windowed = $derived(sliceStudioWindow(items, expanded, STUDIO_PAGE_SIZE));
</script>

{#if !scanned}
  <div class="sh-empty">
    <p class="sh-copy">Scan this book to find words with more than one pronunciation.</p>
    <Button variant="secondary" busy={scanBusy} onclick={onScan}>
      {scanBusy ? 'Scanning…' : 'Scan book'}
    </Button>
  </div>
{:else if totalBeforeFilter === 0}
  <p class="sh-copy sh-pad">No heteronyms found.</p>
{:else}
  <div class="sh-controls">
    <div class={['sh-search', { 'sh-search-clearable': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label="Filter heteronyms"
        hideLabel
        type="search"
        inputmode="search"
        leadingIcon="search"
        placeholder={`Filter ${totalBeforeFilter} heteronyms`}
        bind:value={query}
      />
      {#if query}
        <span class="sh-clear-btn">
          <IconButton icon="x" label="Clear filter" variant="ghost" onclick={() => void clearQuery()} />
        </span>
      {/if}
    </div>
  </div>

  {#if items.length === 0}
    <div class="sh-empty">
      <p class="sh-copy">No matching heteronyms.</p>
      <Button variant="ghost" onclick={() => void clearQuery()}>Clear filter</Button>
    </div>
  {:else}
    <div class="sh-groups">
      {#each windowed.visible as h (h.word)}
        <section class="sh-group" aria-label={h.word}>
          <h2 class="sh-word">{h.word}</h2>
          {#each h.variants as v, vIdx (`${h.word}:${v.phonemes}:${vIdx}`)}
            <div class="sh-variant">
              <div class="sh-variant-head">
                <span class="sh-phonemes" dir="ltr">/{v.phonemes}/</span>
                <span class="sh-count">{formatOccurrencesCount(v.count)}</span>
              </div>
              <div class="sh-occ-list">
                {#each v.occurrences.slice(0, 6) as occ, oIdx (`${h.word}:${vIdx}:${occ.chapter_file}:${occ.sentence_id || ''}:${oIdx}`)}
                  {@const key = `het:${h.word}:${vIdx}:${oIdx}`}
                  <ScanRow
                    meta={occ.sentence_id || occ.chapter_file}
                    metaMono
                    context={occ.context}
                    listenKey={key}
                    {preview}
                    actionLabel="Edit sentence"
                    onListen={() => onListen(key, stripContextEllipses(occ.context) || h.word)}
                    onAction={() => onJumpToSentence(occ.chapter_file, occ.sentence_id)}
                  />
                {/each}
              </div>
            </div>
          {/each}
        </section>
      {/each}
    </div>

    {#if windowed.hasMore}
      <div class="sh-more">
        <Button variant="secondary" onclick={() => (expanded = true)}>
          Show all {windowed.total}
        </Button>
      </div>
    {/if}
  {/if}
{/if}

<style>
  .sh-controls {
    padding: var(--space-4) 0 var(--space-2);
  }

  .sh-search {
    position: relative;
  }

  .sh-search-clearable :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .sh-search :global(.vv-control::-webkit-search-cancel-button),
  .sh-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .sh-clear-btn {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .sh-groups {
    display: flex;
    flex-direction: column;
  }

  .sh-group {
    padding: var(--space-5) 0 var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line-strong);
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    min-width: 0;
  }

  .sh-group:first-child {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sh-word {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .sh-variant {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .sh-variant-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
  }

  .sh-phonemes {
    font-family: var(--font-mono);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    user-select: text;
    -webkit-user-select: text;
    overflow-wrap: anywhere;
  }

  .sh-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .sh-occ-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sh-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-6) 0;
  }

  .sh-pad {
    padding: var(--space-6) 0;
  }

  .sh-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .sh-more {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
