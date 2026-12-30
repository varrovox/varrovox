<script lang="ts">
  import { api } from '../../lib/api';
  import { buildBulkGenreBody } from '../../lib/bulk';
  import { parseGenres, type GenreOption } from '../../lib/genre';
  import { ConfirmDialog, Field, RadioList, type RadioOption } from '../../lib/ui';
  import GenrePicker from '../../components/GenrePicker.svelte';
  import BulkDialogFrame from './BulkDialogFrame.svelte';

  interface Props {
    open?: boolean;
    slugs: readonly string[];
    availableGenres?: readonly GenreOption[];
    onComplete: (message: string) => void;
    onCancel?: () => void;
  }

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
  let submitting = $state(false);
  let error = $state('');
  let genreInvalid = $state(false);
  let clearConfirmOpen = $state(false);
  let frameRef = $state<BulkDialogFrame | null>(null);

  let primaryLabel = $derived(
    mode === 'clear'
      ? submitting
        ? 'Clearing…'
        : 'Clear genre'
      : mode === 'add'
        ? submitting
          ? 'Adding…'
          : 'Add'
        : submitting
          ? 'Saving…'
          : 'Save'
  );

  function resetForm() {
    mode = 'add';
    genreValue = '';
    error = '';
    genreInvalid = false;
    clearConfirmOpen = false;
  }

  function handleGenreChipsChange(nextValue: string) {
    if (genreInvalid && parseGenres(nextValue).length > 0) {
      genreInvalid = false;
      error = '';
    }
  }

  async function executeBulkGenre(throwOnError = false) {
    if (submitting) return;
    const built = buildBulkGenreBody(slugs, mode, genreValue);
    if (!built.ok) {
      error = built.error;
      genreInvalid = mode !== 'clear';
      if (genreInvalid) {
        await frameRef?.focusInvalid('input');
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
      const msg =
        mode === 'clear'
          ? `Cleared genre on ${count} ${noun}.`
          : mode === 'add'
            ? `Added genre to ${count} ${noun}.`
            : `Updated genre on ${count} ${noun}.`;
      frameRef?.complete(msg);
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t update the genre.';
      if (throwOnError) throw e;
    } finally {
      submitting = false;
    }
  }

  async function handlePrimary() {
    if (submitting) return;
    if (mode === 'clear') {
      clearConfirmOpen = true;
      return;
    }
    await executeBulkGenre(false);
  }
</script>

<BulkDialogFrame
  bind:this={frameRef}
  bind:open
  title="Change the genre"
  count={slugs.length}
  busy={submitting}
  error={genreInvalid ? '' : error}
  {primaryLabel}
  primaryVariant={mode === 'clear' ? 'danger' : 'primary'}
  onOpenReset={resetForm}
  onPrimary={handlePrimary}
  {onComplete}
  {onCancel}
>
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
    <p class="bd-copy">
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
      onkeydown={(e) => frameRef?.submitOnEnter(e)}
    />

    {#if availableGenres.length > 0}
      <div class="bg-suggestions">
        <span class="bg-suggestions-label">In your library</span>
        <GenrePicker
          choices={availableGenres.map((g) => ({ key: g.key, name: g.name }))}
          bind:value={genreValue}
          disabled={submitting}
          resetKey={open}
          label="Library genres"
          onChange={handleGenreChipsChange}
        />
      </div>
    {/if}
  {/if}
</BulkDialogFrame>

<ConfirmDialog
  bind:open={clearConfirmOpen}
  title="Clear genre?"
  message={`Remove the genre from ${slugs.length === 1 ? 'this book' : `all ${slugs.length} selected books`}?`}
  confirmLabel="Clear genre"
  tone="danger"
  onconfirm={() => executeBulkGenre(true)}
/>

<style>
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
</style>
