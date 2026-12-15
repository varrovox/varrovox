<script lang="ts">
  import { onDestroy, tick } from 'svelte';
  import { api, bookCoverUrl, type BookDetail } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { displayBookTitle } from '../../lib/shelf';
  import { Button, Cover, Dialog, Field, Icon, ListRow } from '../../lib/ui';

  interface Props {
    open?: boolean;
    detail: BookDetail;
    coverSrc?: string;
    onApplied: (updated: BookDetail) => void;
    onOpenMatchMetadata: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    detail,
    coverSrc,
    onApplied,
    onOpenMatchMetadata,
    onNotify,
  }: Props = $props();

  let fileInputEl = $state<HTMLInputElement | null>(null);
  let urlWrapEl = $state<HTMLDivElement | null>(null);

  let coverFile = $state<File | null>(null);
  let coverPreviewUrl = $state<string | null>(null);
  let urlInput = $state('');
  let urlError = $state('');
  let submitError = $state('');
  let uploadingFile = $state(false);
  let uploadingUrl = $state(false);
  let backTick = $state(0);
  let wasOpen = false;

  let busy = $derived(uploadingFile || uploadingUrl);
  let bookDisplayTitle = $derived(
    displayBookTitle(
      detail.summary.title,
      detail.summary.subtitle,
      detail.summary.series || detail.series_links?.[0]?.series_name
    ) || detail.summary.title
  );
  let currentCoverSrc = $derived(
    coverSrc !== undefined
      ? coverSrc
      : detail.summary.cover_path
        ? bookCoverUrl(detail.summary.slug, detail.summary.updated_at, detail.summary.cover_path)
        : ''
  );

  function revokePreview() {
    if (coverPreviewUrl) {
      URL.revokeObjectURL(coverPreviewUrl);
      coverPreviewUrl = null;
    }
  }

  onDestroy(revokePreview);

  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (busy) {
        backTick++;
        return;
      }
      open = false;
    });
  });

  $effect(() => {
    if (open && !wasOpen) {
      coverFile = null;
      revokePreview();
      urlInput = '';
      urlError = '';
      submitError = '';
      if (fileInputEl) fileInputEl.value = '';
    } else if (!open && wasOpen) {
      coverFile = null;
      revokePreview();
      if (fileInputEl) fileInputEl.value = '';
    }
    wasOpen = open;
  });

  function handleFilePick(files: FileList | null) {
    revokePreview();
    submitError = '';
    if (!files || files.length === 0) {
      coverFile = null;
      return;
    }
    const f = files[0];
    coverFile = f;
    coverPreviewUrl = URL.createObjectURL(f);
  }

  async function saveUploadedFile() {
    if (!coverFile || busy) return;
    uploadingFile = true;
    submitError = '';
    let updated: BookDetail | null = null;
    try {
      updated = await api.uploadBookCoverFile(detail.summary.slug, coverFile);
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Cover upload failed.';
      submitError = msg;
      onNotify(msg, true);
    } finally {
      uploadingFile = false;
    }
    if (updated) {
      onApplied(updated);
      onNotify('Cover updated.');
      open = false;
    }
  }

  async function fetchFromUrl() {
    if (busy) return;
    const u = urlInput.trim();
    if (!u) {
      urlError = 'Enter an image address';
      await tick();
      urlWrapEl?.querySelector<HTMLElement>('input')?.focus({ preventScroll: true });
      return;
    }
    urlError = '';
    submitError = '';
    uploadingUrl = true;
    let updated: BookDetail | null = null;
    try {
      updated = await api.uploadBookCoverURL(detail.summary.slug, u);
    } catch (e: unknown) {
      const msg =
        e instanceof Error && e.message
          ? e.message
          : 'Could not download cover from that address.';
      submitError = msg;
      onNotify(msg, true);
    } finally {
      uploadingUrl = false;
    }
    if (updated) {
      onApplied(updated);
      onNotify('Cover downloaded and saved.');
      open = false;
    }
  }

  function handleUrlKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229 && !busy) {
      e.preventDefault();
      void fetchFromUrl();
    }
  }
</script>

<Dialog
  bind:open
  title="Change cover"
  subtitle={bookDisplayTitle}
  dismissible={!busy}
>
  <div class="cd-body">
    <div class="cd-current">
      <div class="cd-preview-frame">
        {#if coverPreviewUrl}
          <img class="cd-preview-img" src={coverPreviewUrl} alt="Selected cover preview" />
        {:else}
          <Cover
            src={currentCoverSrc}
            title={bookDisplayTitle}
            size="fluid"
          />
        {/if}
      </div>

      <div class="cd-upload-col">
        <input
          bind:this={fileInputEl}
          type="file"
          accept="image/jpeg,image/png,image/webp"
          hidden
          onchange={(e) => handleFilePick((e.target as HTMLInputElement).files)}
        />

        <div class="cd-upload-actions">
          <Button
            variant="secondary"
            disabled={busy}
            onclick={() => fileInputEl?.click()}
          >
            {coverFile ? 'Choose another image' : 'Choose image'}
          </Button>
          {#if coverFile}
            <Button
              variant="primary"
              busy={uploadingFile}
              disabled={uploadingUrl}
              onclick={() => void saveUploadedFile()}
            >
              {uploadingFile ? 'Uploading…' : 'Save cover'}
            </Button>
          {/if}
        </div>

        {#if coverFile}
          <p class="cd-filename">{coverFile.name}</p>
        {/if}

        <p class="cd-hint">
          Up to 5 MB. Files in your library folders are not touched.
        </p>
      </div>
    </div>

    <div class="cd-section">
      <div class="cd-field-wrap" bind:this={urlWrapEl}>
        <Field
          label="Or paste an image address"
          type="url"
          placeholder="https://example.com/cover.jpg"
          bind:value={urlInput}
          error={urlError}
          readonly={busy}
          oninput={() => {
            if (urlError) urlError = '';
            if (submitError) submitError = '';
          }}
          onkeydown={handleUrlKeydown}
        />
      </div>
      <div class="cd-url-action">
        <Button
          variant="secondary"
          busy={uploadingUrl}
          disabled={uploadingFile || (!uploadingUrl && !urlInput.trim())}
          onclick={() => void fetchFromUrl()}
        >
          {uploadingUrl ? 'Fetching…' : 'Fetch and save'}
        </Button>
      </div>
    </div>

    {#if submitError}
      <p class="cd-alert" role="alert">{submitError}</p>
    {/if}

    <div class="cd-section">
      <ListRow
        title="Find a cover online"
        subtitle="Search Audible, Apple Books and Open Library"
        disabled={busy}
        onclick={() => {
          open = false;
          onOpenMatchMetadata();
        }}
      >
        {#snippet leading()}<Icon name="search" size="md" />{/snippet}
      </ListRow>
    </div>
  </div>
</Dialog>

<style>
  .cd-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }

  .cd-current {
    display: flex;
    align-items: flex-start;
    gap: var(--space-4);
  }

  .cd-preview-frame {
    width: var(--cover-hero-sm);
    flex-shrink: 0;
  }

  .cd-preview-img {
    width: 100%;
    aspect-ratio: 2 / 3;
    object-fit: cover;
    display: block;
    border-radius: var(--radius-sm);
    border: var(--border-hairline) solid var(--color-line-cover);
    background: var(--color-surface-subtle);
  }

  .cd-upload-col {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-2);
  }

  .cd-upload-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .cd-filename {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .cd-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
    max-width: var(--prose-max);
  }

  .cd-section {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .cd-field-wrap {
    display: contents;
  }

  .cd-url-action {
    display: flex;
    align-items: center;
  }

  .cd-alert {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
    overflow-wrap: anywhere;
  }
</style>
