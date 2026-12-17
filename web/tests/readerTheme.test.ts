import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildReaderContentCSS,
  defaultReaderPrefs,
  normalizeReaderPrefs,
  readContentPaletteFromStyle,
  themeScopeClass,
} from '../src/lib/readerTheme.ts';

test('reader theme defaults to auto, normalizes stored preferences, and maps scope classes', () => {
  const def = defaultReaderPrefs();
  assert.equal(def.theme, 'auto');
  assert.equal(def.margins, 'medium');
  assert.equal(def.spread, 'auto');
  assert.equal(themeScopeClass('auto'), '');
  assert.equal(themeScopeClass('light'), 'theme-light');
  assert.equal(themeScopeClass('sepia'), 'theme-sepia');
  assert.equal(themeScopeClass('ink'), 'theme-dark');

  assert.equal(normalizeReaderPrefs({ theme: 'ink' }).theme, 'ink');
  assert.equal(normalizeReaderPrefs({ theme: 'dark' }).theme, 'ink');
  assert.equal(normalizeReaderPrefs({ theme: 'sepia' }).theme, 'sepia');
  assert.equal(normalizeReaderPrefs({ theme: 'light' }).theme, 'light');
  assert.equal(normalizeReaderPrefs({ theme: 'auto' }).theme, 'auto');
  assert.equal(normalizeReaderPrefs({ theme: 'unknown' }).theme, 'auto');

  const stored = normalizeReaderPrefs({
    theme: 'ink',
    flow: 'scrolled',
    font: 'sans',
    margins: 'narrow',
    spread: 'single',
    fontSize: 125,
    lineHeight: 1.8,
  });
  assert.equal(stored.theme, 'ink');
  assert.equal(stored.flow, 'scrolled');
  assert.equal(stored.font, 'sans');
  assert.equal(stored.margins, 'narrow');
  assert.equal(stored.spread, 'single');
  assert.equal(stored.fontSize, 125);
  assert.equal(stored.lineHeight, 1.8);

  const clamped = normalizeReaderPrefs({
    margins: 'huge',
    spread: 'triple',
    fontSize: 500,
    lineHeight: 0.5,
    playbackRate: 9,
  });
  assert.equal(clamped.margins, 'medium');
  assert.equal(clamped.spread, 'auto');
  assert.equal(clamped.fontSize, 150);
  assert.equal(clamped.lineHeight, 1.3);
  assert.equal(clamped.playbackRate, 1.0);
});

test('readContentPaletteFromStyle trims tokens, falls back inkTertiary, and buildReaderContentCSS applies font & palette', () => {
  const fakeTokens: Record<string, string> = {
    '--color-bg': ' #f6eedc ',
    '--color-ink': '#2c2419',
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
  assert.equal(palette.bg, '#f6eedc');
  assert.equal(palette.inkTertiary, '#2c2419');

  const serifCss = buildReaderContentCSS({ font: 'serif', fontSize: 125, lineHeight: 1.8 }, palette);
  assert.ok(serifCss.includes('font-size: 20.0px !important;'));
  assert.ok(serifCss.includes('line-height: 1.8 !important;'));
  assert.ok(serifCss.includes('font-family: serif-stack !important;'));
  assert.ok(serifCss.includes('#f6eedc'));
  assert.ok(serifCss.includes('#2c2419'));
  assert.ok(serifCss.includes('rgba(218, 145, 32, 0.28)'));
  assert.ok(serifCss.includes('#a3271b'));

  const sansCss = buildReaderContentCSS({ font: 'sans', fontSize: 100, lineHeight: 1.5 }, palette);
  assert.ok(sansCss.includes('font-family: sans-stack !important;'));

  const publisherCss = buildReaderContentCSS({ font: 'publisher', fontSize: 100, lineHeight: 1.5 }, palette);
  assert.equal(publisherCss.includes('font-family:'), false);
});
