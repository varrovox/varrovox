<script lang="ts">
  import { api } from '../../lib/api';
  import { buildBulkAuthorBody, formatBulkSwapConfirmMessage } from '../../lib/bulk';
  import { ConfirmDialog, Field, RadioList, type RadioOption } from '../../lib/ui';
  import BulkDialogFrame from './BulkDialogFrame.svelte';

  interface Props {
    open?: boolean;
    slugs: readonly string[];
    onComplete: (message: string) => void;
    onCancel?: () => void;
  }

  let {
    open = $bindable(false),
    slugs,
    onComplete,
    onCancel,
  }: Props = $props();

  const MODE_OPTIONS: readonly RadioOption[] = [
    { value: 'set', label: 'Set the author' },
    { value: 'swap', label: 'Author and narrator are swapped' },
  ];

  let mode = $state<'set' | 'swap'>('set');
  let authorValue = $state('');
  let narratorValue = $state('');
  let replacementAuthor = $state('');
  let submitting = $state(false);
  let error = $state('');
  let authorInvalid = $state(false);
  let swapConfirmOpen = $state(false);
  let frameRef = $state<BulkDialogFrame | null>(null);
  let pendingSwapMessage = '';

  function resetForm() {
    mode = 'set';
    authorValue = '';
    narratorValue = '';
    replacementAuthor = '';
    error = '';
    authorInvalid = false;
    swapConfirmOpen = false;
    pendingSwapMessage = '';
  }

  async function handlePrimary() {
    if (submitting) return;
    if (mode === 'swap') {
      const built = buildBulkAuthorBody(slugs, 'swap', replacementAuthor, '');
      if (!built.ok) {
        error = built.error;
        return;
      }
      error = '';
      swapConfirmOpen = true;
      return;
    }

    const built = buildBulkAuthorBody(slugs, 'set', authorValue, narratorValue);
    if (!built.ok) {
      error = built.error;
      authorInvalid = true;
      await frameRef?.focusInvalid('input');
      return;
    }

    submitting = true;
    error = '';
    authorInvalid = false;
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      frameRef?.complete(`Updated author on ${count} ${count === 1 ? 'book' : 'books'}.`);
    } catch (e: unknown) {
      error = e instanceof Error && e.message ? e.message : 'Couldn’t update the author.';
    } finally {
      submitting = false;
    }
  }

  async function confirmSwap() {
    const built = buildBulkAuthorBody(slugs, 'swap', replacementAuthor, '');
    if (!built.ok) {
      throw new Error(built.error);
    }
    const res = await api.bulkOrganizeBooks(built.body);
    const count = res.updated;
    pendingSwapMessage = replacementAuthor.trim()
      ? `Moved author to narrator on ${count} ${count === 1 ? 'book' : 'books'}.`
      : `Swapped author and narrator on ${count} ${count === 1 ? 'book' : 'books'}.`;
  }

  function handleAfterSwap() {
    if (!pendingSwapMessage) return;
    const msg = pendingSwapMessage;
    pendingSwapMessage = '';
    frameRef?.complete(msg);
  }
</script>

<BulkDialogFrame
  bind:this={frameRef}
  bind:open
  title="Change the author"
  count={slugs.length}
  busy={submitting || swapConfirmOpen}
  {error}
  primaryLabel={mode === 'swap' ? 'Move to narrator' : 'Save'}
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
      mode = v as 'set' | 'swap';
      error = '';
      authorInvalid = false;
    }}
  />

  {#if mode === 'set'}
    <div data-invalid={authorInvalid ? 'true' : undefined}>
      <Field
        label="Author"
        placeholder="e.g. Jane Austen"
        required
        autofocus
        readonly={submitting}
        bind:value={authorValue}
        oninput={() => {
          if (error) error = '';
          if (authorInvalid) authorInvalid = false;
        }}
        onkeydown={(e) => frameRef?.submitOnEnter(e)}
      />
    </div>
    <Field
      label="Narrator (optional)"
      placeholder="Leave blank to keep existing"
      readonly={submitting}
      bind:value={narratorValue}
      onkeydown={(e) => frameRef?.submitOnEnter(e)}
    />
  {:else}
    <p class="bd-hint">
      If a narrator was filed as the author, move the name to Narrator on every chosen book.
    </p>
    <Field
      label="Real author (optional)"
      placeholder="Leave blank to swap with narrator"
      readonly={submitting}
      bind:value={replacementAuthor}
      onkeydown={(e) => frameRef?.submitOnEnter(e)}
    />
  {/if}
</BulkDialogFrame>

<ConfirmDialog
  bind:open={swapConfirmOpen}
  title="Move to narrator?"
  message={formatBulkSwapConfirmMessage(slugs.length, replacementAuthor)}
  confirmLabel="Move to narrator"
  onconfirm={confirmSwap}
  onafterconfirm={handleAfterSwap}
/>
