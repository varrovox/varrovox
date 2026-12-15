<script lang="ts">
  import { onDestroy, tick } from 'svelte';
  import { bookCoverUrl, fmtBytes, fmtRelativeTimeInline, type BookSummary } from '../lib/api';
  import { offline } from '../lib/offline.svelte';
  import { displayBookTitle } from '../lib/shelf';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Dialog,
    ProgressBar,
    focusAfterRowRemoval,
  } from '../lib/ui';

  interface Props {
    open?: boolean;
    books: BookSummary[];
    onOpenBook: (slug: string) => void;
    onSyncNow: () => Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    books,
    onOpenBook,
    onSyncNow,
    onNotify,
  }: Props = $props();

  let serverBookBySlug = $derived.by(() => {
    const m = new Map<string, BookSummary>();
    for (const b of books) m.set(b.slug, b);
    return m;
  });

  let savedList = $derived(
    Object.values(offline.savedBooks).sort((a, b) => b.updated_at.localeCompare(a.updated_at))
  );

  let downloadList = $derived(Object.values(offline.activeDownloads));

  let quotaPct = $derived.by(() => {
    const { usageBytes, quotaBytes } = offline.storageStats;
    if (!usageBytes || !quotaBytes || quotaBytes <= 0) return 0;
    return Math.min(100, Math.round((usageBytes / quotaBytes) * 100));
  });

  let removeTarget = $state<{ slug: string; title: string } | null>(null);
  let confirmRemoveOpen = $state(false);
  let lastRemovedIndex = 0;
  let sheetScopeEl = $state<HTMLDivElement | null>(null);
  let offlineCoverUrls = $state<Record<string, string>>({});
  let missingOfflineCovers = $state<Set<string>>(new Set());
  let failedRemoteCovers = $state<Set<string>>(new Set());
  const pendingCoverLoads = new Set<string>();
  let destroyed = false;

  $effect(() => {
    if (open) {
      offline.refreshStorageStats().catch(() => {});
    }
  });

  // Revoke object URLs and clear lookup state whenever a saved book is removed (here or elsewhere).
  $effect(() => {
    const activeSlugs = new Set(savedList.map((item) => item.slug));
    let removedUrl = false;
    const nextUrls: Record<string, string> = {};
    for (const [slug, url] of Object.entries(offlineCoverUrls)) {
      if (activeSlugs.has(slug)) {
        nextUrls[slug] = url;
      } else {
        URL.revokeObjectURL(url);
        removedUrl = true;
      }
    }
    if (removedUrl) {
      offlineCoverUrls = nextUrls;
    }

    let removedMissing = false;
    for (const slug of missingOfflineCovers) {
      if (!activeSlugs.has(slug)) {
        removedMissing = true;
        break;
      }
    }
    if (removedMissing) {
      missingOfflineCovers = new Set([...missingOfflineCovers].filter((s) => activeSlugs.has(s)));
    }
  });

  $effect(() => {
    if (!open) return;
    for (const item of savedList) {
      if (
        !offlineCoverUrls[item.slug] &&
        !pendingCoverLoads.has(item.slug) &&
        !missingOfflineCovers.has(item.slug)
      ) {
        loadOfflineCover(item.slug);
      }
    }
  });

  function markMissingOfflineCover(slug: string) {
    if (!missingOfflineCovers.has(slug)) {
      const next = new Set(missingOfflineCovers);
      next.add(slug);
      missingOfflineCovers = next;
    }
  }

  function loadOfflineCover(slug: string) {
    if (destroyed || pendingCoverLoads.has(slug) || missingOfflineCovers.has(slug)) return;
    pendingCoverLoads.add(slug);
    offline
      .getCoverBlob(slug)
      .then((blob) => {
        pendingCoverLoads.delete(slug);
        if (destroyed || !offline.savedBooks[slug]) return;
        if (!blob) {
          markMissingOfflineCover(slug);
          return;
        }
        const prev = offlineCoverUrls[slug];
        if (prev) URL.revokeObjectURL(prev);
        offlineCoverUrls = { ...offlineCoverUrls, [slug]: URL.createObjectURL(blob) };
      })
      .catch(() => {
        pendingCoverLoads.delete(slug);
        if (!destroyed) markMissingOfflineCover(slug);
      });
  }

  function coverSrcFor(slug: string): string | null {
    if (offlineCoverUrls[slug]) return offlineCoverUrls[slug];
    // Wait for local IndexedDB lookup to finish before asking the server.
    if (!missingOfflineCovers.has(slug)) return null;
    if (offline.isOffline || failedRemoteCovers.has(slug)) return null;
    const srv = serverBookBySlug.get(slug);
    if (!srv?.cover_path) return null;
    return bookCoverUrl(srv.slug, srv.updated_at, srv.cover_path);
  }

  function markRemoteCoverFailed(slug: string) {
    if (!failedRemoteCovers.has(slug)) {
      const next = new Set(failedRemoteCovers);
      next.add(slug);
      failedRemoteCovers = next;
    }
  }

  function formatSavedMeta(
    expectedChapters: number,
    downloadedChapters: number,
    totalBytes: number,
    updatedAt?: string
  ): string {
    const parts: string[] = [];
    if (expectedChapters > 0) {
      parts.push(
        `${downloadedChapters} of ${expectedChapters} ${expectedChapters === 1 ? 'chapter' : 'chapters'}`
      );
    } else {
      parts.push('Text only');
    }
    parts.push(fmtBytes(totalBytes));
    if (updatedAt) {
      const rel = fmtRelativeTimeInline(updatedAt);
      if (rel) {
        parts.push(`saved ${rel}`);
      }
    }
    return parts.join(' · ');
  }

  async function updateBook(slug: string) {
    try {
      const res = await offline.saveBookOffline(slug);
      if (res) {
        onNotify(`Updated offline copy (${fmtBytes(res.total_bytes)})`);
      } else {
        onNotify('Download cancelled');
      }
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Offline update failed';
      onNotify(msg, true);
    }
  }

  function requestRemove(slug: string, title: string) {
    removeTarget = { slug, title };
    confirmRemoveOpen = true;
  }

  async function cancelActiveDownload(slug: string) {
    const idx = downloadList.findIndex((d) => d.slug === slug);
    offline.cancelDownload(slug);
    await tick();
    focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="cancel-download"]', idx);
  }

  async function confirmRemove() {
    const target = removeTarget;
    if (!target) return;
    lastRemovedIndex = Math.max(
      0,
      savedList.findIndex((s) => s.slug === target.slug)
    );
    await offline.removeBookOffline(target.slug);
    const existingUrl = offlineCoverUrls[target.slug];
    if (existingUrl) {
      URL.revokeObjectURL(existingUrl);
      const { [target.slug]: _, ...rest } = offlineCoverUrls;
      offlineCoverUrls = rest;
    }
    onNotify(`Removed the offline copy of “${target.title}”`);
    removeTarget = null;
  }

  async function handleAfterConfirmRemove() {
    await tick();
    focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="remove-saved"]', lastRemovedIndex);
  }

  onDestroy(() => {
    destroyed = true;
    for (const url of Object.values(offlineCoverUrls)) {
      URL.revokeObjectURL(url);
    }
  });
</script>

<div class="off-sheet-scope" bind:this={sheetScopeEl}>
<Dialog bind:open title="Saved offline" placement="end">
  <div class="off-summary">
    <p class="off-summary-main">
      {offline.storageStats.bookCount}
      {offline.storageStats.bookCount === 1 ? 'book' : 'books'} · {fmtBytes(
        offline.storageStats.usedOfflineBytes
      )} on this device
    </p>

    {#if offline.storageStats.quotaBytes && offline.storageStats.usageBytes !== undefined}
      <div class="off-quota">
        <p class="off-summary-sub">
          Browser storage: {fmtBytes(offline.storageStats.usageBytes)} of {fmtBytes(
            offline.storageStats.quotaBytes
          )} used
        </p>
        <ProgressBar value={quotaPct} label="Browser storage used" tone="neutral" />
      </div>
    {/if}

    {#if offline.storageStats.persisted}
      <p class="off-summary-sub">This browser keeps these until you remove them.</p>
    {/if}

    {#if offline.isOffline}
      <p class="off-summary-sub">You’re offline. Saved books still open.</p>
    {/if}

    {#if offline.pendingSyncCount > 0}
      <div class="off-sync-row">
        <p class="off-summary-sub">
          {offline.pendingSyncCount}
          {offline.pendingSyncCount === 1 ? 'change' : 'changes'} waiting to sync
        </p>
        <Button
          variant="secondary"
          disabled={offline.isOffline}
          busy={offline.syncing}
          onclick={() => void onSyncNow()}
        >
          {offline.syncing ? 'Syncing…' : 'Sync now'}
        </Button>
      </div>
    {/if}
  </div>

  {#if downloadList.length > 0}
    <section class="off-section" aria-labelledby="off-saving-heading">
      <div class="off-section-head">
        <h3 id="off-saving-heading" class="off-section-title">Saving now</h3>
        <span class="off-section-count">{downloadList.length}</span>
      </div>
      <div class="off-list">
        {#each downloadList as dl (dl.slug)}
          {@const srv = serverBookBySlug.get(dl.slug)}
          {@const saved = offline.savedBooks[dl.slug]}
          {@const rawTitle = srv?.title || saved?.title || dl.slug}
          {@const title = displayBookTitle(rawTitle, srv?.subtitle || '', srv?.series) || rawTitle}
          {@const pct =
            dl.totalChapters > 0 ? Math.round((dl.completedChapters / dl.totalChapters) * 100) : 0}
          <div class="off-row">
            <div class="off-dl-head">
              <div class="off-dl-text">
                <p class="off-item-title">{title}</p>
                <p class="off-item-meta">{dl.currentLabel}</p>
              </div>
              <span class="off-focus-slot" data-focus-action="cancel-download">
                <Button variant="ghost" onclick={() => void cancelActiveDownload(dl.slug)}>
                  Cancel
                </Button>
              </span>
            </div>
            <div class="off-dl-bar">
              <ProgressBar value={pct} label={`Saving ${title}`} tone="neutral" />
            </div>
            <p class="off-item-meta off-tabular">
              {pct}% · {fmtBytes(dl.bytesDownloaded)}
            </p>
          </div>
        {/each}
      </div>
    </section>
  {/if}

  <section class="off-section" aria-labelledby="off-saved-heading">
    <div class="off-section-head">
      <h3 id="off-saved-heading" class="off-section-title">Saved books</h3>
      <span class="off-section-count">{savedList.length}</span>
    </div>

    {#if savedList.length === 0}
      <p class="off-empty">
        No books saved on this device yet. Open a book and choose Save offline to keep it here.
      </p>
    {:else}
      <div class="off-list">
        {#each savedList as item (item.slug)}
          {@const srvBook = serverBookBySlug.get(item.slug)}
          {@const title =
            displayBookTitle(item.title, srvBook?.subtitle || '', srvBook?.series) || item.title}
          {@const stale = srvBook ? offline.needsUpdate(srvBook) : item.status === 'partial'}
          {@const isDownloading = Boolean(offline.activeDownloads[item.slug])}
          {@const statusText = isDownloading
            ? 'Saving…'
            : item.status === 'partial'
              ? 'Partly saved'
              : stale && !offline.isOffline
                ? 'Update available'
                : ''}
          <div class="off-row">
            <button
              type="button"
              class="off-book-btn"
              onclick={() => {
                open = false;
                onOpenBook(item.slug);
              }}
            >
              <Cover
                size="thumb"
                src={coverSrcFor(item.slug)}
                {title}
                decorative
                onerror={() => markRemoteCoverFailed(item.slug)}
              />
              <span class="off-book-info">
                <span class="off-item-title">{title}</span>
                {#if item.author}
                  <span class="off-item-author">{item.author}</span>
                {/if}
                <span class="off-item-meta off-tabular">
                  {formatSavedMeta(
                    item.expected_chapters,
                    item.downloaded_chapters,
                    item.total_bytes,
                    item.updated_at
                  )}
                </span>
                {#if statusText}
                  <span class="off-item-status">{statusText}</span>
                {/if}
              </span>
            </button>

            <div class="off-row-actions">
              {#if !offline.isOffline && !isDownloading && (stale || item.status === 'partial')}
                <Button variant="secondary" onclick={() => void updateBook(item.slug)}>
                  {item.status === 'partial' ? 'Finish saving' : 'Update'}
                </Button>
              {/if}
              <span class="off-focus-slot" data-focus-action="remove-saved">
                <Button
                  variant="ghost"
                  disabled={isDownloading}
                  onclick={() => requestRemove(item.slug, title)}
                >
                  Remove
                </Button>
              </span>
            </div>
          </div>
        {/each}
      </div>
    {/if}
  </section>
</Dialog>
</div>

<ConfirmDialog
  bind:open={confirmRemoveOpen}
  title="Remove offline copy?"
  message="This removes the saved copy from this device. The book remains in your library."
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmRemove}
  onafterconfirm={() => void handleAfterConfirmRemove()}
  oncancel={() => (removeTarget = null)}
  onerror={(err) => {
    const msg = err instanceof Error && err.message ? err.message : 'Could not remove offline copy';
    onNotify(msg, true);
  }}
/>

<style>
  .off-sheet-scope,
  .off-focus-slot {
    display: contents;
  }

  .off-summary {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-bottom: var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .off-summary-main {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .off-summary-sub {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .off-quota {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    margin-top: var(--space-1);
  }

  .off-sync-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    flex-wrap: wrap;
    margin-top: var(--space-2);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .off-section {
    padding-top: var(--space-5);
  }

  .off-section + .off-section {
    margin-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .off-section-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
    margin-bottom: var(--space-2);
  }

  .off-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .off-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .off-empty {
    margin: var(--space-2) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .off-list {
    display: flex;
    flex-direction: column;
  }

  .off-row {
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    min-width: 0;
  }

  .off-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .off-dl-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-3);
    min-width: 0;
  }

  .off-dl-text {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1;
  }

  .off-dl-bar {
    padding: var(--space-1) 0;
  }

  .off-book-btn {
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-1) 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: inherit;
    font: inherit;
    text-align: left;
    display: flex;
    align-items: flex-start;
    gap: var(--space-3);
    cursor: pointer;
    touch-action: manipulation;
    transition: opacity var(--duration-press) var(--ease-out);
  }

  .off-book-btn:active {
    opacity: var(--opacity-press);
  }

  .off-book-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .off-book-info {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1;
  }

  .off-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .off-item-author {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .off-item-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .off-item-status {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .off-tabular {
    font-variant-numeric: tabular-nums;
  }

  .off-row-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  @media (hover: hover) and (pointer: fine) {
    .off-book-btn:hover .off-item-title {
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .off-book-btn {
      transition-duration: 0.01ms;
    }
  }
</style>
