<script lang="ts">
  import { fmtBytes, type BookDetail, type CollectionSummary, type VoiceOption } from '../../lib/api';
  import type { OfflineBookSummary } from '../../lib/offline.svelte';
  import { computeReaderDownloads, type BookFlags } from '../../lib/book';
  import {
    computeManageAudioState,
    summarizeBookAudioRow,
    summarizeStudioRow,
  } from '../../lib/manageAudio';
  import { preferNativeShare, shareActionIcon } from '../../lib/share';
  import { displayBookTitle } from '../../lib/shelf';
  import { Dialog, Icon, ListRow, ToggleRow } from '../../lib/ui';

  interface Props {
    open?: boolean;
    detail: BookDetail;
    flags: BookFlags;
    isAdmin?: boolean;
    isOffline: boolean;
    voices?: readonly VoiceOption[];
    onKobo: boolean;
    koboBusy: boolean;
    offlineInfo: OfflineBookSummary | null;
    offlineNeedsUpdate: boolean;
    offlineDownloading: boolean;
    editableCollections: readonly CollectionSummary[];
    bookCollectionSlugs: ReadonlySet<string>;
    colBusySlug: string;
    pendingMatchesCount: number;
    onToggleKobo: () => void;
    onCheckOfflineUpdates: () => void;
    onRequestRemoveOffline: () => void;
    onRequestMarkUnread?: () => void;
    onShare?: () => void;
    onToggleCollection: (colSlug: string) => void;
    onOpenBookSettings: () => void;
    onOpenAudio?: () => void;
    onOpenStudio?: () => void;
  }

  let {
    open = $bindable(false),
    detail,
    flags,
    isAdmin = false,
    isOffline,
    voices = [],
    onKobo,
    koboBusy,
    offlineInfo,
    offlineNeedsUpdate,
    offlineDownloading,
    editableCollections,
    bookCollectionSlugs,
    colBusySlug,
    pendingMatchesCount,
    onToggleKobo,
    onCheckOfflineUpdates,
    onRequestRemoveOffline,
    onRequestMarkUnread,
    onShare,
    onToggleCollection,
    onOpenBookSettings,
    onOpenAudio,
    onOpenStudio,
  }: Props = $props();

  let title = $derived(isAdmin ? 'Manage book' : 'More');
  let bookMainTitle = $derived(
    displayBookTitle(
      detail.summary.title,
      detail.summary.subtitle,
      detail.summary.series || detail.series_links?.[0]?.series_name
    )
  );
  let downloads = $derived(isOffline ? [] : computeReaderDownloads(detail));
  let showInProgressReset = $derived(
    Boolean(detail.progress && !flags.isFinished && !flags.isLegacy && onRequestMarkUnread)
  );
  let showKobo = $derived(flags.hasEPUB && !isOffline);
  let showDevicesSection = $derived(showKobo || Boolean(offlineInfo));
  let showCollectionsSection = $derived(!isOffline && editableCollections.length > 0);
  let showAdminSection = $derived(isAdmin && !isOffline);
  let audioState = $derived(computeManageAudioState(detail));
  let audioSummary = $derived(summarizeBookAudioRow(detail, voices));
  let studioSummary = $derived(summarizeStudioRow(detail));
  const nativeShare = preferNativeShare();
  const shareIcon = shareActionIcon(nativeShare);
  let showDirectStudio = $derived(Boolean(onOpenStudio && audioState.showStudio));
  let hasAnyContent = $derived(
    showInProgressReset ||
      showDevicesSection ||
      downloads.length > 0 ||
      showCollectionsSection ||
      Boolean(onShare) ||
      showAdminSection
  );

  function closeAnd(fn: () => void) {
    open = false;
    fn();
  }
</script>

<Dialog bind:open {title} subtitle={bookMainTitle}>
  {#if !hasAnyContent}
    <p class="sheet-empty">
      Connect to the server to manage Kobo sync, downloads, and collections.
    </p>
  {:else}
    <div class="sheet-groups">
      {#if showInProgressReset}
        <section class="sheet-group" aria-labelledby="book-sheet-reading">
          <h3 id="book-sheet-reading" class="sheet-group-label">Reading</h3>
          <div class="sheet-list">
            <ListRow
              title="Mark unread"
              subtitle="Reset your reading position to the beginning"
              onclick={() => closeAnd(() => onRequestMarkUnread?.())}
            >
              {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
            </ListRow>
          </div>
        </section>
      {/if}

      {#if showDevicesSection}
        <section class="sheet-group" aria-labelledby="book-sheet-devices">
          <h3 id="book-sheet-devices" class="sheet-group-label">On your devices</h3>
          <div class="sheet-list">
            {#if showKobo}
              <ListRow
                title={onKobo ? 'On Kobo' : 'Send to Kobo'}
                subtitle={onKobo
                  ? 'Delivered on your Kobo sync shelf'
                  : 'Deliver this book on your next Kobo sync'}
                disabled={koboBusy}
                onclick={onToggleKobo}
              >
                {#snippet leading()}<Icon name="device" size="md" />{/snippet}
                {#snippet trailing()}
                  {#if onKobo}
                    <span class="sheet-kobo-active" aria-hidden="true">
                      <Icon name="check" size="md" />
                    </span>
                  {/if}
                {/snippet}
              </ListRow>
            {/if}

            {#if offlineInfo && !isOffline}
              <ListRow
                title={offlineInfo.status === 'partial'
                  ? 'Finish saving offline'
                  : offlineNeedsUpdate
                    ? 'Update offline copy'
                    : 'Check for updates'}
                meta={fmtBytes(offlineInfo.total_bytes)}
                disabled={offlineDownloading}
                onclick={() => closeAnd(onCheckOfflineUpdates)}
              >
                {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
              </ListRow>
            {/if}

            {#if offlineInfo}
              <ListRow
                title="Remove from this device"
                meta={fmtBytes(offlineInfo.total_bytes)}
                onclick={() => closeAnd(onRequestRemoveOffline)}
              >
                {#snippet leading()}<Icon name="trash" size="md" />{/snippet}
              </ListRow>
            {/if}
          </div>
        </section>
      {/if}

      {#if downloads.length > 0}
        <section class="sheet-group" aria-labelledby="book-sheet-downloads">
          <h3 id="book-sheet-downloads" class="sheet-group-label">Downloads</h3>
          <div class="sheet-list">
            {#each downloads as row (row.id)}
              <ListRow title={row.title} subtitle={row.subtitle} href={row.href}>
                {#snippet leading()}<Icon name="download" size="md" />{/snippet}
              </ListRow>
            {/each}
          </div>
        </section>
      {/if}

      {#if showCollectionsSection}
        <section class="sheet-group" aria-labelledby="book-sheet-collections">
          <h3 id="book-sheet-collections" class="sheet-group-label">My collections</h3>
          <div class="sheet-list">
            {#each editableCollections as col (col.slug)}
              <ToggleRow
                label={col.name}
                checked={bookCollectionSlugs.has(col.slug)}
                controlled
                busy={colBusySlug === col.slug}
                onchange={() => onToggleCollection(col.slug)}
              />
            {/each}
          </div>
        </section>
      {/if}

      {#if onShare}
        <section class="sheet-group" aria-labelledby="book-sheet-share">
          <h3 id="book-sheet-share" class="sheet-group-label">Share</h3>
          <div class="sheet-list">
            <ListRow
              title={nativeShare ? 'Share book' : 'Copy book link'}
              onclick={() => closeAnd(onShare)}
            >
              {#snippet leading()}<Icon name={shareIcon} size="md" />{/snippet}
            </ListRow>
          </div>
        </section>
      {/if}

      {#if showAdminSection}
        <section class="sheet-group" aria-labelledby="book-sheet-operator">
          <h3 id="book-sheet-operator" class="sheet-group-label">Book management</h3>
          <div class="sheet-list">
            {#if pendingMatchesCount > 0}
              <ListRow
                title={pendingMatchesCount === 1 ? 'Suggested match' : 'Suggested matches'}
                meta={`${pendingMatchesCount} pending`}
                onclick={() => closeAnd(onOpenBookSettings)}
              >
                {#snippet leading()}<Icon name="organize" size="md" />{/snippet}
              </ListRow>
            {/if}

            {#if onOpenAudio}
              <ListRow
                title="Narration and audio"
                subtitle={audioSummary}
                onclick={() => closeAnd(onOpenAudio)}
              >
                {#snippet leading()}<Icon name="narrator" size="md" />{/snippet}
                {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
              </ListRow>
            {/if}

            {#if showDirectStudio && onOpenStudio}
              <ListRow
                title="Narration studio"
                subtitle={studioSummary}
                onclick={() => closeAnd(onOpenStudio)}
              >
                {#snippet leading()}<Icon name="pencil" size="md" />{/snippet}
                {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
              </ListRow>
            {/if}

            <ListRow
              title="Book settings"
              subtitle={onOpenAudio
                ? 'Details, cover, shelves and files'
                : 'Details, shelves, files, narration'}
              onclick={() => closeAnd(onOpenBookSettings)}
            >
              {#snippet leading()}<Icon name="sliders" size="md" />{/snippet}
              {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
            </ListRow>
          </div>
        </section>
      {/if}
    </div>
  {/if}
</Dialog>

<style>
  .sheet-empty {
    margin: 0;
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .sheet-groups {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }

  .sheet-group {
    display: flex;
    flex-direction: column;
  }

  .sheet-group-label {
    margin: 0 0 var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .sheet-list {
    display: flex;
    flex-direction: column;
  }

  .sheet-kobo-active {
    display: inline-flex;
    color: var(--color-ink);
  }
</style>
