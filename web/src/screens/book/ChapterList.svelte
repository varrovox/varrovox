<script lang="ts">
  import type { BookDetail } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    computeChapterAvailability,
    filterBookChapters,
    formatChapterClock,
    isCurrentChapter,
    isEarlierChapter,
    type BookFlags,
    type BookPositionInfo,
    type ChapterFilter,
  } from '../../lib/book';
  import { Button, Field, IconButton } from '../../lib/ui';
  import ChapterRow from './ChapterRow.svelte';

  interface Props {
    slug: string;
    detail: BookDetail;
    flags: BookFlags;
    position: BookPositionInfo | null;
    isAdmin?: boolean;
    isOffline: boolean;
    hasOfflineRecord: boolean;
    savedAudioFiles: ReadonlySet<string>;
    onOpenChapter: (chapterFile: string) => void;
  }

  let {
    slug,
    detail,
    flags,
    position,
    isAdmin = false,
    isOffline,
    hasOfflineRecord,
    savedAudioFiles,
    onOpenChapter,
  }: Props = $props();

  let chapterQuery = $state('');
  let chapterFilter = $state<ChapterFilter>('all');
  let searchWrapEl = $state<HTMLDivElement | null>(null);

  // Reset filter state when navigating to a different book
  $effect(() => {
    void slug;
    chapterQuery = '';
    chapterFilter = 'all';
  });

  let searchActive = $derived(chapterQuery.length > 0);
  $effect(() => {
    if (!searchActive) return;
    return pushBackLayer(() => {
      chapterQuery = '';
      const input = searchWrapEl?.querySelector('input');
      if (input instanceof HTMLElement) input.blur();
    });
  });

  let chapters = $derived(detail.chapters || []);
  let showControls = $derived(chapters.length > 10);
  let showAudioFilter = $derived(
    showControls && flags.unrenderedCount > 0 && flags.unrenderedCount < chapters.length
  );
  let filteredChapters = $derived(filterBookChapters(chapters, chapterQuery, chapterFilter));
  let isFiltered = $derived(Boolean(chapterQuery.trim()) || chapterFilter !== 'all');

  let filterOptions = $derived<readonly { value: ChapterFilter; label: string }[]>([
    { value: 'all', label: `All (${chapters.length})` },
    { value: 'rendered', label: `With audio (${detail.summary.rendered_chapters})` },
    { value: 'unrendered', label: `Text only (${flags.unrenderedCount})` },
  ]);

  let countLabel = $derived(
    isFiltered ? `${filteredChapters.length} of ${chapters.length}` : `${chapters.length}`
  );

  function resetFilter() {
    chapterQuery = '';
    chapterFilter = 'all';
  }

  function handleChapterLink(e: MouseEvent, file: string) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onOpenChapter(file);
  }
</script>

<section class="chapters-section" aria-labelledby="book-chapters-heading">
  <div class="chapters-head">
    <div class="chapters-title-group">
      <h2 id="book-chapters-heading" class="chapters-heading">Chapters</h2>
      {#if chapters.length > 0}
        <span class="chapters-count">{countLabel}</span>
      {/if}
    </div>

    {#if showControls}
      <div class="chapters-controls">
        <div
          class={['chapters-search', { 'chapters-search-has-value': Boolean(chapterQuery) }]}
          bind:this={searchWrapEl}
        >
          <Field
            label="Filter chapters"
            hideLabel
            type="search"
            inputmode="search"
            enterkeyhint="search"
            leadingIcon="search"
            placeholder="Filter chapters"
            bind:value={chapterQuery}
          />
          {#if chapterQuery}
            <span class="chapters-search-clear">
              <IconButton
                icon="x"
                label="Clear chapter filter"
                variant="ghost"
                onclick={() => (chapterQuery = '')}
              />
            </span>
          {/if}
        </div>
      </div>
    {/if}
  </div>

  {#if showAudioFilter}
    <div class="chapters-filter-bar" role="group" aria-label="Filter chapters by audio">
      {#each filterOptions as opt (opt.value)}
        {@const active = chapterFilter === opt.value}
        <button
          type="button"
          class={['chapters-filter-tab', { 'is-active': active }]}
          aria-pressed={active}
          onclick={() => (chapterFilter = opt.value)}
        >
          {opt.label}
        </button>
      {/each}
    </div>
  {/if}

  {#if chapters.length === 0 && flags.needsExtract}
    <div class="chapters-notice">
      <p class="chapters-notice-copy">
        {#if isAdmin && !isOffline}
          Chapters load automatically when you start reading or add audio. Your original EPUB stays
          untouched in your external folder.
        {:else}
          Chapters load automatically when you start reading.
        {/if}
      </p>
    </div>
  {:else if chapters.length === 0}
    <div class="chapters-notice">
      <p class="chapters-notice-copy">No chapters are available for this book yet.</p>
    </div>
  {:else if filteredChapters.length === 0}
    <div class="chapters-notice">
      <p class="chapters-notice-copy">
        {chapterQuery.trim()
          ? `No chapters match “${chapterQuery.trim()}”.`
          : 'No chapters match this filter.'}
      </p>
      <Button variant="secondary" onclick={resetFilter}>Reset filter</Button>
    </div>
  {:else}
    <div class="chapter-list">
      {#each filteredChapters as ch (ch.file)}
        {@const current = isCurrentChapter(detail, ch)}
        {@const earlier = isEarlierChapter(detail, ch)}
        {@const avail = computeChapterAvailability(ch, {
          isOffline,
          isLegacy: flags.isLegacy,
          hasEPUB: flags.hasEPUB,
          hasOfflineRecord,
          savedAudioFiles,
        })}
        {@const durationText =
          ch.rendered && ch.duration_ms > 0
            ? formatChapterClock(ch.duration_ms, true)
            : ch.rendered
              ? 'Audio'
              : flags.isLegacy
                ? 'No audio yet'
                : 'Text only'}
        {@const stateSub = current ? position?.chapterStateLine || 'Current chapter' : ''}

        <ChapterRow
          index={ch.index}
          title={ch.title}
          {durationText}
          monoDuration={Boolean(ch.rendered && ch.duration_ms > 0)}
          {current}
          {earlier}
          stateLine={stateSub}
          progressPct={current && position ? position.chapterProgressPct : 0}
          savedLocally={avail.savedLocally}
          unavailableText={avail.audioUnavailableOffline ? 'Not saved' : ''}
          href={!flags.isLegacy && avail.canOpen
            ? `#/books/${encodeURIComponent(slug)}/listen/${encodeURIComponent(ch.file)}`
            : undefined}
          onclick={!flags.isLegacy && avail.canOpen
            ? (e) => handleChapterLink(e, ch.file)
            : undefined}
        />
      {/each}
    </div>
  {/if}
</section>

<style>
  .chapters-section {
    min-width: 0;
  }

  .chapters-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    margin-bottom: var(--space-3);
  }

  .chapters-title-group {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .chapters-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .chapters-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .chapters-controls {
    width: 100%;
  }

  .chapters-search {
    position: relative;
    width: 100%;
  }

  .chapters-search-clear {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .chapters-search :global(.vv-control::-webkit-search-cancel-button),
  .chapters-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .chapters-search :global(.vv-control:focus-visible) {
    border-color: var(--color-line);
  }

  .chapters-search-has-value :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .chapters-filter-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: stretch;
    gap: 0 var(--space-4);
    margin-bottom: var(--space-1);
  }

  .chapters-filter-tab {
    position: relative;
    appearance: none;
    background: transparent;
    border: 0;
    padding: 0;
    min-height: var(--tap-min);
    display: inline-flex;
    align-items: center;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-secondary);
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .chapters-filter-tab.is-active {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  .chapters-filter-tab.is-active::after {
    content: '';
    position: absolute;
    left: 0;
    right: 0;
    bottom: var(--space-1);
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .chapters-filter-tab:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .chapters-notice {
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .chapters-notice-copy {
    margin: 0;
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .chapter-list {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  @media (min-width: 640px) {
    .chapters-controls {
      width: var(--filter-width);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .chapters-filter-tab:hover {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .chapters-filter-tab {
      transition-duration: 0.01ms;
    }
  }
</style>
