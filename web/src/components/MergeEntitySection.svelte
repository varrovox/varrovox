<script lang="ts">
  import { untrack } from 'svelte';
  import { Button, ConfirmDialog, Field } from '../lib/ui';

  export interface MergeCandidate {
    slug: string;
    name: string;
    book_count: number;
  }

  interface Props {
    headingId: string;
    selectLabel: string;
    placeholder: string;
    confirmTitle: string;
    targetName: string;
    candidates: readonly MergeCandidate[];
    disabled?: boolean;
    resetKey?: string;
    buildConfirmMessage: (sourceName: string, targetName: string) => string;
    onMerge: (sourceSlug: string, sourceName: string) => Promise<void>;
    onAfterMerge?: () => void;
  }

  let {
    headingId,
    selectLabel,
    placeholder,
    confirmTitle,
    targetName,
    candidates,
    disabled = false,
    resetKey = '',
    buildConfirmMessage,
    onMerge,
    onAfterMerge,
  }: Props = $props();

  let sourceSlug = $state('');
  let confirmOpen = $state(false);

  $effect(() => {
    void resetKey;
    untrack(() => {
      sourceSlug = '';
      confirmOpen = false;
    });
  });

  let options = $derived([
    { value: '', label: placeholder },
    ...candidates.map((c) => ({
      value: c.slug,
      label: `${c.name} (${c.book_count})`,
    })),
  ]);

  let selectedSource = $derived(candidates.find((c) => c.slug === sourceSlug) ?? null);

  async function handleConfirm() {
    if (!sourceSlug) return;
    const slugToMerge = sourceSlug;
    const nameToMerge = selectedSource?.name || slugToMerge;
    await onMerge(slugToMerge, nameToMerge);
    sourceSlug = '';
  }
</script>

{#if candidates.length > 0}
  <section class="me-section" aria-labelledby={headingId}>
    <h2 id={headingId} class="me-section-title">Merge</h2>
    <div class="me-inline-action">
      <div class="me-select-grow">
        <Field
          as="select"
          label={selectLabel}
          {options}
          {disabled}
          bind:value={sourceSlug}
        />
      </div>
      <Button
        variant="secondary"
        disabled={disabled || !sourceSlug}
        onclick={() => (confirmOpen = true)}
      >
        Merge
      </Button>
    </div>
  </section>

  <ConfirmDialog
    bind:open={confirmOpen}
    title={confirmTitle}
    message={buildConfirmMessage(selectedSource?.name || sourceSlug, targetName)}
    confirmLabel="Merge"
    onconfirm={handleConfirm}
    onafterconfirm={onAfterMerge}
  />
{/if}

<style>
  .me-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .me-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .me-inline-action {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .me-select-grow {
    flex: 1 1 calc(var(--space-14) * 3);
    min-width: 0;
  }
</style>
