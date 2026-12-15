<script lang="ts">
  import { tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    formatImportLabel,
    parseJobParams,
    type ActiveImportState,
    type BookSummary,
    type DiscoverDetail,
    type DiscoverItem,
    type DiscoverLink,
    type JobRow,
  } from '../../lib/api';
  import { ACCEPTED_EBOOK_EXTENSIONS, formatImportNotice, isSupportedEbookFilename } from '../../lib/importFiles';
  import { Button, Cover, Dialog, Disclosure, Field, Icon, ListRow, Skeleton } from '../../lib/ui';
  import { measureClamp } from '../detail/clamp';

  interface Props {
    item?: DiscoverItem | null;
    books?: BookSummary[];
    jobs?: JobRow[];
    activeGutenbergImports?: Record<number, ActiveImportState>;
    isAdmin?: boolean;
    onImportGutenberg?: (req: {
      gutenberg_id: number;
      title?: string;
      author?: string;
      request_id?: string;
    }) => Promise<boolean>;
    onJobCreated?: (job: JobRow) => void;
    onOpenBook: (slug: string) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
    onRequestChanged?: (itemId: string, requested: boolean, requestId?: string) => void;
  }

  let {
    item = $bindable<DiscoverItem | null>(null),
    books = [],
    jobs = [],
    activeGutenbergImports = {},
    isAdmin = false,
    onImportGutenberg,
    onJobCreated,
    onOpenBook,
    onNotify,
    onRequestChanged,
  }: Props = $props();

  let dialogOpen = $state(false);
  let detail = $state<DiscoverDetail | null>(null);
  let detailError = $state('');
  let loading = $state(false);
  let uploadJobId = $state('');
  let seenActiveJobId = $state('');
  let importingGutenberg = $state(false);
  let uploading = $state(false);
  let requesting = $state(false);
  let cancelingRequest = $state(false);
  let noteOpen = $state(false);
  let noteText = $state('');
  let expandedDesc = $state(false);
  let descOverflows = $state(false);
  let failedCoverUrls = $state<Set<string>>(new Set());
  let uploadInput = $state<HTMLInputElement | null>(null);
  let dialogScopeEl = $state<HTMLDivElement | null>(null);

  async function keepFocusInDialog() {
    await tick();
    if (!dialogOpen || !dialogScopeEl) return;
    if (document.activeElement && dialogScopeEl.contains(document.activeElement)) return;
    const target =
      dialogScopeEl.querySelector<HTMLElement>(
        '.vv-dialog-foot button:not(:disabled):not([aria-disabled="true"])'
      ) ??
      dialogScopeEl.querySelector<HTMLElement>('.vv-dialog-title[tabindex="-1"]') ??
      dialogScopeEl.querySelector<HTMLElement>('dialog[open]');
    target?.focus();
  }

  let itemKey = $derived(item?.id ?? '');
  let active = $derived<DiscoverItem | DiscoverDetail | null>(detail ?? item);

  // Sync bindable `item` <-> Dialog `open` so Dialog stays mounted through its close cycle.
  $effect(() => {
    dialogOpen = Boolean(item);
  });

  function handleDialogClose() {
    if (item !== null) {
      item = null;
    }
  }

  let gutenbergImportState = $derived<ActiveImportState | undefined>(
    active?.gutenberg_id ? activeGutenbergImports[active.gutenberg_id] : undefined
  );
  let uploadJob = $derived(uploadJobId ? jobs.find((j) => j.id === uploadJobId) ?? null : null);
  let activeImport = $derived.by<ActiveImportState | undefined>(() => {
    if (gutenbergImportState) return gutenbergImportState;
    if (uploadJob && (uploadJob.status === 'queued' || uploadJob.status === 'running')) {
      return {
        phase: uploadJob.status === 'running' ? 'running' : 'queued',
        pct: uploadJob.progress_pct || 0,
        jobId: uploadJob.id,
      };
    }
    return undefined;
  });

  let inLibrarySlug = $derived.by(() => {
    if (detail?.in_library_slug) return detail.in_library_slug;
    if (seenActiveJobId) {
      const doneJob = jobs.find((j) => j.id === seenActiveJobId && j.status === 'done' && j.book_slug);
      if (doneJob) return doneJob.book_slug;
    }
    if (
      uploadJob?.status === 'done' &&
      uploadJob.book_slug &&
      books.some((b) => b.slug === uploadJob.book_slug)
    ) {
      return uploadJob.book_slug;
    }
    const gtId = active?.gutenberg_id;
    if (gtId) {
      for (const j of jobs) {
        if (j.kind === 'extract' && j.status === 'done' && j.book_slug) {
          if (
            parseJobParams(j).gutenberg_id === gtId &&
            books.some((b) => b.slug === j.book_slug)
          ) {
            return j.book_slug;
          }
        }
      }
    }
    return '';
  });

  let displayCover = $derived.by(() => {
    const candidates = [detail?.large_cover_url, active?.cover_url].filter((u): u is string =>
      Boolean(u)
    );
    for (const u of candidates) {
      if (!failedCoverUrls.has(u)) return u;
    }
    return null;
  });

  let factsLine = $derived.by(() => {
    if (!active) return '';
    const parts: string[] = [];
    if (active.year) parts.push(`First published ${active.year}`);
    if (active.pages) parts.push(`about ${active.pages} pages`);
    if (active.isbn) parts.push(`ISBN ${active.isbn}`);
    return parts.join(' · ');
  });

  let subjectsLine = $derived.by(() => {
    const list = (detail?.subjects || active?.subjects || []).filter(Boolean).slice(0, 8);
    return list.join(' · ');
  });

  let standardEbooksLink = $derived(detail?.links?.find((l) => l.id === 'standardebooks') ?? null);

  function linkKindLabel(kind: DiscoverLink['kind']): string {
    if (kind === 'free') return 'Free';
    if (kind === 'borrow') return 'Borrow';
    if (kind === 'buy') return 'Buy';
    return 'Info';
  }

  function markCoverFailed(url: string) {
    if (!url || failedCoverUrls.has(url)) return;
    const next = new Set(failedCoverUrls);
    next.add(url);
    failedCoverUrls = next;
  }

  $effect(() => {
    const key = itemKey;
    const cur = untrack(() => item);
    detail = null;
    detailError = '';
    uploadJobId = '';
    seenActiveJobId = '';
    importingGutenberg = false;
    uploading = false;
    requesting = false;
    cancelingRequest = false;
    noteOpen = false;
    noteText = '';
    expandedDesc = false;
    descOverflows = false;
    failedCoverUrls = new Set();

    if (!key || !cur) return;

    const ac = new AbortController();
    loading = true;
    api
      .discoverDetail(
        {
          ol_work_id: cur.ol_work_id,
          gutenberg_id: cur.gutenberg_id,
          cover_id: cur.cover_id,
          title: cur.title,
          author: cur.author,
          year: cur.year,
          isbn: cur.isbn,
          pages: cur.pages,
        },
        ac.signal
      )
      .then((res) => {
        if (!ac.signal.aborted) {
          detail = res;
        }
      })
      .catch((e: unknown) => {
        if ((e as { name?: string })?.name === 'AbortError' || ac.signal.aborted) return;
        if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
          detailError = e.message || 'Not authorized to load details';
        }
      })
      .finally(() => {
        if (!ac.signal.aborted) loading = false;
      });

    return () => ac.abort();
  });

  $effect(() => {
    void itemKey;
    const id = activeImport?.jobId;
    if (id && id !== untrack(() => seenActiveJobId)) {
      seenActiveJobId = id;
    }
  });

  function close() {
    dialogOpen = false;
    item = null;
  }

  async function importFromGutenberg() {
    const cur = active;
    if (!cur?.gutenberg_id || activeImport || uploading || importingGutenberg) return;
    importingGutenberg = true;
    try {
      if (onImportGutenberg) {
        await onImportGutenberg({
          gutenberg_id: cur.gutenberg_id,
          title: cur.title,
          author: cur.author,
        });
        return;
      }
      const job = await api.discoverImport({
        gutenberg_id: cur.gutenberg_id,
        title: cur.title,
        author: cur.author,
      });
      onJobCreated?.(job);
      seenActiveJobId = job.id;
      onNotify(`Adding “${cur.title}” from Project Gutenberg…`);
    } catch (e: unknown) {
      onNotify(
        e instanceof Error && e.message ? e.message : 'Import from Project Gutenberg failed',
        true
      );
    } finally {
      importingGutenberg = false;
    }
  }

  async function handleUploadFile(files: FileList | null) {
    if (!files || files.length === 0 || !active || activeImport || uploading) return;
    const f = files[0];
    if (!isSupportedEbookFilename(f.name)) {
      onNotify('Unsupported file format — choose an EPUB, AZW3, MOBI, FB2, document, or PDF', true);
      if (uploadInput) uploadInput.value = '';
      return;
    }
    uploading = true;
    try {
      const job = await api.importBook(f);
      onJobCreated?.(job);
      uploadJobId = job.id;
      seenActiveJobId = job.id;
      onNotify(formatImportNotice(f.name));
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Upload failed', true);
    } finally {
      uploading = false;
      if (uploadInput) uploadInput.value = '';
    }
  }

  async function submitRequest() {
    const cur = active;
    if (!cur || requesting) return;
    requesting = true;
    try {
      const created = await api.createRequest({
        title: cur.title,
        author: cur.author,
        year: cur.year,
        isbn: cur.isbn,
        ol_work_id: cur.ol_work_id,
        gutenberg_id: cur.gutenberg_id,
        cover_url: cur.cover_url,
        note: noteText.trim(),
      });
      if (detail) {
        detail = { ...detail, requested_by_me: true, my_request_id: created.id };
      }
      if (item) {
        item = { ...item, requested_by_me: true, my_request_id: created.id };
      }
      noteOpen = false;
      noteText = '';
      onRequestChanged?.(cur.id, true, created.id);
      onNotify(`Requested “${cur.title}”`);
      void keepFocusInDialog();
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not save request', true);
    } finally {
      requesting = false;
    }
  }

  async function cancelMyRequest() {
    const cur = active;
    if (!cur?.my_request_id || cancelingRequest) return;
    cancelingRequest = true;
    try {
      await api.deleteRequest(cur.my_request_id);
      if (detail) {
        detail = { ...detail, requested_by_me: false, my_request_id: '' };
      }
      if (item) {
        item = { ...item, requested_by_me: false, my_request_id: '' };
      }
      onRequestChanged?.(cur.id, false);
      onNotify('Request removed');
      void keepFocusInDialog();
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Failed to cancel request', true);
    } finally {
      cancelingRequest = false;
    }
  }
</script>

<input
  bind:this={uploadInput}
  type="file"
  accept={ACCEPTED_EBOOK_EXTENSIONS}
  hidden
  onchange={(e) => void handleUploadFile((e.target as HTMLInputElement).files)}
/>

{#snippet discoverFooter()}
  {#if active}
    {#if inLibrarySlug}
      <Button
        variant="primary"
        onclick={() => {
          const slug = inLibrarySlug;
          close();
          onOpenBook(slug);
        }}
      >
        Open in library
      </Button>
    {:else if isAdmin}
      {#if active.has_free_epub && active.gutenberg_id}
        <div class="disc-foot-actions">
          <Button
            variant="secondary"
            busy={uploading}
            disabled={Boolean(activeImport) || importingGutenberg}
            onclick={() => uploadInput?.click()}
          >
            {uploading ? 'Uploading…' : 'Upload EPUB'}
          </Button>
          <Button
            variant="primary"
            busy={Boolean(activeImport) || importingGutenberg}
            disabled={uploading}
            onclick={() => void importFromGutenberg()}
          >
            {activeImport
              ? formatImportLabel(activeImport, true)
              : importingGutenberg
                ? 'Adding…'
                : 'Add to library'}
          </Button>
        </div>
      {:else}
        <div class="disc-foot-split">
          <p class="disc-foot-hint">Find a DRM-free EPUB below, then add it here.</p>
          <Button
            variant="primary"
            busy={uploading || Boolean(activeImport)}
            onclick={() => uploadInput?.click()}
          >
            {#if uploading}
              Uploading…
            {:else if activeImport}
              {formatImportLabel(activeImport, true)}
            {:else}
              Upload EPUB
            {/if}
          </Button>
        </div>
      {/if}
    {:else if active.requested_by_me}
      <div class="disc-foot-split">
        <p class="disc-foot-hint">Requested. It appears in your library once it’s added.</p>
        {#if active.my_request_id}
          <Button
            variant="ghost"
            busy={cancelingRequest}
            onclick={() => void cancelMyRequest()}
          >
            {cancelingRequest ? 'Removing…' : 'Cancel request'}
          </Button>
        {/if}
      </div>
    {:else}
      <Button variant="primary" busy={requesting} onclick={() => void submitRequest()}>
        {requesting ? 'Sending…' : 'Request book'}
      </Button>
    {/if}
  {/if}
{/snippet}

<div class="disc-dialog-scope" bind:this={dialogScopeEl}>
<Dialog
  bind:open={dialogOpen}
  title={active?.title || 'Book preview'}
  subtitle={active ? active.author || 'Unknown author' : undefined}
  placement="center"
  onclose={handleDialogClose}
  footer={active ? discoverFooter : undefined}
>
  {#if active}
    <div class="disc-hero">
      <div class="disc-cover">
        <Cover
          size="fluid"
          src={displayCover}
          title={active.title}
          author={active.author || undefined}
          decorative
          onerror={() => displayCover && markCoverFailed(displayCover)}
        />
      </div>

      <div class="disc-meta">
        {#if factsLine}
          <p class="disc-facts">{factsLine}</p>
        {/if}

        <div class="disc-statuses">
          {#if inLibrarySlug}
            <p class="disc-status">
              <Icon name="check" size="sm" />
              <span>In your library</span>
            </p>
          {:else}
            {#if active.has_free_epub}
              <p class="disc-status">Free EPUB from Project Gutenberg</p>
            {/if}
            {#if activeImport}
              <p class="disc-status">{formatImportLabel(activeImport, false)}</p>
            {/if}
          {/if}

          {#if active.requested_by_me}
            <p class="disc-status">
              <Icon name="check" size="sm" />
              <span>Requested</span>
            </p>
          {:else if isAdmin && (active.pending_requests || 0) > 0}
            <p class="disc-status disc-tabular">
              {active.pending_requests} family {active.pending_requests === 1
                ? 'request'
                : 'requests'}
            </p>
          {/if}
        </div>
      </div>
    </div>

    {#if !inLibrarySlug && !isAdmin && !active.requested_by_me}
      <div class="disc-note-section">
        <Disclosure label="Add a note" bind:open={noteOpen}>
          <Field
            label="Note (optional)"
            placeholder="For our road trip"
            maxlength={280}
            bind:value={noteText}
            enterkeyhint="send"
            onkeydown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                void submitRequest();
              }
            }}
          />
        </Disclosure>
      </div>
    {/if}

    <section class="disc-section" aria-labelledby="disc-about-heading">
      <h3 id="disc-about-heading" class="disc-section-title">About this book</h3>

      {#if loading}
        <div class="disc-loading" role="status" aria-busy="true">
          <span class="disc-sr-only">Loading book details</span>
          <Skeleton variant="line" width="full" size="md" />
          <Skeleton variant="line" width="full" size="md" />
          <Skeleton variant="line" width="short" size="md" />
        </div>
      {:else if detailError}
        <p class="disc-error" role="alert">{detailError}</p>
      {:else if detail?.description}
        <p
          class={['disc-desc', { 'disc-desc-clamped': !expandedDesc }]}
          use:measureClamp={{
            text: detail.description,
            expanded: expandedDesc,
            onChange: (over) => {
              descOverflows = over;
            },
          }}
        >
          {detail.description}
        </p>
        {#if descOverflows || expandedDesc}
          <button
            type="button"
            class="disc-toggle"
            aria-expanded={expandedDesc}
            onclick={() => (expandedDesc = !expandedDesc)}
          >
            {expandedDesc ? 'Show less' : 'Read more'}
          </button>
        {/if}
      {:else}
        <p class="disc-muted">
          {active.has_free_epub
            ? 'Public-domain edition available via Project Gutenberg.'
            : 'No synopsis available from Open Library.'}
        </p>
      {/if}

      {#if subjectsLine}
        <p class="disc-subjects">{subjectsLine}</p>
      {/if}
    </section>

    {#if (detail?.links || []).length > 0}
      <section class="disc-section" aria-labelledby="disc-links-heading">
        <h3 id="disc-links-heading" class="disc-section-title">Where to get it</h3>
        <div class="disc-links">
          {#each detail!.links as link (link.id)}
            <ListRow
              title={link.label}
              href={link.url}
              target="_blank"
              rel="noopener noreferrer"
            >
              {#snippet trailing()}
                <span class="disc-link-kind">
                  <span>{linkKindLabel(link.kind)}</span>
                  <Icon name="external" size="sm" />
                  <span class="disc-sr-only">{' (opens in a new tab)'}</span>
                </span>
              {/snippet}
            </ListRow>
          {/each}
        </div>

        {#if isAdmin && !inLibrarySlug && active.has_free_epub && active.gutenberg_id && standardEbooksLink}
          <p class="disc-tip">
            For cleaner typography on classics, you can also
            <a
              class="disc-inline-link"
              href={standardEbooksLink.url}
              target="_blank"
              rel="noopener noreferrer"
            >
              <span>check Standard Ebooks</span>
              <Icon name="external" size="sm" />
              <span class="disc-sr-only">{' (opens in a new tab)'}</span>
            </a>
            and upload its EPUB.
          </p>
        {/if}
      </section>
    {/if}
  {/if}
</Dialog>
</div>

<style>
  .disc-dialog-scope {
    display: contents;
  }

  .disc-sr-only {
    position: absolute;
    width: var(--border-hairline);
    height: var(--border-hairline);
    padding: 0;
    margin: calc(var(--border-hairline) * -1);
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
    border: 0;
  }

  .disc-hero {
    display: flex;
    align-items: flex-start;
    gap: var(--space-4);
    min-width: 0;
  }

  .disc-cover {
    width: var(--cover-hero-sm);
    flex-shrink: 0;
  }

  .disc-meta {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .disc-facts {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    overflow-wrap: break-word;
  }

  .disc-statuses {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .disc-status {
    margin: 0;
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .disc-tabular {
    font-variant-numeric: tabular-nums;
  }

  .disc-note-section {
    margin-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .disc-section {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .disc-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .disc-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .disc-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .disc-desc {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    max-width: var(--prose-max);
    overflow-wrap: break-word;
  }

  .disc-desc-clamped {
    display: -webkit-box;
    line-clamp: 4;
    -webkit-line-clamp: 4;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .disc-toggle {
    align-self: flex-start;
    min-height: var(--tap-min);
    padding: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    cursor: pointer;
    touch-action: manipulation;
    transition: color var(--duration-press) var(--ease-out);
  }

  .disc-toggle:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .disc-muted {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .disc-subjects {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .disc-links {
    display: flex;
    flex-direction: column;
  }

  .disc-link-kind {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .disc-tip {
    margin: var(--space-3) 0 0;
    padding: var(--space-1) 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .disc-inline-link {
    min-height: var(--tap-min);
    margin: calc(var(--space-3) * -1) 0;
    display: inline-flex;
    align-items: center;
    vertical-align: middle;
    gap: var(--space-1);
    color: var(--color-ink);
    text-decoration: underline;
    text-underline-offset: var(--underline-offset);
    border-radius: var(--radius-sm);
    touch-action: manipulation;
  }

  .disc-inline-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .disc-foot-actions {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: flex-end;
    gap: var(--space-2);
  }

  .disc-foot-split {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: flex-end;
    gap: var(--space-3);
  }

  .disc-foot-hint {
    margin: 0;
    flex: 1 1 var(--filter-width);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  @media (hover: hover) and (pointer: fine) {
    .disc-toggle:hover {
      color: var(--color-ink);
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .disc-toggle {
      transition-duration: 0.01ms;
    }
  }
</style>
