import test from 'node:test';
import assert from 'node:assert/strict';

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
  type ScrubberEffect,
} from '../src/lib/scrubber.ts';

function effectTypes(effects: ScrubberEffect[]) {
  return effects.filter((e) => ['start', 'preview', 'commit', 'cancel'].includes(e.type));
}

test('plain pointer tap without movement emits start then exactly one cancel', () => {
  let s = createScrubberState();
  let t = scrubPointerDown(s, 1, 42);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'start' }]);

  t = scrubPointerUp(s, 1);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'cancel', restoreSec: 42 }]);
  assert.equal(s.sessionOpen, false);
  assert.equal(s.dragging, false);
});

test('key-change abort mid-drag emits exactly one cancel and ignores subsequent pointerup/change', () => {
  let s = createScrubberState();
  let t = scrubPointerDown(s, 7, 759);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'start' }]);

  t = scrubInput(s, 900, 759);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'preview', sec: 900 }]);

  // Chapter changes while thumb is still held -> abort with new chapter clock (0)
  t = scrubAbort(s, 0);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'cancel', restoreSec: 0 }]);
  assert.equal(s.sessionOpen, false);
  assert.equal(s.dragging, false);
  assert.equal(s.scrubAborted, true);

  // Straggling input while still held is ignored and DOM stays synced
  t = scrubInput(s, 905, 3);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), []);
  assert.ok(t.effects.some((e) => e.type === 'syncDom' && e.sec === 3));

  // Later pointer release and browser change emit NOTHING (no second cancel, no stale commit)
  t = scrubPointerUp(s, 7);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), []);
  assert.equal(s.scrubAborted, false);

  t = scrubChange(s, 900);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), []);
  assert.equal(s.ignoreNextChange, false);
});

test('pointercancel emits exactly one cancel and suppresses stale follow-up change', () => {
  let s = createScrubberState();
  s = scrubPointerDown(s, 2, 100).state;
  s = scrubInput(s, 250, 100).state;

  let t = scrubPointerCancel(s, 2);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'cancel', restoreSec: 100 }]);
  assert.ok(t.effects.some((e) => e.type === 'syncDom' && e.sec === 100));

  t = scrubChange(s, 250);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), []);
});

test('dragged away and back to start value, then Home or End still commits cleanly', () => {
  let s = createScrubberState();
  s = scrubPointerDown(s, 3, 60).state;
  s = scrubInput(s, 180, 60).state;
  s = scrubInput(s, 60, 60).state;

  // Release at start value: browser will NOT fire change
  let t = scrubPointerUp(s, 3);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'commit', sec: 60 }]);
  assert.equal(s.ignoreNextChange, true);

  // Even BEFORE the ignore-change timer fires, pressing End clears ignoreNextChange
  t = scrubKeyDown(s, null);
  s = t.state;
  assert.equal(s.ignoreNextChange, false);

  t = scrubInput(s, 600, 60);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'preview', sec: 600 }]);

  t = scrubChange(s, 600);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'commit', sec: 600 }]);
  assert.equal(s.sessionOpen, false);

  // Also check timeout clearing ignoreNextChange independently
  s = scrubPointerDown(s, 4, 600).state;
  s = scrubInput(s, 300, 600).state;
  s = scrubInput(s, 600, 600).state;
  s = scrubPointerUp(s, 4).state;
  assert.equal(s.ignoreNextChange, true);
  s = scrubIgnoreChangeTimeout(s);
  assert.equal(s.ignoreNextChange, false);
  t = scrubChange(s, 0);
  assert.deepEqual(effectTypes(t.effects), [{ type: 'commit', sec: 0 }]);
});

test('normal drag commit suppresses duplicate browser change and blur commits moved drags', () => {
  let s = createScrubberState();
  s = scrubPointerDown(s, 5, 10).state;
  s = scrubInput(s, 95, 10).state;
  let t = scrubPointerUp(s, 5);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'commit', sec: 95 }]);
  t = scrubChange(s, 95);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), []);

  // Blur during a moved drag commits once
  s = scrubPointerDown(s, 6, 95).state;
  s = scrubInput(s, 120, 95).state;
  t = scrubLostCaptureOrBlur(s);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [{ type: 'commit', sec: 120 }]);

  // Arrow key emits preview + commit in one step
  t = scrubKeyDown(s, 125);
  s = t.state;
  assert.deepEqual(effectTypes(t.effects), [
    { type: 'preview', sec: 125 },
    { type: 'commit', sec: 125 },
  ]);
  assert.equal(s.sessionOpen, false);
});
