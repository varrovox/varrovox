<script lang="ts">
  import type { Snippet } from 'svelte';
  import { Icon } from '../../lib/ui';

  interface Props {
    playing: boolean;
    busy?: boolean;
    /** Optional accessible label override for the primary play/pause control. */
    playLabel?: string;
    /** Optional visible text beside the play icon (e.g. "Generate" on unrendered reader chapters). */
    playText?: string;
    /** `stage` uses a 56px play button for the full player; `docked` uses a 44px compact row for the reader bar. */
    variant?: 'stage' | 'docked';
    /** Hide previous/next chapter buttons when space is reserved for leading/trailing controls (e.g. reader mobile bar). */
    showChapterButtons?: boolean;
    backSeconds?: number;
    forwardSeconds?: number;
    canPrevChapter?: boolean;
    canNextChapter?: boolean;
    disabled?: boolean;
    /** Disables Back/Forward skip buttons independently (e.g. reader chapters without audio, where Generate stays enabled). */
    skipDisabled?: boolean;
    onPrevChapter?: () => void;
    onSkipBack: () => void;
    onTogglePlay: () => void;
    onSkipForward: () => void;
    onNextChapter?: () => void;
    leading?: Snippet;
    trailing?: Snippet;
    extra?: Snippet;
  }

  let {
    playing,
    busy = false,
    playLabel,
    playText = '',
    variant = 'stage',
    showChapterButtons = true,
    backSeconds = 15,
    forwardSeconds = 30,
    canPrevChapter = true,
    canNextChapter = true,
    disabled = false,
    skipDisabled = false,
    onPrevChapter,
    onSkipBack,
    onTogglePlay,
    onSkipForward,
    onNextChapter,
    leading,
    trailing,
    extra,
  }: Props = $props();

  let resolvedPlayLabel = $derived(
    playLabel ?? (playing ? 'Pause' : busy ? 'Loading audio' : playText || 'Play')
  );
</script>

<div class={['tc-wrap', variant === 'docked' && 'tc-wrap-docked']}>
  <div class="tc-row" role="group" aria-label="Playback controls">
    {#if leading}
      {@render leading()}
    {/if}

    {#if showChapterButtons && onPrevChapter}
      <button
        type="button"
        class="tc-btn tc-ch-btn"
        disabled={disabled || !canPrevChapter}
        aria-label="Previous chapter"
        title="Previous chapter"
        onclick={onPrevChapter}
      >
        <Icon name="skip-back" size={variant === 'docked' ? 'md' : 'lg'} />
      </button>
    {/if}

    <button
      type="button"
      class="tc-btn tc-skip-btn"
      disabled={disabled || skipDisabled}
      aria-label={`Back ${backSeconds} seconds`}
      title={`Back ${backSeconds} seconds`}
      onclick={onSkipBack}
    >
      <Icon name="rewind" size="md" />
      <span class="tc-skip-num" aria-hidden="true">{backSeconds}</span>
    </button>

    <button
      type="button"
      class={[
        'tc-play',
        variant === 'docked' && 'tc-play-docked',
        Boolean(playText && !playing && !busy) && 'tc-play-labeled',
        { 'is-busy': busy },
      ]}
      {disabled}
      aria-label={resolvedPlayLabel}
      aria-busy={busy ? 'true' : undefined}
      title={resolvedPlayLabel}
      onclick={onTogglePlay}
    >
      {#if busy}
        <span class="tc-spinner" aria-hidden="true"></span>
      {:else if playing}
        <Icon name="pause" size={variant === 'docked' ? 'md' : 'lg'} />
      {:else}
        <Icon name="play" size={variant === 'docked' ? 'md' : 'lg'} />
        {#if playText}
          <span class="tc-play-text">{playText}</span>
        {/if}
      {/if}
    </button>

    <button
      type="button"
      class="tc-btn tc-skip-btn"
      disabled={disabled || skipDisabled}
      aria-label={`Forward ${forwardSeconds} seconds`}
      title={`Forward ${forwardSeconds} seconds`}
      onclick={onSkipForward}
    >
      <Icon name="fast-forward" size="md" />
      <span class="tc-skip-num" aria-hidden="true">{forwardSeconds}</span>
    </button>

    {#if showChapterButtons && onNextChapter}
      <button
        type="button"
        class="tc-btn tc-ch-btn"
        disabled={disabled || !canNextChapter}
        aria-label="Next chapter"
        title="Next chapter"
        onclick={onNextChapter}
      >
        <Icon name="skip-forward" size={variant === 'docked' ? 'md' : 'lg'} />
      </button>
    {/if}

    {#if trailing}
      {@render trailing()}
    {/if}
  </div>

  {#if extra}
    <div class="tc-extra">
      {@render extra()}
    </div>
  {/if}
</div>

<style>
  .tc-wrap {
    width: 100%;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--space-3);
  }

  .tc-row {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
  }

  .tc-btn {
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      background var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out),
      opacity var(--duration-press) var(--ease-out);
  }

  .tc-skip-btn {
    flex-direction: column;
    gap: 0;
  }

  .tc-skip-num {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-secondary);
  }

  .tc-btn:active:not(:disabled) {
    background: var(--color-surface-subtle);
    transform: scale(var(--press-scale));
  }

  .tc-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .tc-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  /* Primary transport control — largest button, neutral ink (never amber). */
  .tc-play {
    width: var(--space-14);
    height: var(--space-14);
    flex-shrink: 0;
    border: var(--border-hairline) solid var(--color-btn-bg);
    border-radius: var(--radius-lg);
    background: var(--color-btn-bg);
    color: var(--color-btn-ink);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out),
      opacity var(--duration-press) var(--ease-out);
  }

  .tc-wrap-docked {
    width: auto;
    gap: var(--space-1);
  }

  .tc-wrap-docked .tc-row {
    gap: var(--space-1);
  }

  .tc-wrap-docked .tc-ch-btn {
    display: none;
  }

  .tc-play-docked {
    min-width: var(--tap-min);
    width: var(--tap-min);
    height: var(--tap-min);
    border-radius: var(--radius-md);
  }

  .tc-play-labeled {
    width: auto;
    padding: 0 var(--space-3);
    gap: var(--space-2);
  }

  .tc-play-text {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: 1;
    white-space: nowrap;
  }

  .tc-play:active:not(:disabled) {
    transform: scale(var(--press-scale));
    opacity: var(--opacity-press);
  }

  .tc-play:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .tc-play:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .tc-play.is-busy {
    opacity: var(--opacity-press);
  }

  .tc-spinner {
    width: var(--icon-lg);
    height: var(--icon-lg);
    border: var(--border-indicator) solid currentColor;
    border-right-color: transparent;
    border-radius: var(--radius-lg);
    animation: tc-spin calc(var(--duration-ui) * 4) linear infinite;
  }

  @keyframes tc-spin {
    to {
      transform: rotate(360deg);
    }
  }

  .tc-extra {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
    flex-wrap: wrap;
  }

  @media (min-width: 640px) {
    .tc-row {
      gap: var(--space-3);
    }

    .tc-wrap-docked .tc-row {
      gap: var(--space-1);
    }

    .tc-wrap-docked .tc-ch-btn {
      display: inline-flex;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .tc-btn:hover:not(:disabled) {
      background: var(--color-surface-subtle);
    }

    .tc-play:hover:not(:disabled) {
      background: var(--color-btn-bg-hover);
      border-color: var(--color-btn-bg-hover);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .tc-btn,
    .tc-play {
      transition-duration: 0.01ms;
    }

    .tc-btn:active:not(:disabled),
    .tc-play:active:not(:disabled) {
      transform: none;
    }

    .tc-spinner {
      animation: none;
      border-right-color: currentColor;
      border-style: dashed;
    }
  }
</style>
