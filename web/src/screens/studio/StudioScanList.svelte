<script lang="ts">
  import { tick } from 'svelte';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import {
    formatOccurrencesCount,
    sliceStudioWindow,
    stripContextEllipses,
    STUDIO_PAGE_SIZE,
    type UnknownFreqMode,
  } from '../../lib/studio';
  import { Button, Field, IconButton, RadioList, ToggleRow, type RadioOption } from '../../lib/ui';
  import ScanRow from './ScanRow.svelte';

  export interface ScanListItem {
    word: string;
    count: number;
    phonemesText: string;
    exampleContext: string;
  }

  interface Props {
    kind: 'unknown' | 'numeric';
    scanned: boolean;
    scanBusy: boolean;
    items: readonly ScanListItem[];
    totalBeforeFilter: number;
    lexiconWords: ReadonlySet<string>;
    query: string;
    hideUrls?: boolean;
    urlCount?: number;
    freqMode?: UnknownFreqMode;
    freqCounts?: { all: number; repeated: number; frequent: number };
    showPhonemes?: boolean;
    preview: AudioPreviewController;
    onScan: () => void;
    onListen: (key: string, text: string) => void;
    onFix: (word: string, example: string) => void;
  }

  let {
    kind,
    scanned,
    scanBusy,
    items,
    totalBeforeFilter,
    lexiconWords,
    query = $bindable(''),
    hideUrls = $bindable(false),
    urlCount = 0,
    freqMode = $bindable<UnknownFreqMode>('all'),
    freqCounts,
    showPhonemes = $bindable(false),
    preview,
    onScan,
    onListen,
    onFix,
  }: Props = $props();

  let expanded = $state(false);
  let searchWrapEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    void query;
    void hideUrls;
    void freqMode;
    expanded = false;
  });

  let freqOptions = $derived.by<RadioOption[]>(() => {
    if (kind !== 'unknown' || !freqCounts || freqCounts.all <= 40) return [];
    const opts: RadioOption[] = [];
    if (freqCounts.frequent > 0) {
      opts.push({ value: '5+', label: '5+ times', count: freqCounts.frequent });
    }
    if (freqCounts.repeated > 0 && freqCounts.repeated !== freqCounts.frequent) {
      opts.push({ value: '2+', label: '2+ times', count: freqCounts.repeated });
    }
    if (opts.length === 0) return [];
    opts.push({ value: 'all', label: 'All', count: freqCounts.all });
    return opts;
  });

  let hasActiveFilter = $derived(
    Boolean(query.trim()) || hideUrls || (kind === 'unknown' && freqMode !== 'all')
  );

  let activeTotal = $derived.by(() => {
    if (kind === 'unknown' && freqCounts) {
      if (freqMode === '5+') return freqCounts.frequent;
      if (freqMode === '2+') return freqCounts.repeated;
      return freqCounts.all;
    }
    return totalBeforeFilter;
  });

  let windowed = $derived(sliceStudioWindow(items, expanded, STUDIO_PAGE_SIZE));
  let searchLabel = $derived(
    kind === 'unknown' ? 'Filter unknown words' : 'Filter numbers and acronyms'
  );
  let searchPlaceholder = $derived(
    kind === 'unknown'
      ? `Filter ${activeTotal} ${activeTotal === 1 ? 'unknown word' : 'unknown words'}`
      : `Filter ${totalBeforeFilter} ${totalBeforeFilter === 1 ? 'number' : 'numbers'}`
  );
  let notScannedText = $derived(
    kind === 'unknown'
      ? 'Scan this book to find words the dictionary does not know.'
      : 'Scan this book to check numbers and acronyms.'
  );
  let emptyText = $derived(
    kind === 'unknown' ? 'No unknown words.' : 'No numbers or acronyms found.'
  );
  let noMatchText = $derived(
    kind === 'unknown' ? 'No matching unknown words.' : 'No matching numbers or acronyms.'
  );

  async function clearQuery() {
    query = '';
    await tick();
    searchWrapEl?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true });
  }

  async function resetFilters() {
    query = '';
    hideUrls = false;
    freqMode = 'all';
    await tick();
    searchWrapEl?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true });
  }
</script>

{#if !scanned}
  <div class="sl-empty">
    <p class="sl-copy">{notScannedText}</p>
    <Button variant="secondary" busy={scanBusy} onclick={onScan}>
      {scanBusy ? 'Scanning…' : 'Scan book'}
    </Button>
  </div>
{:else if totalBeforeFilter === 0}
  <p class="sl-copy sl-pad">{emptyText}</p>
{:else}
  <div class="sl-controls sl-controls-flush">
    {#if kind === 'unknown'}
      <p class="sl-hint">
        Words outside the standard dictionary are guessed automatically and usually sound fine.
        Focus on frequent names here, or tap any word while reading to fix it.
      </p>
    {/if}

    {#if freqOptions.length > 0}
      <RadioList
        legend="Show words appearing"
        layout="inline"
        options={freqOptions}
        value={freqMode}
        onchange={(v) => (freqMode = v as UnknownFreqMode)}
      />
    {/if}

    <div class={['sl-search', { 'sl-search-clearable': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label={searchLabel}
        hideLabel
        type="search"
        inputmode="search"
        leadingIcon="search"
        placeholder={searchPlaceholder}
        bind:value={query}
      />
      {#if query}
        <span class="sl-clear-btn">
          <IconButton icon="x" label="Clear filter" variant="ghost" onclick={() => void clearQuery()} />
        </span>
      {/if}
    </div>

    <div class="sl-toggles">
      {#if kind === 'unknown' && urlCount > 0}
        <div class="sl-toggle">
          <ToggleRow
            label="Hide web addresses"
            hint={urlCount === 1 ? '1 web address found' : `${urlCount} web addresses found`}
            bind:checked={hideUrls}
          />
        </div>
      {/if}
      <div class="sl-toggle">
        <ToggleRow label="Show phonetic spelling" bind:checked={showPhonemes} />
      </div>
    </div>
  </div>

  {#if items.length === 0}
    <div class="sl-empty sl-empty-bordered">
      <p class="sl-copy">{noMatchText}</p>
      {#if hasActiveFilter}
        <div class="sl-empty-actions">
          {#if kind === 'unknown' && Boolean(query.trim()) && freqMode !== 'all'}
            <Button variant="secondary" onclick={() => (freqMode = 'all')}>
              Search all {totalBeforeFilter} words
            </Button>
          {/if}
          <Button variant="ghost" onclick={() => void resetFilters()}>Clear filter</Button>
        </div>
      {/if}
    </div>
  {:else}
    <div class="sl-list">
      {#each windowed.visible as item (`${kind}:${item.word}`)}
        {@const inLex = lexiconWords.has(item.word.toLowerCase())}
        {@const meta = inLex
          ? `${formatOccurrencesCount(item.count)} · Saved`
          : formatOccurrencesCount(item.count)}
        {@const key = `${kind}:${item.word}`}
        <ScanRow
          token={item.word}
          {meta}
          phonemes={showPhonemes ? item.phonemesText : ''}
          context={item.exampleContext}
          listenKey={key}
          {preview}
          actionLabel={inLex ? 'Edit fix' : 'Fix'}
          onListen={() => onListen(key, stripContextEllipses(item.exampleContext) || item.word)}
          onAction={() => onFix(item.word, item.exampleContext)}
        />
      {/each}
    </div>

    {#if windowed.hasMore}
      <div class="sl-more">
        <Button variant="secondary" onclick={() => (expanded = true)}>
          Show all {windowed.total}
        </Button>
      </div>
    {/if}
  {/if}
{/if}

<style>
  .sl-controls {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-4) 0 var(--space-2);
  }

  .sl-controls-flush {
    padding-bottom: 0;
  }

  .sl-search {
    position: relative;
  }

  .sl-search-clearable :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .sl-search :global(.vv-control::-webkit-search-cancel-button),
  .sl-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .sl-clear-btn {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .sl-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .sl-toggles {
    display: flex;
    flex-direction: column;
  }

  .sl-toggle {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sl-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sl-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-6) 0;
  }

  .sl-empty-bordered {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sl-empty-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .sl-pad {
    padding: var(--space-6) 0;
  }

  .sl-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .sl-more {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
