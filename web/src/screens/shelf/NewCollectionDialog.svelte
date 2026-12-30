<script lang="ts">
  import { tick } from 'svelte';
  import { api, type CollectionRow } from '../../lib/api';
  import {
    Button,
    Dialog,
    Field,
    ToggleRow,
    focusFirstInvalidField,
    type FieldOption,
  } from '../../lib/ui';

  interface Props {
    open?: boolean;
    isAdmin?: boolean;
    onCreated?: (created: CollectionRow) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), isAdmin = false, onCreated, onNotify }: Props = $props();

  const KIND_OPTIONS: readonly FieldOption[] = [
    { value: 'manual', label: 'Manual' },
    { value: 'universe', label: 'Universe' },
    { value: 'catalog', label: 'Catalog' },
  ];

  let name = $state('');
  let description = $state('');
  let kind = $state<'manual' | 'universe' | 'catalog'>('manual');
  let shared = $state(true);
  let collapseOnShelf = $state(false);
  let nameError = $state('');
  let busy = $state(false);
  let formEl = $state<HTMLFormElement | null>(null);

  $effect(() => {
    if (!open) {
      name = '';
      description = '';
      kind = 'manual';
      shared = true;
      collapseOnShelf = false;
      nameError = '';
    }
  });

  async function submit() {
    if (busy) return;
    const trimmed = name.trim();
    if (!trimmed) {
      nameError = 'Enter a collection name.';
      await tick();
      focusFirstInvalidField(formEl, 'input');
      return;
    }
    nameError = '';
    busy = true;
    try {
      const created = await api.createCollection({
        name: trimmed,
        description: description.trim(),
        kind,
        shared: isAdmin ? shared : false,
        collapse_on_shelf: isAdmin ? collapseOnShelf : false,
      });
      open = false;
      onNotify(`Created collection "${created.name}"`);
      onCreated?.(created);
    } catch (e: any) {
      onNotify(e?.message || 'Could not create collection', true);
    } finally {
      busy = false;
    }
  }

  function handleSubmit(e: SubmitEvent) {
    e.preventDefault();
    void submit();
  }
</script>

<Dialog bind:open title="New collection" {busy}>
  <form class="org-form" bind:this={formEl} onsubmit={handleSubmit} novalidate>
    <Field
      label="Collection name"
      placeholder="e.g. Classical History, Summer Reads"
      required
      autofocus
      bind:value={name}
      error={nameError}
      oninput={() => {
        if (nameError && name.trim()) nameError = '';
      }}
    />

    <Field
      label="Kind"
      as="select"
      options={KIND_OPTIONS}
      hint="Manual reading list, multi-series universe, or catalog."
      bind:value={kind}
    />

    <Field
      label="Description"
      as="textarea"
      rows={2}
      hint="Optional"
      placeholder="Short notes about this collection"
      bind:value={description}
    />

    {#if isAdmin}
      <div class="org-toggles">
        <ToggleRow label="Shared with household" bind:checked={shared} />
        <ToggleRow
          label="Group its books into one stack on the Library shelf"
          bind:checked={collapseOnShelf}
        />
      </div>
    {/if}
  </form>

  {#snippet footer()}
    <Button variant="ghost" disabled={busy} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" disabled={busy || !name.trim()} onclick={() => void submit()}>
      {busy ? 'Creating…' : 'Create collection'}
    </Button>
  {/snippet}
</Dialog>

<style>
  .org-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .org-form :global(.vv-control:focus-visible) {
    border-color: var(--color-line);
  }

  .org-toggles {
    border-top: var(--border-hairline) solid var(--color-line);
    padding-top: var(--space-1);
  }
</style>
