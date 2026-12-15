<script lang="ts">
  import { tick } from 'svelte';
  import type { ScanReport } from '../../lib/api';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import {
    sliceStudioWindow,
    stripContextEllipses,
    STUDIO_PAGE_SIZE,
    type SymbolsSubTab,
  } from '../../lib/studio';
  import { Button, Field, IconButton, RadioList, type RadioOption } from '../../lib/ui';
  import ScanRow from './ScanRow.svelte';

  type RefOrSymbolItem = NonNullable<ScanReport['refs']>[number];

  interface Props {
    scanned: boolean;
    scanBusy: boolean;
    subTab: SymbolsSubTab;
    refsCount: number;
    symbolsCount: number;
    idIssues: NonNullable<ScanReport['id_issues']>;
    items: readonly RefOrSymbolItem[];
    query: string;
    preview: AudioPreviewController;
    onScan: () => void;
    onListen: (key: string, text: string) => void;
    onJumpToSentence: (chapterFile: string, segId: string | null) => void;
  }

  let {
    scanned,
    scanBusy,
    subTab = $bindable<SymbolsSubTab>('refs'),
    refsCount,
    symbolsCount,
    idIssues,
    items,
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
    void subTab;
    void query;
    expanded = false;
  });

  let totalBoth = $derived(refsCount + symbolsCount);
  let subOptions = $derived<RadioOption[]>([
    { value: 'refs', label: 'Visual references', count: refsCount },
    { value: 'symbols', label: 'Symbols', count: symbolsCount },
  ]);
  let windowed = $derived(sliceStudioWindow(items, expanded, STUDIO_PAGE_SIZE));
</script>

{#if idIssues.length > 0}
  <section class="ssym-issues" role="alert" aria-label="Segment ID issues">
    <h2 class="ssym-issues-title">
      {idIssues.length === 1 ? '1 segment ID issue' : `${idIssues.length} segment ID issues`}
    </h2>
    <ul class="ssym-issues-list">
      {#each idIssues as iss, idx (`${iss.chapter_file}:${iss.id}:${idx}`)}
        <li class="ssym-issue-item" dir="ltr">{iss.kind}: {iss.id} ({iss.chapter_file})</li>
      {/each}
    </ul>
  </section>
{/if}

{#if !scanned}
  <div class="ssym-empty">
    <p class="ssym-copy">Scan this book to find visual references and unusual symbols.</p>
    <Button variant="secondary" busy={scanBusy} onclick={onScan}>
      {scanBusy ? 'Scanning…' : 'Scan book'}
    </Button>
  </div>
{:else if totalBoth === 0}
  <p class="ssym-copy ssym-pad">No visual references or symbols found.</p>
{:else}
  <div class="ssym-controls">
    <RadioList
      legend="Show"
      layout="inline"
      options={subOptions}
      value={subTab}
      onchange={(v) => (subTab = v as SymbolsSubTab)}
    />

    <div class={['ssym-search', { 'ssym-search-clearable': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label={subTab === 'refs' ? 'Filter visual references' : 'Filter symbols'}
        hideLabel
        type="search"
        inputmode="search"
        leadingIcon="search"
        placeholder={subTab === 'refs' ? 'Filter visual references' : 'Filter symbols'}
        bind:value={query}
      />
      {#if query}
        <span class="ssym-clear-btn">
          <IconButton icon="x" label="Clear filter" variant="ghost" onclick={() => void clearQuery()} />
        </span>
      {/if}
    </div>
  </div>

  {#if items.length === 0}
    <div class="ssym-empty">
      <p class="ssym-copy">
        {query.trim()
          ? subTab === 'refs'
            ? 'No matching visual references.'
            : 'No matching symbols.'
          : subTab === 'refs'
            ? 'No visual references found.'
            : 'No symbols found.'}
      </p>
      {#if query.trim()}
        <Button variant="ghost" onclick={() => void clearQuery()}>Clear filter</Button>
      {/if}
    </div>
  {:else}
    <div class="ssym-list">
      {#each windowed.visible as item, idx (`${subTab}:${item.chapter_file}:${item.sentence_id || idx}:${item.match}:${idx}`)}
        {@const key = `sym:${subTab}:${item.chapter_file}:${item.sentence_id || idx}:${idx}`}
        <ScanRow
          token={item.match}
          meta={item.sentence_id || item.chapter_file}
          metaMono
          context={item.context}
          listenKey={key}
          {preview}
          actionLabel="Edit sentence"
          onListen={() => onListen(key, stripContextEllipses(item.context) || item.match)}
          onAction={() => onJumpToSentence(item.chapter_file, item.sentence_id)}
        />
      {/each}
    </div>

    {#if windowed.hasMore}
      <div class="ssym-more">
        <Button variant="secondary" onclick={() => (expanded = true)}>
          Show all {windowed.total}
        </Button>
      </div>
    {/if}
  {/if}
{/if}

<style>
  .ssym-issues {
    margin: var(--space-4) 0 0;
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-danger-line);
    border-bottom: var(--border-hairline) solid var(--color-danger-line);
  }

  .ssym-issues-title {
    margin: 0 0 var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }

  .ssym-issues-list {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ssym-issue-item {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .ssym-controls {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-4) 0 var(--space-2);
  }

  .ssym-search {
    position: relative;
  }

  .ssym-search-clearable :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .ssym-search :global(.vv-control::-webkit-search-cancel-button),
  .ssym-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .ssym-clear-btn {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .ssym-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ssym-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-6) 0;
  }

  .ssym-pad {
    padding: var(--space-6) 0;
  }

  .ssym-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .ssym-more {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
