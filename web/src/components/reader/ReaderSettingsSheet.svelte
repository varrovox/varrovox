<script lang="ts">
  import {
    READER_THEME_OPTIONS,
    type ReaderFlow,
    type ReaderFontChoice,
    type ReaderMargins,
    type ReaderPrefs,
    type ReaderTheme,
  } from '../../lib/readerTheme';
  import { Dialog, RadioList, ToggleRow, type RadioOption } from '../../lib/ui';

  interface Props {
    open?: boolean;
    prefs: ReaderPrefs;
  }

  let { open = $bindable(false), prefs = $bindable() }: Props = $props();

  const LAYOUT_OPTIONS: readonly RadioOption[] = [
    { value: 'paginated', label: 'Paginated' },
    { value: 'scrolled', label: 'Scrolled' },
  ];

  const FONT_OPTIONS: readonly RadioOption[] = [
    { value: 'serif', label: 'Serif' },
    { value: 'sans', label: 'Sans' },
    { value: 'publisher', label: 'Publisher' },
  ];

  const MARGIN_OPTIONS: readonly RadioOption[] = [
    { value: 'narrow', label: 'Narrow' },
    { value: 'medium', label: 'Medium' },
    { value: 'wide', label: 'Wide' },
  ];

  let fontSizePct = $derived(Math.min(100, Math.max(0, ((prefs.fontSize - 85) / (150 - 85)) * 100)));
  let lineHeightPct = $derived(Math.min(100, Math.max(0, ((prefs.lineHeight - 1.3) / (2.1 - 1.3)) * 100)));
</script>

<Dialog bind:open title="Appearance" placement="end" scrim="none">
  <div class="appear-body">
    <RadioList
      legend="Theme"
      layout="inline"
      options={READER_THEME_OPTIONS}
      value={prefs.theme}
      onchange={(val) => (prefs.theme = val as ReaderTheme)}
    />
    <RadioList
      legend="Layout"
      layout="inline"
      options={LAYOUT_OPTIONS}
      value={prefs.flow}
      onchange={(val) => (prefs.flow = val as ReaderFlow)}
    />
    <RadioList
      legend="Font"
      layout="inline"
      options={FONT_OPTIONS}
      value={prefs.font}
      onchange={(val) => (prefs.font = val as ReaderFontChoice)}
    />
    <RadioList
      legend="Margins"
      layout="inline"
      options={MARGIN_OPTIONS}
      value={prefs.margins}
      onchange={(val) => (prefs.margins = val as ReaderMargins)}
    />
    {#if prefs.flow === 'paginated'}
      <ToggleRow
        label="Two-page spread"
        hint="Side by side on wide screens"
        checked={prefs.spread === 'auto'}
        controlled
        onchange={(on) => (prefs.spread = on ? 'auto' : 'single')}
      />
    {/if}
    <div class="appear-slider">
      <div class="appear-slider-head">
        <label for="reader-size-range" class="appear-slider-lbl">Size</label>
        <span class="appear-slider-val" aria-hidden="true">{prefs.fontSize}%</span>
      </div>
      <input
        id="reader-size-range"
        class="neutral-range"
        type="range"
        min="85"
        max="150"
        step="5"
        bind:value={prefs.fontSize}
        aria-valuetext={`${prefs.fontSize} percent`}
        style={`--pct: ${fontSizePct}%`}
      />
    </div>
    <div class="appear-slider">
      <div class="appear-slider-head">
        <label for="reader-lh-range" class="appear-slider-lbl">Line spacing</label>
        <span class="appear-slider-val" aria-hidden="true">{prefs.lineHeight.toFixed(1)}</span>
      </div>
      <input
        id="reader-lh-range"
        class="neutral-range"
        type="range"
        min="1.3"
        max="2.1"
        step="0.1"
        bind:value={prefs.lineHeight}
        aria-valuetext={`${prefs.lineHeight.toFixed(1)}`}
        style={`--pct: ${lineHeightPct}%`}
      />
    </div>
  </div>
</Dialog>

<style>
  .appear-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }
  .appear-slider {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }
  .appear-slider-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }
  .appear-slider-lbl {
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }
  .appear-slider-val {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }
  .neutral-range {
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
  .neutral-range:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }
  .neutral-range::-webkit-slider-runnable-track {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: linear-gradient(
      to right,
      var(--color-ink) 0%,
      var(--color-ink) var(--pct, 0%),
      var(--color-line) var(--pct, 0%),
      var(--color-line) 100%
    );
  }
  .neutral-range::-webkit-slider-thumb {
    -webkit-appearance: none;
    appearance: none;
    width: var(--space-4);
    height: var(--space-4);
    margin-top: calc((var(--space-4) - var(--bar-height)) / -2);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-surface);
  }
  .neutral-range::-moz-range-track {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-line);
  }
  .neutral-range::-moz-range-progress {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-ink);
  }
  .neutral-range::-moz-range-thumb {
    width: var(--space-4);
    height: var(--space-4);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-surface);
  }
</style>
