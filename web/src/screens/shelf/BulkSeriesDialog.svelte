<script lang="ts">
  import { tick } from 'svelte';
  import { api, type SeriesSummary } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { buildBulkSetSeriesBody, formatBulkSheetTitle } from '../../lib/bulk';
  import { Button, Dialog, Field, ToggleRow, focusFirstInvalidField } from '../../lib/ui';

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
  let formEl = $state<HTMLDivElement | null>(null);
  let backTick = $state(0);

  let didComplete = false;
  let pendingMessage = '';

  let seriesNames = $derived(
    Array.from(new Set(seriesList.map((s) => s.name.trim()).filter(Boolean))).sort((a, b) =>
      a.localeCompare(b, undefined, { sensitivity: 'base' })
    )
  );

  $effect(() => {
    if (open) {
      seriesName = '';
      autoNumber = true;
      startIndex = '1';
      error = '';
      invalidField = '';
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

  async function handleSubmit() {
    if (submitting) return;
    const built = buildBulkSetSeriesBody(slugs, seriesName, autoNumber, startIndex);
    if (!built.ok) {
      error = built.error;
      invalidField = !seriesName.trim() ? 'series' : 'start';
      await tick();
      focusFirstInvalidField(formEl, 'input');
      return;
    }

    submitting = true;
    error = '';
    invalidField = '';
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      pendingMessage = `Added ${count} ${count === 1 ? 'book' : 'books'} to “${built.body.series_name}”.`;
      didComplete = true;
      open = false;
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t add books to the series.';
    } finally {
      submitting = false;
    }
  }

  function submitOnEnter(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
      e.preventDefault();
      void handleSubmit();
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
  title="Add to a series"
  subtitle={formatBulkSheetTitle(slugs.length)}
  dismissible={!submitting}
  onclose={handleDialogClose}
>
  <div class="bd-form" bind:this={formEl}>
    <div data-invalid={invalidField === 'series' ? 'true' : undefined}>
      <Field
        label="Series"
        list={listId}
        placeholder="e.g. Cradle"
        required
        autofocus
        readonly={submitting}
        bind:value={seriesName}
        oninput={() => {
          if (error) error = '';
          if (invalidField) invalidField = '';
        }}
        onkeydown={submitOnEnter}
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
          onkeydown={submitOnEnter}
        />
      </div>
    {/if}

    {#if error}
      <p class="bd-error" role="alert">{error}</p>
    {/if}
  </div>

  {#snippet footer()}
    <Button variant="ghost" disabled={submitting} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" busy={submitting} onclick={() => void handleSubmit()}>
      Add to series
    </Button>
  {/snippet}
</Dialog>

<style>
  .bd-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .bd-toggle-wrap {
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .bd-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
  }
</style>
