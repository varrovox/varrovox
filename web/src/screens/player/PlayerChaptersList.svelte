<script lang="ts">
  import type { AlignmentChapter } from '../../lib/api';
  import { formatChapterClock } from '../../lib/book';
  import { isAlignmentChapterSavedLocally } from '../../lib/player';
  import { Button, Field } from '../../lib/ui';
  import ChapterRow from '../book/ChapterRow.svelte';

  const FILTER_THRESHOLD = 10;

  interface Props {
    chapters: readonly AlignmentChapter[];
    activeFile: string;
    activeIdx: number;
    playing: boolean;
    currentSec: number;
    durationSec: number;
    isOffline: boolean;
    hasOfflineRecord: boolean;
    savedAudioFiles: ReadonlySet<string>;
    /** Increment to scroll the active chapter row into view (e.g., when a sheet opens). */
    scrollTrigger?: number;
    /** Keep the chapter filter pinned at the top inside a scrollable dialog sheet. */
    stickyFilter?: boolean;
    onSelectChapter: (chapter: AlignmentChapter) => void;
  }

  let {
    chapters,
    activeFile,
    activeIdx,
    playing,
    currentSec,
    durationSec,
    isOffline,
    hasOfflineRecord,
    savedAudioFiles,
    scrollTrigger = 0,
    stickyFilter = false,
    onSelectChapter,
  }: Props = $props();

  let listEl = $state<HTMLDivElement | null>(null);
  let query = $state('');

  let showFilter = $derived(chapters.length > FILTER_THRESHOLD);
  let normalizedQuery = $derived(query.trim().toLowerCase());
  let visibleEntries = $derived.by(() => {
    const out: Array<{ ch: AlignmentChapter; origIdx: number }> = [];
    for (let i = 0; i < chapters.length; i++) {
      const ch = chapters[i];
      if (normalizedQuery) {
        const idxNum = ch.index || i + 1;
        const haystack = `${idxNum} ${String(idxNum).padStart(2, '0')} ${ch.title}`.toLowerCase();
        if (!haystack.includes(normalizedQuery)) continue;
      }
      out.push({ ch, origIdx: i });
    }
    return out;
  });

  export function scrollCurrentIntoView() {
    const cur = listEl?.querySelector<HTMLElement>('.chapter-row.is-current');
    if (cur && typeof cur.scrollIntoView === 'function') {
      cur.scrollIntoView({ block: 'center' });
    }
  }

  $effect(() => {
    if (scrollTrigger <= 0) return;
    query = '';
    // Wait one animation frame after dialog open so layout geometry is ready.
    const id = requestAnimationFrame(() => {
      scrollCurrentIntoView();
    });
    return () => cancelAnimationFrame(id);
  });

  function buildActiveStateLine(ch: AlignmentChapter): string {
    const durMs = ch.duration_ms || Math.round(durationSec * 1000);
    const posMs = Math.max(0, Math.round(currentSec * 1000));
    const verb = playing ? 'Playing ·' : 'Paused at';
    if (durMs > 0) {
      return `${verb} ${formatChapterClock(posMs, false)} of ${formatChapterClock(durMs, true)}`;
    }
    return playing ? 'Playing' : 'Paused';
  }
</script>

{#if showFilter}
  <div class={['player-chapter-filter', { 'player-chapter-filter-sticky': stickyFilter }]}>
    <Field
      label="Filter chapters"
      hideLabel
      type="search"
      leadingIcon="search"
      placeholder="Filter chapters"
      bind:value={query}
      enterkeyhint="search"
    />
  </div>
{/if}

<div class="player-chapter-list" bind:this={listEl}>
  {#if visibleEntries.length === 0 && normalizedQuery}
    <div class="player-chapter-empty">
      <p class="player-chapter-empty-copy">No chapters match “{query.trim()}”.</p>
      <Button variant="ghost" onclick={() => (query = '')}>Clear filter</Button>
    </div>
  {:else}
    {#each visibleEntries as { ch, origIdx: i } (ch.file)}
      {@const current = ch.file === activeFile}
      {@const earlier = activeIdx >= 0 && i < activeIdx}
      {@const savedLocally = hasOfflineRecord && isAlignmentChapterSavedLocally(ch, savedAudioFiles)}
      {@const unavailable = isOffline && !savedLocally}
      {@const durMs = ch.duration_ms || (current ? Math.round(durationSec * 1000) : 0)}
      {@const durationText = durMs > 0 ? formatChapterClock(durMs, true) : 'Audio'}
      {@const progressPct =
        current && durMs > 0
          ? Math.max(0, Math.min(100, Math.round(((currentSec * 1000) / durMs) * 100)))
          : 0}

      <ChapterRow
        index={ch.index || i + 1}
        title={ch.title}
        {durationText}
        monoDuration={durMs > 0}
        {current}
        {earlier}
        stateLine={current ? buildActiveStateLine(ch) : ''}
        {progressPct}
        {savedLocally}
        unavailableText={unavailable ? 'Not saved' : ''}
        disabled={unavailable}
        onclick={() => onSelectChapter(ch)}
      />
    {/each}
  {/if}
</div>

<style>
  .player-chapter-filter {
    margin-bottom: var(--space-3);
  }

  .player-chapter-filter-sticky {
    position: sticky;
    top: calc(var(--space-4) * -1);
    z-index: 1;
    background: var(--color-surface);
    padding: var(--space-4) 0 var(--space-3);
    margin: calc(var(--space-4) * -1) 0 0;
  }

  .player-chapter-list {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .player-chapter-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-2);
    padding: var(--space-5) 0;
  }

  .player-chapter-empty-copy {
    margin: 0;
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }
</style>
