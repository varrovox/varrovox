<script lang="ts">
  import Button from './Button.svelte';
  import Dialog from './Dialog.svelte';

  interface Props {
    open?: boolean;
    title: string;
    message: string;
    confirmLabel?: string;
    cancelLabel?: string;
    tone?: 'default' | 'danger';
    busy?: boolean;
    /** Register a backStack layer while open (default true). Set false when caller owns the back layer. */
    manageBackLayer?: boolean;
    onconfirm: () => void | Promise<void>;
    onafterconfirm?: () => void;
    oncancel?: () => void;
    onerror?: (err: unknown) => void;
  }

  let {
    open = $bindable(false),
    title,
    message,
    confirmLabel = 'Confirm',
    cancelLabel = 'Cancel',
    tone = 'default',
    busy = false,
    manageBackLayer = true,
    onconfirm,
    onafterconfirm,
    oncancel,
    onerror,
  }: Props = $props();

  let confirming = $state(false);
  let errorMessage = $state('');
  let didConfirm = false;
  let isBusy = $derived(busy || confirming);

  $effect(() => {
    if (open) {
      didConfirm = false;
      errorMessage = '';
    }
  });

  async function handleConfirm() {
    if (isBusy) return;
    confirming = true;
    errorMessage = '';
    try {
      await onconfirm();
      didConfirm = true;
      open = false;
    } catch (err: unknown) {
      errorMessage =
        err instanceof Error && err.message
          ? err.message
          : 'Could not complete that action. Try again.';
      onerror?.(err);
    } finally {
      confirming = false;
    }
  }

  function handleCancel() {
    if (isBusy) return;
    open = false;
  }

  function handleDialogClose() {
    if (didConfirm) {
      onafterconfirm?.();
    } else {
      oncancel?.();
    }
  }
</script>

<Dialog
  bind:open
  {title}
  closeLabel={cancelLabel}
  busy={isBusy}
  {manageBackLayer}
  onclose={handleDialogClose}
>
  <p class="vv-confirm-message">{message}</p>
  {#if errorMessage}
    <p class="vv-confirm-error" role="alert">{errorMessage}</p>
  {/if}

  {#snippet footer()}
    <Button variant="ghost" disabled={isBusy} onclick={handleCancel}>{cancelLabel}</Button>
    <Button
      variant={tone === 'danger' ? 'danger' : 'primary'}
      busy={isBusy}
      onclick={() => void handleConfirm()}
    >
      {confirmLabel}
    </Button>
  {/snippet}
</Dialog>

<style>
  .vv-confirm-message {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .vv-confirm-error {
    margin: var(--space-3) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
  }
</style>
