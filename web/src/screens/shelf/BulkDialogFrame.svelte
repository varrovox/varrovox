<script lang="ts">
  import { tick, untrack, type Snippet } from 'svelte';
  import { formatBulkSheetTitle } from '../../lib/bulk';
  import { isIMEComposing } from '../../lib/format';
  import { Button, Dialog, focusFirstInvalidField } from '../../lib/ui';

  interface Props {
    open?: boolean;
    title: string;
    count: number;
    busy?: boolean;
    error?: string;
    primaryLabel?: string;
    primaryVariant?: 'primary' | 'danger';
    onOpenReset?: () => void;
    onPrimary?: () => void | Promise<void>;
    onComplete?: (message: string) => void;
    onCancel?: () => void;
    onClose?: () => void;
    footer?: Snippet;
    children: Snippet;
  }

  let {
    open = $bindable(false),
    title,
    count,
    busy = false,
    error = '',
    primaryLabel = 'Save',
    primaryVariant = 'primary',
    onOpenReset,
    onPrimary,
    onComplete,
    onCancel,
    onClose,
    footer: customFooter,
    children,
  }: Props = $props();

  let formEl = $state<HTMLDivElement | null>(null);
  let didComplete = false;
  let pendingMessage = '';

  $effect(() => {
    if (open) {
      untrack(() => {
        didComplete = false;
        pendingMessage = '';
        onOpenReset?.();
      });
    }
  });

  export function complete(message: string) {
    pendingMessage = message;
    didComplete = true;
    open = false;
  }

  export async function focusInvalid(selector = 'input') {
    await tick();
    focusFirstInvalidField(formEl, selector);
  }

  export function submitOnEnter(e: KeyboardEvent) {
    if (e.key === 'Enter' && !isIMEComposing(e)) {
      e.preventDefault();
      void onPrimary?.();
    }
  }

  function handleDialogClose() {
    if (onClose) {
      onClose();
      return;
    }
    if (didComplete) {
      const msg = pendingMessage;
      didComplete = false;
      pendingMessage = '';
      onComplete?.(msg);
    } else {
      onCancel?.();
    }
  }
</script>

<Dialog
  bind:open
  {title}
  subtitle={formatBulkSheetTitle(count)}
  {busy}
  onclose={handleDialogClose}
>
  <div class="bd-form" bind:this={formEl}>
    {@render children()}
    {#if error}
      <p class="bd-error" role="alert">{error}</p>
    {/if}
  </div>

  {#snippet footer()}
    {#if customFooter}
      {@render customFooter()}
    {:else}
      <Button variant="ghost" disabled={busy} onclick={() => (open = false)}>Cancel</Button>
      <Button variant={primaryVariant} {busy} onclick={() => void onPrimary?.()}>
        {primaryLabel}
      </Button>
    {/if}
  {/snippet}
</Dialog>

<style>
  .bd-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .bd-form :global(.bd-hint) {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .bd-form :global(.bd-copy) {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .bd-form :global(.bd-toggle-wrap) {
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
