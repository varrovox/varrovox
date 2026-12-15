<script lang="ts">
  import { Icon, type IconName } from '../lib/ui';

  interface Props {
    showOfflineStatus: boolean;
    isOffline: boolean;
    hasActiveDownload: boolean;
    savingCompleted?: number;
    savingTotal?: number;
    hasActiveJob: boolean;
    activeJobLabel?: string;
    activeJobPct?: number;
    onOpenOffline: () => void;
    onOpenJobs: () => void;
  }

  let {
    showOfflineStatus,
    isOffline,
    hasActiveDownload,
    savingCompleted = 0,
    savingTotal = 0,
    hasActiveJob,
    activeJobLabel = '',
    activeJobPct = 0,
    onOpenOffline,
    onOpenJobs,
  }: Props = $props();

  let offlineIcon = $derived<IconName>(
    isOffline ? 'wifi-off' : hasActiveDownload ? 'download' : 'refresh'
  );

  let offlineText = $derived(
    isOffline
      ? 'Offline'
      : hasActiveDownload
        ? savingTotal > 0
          ? `Saving ${savingCompleted}/${savingTotal}`
          : 'Saving…'
        : 'Syncing'
  );

  let offlineAriaLabel = $derived(
    isOffline
      ? 'Offline — open saved offline books'
      : hasActiveDownload
        ? savingTotal > 0
          ? `Saving ${savingCompleted} of ${savingTotal} chapters — open saved offline books`
          : 'Saving offline — open saved offline books'
        : 'Syncing offline changes — open saved offline books'
  );

  let jobText = $derived(`${activeJobLabel || 'Working'} ${activeJobPct}%`);
  let jobAriaLabel = $derived(`${jobText} — open activity and jobs`);
</script>

{#if showOfflineStatus || hasActiveJob}
  <div class="qs-status-group">
    {#if showOfflineStatus}
      <button
        type="button"
        class="qs-status-btn"
        aria-label={offlineAriaLabel}
        title={offlineText}
        onclick={onOpenOffline}
      >
        <Icon name={offlineIcon} size="md" />
        <span class="qs-status-text">{offlineText}</span>
      </button>
    {/if}

    {#if hasActiveJob}
      <button
        type="button"
        class="qs-status-btn"
        aria-label={jobAriaLabel}
        title={jobText}
        onclick={onOpenJobs}
      >
        <Icon name="activity" size="md" />
        <span class="qs-status-text">{jobText}</span>
      </button>
    {/if}
  </div>
{/if}

<style>
  .qs-status-group {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    min-width: 0;
  }

  .qs-status-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }

  .qs-status-btn:active {
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    transform: scale(var(--press-scale));
  }

  .qs-status-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .qs-status-text {
    display: none;
  }

  @media (min-width: 640px) {
    .qs-status-btn {
      padding: 0 var(--space-3);
    }

    .qs-status-text {
      display: inline;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .qs-status-btn:hover {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qs-status-btn {
      transition-duration: 0.01ms;
    }

    .qs-status-btn:active {
      transform: none;
    }
  }
</style>
