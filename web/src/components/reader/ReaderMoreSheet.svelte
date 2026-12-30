<script lang="ts">
  import { tick } from 'svelte';
  import type { ChapterStatus } from '../../lib/api';
  import { fmtBytes, fmtClock } from '../../lib/format';
  import { offline, type DownloadProgress, type OfflineBookSummary } from '../../lib/offline.svelte';
  import { formatSpeed, type SleepMode } from '../../lib/player';
  import type { IconName } from '../../lib/ui';
  import { Button, Dialog, Icon, ListRow, StatusLine, ToggleRow } from '../../lib/ui';

  interface Props {
    open?: boolean;
    slug: string;
    hasDetail: boolean;
    visibleChapter: ChapterStatus | null;
    showTextOnlyFooter: boolean;
    hasPrevChapter: boolean;
    hasNextChapter: boolean;
    hasBookmark: boolean;
    isAdmin: boolean;
    isImported: boolean;
    hasAnyAudio: boolean;
    canSwitchToPlayer: boolean;
    switchingToPlayer: boolean;
    playbackRate: number;
    sleepMode: SleepMode;
    sleepRemainingSec: number;
    autoFollow: boolean;
    renderRestAfter: boolean;
    nativeShare: boolean;
    shareIcon: IconName;
    offlineInfo: OfflineBookSummary | null;
    offlineDownload: DownloadProgress | null;
    offlineNeedsUpdate: boolean;
    playingFromOffline: boolean;
    usingOfflineEpub: boolean;
    offlineError: string;
    onStepChapter: (delta: -1 | 1) => void;
    onToggleBookmark: () => void;
    onFlagAudio: () => void;
    onSwitchToPlayer: () => void;
    onOpenSpeed: () => void;
    onOpenSleep: () => void;
    onShare: (includeChapter: boolean) => void;
    onSaveOffline: () => void;
    onRequestRemoveOffline: () => void;
  }

  let {
    open = $bindable(false),
    slug,
    hasDetail,
    visibleChapter,
    showTextOnlyFooter,
    hasPrevChapter,
    hasNextChapter,
    hasBookmark,
    isAdmin,
    isImported,
    hasAnyAudio,
    canSwitchToPlayer,
    switchingToPlayer,
    playbackRate,
    sleepMode,
    sleepRemainingSec,
    autoFollow = $bindable(true),
    renderRestAfter = $bindable(false),
    nativeShare,
    shareIcon,
    offlineInfo,
    offlineDownload,
    offlineNeedsUpdate,
    playingFromOffline,
    usingOfflineEpub,
    offlineError = $bindable(''),
    onStepChapter,
    onToggleBookmark,
    onFlagAudio,
    onSwitchToPlayer,
    onOpenSpeed,
    onOpenSleep,
    onShare,
    onSaveOffline,
    onRequestRemoveOffline,
  }: Props = $props();

  let offlineSectionEl = $state<HTMLElement | null>(null);
  let wasOfflineDownloading = false;

  $effect(() => {
    if (open && offlineError) {
      void tick().then(() => {
        offlineSectionEl?.querySelector('.sheet-error')?.scrollIntoView({ block: 'nearest' });
      });
    }
  });

  $effect(() => {
    const downloading = Boolean(offlineDownload);
    if (!open) {
      offlineError = '';
      wasOfflineDownloading = downloading;
      return;
    }
    if (downloading && !wasOfflineDownloading) {
      void tick().then(() => {
        if (open && offlineDownload) {
          offlineSectionEl?.querySelector<HTMLButtonElement>('.offline-progress-row button')?.focus();
        }
      });
    } else if (!downloading && wasOfflineDownloading) {
      void tick().then(() => {
        if (!open || offlineDownload) return;
        const active = document.activeElement;
        if (!active || active === document.body || !offlineSectionEl?.contains(active)) {
          offlineSectionEl?.querySelector<HTMLButtonElement>('button:not([disabled])')?.focus();
        }
      });
    }
    wasOfflineDownloading = downloading;
  });
</script>

<Dialog bind:open title="More" placement="end">
  <div class="sheet-groups">
    <section
      class={['sheet-group', { 'more-mob-only': !showTextOnlyFooter }]}
      aria-labelledby="reader-more-chapter"
    >
      <h3 id="reader-more-chapter" class="sheet-group-label">This chapter</h3>
      <div class="sheet-list">
        <ListRow
          title="Previous chapter"
          disabled={!hasPrevChapter}
          onclick={() => {
            open = false;
            onStepChapter(-1);
          }}
        >
          {#snippet leading()}<Icon name="skip-back" size="md" />{/snippet}
        </ListRow>
        <ListRow
          title="Next chapter"
          disabled={!hasNextChapter}
          onclick={() => {
            open = false;
            onStepChapter(1);
          }}
        >
          {#snippet leading()}<Icon name="skip-forward" size="md" />{/snippet}
        </ListRow>
        <ListRow
          title={hasBookmark ? 'Remove bookmark' : 'Bookmark'}
          onclick={() => {
            open = false;
            onToggleBookmark();
          }}
        >
          {#snippet leading()}
            <Icon name={hasBookmark ? 'bookmark-filled' : 'bookmark'} size="md" />
          {/snippet}
        </ListRow>
        {#if !isImported && hasAnyAudio}
          <ListRow
            title="Flag audio"
            subtitle="Mark the current sentence for pronunciation review"
            onclick={() => {
              open = false;
              onFlagAudio();
            }}
          >
            {#snippet leading()}<Icon name="flag" size="md" />{/snippet}
          </ListRow>
        {/if}
      </div>
    </section>

    {#if hasAnyAudio}
      <section class="sheet-group" aria-labelledby="reader-more-listening">
        <h3 id="reader-more-listening" class="sheet-group-label">Listening</h3>
        <div class="sheet-list">
          {#if canSwitchToPlayer}
            <ListRow
              title="Listen-only player"
              subtitle="Large controls for commuting or bedtime"
              disabled={switchingToPlayer}
              onclick={() => {
                open = false;
                onSwitchToPlayer();
              }}
            >
              {#snippet leading()}<Icon name="headphones" size="md" />{/snippet}
            </ListRow>
          {/if}
          <div class="more-mob-only">
            <ListRow
              title="Playback speed"
              meta={formatSpeed(playbackRate)}
              metaMono
              onclick={() => {
                open = false;
                onOpenSpeed();
              }}
            >
              {#snippet leading()}<Icon name="gauge" size="md" />{/snippet}
            </ListRow>
            <ListRow
              title="Sleep timer"
              meta={
                sleepMode === 'timed'
                  ? fmtClock(sleepRemainingSec)
                  : sleepMode === 'chapter'
                    ? 'End of chapter'
                    : 'Off'
              }
              metaMono={sleepMode === 'timed'}
              onclick={() => {
                open = false;
                onOpenSleep();
              }}
            >
              {#snippet leading()}<Icon name="moon" size="md" />{/snippet}
            </ListRow>
          </div>
          <ToggleRow label="Turn pages while listening" bind:checked={autoFollow} />
        </div>
      </section>
    {/if}

    {#if isAdmin && !isImported}
      <section class="sheet-group" aria-labelledby="reader-more-narration">
        <h3 id="reader-more-narration" class="sheet-group-label">Narration</h3>
        <div class="sheet-list">
          <ToggleRow
            label="Continue with the rest of the book"
            hint="When generating audio for a chapter, queue the remaining chapters automatically"
            bind:checked={renderRestAfter}
          />
        </div>
      </section>
    {/if}

    {#if hasDetail}
      <section class="sheet-group" aria-labelledby="reader-more-share">
        <h3 id="reader-more-share" class="sheet-group-label">Share</h3>
        <div class="sheet-list">
          <ListRow
            title={nativeShare ? 'Share book' : 'Copy book link'}
            onclick={() => {
              open = false;
              onShare(false);
            }}
          >
            {#snippet leading()}<Icon name={shareIcon} size="md" />{/snippet}
          </ListRow>
          {#if visibleChapter?.file}
            <ListRow
              title={nativeShare ? 'Share this chapter' : 'Copy chapter link'}
              subtitle={visibleChapter.title || undefined}
              onclick={() => {
                open = false;
                onShare(true);
              }}
            >
              {#snippet leading()}<Icon name={shareIcon} size="md" />{/snippet}
            </ListRow>
          {/if}
        </div>
      </section>
    {/if}

    {#if offline.supported}
      <section bind:this={offlineSectionEl} class="sheet-group" aria-labelledby="reader-more-device">
        <h3 id="reader-more-device" class="sheet-group-label">This device</h3>
        <div class="sheet-list">
          {#if offlineDownload}
            <div class="offline-progress-row">
              <StatusLine
                icon="download"
                text={offlineDownload.currentLabel || 'Saving offline…'}
              />
              <Button variant="ghost" onclick={() => offline.cancelDownload(slug)}>Cancel</Button>
            </div>
          {:else if offlineInfo}
            {@const offlineSummary =
              offlineInfo.status === 'complete'
                ? `${offlineInfo.expected_chapters > 0 ? `Saved (${offlineInfo.downloaded_chapters} ch)` : 'Saved (EPUB text)'} · ${fmtBytes(offlineInfo.total_bytes)}${playingFromOffline || usingOfflineEpub ? ' · Using local copy' : ''}`
                : `Partial (${offlineInfo.downloaded_chapters}/${offlineInfo.expected_chapters} ch) · ${fmtBytes(offlineInfo.total_bytes)}${playingFromOffline || usingOfflineEpub ? ' · Using local copy' : ''}`}
            {#if !offline.isOffline && offlineNeedsUpdate}
              <ListRow
                title={offlineInfo.status === 'partial' ? 'Resume offline download' : 'Update offline copy'}
                subtitle={offlineSummary}
                onclick={onSaveOffline}
              >
                {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
              </ListRow>
            {/if}
            {#if offlineError}
              <p class="sheet-error" role="alert">{offlineError}</p>
            {/if}
            <ListRow
              title="Remove offline copy"
              subtitle={offlineSummary}
              onclick={onRequestRemoveOffline}
            >
              {#snippet leading()}<Icon name="trash" size="md" />{/snippet}
            </ListRow>
          {:else}
            <ListRow
              title={offline.isOffline ? 'Reconnect to save offline' : 'Save book offline'}
              disabled={offline.isOffline}
              onclick={onSaveOffline}
            >
              {#snippet leading()}<Icon name="download" size="md" />{/snippet}
            </ListRow>
            {#if offlineError}
              <p class="sheet-error" role="alert">{offlineError}</p>
            {/if}
          {/if}
        </div>
      </section>
    {/if}
  </div>
</Dialog>

<style>
  .sheet-groups {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }
  .sheet-group {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }
  .sheet-group-label {
    margin: 0;
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }
  .sheet-list {
    display: flex;
    flex-direction: column;
  }
  .offline-progress-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
  }
  .sheet-error {
    margin: var(--space-2) 0 0;
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }

  @media (min-width: 640px) {
    .more-mob-only,
    .sheet-group.more-mob-only {
      display: none;
    }
  }
</style>
