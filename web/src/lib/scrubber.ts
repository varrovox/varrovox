export interface ScrubberState {
  /** True while a start/preview has been emitted and not yet closed by commit or cancel. */
  sessionOpen: boolean;
  /** True while a primary pointer press is currently active on the range control. */
  dragging: boolean;
  /** True once at least one `input` event arrived during the current pointer drag. */
  dragMoved: boolean;
  activePointerId: number | null;
  /** Suppresses the duplicate native `change` fired by the browser right after pointerup/cancel/abort. */
  ignoreNextChange: boolean;
  /** True after a key-change/disabled abort while the pointer is still held down. */
  scrubAborted: boolean;
  preDragSec: number;
  lastPreviewSec: number;
}

export type ScrubberEffect =
  | { type: 'start' }
  | { type: 'preview'; sec: number }
  | { type: 'commit'; sec: number }
  | { type: 'cancel'; restoreSec: number }
  | { type: 'syncDom'; sec: number }
  | { type: 'armIgnoreChangeTimer' }
  | { type: 'clearIgnoreChangeTimer' };

export interface ScrubberTransition {
  state: ScrubberState;
  effects: ScrubberEffect[];
}

export function createScrubberState(): ScrubberState {
  return {
    sessionOpen: false,
    dragging: false,
    dragMoved: false,
    activePointerId: null,
    ignoreNextChange: false,
    scrubAborted: false,
    preDragSec: 0,
    lastPreviewSec: 0,
  };
}

export function scrubPointerDown(
  state: ScrubberState,
  pointerId: number,
  currentSec: number
): ScrubberTransition {
  const effects: ScrubberEffect[] = [{ type: 'clearIgnoreChangeTimer' }];
  const next: ScrubberState = {
    ...state,
    dragging: true,
    dragMoved: false,
    activePointerId: pointerId,
    ignoreNextChange: false,
    scrubAborted: false,
    preDragSec: currentSec,
    lastPreviewSec: currentSec,
    sessionOpen: true,
  };
  if (!state.sessionOpen) {
    effects.push({ type: 'start' });
  }
  return { state: next, effects };
}

export function scrubInput(
  state: ScrubberState,
  valueSec: number,
  currentSec: number
): ScrubberTransition {
  if (state.scrubAborted) {
    return { state, effects: [{ type: 'syncDom', sec: currentSec }] };
  }
  const effects: ScrubberEffect[] = [{ type: 'clearIgnoreChangeTimer' }, { type: 'preview', sec: valueSec }];
  const next: ScrubberState = {
    ...state,
    sessionOpen: true,
    dragMoved: state.dragging ? true : state.dragMoved,
    ignoreNextChange: false,
    lastPreviewSec: valueSec,
  };
  return { state: next, effects };
}

export function scrubPointerUp(
  state: ScrubberState,
  pointerId: number
): ScrubberTransition {
  if (state.scrubAborted) {
    if (state.activePointerId !== null && pointerId !== state.activePointerId) {
      return { state, effects: [] };
    }
    return {
      state: { ...state, scrubAborted: false, activePointerId: null },
      effects: [],
    };
  }
  if (!state.dragging) return { state, effects: [] };
  if (state.activePointerId !== null && pointerId !== state.activePointerId) {
    return { state, effects: [] };
  }
  const next: ScrubberState = {
    ...state,
    dragging: false,
    dragMoved: false,
    activePointerId: null,
    sessionOpen: false,
    ignoreNextChange: state.dragMoved,
  };
  if (state.dragMoved) {
    const effects: ScrubberEffect[] = [{ type: 'armIgnoreChangeTimer' }];
    if (state.sessionOpen) {
      effects.push({ type: 'commit', sec: state.lastPreviewSec });
    }
    return { state: next, effects };
  }
  const effects: ScrubberEffect[] = [];
  if (state.sessionOpen) {
    effects.push({ type: 'cancel', restoreSec: state.preDragSec });
  }
  return { state: next, effects };
}

export function scrubPointerCancel(
  state: ScrubberState,
  pointerId: number
): ScrubberTransition {
  if (state.scrubAborted) {
    if (state.activePointerId !== null && pointerId !== state.activePointerId) {
      return { state, effects: [] };
    }
    return {
      state: { ...state, scrubAborted: false, activePointerId: null },
      effects: [],
    };
  }
  if (!state.dragging) return { state, effects: [] };
  if (state.activePointerId !== null && pointerId !== state.activePointerId) {
    return { state, effects: [] };
  }
  const effects: ScrubberEffect[] = [
    { type: 'clearIgnoreChangeTimer' },
    { type: 'syncDom', sec: state.preDragSec },
  ];
  if (state.sessionOpen) {
    effects.push({ type: 'cancel', restoreSec: state.preDragSec });
  }
  return {
    state: {
      ...state,
      dragging: false,
      dragMoved: false,
      activePointerId: null,
      sessionOpen: false,
      ignoreNextChange: true,
    },
    effects,
  };
}

export function scrubLostCaptureOrBlur(state: ScrubberState): ScrubberTransition {
  if (state.dragging) {
    const next: ScrubberState = {
      ...state,
      dragging: false,
      dragMoved: false,
      activePointerId: null,
      sessionOpen: false,
      ignoreNextChange: state.dragMoved,
    };
    if (state.dragMoved) {
      const effects: ScrubberEffect[] = [{ type: 'armIgnoreChangeTimer' }];
      if (state.sessionOpen) effects.push({ type: 'commit', sec: state.lastPreviewSec });
      return { state: next, effects };
    }
    const effects: ScrubberEffect[] = [];
    if (state.sessionOpen) effects.push({ type: 'cancel', restoreSec: state.preDragSec });
    return { state: next, effects };
  }
  if (state.sessionOpen) {
    return {
      state: { ...state, sessionOpen: false, ignoreNextChange: true },
      effects: [{ type: 'armIgnoreChangeTimer' }, { type: 'commit', sec: state.lastPreviewSec }],
    };
  }
  return { state, effects: [] };
}

export function scrubChange(state: ScrubberState, valueSec: number): ScrubberTransition {
  if (state.scrubAborted) {
    return {
      state: { ...state, scrubAborted: false, ignoreNextChange: false },
      effects: [{ type: 'clearIgnoreChangeTimer' }],
    };
  }
  if (state.ignoreNextChange) {
    return {
      state: { ...state, ignoreNextChange: false },
      effects: [{ type: 'clearIgnoreChangeTimer' }],
    };
  }
  const next: ScrubberState = {
    ...state,
    dragging: false,
    dragMoved: false,
    activePointerId: null,
    sessionOpen: false,
    lastPreviewSec: valueSec,
  };
  return {
    state: next,
    effects: [{ type: 'clearIgnoreChangeTimer' }, { type: 'commit', sec: valueSec }],
  };
}

export function scrubIgnoreChangeTimeout(state: ScrubberState): ScrubberState {
  if (!state.ignoreNextChange) return state;
  return { ...state, ignoreNextChange: false };
}

export function scrubKeyDown(
  state: ScrubberState,
  arrowNextSec: number | null
): ScrubberTransition {
  const base: ScrubberState = {
    ...state,
    ignoreNextChange: false,
    scrubAborted: false,
  };
  const effects: ScrubberEffect[] = [{ type: 'clearIgnoreChangeTimer' }];
  if (arrowNextSec !== null) {
    effects.push({ type: 'preview', sec: arrowNextSec }, { type: 'commit', sec: arrowNextSec });
    return {
      state: {
        ...base,
        sessionOpen: false,
        lastPreviewSec: arrowNextSec,
      },
      effects,
    };
  }
  return { state: base, effects };
}

/**
 * Abort any active scrub when the chapter (`scrubKey`) changes or the control disables.
 * Always emits `cancel` if a session is open, and marks `scrubAborted` while a pointer
 * is still held so its later release/change does not emit a second cancel or stale commit.
 */
export function scrubAbort(
  state: ScrubberState,
  restoreSec: number
): ScrubberTransition {
  if (!state.dragging && !state.sessionOpen) {
    return { state, effects: [] };
  }
  const effects: ScrubberEffect[] = [
    { type: 'clearIgnoreChangeTimer' },
    { type: 'syncDom', sec: restoreSec },
  ];
  if (state.sessionOpen) {
    effects.push({ type: 'cancel', restoreSec });
  }
  return {
    state: {
      ...state,
      dragging: false,
      dragMoved: false,
      sessionOpen: false,
      ignoreNextChange: true,
      scrubAborted: state.dragging,
    },
    effects,
  };
}
