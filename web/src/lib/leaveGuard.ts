export interface LeaveGuardEnv {
  pushBackLayer: (onPop: () => void) => () => void;
  getLayerId: () => number;
  stepBack: () => void;
  addPopStateListener: (fn: () => void) => () => void;
  addBeforeUnloadListener: (fn: (e: BeforeUnloadEvent) => void) => () => void;
  scheduleMicrotask: (fn: () => void) => void;
  setTimeout: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>;
  clearTimeout: (id: ReturnType<typeof setTimeout>) => void;
}

export interface LeaveGuardRegistration {
  dirty: boolean;
  onDiscard?: () => void;
}

type PendingLeave =
  | { kind: 'action'; run: () => void }
  | { kind: 'browser-back' };

export const LEAVE_GUARD_COPY = {
  title: 'Leave without saving?',
  message: 'Your changes on this page will be lost.',
  confirmLabel: 'Leave',
  cancelLabel: 'Keep editing',
} as const;

const SETTLE_TIMEOUT_MS = 250;

function defaultEnv(): LeaveGuardEnv {
  return {
    pushBackLayer: () => () => {},
    getLayerId: () => 0,
    stepBack: () => {
      if (typeof window !== 'undefined' && window.history?.back) {
        try {
          window.history.back();
        } catch {}
      }
    },
    addPopStateListener: (fn) => {
      if (typeof window === 'undefined') return () => {};
      window.addEventListener('popstate', fn);
      return () => window.removeEventListener('popstate', fn);
    },
    addBeforeUnloadListener: (fn) => {
      if (typeof window === 'undefined') return () => {};
      window.addEventListener('beforeunload', fn);
      return () => window.removeEventListener('beforeunload', fn);
    },
    scheduleMicrotask: (fn) => queueMicrotask(fn),
    setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
    clearTimeout: (id) => globalThis.clearTimeout(id),
  };
}

/**
 * Coordinates unsaved-changes leave protection across all draft pages:
 * - Tracks registered dirty drafts on the current page.
 * - Arms a `beforeunload` handler while any draft is dirty.
 * - Arms a single `backStack` sentinel layer while dirty so browser Back asks before leaving.
 * - Intercepts in-app navigations (`requestLeave`) through a single ConfirmDialog owned by App.
 * - Releases layers in strict popstate order so "Keep editing" leaves history untouched and
 *   "Leave" exits cleanly in one history step without trapping the user.
 */
export class LeaveGuardController {
  private readonly env: LeaveGuardEnv;
  private readonly entries = new Map<string, LeaveGuardRegistration>();
  private readonly promptListeners = new Set<(open: boolean) => void>();

  private sentinelRelease: (() => void) | null = null;
  private sentinelLayerId = 0;
  private confirmRelease: (() => void) | null = null;
  private confirmLayerId = 0;
  private beforeUnloadOff: (() => void) | null = null;
  private settleCancel: (() => void) | null = null;
  private promptOpen = false;
  private pending: PendingLeave | null = null;
  private leaving = false;
  private nextId = 0;

  constructor(env?: Partial<LeaveGuardEnv>) {
    this.env = { ...defaultEnv(), ...env };
  }

  /** Replace environment hooks (called once at app startup to bind backStack). */
  configure(env: Partial<LeaveGuardEnv>): void {
    Object.assign(this.env, env);
  }

  /** Subscribe to ConfirmDialog open-state changes. Returns unsubscribe. */
  onPromptChange(listener: (open: boolean) => void): () => void {
    this.promptListeners.add(listener);
    listener(this.promptOpen);
    return () => {
      this.promptListeners.delete(listener);
    };
  }

  isPromptOpen(): boolean {
    return this.promptOpen;
  }

  isDirty(): boolean {
    if (this.leaving) return false;
    for (const reg of this.entries.values()) {
      if (reg.dirty) return true;
    }
    return false;
  }

  /** Allocate a unique guard id for a component instance. */
  createId(prefix = 'guard'): string {
    return `${prefix}-${++this.nextId}`;
  }

  /** Update or register a dirty source. Call `unregister(id)` on unmount. */
  setDirty(id: string, dirty: boolean, onDiscard?: () => void): void {
    if (dirty) {
      this.entries.set(id, { dirty: true, onDiscard });
    } else if (this.entries.has(id)) {
      this.entries.set(id, { dirty: false, onDiscard });
    }
    this.syncGuards();
  }

  unregister(id: string): void {
    if (!this.entries.delete(id)) return;
    this.syncGuards();
  }

  /**
   * Immediately clear all dirty registrations without prompting (e.g. after a successful
   * delete/remove/merge redirect that intentionally tears down the page).
   */
  clearAllForProgrammaticExit(): void {
    this.leaving = false;
    this.pending = null;
    this.cancelSettle();
    this.entries.clear();
    this.disarmBeforeUnload();
    if (this.confirmRelease) {
      const rel = this.confirmRelease;
      this.confirmRelease = null;
      this.confirmLayerId = 0;
      rel();
    }
    if (this.sentinelRelease) {
      const rel = this.sentinelRelease;
      this.sentinelRelease = null;
      rel();
    }
    this.setPromptOpen(false);
  }

  /**
   * Gate an in-app navigation action (`navigate`, `goBack`, `enterChooseBooks`).
   * Runs immediately when clean; opens the confirmation dialog when dirty.
   */
  requestLeave(run: () => void): void {
    if (!this.isDirty()) {
      run();
      return;
    }
    if (this.promptOpen) {
      this.pending = { kind: 'action', run };
      return;
    }
    this.openPrompt({ kind: 'action', run });
  }

  /**
   * Called inside ConfirmDialog's `onconfirm` BEFORE ConfirmDialog closes.
   * Discards registered temporary layers (such as AudioChapters choosing) and disarms the
   * dirty sentinel while `L_confirm` is still on top so no competing `history.back()` fires.
   */
  prepareConfirmLeave(): void {
    this.leaving = true;
    this.disarmBeforeUnload();
    const callbacks: Array<() => void> = [];
    for (const reg of this.entries.values()) {
      if (reg.onDiscard) callbacks.push(reg.onDiscard);
    }
    this.entries.clear();
    for (const cb of callbacks) {
      try {
        cb();
      } catch {}
    }
    if (this.sentinelRelease) {
      const rel = this.sentinelRelease;
      this.sentinelRelease = null;
      rel();
    }
  }

  /**
   * Called from ConfirmDialog's `onafterconfirm` after the modal closes.
   * Releases the confirm back layer, waits for all orphaned back layers to unwind to 0,
   * then performs the pending navigation or browser-back step.
   */
  finishConfirmLeave(): void {
    const action = this.pending;
    this.pending = null;
    this.setPromptOpen(false);

    if (this.confirmRelease) {
      const rel = this.confirmRelease;
      this.confirmRelease = null;
      this.confirmLayerId = 0;
      rel();
    }

    this.waitUntil(
      () => this.env.getLayerId() === 0,
      () => {
        this.leaving = false;
        if (!action) return;
        if (action.kind === 'browser-back') {
          this.env.stepBack();
        } else {
          action.run();
        }
      }
    );
  }

  /**
   * Called from ConfirmDialog's `oncancel` (Keep editing button, Escape, backdrop, or Back on confirm).
   * Closes the prompt and re-arms the dirty sentinel once the confirm layer has popped off.
   */
  cancelPrompt(): void {
    if (this.leaving) return;
    this.pending = null;
    this.setPromptOpen(false);

    const poppedConfirmId = this.confirmLayerId;
    if (this.confirmRelease) {
      const rel = this.confirmRelease;
      this.confirmRelease = null;
      this.confirmLayerId = 0;
      rel();
    }

    this.waitUntil(
      () => poppedConfirmId === 0 || this.env.getLayerId() !== poppedConfirmId,
      () => {
        this.syncGuards();
      }
    );
  }

  private setPromptOpen(next: boolean): void {
    if (this.promptOpen === next) return;
    this.promptOpen = next;
    for (const fn of this.promptListeners) {
      fn(next);
    }
  }

  private openPrompt(nextPending: PendingLeave): void {
    this.cancelSettle();
    this.pending = nextPending;
    // Push the confirm dialog's Back layer synchronously so any sheet closing in the same
    // tick (ManageSheet, OfflineSheet, RequestsSheet, LibrariesSheet) releases cleanly
    // underneath without popping the confirm prompt.
    this.confirmRelease = this.env.pushBackLayer(() => {
      this.confirmRelease = null;
      this.confirmLayerId = 0;
      if (this.promptOpen) {
        this.setPromptOpen(false);
        this.pending = null;
        this.env.scheduleMicrotask(() => this.syncGuards());
      }
    });
    this.confirmLayerId = this.env.getLayerId();
    this.setPromptOpen(true);
  }

  private syncGuards(): void {
    const dirty = this.isDirty();
    if (dirty) {
      this.armBeforeUnload();
      if (!this.sentinelRelease && !this.promptOpen && !this.settleCancel) {
        this.sentinelRelease = this.env.pushBackLayer(() => {
          this.sentinelRelease = null;
          if (!this.isDirty()) return;
          this.openPrompt({ kind: 'browser-back' });
        });
        this.sentinelLayerId = this.env.getLayerId();
      }
    } else {
      this.disarmBeforeUnload();
      if (this.promptOpen && !this.leaving) {
        // Nothing left to lose (the save landed, or the page is already gone after an
        // address-bar navigation): a prompt would only ask about changes that no longer exist.
        this.cancelPrompt();
        return;
      }
      if (this.sentinelRelease && !this.promptOpen) {
        const rel = this.sentinelRelease;
        const id = this.sentinelLayerId;
        this.sentinelRelease = null;
        this.sentinelLayerId = 0;
        rel();
        // The release steps back asynchronously. Arming a new sentinel before that step lands
        // would have the step pop the new one and ask about leaving while the user is typing.
        if (id !== 0 && this.env.getLayerId() === id) {
          this.waitUntil(
            () => this.env.getLayerId() !== id,
            () => this.syncGuards()
          );
        }
      }
    }
  }

  private armBeforeUnload(): void {
    if (this.beforeUnloadOff) return;
    this.beforeUnloadOff = this.env.addBeforeUnloadListener((e) => {
      if (!this.isDirty()) return;
      e.preventDefault();
      e.returnValue = '';
    });
  }

  private disarmBeforeUnload(): void {
    if (!this.beforeUnloadOff) return;
    this.beforeUnloadOff();
    this.beforeUnloadOff = null;
  }

  private cancelSettle(): void {
    if (!this.settleCancel) return;
    this.settleCancel();
    this.settleCancel = null;
  }

  private waitUntil(predicate: () => boolean, done: () => void): void {
    this.cancelSettle();
    let finished = false;
    const finish = () => {
      if (finished) return;
      finished = true;
      this.cancelSettle();
      done();
    };
    const check = () => {
      if (!finished && predicate()) {
        finish();
      }
    };
    const offPop = this.env.addPopStateListener(() => {
      // Wait a microtask so backStack's popstate handler runs and skips any orphaned layers first.
      this.env.scheduleMicrotask(check);
    });
    const timer = this.env.setTimeout(finish, SETTLE_TIMEOUT_MS);
    this.settleCancel = () => {
      this.env.clearTimeout(timer);
      offPop();
    };
    this.env.scheduleMicrotask(check);
  }
}

export const leaveGuard = new LeaveGuardController();
