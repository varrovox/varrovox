<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    type CleanupSuggestion,
    type JobRow,
    type MetadataStats,
  } from '../lib/api';
  import {
    Button,
    ConfirmDialog,
    Dialog,
    ProgressBar,
    Skeleton,
    focusAfterRowRemoval,
    focusIsLost,
  } from '../lib/ui';
  import NarratorMoveDialog from './NarratorMoveDialog.svelte';
  import {
    pruneIgnoredCleanupIds,
    readIgnoredCleanupIds,
    writeIgnoredCleanupIds,
  } from '../lib/organize';
  import { slugRenames } from '../lib/slugRenames';

  interface Props {
    open?: boolean;
    activeEnrichJob?: JobRow | null;
    discoverEnabled?: boolean;
    onLibraryChanged?: () => void;
    onJobCreated?: (job: JobRow) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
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

  let dialogRef = $state<Dialog | null>(null);
  let sheetScopeEl = $state<HTMLDivElement | null>(null);
  let enrichHeadingEl = $state<HTMLHeadingElement | null>(null);
  let suggHeadingEl = $state<HTMLHeadingElement | null>(null);
  let reloadSeq = 0;
  let statsSeq = 0;
  let suggestionsSeq = 0;
  let wasOpen = false;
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
    // A full reload supersedes a section retry in flight; that retry can no longer clear its own flag.
    statsRetrying = false;
    suggestionsRetrying = false;
    const retryingFromError = !silent && !hasLoadedOnce && Boolean(loadError);
    if (!silent) {
      loading = true;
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

      if (retryingFromError) {
        await tick();
        dialogRef?.focusTitle();
      }
    } finally {
      if (seq === reloadSeq) loading = false;
    }
  }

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
    if (running && pendingStopFocus && open) {
      pendingStopFocus = false;
      void tick().then(() => {
        const stopBtn = sheetScopeEl?.querySelector<HTMLElement>(
          '[data-focus-action="enrich-stop"] button'
        );
        stopBtn?.focus({ preventScroll: true });
      });
    } else if (wasEnrichRunning && !running && open) {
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

  $effect(() => {
    if (open && !wasOpen) {
      loadError = '';
      void reload(false);
    } else if (!open && wasOpen) {
      reloadSeq++;
      statsSeq++;
      suggestionsSeq++;
      loading = false;
      statsRetrying = false;
      suggestionsRetrying = false;
      pendingStopFocus = false;
      swapDialogOpen = false;
      swapTarget = null;
      organizeConfirmOpen = false;
    }
    wasOpen = open;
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
          ? 'Fetching missing covers in the background. Progress is in Activity.'
          : 'Fetching missing covers and details in the background. Progress is in Activity.'
      );
      await tick();
      if (pendingStopFocus && activeEnrichJob && open) {
        pendingStopFocus = false;
        sheetScopeEl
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
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cleanup-ignore"]', idx);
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
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cleanup-ignore"]', swapFocusIdx);
    });
  }

  function ignoreSuggestion(id: string, idx: number) {
    const next = new Set(dismissedCleanupIds);
    next.add(id);
    dismissedCleanupIds = next;
    writeIgnoredCleanupIds(next);
    void tick().then(() => {
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cleanup-ignore"]', idx);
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

<div class="org-sheet-scope" bind:this={sheetScopeEl}>
  <Dialog
    bind:this={dialogRef}
    bind:open
    title="Organize and metadata"
    subtitle="Covers, missing details and tidy-up"
    placement="end"
    width="wide"
  >
    {#if loading && !hasLoadedOnce && !loadError}
      <div class="org-loading" role="status" aria-busy="true">
        <span class="sr-only">Loading organize and metadata details</span>
        <div class="org-sk-row">
          <Skeleton width="title" />
          <Skeleton width="full" size="sm" />
          <Skeleton width="short" size="sm" />
        </div>
        <div class="org-sk-row">
          <Skeleton width="title" />
          <Skeleton width="full" size="sm" />
        </div>
      </div>
    {:else if loadError && !hasLoadedOnce}
      <div class="org-error-box" role="alert">
        <p class="org-error-text">{loadError}</p>
        <Button variant="primary" busy={loading} onclick={() => void reload(false)}>
          {loading ? 'Trying again…' : 'Try again'}
        </Button>
      </div>
    {:else}
      {#if discoverEnabled || activeEnrichJob}
        <section class="org-section" aria-labelledby="org-enrich-heading">
        <h3
          id="org-enrich-heading"
          class="org-section-title"
          tabindex="-1"
          bind:this={enrichHeadingEl}
        >
          Missing covers and details
        </h3>
        {#if statsError && !hasLoadedStats}
          <div class="org-inline-error" role="alert">
            <p class="org-error-text">{statsError}</p>
            <Button variant="secondary" busy={statsRetrying} onclick={() => void retryStats()}>
              {statsRetrying ? 'Trying again…' : 'Try again'}
            </Button>
          </div>
        {:else if statsLine}
          <p class="org-counts">{statsLine}</p>
        {/if}
        <p class="org-copy">
          Looks up high-confidence matches from Audible, Apple Books and Open Library to fill missing covers and details without overwriting locked edits or touching files on disk.
        </p>

        {#if activeEnrichJob}
          {@const isQueued = activeEnrichJob.status === 'queued'}
          {@const pct = Math.max(0, Math.min(100, activeEnrichJob.progress_pct || 0))}
          <div class="org-live">
            <p class="org-live-msg">
              {isQueued ? 'Queued' : activeEnrichJob.progress_msg || 'Filling missing details…'}
            </p>
            <ProgressBar
              value={pct}
              indeterminate={isQueued}
              label="Metadata fill progress"
              tone="neutral"
            />
            <div class="org-live-foot">
              <span class="org-meta org-tabular">{isQueued ? 'Waiting' : `${pct}%`}</span>
              <span class="org-focus-slot" data-focus-action="enrich-stop">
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
          <div class="org-actions">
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

      <section
        class={['org-section', { 'org-section-divided': discoverEnabled || Boolean(activeEnrichJob) }]}
        aria-labelledby="org-smart-heading"
      >
        <h3 id="org-smart-heading" class="org-section-title">Smart organize</h3>
        <p class="org-copy">
          Detects numbered series folders, fixes broken or repeated tags, cleans narrator/author swaps, and collapses huge publisher catalogs into collections. Your files on disk are never touched, and manually edited fields stay locked.
        </p>
        <div class="org-actions">
          <Button
            variant="secondary"
            busy={reorganizing}
            onclick={() => (organizeConfirmOpen = true)}
          >
            {reorganizing ? 'Organizing…' : 'Run smart organize'}
          </Button>
        </div>
      </section>

      <section class="org-section org-section-divided" aria-labelledby="org-sugg-heading">
        <div class="org-section-head">
          <h3 id="org-sugg-heading" class="org-section-title" tabindex="-1" bind:this={suggHeadingEl}>
            Suggestions
          </h3>
          {#if hasLoadedSuggestions}
            <span class="org-section-count">{visibleCleanup.length}</span>
          {/if}
        </div>

        {#if suggestionsError && !hasLoadedSuggestions}
          <div class="org-inline-error" role="alert">
            <p class="org-error-text">{suggestionsError}</p>
            <Button
              variant="secondary"
              busy={suggestionsRetrying}
              onclick={() => void retrySuggestions()}
            >
              {suggestionsRetrying ? 'Trying again…' : 'Try again'}
            </Button>
          </div>
        {:else if visibleCleanup.length === 0}
          {#if hiddenIgnoredCount > 0}
            <div class="org-ignored-row">
              <p class="org-empty">
                {hiddenIgnoredCount === 1
                  ? '1 suggestion ignored on this device.'
                  : `All ${hiddenIgnoredCount} suggestions ignored on this device.`}
              </p>
              <Button variant="ghost" onclick={restoreIgnoredSuggestions}>
                Show ignored
              </Button>
            </div>
          {:else}
            <p class="org-empty">
              No duplicate series, duplicate authors or narrator mix-ups found.
            </p>
          {/if}
        {:else}
          <div class="org-list">
            {#each visibleCleanup as s, idx (s.id)}
              {@const rowBusy = busySuggestionId === s.id}
              {@const otherBusy = Boolean(busySuggestionId) && !rowBusy}
              <div class="org-row">
                <p class="org-item-title">{s.title}</p>
                <p class="org-meta org-tabular">{suggestionMeta(s)}</p>
                <p class="org-item-desc">{s.description}</p>
                <div class="org-actions">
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
                  <span class="org-focus-slot" data-focus-action="cleanup-ignore">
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
          {#if hiddenIgnoredCount > 0}
            <div class="org-ignored-foot">
              <Button variant="ghost" onclick={restoreIgnoredSuggestions}>
                Show {hiddenIgnoredCount} ignored
              </Button>
            </div>
          {/if}
        {/if}
      </section>
    {/if}
  </Dialog>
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
  .org-sheet-scope {
    display: contents;
  }

  .org-focus-slot {
    display: contents;
  }

  .org-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .org-sk-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-bottom: var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .org-sk-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .org-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .org-inline-error {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .org-section-title:focus {
    outline: none;
  }

  .org-section-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .org-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .org-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .org-section-divided {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .org-section-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .org-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .org-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .org-counts {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .org-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .org-live {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0 var(--space-1);
  }

  .org-live-msg {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .org-live-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .org-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    padding-top: var(--space-1);
  }

  .org-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .org-ignored-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .org-ignored-foot {
    margin-top: var(--space-2);
    display: flex;
    justify-content: flex-start;
  }

  .org-list {
    display: flex;
    flex-direction: column;
  }

  .org-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .org-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .org-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .org-item-desc {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .org-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .org-tabular {
    font-variant-numeric: tabular-nums;
  }
</style>
