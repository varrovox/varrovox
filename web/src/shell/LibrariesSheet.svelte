<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    bookCoverUrl,
    fmtRelativeTime,
    fmtRelativeTimeInline,
    isAudioOnlyBook,
    type BookSummary,
    type LibraryRootRow,
    type MatchSuggestionRow,
  } from '../lib/api';
  import { displayBookTitle } from '../lib/shelf';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Dialog,
    Disclosure,
    ProgressBar,
    Skeleton,
    ToggleRow,
    focusAfterRowRemoval,
  } from '../lib/ui';
  import FolderFormDialog from './FolderFormDialog.svelte';
  import MatchSuggestionRowItem from './MatchSuggestionRow.svelte';

  export interface ScanProgressEvent {
    root_id?: string;
    name?: string;
    status?: 'scanning' | 'ok' | 'offline' | 'error' | string;
    error?: string;
  }

  interface Props {
    open?: boolean;
    onOpenBook: (slug: string) => void;
    onMatchesChanged?: (pendingCount: number) => void;
    onLibraryChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    onOpenBook,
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
  let hiddenBooks = $state<BookSummary[]>([]);
  let hiddenOpen = $state(false);
  let failedCovers = $state<Set<string>>(new Set());
  let liveProgress = $state<Record<string, ScanProgressEvent>>({});

  let folderDialogOpen = $state(false);
  let folderDialogMode = $state<'add' | 'edit'>('add');
  let editingRoot = $state<LibraryRootRow | null>(null);

  let removeTarget = $state<LibraryRootRow | null>(null);
  let removeConfirmOpen = $state(false);
  let removeFocusIdx = 0;

  let dismissMatchTarget = $state<{ match: MatchSuggestionRow; idx: number } | null>(null);
  let dismissMatchConfirmOpen = $state(false);

  let sheetScopeEl = $state<HTMLDivElement | null>(null);
  let reloadSeq = 0;
  let wasOpen = false;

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

  function markCoverFailed(slug: string) {
    if (failedCovers.has(slug)) return;
    const next = new Set(failedCovers);
    next.add(slug);
    failedCovers = next;
  }

  export async function reload(silent = false) {
    const seq = ++reloadSeq;
    const retryingFromError = !silent && !hasLoadedOnce && Boolean(loadError);
    if (!silent) {
      loading = true;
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

      // Reconcile liveProgress against authoritative server root status so finished/deleted roots never stick.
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
      if (lpChanged) {
        liveProgress = nextLP;
      }

      onMatchesChanged?.(matches.length);
      if (retryingFromError) {
        await tick();
        const heading = sheetScopeEl?.querySelector<HTMLElement>('dialog[open] .vv-dialog-title');
        heading?.focus({ preventScroll: true });
      }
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
      if (open) void reload(true);
      return;
    }
    liveProgress = { ...liveProgress, [ev.root_id]: ev };
  }

  $effect(() => {
    if (open && !wasOpen) {
      failedCovers = new Set();
      loadError = '';
      void reload(false);
    } else if (!open && wasOpen) {
      reloadSeq++;
      loading = false;
      folderDialogOpen = false;
      editingRoot = null;
      removeConfirmOpen = false;
      removeTarget = null;
      dismissMatchConfirmOpen = false;
      dismissMatchTarget = null;
      missingOpen = false;
      pruneAllConfirmOpen = false;
      hiddenOpen = false;
    }
    wasOpen = open;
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
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="folder-remove"]', removeFocusIdx);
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
      const res = await api.acceptMatch(m.id, { sync: true });
      matches = matches.filter(
        (x) => x.id !== m.id && x.epub_slug !== m.epub_slug && x.audio_slug !== m.audio_slug
      );
      removed = true;
      onMatchesChanged?.(matches.length);
      onLibraryChanged?.();
      if (res.sync_error) {
        onNotify(`Linked, but sync could not start: ${res.sync_error}`, true);
      } else if (res.job) {
        onNotify('Linked and syncing audiobook in the background.');
      } else {
        onNotify('Linked. Ready to sync.');
      }
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not link match', true);
    } finally {
      busyAction = null;
    }
    if (removed) {
      await tick();
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="match-link"]', idx);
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
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="match-link"]', 0);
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
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not dismiss match', true);
      throw e;
    } finally {
      busyAction = null;
    }
  }

  function handleAfterDismissMatch() {
    const target = dismissMatchTarget;
    dismissMatchTarget = null;
    if (!target) return;
    void tick().then(() => {
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="match-dismiss"]', target.idx);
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
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="hidden-restore"]', idx);
    }
  }

  async function pruneMissingBook(b: BookSummary, idx: number) {
    if (busyAction) return;
    busyAction = { id: b.slug, kind: 'prune_missing' };
    let removed = false;
    try {
      const res = await api.pruneMissingBooks([b.slug]);
      missingBooks = res.remaining || missingBooks.filter((x) => x.slug !== b.slug);
      removed = res.removed > 0;
      if (removed) {
        onLibraryChanged?.();
        onNotify(`Removed missing entry “${displayTitle(b, b.slug)}”`);
      } else {
        onNotify(`Could not remove “${displayTitle(b, b.slug)}” right now`, true);
      }
    } catch (e: unknown) {
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not remove missing entry',
        true
      );
    } finally {
      busyAction = null;
    }
    if (removed) {
      await tick();
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="missing-remove"]', idx);
    }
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
    } catch (e: unknown) {
      onNotify(
        e instanceof Error && e.message ? e.message : 'Could not remove missing entries',
        true
      );
      throw e;
    } finally {
      busyAction = null;
    }
  }
</script>

<div class="lib-sheet-scope" bind:this={sheetScopeEl}>
  <Dialog
    bind:open
    title="External libraries"
    subtitle="Calibre, Plex, Jellyfin and Audiobookshelf folders, read in place"
    placement="end"
  >
    {#snippet headerAction()}
      {@const scanAllBusy = isBusy('__all__', 'scan_all') || anyScanning}
      <Button
        variant="secondary"
        busy={scanAllBusy}
        disabled={!scanAllBusy && (roots.length === 0 || Boolean(busyAction))}
        onclick={() => void scanNow()}
      >
        {scanAllBusy ? 'Scanning…' : 'Scan all'}
      </Button>
    {/snippet}

    {#if loading && !hasLoadedOnce && !loadError}
      <div class="lib-loading" role="status" aria-busy="true">
        <span class="lib-sr-only">Loading external libraries</span>
        <div class="lib-sk-row">
          <Skeleton width="title" />
          <Skeleton width="short" size="sm" />
        </div>
        <div class="lib-sk-row">
          <Skeleton width="full" />
          <Skeleton width="short" size="sm" />
        </div>
        <div class="lib-sk-row">
          <Skeleton width="title" />
          <Skeleton width="short" size="sm" />
        </div>
      </div>
    {:else if loadError && !hasLoadedOnce}
      <div class="lib-error-box" role="alert">
        <p class="lib-error-text">{loadError}</p>
        <Button variant="primary" busy={loading} onclick={() => void reload(false)}>
          {loading ? 'Trying again…' : 'Try again'}
        </Button>
      </div>
    {:else}
      {#if matches.length > 0}
        <section class="lib-section" aria-labelledby="lib-matches-heading">
          <div class="lib-section-head">
            <h3 id="lib-matches-heading" class="lib-section-title">Matches</h3>
            <span class="lib-section-count">{matches.length}</span>
          </div>
          <p class="lib-hint">
            EPUB and audiobook pairs that need confirmation, such as abridged, dramatized or ambiguous editions.
          </p>

          {#if matches.length > 1 && safeMatchCount > 0}
            {@const skippedCount = matches.length - safeMatchCount}
            {@const acceptAllBusy = isBusy('__all__', 'accept_all')}
            <div class="lib-bulk-bar">
              <Button
                variant="secondary"
                busy={acceptAllBusy}
                disabled={Boolean(busyAction) && !acceptAllBusy}
                onclick={() => void acceptAllSafeMatches()}
              >
                {acceptAllBusy ? 'Linking…' : `Link and merge all (${safeMatchCount})`}
              </Button>
              {#if skippedCount > 0}
                <p class="lib-meta">
                  Skips {skippedCount} ambiguous or edition-flagged match{skippedCount === 1 ? '' : 'es'}
                </p>
              {/if}
            </div>
          {/if}

          <div class="lib-list">
            {#each matches as m, idx (m.id)}
              {@const acceptBusy = isBusy(m.id, 'accept')}
              {@const dismissBusy = isBusy(m.id, 'dismiss')}
              <MatchSuggestionRowItem
                match={m}
                {acceptBusy}
                {dismissBusy}
                otherBusy={Boolean(busyAction)}
                onOpenBook={(slug) => {
                  open = false;
                  onOpenBook(slug);
                }}
                onAccept={() => void acceptMatch(m, idx)}
                onDismiss={() => requestDismissMatch(m, idx)}
              />
            {/each}
          </div>
        </section>
      {/if}

      <section
        class="lib-section"
        class:lib-section-divided={matches.length > 0}
        aria-labelledby="lib-folders-heading"
      >
        <div class="lib-section-head lib-section-head-with-action">
          <div class="lib-section-label">
            <h3 id="lib-folders-heading" class="lib-section-title">Folders</h3>
            <span class="lib-section-count">{roots.length}</span>
          </div>
          {#if roots.length > 0}
            <Button variant="secondary" onclick={openAddDialog}>Add folder</Button>
          {/if}
        </div>

        {#if roots.length === 0}
          <div class="lib-empty-block">
            <p class="lib-empty">
              No external folders yet. Point Varrovox at your Calibre, Plex, Jellyfin or Audiobookshelf folders. Files are indexed in place and nothing is copied.
            </p>
            <Button variant="secondary" onclick={openAddDialog}>Add folder</Button>
          </div>
        {:else}
          <div class="lib-list">
            {#each roots as r (r.id)}
              {@const lp = liveProgress[r.id]}
              {@const isScanning = Boolean(lp) || r.status === 'scanning'}
              {@const status = folderStatusNote(r, lp)}
              {@const lastScan = formatLastScan(r)}
              {@const scanBusy = isBusy(r.id, 'scan')}
              {@const folderScanBusy = scanBusy || isScanning}
              <div class="lib-row">
                <div class="lib-folder-top">
                  <p class="lib-item-title">{r.name}</p>
                  {#if status}
                    <span class={['lib-status', { 'lib-status-danger': status.danger }]}>
                      {status.text}
                    </span>
                  {/if}
                </div>
                <p class="lib-path">{r.path}</p>
                <p class="lib-meta">{folderMetaLine(r)}</p>

                {#if isScanning}
                  <div class="lib-scan-live">
                    <ProgressBar value={0} indeterminate label={`Scanning ${r.name}`} tone="neutral" />
                    <p class="lib-meta">Scanning {lp?.name || r.name}…</p>
                  </div>
                {:else if r.last_error}
                  <p class="lib-row-err">{r.last_error}</p>
                {:else if lastScan}
                  <p class="lib-meta lib-tabular">{lastScan}</p>
                {/if}

                {#if (r.exclude_globs || []).length > 0}
                  <p class="lib-meta">Ignoring: {r.exclude_globs.join(', ')}</p>
                {/if}

                <div class="lib-actions">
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
                    <span class="lib-focus-slot" data-focus-action="folder-remove">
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
            {/each}
          </div>
        {/if}
      </section>

      <section class="lib-section lib-section-divided" aria-labelledby="lib-publish-heading">
        <div class="lib-section-head">
          <h3 id="lib-publish-heading" class="lib-section-title">M4B publishing</h3>
        </div>
        <p class="lib-hint">
          {#if activePublishDir}
            {#if activePublishLabel}
              Finished audiobooks are published to {activePublishLabel} (<span class="lib-mono-inline"
                >{activePublishDir}</span
              >).
            {:else}
              Finished audiobooks are published to <span class="lib-mono-inline"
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

      {#if missingBooks.length > 0}
        <div class="lib-hidden-section">
          <Disclosure label={`Missing files (${missingBooks.length})`} bind:open={missingOpen}>
            <p class="lib-hint">
              External files that are no longer on disk are hidden from your library so reading history is not lost. Remove stale entries here; files on disk are never touched.
            </p>
            {#if missingBooks.length > 1}
              {@const pruneAllBusy = isBusy('__all__', 'prune_all_missing')}
              <div class="lib-bulk-bar">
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
            <div class="lib-list">
              {#each missingBooks as b, idx (b.slug)}
                {@const title = displayTitle(b, b.slug)}
                {@const pruneBusy = isBusy(b.slug, 'prune_missing')}
                <div class="lib-hidden-row">
                  <Cover
                    size="thumb"
                    src={b.cover_path && !failedCovers.has(b.slug)
                      ? bookCoverUrl(b.slug, b.updated_at, b.cover_path)
                      : null}
                    {title}
                    decorative
                    onerror={() => markCoverFailed(b.slug)}
                  />
                  <div class="lib-hidden-info">
                    <p class="lib-item-title">{title}</p>
                    <p class="lib-meta">
                      {b.author || 'Unknown author'} · {isAudioOnlyBook(b)
                        ? 'Audiobook'
                        : b.has_external_audio
                          ? 'Paired'
                          : 'EPUB'}{b.chapter_count > 0
                        ? ` · ${b.chapter_count} chapter${b.chapter_count === 1 ? '' : 's'}`
                        : ''}
                    </p>
                  </div>
                  <span class="lib-focus-slot" data-focus-action="missing-remove">
                    <Button
                      variant="ghost"
                      busy={pruneBusy}
                      disabled={Boolean(busyAction) && !pruneBusy}
                      ariaLabel={pruneBusy ? `Removing ${title}` : `Remove ${title}`}
                      onclick={() => void pruneMissingBook(b, idx)}
                    >
                      {pruneBusy ? 'Removing…' : 'Remove'}
                    </Button>
                  </span>
                </div>
              {/each}
            </div>
          </Disclosure>
        </div>
      {/if}

      {#if hiddenBooks.length > 0}
        <div class="lib-hidden-section">
          <Disclosure label={`Hidden books (${hiddenBooks.length})`} bind:open={hiddenOpen}>
            <p class="lib-hint">
              External books hidden from Varrovox stay untouched on disk. Restore any book below to bring it back to your library.
            </p>
            <div class="lib-list">
              {#each hiddenBooks as b, idx (b.slug)}
                {@const title = displayTitle(b, b.slug)}
                {@const restoreBusy = isBusy(b.slug, 'restore')}
                <div class="lib-hidden-row">
                  <Cover
                    size="thumb"
                    src={b.cover_path && !failedCovers.has(b.slug)
                      ? bookCoverUrl(b.slug, b.updated_at, b.cover_path)
                      : null}
                    {title}
                    decorative
                    onerror={() => markCoverFailed(b.slug)}
                  />
                  <div class="lib-hidden-info">
                    <p class="lib-item-title">{title}</p>
                    <p class="lib-meta">
                      {b.author || 'Unknown author'} · {isAudioOnlyBook(b)
                        ? 'Audiobook'
                        : b.has_external_audio
                          ? 'Paired'
                          : 'EPUB'}{b.dedup_state === 'auto_hidden'
                        ? ' · Duplicate of managed book'
                        : ''}
                    </p>
                  </div>
                  <span class="lib-focus-slot" data-focus-action="hidden-restore">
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
        </div>
      {/if}
    {/if}
  </Dialog>
</div>

<FolderFormDialog
  bind:open={folderDialogOpen}
  sheetOpen={open}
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
  bind:open={pruneAllConfirmOpen}
  title="Remove all missing entries?"
  message={`Removes ${missingBooks.length} stale library ${missingBooks.length === 1 ? 'entry' : 'entries'} whose files are no longer on disk. Reading progress for these entries is cleared; files on disk are not touched.`}
  confirmLabel="Remove all"
  tone="danger"
  onconfirm={confirmPruneAllMissing}
/>

<ConfirmDialog
  bind:open={dismissMatchConfirmOpen}
  title="Dismiss suggested match?"
  message={dismissMatchTarget
    ? `“${displayTitle(dismissMatchTarget.match.epub_book, dismissMatchTarget.match.epub_slug)}” and “${displayTitle(dismissMatchTarget.match.audio_book, dismissMatchTarget.match.audio_slug)}” will not be suggested as a pair again. You can still link them manually later from Narration and audio.`
    : ''}
  confirmLabel="Dismiss match"
  cancelLabel="Keep"
  tone="danger"
  onconfirm={confirmDismissMatch}
  onafterconfirm={handleAfterDismissMatch}
  oncancel={() => {
    dismissMatchTarget = null;
  }}
/>

<style>
  .lib-sheet-scope {
    display: contents;
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .lib-focus-slot {
    display: contents;
  }

  .lib-sr-only {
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

  .lib-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .lib-sk-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-bottom: var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .lib-sk-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .lib-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .lib-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .lib-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .lib-section-divided {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .lib-section-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .lib-section-head-with-action {
    align-items: center;
  }

  .lib-section-label {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .lib-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .lib-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .lib-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .lib-mono-inline {
    font-family: var(--font-mono);
    overflow-wrap: anywhere;
  }

  .lib-bulk-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    padding-top: var(--space-1);
  }

  .lib-empty-block {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .lib-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .lib-list {
    display: flex;
    flex-direction: column;
  }

  .lib-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .lib-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .lib-folder-top {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
    min-width: 0;
  }

  .lib-item-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
    min-width: 0;
  }

  .lib-status {
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    white-space: nowrap;
  }

  .lib-status-danger {
    color: var(--color-danger);
  }

  .lib-path {
    margin: 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .lib-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    overflow-wrap: break-word;
  }

  .lib-row-err {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .lib-tabular {
    font-variant-numeric: tabular-nums;
  }

  .lib-scan-live {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    margin-top: var(--space-1);
  }

  .lib-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-top: var(--space-2);
  }

  .lib-hidden-section {
    margin-top: var(--space-5);
    padding-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .lib-hidden-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .lib-hidden-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .lib-hidden-info {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }
</style>
