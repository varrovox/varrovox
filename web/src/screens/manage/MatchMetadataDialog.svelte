<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { api, type BookDetail, type MetadataCandidate } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { focusIsLost } from '../../lib/ui/focus';
  import {
    buildApplyMetadataPayload,
    buildMatchReviewRows,
    defaultMatchFieldChecks,
    formatCandidateMeta,
    formatCandidateSeries,
    type MatchFieldChecks,
  } from '../../lib/manage';
  import { displayBookTitle } from '../../lib/shelf';
  import {
    Button,
    Cover,
    Dialog,
    Field,
    Select,
    Skeleton,
    ToggleRow,
    type SelectOption,
  } from '../../lib/ui';

  type Provider = 'all' | 'audible' | 'apple' | 'openlibrary';

  const SOURCE_OPTIONS: readonly SelectOption[] = [
    { value: 'all', label: 'All sources' },
    { value: 'audible', label: 'Audible' },
    { value: 'apple', label: 'Apple Books' },
    { value: 'openlibrary', label: 'Open Library' },
  ];

  interface Props {
    open?: boolean;
    detail: BookDetail;
    onApplied: (updated: BookDetail) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), detail, onApplied, onNotify }: Props = $props();

  let scopeEl = $state<HTMLDivElement | null>(null);
  let queryWrapEl = $state<HTMLDivElement | null>(null);
  let reviewHeadingEl = $state<HTMLHeadingElement | null>(null);

  let query = $state('');
  let authorQuery = $state('');
  let provider = $state<Provider>('all');
  let queryError = $state('');

  let searching = $state(false);
  let searchErr = $state('');
  let results = $state<MetadataCandidate[]>([]);
  let hasSearched = $state(false);

  let selected = $state<MetadataCandidate | null>(null);
  let enrichingCandidate = $state(false);
  let applying = $state(false);
  let applyError = $state('');

  let applyFields = $state<MatchFieldChecks>({
    cover: false,
    title: false,
    author: false,
    narrator: false,
    series: false,
    year: false,
    genre: false,
    isbn: false,
    description: false,
  });

  let dialogBackTick = $state(0);
  let reviewBackTick = $state(0);
  let searchSeq = 0;
  let enrichSeq = 0;
  let lastResultIdx = 0;
  let wasOpen = false;

  let bookDisplayTitle = $derived(
    displayBookTitle(
      detail.summary.title,
      detail.summary.subtitle,
      detail.summary.series || detail.series_links?.[0]?.series_name
    ) || detail.summary.title
  );

  let inReview = $derived(selected !== null);
  let reviewRows = $derived(selected ? buildMatchReviewRows(detail, selected) : []);
  let selectedFieldCount = $derived(
    reviewRows.filter((row) => applyFields[row.key]).length
  );

  $effect(() => {
    void dialogBackTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (applying) {
        dialogBackTick++;
        return;
      }
      open = false;
    });
  });

  $effect(() => {
    void reviewBackTick;
    if (!open || !inReview) return;
    return pushBackLayer(() => {
      if (applying) {
        reviewBackTick++;
        return;
      }
      void returnToResults();
    });
  });

  $effect(() => {
    if (open && !wasOpen) {
      untrack(() => {
        query = detail.config.title || detail.summary.title || '';
        authorQuery = detail.config.author || detail.summary.author || '';
        provider = 'all';
        queryError = '';
        selected = null;
        results = [];
        searchErr = '';
        hasSearched = false;
        enrichingCandidate = false;
        applyError = '';
        lastResultIdx = 0;
        void runSearch();
      });
    } else if (!open && wasOpen) {
      searchSeq++;
      enrichSeq++;
      searching = false;
      enrichingCandidate = false;
      selected = null;
      applyError = '';
    }
    wasOpen = open;
  });

  async function returnToResults() {
    enrichSeq++;
    enrichingCandidate = false;
    applyError = '';
    selected = null;
    await tick();
    const btn =
      scopeEl?.querySelector<HTMLElement>(`[data-match-result-idx="${lastResultIdx}"]`) ??
      scopeEl?.querySelector<HTMLElement>('[data-match-result-idx]') ??
      scopeEl?.querySelector<HTMLElement>('dialog[open] .vv-dialog-title');
    btn?.focus({ preventScroll: true });
  }

  function handleWindowKeydownCapture(e: KeyboardEvent) {
    if (!open || !selected || e.key !== 'Escape') return;
    e.preventDefault();
    e.stopPropagation();
    if (!applying) {
      void returnToResults();
    }
  }

  async function runSearch() {
    const q = query.trim();
    if (!q) {
      queryError = 'Enter a title, ISBN or ASIN';
      await tick();
      queryWrapEl?.querySelector<HTMLElement>('input')?.focus({ preventScroll: true });
      return;
    }
    queryError = '';
    const seq = ++searchSeq;
    searching = true;
    searchErr = '';
    selected = null;
    // "Try again" leaves the page when the search starts; keep focus inside the dialog.
    void tick().then(() => {
      if (open && focusIsLost()) {
        queryWrapEl?.querySelector<HTMLElement>('input')?.focus({ preventScroll: true });
      }
    });
    try {
      const res = await api.searchBookMetadata(detail.summary.slug, {
        q,
        author: authorQuery.trim() || undefined,
        provider,
      });
      if (seq !== searchSeq) return;
      results = res.candidates || [];
      hasSearched = true;
    } catch (e: unknown) {
      if (seq !== searchSeq) return;
      searchErr = e instanceof Error && e.message ? e.message : 'Metadata search failed.';
      results = [];
      hasSearched = true;
    } finally {
      if (seq === searchSeq) searching = false;
    }
  }

  function handleSearchKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229 && !searching) {
      e.preventDefault();
      void runSearch();
    }
  }

  async function selectCandidate(cand: MetadataCandidate, idx: number) {
    lastResultIdx = idx;
    applyError = '';
    selected = cand;
    applyFields = defaultMatchFieldChecks(detail, cand, true);
    await tick();
    reviewHeadingEl?.focus({ preventScroll: true });

    if (
      (cand.source === 'audible' && cand.asin) ||
      (cand.source === 'openlibrary' && cand.ol_work_id && !cand.description)
    ) {
      const seq = ++enrichSeq;
      enrichingCandidate = true;
      try {
        const res = await api.enrichMetadataCandidate(cand);
        if (seq !== enrichSeq || !selected || selected.id !== cand.id) return;
        const full = res.candidate;
        selected = full;
        const def = defaultMatchFieldChecks(detail, full, true);
        applyFields = {
          cover: applyFields.cover || def.cover,
          title: applyFields.title,
          author: applyFields.author || def.author,
          narrator: applyFields.narrator || def.narrator,
          series: applyFields.series || def.series,
          year: applyFields.year || def.year,
          genre: applyFields.genre || def.genre,
          isbn: applyFields.isbn || def.isbn,
          description: applyFields.description || def.description,
        };
      } catch {
        // Keep initial search fields if candidate detail enrichment fails.
      } finally {
        if (seq === enrichSeq) enrichingCandidate = false;
      }
    }
  }

  function setField(key: keyof MatchFieldChecks, value: boolean) {
    applyFields = { ...applyFields, [key]: value };
  }

  async function applySelected() {
    if (!selected || applying || selectedFieldCount === 0) return;
    const cand = selected;
    applying = true;
    applyError = '';
    let updated: BookDetail | null = null;
    try {
      const payload = buildApplyMetadataPayload(cand, applyFields);
      updated = await api.applyBookMetadata(detail.summary.slug, payload);
    } catch (e: unknown) {
      const msg =
        e instanceof Error && e.message ? e.message : 'Could not apply metadata.';
      applyError = msg;
      onNotify(msg, true);
    } finally {
      applying = false;
    }
    if (updated) {
      onApplied(updated);
      onNotify(`Applied details from ${cand.source_label || cand.source}.`);
      open = false;
    }
  }
</script>

<svelte:window onkeydowncapture={handleWindowKeydownCapture} />

{#snippet reviewFooter()}
  <div class="mm-foot">
    <p class="mm-foot-note">Files on disk are not changed.</p>
    <div class="mm-foot-actions">
      <Button
        variant="ghost"
        disabled={applying}
        onclick={() => void returnToResults()}
      >
        Back
      </Button>
      <Button
        variant="primary"
        busy={applying}
        disabled={!applying && selectedFieldCount === 0}
        onclick={() => void applySelected()}
      >
        {applying
          ? 'Applying…'
          : `Apply ${selectedFieldCount} ${selectedFieldCount === 1 ? 'detail' : 'details'}`}
      </Button>
    </div>
  </div>
{/snippet}

<div class="mm-sheet-scope" bind:this={scopeEl}>
  <Dialog
    bind:open
    title="Match metadata"
    subtitle={bookDisplayTitle}
    placement="end"
    dismissible={!applying}
    footer={selected ? reviewFooter : undefined}
  >
    {#if selected}
      {@const cand = selected}
      <div class="mm-review">
        <div class="mm-review-hero">
          <Cover
            src={cand.preview_url || ''}
            title={cand.title}
            size="continue"
            decorative
          />
          <div class="mm-review-meta">
            <h3 class="mm-review-title" tabindex="-1" bind:this={reviewHeadingEl}>
              {cand.title}
            </h3>
            {#if cand.subtitle}
              <p class="mm-review-sub">{cand.subtitle}</p>
            {/if}
            <p class="mm-review-source">{cand.source_label || cand.source}</p>
            {#if cand.author_was_narrator}
              <p class="mm-review-note">Fixes author and narrator</p>
            {/if}
            {#if enrichingCandidate}
              <p class="mm-review-loading" role="status">Loading full details…</p>
            {/if}
          </div>
        </div>

        <div class="mm-quick-picks">
          <Button
            variant="ghost"
            disabled={applying}
            onclick={() => (applyFields = defaultMatchFieldChecks(detail, cand, true))}
          >
            Missing only
          </Button>
          <Button
            variant="ghost"
            disabled={applying}
            onclick={() => (applyFields = defaultMatchFieldChecks(detail, cand, false))}
          >
            Select all
          </Button>
        </div>

        <div class="mm-review-fields">
          {#each reviewRows as row (row.key)}
            <div class:mm-row-mono={Boolean(row.mono)}>
              <ToggleRow
                label={row.label}
                hint={row.hint}
                checked={applyFields[row.key]}
                controlled
                busy={applying}
                onchange={(v) => setField(row.key, v)}
              />
            </div>
          {/each}
        </div>

        {#if applyError}
          <p class="mm-alert" role="alert">{applyError}</p>
        {/if}
      </div>
    {:else}
      <div class="mm-search-pane">
        <div class="mm-search-form">
          <div class="mm-field-wrap" bind:this={queryWrapEl}>
            <Field
              label="Title, ISBN or ASIN"
              type="search"
              placeholder="Title, ISBN or ASIN"
              bind:value={query}
              error={queryError}
              readonly={searching}
              autofocus
              enterkeyhint="search"
              oninput={() => {
                if (queryError) queryError = '';
              }}
              onkeydown={handleSearchKeydown}
            />
          </div>

          <Field
            label="Author (optional)"
            placeholder="Author"
            bind:value={authorQuery}
            readonly={searching}
            enterkeyhint="search"
            onkeydown={handleSearchKeydown}
          />

          <div class="mm-search-row">
            <div class="mm-source-wrap">
              <Select
                label="Source"
                options={SOURCE_OPTIONS}
                bind:value={provider}
                disabled={searching}
              />
            </div>
            <div class="mm-search-btn">
              <Button variant="primary" busy={searching} onclick={() => void runSearch()}>
                {searching ? 'Searching…' : 'Search'}
              </Button>
            </div>
          </div>
        </div>

        {#if searching}
          <div class="mm-searching" role="status" aria-busy="true">
            <p class="mm-status-line">Searching Audible, Apple Books and Open Library…</p>
            <div class="mm-sk-list" aria-hidden="true">
              {#each [1, 2, 3] as idx (idx)}
                <div class="mm-sk-row">
                  <div class="mm-sk-thumb">
                    <Skeleton variant="cover" />
                  </div>
                  <div class="mm-sk-lines">
                    <Skeleton variant="line" width="title" />
                    <Skeleton variant="line" width="full" size="sm" />
                    <Skeleton variant="line" width="short" size="sm" />
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {:else if searchErr}
          <div class="mm-error-box" role="alert">
            <p class="mm-alert">{searchErr}</p>
            <Button variant="secondary" busy={searching} onclick={() => void runSearch()}>
              Try again
            </Button>
          </div>
        {:else if hasSearched && results.length === 0}
          <p class="mm-empty">
            No matches. Try a shorter title, clear the author, or search by ISBN or ASIN.
          </p>
        {:else if results.length > 0}
          <div class="mm-results">
            {#each results as cand, idx (cand.id)}
              {@const metaLine = formatCandidateMeta(cand)}
              {@const seriesLine = formatCandidateSeries(cand)}
              <button
                type="button"
                class="mm-result"
                data-match-result-idx={idx}
                onclick={() => void selectCandidate(cand, idx)}
              >
                <Cover
                  src={cand.preview_url || ''}
                  title={cand.title}
                  size="thumb"
                  decorative
                />
                <span class="mm-result-body">
                  <span class="mm-result-title">{cand.title}</span>
                  <span class="mm-result-meta">{metaLine}</span>
                  {#if seriesLine}
                    <span class="mm-result-series">{seriesLine}</span>
                  {/if}
                  {#if cand.author_was_narrator}
                    <span class="mm-result-note">Fixes author and narrator</span>
                  {/if}
                </span>
              </button>
            {/each}
          </div>
        {/if}
      </div>
    {/if}
  </Dialog>
</div>

<style>
  .mm-sheet-scope {
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .mm-search-pane {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .mm-search-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .mm-field-wrap {
    display: contents;
  }

  .mm-search-row {
    display: flex;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .mm-source-wrap {
    flex: 1 1 auto;
    min-width: 0;
  }

  .mm-search-btn {
    flex-shrink: 0;
  }

  .mm-searching {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mm-status-line {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .mm-sk-list {
    display: flex;
    flex-direction: column;
  }

  .mm-sk-row {
    display: flex;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .mm-sk-row:last-child {
    border-bottom: 0;
  }

  .mm-sk-thumb {
    width: var(--cover-thumb);
    flex-shrink: 0;
  }

  .mm-sk-lines {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .mm-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mm-alert {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
    overflow-wrap: anywhere;
  }

  .mm-empty {
    margin: 0;
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .mm-results {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mm-result {
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    display: flex;
    align-items: flex-start;
    gap: var(--space-3);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition: background var(--duration-press) var(--ease-out);
  }

  .mm-result:last-child {
    border-bottom: 0;
  }

  .mm-result:active {
    background: var(--color-surface-subtle);
  }

  .mm-result:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .mm-result-body {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .mm-result-title {
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .mm-result-meta {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .mm-result-series {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .mm-result-note {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .mm-review {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .mm-review-hero {
    display: flex;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .mm-review-meta {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .mm-review-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .mm-review-title:focus {
    outline: none;
  }

  .mm-review-sub {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .mm-review-source {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .mm-review-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .mm-review-loading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .mm-quick-picks {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin: calc(var(--space-2) * -1) 0;
  }

  .mm-review-fields {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .mm-review-fields > div {
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .mm-review-fields > div:last-child {
    border-bottom: 0;
  }

  .mm-review-fields :global(.vv-toggle-row) {
    border-bottom: 0;
  }

  .mm-review-fields :global(.vv-toggle-hint) {
    white-space: pre-line;
    overflow-wrap: anywhere;
  }

  .mm-row-mono :global(.vv-toggle-hint) {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
  }

  .mm-foot {
    width: 100%;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .mm-foot-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .mm-foot-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--space-2);
  }

  @media (hover: hover) and (pointer: fine) {
    .mm-result:hover {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .mm-result {
      transition-duration: 0.01ms;
    }
  }
</style>
