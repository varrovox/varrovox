<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    type CleanupSuggestion,
    type JobRow,
    type MetadataStats,
  } from '../../lib/api';
  import {
    Button,
    ConfirmDialog,
    ProgressBar,
    Skeleton,
    focusAfterRowRemoval,
    focusIsLost,
  } from '../../lib/ui';
  import NarratorMoveDialog from '../../shell/NarratorMoveDialog.svelte';
  import {
    pruneIgnoredCleanupIds,
    readIgnoredCleanupIds,
    writeIgnoredCleanupIds,
  } from '../../lib/organize';
  import { slugRenames } from '../../lib/slugRenames';

  interface Props {
    activeEnrichJob?: JobRow | null;
    discoverEnabled?: boolean;
    onLibraryChanged?: () => void;
    onJobCreated?: (job: JobRow) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    activeEnrichJob = null,
    discoverEnabled = true,
    onLibraryChanged,
    onJobCreated,
    onNotify,
  }: Props = $props();

  let loading = $state(false);
  let hasLoadedOnce = $state(false);
  let loadError = $state('');

  let cleanupSuggestions = $state<CleanupSuggestion[]>([]);
  let metadataStats = $state<MetadataStats | null>(null);
  let hasLoadedStats = $state(false);
  let hasLoadedSuggestions = $state(false);
  let statsError = $state('');
  let suggestionsError = $state('');
  let statsRetrying = $state(false);
  let suggestionsRetrying = $state(false);
  let dismissedCleanupIds = $state<Set<string>>(readIgnoredCleanupIds());

  let busySuggestionId = $state('');
  let reorganizing = $state(false);
  let organizeConfirmOpen = $state(false);
  let enrichingScope = $state<'' | 'missing_cover' | 'missing_any'>('');
  let cancellingEnrich = $state(false);
  let pendingStopFocus = $state(false);

  let swapTarget = $state<CleanupSuggestion | null>(null);
  let swapDialogOpen = $state(false);
  let swapFocusIdx = 0;

  let mergeTarget = $state<{ suggestion: CleanupSuggestion; idx: number } | null>(null);
  let mergeConfirmOpen = $state(false);

  let scopeEl = $state<HTMLDivElement | null>(null);
  let enrichHeadingEl = $state<HTMLHeadingElement | null>(null);
  let suggHeadingEl = $state<HTMLHeadingElement | null>(null);
  let reloadSeq = 0;
  let statsSeq = 0;
  let suggestionsSeq = 0;
  let wasEnrichRunning = false;

  let visibleCleanup = $derived(cleanupSuggestions.filter((s) => !dismissedCleanupIds.has(s.id)));
  let hiddenIgnoredCount = $derived(cleanupSuggestions.length - visibleCleanup.length);

  let statsLine = $derived.by(() => {
    if (!metadataStats) return '';
    const parts = [
      `${metadataStats.missing_cover} missing cover${metadataStats.missing_cover === 1 ? '' : 's'}`,
      `${metadataStats.missing_author} missing author${metadataStats.missing_author === 1 ? '' : 's'}`,
    ];
    if (metadataStats.total_audiobooks > 0) {
      parts.push(
        `${metadataStats.missing_narrator} audiobook${metadataStats.missing_narrator === 1 ? '' : 's'} missing narrator`
      );
    }
    parts.push(`${metadataStats.missing_year} missing year`);
    parts.push(`${metadataStats.missing_description} missing summary`);
    return parts.join(' · ');
  });

  function kindLabel(kind: string): string {
    if (kind === 'merge_series') return 'Series';
    if (kind === 'merge_author') return 'Author';
    if (kind === 'swap_narrator') return 'Narrator';
    if (kind === 'catalog_collection') return 'Collection';
    return kind;
  }

  function suggestionMeta(s: CleanupSuggestion): string {
    const label = kindLabel(s.kind);
    if (typeof s.book_count === 'number' && s.book_count > 0) {
      return `${label} · ${s.book_count} ${s.book_count === 1 ? 'book' : 'books'}`;
    }
    return label;
  }

  export async function reload(silent = false) {
    const seq = ++reloadSeq;
    const sSeq = ++statsSeq;
    const cSeq = ++suggestionsSeq;
    statsRetrying = false;
    suggestionsRetrying = false;
    if (!silent) {
      loading = true;
      loadError = '';
    }
    try {
      const [cleanupRes, statsRes] = await Promise.allSettled([
        api.listCleanupSuggestions(),
        discoverEnabled ? api.getMetadataStats() : Promise.resolve(null),
      ]);
      if (seq !== reloadSeq) return;

      const cleanupOk = cleanupRes.status === 'fulfilled';
      const statsOk = discoverEnabled && statsRes.status === 'fulfilled' && statsRes.value !== null;

      if (!cleanupOk && (!discoverEnabled || !statsOk) && !hasLoadedOnce) {
        const err = cleanupRes.reason ?? (statsRes.status === 'rejected' ? statsRes.reason : null);
        loadError =
          err instanceof Error && err.message
            ? err.message
            : 'Failed to load organize and metadata details';
        return;
      }

      hasLoadedOnce = true;
      loadError = '';

      if (cSeq === suggestionsSeq) {
        if (cleanupOk) {
          cleanupSuggestions = cleanupRes.value.suggestions || [];
          const pruned = pruneIgnoredCleanupIds(
            dismissedCleanupIds,
            cleanupSuggestions.map((s) => s.id)
          );
          if (pruned.size !== dismissedCleanupIds.size) {
            dismissedCleanupIds = pruned;
            writeIgnoredCleanupIds(pruned);
          }
          hasLoadedSuggestions = true;
          suggestionsError = '';
        } else if (!hasLoadedSuggestions) {
          suggestionsError = 'Could not load suggestions';
        }
      }

      if (sSeq === statsSeq && discoverEnabled) {
        if (statsOk && statsRes.status === 'fulfilled' && statsRes.value) {
          metadataStats = statsRes.value;
          hasLoadedStats = true;
          statsError = '';
        } else if (!hasLoadedStats) {
          statsError = 'Could not load counts';
        }
      }
    } finally {
      if (seq === reloadSeq) loading = false;
    }
  }

  $effect(() => {
    void reload(false);
  });

  async function retryStats() {
    if (statsRetrying) return;
    const sSeq = ++statsSeq;
    statsRetrying = true;
    try {
      const res = await api.getMetadataStats();
      if (sSeq !== statsSeq) return;
      metadataStats = res;
      hasLoadedStats = true;
      statsError = '';
      await tick();
      enrichHeadingEl?.focus({ preventScroll: true });
    } catch {
      if (sSeq === statsSeq && !hasLoadedStats) {
        statsError = 'Could not load counts';
      }
    } finally {
      if (sSeq === statsSeq) statsRetrying = false;
    }
  }

  async function retrySuggestions() {
    if (suggestionsRetrying) return;
    const cSeq = ++suggestionsSeq;
    suggestionsRetrying = true;
    try {
      const res = await api.listCleanupSuggestions();
      if (cSeq !== suggestionsSeq) return;
      cleanupSuggestions = res.suggestions || [];
      const pruned = pruneIgnoredCleanupIds(
        dismissedCleanupIds,
        cleanupSuggestions.map((s) => s.id)
      );
      if (pruned.size !== dismissedCleanupIds.size) {
        dismissedCleanupIds = pruned;
        writeIgnoredCleanupIds(pruned);
      }
      hasLoadedSuggestions = true;
      suggestionsError = '';
      await tick();
      suggHeadingEl?.focus({ preventScroll: true });
    } catch {
      if (cSeq === suggestionsSeq && !hasLoadedSuggestions) {
        suggestionsError = 'Could not load suggestions';
      }
    } finally {
      if (cSeq === suggestionsSeq) suggestionsRetrying = false;
    }
  }

  $effect(() => {
    const running = Boolean(activeEnrichJob);
    if (running && pendingStopFocus) {
      pendingStopFocus = false;
      void tick().then(() => {
        const stopBtn = scopeEl?.querySelector<HTMLElement>(
          '[data-focus-action="enrich-stop"] button'
        );
        stopBtn?.focus({ preventScroll: true });
      });
    } else if (wasEnrichRunning && !running) {
      pendingStopFocus = false;
      void tick().then(() => {
        if (focusIsLost()) {
          enrichHeadingEl?.focus({ preventScroll: true });
        }
      });
      void reload(true);
    }
    wasEnrichRunning = running;
  });

  async function startLibraryMetadataEnrich(scope: 'missing_cover' | 'missing_any') {
    if (enrichingScope || activeEnrichJob) return;
    enrichingScope = scope;
    try {
      const job = await api.startMetadataEnrich({ scope, provider: 'auto' });
      pendingStopFocus = true;
      onJobCreated?.(job);
      onNotify(
        scope === 'missing_cover'
          ? 'Fetching missing covers in the background. Progress is in Jobs.'
          : 'Fetching missing covers and details in the background. Progress is in Jobs.'
      );
      await tick();
      if (pendingStopFocus && activeEnrichJob) {
        pendingStopFocus = false;
        scopeEl
          ?.querySelector<HTMLElement>('[data-focus-action="enrich-stop"] button')
          ?.focus({ preventScroll: true });
      }
    } catch (e: unknown) {
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not start metadata fill job',
        true
      );
    } finally {
      enrichingScope = '';
    }
  }

  async function cancelActiveEnrich() {
    if (!activeEnrichJob || cancellingEnrich) return;
    cancellingEnrich = true;
    try {
      await api.cancelJob(activeEnrichJob.id);
      onNotify('Stopping the fill.');
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not stop job', true);
    } finally {
      cancellingEnrich = false;
    }
  }

  async function runSmartOrganize() {
    if (reorganizing) return;
    reorganizing = true;
    try {
      const res = await api.reorganizeLibraries();
      const s = res.summary;
      const parts: string[] = [];
      if (s.books_updated > 0) {
        parts.push(`${s.books_updated} book${s.books_updated === 1 ? '' : 's'} updated`);
      }
      if (s.series_assigned > 0) parts.push(`${s.series_assigned} assigned to series`);
      if (s.authors_cleaned > 0) {
        parts.push(`${s.authors_cleaned} author${s.authors_cleaned === 1 ? '' : 's'} cleaned`);
      }
      if (s.collections_created > 0) {
        parts.push(
          `${s.collections_created} catalog collection${s.collections_created === 1 ? '' : 's'} created`
        );
      }
      onNotify(
        parts.length > 0
          ? `Smart organize: ${parts.join(', ')}.`
          : 'Smart organize finished. Everything is already organized.'
      );
      await reload(true);
      onLibraryChanged?.();
    } finally {
      reorganizing = false;
    }
  }

  function requestMergeSuggestion(s: CleanupSuggestion, idx: number) {
    if (busySuggestionId) return;
    mergeTarget = { suggestion: s, idx };
    mergeConfirmOpen = true;
  }

  async function confirmMergeSuggestion() {
    const target = mergeTarget;
    if (!target || busySuggestionId) return;
    const { suggestion: s } = target;
    busySuggestionId = s.id;
    try {
      if (s.kind === 'merge_series' && s.target_slug && s.source_slug) {
        await api.mergeSeries(s.target_slug, s.source_slug);
        slugRenames.record('series', s.source_slug, s.target_slug);
        onNotify(`Merged “${s.source_name || s.source_slug}” into “${s.target_name || s.target_slug}”`);
      } else if (s.kind === 'merge_author' && s.target_slug && s.source_slug) {
        await api.mergeAuthor(s.target_slug, s.source_slug);
        slugRenames.record('authors', s.source_slug, s.target_slug);
        onNotify(`Merged “${s.source_name || s.source_slug}” into “${s.target_name || s.target_slug}”`);
      }
      cleanupSuggestions = cleanupSuggestions.filter((x) => x.id !== s.id);
      await reload(true);
      onLibraryChanged?.();
    } finally {
      busySuggestionId = '';
    }
  }

  function handleAfterMergeSuggestion() {
    const idx = mergeTarget?.idx ?? 0;
    mergeTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="cleanup-ignore"]', idx, '#aor-sugg-heading');
    });
  }

  function openSwapDialog(s: CleanupSuggestion, idx: number) {
    swapTarget = s;
    swapFocusIdx = idx;
    swapDialogOpen = true;
  }

  async function confirmSwapNarrator(s: CleanupSuggestion, replacementAuthor: string) {
    if (!s.source_slug) return;
    busySuggestionId = s.id;
    try {
      const res = await api.swapAuthorToNarrator(s.source_slug, replacementAuthor);
      onNotify(
        `Moved “${s.source_name || s.source_slug}” to narrator on ${res.updated} book${res.updated === 1 ? '' : 's'}`
      );
      cleanupSuggestions = cleanupSuggestions.filter((x) => x.id !== s.id);
      await reload(true);
      onLibraryChanged?.();
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Cleanup action failed', true);
      throw e;
    } finally {
      busySuggestionId = '';
    }
  }

  function handleSwapDone() {
    swapTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="cleanup-ignore"]', swapFocusIdx, '#aor-sugg-heading');
    });
  }

  function ignoreSuggestion(id: string, idx: number) {
    const next = new Set(dismissedCleanupIds);
    next.add(id);
    dismissedCleanupIds = next;
    writeIgnoredCleanupIds(next);
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="cleanup-ignore"]', idx, '#aor-sugg-heading');
    });
  }

  function restoreIgnoredSuggestions() {
    dismissedCleanupIds = new Set();
    writeIgnoredCleanupIds(dismissedCleanupIds);
    void tick().then(() => {
      suggHeadingEl?.focus({ preventScroll: true });
    });
  }
</script>

<div class="aor-scope" bind:this={scopeEl}>
  {#if loading && !hasLoadedOnce && !loadError}
    <div class="aor-loading" role="status" aria-busy="true">
      <span class="sr-only">Loading organize and metadata details</span>
      <Skeleton width="title" />
      <Skeleton width="full" size="sm" />
      <Skeleton width="title" />
    </div>
  {:else if loadError && !hasLoadedOnce}
    <div class="aor-error" role="alert">
      <p class="aor-error-text">{loadError}</p>
      <Button variant="primary" busy={loading} onclick={() => void reload(false)}>
        {loading ? 'Trying again…' : 'Try again'}
      </Button>
    </div>
  {:else}
    <div class="aor-stack">
      {#if discoverEnabled || activeEnrichJob}
        <section class="aor-section" aria-labelledby="aor-enrich-heading">
          <h2
            id="aor-enrich-heading"
            class="aor-title"
            tabindex="-1"
            bind:this={enrichHeadingEl}
          >
            Missing covers and details
          </h2>
          {#if statsError && !hasLoadedStats}
            <div class="aor-inline-error" role="alert">
              <p class="aor-error-text">{statsError}</p>
              <Button variant="secondary" busy={statsRetrying} onclick={() => void retryStats()}>
                {statsRetrying ? 'Trying again…' : 'Try again'}
              </Button>
            </div>
          {:else if statsLine}
            <p class="aor-counts aor-tabular">{statsLine}</p>
          {/if}
          <p class="aor-copy">
            Looks up high-confidence matches from Audible, Apple Books and Open Library to fill missing covers and details without overwriting locked edits or touching files on disk.
          </p>

          {#if activeEnrichJob}
            {@const isQueued = activeEnrichJob.status === 'queued'}
            {@const pct = Math.max(0, Math.min(100, activeEnrichJob.progress_pct || 0))}
            <div class="aor-live">
              <p class="aor-live-msg">
                {isQueued ? 'Queued' : activeEnrichJob.progress_msg || 'Filling missing details…'}
              </p>
              <ProgressBar
                value={pct}
                indeterminate={isQueued}
                label="Metadata fill progress"
                tone="neutral"
              />
              <div class="aor-live-foot">
                <span class="aor-meta aor-tabular">{isQueued ? 'Waiting' : `${pct}%`}</span>
                <span class="aor-focus-slot" data-focus-action="enrich-stop">
                  <Button
                    variant="ghost"
                    busy={cancellingEnrich}
                    onclick={() => void cancelActiveEnrich()}
                  >
                    {cancellingEnrich ? 'Stopping…' : 'Stop'}
                  </Button>
                </span>
              </div>
            </div>
          {:else}
            <div class="aor-actions">
              <Button
                variant="secondary"
                busy={enrichingScope === 'missing_cover'}
                disabled={(Boolean(enrichingScope) && enrichingScope !== 'missing_cover') ||
                  metadataStats === null ||
                  metadataStats.missing_cover === 0}
                onclick={() => void startLibraryMetadataEnrich('missing_cover')}
              >
                {enrichingScope === 'missing_cover'
                  ? 'Starting…'
                  : `Fill missing covers${metadataStats ? ` (${metadataStats.missing_cover})` : ''}`}
              </Button>
              <Button
                variant="secondary"
                busy={enrichingScope === 'missing_any'}
                disabled={(Boolean(enrichingScope) && enrichingScope !== 'missing_any') ||
                  metadataStats === null ||
                  metadataStats.missing_any === 0}
                onclick={() => void startLibraryMetadataEnrich('missing_any')}
              >
                {enrichingScope === 'missing_any'
                  ? 'Starting…'
                  : `Fill all missing details${metadataStats ? ` (${metadataStats.missing_any})` : ''}`}
              </Button>
            </div>
          {/if}
        </section>
      {/if}

      <section class="aor-section" aria-labelledby="aor-smart-heading">
        <h2 id="aor-smart-heading" class="aor-title">Smart organize</h2>
        <p class="aor-copy">
          Detects numbered series folders, fixes broken or repeated tags, cleans narrator/author swaps, and collapses huge publisher catalogs into collections. Your files on disk are never touched, and manually edited fields stay locked.
        </p>
        <div class="aor-actions">
          <Button
            variant="secondary"
            busy={reorganizing}
            onclick={() => (organizeConfirmOpen = true)}
          >
            {reorganizing ? 'Organizing…' : 'Run smart organize'}
          </Button>
        </div>
      </section>

      <section class="aor-section" aria-labelledby="aor-sugg-heading">
        <div class="aor-head">
          <div class="aor-head-line">
            <h2 id="aor-sugg-heading" class="aor-title" tabindex="-1" bind:this={suggHeadingEl}>
              Cleanup suggestions
            </h2>
            {#if hasLoadedSuggestions}
              <span class="aor-count">{visibleCleanup.length}</span>
            {/if}
          </div>
          {#if hiddenIgnoredCount > 0}
            <Button variant="ghost" onclick={restoreIgnoredSuggestions}>
              Show {hiddenIgnoredCount} ignored
            </Button>
          {/if}
        </div>

        {#if suggestionsError && !hasLoadedSuggestions}
          <div class="aor-inline-error" role="alert">
            <p class="aor-error-text">{suggestionsError}</p>
            <Button
              variant="secondary"
              busy={suggestionsRetrying}
              onclick={() => void retrySuggestions()}
            >
              {suggestionsRetrying ? 'Trying again…' : 'Try again'}
            </Button>
          </div>
        {:else if visibleCleanup.length === 0}
          <p class="aor-copy">
            {#if hiddenIgnoredCount > 0}
              {hiddenIgnoredCount === 1
                ? '1 suggestion ignored on this device.'
                : `All ${hiddenIgnoredCount} suggestions ignored on this device.`}
            {:else}
              No duplicate series, duplicate authors or narrator mix-ups found.
            {/if}
          </p>
        {:else}
          <div class="aor-list">
            {#each visibleCleanup as s, idx (s.id)}
              {@const rowBusy = busySuggestionId === s.id}
              {@const otherBusy = Boolean(busySuggestionId) && !rowBusy}
              <div class="aor-row">
                <div class="aor-row-copy">
                  <p class="aor-item-title">{s.title}</p>
                  <p class="aor-meta aor-tabular">{suggestionMeta(s)}</p>
                  <p class="aor-item-desc">{s.description}</p>
                </div>
                <div class="aor-actions">
                  {#if s.kind === 'merge_series'}
                    <Button
                      variant="secondary"
                      busy={rowBusy}
                      disabled={otherBusy}
                      ariaLabel={rowBusy ? `Merging ${s.title}` : `Merge series: ${s.title}`}
                      onclick={() => requestMergeSuggestion(s, idx)}
                    >
                      {rowBusy ? 'Merging…' : 'Merge series'}
                    </Button>
                  {:else if s.kind === 'merge_author'}
                    <Button
                      variant="secondary"
                      busy={rowBusy}
                      disabled={otherBusy}
                      ariaLabel={rowBusy ? `Merging ${s.title}` : `Merge author: ${s.title}`}
                      onclick={() => requestMergeSuggestion(s, idx)}
                    >
                      {rowBusy ? 'Merging…' : 'Merge author'}
                    </Button>
                  {:else if s.kind === 'swap_narrator'}
                    <Button
                      variant="secondary"
                      disabled={Boolean(busySuggestionId)}
                      ariaLabel={`Move to narrator: ${s.source_name || s.title}`}
                      onclick={() => openSwapDialog(s, idx)}
                    >
                      Move to narrator
                    </Button>
                  {/if}
                  <span class="aor-focus-slot" data-focus-action="cleanup-ignore">
                    <Button
                      variant="ghost"
                      disabled={Boolean(busySuggestionId)}
                      ariaLabel={`Ignore ${s.title}`}
                      onclick={() => ignoreSuggestion(s.id, idx)}
                    >
                      Ignore
                    </Button>
                  </span>
                </div>
              </div>
            {/each}
          </div>
        {/if}
      </section>
    </div>
  {/if}
</div>

<ConfirmDialog
  bind:open={organizeConfirmOpen}
  title="Run smart organize?"
  message="Series, authors and collections are regrouped across the library. Files on disk are not touched, and fields you edited by hand stay as they are."
  confirmLabel="Run"
  onconfirm={runSmartOrganize}
/>

<ConfirmDialog
  bind:open={mergeConfirmOpen}
  title={mergeTarget?.suggestion.kind === 'merge_author' ? 'Merge author?' : 'Merge series?'}
  message={mergeTarget
    ? `Merge “${mergeTarget.suggestion.source_name || mergeTarget.suggestion.source_slug || ''}” into “${mergeTarget.suggestion.target_name || mergeTarget.suggestion.target_slug || ''}”? Its books move there and the duplicate ${mergeTarget.suggestion.kind === 'merge_author' ? 'author' : 'series'} is removed.`
    : ''}
  confirmLabel="Merge"
  onconfirm={confirmMergeSuggestion}
  onafterconfirm={handleAfterMergeSuggestion}
  oncancel={() => {
    mergeTarget = null;
  }}
/>

<NarratorMoveDialog
  bind:open={swapDialogOpen}
  suggestion={swapTarget}
  onConfirm={confirmSwapNarrator}
  onafterconfirm={handleSwapDone}
  oncancel={() => {
    swapTarget = null;
  }}
/>

<style>
  .aor-scope,
  .aor-focus-slot {
    display: contents;
  }

  .aor-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .aor-error {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .aor-inline-error {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .aor-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
  }

  .aor-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .aor-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .aor-section:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .aor-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .aor-head-line {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .aor-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .aor-title:focus {
    outline: none;
  }

  .aor-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .aor-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .aor-counts {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
  }

  .aor-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .aor-live {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    max-width: var(--prose-max);
  }

  .aor-live-msg {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-ink);
  }

  .aor-live-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .aor-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .aor-list {
    display: flex;
    flex-direction: column;
  }

  .aor-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .aor-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .aor-row-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .aor-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    color: var(--color-ink);
  }

  .aor-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .aor-item-desc {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .aor-tabular {
    font-variant-numeric: tabular-nums;
  }

  @media (min-width: 640px) {
    .aor-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .aor-actions {
      flex-shrink: 0;
    }
  }
</style>
