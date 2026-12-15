<script lang="ts">
  import { tick } from 'svelte';
  import { api } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { buildBulkGenreBody, formatBulkSheetTitle } from '../../lib/bulk';
  import {
    normalizeGenreKey,
    parseGenres,
    toggleGenreInString,
    type GenreOption,
  } from '../../lib/genre';
  import {
    Button,
    Dialog,
    Field,
    RadioList,
    focusFirstInvalidField,
    type RadioOption,
  } from '../../lib/ui';

  interface Props {
    open?: boolean;
    slugs: readonly string[];
    availableGenres?: readonly GenreOption[];
    onComplete: (message: string) => void;
    onCancel?: () => void;
  }

  const MAX_INLINE_GENRES = 10;

  let {
    open = $bindable(false),
    slugs,
    availableGenres = [],
    onComplete,
    onCancel,
  }: Props = $props();

  const MODE_OPTIONS: readonly RadioOption[] = [
    { value: 'add', label: 'Add genres' },
    { value: 'replace', label: 'Replace genre' },
    { value: 'clear', label: 'Clear genre' },
  ];

  let mode = $state<'add' | 'replace' | 'clear'>('add');
  let genreValue = $state('');
  let showAllGenres = $state(false);
  let submitting = $state(false);
  let error = $state('');
  let genreInvalid = $state(false);
  let formEl = $state<HTMLDivElement | null>(null);
  let backTick = $state(0);

  let didComplete = false;
  let pendingMessage = '';

  $effect(() => {
    if (open) {
      mode = 'add';
      genreValue = '';
      showAllGenres = false;
      error = '';
      genreInvalid = false;
      didComplete = false;
      pendingMessage = '';
    }
  });

  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (submitting) {
        backTick++;
        return;
      }
      open = false;
    });
  });

  let selectedKeys = $derived(
    new Set(parseGenres(genreValue).map((g) => normalizeGenreKey(g)))
  );

  let visibleGenres = $derived.by(() => {
    if (showAllGenres || availableGenres.length <= MAX_INLINE_GENRES) return availableGenres;
    const top = availableGenres.slice(0, MAX_INLINE_GENRES);
    const extras = availableGenres
      .slice(MAX_INLINE_GENRES)
      .filter((g) => selectedKeys.has(g.key));
    return extras.length > 0 ? [...top, ...extras] : top;
  });

  let hiddenGenreCount = $derived(Math.max(0, availableGenres.length - visibleGenres.length));

  function toggleSuggestedGenre(name: string) {
    if (submitting) return;
    genreValue = toggleGenreInString(genreValue, name);
    if (genreInvalid && parseGenres(genreValue).length > 0) {
      genreInvalid = false;
      error = '';
    }
  }

  async function handlePrimary() {
    if (submitting) return;
    const built = buildBulkGenreBody(slugs, mode, genreValue);
    if (!built.ok) {
      error = built.error;
      genreInvalid = mode !== 'clear';
      if (genreInvalid) {
        await tick();
        focusFirstInvalidField(formEl, 'input');
      }
      return;
    }

    submitting = true;
    error = '';
    genreInvalid = false;
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      const noun = count === 1 ? 'book' : 'books';
      if (mode === 'clear') {
        pendingMessage = `Cleared genre on ${count} ${noun}.`;
      } else if (mode === 'add') {
        pendingMessage = `Added genre to ${count} ${noun}.`;
      } else {
        pendingMessage = `Updated genre on ${count} ${noun}.`;
      }
      didComplete = true;
      open = false;
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t update the genre.';
    } finally {
      submitting = false;
    }
  }

  function submitOnEnter(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
      e.preventDefault();
      void handlePrimary();
    }
  }

  function handleDialogClose() {
    if (didComplete) {
      const msg = pendingMessage;
      didComplete = false;
      pendingMessage = '';
      onComplete(msg);
    } else {
      onCancel?.();
    }
  }
</script>

<Dialog
  bind:open
  title="Change the genre"
  subtitle={formatBulkSheetTitle(slugs.length)}
  dismissible={!submitting}
  onclose={handleDialogClose}
>
  <div class="bg-body" bind:this={formEl}>
    <RadioList
      legend="Action"
      options={MODE_OPTIONS}
      value={mode}
      onchange={(v) => {
        if (submitting) return;
        mode = v as 'add' | 'replace' | 'clear';
        error = '';
        genreInvalid = false;
      }}
    />

    {#if mode === 'clear'}
      <p class="bg-copy">
        Remove the genre from {slugs.length === 1 ? 'this book' : `all ${slugs.length} books`}.
      </p>
    {:else}
      <Field
        label="Genre"
        placeholder="Science Fiction, Space Opera"
        hint={mode === 'add'
          ? 'Separate multiple with commas. Existing genres on each book are kept.'
          : 'Separate multiple with commas. Replaces each book’s current genre.'}
        required
        autofocus
        bind:value={genreValue}
        readonly={submitting}
        error={genreInvalid ? error : ''}
        oninput={() => {
          if (genreInvalid && parseGenres(genreValue).length > 0) {
            genreInvalid = false;
            error = '';
          }
        }}
        onkeydown={submitOnEnter}
      />

      {#if availableGenres.length > 0}
        <div class="bg-suggestions">
          <span class="bg-suggestions-label">In your library</span>
          <div class="bg-chips" role="group" aria-label="Library genres">
            {#each visibleGenres as g (g.key)}
              {@const active = selectedKeys.has(g.key)}
              <button
                type="button"
                class={['bg-chip', { 'bg-chip-active': active }]}
                aria-pressed={active}
                disabled={submitting}
                onclick={() => toggleSuggestedGenre(g.name)}
              >
                {g.name}
              </button>
            {/each}
            {#if hiddenGenreCount > 0}
              <button
                type="button"
                class="bg-chip bg-chip-more"
                disabled={submitting}
                onclick={() => (showAllGenres = true)}
              >
                +{hiddenGenreCount} more
              </button>
            {:else if showAllGenres && availableGenres.length > MAX_INLINE_GENRES}
              <button
                type="button"
                class="bg-chip bg-chip-more"
                disabled={submitting}
                onclick={() => (showAllGenres = false)}
              >
                Show fewer
              </button>
            {/if}
          </div>
        </div>
      {/if}
    {/if}

    {#if error && !genreInvalid}
      <p class="bg-error" role="alert">{error}</p>
    {/if}
  </div>

  {#snippet footer()}
    <Button variant="ghost" disabled={submitting} onclick={() => (open = false)}>Cancel</Button>
    <Button
      variant={mode === 'clear' ? 'danger' : 'primary'}
      busy={submitting}
      onclick={() => void handlePrimary()}
    >
      {#if mode === 'clear'}
        {submitting ? 'Clearing…' : 'Clear genre'}
      {:else if mode === 'add'}
        {submitting ? 'Adding…' : 'Add'}
      {:else}
        {submitting ? 'Saving…' : 'Save'}
      {/if}
    </Button>
  {/snippet}
</Dialog>

<style>
  .bg-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .bg-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .bg-suggestions {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .bg-suggestions-label {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .bg-chips {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .bg-chip {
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

  .bg-chip-active {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
    color: var(--color-btn-ink);
    font-weight: var(--weight-semibold);
  }

  .bg-chip-more {
    border-color: transparent;
    color: var(--color-ink-secondary);
  }

  .bg-chip:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .bg-chip:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .bg-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }

  @media (hover: hover) and (pointer: fine) {
    .bg-chip:hover:not(.bg-chip-active):not(:disabled) {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .bg-chip {
      transition-duration: 0.01ms;
    }
  }
</style>
