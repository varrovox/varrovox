<script lang="ts">
  import { pushBackLayer } from '../../lib/backStack';
  import {
    PLAYER_SPEED_FINE_STEP,
    PLAYER_SPEED_MAX,
    PLAYER_SPEED_MIN,
    PLAYER_SPEED_STEPS,
    clampPlaybackRate,
    formatSpeed,
    stepPlaybackRate,
  } from '../../lib/player';
  import { Button, Dialog, RadioList, type RadioOption } from '../../lib/ui';

  interface Props {
    open?: boolean;
    rate: number;
    steps?: readonly number[];
    onSelect: (rate: number) => void;
  }

  let {
    open = $bindable(false),
    rate,
    steps = PLAYER_SPEED_STEPS,
    onSelect,
  }: Props = $props();

  $effect(() => {
    if (!open) return;
    return pushBackLayer(() => (open = false));
  });

  let safeRate = $derived(clampPlaybackRate(rate));
  let matchedStep = $derived(steps.find((s) => Math.abs(s - safeRate) < 0.001) ?? null);
  let canDecrease = $derived(safeRate > PLAYER_SPEED_MIN + 0.001);
  let canIncrease = $derived(safeRate < PLAYER_SPEED_MAX - 0.001);
  let isCustomSpeed = $derived(Math.abs(safeRate - 1.0) > 0.001);

  let options = $derived.by<readonly RadioOption[]>(() =>
    steps.map((step) => ({
      value: String(step),
      label: formatSpeed(step),
      hint: step === 1 ? 'Normal' : undefined,
    }))
  );

  let currentValue = $derived(matchedStep !== null ? String(matchedStep) : '');

  function handlePresetChange(val: string) {
    const num = Number(val);
    if (Number.isFinite(num)) {
      onSelect(clampPlaybackRate(num));
      open = false;
    }
  }

  function nudge(delta: number) {
    onSelect(stepPlaybackRate(safeRate, delta));
  }
</script>

<Dialog bind:open title="Playback speed">
  <div class="speed-stepper" role="group" aria-label="Fine-tune playback speed">
    <button
      type="button"
      class="speed-step-btn"
      disabled={!canDecrease}
      aria-label={`Slower by ${PLAYER_SPEED_FINE_STEP}×`}
      onclick={() => nudge(-PLAYER_SPEED_FINE_STEP)}
    >
      −
    </button>
    <div class="speed-readout">
      <span class="speed-value" aria-live="polite">{formatSpeed(safeRate)}</span>
      {#if isCustomSpeed}
        <button
          type="button"
          class="speed-reset"
          onclick={() => onSelect(1.0)}
        >
          Reset to 1×
        </button>
      {:else}
        <span class="speed-caption">Normal speed</span>
      {/if}
    </div>
    <button
      type="button"
      class="speed-step-btn"
      disabled={!canIncrease}
      aria-label={`Faster by ${PLAYER_SPEED_FINE_STEP}×`}
      onclick={() => nudge(PLAYER_SPEED_FINE_STEP)}
    >
      +
    </button>
  </div>

  <RadioList
    legend="Speed presets"
    hideLegend
    {options}
    value={currentValue}
    onchange={handlePresetChange}
  />

  {#snippet footer()}
    <Button variant="primary" onclick={() => (open = false)}>Done</Button>
  {/snippet}
</Dialog>

<style>
  .speed-stepper {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    padding-bottom: var(--space-4);
    margin-bottom: var(--space-2);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .speed-step-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border: var(--border-hairline) solid var(--color-line-strong);
    border-radius: var(--radius-md);
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    font-family: var(--font-mono);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: 1;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }

  .speed-step-btn:active:not(:disabled) {
    transform: scale(var(--press-scale));
  }

  .speed-step-btn:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .speed-step-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .speed-readout {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--space-1);
    min-width: 0;
  }

  .speed-value {
    font-family: var(--font-mono);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    font-variant-numeric: tabular-nums;
    line-height: var(--leading-tight);
    color: var(--color-ink);
  }

  .speed-caption {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    line-height: var(--leading-snug);
  }

  .speed-reset {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-height: var(--tap-min);
    margin: calc(var(--space-2) * -1) 0;
    padding: 0 var(--space-2);
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    text-decoration: underline;
    text-underline-offset: var(--underline-offset);
    cursor: pointer;
    touch-action: manipulation;
  }

  .speed-reset:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  @media (hover: hover) and (pointer: fine) {
    .speed-step-btn:hover:not(:disabled) {
      background: var(--color-surface);
      border-color: var(--color-ink);
    }

    .speed-reset:hover {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .speed-step-btn {
      transition-duration: 0.01ms;
    }
    .speed-step-btn:active:not(:disabled) {
      transform: none;
    }
  }
</style>
