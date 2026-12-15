import test from 'node:test';
import assert from 'node:assert/strict';

import { pickFocusIndexAfterRemoval } from '../src/lib/ui/focus.ts';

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
