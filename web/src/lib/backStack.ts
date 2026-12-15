// Manages synthetic browser history entries for transient UI layers
// (library search, modals, drawers) so the Android / browser Back button
// dismisses the topmost layer instead of closing the PWA.

interface BackLayer {
  id: number;
  onPop: () => void;
  popped: boolean;
}

const STATE_KEY = '__vvBackLayer';

let nextId = 0;
let listening = false;
let inPopState = false;
const stack: BackLayer[] = [];

export function getCurrentBackLayerId(): number {
  if (typeof window === 'undefined') return 0;
  const st = window.history.state;
  if (st && typeof st === 'object' && typeof st[STATE_KEY] === 'number') {
    return st[STATE_KEY];
  }
  return 0;
}

/**
 * Return true when the current history entry is a synthetic back-layer entry
 * whose live owner is no longer on the active stack (so `backStack` will step past it).
 */
export function isCurrentBackLayerOrphaned(): boolean {
  const activeId = currentLayerId();
  return activeId > 0 && !stack.some((l) => l.id === activeId);
}

function currentLayerId(): number {
  return getCurrentBackLayerId();
}

function handlePopState() {
  const activeId = currentLayerId();
  inPopState = true;
  const toPop: BackLayer[] = [];
  while (stack.length > 0 && stack[stack.length - 1].id > activeId) {
    const top = stack.pop()!;
    top.popped = true;
    toPop.push(top);
  }
  try {
    for (const layer of toPop) {
      try {
        layer.onPop();
      } catch {}
    }
  } finally {
    inPopState = false;
  }

  // If Back landed on a synthetic layer entry whose owner was already released
  // (e.g. a sheet handed off to another drawer/dialog or navigated to a new route),
  // skip past the orphaned entry so the next Back press is never dead.
  const afterId = currentLayerId();
  if (afterId > 0 && !stack.some((l) => l.id === afterId)) {
    try {
      window.history.back();
    } catch {}
  }
}

function ensureListening() {
  if (listening || typeof window === 'undefined') return;
  listening = true;
  window.addEventListener('popstate', handlePopState);
}

/**
 * Start listening for popstate at app startup so orphaned synthetic layer entries
 * left below in session history before a reload are skipped on the first Back press.
 * Seeds `nextId` above anything an earlier page load could have written so new live
 * layers never collide with a dead layer left lower in history.
 */
export function initBackStack() {
  ensureListening();
  const floor = Math.max(Date.now() * 1000, currentLayerId());
  if (floor > nextId) nextId = floor;
}

/** Reset internal state; exported for unit tests only. */
export function _resetBackStackForTests() {
  if (listening && typeof window !== 'undefined') {
    window.removeEventListener('popstate', handlePopState);
  }
  listening = false;
  inPopState = false;
  nextId = 0;
  stack.length = 0;
}

export type BackLayerRelease = (opts?: { orphan?: boolean }) => void;

/**
 * Push a synthetic history entry for a transient UI layer.
 * Returns a `release(opts?)` function to call when the layer closes via UI or unmounts.
 * Pass `{ orphan: true }` during a same-tick handoff to another layer so the departing
 * layer releases its stack slot without firing a competing `history.back()`; backStack
 * will skip the orphaned entry automatically when the destination layer closes.
 */
export function pushBackLayer(onPop: () => void): BackLayerRelease {
  if (typeof window === 'undefined' || !window.history?.pushState) {
    return () => {};
  }
  ensureListening();
  // Seed above any layer id already present in history.state (e.g., after a page reload
  // while a sheet was open) so newly pushed layers stay strictly monotonic.
  const existingId = currentLayerId();
  if (existingId > nextId) {
    nextId = existingId;
  }
  const id = ++nextId;
  const layer: BackLayer = { id, onPop, popped: false };
  stack.push(layer);
  try {
    const baseState =
      window.history.state && typeof window.history.state === 'object'
        ? { ...window.history.state }
        : {};
    baseState[STATE_KEY] = id;
    window.history.pushState(baseState, '', window.location.href);
  } catch {
    const idx = stack.indexOf(layer);
    if (idx >= 0) stack.splice(idx, 1);
    return () => {};
  }

  let released = false;
  return (opts?: { orphan?: boolean }) => {
    if (released) return;
    released = true;
    if (layer.popped) return;
    const idx = stack.indexOf(layer);
    if (idx >= 0) stack.splice(idx, 1);
    // Only pop the synthetic entry if it is still the active history entry
    // (i.e. the user didn't navigate forward to another route while it was open),
    // the caller did not explicitly hand off to a successor layer (`orphan: true`),
    // and we're not already inside popstate (which steps past orphaned entries itself).
    if (!opts?.orphan && !inPopState && currentLayerId() === id) {
      try {
        window.history.back();
      } catch {}
    }
  };
}
