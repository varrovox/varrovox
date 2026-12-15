<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    fmtRelativeTime,
    fmtRelativeTimeInline,
    formatImportLabel,
    type ActiveImportState,
    type BookRequestRow,
    type JobRow,
  } from '../lib/api';
  import { ACCEPTED_EBOOK_EXTENSIONS, isSupportedEbookFilename } from '../lib/importFiles';
  import {
    Button,
    Cover,
    Dialog,
    Disclosure,
    Icon,
    Skeleton,
    focusAfterRowRemoval,
  } from '../lib/ui';

  interface Props {
    open?: boolean;
    isAdmin?: boolean;
    activeGutenbergImports?: Record<number, ActiveImportState>;
    activeRequestImports?: Record<string, ActiveImportState>;
    onImportGutenberg?: (req: {
      gutenberg_id: number;
      title?: string;
      author?: string;
      request_id?: string;
    }) => Promise<boolean>;
    onJobCreated?: (job: JobRow) => void;
    onOpenBook: (slug: string) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
    onCountChange?: (pendingCount: number) => void;
  }

  let {
    open = $bindable(false),
    isAdmin = false,
    activeGutenbergImports = {},
    activeRequestImports = {},
    onImportGutenberg,
    onJobCreated,
    onOpenBook,
    onNotify,
    onCountChange,
  }: Props = $props();

  type BusyAction = { id: string; kind: 'gutenberg' | 'upload' | 'dismiss' | 'remove' };

  let requests = $state<BookRequestRow[]>([]);
  let loading = $state(false);
  let loadError = $state('');
  let busyAction = $state<BusyAction | null>(null);
  let historyOpen = $state(false);
  let failedCovers = $state<Set<string>>(new Set());
  let uploadInput = $state<HTMLInputElement | null>(null);
  let uploadTarget = $state<BookRequestRow | null>(null);
  let sheetScopeEl = $state<HTMLDivElement | null>(null);
  let loadSeq = 0;
  let wasOpen = false;
  let historyInitializedForOpen = false;

  let pending = $derived(requests.filter((r) => r.status === 'pending'));
  let history = $derived(requests.filter((r) => r.status !== 'pending'));
  let subtitle = $derived(pending.length > 0 ? `${pending.length} pending` : 'All caught up');

  function isBusyKind(id: string, kind: BusyAction['kind']): boolean {
    return busyAction?.id === id && busyAction.kind === kind;
  }

  export async function reload() {
    const seq = ++loadSeq;
    loading = true;
    loadError = '';
    try {
      const res = await api.listRequests();
      if (seq !== loadSeq) return;
      const list = res.requests || [];
      requests = list;
      if (!historyInitializedForOpen) {
        historyInitializedForOpen = true;
        historyOpen = list.length > 0 && list.every((r) => r.status !== 'pending');
      }
      onCountChange?.(res.pending_count || 0);
    } catch (e: unknown) {
      if (seq === loadSeq) {
        const msg = e instanceof Error && e.message ? e.message : 'Failed to load requests';
        if (requests.length === 0) {
          loadError = msg;
        } else {
          onNotify(msg, true);
        }
      }
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    if (open && !wasOpen) {
      requests = [];
      loadError = '';
      failedCovers = new Set();
      historyOpen = false;
      historyInitializedForOpen = false;
      void reload();
    } else if (!open && wasOpen) {
      loadSeq++;
      requests = [];
      loadError = '';
      historyOpen = false;
      historyInitializedForOpen = false;
    }
    wasOpen = open;
  });

  function requestImportState(r: BookRequestRow): ActiveImportState | undefined {
    if (r.gutenberg_id > 0 && activeGutenbergImports[r.gutenberg_id]) {
      return activeGutenbergImports[r.gutenberg_id];
    }
    return activeRequestImports[r.id];
  }

  async function importGutenberg(r: BookRequestRow) {
    if (!r.gutenberg_id || busyAction || requestImportState(r)) return;
    if (onImportGutenberg) {
      busyAction = { id: r.id, kind: 'gutenberg' };
      try {
        await onImportGutenberg({
          gutenberg_id: r.gutenberg_id,
          title: r.title,
          author: r.author,
          request_id: r.id,
        });
      } finally {
        busyAction = null;
      }
      return;
    }
    busyAction = { id: r.id, kind: 'gutenberg' };
    try {
      const job = await api.discoverImport({
        gutenberg_id: r.gutenberg_id,
        title: r.title,
        author: r.author,
        request_id: r.id,
      });
      onJobCreated?.(job);
      onNotify(`Importing “${r.title}” from Project Gutenberg…`);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Import failed', true);
    } finally {
      busyAction = null;
    }
  }

  function triggerUploadFor(r: BookRequestRow) {
    if (busyAction || requestImportState(r)) return;
    uploadTarget = r;
    uploadInput?.click();
  }

  async function handleUploadFile(files: FileList | null) {
    const target = uploadTarget;
    uploadTarget = null;
    if (!files || files.length === 0 || !target) return;
    const f = files[0];
    if (!isSupportedEbookFilename(f.name)) {
      onNotify('Unsupported file format — choose an EPUB, AZW3, MOBI, FB2, document, or PDF', true);
      if (uploadInput) uploadInput.value = '';
      return;
    }
    busyAction = { id: target.id, kind: 'upload' };
    try {
      const job = await api.importBook(f, undefined, target.id);
      onJobCreated?.(job);
      onNotify(`Adding “${target.title}” — request will mark fulfilled when ready`);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Upload failed', true);
    } finally {
      busyAction = null;
      if (uploadInput) uploadInput.value = '';
    }
  }

  async function dismiss(r: BookRequestRow) {
    if (busyAction) return;
    const idx = Math.max(
      0,
      pending.findIndex((x) => x.id === r.id)
    );
    busyAction = { id: r.id, kind: 'dismiss' };
    try {
      await api.updateRequest(r.id, { status: 'dismissed' });
      await reload();
      busyAction = null;
      await tick();
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="dismiss"]', idx);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not dismiss request', true);
    } finally {
      busyAction = null;
    }
  }

  async function remove(r: BookRequestRow) {
    if (busyAction) return;
    const isPending = r.status === 'pending';
    const list = isPending ? pending : history;
    const idx = Math.max(
      0,
      list.findIndex((x) => x.id === r.id)
    );
    const selector = isPending
      ? '[data-focus-action="cancel-request"]'
      : '[data-focus-action="remove-history"]';
    busyAction = { id: r.id, kind: 'remove' };
    try {
      await api.deleteRequest(r.id);
      await reload();
      busyAction = null;
      await tick();
      focusAfterRowRemoval(sheetScopeEl, selector, idx);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not remove request', true);
    } finally {
      busyAction = null;
    }
  }

  function splitAuthorTail(author?: string | null): { lead: string; tail: string } {
    const text = (author || '').trim() || 'Unknown author';
    const splitAt = Math.max(text.lastIndexOf(' '), text.lastIndexOf('-'));
    if (splitAt <= 0 || splitAt >= text.length - 1) {
      return { lead: '', tail: text };
    }
    return { lead: text.slice(0, splitAt + 1), tail: text.slice(splitAt + 1) };
  }

  function markCoverFailed(id: string) {
    if (failedCovers.has(id)) return;
    const next = new Set(failedCovers);
    next.add(id);
    failedCovers = next;
  }
</script>

<input
  bind:this={uploadInput}
  type="file"
  accept={ACCEPTED_EBOOK_EXTENSIONS}
  hidden
  onchange={(e) => void handleUploadFile((e.target as HTMLInputElement).files)}
/>

<div class="req-sheet-scope" bind:this={sheetScopeEl}>
  <Dialog bind:open title={isAdmin ? 'Book requests' : 'My requests'} {subtitle} placement="end">
    {#if loading && requests.length === 0}
      <div class="req-loading" role="status">
        <span class="req-sr-only">Loading requests</span>
        <div class="req-sk-row">
          <Skeleton variant="line" width="title" size="md" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
        <div class="req-sk-row">
          <Skeleton variant="line" width="full" size="md" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      </div>
    {:else if loadError && requests.length === 0}
      <div class="req-error-box" role="alert">
        <p class="req-error-text">{loadError}</p>
        <Button variant="secondary" onclick={() => void reload()}>Try again</Button>
      </div>
    {:else if requests.length === 0}
      <p class="req-empty">
        {#if isAdmin}
          When family members search for a book that isn't in your library yet, their requests
          appear here.
        {:else}
          Books you request from search appear here so you can see when they're added to the
          library.
        {/if}
      </p>
    {:else}
      {#if pending.length > 0}
        <section class="req-section" aria-labelledby="req-pending-heading">
          <div class="req-section-head">
            <h3 id="req-pending-heading" class="req-section-title">Pending</h3>
            <span class="req-section-count">{pending.length}</span>
          </div>

          <div class="req-list">
            {#each pending as r (r.id)}
              {@const impState = requestImportState(r)}
              {@const anyBusy = Boolean(busyAction)}
              {@const gutBusy = isBusyKind(r.id, 'gutenberg')}
              {@const uploadBusy = isBusyKind(r.id, 'upload')}
              {@const dismissBusy = isBusyKind(r.id, 'dismiss')}
              {@const cancelBusy = isBusyKind(r.id, 'remove')}
              {@const authorParts = splitAuthorTail(r.author)}
              <div class="req-row">
                <div class="req-top">
                  <Cover
                    size="thumb"
                    src={r.cover_url && !failedCovers.has(r.id) ? r.cover_url : null}
                    title={r.title}
                    decorative
                    onerror={() => markCoverFailed(r.id)}
                  />
                  <div class="req-info">
                    <p class="req-title">{r.title}</p>
                    <p class="req-meta req-tabular">
                      {authorParts.lead}<span class="req-nowrap"
                        >{authorParts.tail}{r.year ? ` · ${r.year}` : ''}</span
                      >
                    </p>
                    <p class="req-meta">
                      {#if isAdmin}
                        Requested by <span class="req-user">{r.user_name || r.user_id}</span> ·
                        <span class="req-nowrap">{fmtRelativeTime(r.created_at)}</span>
                      {:else}
                        Requested <span class="req-nowrap">{fmtRelativeTimeInline(r.created_at)}</span>
                      {/if}
                    </p>
                    {#if r.note}
                      <p class="req-note">“{r.note}”</p>
                    {/if}
                  </div>
                </div>

                {#if isAdmin}
                  <div class="req-actions">
                    {#if r.gutenberg_id > 0}
                      <Button
                        variant={impState ? 'secondary' : 'primary'}
                        busy={gutBusy}
                        disabled={(anyBusy && !gutBusy) || Boolean(impState)}
                        onclick={() => void importGutenberg(r)}
                      >
                        {#if impState}
                          {formatImportLabel(impState, false)}
                        {:else if gutBusy}
                          Adding…
                        {:else}
                          Add free EPUB
                        {/if}
                      </Button>
                    {/if}
                    <Button
                      variant={r.gutenberg_id === 0 && !impState ? 'primary' : 'secondary'}
                      busy={uploadBusy}
                      disabled={(anyBusy && !uploadBusy) || Boolean(impState)}
                      onclick={() => triggerUploadFor(r)}
                    >
                      {#if r.gutenberg_id === 0 && impState}
                        {formatImportLabel(impState, false)}
                      {:else if uploadBusy}
                        Uploading…
                      {:else}
                        Upload EPUB
                      {/if}
                    </Button>
                    <span class="req-focus-slot" data-focus-action="dismiss">
                      <Button
                        variant="ghost"
                        busy={dismissBusy}
                        disabled={(anyBusy && !dismissBusy) || Boolean(impState)}
                        onclick={() => void dismiss(r)}
                      >
                        {dismissBusy ? 'Dismissing…' : 'Dismiss'}
                      </Button>
                    </span>
                  </div>

                  {#if r.links && r.links.length > 0}
                    <div class="req-links">
                      {#each r.links.slice(0, 4) as lk (lk.id)}
                        <a
                          class="req-ext-link"
                          href={lk.url}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          <span>{lk.label}</span>
                          <Icon name="external" size="sm" />
                          <span class="req-sr-only">{' (opens in a new tab)'}</span>
                        </a>
                      {/each}
                    </div>
                  {/if}
                {:else}
                  <div class="req-reader-row">
                    <span class="req-status">Waiting</span>
                    <span class="req-focus-slot" data-focus-action="cancel-request">
                      <Button
                        variant="ghost"
                        busy={cancelBusy}
                        disabled={anyBusy && !cancelBusy}
                        onclick={() => void remove(r)}
                      >
                        {cancelBusy ? 'Cancelling…' : 'Cancel request'}
                      </Button>
                    </span>
                  </div>
                {/if}
              </div>
            {/each}
          </div>
        </section>
      {/if}

      {#if history.length > 0}
        <div class="req-history" class:req-history-spaced={pending.length > 0}>
          <Disclosure label={`Recent (${history.length})`} bind:open={historyOpen}>
            <div class="req-list">
              {#each history as r (r.id)}
                <div class="req-row req-row-history">
                  <div class="req-history-head">
                    <div class="req-info">
                      <p class="req-title">{r.title}</p>
                      <p class="req-meta">
                        {r.author || 'Unknown author'}{isAdmin
                          ? ` · ${r.user_name || r.user_id}`
                          : ''} · {fmtRelativeTime(r.updated_at || r.created_at)}
                      </p>
                    </div>
                    <span class="req-status">
                      {#if r.status === 'fulfilled'}
                        <Icon name="check" size="sm" />
                        <span>Added</span>
                      {:else}
                        <span>Dismissed</span>
                      {/if}
                    </span>
                  </div>

                  {#if (r.status === 'fulfilled' && r.book_slug) || isAdmin}
                    <div class="req-actions">
                      {#if r.status === 'fulfilled' && r.book_slug}
                        <Button
                          variant="secondary"
                          onclick={() => {
                            open = false;
                            onOpenBook(r.book_slug);
                          }}
                        >
                          Open book
                        </Button>
                      {/if}
                      {#if isAdmin}
                        {@const removeBusy = isBusyKind(r.id, 'remove')}
                        <span class="req-focus-slot" data-focus-action="remove-history">
                          <Button
                            variant="ghost"
                            busy={removeBusy}
                            disabled={Boolean(busyAction) && !removeBusy}
                            onclick={() => void remove(r)}
                          >
                            {removeBusy ? 'Removing…' : 'Remove'}
                          </Button>
                        </span>
                      {/if}
                    </div>
                  {/if}
                </div>
              {/each}
            </div>
          </Disclosure>
        </div>
      {/if}
    {/if}
  </Dialog>
</div>

<style>
  .req-sheet-scope {
    display: contents;
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .req-focus-slot {
    display: contents;
  }

  .req-sr-only {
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

  .req-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .req-sk-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-bottom: var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .req-sk-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .req-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .req-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .req-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .req-section-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
    margin-bottom: var(--space-2);
  }

  .req-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .req-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .req-list {
    display: flex;
    flex-direction: column;
  }

  .req-row {
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    min-width: 0;
  }

  .req-row:first-child {
    padding-top: var(--space-2);
  }

  .req-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .req-row-history {
    padding: var(--space-3) 0;
    gap: var(--space-2);
  }

  .req-top,
  .req-history-head {
    display: flex;
    align-items: flex-start;
    gap: var(--space-3);
    min-width: 0;
  }

  .req-history-head {
    justify-content: space-between;
  }

  .req-info {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .req-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .req-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .req-tabular {
    font-variant-numeric: tabular-nums;
  }

  .req-nowrap {
    white-space: nowrap;
  }

  .req-user {
    color: var(--color-ink);
    font-weight: var(--weight-medium);
  }

  .req-note {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .req-actions {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .req-reader-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    flex-wrap: wrap;
  }

  .req-status {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .req-links {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-1) var(--space-4);
  }

  .req-ext-link {
    min-height: var(--tap-min);
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    text-decoration: none;
    border-radius: var(--radius-sm);
    touch-action: manipulation;
    transition: color var(--duration-press) var(--ease-out);
  }

  .req-ext-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .req-history-spaced {
    margin-top: var(--space-5);
    padding-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  @media (hover: hover) and (pointer: fine) {
    .req-ext-link:hover {
      color: var(--color-ink);
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .req-ext-link {
      transition-duration: 0.01ms;
    }
  }
</style>
