import type { ReaderFlow, ReaderMargins, ReaderSpread } from './readerTheme.ts';

export type TapZone = 'prev' | 'center' | 'next';

export interface FoliateLayoutAttrs {
  flow: ReaderFlow;
  'max-inline-size': string;
  'max-column-count': string;
  margin: string;
  gap: string;
}

export const EDGE_TAP_FRACTION = 0.22;
export const WIDE_SPREAD_MIN_WIDTH = 1080;

interface MarginPreset {
  narrowMargin: string;
  wideMargin: string;
  narrowGap: string;
  wideGap: string;
  singleInline: string;
  spreadInline: string;
}

const MARGIN_PRESETS: Record<ReaderMargins, MarginPreset> = {
  narrow: {
    narrowMargin: '8px',
    wideMargin: '14px',
    narrowGap: '2.5%',
    wideGap: '3%',
    singleInline: '820px',
    spreadInline: '640px',
  },
  medium: {
    narrowMargin: '14px',
    wideMargin: '22px',
    narrowGap: '4%',
    wideGap: '5%',
    singleInline: '720px',
    spreadInline: '580px',
  },
  wide: {
    narrowMargin: '24px',
    wideMargin: '36px',
    narrowGap: '7%',
    wideGap: '8%',
    singleInline: '640px',
    spreadInline: '520px',
  },
};

/**
 * Compute foliate-js Paginator layout attributes for the current viewport and reader preferences.
 * Full-bleed chrome lives outside `.r-stage` (as fixed overlays), so these margins only need
 * to provide clean typographic breathing room inside the reading canvas.
 */
export function computeFoliateLayoutAttrs(opts: {
  flow: ReaderFlow;
  margins: ReaderMargins;
  spread: ReaderSpread;
  viewportWidth: number;
  viewportHeight?: number;
}): FoliateLayoutAttrs {
  const narrow = opts.viewportWidth <= 640;
  const isLandscape =
    typeof opts.viewportHeight === 'number' && opts.viewportHeight > 0
      ? opts.viewportWidth > opts.viewportHeight
      : true;
  const useTwoPage =
    opts.flow === 'paginated' &&
    opts.spread === 'auto' &&
    opts.viewportWidth >= WIDE_SPREAD_MIN_WIDTH &&
    isLandscape;

  const preset = MARGIN_PRESETS[opts.margins] ?? MARGIN_PRESETS.medium;

  return {
    flow: opts.flow,
    'max-inline-size': useTwoPage ? preset.spreadInline : preset.singleInline,
    'max-column-count': useTwoPage ? '2' : '1',
    margin: narrow ? preset.narrowMargin : preset.wideMargin,
    gap: narrow ? preset.narrowGap : preset.wideGap,
  };
}

/**
 * Classify a viewport-relative tap X position into left edge, center, or right edge.
 * In scrolled mode or when coordinates are out of range, always falls back to `'center'`.
 */
export function classifyTapZone(opts: {
  clientX: number;
  stageLeft: number;
  stageWidth: number;
  paginated: boolean;
}): TapZone {
  if (!opts.paginated || !(opts.stageWidth > 0) || !Number.isFinite(opts.clientX)) {
    return 'center';
  }
  const ratio = (opts.clientX - opts.stageLeft) / opts.stageWidth;
  if (!Number.isFinite(ratio) || ratio < -0.05 || ratio > 1.05) {
    return 'center';
  }
  if (ratio < EDGE_TAP_FRACTION) return 'prev';
  if (ratio > 1 - EDGE_TAP_FRACTION) return 'next';
  return 'center';
}

export type ReaderTapAction =
  | 'dismiss-selection'
  | 'dismiss-overlays'
  | 'hide-chrome'
  | 'show-chrome'
  | 'turn-left'
  | 'turn-right';

/**
 * Decide how a clean single tap on the reader surface should behave:
 * - First dismiss any open sentence action bar or popover sheet.
 * - When chrome is visible, tapping anywhere on the page hides chrome cleanly.
 * - When chrome is hidden in paginated mode, left/right edge taps turn pages and center reveals chrome.
 */
export function resolveReaderTapAction(opts: {
  chromeHidden: boolean;
  hasSelection: boolean;
  hasTransientPopover: boolean;
  zone: TapZone;
  paginated: boolean;
}): ReaderTapAction {
  if (opts.hasSelection) return 'dismiss-selection';
  if (opts.hasTransientPopover) return 'dismiss-overlays';
  if (!opts.chromeHidden) return 'hide-chrome';
  if (opts.paginated) {
    if (opts.zone === 'prev') return 'turn-left';
    if (opts.zone === 'next') return 'turn-right';
  }
  return 'show-chrome';
}
