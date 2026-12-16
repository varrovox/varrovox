import { onDestroy, tick, untrack } from 'svelte';
import { ApiError, isNetworkError } from './api';
import { leaveGuard } from './leaveGuard';
import { offline } from './offline.svelte';
import { focusIsLost } from './focus';

export interface ManageDraftOptions<TDetail, TDraft> {
  guardScope: string;
  getSlug: () => string;
  fetchDetail: (slug: string) => Promise<TDetail>;
  normalizeDetail?: (raw: TDetail) => TDetail;
  getEntitySlug: (detail: TDetail) => string;
  createDraft: (detail: TDetail) => TDraft;
  rebaseDraft: (draft: TDraft, prev: TDetail, next: TDetail) => TDraft;
  isDirty: (detail: TDetail, draft: TDraft) => boolean;
  loadErrorFallback: string;
  /** Return true while deleting/leaving/accepting so background reloads and leaveGuard are suppressed. */
  isLeaving?: () => boolean;
  /** Optional check after fetch (e.g. can_edit); return true to abort adopting the fetched detail. */
  onFetched?: (detail: TDetail, reqSlug: string) => boolean | void;
  /** Optional hook after adopting a newer detail (e.g. ManageAudio sample/pacing init). */
  onAdopted?: (detail: TDetail, opts: { reset: boolean; sameSlug: boolean }) => void;
  /** Optional hook when slug changes (reset screen-specific transient state). */
  onResetForSlug?: () => void;
  /** Optional hook when 404 clears state (e.g. clear pendingMatches). */
  onNotFound?: () => void;
  focusHeading: () => void;
}

export interface ManageDraftController<TDetail, TDraft> {
  detail: TDetail | null;
  draft: TDraft | null;
  readonly loading: boolean;
  readonly loadError: string;
  readonly notFound: boolean;
  saving: boolean;
  saveError: string;
  readonly isDirty: boolean;
  readonly destroyed: boolean;
  adoptDetail: (updated: TDetail, reset?: boolean, fromReload?: boolean) => void;
  reload: (resetDraftState?: boolean, forceAttempt?: boolean) => Promise<void>;
  discard: () => void;
  beginSave: () => void;
  finishSave: (reqSlug: string, nextSlug?: string) => void;
  restoreLostFocus: (target?: HTMLElement | null) => Promise<void>;
  unregisterLeaveGuard: () => void;
}

export function createManageDraftController<TDetail, TDraft>(
  opts: ManageDraftOptions<TDetail, TDraft>
): ManageDraftController<TDetail, TDraft> {
  let detail = $state<TDetail | null>(null);
  let draft = $state<TDraft | null>(null);
  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);
  let saving = $state(false);
  let saveError = $state('');

  let destroyed = false;
  let reloadSeq = 0;
  const leaveGuardId = leaveGuard.createId(opts.guardScope);

  let isDirty = $derived(
    Boolean(detail && draft && opts.isDirty(detail, draft))
  );

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, isDirty && !opts.isLeaving?.());
  });

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    leaveGuard.unregister(leaveGuardId);
  });

  function unregisterLeaveGuard() {
    leaveGuard.unregister(leaveGuardId);
  }

  function adoptDetail(updated: TDetail, reset = false, fromReload = false) {
    if (!fromReload) {
      reloadSeq++;
      loading = false;
    }
    const normalized = opts.normalizeDetail ? opts.normalizeDetail(updated) : updated;
    const prev = detail;
    const sameSlug = Boolean(
      prev && opts.getEntitySlug(prev) === opts.getEntitySlug(normalized)
    );
    detail = normalized;
    draft =
      !reset && sameSlug && prev && draft
        ? opts.rebaseDraft(draft, prev, normalized)
        : opts.createDraft(normalized);
    if (!opts.isDirty(normalized, draft)) {
      saveError = '';
    }
    opts.onAdopted?.(normalized, { reset, sameSlug });
  }

  async function restoreLostFocus(target?: HTMLElement | null) {
    await tick();
    if (destroyed || !focusIsLost()) return;
    if (target) target.focus({ preventScroll: true });
    else opts.focusHeading();
  }

  async function reload(resetDraftState = false, forceAttempt = false) {
    if (opts.isLeaving?.()) return;
    const reqSlug = opts.getSlug();
    const seq = ++reloadSeq;
    const retryingFromError = Boolean(loadError && !detail);

    if (!forceAttempt && typeof navigator !== 'undefined' && navigator.onLine === false) {
      loading = false;
      return;
    }

    const sameEntity = detail != null && opts.getEntitySlug(detail) === reqSlug;
    if (!sameEntity || retryingFromError) {
      loading = true;
    }

    try {
      const res = await opts.fetchDetail(reqSlug);
      if (destroyed || seq !== reloadSeq || opts.getSlug() !== reqSlug || opts.isLeaving?.()) {
        return;
      }
      offline.setServerReachable(true);
      if (opts.onFetched?.(res, reqSlug) === true) {
        return;
      }
      adoptDetail(res, resetDraftState, true);
      loadError = '';
      notFound = false;

      if (retryingFromError) {
        await tick();
        if (!destroyed && opts.getSlug() === reqSlug) {
          opts.focusHeading();
        }
      }
    } catch (e: unknown) {
      if (destroyed || seq !== reloadSeq || opts.getSlug() !== reqSlug || opts.isLeaving?.()) {
        return;
      }
      if (e instanceof ApiError && e.status === 404) {
        // A rename in flight moves the entity to a new slug before the route follows it.
        if (saving) return;
        detail = null;
        draft = null;
        loadError = '';
        notFound = true;
        opts.onNotFound?.();
        return;
      }
      if (isNetworkError(e)) {
        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
          offline.setServerReachable(false);
          return;
        }
        if (!detail || opts.getEntitySlug(detail) !== reqSlug) {
          loadError = 'Couldn’t reach the server. Check your connection and try again.';
        }
        return;
      }
      const msg = e instanceof Error && e.message ? e.message : opts.loadErrorFallback;
      if (!detail || opts.getEntitySlug(detail) !== reqSlug) {
        loadError = msg;
      }
    } finally {
      if (!destroyed && seq === reloadSeq) {
        loading = false;
      }
    }
  }

  function discard() {
    if (!detail || saving) return;
    draft = opts.createDraft(detail);
    saveError = '';
    void restoreLostFocus();
  }

  function beginSave() {
    saving = true;
    saveError = '';
    reloadSeq++;
    loading = false;
  }

  function finishSave(reqSlug: string, nextSlug = reqSlug) {
    const cur = opts.getSlug();
    if (!destroyed && (cur === reqSlug || cur === nextSlug)) {
      saving = false;
    }
  }

  $effect(() => {
    const currentSlug = opts.getSlug();
    untrack(() => {
      if (detail && opts.getEntitySlug(detail) === currentSlug) return;
      detail = null;
      draft = null;
      loadError = '';
      notFound = false;
      saving = false;
      saveError = '';
      opts.onResetForSlug?.();
      void reload(true);
    });
  });

  return {
    get detail() {
      return detail;
    },
    set detail(v: TDetail | null) {
      detail = v;
    },
    get draft() {
      return draft;
    },
    set draft(v: TDraft | null) {
      draft = v;
    },
    get loading() {
      return loading;
    },
    get loadError() {
      return loadError;
    },
    get notFound() {
      return notFound;
    },
    get saving() {
      return saving;
    },
    set saving(v: boolean) {
      saving = v;
    },
    get saveError() {
      return saveError;
    },
    set saveError(v: string) {
      saveError = v;
    },
    get isDirty() {
      return isDirty;
    },
    get destroyed() {
      return destroyed;
    },
    adoptDetail,
    reload,
    discard,
    beginSave,
    finishSave,
    restoreLostFocus,
    unregisterLeaveGuard,
  };
}

export function createBulkShelfUpdater(opts: {
  getSlug: () => string;
  getEntitySlug: () => string | null | undefined;
  isDestroyed: () => boolean;
  tagEntity: (
    entitySlug: string,
    body: { add_tags?: string[]; remove_tags?: string[] }
  ) => Promise<{ updated: number }>;
  onNotify: (msg: string, isErr?: boolean) => void;
  onOrganizationChanged?: () => void;
  reload: () => Promise<void>;
}): (tag: string, enabled: boolean) => Promise<void> {
  return async (tag: string, enabled: boolean) => {
    const entitySlug = opts.getEntitySlug();
    if (!entitySlug) return;
    const reqSlug = opts.getSlug();
    const remove = !enabled;
    const res = await opts.tagEntity(
      entitySlug,
      remove ? { remove_tags: [tag] } : { add_tags: [tag] }
    );
    if (opts.isDestroyed() || opts.getSlug() !== reqSlug) return;
    opts.onNotify(
      remove
        ? `Removed “${tag}” from ${res.updated} ${res.updated === 1 ? 'book' : 'books'}.`
        : `Put ${res.updated} ${res.updated === 1 ? 'book' : 'books'} on “${tag}”.`
    );
    opts.onOrganizationChanged?.();
    await opts.reload();
  };
}

export function createDeleteAndExitAction(opts: {
  unregisterLeaveGuard: () => void;
  onOrganizationChanged?: () => void;
  onNotify: (msg: string, isErr?: boolean) => void;
  onExit: () => void;
}) {
  let leaving = false;
  let pendingMsg = '';

  return {
    get isLeaving(): boolean {
      return leaving;
    },
    reset() {
      leaving = false;
      pendingMsg = '';
    },
    async confirm(action: () => Promise<string | null>) {
      leaving = true;
      try {
        const msg = await action();
        if (!msg) {
          leaving = false;
          return;
        }
        opts.unregisterLeaveGuard();
        pendingMsg = msg;
      } catch (e: unknown) {
        leaving = false;
        throw e;
      }
    },
    afterConfirm() {
      const msg = pendingMsg;
      pendingMsg = '';
      if (!msg) {
        leaving = false;
        return;
      }
      opts.onOrganizationChanged?.();
      opts.onNotify(msg);
      opts.onExit();
    },
  };
}
