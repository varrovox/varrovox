<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { api, type BookDetail, type JobRow } from '../../lib/api';
  import { ACCEPTED_EBOOK_EXTENSIONS } from '../../lib/importFiles';
  import type { ManageAudioState } from '../../lib/manageAudio';
  import { Button, ConfirmDialog, Field, Icon, ListRow, ProgressBar, focusIsLost } from '../../lib/ui';
  import LinkBookDialog from './LinkBookDialog.svelte';

  const AUDIO_ACCEPT =
    '.m4b,.m4a,.mp3,.opus,.flac,.ogg,.oga,.wav,.aac,.wma,.jpg,.jpeg,.png,.webp';

  interface Props {
    slug: string;
    bookTitle: string;
    detail: BookDetail;
    state: ManageAudioState;
    /** A render, sync or prepare job already queued or running for this book. */
    activeJob?: JobRow | null;
    onUpdated: (updated: BookDetail) => void;
    onOpenManageAudio: (slug: string) => void;
    onJobCreated?: (job: JobRow) => void;
    onReload: () => Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    bookTitle,
    detail,
    state: audioState,
    activeJob = null,
    onUpdated,
    onOpenManageAudio,
    onJobCreated,
    onReload,
    onNotify,
  }: Props = $props();

  let narratorInput = $state('');
  let uploading = $state(false);
  let uploadPct = $state(0);
  let uploadFileNum = $state(0);
  let uploadFileTotal = $state(0);
  let busyAction = $state<'' | 'sync' | 'realign'>('');
  let actionError = $state('');

  let replaceConfirmOpen = $state(false);
  let pendingAfterReplace = $state<'' | 'upload' | 'link'>('');
  let unlinkConfirmOpen = $state(false);
  let revertConfirmOpen = $state(false);
  let linkDialogOpen = $state(false);

  let audioInputEl = $state<HTMLInputElement | null>(null);
  let epubInputEl = $state<HTMLInputElement | null>(null);
  let headingEl = $state<HTMLHeadingElement | null>(null);
  let refocusFromMode = $state<string | null>(null);
  let confirmedFromMode = '';

  $effect(() => {
    void slug;
    untrack(() => {
      narratorInput = detail.summary.narrator || '';
      uploading = false;
      uploadPct = 0;
      uploadFileNum = 0;
      uploadFileTotal = 0;
      busyAction = '';
      actionError = '';
      replaceConfirmOpen = false;
      pendingAfterReplace = '';
      unlinkConfirmOpen = false;
      revertConfirmOpen = false;
      linkDialogOpen = false;
      refocusFromMode = null;
      confirmedFromMode = '';
    });
  });

  // Restore lost focus only after the dialog has closed AND the old pairing row has left the DOM.
  $effect(() => {
    if (!refocusFromMode) return;
    if (unlinkConfirmOpen || revertConfirmOpen || linkDialogOpen) return;
    if (audioState.pairingMode === refocusFromMode) return;
    refocusFromMode = null;
    void tick().then(() => {
      if (focusIsLost()) {
        headingEl?.focus({ preventScroll: true });
      }
    });
  });

  let uploadStatusText = $derived(
    uploadFileTotal > 1
      ? `Uploading ${uploadFileNum} of ${uploadFileTotal}…`
      : `Uploading… ${uploadPct}%`
  );

  /** The server queues a second sync beside a running one; hold these actions back while a job runs. */
  function heldByJob(): boolean {
    if (!activeJob) return false;
    actionError = 'Wait for the job under Audio to finish, or stop it first.';
    return true;
  }

  function requestUploadAudio() {
    if (uploading || busyAction) return;
    if (heldByJob()) return;
    actionError = '';
    if (audioState.pairingNeedsReplaceConfirm) {
      pendingAfterReplace = 'upload';
      replaceConfirmOpen = true;
      return;
    }
    audioInputEl?.click();
  }

  function requestLinkBook() {
    if (uploading || busyAction) return;
    actionError = '';
    if (audioState.pairingNeedsReplaceConfirm) {
      pendingAfterReplace = 'link';
      replaceConfirmOpen = true;
      return;
    }
    linkDialogOpen = true;
  }

  function confirmReplaceChoice() {
    // Open the native file picker synchronously within the confirm click gesture for upload.
    if (pendingAfterReplace === 'upload') {
      pendingAfterReplace = '';
      audioInputEl?.click();
    }
  }

  function handleAfterReplaceConfirm() {
    if (pendingAfterReplace === 'link') {
      pendingAfterReplace = '';
      linkDialogOpen = true;
    }
  }

  async function handleFilesChosen(files: FileList | null, mode: 'audio' | 'epub') {
    if (!files || files.length === 0 || uploading) return;
    const list = Array.from(files);
    const reqSlug = slug;
    uploading = true;
    uploadPct = 0;
    uploadFileNum = 1;
    uploadFileTotal = list.length;
    actionError = '';
    let lastIdx = 0;
    let lastName = list[0]?.name || '';
    try {
      const uploadId = await api.uploadFilesChunked(list, (p) => {
        uploadPct = p.percent;
        if (p.currentFile && p.currentFile !== lastName) {
          const found = list.findIndex((f, i) => i >= lastIdx && f.name === p.currentFile);
          if (found >= 0) {
            lastIdx = found;
            lastName = p.currentFile;
          }
        }
        uploadFileNum = Math.min(list.length, lastIdx + 1);
      });
      if (slug !== reqSlug) return;
      const narrator = (narratorInput || detail.summary.narrator || '').trim() || undefined;
      const job = await api.alignBook(reqSlug, {
        upload_id: uploadId,
        narrator,
      });
      if (slug !== reqSlug) return;
      onJobCreated?.(job);
      onNotify(
        mode === 'epub'
          ? 'Ebook uploaded. Syncing with the audiobook in the background.'
          : `Uploaded ${list.length} audio file${list.length === 1 ? '' : 's'}. Syncing in the background.`
      );
    } catch (e: unknown) {
      if (slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not start audiobook sync.';
      actionError = msg;
      onNotify(msg, true);
    } finally {
      uploading = false;
      uploadPct = 0;
      uploadFileNum = 0;
      uploadFileTotal = 0;
      if (audioInputEl) audioInputEl.value = '';
      if (epubInputEl) epubInputEl.value = '';
    }
  }

  async function handleSync() {
    if (busyAction || uploading) return;
    if (heldByJob()) return;
    const reqSlug = slug;
    busyAction = 'sync';
    actionError = '';
    try {
      const job = await api.alignBook(reqSlug, {
        narrator: (detail.summary.narrator || '').trim() || undefined,
      });
      if (slug !== reqSlug) return;
      onJobCreated?.(job);
      onNotify('Syncing audiobook in the background.');
    } catch (e: unknown) {
      if (slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not start audiobook sync.';
      actionError = msg;
      onNotify(msg, true);
    } finally {
      if (slug === reqSlug) busyAction = '';
    }
  }

  async function handleRealign() {
    if (busyAction || uploading) return;
    if (heldByJob()) return;
    const reqSlug = slug;
    busyAction = 'realign';
    actionError = '';
    try {
      const job = await api.alignBook(reqSlug, {
        narrator: (detail.summary.narrator || '').trim() || undefined,
        use_cache: false,
      });
      if (slug !== reqSlug) return;
      onJobCreated?.(job);
      onNotify('Re-syncing audiobook in the background.');
    } catch (e: unknown) {
      if (slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not start re-sync.';
      actionError = msg;
      onNotify(msg, true);
    } finally {
      if (slug === reqSlug) busyAction = '';
    }
  }

  async function confirmUnlink() {
    const reqSlug = slug;
    const prevMode = audioState.pairingMode;
    actionError = '';
    try {
      const res = await api.unlinkBook(reqSlug);
      if (slug !== reqSlug) return;
      confirmedFromMode = prevMode;
      if (res.book) {
        onUpdated(res.book);
      } else {
        await onReload();
      }
      onNotify('Unlinked audiobook into a separate book.');
    } catch (e: unknown) {
      if (slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not unlink audiobook.';
      actionError = msg;
      onNotify(msg, true);
      throw e;
    }
  }

  async function confirmRevert() {
    const reqSlug = slug;
    const prevMode = audioState.pairingMode;
    actionError = '';
    try {
      const updated = await api.revertToTTS(reqSlug);
      if (slug !== reqSlug) return;
      confirmedFromMode = prevMode;
      onUpdated(updated);
      onNotify('Switched back to AI narration.');
    } catch (e: unknown) {
      if (slug !== reqSlug) return;
      const msg = e instanceof Error && e.message ? e.message : 'Could not switch to AI voice.';
      actionError = msg;
      onNotify(msg, true);
      throw e;
    }
  }

  function handleAfterModeConfirm() {
    if (confirmedFromMode) {
      refocusFromMode = confirmedFromMode;
      confirmedFromMode = '';
    }
  }

  function handleLinked(res: {
    ok: boolean;
    epub_slug: string;
    audio_slug: string;
    book?: BookDetail;
    job?: JobRow;
    sync_error?: string;
  }) {
    const prevMode = audioState.pairingMode;
    if (res.job) onJobCreated?.(res.job);
    if (res.sync_error) {
      onNotify(`Linked, but sync could not start: ${res.sync_error}`, true);
    } else if (res.job) {
      onNotify('Linked and syncing audiobook in the background.');
    } else {
      onNotify('Linked. Ready to sync.');
    }
    if (res.epub_slug && res.epub_slug !== slug) {
      onOpenManageAudio(res.epub_slug);
      return;
    }
    refocusFromMode = prevMode;
    if (res.book) {
      onUpdated(res.book);
    } else {
      void onReload();
    }
  }
</script>

<section class="apair-section" aria-labelledby="ma-audiobook-heading">
  <h2 id="ma-audiobook-heading" class="apair-heading" tabindex="-1" bind:this={headingEl}>
    Audiobook
  </h2>

  <input
    bind:this={audioInputEl}
    type="file"
    accept={AUDIO_ACCEPT}
    multiple
    hidden
    onchange={(e) => void handleFilesChosen((e.target as HTMLInputElement).files, 'audio')}
  />
  <input
    bind:this={epubInputEl}
    type="file"
    accept={ACCEPTED_EBOOK_EXTENSIONS}
    hidden
    onchange={(e) => void handleFilesChosen((e.target as HTMLInputElement).files, 'epub')}
  />

  {#if audioState.pairingMode === 'add-audio'}
    <p class="apair-lead">Add an audiobook</p>

    <Field
      label="Narrator"
      placeholder="Optional narrator name"
      readonly={uploading}
      bind:value={narratorInput}
      onkeydown={(e) => {
        if (e.key === 'Enter' && (e.isComposing || e.keyCode === 229)) return;
      }}
    />

    {#if uploading}
      <div class="apair-upload" role="status" aria-live="polite">
        <div class="apair-upload-head">
          <span class="apair-upload-text">{uploadStatusText}</span>
          <span class="apair-upload-pct">{uploadPct}%</span>
        </div>
        <ProgressBar tone="neutral" value={uploadPct} label={uploadStatusText} />
      </div>
    {/if}

    <div class="apair-rows">
      <ListRow
        title="Upload audiobook files"
        subtitle="M4B, M4A, MP3, Opus, FLAC, OGG, WAV, AAC or WMA"
        disabled={uploading}
        onclick={requestUploadAudio}
      >
        {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
      </ListRow>
      <ListRow
        title="Link a book already in your library"
        subtitle="Pair and sync an external audiobook without copying files"
        disabled={uploading}
        onclick={requestLinkBook}
      >
        {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
      </ListRow>
    </div>
  {:else if audioState.pairingMode === 'add-epub'}
    <p class="apair-lead">Add the text</p>

    {#if uploading}
      <div class="apair-upload" role="status" aria-live="polite">
        <div class="apair-upload-head">
          <span class="apair-upload-text">{uploadStatusText}</span>
          <span class="apair-upload-pct">{uploadPct}%</span>
        </div>
        <ProgressBar tone="neutral" value={uploadPct} label={uploadStatusText} />
      </div>
    {/if}

    <div class="apair-rows">
      <ListRow
        title="Upload an EPUB"
        subtitle="Attach a DRM-free EPUB to sync with this audiobook"
        disabled={uploading}
        onclick={() => epubInputEl?.click()}
      >
        {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
      </ListRow>
      {#if audioState.pairingCanLinkLibrary}
        <ListRow
          title="Link an ebook already in your library"
          subtitle="Combine and sync with an unmatched EPUB in your library"
          disabled={uploading}
          onclick={() => (linkDialogOpen = true)}
        >
          {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
        </ListRow>
      {/if}
    </div>
  {:else if audioState.pairingMode === 'paired-unsynced' || audioState.pairingMode === 'paired-synced'}
    <p class="apair-state">
      {audioState.pairingMode === 'paired-synced' && detail.summary.has_alignment
        ? 'Synced to the text.'
        : 'Not synced yet.'}
    </p>

    {#if uploading}
      <div class="apair-upload" role="status" aria-live="polite">
        <div class="apair-upload-head">
          <span class="apair-upload-text">{uploadStatusText}</span>
          <span class="apair-upload-pct">{uploadPct}%</span>
        </div>
        <ProgressBar tone="neutral" value={uploadPct} label={uploadStatusText} />
      </div>
    {/if}

    <div class="apair-action-list">
      {#if audioState.pairingCanSync}
        <div class="apair-row">
          <div class="apair-copy">
            <p class="apair-title">Sync</p>
            <p class="apair-desc">Align the linked audiobook with the text.</p>
          </div>
          <div class="apair-action">
            <Button
              variant="secondary"
              busy={busyAction === 'sync'}
              disabled={uploading || (Boolean(busyAction) && busyAction !== 'sync')}
              onclick={() => void handleSync()}
            >
              {busyAction === 'sync' ? 'Starting…' : 'Sync'}
            </Button>
          </div>
        </div>
      {/if}

      {#if audioState.pairingCanRealign}
        <div class="apair-row">
          <div class="apair-copy">
            <p class="apair-title">Sync again</p>
            <p class="apair-desc">Re-run alignment on the existing audiobook without re-uploading.</p>
          </div>
          <div class="apair-action">
            <Button
              variant="secondary"
              busy={busyAction === 'realign'}
              disabled={uploading || (Boolean(busyAction) && busyAction !== 'realign')}
              onclick={() => void handleRealign()}
            >
              {busyAction === 'realign' ? 'Starting…' : 'Sync again'}
            </Button>
          </div>
        </div>
      {/if}

      {#if audioState.pairingCanReplaceAudio}
        <div class="apair-row">
          <div class="apair-copy">
            <p class="apair-title">Replace audio</p>
            <p class="apair-desc">Upload different audiobook files for this book.</p>
          </div>
          <div class="apair-action">
            <Button
              variant="secondary"
              busy={uploading}
              disabled={Boolean(busyAction)}
              onclick={() => audioInputEl?.click()}
            >
              {uploading ? 'Uploading…' : 'Replace audio'}
            </Button>
          </div>
        </div>
      {/if}

      {#if audioState.pairingCanUnlink}
        <div class="apair-row">
          <div class="apair-copy">
            <p class="apair-title">Unlink audiobook</p>
            <p class="apair-desc">Separate the text and the audiobook into two books again.</p>
          </div>
          <div class="apair-action">
            <Button
              variant="secondary"
              disabled={uploading || Boolean(busyAction)}
              onclick={() => (unlinkConfirmOpen = true)}
            >
              Unlink audiobook
            </Button>
          </div>
        </div>
      {/if}

      {#if audioState.pairingCanRevertToTTS}
        <div class="apair-row">
          <div class="apair-copy">
            <p class="apair-title">Use AI voice instead</p>
            <p class="apair-desc">Remove the imported audiobook and switch back to AI narration.</p>
          </div>
          <div class="apair-action">
            <Button
              variant="danger"
              disabled={uploading || Boolean(busyAction)}
              onclick={() => (revertConfirmOpen = true)}
            >
              Use AI voice instead
            </Button>
          </div>
        </div>
      {/if}
    </div>
  {/if}

  {#if actionError}
    <p class="apair-error" role="alert">{actionError}</p>
  {/if}
</section>

<ConfirmDialog
  bind:open={replaceConfirmOpen}
  title="Replace AI narration with an audiobook?"
  message="Existing AI audio and packaged downloads for this book are replaced. Reading progress, highlights and bookmarks stay."
  confirmLabel="Continue"
  onconfirm={confirmReplaceChoice}
  onafterconfirm={handleAfterReplaceConfirm}
  oncancel={() => (pendingAfterReplace = '')}
/>

<ConfirmDialog
  bind:open={unlinkConfirmOpen}
  title="Unlink the audiobook?"
  message="The text and the audio files both stay untouched on disk. They become two separate books again, and Varrovox won’t suggest linking them."
  confirmLabel="Unlink audiobook"
  onconfirm={confirmUnlink}
  onafterconfirm={handleAfterModeConfirm}
/>

<ConfirmDialog
  bind:open={revertConfirmOpen}
  title="Use AI voice instead?"
  message="Removes the imported audiobook files and packaged downloads for this book so you can generate AI narration instead. The EPUB, reading progress, highlights and bookmarks stay."
  confirmLabel="Use AI voice"
  tone="danger"
  onconfirm={confirmRevert}
  onafterconfirm={handleAfterModeConfirm}
/>

{#if audioState.pairingMode === 'add-audio' || audioState.pairingMode === 'add-epub'}
  <LinkBookDialog
    bind:open={linkDialogOpen}
    {slug}
    {bookTitle}
    mode={audioState.pairingMode}
    onLinked={handleLinked}
  />
{/if}

<style>
  .apair-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .apair-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .apair-heading:focus {
    outline: none;
  }

  .apair-lead,
  .apair-state {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .apair-rows {
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .apair-upload {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .apair-upload-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .apair-upload-text,
  .apair-upload-pct {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .apair-action-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .apair-row {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .apair-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .apair-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .apair-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .apair-desc {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .apair-action {
    flex-shrink: 0;
  }

  .apair-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  @media (min-width: 640px) {
    .apair-row {
      flex-direction: row;
      align-items: center;
      justify-content: space-between;
      gap: var(--space-4);
    }
  }
</style>
