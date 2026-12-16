<script lang="ts">
  import { tick } from 'svelte';
  import { api } from '../../lib/api';
  import { Button, Dialog, Field, focusFirstInvalidField } from '../../lib/ui';

  interface Props {
    open?: boolean;
    onCreated?: (created: { id: string; slug: string; name: string }) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), onCreated, onNotify }: Props = $props();

  let name = $state('');
  let description = $state('');
  let nameError = $state('');
  let busy = $state(false);
  let formEl = $state<HTMLFormElement | null>(null);

  $effect(() => {
    if (!open) {
      name = '';
      description = '';
      nameError = '';
    }
  });

  async function submit() {
    if (busy) return;
    const trimmed = name.trim();
    if (!trimmed) {
      nameError = 'Enter a series name.';
      await tick();
      focusFirstInvalidField(formEl, 'input');
      return;
    }
    nameError = '';
    busy = true;
    try {
      const created = await api.createSeries({
        name: trimmed,
        description: description.trim(),
      });
      open = false;
      onNotify(`Created series "${created.name}"`);
      onCreated?.(created);
    } catch (e: any) {
      onNotify(e?.message || 'Could not create series', true);
    } finally {
      busy = false;
    }
  }

  function handleSubmit(e: SubmitEvent) {
    e.preventDefault();
    void submit();
  }
</script>

<Dialog bind:open title="New series" {busy}>
  <form class="org-form" bind:this={formEl} onsubmit={handleSubmit} novalidate>
    <Field
      label="Series name"
      placeholder="e.g. Sherlock Holmes"
      required
      autofocus
      bind:value={name}
      error={nameError}
      oninput={() => {
        if (nameError && name.trim()) nameError = '';
      }}
    />

    <Field
      label="Description"
      as="textarea"
      rows={3}
      hint="Optional"
      placeholder="Short notes about this series"
      bind:value={description}
    />
  </form>

  {#snippet footer()}
    <Button variant="ghost" disabled={busy} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" disabled={busy || !name.trim()} onclick={() => void submit()}>
      {busy ? 'Creating…' : 'Create series'}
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
</style>
