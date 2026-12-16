<script lang="ts">
  import { onDestroy } from 'svelte';
  import { Button, Dialog, Field } from '../../lib/ui';

  export interface SearchHit {
    cfi: string;
    label: string;
    before: string;
    match: string;
    after: string;
  }

  interface Props {
    open?: boolean;
    viewEl: any;
    onJump: (cfi: string) => Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), viewEl, onJump, onNotify }: Props = $props();

  let searchQuery = $state('');
  let lastSearchedQuery = $state('');
  let searchError = $state('');
  let searching = $state(false);
  let searchHits = $state<SearchHit[]>([]);
  let searchFormEl = $state<HTMLFormElement | null>(null);
  let searchSeq = 0;
  let keepHighlightsOnClose = false;
  let destroyed = false;

  onDestroy(() => {
    destroyed = true;
    searchSeq++;
  });

  $effect(() => {
    if (!open) return;
    const raf = requestAnimationFrame(() => {
      searchFormEl?.querySelector<HTMLInputElement>('input')?.focus();
    });
    return () => cancelAnimationFrame(raf);
  });

  async function runBookSearch() {
    const q = searchQuery.trim();
    const seq = ++searchSeq;
    searchError = '';
    if (!q || !viewEl?.search) {
      searchHits = [];
      lastSearchedQuery = '';
      searching = false;
      return;
    }
    searching = true;
    searchHits = [];
    const results: SearchHit[] = [];
    try {
      for await (const item of viewEl.search({ query: q })) {
        if (seq !== searchSeq || destroyed) return;
        if (item === 'done') break;
        if (item?.subitems && Array.isArray(item.subitems)) {
          const sectionLabel = item.label || '';
          for (const sub of item.subitems) {
            if (!sub?.cfi) continue;
            results.push({
              cfi: sub.cfi,
              label: sectionLabel,
              before: sub.excerpt?.pre || '',
              match: sub.excerpt?.match || q,
              after: sub.excerpt?.post || '',
            });
            if (results.length >= 120) break;
          }
          searchHits = [...results];
          if (results.length >= 120) break;
        } else if (item?.cfi) {
          results.push({
            cfi: item.cfi,
            label: item.label || '',
            before: item.excerpt?.pre || '',
            match: item.excerpt?.match || q,
            after: item.excerpt?.post || '',
          });
          searchHits = [...results];
          if (results.length >= 120) break;
        }
      }
      if (seq === searchSeq && !destroyed) {
        lastSearchedQuery = q;
      }
    } catch (e: unknown) {
      if (seq === searchSeq) {
        const msg = e instanceof Error && e.message ? e.message : 'Search failed';
        searchError = msg;
        if (!open) onNotify(msg, true);
      }
    } finally {
      if (seq === searchSeq) {
        searching = false;
      }
    }
  }

  async function jumpToHit(hit: SearchHit) {
    keepHighlightsOnClose = true;
    open = false;
    await onJump(hit.cfi);
  }

  function handleDialogClose() {
    if (keepHighlightsOnClose) {
      keepHighlightsOnClose = false;
      searchSeq++;
      searching = false;
      return;
    }
    searchSeq++;
    searching = false;
    lastSearchedQuery = '';
    searchError = '';
    try {
      viewEl?.clearSearch?.();
    } catch {}
  }
</script>

<Dialog
  bind:open
  title="Search book"
  subtitle={
    searchHits.length > 0
      ? `${searchHits.length} ${searchHits.length === 1 ? 'match' : 'matches'}`
      : undefined
  }
  placement="end"
  onclose={handleDialogClose}
>
  <form
    bind:this={searchFormEl}
    class="search-form"
    onsubmit={(e) => {
      e.preventDefault();
      void runBookSearch();
    }}
  >
    <div class="search-field-wrap">
      <Field
        label="Search text in this book"
        hideLabel
        type="search"
        leadingIcon="search"
        placeholder="Search text in this book…"
        enterkeyhint="search"
        autofocus
        bind:value={searchQuery}
        oninput={() => {
          if (searchError) searchError = '';
        }}
      />
    </div>
    <Button variant="primary" type="submit" disabled={searching || !searchQuery.trim()}>
      {searching ? '…' : 'Find'}
    </Button>
  </form>

  <div class="search-results">
    {#if searching && searchHits.length === 0}
      <p class="search-empty">Searching book…</p>
    {:else if searchError}
      <p class="sheet-error" role="alert">{searchError}</p>
    {:else if !searching && lastSearchedQuery && lastSearchedQuery === searchQuery.trim() && searchHits.length === 0}
      <p class="search-empty">No matches found.</p>
    {:else}
      {#each searchHits as hit, i (hit.cfi + ':' + i)}
        <button type="button" class="search-hit" onclick={() => void jumpToHit(hit)}>
          {#if hit.label}
            <span class="hit-label">{hit.label}</span>
          {/if}
          <span class="hit-excerpt">
            {hit.before}<mark>{hit.match}</mark>{hit.after}
          </span>
        </button>
      {/each}
    {/if}
  </div>
</Dialog>

<style>
  .search-form {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    padding-bottom: var(--space-3);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }
  .search-field-wrap {
    flex: 1 1 auto;
    min-width: 0;
  }
  .search-results {
    display: flex;
    flex-direction: column;
  }
  .search-empty {
    margin: 0;
    padding: var(--space-4) 0;
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }
  .sheet-error {
    margin: var(--space-2) 0 0;
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }
  .search-hit {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition: background var(--duration-press) var(--ease-out);
  }
  .search-hit:last-child {
    border-bottom: 0;
  }
  .search-hit:active {
    background: var(--color-surface-subtle);
  }
  .search-hit:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }
  .hit-label {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }
  .hit-excerpt {
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
  }
  .hit-excerpt mark {
    background: var(--color-selection);
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
    border-radius: var(--radius-sm);
    padding: 0 var(--space-1);
  }

  @media (hover: hover) and (pointer: fine) {
    .search-hit:hover {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .search-hit {
      transition-duration: 0.01ms;
    }
  }
</style>
