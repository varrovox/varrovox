<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { fmtClock } from '../../lib/format';
  import { formatRemainingClock } from '../../lib/readerSync';
  import {
    createScrubberState,
    scrubAbort,
    scrubChange,
    scrubIgnoreChangeTimeout,
    scrubInput,
    scrubKeyDown,
    scrubLostCaptureOrBlur,
    scrubPointerCancel,
    scrubPointerDown,
    scrubPointerUp,
    type ScrubberTransition,
  } from '../../lib/scrubber';

  interface Props {
    currentSec: number;
    durationSec: number;
    playbackRate?: number;
    disabled?: boolean;
    label?: string;
    /** `stage` stacks timestamps below the track (full player); `docked` places them inline beside the track (reader bar). */
    variant?: 'stage' | 'docked';
    /** Changing this key (e.g., active chapter file) cancels any in-flight scrub without committing. */
    scrubKey?: string;
    onScrubStart?: () => void;
    onScrubPreview: (sec: number) => void;
    onScrubCommit: (sec: number) => void;
    onScrubCancel?: (restoreSec: number) => void;
  }

  let {
    currentSec,
    durationSec,
    playbackRate = 1,
    disabled = false,
    label = 'Playback position',
    variant = 'stage',
    scrubKey,
    onScrubStart,
    onScrubPreview,
    onScrubCommit,
    onScrubCancel,
  }: Props = $props();

  let rangeEl = $state<HTMLInputElement | null>(null);
  let sm = createScrubberState();
  let ignoreChangeTimer: ReturnType<typeof setTimeout> | null = null;
  let prevScrubKey: string | undefined = undefined;

  let safeDuration = $derived(Number.isFinite(durationSec) && durationSec > 0 ? durationSec : 0);
  let clampedSec = $derived(
    safeDuration > 0
      ? Math.max(0, Math.min(Number.isFinite(currentSec) ? currentSec : 0, safeDuration))
      : Math.max(0, Number.isFinite(currentSec) ? currentSec : 0)
  );
  let scrubPct = $derived(safeDuration > 0 ? Math.min(100, Math.max(0, (clampedSec / safeDuration) * 100)) : 0);
  let elapsedText = $derived(fmtClock(clampedSec));
  let remainingText = $derived(formatRemainingClock(clampedSec, safeDuration, playbackRate));
  let isRangeDisabled = $derived(disabled || safeDuration <= 0);

  function clearIgnoreTimer() {
    if (ignoreChangeTimer !== null) {
      clearTimeout(ignoreChangeTimer);
      ignoreChangeTimer = null;
    }
  }

  function apply(transition: ScrubberTransition) {
    sm = transition.state;
    for (const eff of transition.effects) {
      switch (eff.type) {
        case 'clearIgnoreChangeTimer':
          clearIgnoreTimer();
          break;
        case 'armIgnoreChangeTimer':
          clearIgnoreTimer();
          ignoreChangeTimer = setTimeout(() => {
            ignoreChangeTimer = null;
            sm = scrubIgnoreChangeTimeout(sm);
          }, 0);
          break;
        case 'syncDom':
          if (rangeEl) {
            const targetMax = safeDuration > 0 ? safeDuration : 1;
            rangeEl.value = String(Math.min(eff.sec, targetMax));
          }
          break;
        case 'start':
          onScrubStart?.();
          break;
        case 'preview':
          onScrubPreview(eff.sec);
          break;
        case 'commit':
          onScrubCommit(eff.sec);
          break;
        case 'cancel':
          onScrubCancel?.(eff.restoreSec);
          break;
      }
    }
  }

  // Re-sync the DOM input value whenever duration/max or currentSec updates while idle,
  // preventing the browser from leaving the thumb clamped at max=1 after opening at a saved position.
  $effect(() => {
    const el = rangeEl;
    const dur = safeDuration;
    const sec = clampedSec;
    if (!el || sm.dragging) return;
    const targetMax = dur > 0 ? dur : 1;
    const desired = String(Math.min(sec, targetMax));
    if (el.value !== desired) {
      el.value = desired;
    }
  });

  // Key-change abort contract: always close any open scrub session via onScrubCancel.
  $effect(() => {
    const key = scrubKey;
    if (prevScrubKey !== undefined && key !== prevScrubKey && (sm.dragging || sm.sessionOpen)) {
      const restore = untrack(() => clampedSec);
      untrack(() => apply(scrubAbort(sm, restore)));
    }
    prevScrubKey = key;
  });

  // Disabled transition abort contract: never strand a caller's scrubbing flag.
  $effect(() => {
    if (isRangeDisabled && (sm.dragging || sm.sessionOpen)) {
      untrack(() => apply(scrubAbort(sm, sm.preDragSec)));
    }
  });

  onDestroy(() => {
    clearIgnoreTimer();
    if (sm.sessionOpen) {
      apply(scrubAbort(sm, sm.preDragSec));
    }
  });

  function handlePointerDown(e: PointerEvent) {
    if (isRangeDisabled || !e.isPrimary || e.button !== 0) return;
    apply(scrubPointerDown(sm, e.pointerId, clampedSec));
  }

  function handleInput(e: Event) {
    if (isRangeDisabled) return;
    const val = Number((e.currentTarget as HTMLInputElement).value);
    if (!Number.isFinite(val)) return;
    apply(scrubInput(sm, val, clampedSec));
  }

  function handlePointerUp(e: PointerEvent) {
    apply(scrubPointerUp(sm, e.pointerId));
  }

  function handleChange(e: Event) {
    if (isRangeDisabled) return;
    const val = Number((e.currentTarget as HTMLInputElement).value);
    if (!Number.isFinite(val)) return;
    apply(scrubChange(sm, val));
  }

  function handlePointerCancel(e: PointerEvent) {
    apply(scrubPointerCancel(sm, e.pointerId));
  }

  function handleLostCaptureOrBlur() {
    apply(scrubLostCaptureOrBlur(sm));
  }

  function handleKeyDown(e: KeyboardEvent) {
    if (isRangeDisabled) return;
    if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      e.preventDefault();
      e.stopPropagation();
      const delta = e.key === 'ArrowRight' ? 5 : -5;
      const next = Math.max(0, Math.min(safeDuration, clampedSec + delta));
      apply(scrubKeyDown(sm, next));
      return;
    }
    apply(scrubKeyDown(sm, null));
  }
</script>

<svelte:window onpointerup={handlePointerUp} onpointercancel={handlePointerCancel} />

<div class={['ps-scrub', variant === 'docked' && 'ps-scrub-docked']}>
  {#if variant === 'docked'}
    <span class="ps-time ps-time-start" aria-hidden="true">{elapsedText}</span>
  {/if}
  <input
    bind:this={rangeEl}
    type="range"
    class="ps-range"
    min={0}
    max={safeDuration > 0 ? safeDuration : 1}
    step={0.25}
    value={clampedSec}
    disabled={disabled || safeDuration <= 0}
    style={`--scrub-pct: ${scrubPct}%`}
    aria-label={label}
    aria-valuemin={0}
    aria-valuemax={Math.round(safeDuration)}
    aria-valuenow={Math.round(clampedSec)}
    aria-valuetext={`${elapsedText} of ${fmtClock(safeDuration)}`}
    onpointerdown={handlePointerDown}
    onlostpointercapture={handleLostCaptureOrBlur}
    onblur={handleLostCaptureOrBlur}
    oninput={handleInput}
    onchange={handleChange}
    onkeydown={handleKeyDown}
  />
  {#if variant === 'docked'}
    <span class="ps-time ps-time-end" aria-hidden="true">{remainingText}</span>
  {:else}
    <div class="ps-times" aria-hidden="true">
      <span class="ps-time ps-time-start">{elapsedText}</span>
      <span class="ps-time ps-time-end">{remainingText}</span>
    </div>
  {/if}
</div>

<style>
  .ps-scrub {
    width: 100%;
    display: flex;
    flex-direction: column;
  }

  .ps-scrub-docked {
    flex-direction: row;
    align-items: center;
    gap: var(--space-2);
  }

  .ps-scrub-docked .ps-range {
    flex: 1;
    min-width: 0;
  }

  .ps-scrub-docked .ps-time {
    min-width: var(--space-10);
  }

  /* Native range slider styled strictly on Quiet Shelf tokens.
     Amber (--color-narrator) marks narrator position only.
     touch-action: pan-y lets horizontal drags belong to the slider while vertical drags scroll. */
  .ps-range {
    appearance: none;
    -webkit-appearance: none;
    width: 100%;
    height: var(--tap-min);
    margin: 0;
    padding: 0;
    background: transparent;
    cursor: pointer;
    touch-action: pan-y;
  }

  .ps-range:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .ps-range:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ps-range::-webkit-slider-runnable-track {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: linear-gradient(
      to right,
      var(--color-narrator) 0%,
      var(--color-narrator) var(--scrub-pct, 0%),
      var(--color-narrator-track) var(--scrub-pct, 0%),
      var(--color-narrator-track) 100%
    );
  }

  .ps-range::-webkit-slider-thumb {
    -webkit-appearance: none;
    appearance: none;
    width: var(--space-4);
    height: var(--space-4);
    margin-top: calc((var(--space-4) - var(--bar-height)) / -2);
    border-radius: var(--radius-lg);
    background: var(--color-narrator);
    border: var(--border-indicator) solid var(--color-bg);
    transition: transform var(--duration-press) var(--ease-out);
  }

  .ps-range:active:not(:disabled)::-webkit-slider-thumb {
    transform: scale(var(--hover-cover-scale));
  }

  .ps-range::-moz-range-track {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-narrator-track);
  }

  .ps-range::-moz-range-progress {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-narrator);
  }

  .ps-range::-moz-range-thumb {
    width: var(--space-4);
    height: var(--space-4);
    border-radius: var(--radius-lg);
    background: var(--color-narrator);
    border: var(--border-indicator) solid var(--color-bg);
    transition: transform var(--duration-press) var(--ease-out);
  }

  .ps-times {
    margin-top: calc(var(--space-2) * -1);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .ps-time {
    min-width: var(--space-14);
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
    white-space: nowrap;
  }

  .ps-time-start {
    text-align: left;
  }

  .ps-time-end {
    text-align: right;
  }

  @media (prefers-reduced-motion: reduce) {
    .ps-range::-webkit-slider-thumb,
    .ps-range::-moz-range-thumb {
      transition-duration: 0.01ms;
    }

    .ps-range:active:not(:disabled)::-webkit-slider-thumb {
      transform: none;
    }
  }
</style>
