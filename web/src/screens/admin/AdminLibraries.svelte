<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    type BookSummary,
    type LibraryRootRow,
    type MatchSuggestionRow,
  } from '../../lib/api';
  import { covers } from '../../lib/covers.svelte';
  import {
    displayBookTitle,
    fmtRelativeTime,
    fmtRelativeTimeInline,
    isAudioOnlyBook,
  } from '../../lib/format';
  import { acceptSuggestedMatch, removeAcceptedMatch } from '../../lib/matches';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Disclosure,
    ProgressBar,
    Skeleton,
    ToggleRow,
    focusAfterRowRemoval,
    focusIsLost,
  } from '../../lib/ui';
  import MatchDismissConfirm from '../../components/MatchDismissConfirm.svelte';
  import FolderFormDialog from '../../shell/FolderFormDialog.svelte';
  import MatchSuggestionRowItem from '../../shell/MatchSuggestionRow.svelte';

  export interface ScanProgressEvent {
    root_id?: string;
    name?: string;
    status?: 'scanning' | 'ok' | 'offline' | 'error' | string;
    error?: string;
  }

  interface Props {
    rescanning: boolean;
    watchDirEnabled: boolean;
    onOpenBook: (slug: string) => void;
    onRescan: () => void;
    onMatchesChanged?: (pendingCount: number) => void;
    onLibraryChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    rescanning,
    watchDirEnabled,
    onOpenBook,
    onRescan,
    onMatchesChanged,
    onLibraryChanged,
    onNotify,
  }: Props = $props();

  let loading = $state(false);
  let hasLoadedOnce = $state(false);
  let loadError = $state('');
  let savingPublish = $state(false);
  type BusyAction = {
    id: string;
    kind:
      | 'scan'
      | 'scan_all'
      | 'accept'
      | 'accept_all'
      | 'dismiss'
      | 'restore'
      | 'remove'
      | 'prune_missing'
      | 'prune_all_missing';
  };
  let busyAction = $state<BusyAction | null>(null);

  function isBusy(id: string, kind: BusyAction['kind']): boolean {
    return busyAction?.id === id && busyAction.kind === kind;
  }

  let roots = $state<LibraryRootRow[]>([]);
  let mediaRoot = $state('');
  let autoPublishM4B = $state(false);
  let activePublishDir = $state('');
  let activePublishLabel = $state('');
  let matches = $state<MatchSuggestionRow[]>([]);
  let missingBooks = $state<BookSummary[]>([]);
  let missingOpen = $state(false);
  let pruneAllConfirmOpen = $state(false);
  let pruneOneTarget = $state<{ book: BookSummary; idx: number } | null>(null);
  let pruneOneConfirmOpen = $state(false);
  let hiddenBooks = $state<BookSummary[]>([]);
  let hiddenOpen = $state(false);
  let liveProgress = $state<Record<string, ScanProgressEvent>>({});

  let folderDialogOpen = $state(false);
  let folderDialogMode = $state<'add' | 'edit'>('add');
  let editingRoot = $state<LibraryRootRow | null>(null);

  let removeTarget = $state<LibraryRootRow | null>(null);
  let removeConfirmOpen = $state(false);
  let removeFocusIdx = 0;

  let dismissMatchTarget = $state<{ match: MatchSuggestionRow; idx: number } | null>(null);
  let dismissMatchConfirmOpen = $state(false);

  let scopeEl = $state<HTMLDivElement | null>(null);
  let reloadSeq = 0;

  let anyScanning = $derived(
    roots.some((r) => r.status === 'scanning') || Object.keys(liveProgress).length > 0
  );

  let hasPublishCandidateFolder = $derived(
    roots.some((r) => r.enabled && r.writable && r.kind !== 'ebooks')
  );
  let publishToggleDisabled = $derived(!activePublishDir && !autoPublishM4B);
  let publishToggleHint = $derived.by(() => {
    if (activePublishDir) {
      return 'Republishes after later fixes, once edits have been quiet for two minutes';
    }
    if (autoPublishM4B) {
      return 'Turned on, but nothing will publish until a publish folder is set';
    }
    return 'Set a publish folder first';
  });

  let safeMatchCount = $derived.by(() => {
    const epCount = new Map<string, number>();
    const auCount = new Map<string, number>();
    for (const m of matches) {
      epCount.set(m.epub_slug, (epCount.get(m.epub_slug) ?? 0) + 1);
      auCount.set(m.audio_slug, (auCount.get(m.audio_slug) ?? 0) + 1);
    }
    let count = 0;
    for (const m of matches) {
      if ((epCount.get(m.epub_slug) ?? 0) !== 1 || (auCount.get(m.audio_slug) ?? 0) !== 1) continue;
      const r = m.reason.toLowerCase();
      if (
        r.includes('abridged') ||
        r.includes('dramatized') ||
        r.includes('full-cast') ||
        r.includes('multiple candidates') ||
        r.includes('verify author')
      ) {
        continue;
      }
      count++;
    }
    return count;
  });

  function kindLabel(k: string): string {
    if (k === 'ebooks') return 'Ebooks';
    if (k === 'audiobooks') return 'Audiobooks';
    return 'Mixed';
  }

  function folderMetaLine(r: LibraryRootRow): string {
    return [
      kindLabel(r.kind),
      r.writable ? 'Read-write' : 'Read-only',
      r.publish_target ? 'Publish target' : '',
      r.from_env ? 'Set in server config' : '',
    ]
      .filter(Boolean)
      .join(' · ');
  }

  function folderStatusNote(r: LibraryRootRow, lp?: ScanProgressEvent): { text: string; danger: boolean } | null {
    if (!r.enabled) return { text: 'Disabled', danger: false };
    if (lp || r.status === 'scanning') return { text: 'Scanning…', danger: false };
    if (r.status === 'error') return { text: 'Error', danger: true };
    if (r.status === 'offline') return { text: 'Offline', danger: true };
    return null;
  }

  function summarizeScan(r: LibraryRootRow): string {
    const s = r.last_scan_summary;
    if (!s) return '';
    const parts: string[] = [];
    if (s.epubs_indexed > 0) parts.push(`${s.epubs_indexed} EPUB${s.epubs_indexed === 1 ? '' : 's'}`);
    if (s.audiobooks_indexed > 0) {
      parts.push(`${s.audiobooks_indexed} audiobook${s.audiobooks_indexed === 1 ? '' : 's'}`);
    }
    if (s.paired_indexed > 0) parts.push(`${s.paired_indexed} paired`);
    if (s.unchanged_skipped > 0) parts.push(`${s.unchanged_skipped} unchanged`);
    if (s.moved_relocated > 0) parts.push(`${s.moved_relocated} moved`);
    if (s.missing_marked > 0) parts.push(`${s.missing_marked} missing`);
    if (s.published_skipped > 0) parts.push(`${s.published_skipped} published skipped`);
    if ((s.auto_merged || 0) > 0) parts.push(`${s.auto_merged} auto-matched`);
    if (s.errors > 0) parts.push(`${s.errors} error${s.errors === 1 ? '' : 's'}`);
    return parts.join(' · ');
  }

  function formatLastScan(r: LibraryRootRow): string {
    const sumStr = summarizeScan(r);
    if (sumStr && r.last_scan_at) {
      const rel = fmtRelativeTime(r.last_scan_at);
      return rel ? `${sumStr} · ${rel}` : sumStr;
    }
    if (sumStr) return sumStr;
    if (r.last_scan_at) {
      const rel = fmtRelativeTimeInline(r.last_scan_at);
      return rel ? `Last scanned ${rel}` : '';
    }
    return '';
  }

  function displayTitle(b?: BookSummary, fallback = ''): string {
    if (!b) return fallback;
    return displayBookTitle(b.title, b.subtitle, b.series) || b.title || fallback;
  }

  export async function reload(silent = false) {
    const seq = ++reloadSeq;
    if (!silent) {
      loading = true;
      loadError = '';
    }
    try {
      const [libRes, matchRes, hidRes, missRes] = await Promise.all([
        api.listLibraries(),
        api.listMatches(),
        api.listHiddenBooks(),
        api.listMissingBooks(),
      ]);
      if (seq !== reloadSeq) return;
      const nextRoots = libRes.roots || [];
      roots = nextRoots;
      mediaRoot = libRes.media_root || '';
      autoPublishM4B = Boolean(libRes.auto_publish_m4b);
      activePublishDir = libRes.active_publish_dir ?? '';
      activePublishLabel = libRes.active_publish_label ?? '';
      matches = matchRes.matches || [];
      hiddenBooks = hidRes.books || [];
      missingBooks = missRes.books || [];
      hasLoadedOnce = true;
      loadError = '';

      const scanningIds = new Set(nextRoots.filter((r) => r.status === 'scanning').map((r) => r.id));
      let lpChanged = false;
      const nextLP: Record<string, ScanProgressEvent> = {};
      for (const [k, v] of Object.entries(liveProgress)) {
        if (scanningIds.has(k)) {
          nextLP[k] = v;
        } else {
          lpChanged = true;
        }
      }
      if (lpChanged) liveProgress = nextLP;

      onMatchesChanged?.(matches.length);
    } catch (e: unknown) {
      if (seq === reloadSeq) {
        const msg =
          e instanceof Error && e.message ? e.message : 'Failed to load external libraries';
        if (!hasLoadedOnce) {
          loadError = msg;
        } else if (!silent) {
          onNotify(msg, true);
        }
      }
    } finally {
      if (seq === reloadSeq) loading = false;
    }
  }

  export function handleScanProgress(ev: ScanProgressEvent) {
    if (!ev?.root_id) return;
    if (ev.status !== 'scanning') {
      if (liveProgress[ev.root_id]) {
        const next = { ...liveProgress };
        delete next[ev.root_id];
        liveProgress = next;
      }
      void reload(true);
      return;
    }
    liveProgress = { ...liveProgress, [ev.root_id]: ev };
  }

  $effect(() => {
    void reload(false);
  });

  function openAddDialog() {
    folderDialogMode = 'add';
    editingRoot = null;
    folderDialogOpen = true;
  }

  function openEditDialog(r: LibraryRootRow) {
    folderDialogMode = 'edit';
    editingRoot = r;
    folderDialogOpen = true;
  }

  function requestRemoveRoot(r: LibraryRootRow) {
    removeTarget = r;
    removeFocusIdx = Math.max(
      0,
      roots.filter((x) => !x.from_env).findIndex((x) => x.id === r.id)
    );
    removeConfirmOpen = true;
  }

  async function confirmRemoveRoot() {
    const r = removeTarget;
    if (!r) return;
    busyAction = { id: r.id, kind: 'remove' };
    try {
      await api.deleteLibrary(r.id);
      roots = roots.filter((x) => x.id !== r.id);
      onNotify(`Removed ${r.name}`);
      await reload(true);
      onLibraryChanged?.();
    } finally {
      busyAction = null;
    }
  }

  function handleRemoveDone() {
    removeTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="folder-remove"]', removeFocusIdx, '#al-folders-heading');
    });
  }

  async function scanNow(rootId?: string) {
    if (busyAction) return;
    busyAction = rootId ? { id: rootId, kind: 'scan' } : { id: '__all__', kind: 'scan_all' };
    try {
      await api.scanLibraries(rootId ? { root_id: rootId } : {});
      onNotify(
        rootId ? 'Scanning folder in the background.' : 'Scanning all external libraries.'
      );
      await reload(true);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not start scan', true);
    } finally {
      busyAction = null;
    }
  }

  async function toggleAutoPublish(nextVal: boolean) {
    if (savingPublish) return;
    savingPublish = true;
    try {
      const res = await api.updateLibrarySettings({ auto_publish_m4b: nextVal });
      autoPublishM4B = Boolean(res.auto_publish_m4b);
      activePublishDir = res.active_publish_dir ?? '';
      activePublishLabel = res.active_publish_label ?? '';
      onNotify(
        autoPublishM4B
          ? 'Auto-publish M4Bs enabled for completed renders'
          : 'Auto-publish M4Bs turned off'
      );
    } catch (e: unknown) {
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not update publishing setting',
        true
      );
    } finally {
      savingPublish = false;
    }
  }

  async function acceptMatch(m: MatchSuggestionRow, idx: number) {
    if (busyAction) return;
    busyAction = { id: m.id, kind: 'accept' };
    let removed = false;
    try {
      const res = await acceptSuggestedMatch(m, { onNotify });
      if (!res) return;
      matches = removeAcceptedMatch(matches, m);
      removed = true;
      onMatchesChanged?.(matches.length);
      onLibraryChanged?.();
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not link match', true);
    } finally {
      busyAction = null;
    }
    if (removed) {
      await tick();
      focusAfterRowRemoval(scopeEl, '[data-focus-action="match-link"]', idx, '#al-matches-heading');
    }
  }

  async function acceptAllSafeMatches() {
    if (safeMatchCount <= 0 || busyAction) return;
    busyAction = { id: '__all__', kind: 'accept_all' };
    let changed = false;
    try {
      const res = await api.acceptAllMatches();
      matches = res.remaining || [];
      onMatchesChanged?.(matches.length);
      if (res.merged > 0) {
        changed = true;
        onLibraryChanged?.();
        const remNote = matches.length > 0 ? ` (${matches.length} left for review)` : '';
        onNotify(`Linked and merged ${res.merged} book${res.merged === 1 ? '' : 's'}${remNote}`);
      } else {
        onNotify('No unambiguous matches to link automatically');
      }
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not bulk-link matches', true);
    } finally {
      busyAction = null;
    }
    if (changed) {
      await tick();
      focusAfterRowRemoval(scopeEl, '[data-focus-action="match-link"]', 0, '#al-matches-heading');
    }
  }

  function requestDismissMatch(m: MatchSuggestionRow, idx: number) {
    if (busyAction) return;
    dismissMatchTarget = { match: m, idx };
    dismissMatchConfirmOpen = true;
  }

  async function confirmDismissMatch() {
    const target = dismissMatchTarget;
    if (!target) return;
    const { match: m } = target;
    busyAction = { id: m.id, kind: 'dismiss' };
    try {
      await api.dismissMatch(m.id);
      matches = matches.filter((x) => x.id !== m.id);
      onMatchesChanged?.(matches.length);
      onNotify('Match dismissed.');
    } finally {
      busyAction = null;
    }
  }

  function handleAfterDismissMatch() {
    const target = dismissMatchTarget;
    dismissMatchTarget = null;
    if (!target) return;
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="match-dismiss"]', target.idx, '#al-matches-heading');
    });
  }

  async function restoreHiddenBook(b: BookSummary, idx: number) {
    if (busyAction) return;
    busyAction = { id: b.slug, kind: 'restore' };
    let removed = false;
    try {
      await api.unhideBook(b.slug);
      hiddenBooks = hiddenBooks.filter((x) => x.slug !== b.slug);
      removed = true;
      onLibraryChanged?.();
      onNotify(`Restored “${displayTitle(b, b.slug)}” to library`);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not restore book', true);
    } finally {
      busyAction = null;
    }
    if (removed) {
      await tick();
      focusAfterRowRemoval(scopeEl, '[data-focus-action="hidden-restore"]', idx, '#al-folders-heading');
    }
  }

  function requestPruneMissingBook(b: BookSummary, idx: number) {
    if (busyAction) return;
    pruneOneTarget = { book: b, idx };
    pruneOneConfirmOpen = true;
  }

  async function confirmPruneMissingBook() {
    const target = pruneOneTarget;
    if (!target || busyAction) return;
    const b = target.book;
    busyAction = { id: b.slug, kind: 'prune_missing' };
    try {
      const res = await api.pruneMissingBooks([b.slug]);
      missingBooks = res.remaining || missingBooks.filter((x) => x.slug !== b.slug);
      if (res.removed > 0) {
        onLibraryChanged?.();
        onNotify(`Removed missing entry “${displayTitle(b, b.slug)}”`);
      } else {
        throw new Error(`Could not remove “${displayTitle(b, b.slug)}” right now`);
      }
    } finally {
      busyAction = null;
    }
  }

  function handleAfterPruneMissingBook() {
    const idx = pruneOneTarget?.idx ?? 0;
    pruneOneTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="missing-remove"]', idx, '#al-folders-heading');
    });
  }

  function handleAfterPruneAllMissing() {
    void tick().then(() => {
      if (focusIsLost()) {
        scopeEl?.querySelector<HTMLElement>('#al-folders-heading')?.focus({ preventScroll: true });
      }
    });
  }
  async function confirmPruneAllMissing() {
    if (busyAction) return;
    busyAction = { id: '__all__', kind: 'prune_all_missing' };
    try {
      const res = await api.pruneMissingBooks();
      missingBooks = res.remaining || [];
      if (res.removed > 0) {
        onLibraryChanged?.();
        onNotify(`Removed ${res.removed} missing entr${res.removed === 1 ? 'y' : 'ies'}`);
      } else {
        onNotify('No missing entries removed');
      }
    } finally {
      busyAction = null;
    }
  }
</script>

<div class="al-scope" bind:this={scopeEl}>
  {#if loading && !hasLoadedOnce && !loadError}
    <div class="al-loading" role="status" aria-busy="true">
      <span class="sr-only">Loading libraries</span>
      <Skeleton width="title" />
      <Skeleton width="full" size="sm" />
      <Skeleton width="title" />
    </div>
  {:else if loadError && !hasLoadedOnce}
    <div class="al-error" role="alert">
      <p class="al-error-text">{loadError}</p>
      <Button variant="primary" busy={loading} onclick={() => void reload(false)}>
        {loading ? 'Trying again…' : 'Try again'}
      </Button>
    </div>
  {:else}
    <div class="al-stack">
      {#if matches.length > 0}
        <section class="al-section" aria-labelledby="al-matches-heading">
          <div class="al-head">
            <div class="al-head-line">
              <h2 id="al-matches-heading" class="al-title" tabindex="-1">Suggested matches</h2>
              <span class="al-count">{matches.length}</span>
            </div>
            {#if matches.length > 1 && safeMatchCount > 0}
              {@const acceptAllBusy = isBusy('__all__', 'accept_all')}
              <Button
                variant="secondary"
                busy={acceptAllBusy}
                disabled={Boolean(busyAction) && !acceptAllBusy}
                onclick={() => void acceptAllSafeMatches()}
              >
                {acceptAllBusy ? 'Linking…' : `Link and merge all (${safeMatchCount})`}
              </Button>
            {/if}
          </div>
          <p class="al-hint">
            EPUB and audiobook pairs that need confirmation, such as abridged, dramatized or ambiguous editions.
          </p>
          {#if matches.length > 1 && safeMatchCount > 0 && matches.length - safeMatchCount > 0}
            {@const skippedCount = matches.length - safeMatchCount}
            <p class="al-meta">
              Bulk link skips {skippedCount} ambiguous or edition-flagged match{skippedCount === 1 ? '' : 'es'}.
            </p>
          {/if}

          <div class="al-list">
            {#each matches as m, idx (m.id)}
              {@const acceptBusy = isBusy(m.id, 'accept')}
              {@const dismissBusy = isBusy(m.id, 'dismiss')}
              <MatchSuggestionRowItem
                match={m}
                {acceptBusy}
                {dismissBusy}
                otherBusy={Boolean(busyAction)}
                {onOpenBook}
                onAccept={() => void acceptMatch(m, idx)}
                onDismiss={() => requestDismissMatch(m, idx)}
              />
            {/each}
          </div>
        </section>
      {/if}

      <section class="al-section" aria-labelledby="al-folders-heading">
        <div class="al-head">
          <div class="al-head-copy">
            <div class="al-head-line">
              <h2 id="al-folders-heading" class="al-title" tabindex="-1">External folders</h2>
              <span class="al-count">{roots.length}</span>
            </div>
            <p class="al-meta">Calibre, Plex, Jellyfin and Audiobookshelf folders, indexed in place</p>
          </div>
          <div class="al-head-actions">
            {#if roots.length > 0}
              {@const scanAllBusy = isBusy('__all__', 'scan_all') || anyScanning}
              <Button
                variant="ghost"
                busy={scanAllBusy}
                disabled={!scanAllBusy && Boolean(busyAction)}
                onclick={() => void scanNow()}
              >
                {scanAllBusy ? 'Scanning…' : 'Scan all'}
              </Button>
            {/if}
            <Button variant="secondary" onclick={openAddDialog}>Add folder</Button>
          </div>
        </div>

        {#if roots.length === 0}
          <p class="al-hint">
            No external folders yet. Point Varrovox at your Calibre, Plex, Jellyfin or Audiobookshelf folders. Files are indexed in place and nothing is copied.
          </p>
        {:else}
          <div class="al-list">
            {#each roots as r (r.id)}
              {@const lp = liveProgress[r.id]}
              {@const isScanning = Boolean(lp) || r.status === 'scanning'}
              {@const status = folderStatusNote(r, lp)}
              {@const lastScan = formatLastScan(r)}
              {@const scanBusy = isBusy(r.id, 'scan')}
              {@const folderScanBusy = scanBusy || isScanning}
              <div class="al-row">
                <div class="al-row-main">
                  <div class="al-row-copy">
                    <div class="al-folder-top">
                      <p class="al-item-title">{r.name}</p>
                      {#if status}
                        <span class={['al-status', { 'al-status-danger': status.danger }]}>
                          {status.text}
                        </span>
                      {/if}
                    </div>
                    <p class="al-path">{r.path}</p>
                    <p class="al-meta">{folderMetaLine(r)}</p>

                    {#if isScanning}
                      <div class="al-scan-live">
                        <ProgressBar value={0} indeterminate label={`Scanning ${r.name}`} tone="neutral" />
                        <p class="al-meta">Scanning {lp?.name || r.name}…</p>
                      </div>
                    {:else if r.last_error}
                      <p class="al-row-err">{r.last_error}</p>
                    {:else if lastScan}
                      <p class="al-meta al-tabular">{lastScan}</p>
                    {/if}

                    {#if (r.exclude_globs || []).length > 0}
                      <p class="al-meta">Ignoring: {r.exclude_globs.join(', ')}</p>
                    {/if}
                  </div>

                  <div class="al-actions">
                    <Button
                      variant="secondary"
                      busy={folderScanBusy}
                      disabled={!r.enabled || (!folderScanBusy && Boolean(busyAction))}
                      ariaLabel={folderScanBusy ? `Scanning ${r.name}` : `Scan ${r.name}`}
                      onclick={() => void scanNow(r.id)}
                    >
                      {folderScanBusy ? 'Scanning…' : 'Scan'}
                    </Button>
                    <Button
                      variant="ghost"
                      ariaLabel={`Edit ${r.name}`}
                      onclick={() => openEditDialog(r)}
                    >
                      Edit
                    </Button>
                    {#if !r.from_env}
                      <span class="al-focus-slot" data-focus-action="folder-remove">
                        <Button
                          variant="ghost"
                          disabled={Boolean(busyAction)}
                          ariaLabel={`Remove ${r.name}`}
                          onclick={() => requestRemoveRoot(r)}
                        >
                          Remove
                        </Button>
                      </span>
                    {/if}
                  </div>
                </div>
              </div>
            {/each}
          </div>
        {/if}
      </section>

      <section class="al-section" aria-labelledby="al-managed-heading">
        <div class="al-head">
          <div class="al-head-copy">
            <h2 id="al-managed-heading" class="al-title">Managed library folder</h2>
            <p class="al-meta">
              {watchDirEnabled
                ? 'Watch folder auto-import is active.'
                : 'Rescan checks the server books folder for files added directly on disk.'}
            </p>
          </div>
          <Button variant="secondary" busy={rescanning} disabled={rescanning} onclick={onRescan}>
            {rescanning ? 'Rescanning…' : 'Rescan library folder'}
          </Button>
        </div>
      </section>

      <section class="al-section" aria-labelledby="al-publish-heading">
        <h2 id="al-publish-heading" class="al-title">M4B publishing</h2>
        <p class="al-hint">
          {#if activePublishDir}
            {#if activePublishLabel}
              Finished audiobooks are published to {activePublishLabel} (<span class="al-mono-inline"
                >{activePublishDir}</span
              >).
            {:else}
              Finished audiobooks are published to <span class="al-mono-inline"
                >{activePublishDir}</span
              >.
            {/if}
          {:else if hasPublishCandidateFolder}
            No publish folder is set. Edit a read-write audiobook or mixed folder above and turn on “Publish finished M4Bs here”.
          {:else}
            No publish folder is set. Add a read-write audiobook or mixed folder above and turn on “Publish finished M4Bs here”.
          {/if}
        </p>
        <ToggleRow
          label="Publish automatically when a book finishes"
          hint={publishToggleHint}
          checked={autoPublishM4B}
          controlled
          disabled={publishToggleDisabled}
          busy={savingPublish}
          onchange={(nextVal) => void toggleAutoPublish(nextVal)}
        />
      </section>

      {#if missingBooks.length > 0 || hiddenBooks.length > 0}
        <section class="al-section" aria-label="Missing and hidden entries">
          {#if missingBooks.length > 0}
            <Disclosure label={`Missing files (${missingBooks.length})`} bind:open={missingOpen}>
              <p class="al-hint">
                External files that are no longer on disk are hidden from your library so reading history is not lost. Remove stale entries here; files on disk are never touched.
              </p>
              {#if missingBooks.length > 1}
                {@const pruneAllBusy = isBusy('__all__', 'prune_all_missing')}
                <div class="al-bulk-bar">
                  <Button
                    variant="secondary"
                    busy={pruneAllBusy}
                    disabled={Boolean(busyAction) && !pruneAllBusy}
                    onclick={() => (pruneAllConfirmOpen = true)}
                  >
                    {pruneAllBusy ? 'Removing…' : `Remove all (${missingBooks.length})`}
                  </Button>
                </div>
              {/if}
              <div class="al-list">
                {#each missingBooks as b, idx (b.slug)}
                  {@const title = displayTitle(b, b.slug)}
                  {@const pruneBusy = isBusy(b.slug, 'prune_missing')}
                  <div class="al-hidden-row">
                    <Cover
                      size="thumb"
                      src={covers.forBook(b)}
                      {title}
                      decorative
                      onerror={() => covers.markFailed(b.slug, covers.forBook(b))}
                    />
                    <div class="al-hidden-info">
                      <p class="al-item-title">{title}</p>
                      <p class="al-meta">
                        {b.author || 'Unknown author'} · {isAudioOnlyBook(b)
                          ? 'Audiobook'
                          : b.has_external_audio
                            ? 'Paired'
                            : 'EPUB'}{b.chapter_count > 0
                          ? ` · ${b.chapter_count} chapter${b.chapter_count === 1 ? '' : 's'}`
                          : ''}
                      </p>
                    </div>
                    <span class="al-focus-slot" data-focus-action="missing-remove">
                      <Button
                        variant="ghost"
                        busy={pruneBusy}
                        disabled={Boolean(busyAction) && !pruneBusy}
                        ariaLabel={pruneBusy ? `Removing ${title}` : `Remove ${title}`}
                        onclick={() => requestPruneMissingBook(b, idx)}
                      >
                        {pruneBusy ? 'Removing…' : 'Remove'}
                      </Button>
                    </span>
                  </div>
                {/each}
              </div>
            </Disclosure>
          {/if}

          {#if hiddenBooks.length > 0}
            <Disclosure label={`Hidden books (${hiddenBooks.length})`} bind:open={hiddenOpen}>
              <p class="al-hint">
                External books hidden from Varrovox stay untouched on disk. Restore any book below to bring it back to your library.
              </p>
              <div class="al-list">
                {#each hiddenBooks as b, idx (b.slug)}
                  {@const title = displayTitle(b, b.slug)}
                  {@const restoreBusy = isBusy(b.slug, 'restore')}
                  <div class="al-hidden-row">
                    <Cover
                      size="thumb"
                      src={covers.forBook(b)}
                      {title}
                      decorative
                      onerror={() => covers.markFailed(b.slug, covers.forBook(b))}
                    />
                    <div class="al-hidden-info">
                      <p class="al-item-title">{title}</p>
                      <p class="al-meta">
                        {b.author || 'Unknown author'} · {isAudioOnlyBook(b)
                          ? 'Audiobook'
                          : b.has_external_audio
                            ? 'Paired'
                            : 'EPUB'}{b.dedup_state === 'auto_hidden'
                          ? ' · Duplicate of managed book'
                          : ''}
                      </p>
                    </div>
                    <span class="al-focus-slot" data-focus-action="hidden-restore">
                      <Button
                        variant="secondary"
                        busy={restoreBusy}
                        disabled={Boolean(busyAction) && !restoreBusy}
                        ariaLabel={restoreBusy ? `Restoring ${title}` : `Restore ${title}`}
                        onclick={() => void restoreHiddenBook(b, idx)}
                      >
                        {restoreBusy ? 'Restoring…' : 'Restore'}
                      </Button>
                    </span>
                  </div>
                {/each}
              </div>
            </Disclosure>
          {/if}
        </section>
      {/if}
    </div>
  {/if}
</div>

<FolderFormDialog
  bind:open={folderDialogOpen}
  mode={folderDialogMode}
  root={editingRoot}
  {mediaRoot}
  onSaved={async () => {
    await reload(true);
    onLibraryChanged?.();
  }}
  {onNotify}
/>

<ConfirmDialog
  bind:open={removeConfirmOpen}
  title="Remove folder?"
  message={removeTarget
    ? `“${removeTarget.name}” (${removeTarget.path}) is removed from Varrovox, and the books indexed from it leave the library. Files on disk are not touched.`
    : ''}
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmRemoveRoot}
  onafterconfirm={handleRemoveDone}
  oncancel={() => {
    removeTarget = null;
  }}
/>

<ConfirmDialog
  bind:open={pruneOneConfirmOpen}
  title="Remove missing entry?"
  message={pruneOneTarget
    ? `Removes the stale library entry for “${displayTitle(pruneOneTarget.book, pruneOneTarget.book.slug)}”. Reading progress and notes for this entry are cleared; files on disk are not touched.`
    : ''}
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmPruneMissingBook}
  onafterconfirm={handleAfterPruneMissingBook}
  oncancel={() => {
    pruneOneTarget = null;
  }}
/>

<ConfirmDialog
  bind:open={pruneAllConfirmOpen}
  title="Remove all missing entries?"
  message={`Removes ${missingBooks.length} stale library ${missingBooks.length === 1 ? 'entry' : 'entries'} whose files are no longer on disk. Reading progress for these entries is cleared; files on disk are not touched.`}
  confirmLabel="Remove all"
  tone="danger"
  onconfirm={confirmPruneAllMissing}
  onafterconfirm={handleAfterPruneAllMissing}
/>

<MatchDismissConfirm
  bind:open={dismissMatchConfirmOpen}
  match={dismissMatchTarget?.match ?? null}
  onconfirm={confirmDismissMatch}
  onafterconfirm={handleAfterDismissMatch}
  oncancel={() => {
    dismissMatchTarget = null;
  }}
/>

<style>
  .al-scope,
  .al-focus-slot {
    display: contents;
  }

  .al-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .al-error {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .al-error-text,
  .al-row-err {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .al-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .al-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .al-section:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .al-head {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .al-head-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .al-head-line {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .al-head-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .al-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .al-title:focus {
    outline: none;
  }

  .al-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .al-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .al-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .al-mono-inline {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .al-list {
    display: flex;
    flex-direction: column;
  }

  .al-row {
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .al-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .al-row-main {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .al-row-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .al-folder-top {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
  }

  .al-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .al-status {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .al-status-danger {
    color: var(--color-danger);
    font-weight: var(--weight-medium);
  }

  .al-path {
    margin: 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .al-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .al-tabular {
    font-variant-numeric: tabular-nums;
  }

  .al-scan-live {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    margin-top: var(--space-1);
    max-width: var(--search-desktop-w);
  }

  .al-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .al-bulk-bar {
    margin: var(--space-2) 0;
  }

  .al-hidden-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .al-hidden-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .al-hidden-info {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  @media (min-width: 640px) {
    .al-row-main {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .al-actions {
      flex-shrink: 0;
    }
  }
</style>
