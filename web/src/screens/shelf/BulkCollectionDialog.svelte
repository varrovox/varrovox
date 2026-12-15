<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { api, type CollectionSummary } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    buildBulkAddCollectionBody,
    buildEditableCollectionOptions,
    formatBulkSheetTitle,
    NEW_COLLECTION_OPTION,
  } from '../../lib/bulk';
  import { Button, Dialog, Field, Select, focusFirstInvalidField } from '../../lib/ui';

  interface Props {
    open?: boolean;
    slugs: readonly string[];
    collectionsList?: readonly CollectionSummary[];
    onComplete: (message: string) => void;
    onCancel?: () => void;
  }

  let {
    open = $bindable(false),
    slugs,
    collectionsList = [],
    onComplete,
    onCancel,
  }: Props = $props();

  let selectedValue = $state(NEW_COLLECTION_OPTION);
  let newName = $state('');
  let submitting = $state(false);
  let error = $state('');
  let invalidField = $state<'' | 'select' | 'name'>('');
  let formEl = $state<HTMLDivElement | null>(null);
  let backTick = $state(0);

  let didComplete = false;
  let pendingMessage = '';

  let options = $derived(buildEditableCollectionOptions(collectionsList));
  let creatingNew = $derived(selectedValue === NEW_COLLECTION_OPTION);

  $effect(() => {
    if (open) {
      untrack(() => {
        const editable = collectionsList.filter((c) => c.can_edit);
        selectedValue = editable[0]?.slug ?? NEW_COLLECTION_OPTION;
        newName = '';
        error = '';
        invalidField = '';
        didComplete = false;
        pendingMessage = '';
      });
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
    const built = buildBulkAddCollectionBody(slugs, selectedValue, newName);
    if (!built.ok) {
      error = built.error;
      invalidField = creatingNew ? 'name' : 'select';
      await tick();
      focusFirstInvalidField(formEl, 'input, select');
      return;
    }

    submitting = true;
    error = '';
    invalidField = '';
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      const colLabel =
        built.body.collection_name ||
        collectionsList.find((c) => c.slug === built.body.collection_slug)?.name ||
        'collection';
      pendingMessage = `Added ${count} ${count === 1 ? 'book' : 'books'} to “${colLabel}”.`;
      didComplete = true;
      open = false;
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t add books to the collection.';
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
  title="Add to a collection"
  subtitle={formatBulkSheetTitle(slugs.length)}
  dismissible={!submitting}
  onclose={handleDialogClose}
>
  <div class="bd-form" bind:this={formEl}>
    <div data-invalid={invalidField === 'select' ? 'true' : undefined}>
      <Select
        label="Collection"
        {options}
        disabled={submitting}
        bind:value={selectedValue}
        onchange={() => {
          if (error) error = '';
          if (invalidField) invalidField = '';
        }}
      />
    </div>

    {#if creatingNew}
      <div data-invalid={invalidField === 'name' ? 'true' : undefined}>
        <Field
          label="Name"
          placeholder="e.g. Summer reading"
          required
          autofocus
          readonly={submitting}
          bind:value={newName}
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
      Add to collection
    </Button>
  {/snippet}
</Dialog>

<style>
  .bd-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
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
