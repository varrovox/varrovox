<script lang="ts">
  import { api, type BookDetail } from '../../lib/api';
  import { offline } from '../../lib/offline.svelte';
  import { Button, ConfirmDialog } from '../../lib/ui';

  interface Props {
    slug: string;
    detail: BookDetail;
    onReset: (updated: BookDetail) => void;
    onRemovingChange?: (removing: boolean) => void;
    onRemoved: (toastMessage: string) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { slug, detail, onReset, onRemovingChange, onRemoved, onNotify }: Props = $props();

  let resetConfirmOpen = $state(false);
  let hideConfirmOpen = $state(false);
  let deleteConfirmOpen = $state(false);
  let pendingRemovedMsg = '';

  let isExternal = $derived(detail.summary.origin === 'external');
  let isMissingExternal = $derived(isExternal && Boolean(detail.summary.missing));
  let canResetExternal = $derived(
    isExternal && !isMissingExternal && Boolean(detail.summary.epub_extracted || detail.summary.has_scan)
  );
  let bookTitle = $derived(detail.summary.title || slug);

  $effect(() => {
    void slug;
    resetConfirmOpen = false;
    hideConfirmOpen = false;
    deleteConfirmOpen = false;
    pendingRemovedMsg = '';
  });

  async function confirmReset() {
    try {
      const updated = await api.resetExternalBookState(slug);
      onReset(updated);
      onNotify(`Reset Varrovox data for “${bookTitle}”.`);
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Reset failed.';
      onNotify(msg, true);
      throw e;
    }
  }

  async function confirmHide() {
    onRemovingChange?.(true);
    try {
      await api.hideBook(slug);
      if (offline.savedBooks[slug]) {
        await offline.removeBookOffline(slug).catch(() => {});
      }
      pendingRemovedMsg = `Hidden “${bookTitle}” from Varrovox.`;
    } catch (e: unknown) {
      onRemovingChange?.(false);
      const msg = e instanceof Error && e.message ? e.message : 'Could not hide book.';
      onNotify(msg, true);
      throw e;
    }
  }

  async function confirmDelete() {
    onRemovingChange?.(true);
    try {
      await api.deleteBook(slug);
      if (offline.savedBooks[slug]) {
        await offline.removeBookOffline(slug).catch(() => {});
      }
      pendingRemovedMsg = `Deleted “${bookTitle}”.`;
    } catch (e: unknown) {
      onRemovingChange?.(false);
      const msg = e instanceof Error && e.message ? e.message : 'Delete failed.';
      onNotify(msg, true);
      throw e;
    }
  }

  function handleAfterRemove() {
    const msg = pendingRemovedMsg;
    pendingRemovedMsg = '';
    if (msg) {
      onRemoved(msg);
    } else {
      onRemovingChange?.(false);
    }
  }
</script>

<section class="mrem-section" aria-labelledby="mb-remove-heading">
  <h2 id="mb-remove-heading" class="mrem-heading">Remove</h2>

  <div class="mrem-list">
    {#if isExternal}
      {#if canResetExternal}
        <div class="mrem-row">
          <div class="mrem-copy">
            <p class="mrem-title">Reset Varrovox data</p>
            <p class="mrem-desc">
              Clears the extracted text and cached audio for this book. Files in your library are not touched.
            </p>
          </div>
          <div class="mrem-action">
            <Button variant="ghost" onclick={() => (resetConfirmOpen = true)}>
              Reset Varrovox data
            </Button>
          </div>
        </div>
      {/if}

      {#if isMissingExternal}
        <div class="mrem-row">
          <div class="mrem-copy">
            <p class="mrem-title">Remove from Varrovox</p>
            <p class="mrem-desc">
              This file is missing from your library. Removes the stale entry and its cached Varrovox data without touching files on disk.
            </p>
          </div>
          <div class="mrem-action">
            <Button variant="danger" onclick={() => (deleteConfirmOpen = true)}>
              Remove
            </Button>
          </div>
        </div>
      {:else}
        <div class="mrem-row">
          <div class="mrem-copy">
            <p class="mrem-title">Hide book</p>
            <p class="mrem-desc">
              Hides it from Varrovox. Files in your library are not touched.
            </p>
          </div>
          <div class="mrem-action">
            <Button variant="ghost" onclick={() => (hideConfirmOpen = true)}>
              Hide book
            </Button>
          </div>
        </div>
      {/if}
    {:else}
      <div class="mrem-row">
        <div class="mrem-copy">
          <p class="mrem-title">Delete book</p>
          <p class="mrem-desc">
            Deletes this book and its audio from the server and its disk.
          </p>
        </div>
        <div class="mrem-action">
          <Button variant="danger" onclick={() => (deleteConfirmOpen = true)}>
            Delete book
          </Button>
        </div>
      </div>
    {/if}
  </div>
</section>

<ConfirmDialog
  bind:open={resetConfirmOpen}
  title="Reset Varrovox data?"
  message="Clears the extracted text and cached audio for this book. Files in your library are not touched."
  confirmLabel="Reset"
  onconfirm={confirmReset}
/>

<ConfirmDialog
  bind:open={hideConfirmOpen}
  title="Hide book?"
  message="Hides it from Varrovox. Files in your library are not touched."
  confirmLabel="Hide book"
  tone="danger"
  onconfirm={confirmHide}
  onafterconfirm={handleAfterRemove}
/>

<ConfirmDialog
  bind:open={deleteConfirmOpen}
  title={isMissingExternal ? 'Remove missing book?' : 'Delete book?'}
  message={isMissingExternal
    ? `Removes the stale entry for “${bookTitle}” from Varrovox. Files in your library are not touched.`
    : `“${bookTitle}” and its audio are deleted from the server and its disk. This cannot be undone.`}
  confirmLabel={isMissingExternal ? 'Remove' : 'Delete book'}
  tone="danger"
  onconfirm={confirmDelete}
  onafterconfirm={handleAfterRemove}
/>

<style>
  .mrem-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-6) 0 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mrem-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .mrem-list {
    display: flex;
    flex-direction: column;
  }

  .mrem-row {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .mrem-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .mrem-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .mrem-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .mrem-desc {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .mrem-action {
    flex-shrink: 0;
  }

  .mrem-action :global(.vv-btn-ghost) {
    margin-left: calc(var(--space-3) * -1);
  }

  @media (min-width: 640px) {
    .mrem-row {
      flex-direction: row;
      align-items: center;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .mrem-action :global(.vv-btn-ghost) {
      margin-left: 0;
    }
  }
</style>
