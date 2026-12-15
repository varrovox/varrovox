<script lang="ts">
  import { tick } from 'svelte';
  import type { LexiconDoc, LexiconEntry } from '../../lib/api';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import {
    filterLexiconEntries,
    formatLexiconReplacement,
    sliceStudioWindow,
    STUDIO_PAGE_SIZE,
  } from '../../lib/studio';
  import {
    Button,
    ConfirmDialog,
    Field,
    IconButton,
    focusAfterRowRemoval,
    focusIsLost,
  } from '../../lib/ui';

  interface Props {
    lexicon: LexiconDoc | null;
    lang?: string;
    preview: AudioPreviewController;
    onAddFix: () => void;
    onEditFix: (entry: LexiconEntry) => void;
    onRemoveFix: (word: string) => Promise<void>;
    onListenFix: (key: string, entry: LexiconEntry) => void;
  }

  let {
    lexicon,
    lang = 'b',
    preview,
    onAddFix,
    onEditFix,
    onRemoveFix,
    onListenFix,
  }: Props = $props();

  let query = $state('');
  let expanded = $state(false);
  let removeWord = $state('');
  let removeIndex = -1;
  let removeConfirmOpen = $state(false);
  let listEl = $state<HTMLDivElement | null>(null);
  let addBtnWrapEl = $state<HTMLDivElement | null>(null);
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

  let allEntries = $derived(lexicon?.entries || []);
  let filtered = $derived(filterLexiconEntries(lexicon, query));
  let windowed = $derived(sliceStudioWindow(filtered, expanded, STUDIO_PAGE_SIZE));

  function requestRemove(word: string, index: number) {
    removeWord = word;
    removeIndex = index;
    removeConfirmOpen = true;
  }

  async function confirmRemove() {
    const w = removeWord;
    if (!w) return;
    await onRemoveFix(w);
  }

  async function handleAfterRemove() {
    const idx = removeIndex;
    removeWord = '';
    removeIndex = -1;
    await tick();
    if (!focusAfterRowRemoval(listEl, '.sf-row', idx) && focusIsLost()) {
      addBtnWrapEl?.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true });
    }
  }
</script>

<div class="sf-head">
  <span class="sf-count">
    {allEntries.length === 0
      ? 'No fixes yet'
      : allEntries.length === 1
        ? '1 fix for this book'
        : `${allEntries.length} fixes for this book`}
  </span>
  <div bind:this={addBtnWrapEl}>
    <Button variant="secondary" onclick={onAddFix}>Add a fix</Button>
  </div>
</div>

{#if allEntries.length === 0}
  <p class="sf-copy sf-pad">
    No pronunciation fixes for this book yet. Add one here, or tap Fix on any scanned word.
  </p>
{:else}
  <div class="sf-controls">
    <div class={['sf-search', { 'sf-search-clearable': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label="Filter fixes"
        hideLabel
        type="search"
        inputmode="search"
        leadingIcon="search"
        placeholder={`Filter ${allEntries.length} fixes`}
        bind:value={query}
      />
      {#if query}
        <span class="sf-clear-btn">
          <IconButton icon="x" label="Clear filter" variant="ghost" onclick={() => void clearQuery()} />
        </span>
      {/if}
    </div>
  </div>

  {#if filtered.length === 0}
    <div class="sf-empty">
      <p class="sf-copy">No matching fixes.</p>
      <Button variant="ghost" onclick={() => void clearQuery()}>Clear filter</Button>
    </div>
  {:else}
    <div class="sf-list" bind:this={listEl}>
      {#each windowed.visible as entry, idx (`${entry.word}:${idx}`)}
        {@const key = `fix:${entry.word}:${idx}`}
        {@const isLoading = preview.isLoading(key)}
        {@const isPlaying = preview.isPlaying(key)}
        {@const previewErr = preview.errorFor(key)}
        {@const rep = formatLexiconReplacement(entry, lang)}
        <div class="sf-row">
          <div class="sf-body">
            <div class="sf-title-row">
              <span class="sf-word">{entry.word}</span>
              {#if entry.case}
                <span class="sf-meta">Exact case</span>
              {/if}
            </div>

            {#if rep.text}
              <p
                class={['sf-replacement', { 'sf-mono': rep.isPhonetic }]}
                dir={rep.isPhonetic ? 'ltr' : undefined}
              >
                {rep.text}
              </p>
            {/if}

            {#if entry.example}
              <p class="sf-example">“{entry.example}”</p>
            {/if}

            {#if isPlaying}
              <p class="sf-playing" role="status">Playing</p>
            {/if}
            {#if previewErr}
              <p class="sf-error" role="alert">{previewErr}</p>
            {/if}
          </div>

          <div class="sf-actions">
            <Button
              variant="ghost"
              busy={isLoading}
              ariaLabel={isPlaying ? `Stop ${entry.word}` : `Listen to ${entry.word}`}
              onclick={() => {
                if (isPlaying) preview.stop();
                else onListenFix(key, entry);
              }}
            >
              {isLoading ? 'Preparing…' : isPlaying ? 'Stop' : 'Listen'}
            </Button>
            <Button variant="ghost" onclick={() => onEditFix(entry)}>Edit</Button>
            <Button
              variant="ghost"
              ariaLabel={`Remove ${entry.word}`}
              onclick={() => requestRemove(entry.word, idx)}
            >
              Remove
            </Button>
          </div>
        </div>
      {/each}
    </div>

    {#if windowed.hasMore}
      <div class="sf-more">
        <Button variant="secondary" onclick={() => (expanded = true)}>
          Show all {windowed.total}
        </Button>
      </div>
    {/if}
  {/if}
{/if}

<ConfirmDialog
  bind:open={removeConfirmOpen}
  title="Remove pronunciation fix?"
  message={`Remove the fix for “${removeWord}” from this book?`}
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmRemove}
  onafterconfirm={() => void handleAfterRemove()}
/>

<style>
  .sf-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding: var(--space-4) 0 var(--space-2);
  }

  .sf-count {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .sf-controls {
    padding: var(--space-2) 0 var(--space-2);
  }

  .sf-search {
    position: relative;
  }

  .sf-search-clearable :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .sf-search :global(.vv-control::-webkit-search-cancel-button),
  .sf-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .sf-clear-btn {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .sf-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sf-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .sf-row:last-child {
    border-bottom: 0;
  }

  .sf-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1 1 auto;
  }

  .sf-title-row {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
  }

  .sf-word {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .sf-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .sf-replacement {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .sf-mono {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    user-select: text;
    -webkit-user-select: text;
  }

  .sf-example {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
    overflow-wrap: anywhere;
  }

  .sf-playing {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
  }

  .sf-error {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .sf-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-1);
    margin-left: calc(var(--space-3) * -1);
  }

  .sf-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-6) 0;
  }

  .sf-pad {
    padding: var(--space-4) 0;
  }

  .sf-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .sf-more {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  @media (min-width: 640px) {
    .sf-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .sf-actions {
      flex-shrink: 0;
      margin-left: 0;
    }
  }
</style>
