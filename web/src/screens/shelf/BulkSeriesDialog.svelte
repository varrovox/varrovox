<script lang="ts">
  import { api, type SeriesSummary } from '../../lib/api';
  import { buildBulkSetSeriesBody } from '../../lib/bulk';
  import { Field, ToggleRow } from '../../lib/ui';
  import BulkDialogFrame from './BulkDialogFrame.svelte';

  interface Props {
    open?: boolean;
    slugs: readonly string[];
    seriesList?: readonly SeriesSummary[];
    onComplete: (message: string) => void;
    onCancel?: () => void;
  }

  let {
    open = $bindable(false),
    slugs,
    seriesList = [],
    onComplete,
    onCancel,
  }: Props = $props();

  const uid = $props.id();
  const listId = `${uid}-series-list`;

  let seriesName = $state('');
  let autoNumber = $state(true);
  let startIndex = $state('1');
  let submitting = $state(false);
  let error = $state('');
  let invalidField = $state<'' | 'series' | 'start'>('');
  let frameRef = $state<BulkDialogFrame | null>(null);

  let seriesNames = $derived(
    Array.from(new Set(seriesList.map((s) => s.name.trim()).filter(Boolean))).sort((a, b) =>
      a.localeCompare(b, undefined, { sensitivity: 'base' })
    )
  );

  function resetForm() {
    seriesName = '';
    autoNumber = true;
    startIndex = '1';
    error = '';
    invalidField = '';
  }

  async function handleSubmit() {
    if (submitting) return;
    const built = buildBulkSetSeriesBody(slugs, seriesName, autoNumber, startIndex);
    if (!built.ok) {
      error = built.error;
      invalidField = !seriesName.trim() ? 'series' : 'start';
      await frameRef?.focusInvalid('input');
      return;
    }

    submitting = true;
    error = '';
    invalidField = '';
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      frameRef?.complete(
        `Added ${count} ${count === 1 ? 'book' : 'books'} to “${built.body.series_name}”.`
      );
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t add books to the series.';
    } finally {
      submitting = false;
    }
  }
</script>

<BulkDialogFrame
  bind:this={frameRef}
  bind:open
  title="Add to a series"
  count={slugs.length}
  busy={submitting}
  {error}
  primaryLabel="Add to series"
  onOpenReset={resetForm}
  onPrimary={handleSubmit}
  {onComplete}
  {onCancel}
>
  <div data-invalid={invalidField === 'series' ? 'true' : undefined}>
    <Field
      label="Series"
      list={listId}
      placeholder="e.g. Sherlock Holmes"
      required
      autofocus
      readonly={submitting}
      bind:value={seriesName}
      oninput={() => {
        if (error) error = '';
        if (invalidField) invalidField = '';
      }}
      onkeydown={(e) => frameRef?.submitOnEnter(e)}
    />
  </div>
  <datalist id={listId}>
    {#each seriesNames as name (name)}
      <option value={name}></option>
    {/each}
  </datalist>

  <div class="bd-toggle-wrap">
    <ToggleRow
      label="Number them in this order"
      hint="Numbers books in the order they show on the shelf."
      disabled={submitting}
      bind:checked={autoNumber}
    />
  </div>

  {#if autoNumber}
    <div data-invalid={invalidField === 'start' ? 'true' : undefined}>
      <Field
        label="Start at"
        inputmode="decimal"
        placeholder="1"
        readonly={submitting}
        bind:value={startIndex}
        oninput={() => {
          if (error) error = '';
          if (invalidField) invalidField = '';
        }}
        onkeydown={(e) => frameRef?.submitOnEnter(e)}
      />
    </div>
  {/if}
</BulkDialogFrame>
