import test from 'node:test';
import assert from 'node:assert/strict';

import {
  READER_THEME_OPTIONS,
  buildReaderContentCSS,
  defaultReaderPrefs,
  normalizeReaderPrefs,
  normalizeReaderTheme,
  readContentPaletteFromStyle,
  themeScopeClass,
} from '../src/lib/readerTheme.ts';

test('reader theme defaults to auto, preserves stored ink/sepia/light, and maps scope classes cleanly', () => {
  const def = defaultReaderPrefs();
  assert.equal(def.theme, 'auto');
  assert.equal(themeScopeClass('auto'), '');
  assert.equal(themeScopeClass('light'), 'theme-light');
  assert.equal(themeScopeClass('sepia'), 'theme-sepia');
  assert.equal(themeScopeClass('ink'), 'theme-dark');

  assert.equal(normalizeReaderTheme('ink'), 'ink');
  assert.equal(normalizeReaderTheme('sepia'), 'sepia');
  assert.equal(normalizeReaderTheme('light'), 'light');
  assert.equal(normalizeReaderTheme('auto'), 'auto');
  assert.equal(normalizeReaderTheme('unknown'), 'auto');

  const darkOpt = READER_THEME_OPTIONS.find((o) => o.value === 'ink');
  assert.equal(darkOpt?.label, 'Dark');

  // Legacy stored ink preference keeps working unchanged
  const legacy = normalizeReaderPrefs({ theme: 'ink', flow: 'scrolled', font: 'sans', fontSize: 125, lineHeight: 1.8 });
  assert.equal(legacy.theme, 'ink');
  assert.equal(legacy.flow, 'scrolled');
  assert.equal(legacy.font, 'sans');
  assert.equal(legacy.fontSize, 125);
  assert.equal(legacy.lineHeight, 1.8);
});

test('buildReaderContentCSS uses computed tokens for page, narrator wash, yellow highlight, neutral links/selection, and danger flag', () => {
  const fakeTokens: Record<string, string> = {
    '--color-bg': '#f6eedc',
    '--color-ink': '#2c2419',
    '--color-ink-tertiary': '#6b5f4c',
    '--color-selection': 'rgba(44, 36, 25, 0.12)',
    '--color-narrator-wash': 'rgba(218, 145, 32, 0.28)',
    '--color-hl-yellow-bg': 'rgba(246, 236, 70, 0.48)',
    '--color-hl-yellow-line': 'rgba(166, 146, 8, 0.72)',
    '--color-hl-green-bg': 'rgba(52, 180, 112, 0.24)',
    '--color-hl-green-line': 'rgba(28, 134, 78, 0.65)',
    '--color-hl-blue-bg': 'rgba(68, 140, 230, 0.22)',
    '--color-hl-blue-line': 'rgba(42, 106, 194, 0.65)',
    '--color-danger': '#a3271b',
    '--font-sans': 'sans-stack',
    '--font-serif': 'serif-stack',
  };
  const palette = readContentPaletteFromStyle((name) => fakeTokens[name] || '');
  const css = buildReaderContentCSS({ font: 'serif', fontSize: 110, lineHeight: 1.7 }, palette);

  assert.ok(css.includes('--theme-bg-color: #f6eedc;'));
  assert.ok(css.includes('background: #f6eedc !important;'));
  assert.ok(css.includes('color: #2c2419 !important;'));
  assert.ok(css.includes('a { color: #2c2419 !important;'));
  assert.ok(!css.includes('outline:'), 'selected sentence must use a quiet neutral wash/ring, not per-line outlines');
  assert.ok(css.includes('wavy underline #a3271b'));
  assert.ok(!css.includes('#e8a848'), 'selected ring and links must not use amber');
  assert.ok(!css.includes('#d89638'), 'links must not use amber');

  // Hover wash is gated behind @media (hover: hover) so touch taps never stick hover styling
  const hoverMediaIdx = css.indexOf('@media (hover: hover)');
  const hoverRuleIdx = css.indexOf('span[id^="p"]:hover');
  const selectedIdx = css.indexOf('span[id^="p"].vv-selected {');
  const hlAmberIdx = css.indexOf('span[id^="p"].vv-hl-amber {');
  const hlGreenIdx = css.indexOf('span[id^="p"].vv-hl-green {');
  const hlBlueIdx = css.indexOf('span[id^="p"].vv-hl-blue {');
  const activeIdx = css.indexOf('span[id^="p"].vv-active {');
  const comboRingIdx = css.indexOf('span[id^="p"].vv-selected.vv-hl-amber,');

  assert.ok(hoverMediaIdx > 0 && hoverRuleIdx > hoverMediaIdx, 'hover wash must live inside @media (hover: hover)');
  assert.ok(
    hoverRuleIdx < selectedIdx &&
      selectedIdx < hlAmberIdx &&
      hlAmberIdx < hlGreenIdx &&
      hlGreenIdx < hlBlueIdx &&
      hlBlueIdx < activeIdx &&
      activeIdx < comboRingIdx,
    'precedence order must be: hover < selected < highlights < active narrator < selection ring'
  );

  // Selected background must not use !important so highlight and narrator fills win
  const selectedBlock = css.slice(selectedIdx, hlAmberIdx);
  assert.ok(selectedBlock.includes('background: rgba(44, 36, 25, 0.12);'));
  assert.ok(!selectedBlock.includes('!important'), '.vv-selected must not override highlight or narrator background');

  // Highlights keep their colour and underline
  assert.ok(css.includes('background: rgba(246, 236, 70, 0.48);'));
  assert.ok(css.includes('border-bottom: 1.5px solid rgba(166, 146, 8, 0.72);'));

  // Narrator wash wins over everything
  const activeBlock = css.slice(activeIdx, comboRingIdx);
  assert.ok(activeBlock.includes('background: rgba(218, 145, 32, 0.28) !important;'));

  // Selection on a highlighted or narrated sentence adds only the neutral ring, never replacing background
  const comboBlock = css.slice(comboRingIdx, css.indexOf('.vv-flag'));
  assert.ok(comboBlock.includes('span[id^="p"].vv-selected.vv-active'));
  assert.ok(comboBlock.includes('box-shadow: 0 0 0 1.5px #6b5f4c;'));
  assert.ok(!comboBlock.includes('background:'), 'combined selection rule must render ring only');
});
