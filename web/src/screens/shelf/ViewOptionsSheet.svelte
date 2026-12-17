<script lang="ts">
  import type { ShelfDensity } from '../../lib/format';
  import { normalizeGenreKey, UNCATEGORIZED_GENRE, type GenreOption } from '../../lib/genre';
  import {
    SORT_OPTIONS,
    type FormatCounts,
    type FormatFilter,
    type ReadFilter,
    type SortKey,
  } from '../../lib/shelf';
  import { Button, Dialog, RadioList, ToggleRow, type RadioOption } from '../../lib/ui';
  import GenrePicker from '../../components/GenrePicker.svelte';

  interface Props {
    open?: boolean;
    sortBy: SortKey;
    formatFilter: FormatFilter;
    readFilter: ReadFilter;
    offlineOnly: boolean;
    activeGenre: string;
    activeTag: string;
    collapseSeries: boolean;
    density: ShelfDensity;
    totalBooks: number;
    formatCounts: FormatCounts;
    readCount: number;
    unreadCount: number;
    savedOfflineCount: number;
    isOffline: boolean;
    availableGenres: readonly GenreOption[];
    uncategorizedGenreCount: number;
    availableTags: readonly string[];
    hasActiveFilters: boolean;
    onClearFilters: () => void;
  }

  const MAX_INLINE_TAGS = 8;

  let {
    open = $bindable(false),
    sortBy = $bindable<SortKey>('recent'),
    formatFilter = $bindable<FormatFilter>('all'),
    readFilter = $bindable<ReadFilter>('all'),
    offlineOnly = $bindable(false),
    activeGenre = $bindable(''),
    activeTag = $bindable(''),
    collapseSeries = $bindable(true),
    density = $bindable<ShelfDensity>('compact'),
    totalBooks,
    formatCounts,
    readCount,
    unreadCount,
    savedOfflineCount,
    isOffline,
    availableGenres,
    uncategorizedGenreCount,
    availableTags,
    hasActiveFilters,
    onClearFilters,
  }: Props = $props();

  let showAllTags = $state(false);

  let sortOptions = $derived<RadioOption[]>(
    SORT_OPTIONS.map((o) => ({ value: o.value, label: o.label }))
  );

  let formatOptions = $derived.by<RadioOption[]>(() => {
    const out: RadioOption[] = [{ value: 'all', label: 'All books', count: totalBooks }];
    if (formatCounts.synced > 0) out.push({ value: 'synced', label: 'Synced', count: formatCounts.synced });
    if (formatCounts.ready > 0) out.push({ value: 'ready', label: 'Ready to sync', count: formatCounts.ready });
    if (formatCounts.ebooks > 0) out.push({ value: 'ebooks', label: 'Ebooks', count: formatCounts.ebooks });
    if (formatCounts.audiobooks > 0) out.push({ value: 'audiobooks', label: 'Audiobooks', count: formatCounts.audiobooks });
    if (formatCounts.ai > 0 && formatCounts.ai < totalBooks) {
      out.push({ value: 'ai', label: 'AI-generated', count: formatCounts.ai });
    }
    return out;
  });

  let readOptions = $derived<RadioOption[]>([
    { value: 'all', label: 'All', count: totalBooks },
    { value: 'unread', label: 'Unread', count: unreadCount },
    { value: 'read', label: 'Read', count: readCount },
  ]);

  const densityOptions: readonly RadioOption[] = [
    { value: 'compact', label: 'Compact' },
    { value: 'comfortable', label: 'Comfortable' },
  ];

  let activeGenreKey = $derived(
    activeGenre && activeGenre !== UNCATEGORIZED_GENRE ? normalizeGenreKey(activeGenre) : ''
  );

  let visibleTags = $derived.by(() => {
    if (showAllTags || availableTags.length <= MAX_INLINE_TAGS) return availableTags;
    const top = availableTags.slice(0, MAX_INLINE_TAGS);
    if (activeTag && availableTags.includes(activeTag) && !top.includes(activeTag)) {
      return [...top, activeTag];
    }
    return top;
  });

  let hiddenTagCount = $derived(Math.max(0, availableTags.length - visibleTags.length));
</script>

<Dialog bind:open title="View options">
  <section class="vo-section">
    <RadioList
      legend="Sort"
      options={sortOptions}
      value={sortBy}
      onchange={(v) => (sortBy = v as SortKey)}
    />
  </section>

  {#if formatCounts.showBar}
    <section class="vo-section">
      <RadioList
        legend="Show"
        options={formatOptions}
        value={formatFilter}
        onchange={(v) => (formatFilter = v as FormatFilter)}
      />
    </section>
  {/if}

  {#if readCount > 0}
    <section class="vo-section">
      <RadioList
        legend="Reading"
        layout="inline"
        options={readOptions}
        value={readFilter}
        onchange={(v) => (readFilter = v as ReadFilter)}
      />
    </section>
  {/if}

  <section class="vo-section">
    {#if savedOfflineCount > 0 && !isOffline}
      <ToggleRow label="Saved offline only" bind:checked={offlineOnly} />
    {/if}
    <ToggleRow
      label="Group series into stacks"
      hint={formatFilter === 'ready'
        ? 'Books are shown individually while viewing Ready to sync'
        : 'Collapse multi-book series and collections on the shelf'}
      bind:checked={collapseSeries}
    />
  </section>

  {#if availableGenres.length > 0}
    <section class="vo-section">
      <h3 class="vo-heading">Genre</h3>
      <GenrePicker
        mode="single"
        choices={availableGenres}
        activeKey={activeGenreKey}
        maxInline={8}
        label="Filter by genre"
        uncategorizedCount={uncategorizedGenreCount}
        uncategorizedActive={activeGenre === UNCATEGORIZED_GENRE}
        onSelect={(choice) => {
          activeGenre = activeGenreKey === choice.key ? '' : choice.name;
        }}
        onToggleUncategorized={() => {
          activeGenre = activeGenre === UNCATEGORIZED_GENRE ? '' : UNCATEGORIZED_GENRE;
        }}
      />
    </section>
  {/if}

  {#if availableTags.length > 0}
    <section class="vo-section">
      <h3 class="vo-heading">Tags</h3>
      <div class="vo-tags" role="group" aria-label="Filter by tag">
        {#each visibleTags as tag (tag)}
          <button
            type="button"
            class={['vo-tag', { 'vo-tag-active': activeTag === tag }]}
            aria-pressed={activeTag === tag}
            onclick={() => (activeTag = activeTag === tag ? '' : tag)}
          >
            {tag}
          </button>
        {/each}
        {#if hiddenTagCount > 0}
          <button
            type="button"
            class="vo-tag vo-tag-more"
            onclick={() => (showAllTags = true)}
          >
            +{hiddenTagCount} more
          </button>
        {:else if showAllTags && availableTags.length > MAX_INLINE_TAGS}
          <button
            type="button"
            class="vo-tag vo-tag-more"
            onclick={() => (showAllTags = false)}
          >
            Show fewer
          </button>
        {/if}
      </div>
    </section>
  {/if}

  <section class="vo-section vo-phone-only">
    <RadioList
      legend="Cover size"
      layout="inline"
      options={densityOptions}
      value={density}
      onchange={(v) => (density = v as ShelfDensity)}
    />
  </section>

  {#snippet footer()}
    <Button variant="ghost" disabled={!hasActiveFilters} onclick={onClearFilters}>
      Clear filters
    </Button>
    <Button variant="primary" onclick={() => (open = false)}>Done</Button>
  {/snippet}
</Dialog>

<style>
  .vo-section {
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .vo-section:first-child {
    padding-top: 0;
  }

  .vo-section:last-child {
    padding-bottom: 0;
    border-bottom: 0;
  }

  .vo-heading {
    margin: 0 0 var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .vo-tags {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .vo-tag {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line-strong);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      color var(--duration-press) var(--ease-out);
  }

  .vo-tag-active {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
    border-style: solid;
    color: var(--color-btn-ink);
    font-weight: var(--weight-semibold);
  }

  .vo-tag-more {
    border-color: transparent;
    color: var(--color-ink-secondary);
  }

  .vo-tag:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  @media (min-width: 640px) {
    .vo-phone-only {
      display: none;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .vo-tag:hover:not(.vo-tag-active) {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .vo-tag {
      transition-duration: 0.01ms;
    }
  }
</style>
