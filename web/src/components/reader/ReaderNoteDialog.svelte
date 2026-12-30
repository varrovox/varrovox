<script lang="ts">
  import { Button, Dialog, Field } from '../../lib/ui';

  interface Props {
    open?: boolean;
    quote: string;
    editing: boolean;
    noteDraft: string;
    saving: boolean;
    onSave: () => void | Promise<void>;
  }

  let {
    open = $bindable(false),
    quote,
    editing,
    noteDraft = $bindable(''),
    saving,
    onSave,
  }: Props = $props();
</script>

<Dialog bind:open title={editing ? 'Edit note' : 'Add note'} busy={saving}>
  <div class="note-dialog-body">
    {#if quote}
      <p class="note-dialog-quote">“{quote}”</p>
    {/if}
    <Field
      as="textarea"
      label="Note"
      hideLabel
      rows={4}
      placeholder="Write a note about this passage…"
      autofocus
      disabled={saving}
      bind:value={noteDraft}
    />
  </div>
  {#snippet footer()}
    <Button variant="ghost" disabled={saving} onclick={() => (open = false)}>Cancel</Button>
    <Button
      variant="primary"
      disabled={saving || (!editing && !noteDraft.trim())}
      onclick={() => void onSave()}
    >
      {saving ? 'Saving…' : 'Save note'}
    </Button>
  {/snippet}
</Dialog>

<style>
  .note-dialog-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }
  .note-dialog-quote {
    margin: 0;
    padding-left: var(--space-3);
    border-left: var(--border-indicator) solid var(--color-line-strong);
    font-family: var(--font-serif);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }
</style>
