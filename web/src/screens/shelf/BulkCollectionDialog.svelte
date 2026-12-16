<script lang="ts">
  import { api, type CollectionSummary } from '../../lib/api';
  import {
    buildBulkAddCollectionBody,
    buildEditableCollectionOptions,
    NEW_COLLECTION_OPTION,
  } from '../../lib/bulk';
  import { Field } from '../../lib/ui';
  import BulkDialogFrame from './BulkDialogFrame.svelte';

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
  let frameRef = $state<BulkDialogFrame | null>(null);

  let options = $derived(buildEditableCollectionOptions(collectionsList));
  let creatingNew = $derived(selectedValue === NEW_COLLECTION_OPTION);

  function resetForm() {
    const editable = collectionsList.filter((c) => c.can_edit);
    selectedValue = editable[0]?.slug ?? NEW_COLLECTION_OPTION;
    newName = '';
    error = '';
    invalidField = '';
  }

  async function handleSubmit() {
    if (submitting) return;
    const built = buildBulkAddCollectionBody(slugs, selectedValue, newName);
    if (!built.ok) {
      error = built.error;
      invalidField = creatingNew ? 'name' : 'select';
      await frameRef?.focusInvalid('input, select');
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
      frameRef?.complete(`Added ${count} ${count === 1 ? 'book' : 'books'} to “${colLabel}”.`);
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t add books to the collection.';
    } finally {
      submitting = false;
    }
  }
</script>

<BulkDialogFrame
  bind:this={frameRef}
  bind:open
  title="Add to a collection"
  count={slugs.length}
  busy={submitting}
  {error}
  primaryLabel="Add to collection"
  onOpenReset={resetForm}
  onPrimary={handleSubmit}
  {onComplete}
  {onCancel}
>
  <div data-invalid={invalidField === 'select' ? 'true' : undefined}>
    <Field
      as="select"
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
        onkeydown={(e) => frameRef?.submitOnEnter(e)}
      />
    </div>
  {/if}
</BulkDialogFrame>
