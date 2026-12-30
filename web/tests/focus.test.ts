import test from 'node:test';
import assert from 'node:assert/strict';

import { createPointerFocusTracker, pickFocusIndexAfterRemoval } from '../src/lib/focus.ts';

test('pickFocusIndexAfterRemoval preserves row indexing across earlier disabled controls', () => {
  // Row 0 is disabled (e.g. active download), row 1 was removed, rows 1 and 2 remain enabled.
  assert.equal(pickFocusIndexAfterRemoval([false, true, true], 1), 1);
  // Row 0 disabled, row 1 disabled, row 2 enabled; removing row 1 picks nearest enabled (2).
  assert.equal(pickFocusIndexAfterRemoval([false, false, true], 1), 2);
  // Removing last row clamps to last remaining row.
  assert.equal(pickFocusIndexAfterRemoval([false, true], 2), 1);
  // Clamped row disabled, searches forward then backward.
  assert.equal(pickFocusIndexAfterRemoval([true, false, true], 1), 2);
  assert.equal(pickFocusIndexAfterRemoval([true, false, false], 1), 0);
  // No enabled rows or empty list returns -1 (fallback to heading).
  assert.equal(pickFocusIndexAfterRemoval([false, false], 0), -1);
  assert.equal(pickFocusIndexAfterRemoval([], 0), -1);
});

test('pointer focus tracker: a clicked control stays pointer-focused until keyboard moves focus', () => {
  const t = createPointerFocusTracker();
  const skip = {};
  const chapters = {};

  // Click Skip: pointerdown, then the browser focuses it.
  t.pointerDown(null);
  t.focusIn(skip);
  assert.equal(t.isPointerFocused(skip), true);
  // Space keydown does not move focus, so Skip is still pointer-focused.
  t.keyDown();
  assert.equal(t.isPointerFocused(skip), true);

  // Tab to Chapters: keyboard-focused.
  t.keyDown();
  t.focusIn(chapters);
  assert.equal(t.isPointerFocused(chapters), false);
  assert.equal(t.isPointerFocused(skip), false);

  // Clicking the already-focused Chapters fires no focusin but makes it pointer-focused.
  t.pointerDown(chapters);
  assert.equal(t.isPointerFocused(chapters), true);
});

test('pointer focus tracker: a click that focuses nothing does not mark the next Tab target', () => {
  // Safari does not focus buttons on click.
  const t = createPointerFocusTracker();
  const skip = {};
  t.pointerDown(null);
  t.keyDown();
  t.focusIn(skip);
  assert.equal(t.isPointerFocused(skip), false);
  assert.equal(t.isPointerFocused(null), false);
});
