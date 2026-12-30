<script lang="ts">
  import type { JobRow } from '../lib/api';
  import { uploadBookFiles } from '../lib/importFiles';
  import { ACCEPTED_IMPORT_EXTENSIONS } from '../lib/importFormats';
  import { Button, Dialog, Icon } from '../lib/ui';

  interface Props {
    open?: boolean;
    initialFiles?: readonly File[] | null;
    onConsumeInitialFiles?: () => void;
    onJobCreated?: (job: JobRow) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    initialFiles = null,
    onConsumeInitialFiles,
    onJobCreated,
    onNotify,
  }: Props = $props();

  let fileInput = $state<HTMLInputElement | null>(null);
  let uploading = $state(false);
  let progressLabel = $state('');
  let dragOver = $state(false);
  let dragDepth = 0;

  async function runUpload(files: FileList | readonly File[] | null) {
    if (!files || files.length === 0 || uploading) return;
    const started = await uploadBookFiles(files, {
      onStart: () => {
        uploading = true;
      },
      onProgress: (label) => {
        progressLabel = label;
      },
      onJobCreated,
      onNotify,
      onDone: () => {
        uploading = false;
        progressLabel = '';
        if (fileInput) fileInput.value = '';
      },
    });
    if (started) {
      open = false;
    }
  }

  $effect(() => {
    if (open && initialFiles && initialFiles.length > 0 && !uploading) {
      const files = [...initialFiles];
      onConsumeInitialFiles?.();
      void runUpload(files);
    }
  });

  function hasFiles(e: DragEvent): boolean {
    return Array.from(e.dataTransfer?.types || []).includes('Files');
  }
</script>

<Dialog bind:open title="Add book" subtitle="Upload an ebook, document, audiobook, or both together" busy={uploading}>
  <input
    bind:this={fileInput}
    type="file"
    accept={ACCEPTED_IMPORT_EXTENSIONS}
    multiple
    hidden
    onchange={(e) => void runUpload((e.target as HTMLInputElement).files)}
  />

  <div
    class={['add-dropzone', { 'add-dropzone-active': dragOver }]}
    role="region"
    aria-label="Add book files"
    ondragenter={(e) => {
      if (!hasFiles(e)) return;
      dragDepth++;
      dragOver = true;
    }}
    ondragover={(e) => {
      if (hasFiles(e)) e.preventDefault();
    }}
    ondragleave={(e) => {
      if (!hasFiles(e)) return;
      dragDepth = Math.max(0, dragDepth - 1);
      if (dragDepth === 0) dragOver = false;
    }}
    ondrop={(e) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      dragDepth = 0;
      dragOver = false;
      void runUpload(e.dataTransfer?.files || null);
    }}
  >
    <span class="add-drop-icon add-pointer-only" aria-hidden="true">
      <Icon name="upload" size="lg" />
    </span>
    <p class="add-drop-title add-pointer-only">
      {uploading ? progressLabel || 'Uploading files…' : 'Drop files here to add them'}
    </p>
    <div class="add-choose-action">
      <Button
        variant="primary"
        icon="plus"
        disabled={uploading}
        onclick={() => fileInput?.click()}
      >
        {uploading ? progressLabel || 'Adding…' : 'Choose files'}
      </Button>
    </div>
    <p class="add-drop-sub">
      Select one or more ebooks or documents, an audiobook folder of tracks, or one ebook paired with its audio files.
    </p>
  </div>

  {#if uploading}
    <p class="add-progress" role="status">
      {progressLabel || 'Sending files to server…'}
    </p>
  {/if}

  <div class="add-formats">
    <h3 class="add-formats-heading">Accepted formats</h3>
    <p class="add-formats-copy">
      DRM-free ebooks (.epub, .azw3, .kf8, .mobi, .fb2), documents (.docx, .md, .txt, .html, .rtf, and best-effort .pdf for narration), audiobooks (.m4b, .m4a, .mp3, .opus, .flac, .ogg, .wav, .aac, .wma), and optional cover art (.jpg, .png, .webp). Non-EPUB books convert to EPUB automatically on import.
    </p>
  </div>

  {#snippet footer()}
    <Button variant="ghost" disabled={uploading} onclick={() => (open = false)}>Close</Button>
  {/snippet}
</Dialog>

<style>
  .add-dropzone {
    padding: var(--space-5);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface-subtle);
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: var(--space-3);
    transition:
      border-color var(--duration-ui) var(--ease-out),
      background var(--duration-ui) var(--ease-out);
  }

  .add-pointer-only {
    display: none;
  }

  .add-choose-action {
    display: inline-flex;
  }

  .add-dropzone-active {
    border-color: var(--color-ink);
    background: var(--color-surface);
  }

  .add-drop-icon {
    color: var(--color-ink-secondary);
  }

  .add-drop-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .add-drop-sub {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  @media (hover: hover) and (pointer: fine) {
    .add-dropzone {
      padding: var(--space-6) var(--space-5);
      border-style: dashed;
      border-color: var(--color-line-strong);
    }

    .add-drop-icon.add-pointer-only {
      display: inline-flex;
    }

    .add-drop-title.add-pointer-only {
      display: block;
    }

    .add-choose-action {
      order: 3;
    }

    .add-drop-sub {
      order: 2;
    }
  }

  .add-progress {
    margin: var(--space-3) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .add-formats {
    margin-top: var(--space-4);
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .add-formats-heading {
    margin: 0 0 var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .add-formats-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  @media (prefers-reduced-motion: reduce) {
    .add-dropzone {
      transition-duration: 0.01ms;
    }
  }
</style>
