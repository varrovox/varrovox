import { PLAYER_SPEED_MAX, PLAYER_SPEED_MIN } from './audioClips.ts';

export type ReaderTheme = 'auto' | 'light' | 'sepia' | 'ink';
export type ReaderFlow = 'paginated' | 'scrolled';
export type ReaderFontChoice = 'serif' | 'sans' | 'publisher';
export type ReaderMargins = 'narrow' | 'medium' | 'wide';
export type ReaderSpread = 'auto' | 'single';

export interface ReaderPrefs {
  theme: ReaderTheme;
  flow: ReaderFlow;
  font: ReaderFontChoice;
  margins: ReaderMargins;
  spread: ReaderSpread;
  fontSize: number;
  lineHeight: number;
  autoFollow: boolean;
  playbackRate: number;
}

export interface ReaderContentPalette {
  bg: string;
  ink: string;
  inkTertiary: string;
  selection: string;
  narratorWash: string;
  hlYellowBg: string;
  hlYellowLine: string;
  hlGreenBg: string;
  hlGreenLine: string;
  hlBlueBg: string;
  hlBlueLine: string;
  danger: string;
  fontSans: string;
  fontSerif: string;
}

export const READER_THEME_OPTIONS: ReadonlyArray<{ value: ReaderTheme; label: string }> = [
  { value: 'auto', label: 'Auto' },
  { value: 'light', label: 'Light' },
  { value: 'sepia', label: 'Sepia' },
  { value: 'ink', label: 'Dark' },
];

export const READER_PREFS_KEY = 'varrovox_reader_prefs_v1';
export const LEGACY_READER_PREFS_KEY = 'e2a_reader_prefs_v1';

export function defaultReaderPrefs(): ReaderPrefs {
  return {
    theme: 'auto',
    flow: 'paginated',
    font: 'serif',
    margins: 'medium',
    spread: 'auto',
    fontSize: 110,
    lineHeight: 1.7,
    autoFollow: true,
    playbackRate: 1.0,
  };
}

function normalizeReaderTheme(raw: unknown): ReaderTheme {
  if (raw === 'auto' || raw === 'light' || raw === 'sepia' || raw === 'ink') return raw;
  if (raw === 'dark') return 'ink';
  return 'auto';
}

export function normalizeReaderPrefs(raw: unknown): ReaderPrefs {
  const base = defaultReaderPrefs();
  if (!raw || typeof raw !== 'object') return base;
  const obj = raw as Record<string, unknown>;
  const flow: ReaderFlow = obj.flow === 'scrolled' ? 'scrolled' : 'paginated';
  const font: ReaderFontChoice =
    obj.font === 'sans' || obj.font === 'publisher' ? obj.font : 'serif';
  const margins: ReaderMargins =
    obj.margins === 'narrow' || obj.margins === 'wide' ? obj.margins : 'medium';
  const spread: ReaderSpread = obj.spread === 'single' ? 'single' : 'auto';
  const fontSize =
    typeof obj.fontSize === 'number' && Number.isFinite(obj.fontSize)
      ? Math.max(85, Math.min(150, Math.round(obj.fontSize)))
      : base.fontSize;
  const lineHeight =
    typeof obj.lineHeight === 'number' && Number.isFinite(obj.lineHeight)
      ? Math.max(1.3, Math.min(2.1, Math.round(obj.lineHeight * 10) / 10))
      : base.lineHeight;
  const autoFollow = typeof obj.autoFollow === 'boolean' ? obj.autoFollow : base.autoFollow;
  const playbackRate =
    typeof obj.playbackRate === 'number' &&
    Number.isFinite(obj.playbackRate) &&
    obj.playbackRate >= PLAYER_SPEED_MIN &&
    obj.playbackRate <= PLAYER_SPEED_MAX
      ? obj.playbackRate
      : base.playbackRate;
  return {
    theme: normalizeReaderTheme(obj.theme),
    flow,
    font,
    margins,
    spread,
    fontSize,
    lineHeight,
    autoFollow,
    playbackRate,
  };
}

/**
 * Map a ReaderTheme preference to the CSS theme-scope class placed on `.reader-shell`.
 * `auto` returns `''` so the shell inherits `:root` + `@media (prefers-color-scheme: dark)`.
 */
export function themeScopeClass(theme: ReaderTheme): string {
  if (theme === 'light') return 'theme-light';
  if (theme === 'sepia') return 'theme-sepia';
  if (theme === 'ink') return 'theme-dark';
  return '';
}

/**
 * Read every EPUB iframe content colour directly from computed CSS custom properties on
 * the themed reader shell element so no second colour table exists in script.
 */
export function readContentPaletteFromStyle(
  getPropertyValue: (prop: string) => string
): ReaderContentPalette {
  const get = (name: string) => getPropertyValue(name).trim();
  return {
    bg: get('--color-bg'),
    ink: get('--color-ink'),
    inkTertiary: get('--color-ink-tertiary') || get('--color-ink'),
    selection: get('--color-selection'),
    narratorWash: get('--color-narrator-wash'),
    hlYellowBg: get('--color-hl-yellow-bg'),
    hlYellowLine: get('--color-hl-yellow-line'),
    hlGreenBg: get('--color-hl-green-bg'),
    hlGreenLine: get('--color-hl-green-line'),
    hlBlueBg: get('--color-hl-blue-bg'),
    hlBlueLine: get('--color-hl-blue-line'),
    danger: get('--color-danger'),
    fontSans: get('--font-sans'),
    fontSerif: get('--font-serif'),
  };
}

export function buildReaderContentCSS(
  prefs: Pick<ReaderPrefs, 'font' | 'fontSize' | 'lineHeight'>,
  palette: ReaderContentPalette
): string {
  const basePx = ((16 * prefs.fontSize) / 100).toFixed(1);
  const fontFamily =
    prefs.font === 'serif'
      ? palette.fontSerif
      : prefs.font === 'sans'
        ? palette.fontSans
        : '';
  const fontOverride = fontFamily
    ? `body, p, div, span, li, blockquote, td, dt, dd, h1, h2, h3, h4, h5, h6 { font-family: ${fontFamily} !important; }`
    : '';
  return `
      html {
        --theme-bg-color: ${palette.bg};
        background: ${palette.bg} !important;
        color: ${palette.ink} !important;
        font-size: ${basePx}px !important;
      }
      body {
        background: ${palette.bg} !important;
        color: ${palette.ink} !important;
        font-size: 1rem !important;
        line-height: ${prefs.lineHeight} !important;
      }
      ${fontOverride}
      p, div, li, blockquote, td, dt, dd, span {
        color: inherit !important;
        font-size: 1rem !important;
        line-height: ${prefs.lineHeight} !important;
      }
      h1, .h1, .ct, .cn { font-size: 1.55rem !important; line-height: 1.3 !important; }
      h2, .h2, .cst { font-size: 1.3rem !important; line-height: 1.35 !important; }
      h3, .h3 { font-size: 1.15rem !important; line-height: 1.4 !important; }
      h1 span, h2 span, h3 span, .h1 span, .h2 span, .h3 span, .ct span, .cn span, .cst span {
        font-size: inherit !important;
        line-height: inherit !important;
      }
      /* Fix legacy EPUB2 headings that split lines into adjacent <strong> tags with no space */
      h1 strong + strong::before, h2 strong + strong::before, h3 strong + strong::before,
      .h1 strong + strong::before, .h2 strong + strong::before, .h3 strong + strong::before {
        content: " ";
      }
      sup, sub, sup span, sub span { font-size: 0.72rem !important; line-height: 1 !important; }
      small { font-size: 0.85em !important; }
      a { color: ${palette.ink} !important; text-decoration: underline; text-underline-offset: 2px; }
      img, svg { max-width: 100% !important; height: auto !important; }
      span[id^="p"] {
        border-radius: 3px;
        -webkit-touch-callout: none;
        transition: background 0.12s ease;
      }
      span[id^="p"].vv-selected {
        background: ${palette.selection};
        box-shadow: 0 0 0 2px ${palette.selection};
      }
      span[id^="p"].vv-hl-amber {
        background: ${palette.hlYellowBg};
        border-bottom: 1.5px solid ${palette.hlYellowLine};
      }
      span[id^="p"].vv-hl-green {
        background: ${palette.hlGreenBg};
        border-bottom: 1.5px solid ${palette.hlGreenLine};
      }
      span[id^="p"].vv-hl-blue {
        background: ${palette.hlBlueBg};
        border-bottom: 1.5px solid ${palette.hlBlueLine};
      }
      span[id^="p"].vv-bookmark {
        border-left: 2.5px solid ${palette.ink};
        padding-left: 4px;
        border-radius: 0 3px 3px 0;
        text-decoration: underline dotted ${palette.inkTertiary};
        text-decoration-thickness: 1.5px;
        text-underline-offset: 4px;
      }
      span[id^="p"].vv-active {
        background: ${palette.narratorWash} !important;
        box-shadow: 0 0 0 2px ${palette.narratorWash};
      }
      span[id^="p"].vv-selected.vv-hl-amber,
      span[id^="p"].vv-selected.vv-hl-green,
      span[id^="p"].vv-selected.vv-hl-blue,
      span[id^="p"].vv-selected.vv-bookmark,
      span[id^="p"].vv-selected.vv-active {
        box-shadow: 0 0 0 1.5px ${palette.inkTertiary};
      }
      .vv-flag     { text-decoration: wavy underline ${palette.danger}; text-underline-offset: 3px; }
    `;
}
