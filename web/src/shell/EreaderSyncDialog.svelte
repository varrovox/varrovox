<script lang="ts">
  import { api, type SyncConfig } from '../lib/api';
  import { createCopyFeedback, selectOnFocus } from '../lib/clipboard.svelte';
  import { Button, ConfirmDialog, Dialog, Field, Skeleton } from '../lib/ui';

  interface Props {
    open?: boolean;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), onNotify }: Props = $props();

  let cfg = $state<SyncConfig | null>(null);
  let loading = $state(false);
  let rotating = $state(false);
  let errMsg = $state('');
  let confirmResetOpen = $state(false);
  const copyFeedback = createCopyFeedback({
    durationMs: 1800,
    onNotify: (msg, isErr) => onNotify(msg, isErr),
  });

  let wasOpen = false;
  $effect(() => {
    if (open && !wasOpen) {
      if (!loading) {
        void load();
      }
    } else if (!open && wasOpen) {
      cfg = null;
      errMsg = '';
      confirmResetOpen = false;
    }
    wasOpen = open;
  });

  async function load() {
    loading = true;
    errMsg = '';
    try {
      cfg = await api.getMySync();
    } catch (e: unknown) {
      errMsg = e instanceof Error && e.message ? e.message : 'Failed to load sync settings';
    } finally {
      loading = false;
    }
  }

  async function confirmRotate() {
    rotating = true;
    try {
      cfg = await api.rotateMySync();
      onNotify('E-reader links reset');
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Failed to reset e-reader links';
      onNotify(msg, true);
      throw e;
    } finally {
      rotating = false;
    }
  }
</script>

{#snippet syncFooter()}
  <div class="sync-foot">
    <p class="sync-foot-note">
      These links work like a password. Anyone who has them can open your shelf.
    </p>
    <Button
      variant="ghost"
      busy={rotating}
      onclick={() => (confirmResetOpen = true)}
    >
      {rotating ? 'Resetting…' : 'Reset links'}
    </Button>
  </div>
{/snippet}

<Dialog
  bind:open
  title="Connect an e-reader"
  subtitle="Send books and keep your place in sync"
  placement="center"
  busy={rotating}
  footer={cfg ? syncFooter : undefined}
>
  <span class="sr-only" aria-live="polite">{copyFeedback.announcement}</span>

  {#if loading && !cfg}
    <div class="sync-loading" role="status">
      <span class="sr-only">Loading e-reader sync links</span>
      <Skeleton variant="line" width="short" size="sm" />
      <Skeleton variant="line" width="full" size="md" />
      <Skeleton variant="line" width="title" size="sm" />
      <Skeleton variant="line" width="full" size="md" />
    </div>
  {:else if errMsg && !cfg}
    <div class="sync-error-box" role="alert">
      <p class="sync-error-text">{errMsg}</p>
      <Button variant="secondary" onclick={() => void load()}>Try again</Button>
    </div>
  {:else if cfg}
    <section class="sync-section" aria-labelledby="sync-koreader-heading">
      <h3 id="sync-koreader-heading" class="sync-section-title">KOReader</h3>
      <p class="sync-copy">
        Works on Kobo, PocketBook, Android and jailbroken Kindle. Add the catalog to download books,
        then choose <strong>Custom sync server</strong> under <strong>Progress sync</strong>.
      </p>

      <div class="sync-field-row" onfocusin={selectOnFocus}>
        <div class="sync-field-input">
          <Field label="OPDS catalog URL" value={cfg.opds_url} readonly mono />
        </div>
        <div class="sync-copy-action">
          <Button
            variant="secondary"
            icon={copyFeedback.isCopied('opds') ? 'check' : 'copy'}
            onclick={() => void copyFeedback.copy(cfg!.opds_url, { key: 'opds', label: 'OPDS catalog URL' })}
          >
            {copyFeedback.isCopied('opds') ? 'Copied' : 'Copy'}
          </Button>
        </div>
      </div>

      <div class="sync-field-row" onfocusin={selectOnFocus}>
        <div class="sync-field-input">
          <Field label="KOSync server URL" value={cfg.kosync_url} readonly mono />
        </div>
        <div class="sync-copy-action">
          <Button
            variant="secondary"
            icon={copyFeedback.isCopied('kosync') ? 'check' : 'copy'}
            onclick={() => void copyFeedback.copy(cfg!.kosync_url, { key: 'kosync', label: 'KOSync server URL' })}
          >
            {copyFeedback.isCopied('kosync') ? 'Copied' : 'Copy'}
          </Button>
        </div>
      </div>
    </section>

    <section class="sync-section sync-section-divided" aria-labelledby="sync-kobo-heading">
      <h3 id="sync-kobo-heading" class="sync-section-title">Kobo (built-in sync)</h3>
      <p class="sync-copy">
        Connect the Kobo by USB, open
        <code class="sync-code">.kobo/Kobo/Kobo eReader.conf</code>, and replace the
        <code class="sync-code">api_endpoint=</code> line under
        <code class="sync-code">[OneStoreServices]</code> with:
      </p>

      <div class="sync-field-row" onfocusin={selectOnFocus}>
        <div class="sync-field-input">
          <Field
            label="Kobo API endpoint"
            value={`api_endpoint=${cfg.kobo_endpoint}`}
            readonly
            mono
          />
        </div>
        <div class="sync-copy-action">
          <Button
            variant="secondary"
            icon={copyFeedback.isCopied('kobo') ? 'check' : 'copy'}
            onclick={() =>
              void copyFeedback.copy(`api_endpoint=${cfg!.kobo_endpoint}`, {
                key: 'kobo',
                label: 'Kobo API endpoint',
              })}
          >
            {copyFeedback.isCopied('kobo') ? 'Copied' : 'Copy'}
          </Button>
        </div>
      </div>
    </section>
  {/if}
</Dialog>

<ConfirmDialog
  bind:open={confirmResetOpen}
  title="Reset e-reader links?"
  message="E-readers using the current links stop syncing until you enter the new ones."
  confirmLabel={rotating ? 'Resetting…' : 'Reset links'}
  tone="danger"
  busy={rotating}
  onconfirm={confirmRotate}
/>

<style>
  .sync-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .sync-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .sync-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .sync-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .sync-section-divided {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .sync-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .sync-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .sync-copy strong {
    color: var(--color-ink);
    font-weight: var(--weight-medium);
  }

  .sync-code {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .sync-field-row {
    display: flex;
    align-items: flex-end;
    gap: var(--space-2);
    min-width: 0;
  }

  .sync-field-input {
    flex: 1;
    min-width: 0;
  }

  .sync-copy-action {
    flex-shrink: 0;
  }

  .sync-foot {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: flex-end;
    gap: var(--space-3);
  }

  .sync-foot-note {
    margin: 0;
    flex: 1 1 var(--filter-width);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }
</style>
