<script lang="ts">
  import { tick } from 'svelte';
  import { api } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    buildBulkAuthorBody,
    formatBulkSheetTitle,
    formatBulkSwapConfirmMessage,
  } from '../../lib/bulk';
  import {
    Button,
    ConfirmDialog,
    Dialog,
    Field,
    RadioList,
    focusFirstInvalidField,
    type RadioOption,
  } from '../../lib/ui';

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
  let formEl = $state<HTMLDivElement | null>(null);
  let swapConfirmOpen = $state(false);
  let backTick = $state(0);

  let didComplete = false;
  let pendingMessage = '';
  let pendingSwapMessage = '';

  $effect(() => {
    if (open) {
      mode = 'set';
      authorValue = '';
      narratorValue = '';
      replacementAuthor = '';
      error = '';
      swapConfirmOpen = false;
      didComplete = false;
      pendingMessage = '';
      pendingSwapMessage = '';
    }
  });

  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (submitting || swapConfirmOpen) {
        backTick++;
        return;
      }
      open = false;
    });
  });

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
      await tick();
      focusFirstInvalidField(formEl, 'input');
      return;
    }

    submitting = true;
    error = '';
    authorInvalid = false;
    try {
      const res = await api.bulkOrganizeBooks(built.body);
      const count = res.updated;
      pendingMessage = `Updated author on ${count} ${count === 1 ? 'book' : 'books'}.`;
      didComplete = true;
      open = false;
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
    pendingMessage = pendingSwapMessage;
    pendingSwapMessage = '';
    didComplete = true;
    open = false;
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
  title="Change the author"
  subtitle={formatBulkSheetTitle(slugs.length)}
  dismissible={!submitting && !swapConfirmOpen}
  onclose={handleDialogClose}
>
  <div class="bd-form" bind:this={formEl}>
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
          placeholder="e.g. Will Wight"
          required
          autofocus
          readonly={submitting}
          bind:value={authorValue}
          oninput={() => {
            if (error) error = '';
            if (authorInvalid) authorInvalid = false;
          }}
          onkeydown={submitOnEnter}
        />
      </div>
      <Field
        label="Narrator (optional)"
        placeholder="Leave blank to keep existing"
        readonly={submitting}
        bind:value={narratorValue}
        onkeydown={submitOnEnter}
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
        onkeydown={submitOnEnter}
      />
    {/if}

    {#if error}
      <p class="bd-error" role="alert">{error}</p>
    {/if}
  </div>

  {#snippet footer()}
    <Button variant="ghost" disabled={submitting} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" busy={submitting} onclick={() => void handlePrimary()}>
      {mode === 'swap' ? 'Move to narrator' : 'Save'}
    </Button>
  {/snippet}
</Dialog>

<ConfirmDialog
  bind:open={swapConfirmOpen}
  title="Move to narrator?"
  message={formatBulkSwapConfirmMessage(slugs.length, replacementAuthor)}
  confirmLabel="Move to narrator"
  onconfirm={confirmSwap}
  onafterconfirm={handleAfterSwap}
/>

<style>
  .bd-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .bd-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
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
