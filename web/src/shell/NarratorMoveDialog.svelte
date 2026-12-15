<script lang="ts">
  import type { CleanupSuggestion } from '../lib/api';
  import { pushBackLayer } from '../lib/backStack';
  import { Button, Dialog, Field } from '../lib/ui';

  interface Props {
    open?: boolean;
    suggestion: CleanupSuggestion | null;
    onConfirm: (suggestion: CleanupSuggestion, replacementAuthor: string) => Promise<void>;
    onafterconfirm?: () => void;
    oncancel?: () => void;
  }

  let {
    open = $bindable(false),
    suggestion,
    onConfirm,
    onafterconfirm,
    oncancel,
  }: Props = $props();

  let replacementAuthor = $state('');
  let submitError = $state('');
  let saving = $state(false);
  let backTick = $state(0);
  let didConfirm = false;
  let wasOpen = false;

  let personName = $derived(suggestion?.source_name || suggestion?.source_slug || '');

  $effect(() => {
    if (open && !wasOpen) {
      replacementAuthor = '';
      submitError = '';
      didConfirm = false;
    }
    wasOpen = open;
  });

  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (saving) {
        backTick++;
        return;
      }
      open = false;
    });
  });

  async function submit() {
    if (saving || !suggestion) return;
    submitError = '';
    saving = true;
    try {
      await onConfirm(suggestion, replacementAuthor.trim());
      didConfirm = true;
      open = false;
    } catch (e: unknown) {
      submitError = e instanceof Error && e.message ? e.message : 'Cleanup action failed';
    } finally {
      saving = false;
    }
  }

  function handleClose() {
    if (didConfirm) {
      onafterconfirm?.();
    } else {
      oncancel?.();
    }
  }
</script>

<Dialog
  bind:open
  title="Move to narrator"
  subtitle={personName || undefined}
  dismissible={!saving}
  onclose={handleClose}
>
  <div class="nm-body">
    {#if suggestion?.description}
      <p class="nm-desc">{suggestion.description}</p>
    {/if}
    <Field
      label="Replacement author (optional)"
      hint="Leave blank to clear the author"
      bind:value={replacementAuthor}
      readonly={saving}
      autofocus
      onkeydown={(e) => {
        if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229 && !saving) {
          e.preventDefault();
          void submit();
        }
      }}
    />
    {#if submitError}
      <p class="nm-submit-error" role="alert">{submitError}</p>
    {/if}
  </div>

  {#snippet footer()}
    <Button variant="ghost" disabled={saving} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" busy={saving} onclick={() => void submit()}>
      {saving ? 'Moving…' : 'Move to narrator'}
    </Button>
  {/snippet}
</Dialog>

<style>
  .nm-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .nm-desc {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .nm-submit-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
  }
</style>
