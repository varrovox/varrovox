import test from 'node:test';
import assert from 'node:assert/strict';

import {
  EDGE_TAP_FRACTION,
  WIDE_SPREAD_MIN_WIDTH,
  classifyTapZone,
  computeFoliateLayoutAttrs,
  resolveReaderTapAction,
} from '../src/lib/readerChrome.ts';

test('computeFoliateLayoutAttrs applies margin presets and responsive two-page spread', () => {
  const phone = computeFoliateLayoutAttrs({
    flow: 'paginated',
    margins: 'medium',
    spread: 'auto',
    viewportWidth: 390,
    viewportHeight: 844,
  });
  assert.deepEqual(phone, {
    flow: 'paginated',
    'max-inline-size': '720px',
    'max-column-count': '1',
    margin: '14px',
    gap: '4%',
  });

  const wideLandscape = computeFoliateLayoutAttrs({
    flow: 'paginated',
    margins: 'medium',
    spread: 'auto',
    viewportWidth: WIDE_SPREAD_MIN_WIDTH + 200,
    viewportHeight: 800,
  });
  assert.equal(wideLandscape['max-column-count'], '2');
  assert.equal(wideLandscape['max-inline-size'], '580px');
  assert.equal(wideLandscape.margin, '22px');
  assert.equal(wideLandscape.gap, '5%');

  // Portrait stays single column even when wide enough
  const tallPortrait = computeFoliateLayoutAttrs({
    flow: 'paginated',
    margins: 'medium',
    spread: 'auto',
    viewportWidth: 1100,
    viewportHeight: 1600,
  });
  assert.equal(tallPortrait['max-column-count'], '1');
  assert.equal(tallPortrait['max-inline-size'], '720px');

  // Explicit single-page spread stays 1 column on wide desktop
  const forcedSingle = computeFoliateLayoutAttrs({
    flow: 'paginated',
    margins: 'narrow',
    spread: 'single',
    viewportWidth: 1600,
    viewportHeight: 900,
  });
  assert.equal(forcedSingle['max-column-count'], '1');
  assert.equal(forcedSingle['max-inline-size'], '820px');
  assert.equal(forcedSingle.margin, '14px');
  assert.equal(forcedSingle.gap, '3%');

  // Scrolled flow always uses single column regardless of spread
  const scrolled = computeFoliateLayoutAttrs({
    flow: 'scrolled',
    margins: 'wide',
    spread: 'auto',
    viewportWidth: 1600,
    viewportHeight: 900,
  });
  assert.equal(scrolled['max-column-count'], '1');
  assert.equal(scrolled['max-inline-size'], '640px');
  assert.equal(scrolled.margin, '36px');
  assert.equal(scrolled.gap, '8%');
});

test('classifyTapZone splits paginated stages into left/center/right and falls back safely', () => {
  const stageLeft = 0;
  const stageWidth = 1000;
  const edgePx = EDGE_TAP_FRACTION * stageWidth;

  assert.equal(classifyTapZone({ clientX: edgePx - 1, stageLeft, stageWidth, paginated: true }), 'prev');
  assert.equal(classifyTapZone({ clientX: edgePx + 1, stageLeft, stageWidth, paginated: true }), 'center');
  assert.equal(classifyTapZone({ clientX: 500, stageLeft, stageWidth, paginated: true }), 'center');
  assert.equal(
    classifyTapZone({ clientX: stageWidth - edgePx - 1, stageLeft, stageWidth, paginated: true }),
    'center'
  );
  assert.equal(
    classifyTapZone({ clientX: stageWidth - edgePx + 1, stageLeft, stageWidth, paginated: true }),
    'next'
  );

  // Scrolled flow never classifies edge turns
  assert.equal(classifyTapZone({ clientX: 10, stageLeft, stageWidth, paginated: false }), 'center');
  assert.equal(classifyTapZone({ clientX: 990, stageLeft, stageWidth, paginated: false }), 'center');

  // Invalid or out-of-bounds coordinates safely resolve to center
  assert.equal(classifyTapZone({ clientX: Number.NaN, stageLeft, stageWidth, paginated: true }), 'center');
  assert.equal(classifyTapZone({ clientX: 2500, stageLeft, stageWidth, paginated: true }), 'center');
  assert.equal(classifyTapZone({ clientX: 50, stageLeft, stageWidth: 0, paginated: true }), 'center');
});

test('resolveReaderTapAction prioritizes dismissal, hides visible chrome, and turns pages only when hidden', () => {
  // Active sentence bar always dismisses first
  assert.equal(
    resolveReaderTapAction({
      chromeHidden: true,
      hasSelection: true,
      hasTransientPopover: false,
      zone: 'next',
      paginated: true,
    }),
    'dismiss-selection'
  );

  // Open transient popovers dismiss next
  assert.equal(
    resolveReaderTapAction({
      chromeHidden: false,
      hasSelection: false,
      hasTransientPopover: true,
      zone: 'center',
      paginated: true,
    }),
    'dismiss-overlays'
  );

  // Visible chrome hides on any tap (including edges) so users never turn a page by mistake while dismissing chrome
  for (const zone of ['prev', 'center', 'next'] as const) {
    assert.equal(
      resolveReaderTapAction({
        chromeHidden: false,
        hasSelection: false,
        hasTransientPopover: false,
        zone,
        paginated: true,
      }),
      'hide-chrome'
    );
  }

  // Hidden chrome in paginated mode: edges turn pages, center reveals chrome
  assert.equal(
    resolveReaderTapAction({
      chromeHidden: true,
      hasSelection: false,
      hasTransientPopover: false,
      zone: 'prev',
      paginated: true,
    }),
    'turn-left'
  );
  assert.equal(
    resolveReaderTapAction({
      chromeHidden: true,
      hasSelection: false,
      hasTransientPopover: false,
      zone: 'next',
      paginated: true,
    }),
    'turn-right'
  );
  assert.equal(
    resolveReaderTapAction({
      chromeHidden: true,
      hasSelection: false,
      hasTransientPopover: false,
      zone: 'center',
      paginated: true,
    }),
    'show-chrome'
  );

  // Hidden chrome in scrolled mode: any tap reveals chrome
  assert.equal(
    resolveReaderTapAction({
      chromeHidden: true,
      hasSelection: false,
      hasTransientPopover: false,
      zone: 'next',
      paginated: false,
    }),
    'show-chrome'
  );
});
