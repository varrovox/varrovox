// Manages synthetic browser history entries for transient UI layers
// (library search, modals, drawers) so the Android / browser Back button
// dismisses the topmost layer instead of closing the PWA.

interface BackLayer {
  id: number;
  onPop: () => void;
  popped: boolean;
}

const STATE_KEY = '__vvBackLayer';

export type BackLayerRelease = (opts?: { orphan?: boolean }) => void;

export interface BackStack {
  init: () => void;
  destroy: () => void;
  pushBackLayer: (onPop: () => void) => BackLayerRelease;
  getCurrentBackLayerId: () => number;
  isCurrentBackLayerOrphaned: () => boolean;
}

export function hasBackLayerState(state: unknown): boolean {
  if (!state || typeof state !== 'object') return false;
  const raw = (state as Record<string, unknown>)[STATE_KEY];
  return typeof raw === 'number' && raw > 0;
}

export function stripBackLayerState(state: unknown): Record<string, unknown> {
  const next = state && typeof state === 'object' ? { ...(state as Record<string, unknown>) } : {};
  delete next[STATE_KEY];
  return next;
}

export function createBackStack(): BackStack {
  let nextId = 0;
  let attachedWindow: Window | null = null;
  let inPopState = false;
  const stack: BackLayer[] = [];

  function getCurrentBackLayerId(): number {
    if (typeof window === 'undefined') return 0;
    const st = window.history.state;
    if (st && typeof st === 'object' && typeof st[STATE_KEY] === 'number') {
      return st[STATE_KEY];
    }
    return 0;
  }

  function isCurrentBackLayerOrphaned(): boolean {
    const activeId = getCurrentBackLayerId();
    return activeId > 0 && !stack.some((l) => l.id === activeId);
  }

  function handlePopState() {
    const activeId = getCurrentBackLayerId();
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
    const afterId = getCurrentBackLayerId();
    if (afterId > 0 && !stack.some((l) => l.id === afterId)) {
      try {
        window.history.back();
      } catch {}
    }
  }

  function ensureListening() {
    if (attachedWindow || typeof window === 'undefined') return;
    attachedWindow = window;
    attachedWindow.addEventListener('popstate', handlePopState);
  }

  function init() {
    ensureListening();
    const floor = Math.max(Date.now() * 1000, getCurrentBackLayerId());
    if (floor > nextId) nextId = floor;
  }

  function destroy() {
    if (attachedWindow) {
      attachedWindow.removeEventListener('popstate', handlePopState);
      attachedWindow = null;
    }
    inPopState = false;
    stack.length = 0;
  }

  function pushBackLayer(onPop: () => void): BackLayerRelease {
    if (typeof window === 'undefined' || !window.history?.pushState) {
      return () => {};
    }
    ensureListening();
    // Seed above any layer id already present in history.state (e.g., after a page reload
    // while a sheet was open) so newly pushed layers stay strictly monotonic.
    const existingId = getCurrentBackLayerId();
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
      if (!opts?.orphan && !inPopState && getCurrentBackLayerId() === id) {
        try {
          window.history.back();
        } catch {}
      }
    };
  }

  return {
    init,
    destroy,
    pushBackLayer,
    getCurrentBackLayerId,
    isCurrentBackLayerOrphaned,
  };
}

const defaultBackStack = createBackStack();

export function getCurrentBackLayerId(): number {
  return defaultBackStack.getCurrentBackLayerId();
}

/**
 * Return true when the current history entry is a synthetic back-layer entry
 * whose live owner is no longer on the active stack (so `backStack` will step past it).
 */
export function isCurrentBackLayerOrphaned(): boolean {
  return defaultBackStack.isCurrentBackLayerOrphaned();
}

/**
 * Start listening for popstate at app startup so orphaned synthetic layer entries
 * left below in session history before a reload are skipped on the first Back press.
 * Seeds `nextId` above anything an earlier page load could have written so new live
 * layers never collide with a dead layer left lower in history.
 */
export function initBackStack(): void {
  defaultBackStack.init();
}

/**
 * Push a synthetic history entry for a transient UI layer.
 * Returns a `release(opts?)` function to call when the layer closes via UI or unmounts.
 * Pass `{ orphan: true }` during a same-tick handoff to another layer so the departing
 * layer releases its stack slot without firing a competing `history.back()`; backStack
 * will skip the orphaned entry automatically when the destination layer closes.
 */
export function pushBackLayer(onPop: () => void): BackLayerRelease {
  return defaultBackStack.pushBackLayer(onPop);
}
