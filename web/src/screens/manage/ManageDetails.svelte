<script lang="ts">
  import { tick } from 'svelte';
  import { api, type BookDetail, type SeriesSummary, type ServerMeta } from '../../lib/api';
  import { normalizeGenreKey, parseGenres, toggleGenreInString } from '../../lib/genre';
  import { validateBookDetailsDraft, type BookDetailsDraft } from '../../lib/manage';
  import { focusIsLost } from '../../lib/ui/focus';
  import { Button, ConfirmDialog, Field } from '../../lib/ui';
  import { measureClamp } from '../detail/clamp';

  interface Props {
    slug: string;
    detail: BookDetail;
    draft: BookDetailsDraft;
    meta: ServerMeta | null;
    allSeries: readonly SeriesSummary[];
    allGenres?: readonly string[];
    isOffline: boolean;
    saving: boolean;
    isDirty: boolean;
    onOpenMatchMetadata: () => void;
    onOpenCover: () => void;
    onSave: () => void;
    onUpdated: (updated: BookDetail) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    detail,
    draft = $bindable(),
    meta,
    allSeries,
    allGenres = [],
    isOffline,
    saving,
    isDirty,
    onOpenMatchMetadata,
    onOpenCover,
    onSave,
    onUpdated,
    onNotify,
  }: Props = $props();

  // Shown under the field as soon as it cannot be read; Save refuses while any is set.
  let errors = $derived(validateBookDetailsDraft(draft, detail.config));

  const MAX_INLINE_GENRES = 10;

  let descExpanded = $state(false);
  let descOverflows = $state(false);
  let showAllGenres = $state(false);
  let fetchingSummary = $state(false);
  let fetchSummaryError = $state('');

  let unlockConfirmOpen = $state(false);
  let unlocking = $state(false);
  let unlockError = $state('');
  let refocusAfterUnlock = $state(false);

  let lockedFields = $derived(detail.summary.locked_fields || []);
  let lockedList = $derived(lockedFields.join(', '));
  let sourceFormat = $derived((detail.config.source_format || '').trim().toUpperCase());
  let conversionWarnings = $derived(detail.config.conversion_warnings || []);
  let description = $derived((detail.config.description || '').trim());
  let seriesEmpty = $derived(!draft.series.trim());
  let canFetchSummary = $derived(
    !description && Boolean(meta?.discover_enabled) && !isOffline
  );

  let draftGenreKeys = $derived(
    new Set(parseGenres(draft.genre).map((g) => normalizeGenreKey(g)))
  );
  let visibleGenreChoices = $derived.by(() => {
    if (showAllGenres || allGenres.length <= MAX_INLINE_GENRES) return allGenres;
    const top = allGenres.slice(0, MAX_INLINE_GENRES);
    const extras = allGenres
      .slice(MAX_INLINE_GENRES)
      .filter((g) => draftGenreKeys.has(normalizeGenreKey(g)));
    return extras.length > 0 ? [...top, ...extras] : top;
  });
  let hiddenGenreChoiceCount = $derived(
    Math.max(0, allGenres.length - visibleGenreChoices.length)
  );

  $effect(() => {
    void slug;
    descExpanded = false;
    descOverflows = false;
    showAllGenres = false;
    fetchSummaryError = '';
    unlockError = '';
    unlockConfirmOpen = false;
    refocusAfterUnlock = false;
  });

  // After a confirmed unlock the Unlock row leaves, sometimes only once the page has re-read the
  // book, and takes focus with it. Runs after the DOM update, so the row is already gone here.
  $effect(() => {
    if (!refocusAfterUnlock || lockedFields.length > 0) return;
    refocusAfterUnlock = false;
    void tick().then(() => {
      if (focusIsLost()) {
        document.getElementById('mb-details-heading')?.focus({ preventScroll: true });
      }
    });
  });

  function handleTitleFocusOut() {
    if (!draft.title.trim()) {
      draft.title = detail.config.title || detail.summary.title || '';
    }
  }

  function handleSeriesInput(val: string) {
    draft.series = val;
    if (!val.trim()) {
      draft.series_index = '';
    }
  }

  function handleFieldKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229 && !saving && isDirty) {
      e.preventDefault();
      onSave();
    }
  }

  async function confirmUnlock() {
    if (lockedFields.length === 0 || unlocking) return;
    unlocking = true;
    unlockError = '';
    try {
      const updated = await api.patchConfig(slug, { unlock_fields: lockedFields });
      onUpdated(updated);
      onNotify('Unlocked edited details.');
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not unlock edited details.';
      unlockError = msg;
      onNotify(msg, true);
      throw e;
    } finally {
      unlocking = false;
    }
  }

  async function handleFetchSummary() {
    if (fetchingSummary || isOffline) return;
    fetchingSummary = true;
    fetchSummaryError = '';
    try {
      const res = await api.fetchBookSummary(slug);
      descExpanded = false;
      onUpdated(res.detail);
      onNotify(`Summary added from ${res.source}.`);
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'No summary found.';
      fetchSummaryError = msg;
      onNotify(msg, true);
    } finally {
      fetchingSummary = false;
    }
  }
</script>

<section class="md-section" aria-labelledby="mb-details-heading">
  <h2 id="mb-details-heading" class="md-heading" tabindex="-1">Details</h2>

  <div class="md-toolbar">
    <Button variant="secondary" disabled={saving} onclick={onOpenMatchMetadata}>
      Match metadata
    </Button>
    <Button variant="secondary" disabled={saving} onclick={onOpenCover}>
      Change cover
    </Button>
  </div>

  <div class="md-fields">
    <div class="md-field-wrap" onfocusout={handleTitleFocusOut}>
      <Field
        label="Title"
        bind:value={draft.title}
        readonly={saving}
        onkeydown={handleFieldKeydown}
      />
    </div>

    <div class="md-pair">
      <Field
        label="Author"
        placeholder="Author name"
        bind:value={draft.author}
        readonly={saving}
        onkeydown={handleFieldKeydown}
      />
      <Field
        label="Narrator"
        placeholder="Narrator name"
        bind:value={draft.narrator}
        readonly={saving}
        onkeydown={handleFieldKeydown}
      />
    </div>

    <div class="md-pair md-pair-series">
      <div>
        <Field
          label="Series"
          placeholder="Series name"
          list="mb-series-suggestions"
          value={draft.series}
          readonly={saving}
          oninput={(e) => handleSeriesInput((e.target as HTMLInputElement).value)}
          onkeydown={handleFieldKeydown}
        />
        <datalist id="mb-series-suggestions">
          {#each allSeries as s (s.id || s.slug)}
            <option value={s.name}></option>
          {/each}
        </datalist>
      </div>
      <Field
        label="Book number"
        type="text"
        inputmode="decimal"
        error={errors.series_index}
        bind:value={draft.series_index}
        disabled={seriesEmpty}
        readonly={saving}
        onkeydown={handleFieldKeydown}
      />
    </div>

    <div class="md-pair md-pair-year">
      <Field
        label="Year"
        type="text"
        inputmode="numeric"
        error={errors.year}
        bind:value={draft.year}
        readonly={saving}
        onkeydown={handleFieldKeydown}
      />
      <div>
        <Field
          label="Genre"
          placeholder="Fiction, History"
          hint="Separate multiple with commas"
          list="mb-genre-suggestions"
          bind:value={draft.genre}
          readonly={saving}
          onkeydown={handleFieldKeydown}
        />
        {#if allGenres.length > 0}
          <datalist id="mb-genre-suggestions">
            {#each allGenres as g (g.toLowerCase())}
              <option value={g}></option>
            {/each}
          </datalist>
        {/if}
      </div>
    </div>

    {#if allGenres.length > 0}
      <div class="md-genre-picks" role="group" aria-label="Library genres">
        {#each visibleGenreChoices as g (g.toLowerCase())}
          {@const active = draftGenreKeys.has(normalizeGenreKey(g))}
          <button
            type="button"
            class={['md-genre-chip', { 'md-genre-chip-active': active }]}
            aria-pressed={active}
            disabled={saving}
            onclick={() => {
              draft.genre = toggleGenreInString(draft.genre, g);
            }}
          >
            {g}
          </button>
        {/each}
        {#if hiddenGenreChoiceCount > 0}
          <button
            type="button"
            class="md-genre-chip md-genre-chip-more"
            disabled={saving}
            onclick={() => (showAllGenres = true)}
          >
            +{hiddenGenreChoiceCount} more
          </button>
        {:else if showAllGenres && allGenres.length > MAX_INLINE_GENRES}
          <button
            type="button"
            class="md-genre-chip md-genre-chip-more"
            disabled={saving}
            onclick={() => (showAllGenres = false)}
          >
            Show fewer
          </button>
        {/if}
      </div>
    {/if}

    <Field
      label="ISBN"
      mono
      placeholder="978…"
      bind:value={draft.isbn}
      readonly={saving}
      onkeydown={handleFieldKeydown}
    />
  </div>

  {#if conversionWarnings.length > 0 || (sourceFormat && sourceFormat !== 'EPUB')}
    <div class="md-converted" role="note">
      <p class="md-converted-heading">
        {sourceFormat && sourceFormat !== 'EPUB'
          ? `Converted from ${sourceFormat}`
          : 'Conversion notes'}
      </p>
      {#each conversionWarnings as warn}
        <p class="md-converted-copy">{warn}</p>
      {/each}
    </div>
  {/if}

  {#if lockedFields.length > 0}
    <div class="md-locked">
      <p class="md-locked-copy">
        Edited by hand and kept through scans: {lockedList}.
      </p>
      <Button
        variant="ghost"
        busy={unlocking}
        disabled={saving}
        onclick={() => {
          unlockError = '';
          unlockConfirmOpen = true;
        }}
      >
        Unlock
      </Button>
    </div>
    {#if unlockError}
      <p class="md-alert" role="alert">{unlockError}</p>
    {/if}
  {/if}

  <div class="md-summary">
    <h3 class="md-sub-heading">Summary</h3>
    {#if description}
      <p
        class={['md-summary-text', { 'md-summary-clamped': !descExpanded }]}
        use:measureClamp={{
          text: description,
          expanded: descExpanded,
          onChange: (v) => {
            descOverflows = v;
          },
        }}
      >
        {description}
      </p>
      {#if descOverflows || descExpanded}
        <button
          type="button"
          class="md-summary-toggle"
          aria-expanded={descExpanded}
          onclick={() => (descExpanded = !descExpanded)}
        >
          {descExpanded ? 'Show less' : 'Read more'}
        </button>
      {/if}
    {:else}
      <p class="md-muted">No summary yet.</p>
      {#if canFetchSummary}
        <div class="md-summary-actions">
          <Button
            variant="secondary"
            busy={fetchingSummary}
            disabled={saving}
            onclick={() => void handleFetchSummary()}
          >
            {fetchingSummary ? 'Fetching…' : 'Fetch summary'}
          </Button>
        </div>
      {/if}
      {#if fetchSummaryError}
        <p class="md-alert" role="alert">{fetchSummaryError}</p>
      {/if}
    {/if}
  </div>
</section>

<ConfirmDialog
  bind:open={unlockConfirmOpen}
  title="Unlock edited details?"
  message={`The next scan or metadata match may replace: ${lockedList}.`}
  confirmLabel="Unlock"
  onconfirm={confirmUnlock}
  onafterconfirm={() => {
    refocusAfterUnlock = true;
  }}
/>

<style>
  .md-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .md-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .md-heading:focus {
    outline: none;
  }

  .md-toolbar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .md-fields {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .md-field-wrap {
    display: contents;
  }

  .md-pair {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--space-4);
  }

  .md-genre-picks {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
    margin-top: calc(var(--space-2) * -1);
  }

  .md-genre-chip {
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line-strong);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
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

  .md-genre-chip-active {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
    color: var(--color-btn-ink);
    font-weight: var(--weight-semibold);
  }

  .md-genre-chip-more {
    border-color: transparent;
    color: var(--color-ink-secondary);
  }

  .md-genre-chip:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .md-genre-chip:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .md-locked {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .md-locked-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .md-converted {
    padding: var(--space-3) var(--space-4);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface-subtle);
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .md-converted-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .md-converted-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .md-summary {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-2);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .md-sub-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .md-summary-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .md-summary-clamped {
    display: -webkit-box;
    line-clamp: 4;
    -webkit-line-clamp: 4;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .md-summary-toggle {
    min-height: var(--tap-min);
    padding: 0;
    margin: calc(var(--space-2) * -1) 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    cursor: pointer;
    touch-action: manipulation;
  }

  .md-summary-toggle:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .md-muted {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
  }

  .md-summary-actions {
    margin-top: var(--space-1);
  }

  .md-alert {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  @media (min-width: 640px) {
    .md-pair {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }

    .md-pair-series {
      grid-template-columns: minmax(0, 3fr) minmax(0, 1fr);
    }

    .md-pair-year {
      grid-template-columns: minmax(0, 1fr) minmax(0, 2fr);
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .md-summary-toggle:hover {
      text-decoration-color: var(--color-ink);
    }

    .md-genre-chip:hover:not(.md-genre-chip-active):not(:disabled) {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .md-genre-chip {
      transition-duration: 0.01ms;
    }
  }
</style>
