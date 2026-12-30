import { onDestroy, tick, untrack } from 'svelte';
import { covers } from './covers.svelte';
import { classifyDetailError, type DetailEntityNoun, type DetailLoadError } from './detail';
import { detailResponseCache, viewStateCache } from './navMemory';
import { offline } from './offline.svelte';
import { getRouteSignals } from './routeSignals';

const COALESCE_WINDOW_MS = 10_000;

export function isBrowserOffline(): boolean {
  return typeof navigator !== 'undefined' && navigator.onLine === false;
}

export interface DetailLoaderOptions<TDetail, TView extends Record<string, unknown>> {
  kind: DetailEntityNoun;
  getSlug: () => string;
  getNavPos: () => number | undefined;
  getRestoreViewState: () => boolean;
  fetchDetail: (slug: string) => Promise<TDetail>;
  getEntitySlug: (detail: TDetail) => string | undefined;
  getEntityName: (detail: TDetail) => string | undefined;
  defaultViewState: () => TView;
  onResetForSlug?: () => void;
  onContentReady?: () => void;
  focusHeading: () => void;
  focusRetry: () => void;
}

export interface DetailLoader<TDetail, TView extends Record<string, unknown>> {
  readonly detail: TDetail | null;
  readonly loading: boolean;
  readonly retrying: boolean;
  readonly loadError: DetailLoadError | null;
  readonly view: TView;
  updateView: (patch: Partial<TView>) => void;
  reload: (opts?: { userInitiated?: boolean; force?: boolean }) => Promise<void>;
}

export function createDetailLoader<TDetail, TView extends Record<string, unknown>>(
  opts: DetailLoaderOptions<TDetail, TView>
): DetailLoader<TDetail, TView> {
  function cacheKeyFor(s: string): string {
    return `${opts.kind}:${s}`;
  }

  const initialSlug = untrack(() => opts.getSlug());
  const initialNavPos = untrack(() => opts.getNavPos());
  const initialCached = detailResponseCache.get(cacheKeyFor(initialSlug)) as TDetail | undefined;
  const initialView =
    untrack(() => opts.getRestoreViewState()) && initialNavPos != null
      ? (viewStateCache.get(initialNavPos) as TView | undefined)
      : undefined;

  let detail = $state<TDetail | null>(initialCached ?? null);
  let loading = $state(!initialCached);
  let retrying = $state(false);
  let loadError = $state<DetailLoadError | null>(null);
  let view = $state<TView>({ ...opts.defaultViewState(), ...(initialView ?? {}) });

  let destroyed = false;
  let loadSeq = 0;
  let inFlightSlug: string | null = null;
  let inFlightStartedAt = 0;
  let queuedReload = false;
  let initializedSlug: string | null = null;
  let readySignaledForSlug = '';
  const routeSignals = getRouteSignals();

  $effect(() => {
    const currentSlug = opts.getSlug();
    const name = detail ? opts.getEntityName(detail)?.trim() : '';
    if (name && currentSlug) {
      routeSignals?.reportTitle(`${opts.kind}:${currentSlug}`, name);
    }
  });

  function persistViewState() {
    const pos = opts.getNavPos();
    if (pos == null) return;
    viewStateCache.set(pos, { ...view });
  }

  function updateView(patch: Partial<TView>) {
    view = { ...view, ...patch };
    persistViewState();
  }

  async function signalContentReady(reqSlug: string) {
    if (readySignaledForSlug === reqSlug) return;
    readySignaledForSlug = reqSlug;
    await tick();
    if (!destroyed && opts.getSlug() === reqSlug) {
      opts.onContentReady?.();
    }
  }

  async function reload(reloadOpts: { userInitiated?: boolean; force?: boolean } = {}) {
    const reqSlug = opts.getSlug();
    const userInitiated = Boolean(reloadOpts.userInitiated);
    const force = Boolean(reloadOpts.force) || userInitiated;

    const inFlightAgeMs = inFlightSlug === reqSlug ? Date.now() - inFlightStartedAt : Infinity;
    if (!force && inFlightSlug === reqSlug && inFlightAgeMs < COALESCE_WINDOW_MS) {
      queuedReload = true;
      return;
    }

    const seq = ++loadSeq;
    queuedReload = false;
    const hasLoadedCurrent = detail != null && opts.getEntitySlug(detail) === reqSlug;
    const wasShowingError = Boolean(loadError && !hasLoadedCurrent);

    if (userInitiated) {
      covers.invalidate();
    }

    if (!userInitiated && isBrowserOffline()) {
      inFlightSlug = null;
      inFlightStartedAt = 0;
      if (!hasLoadedCurrent) {
        detail = null;
        loadError = classifyDetailError(null, opts.kind, true);
      }
      loading = false;
      retrying = false;
      return;
    }

    inFlightSlug = reqSlug;
    inFlightStartedAt = Date.now();
    if (wasShowingError) {
      if (userInitiated) {
        retrying = true;
      }
    } else if (!hasLoadedCurrent) {
      loading = true;
      loadError = null;
    }

    try {
      const normalized = await opts.fetchDetail(reqSlug);
      if (destroyed || seq !== loadSeq || opts.getSlug() !== reqSlug) return;
      offline.setServerReachable(true);
      detail = normalized;
      detailResponseCache.set(cacheKeyFor(reqSlug), normalized);
      loadError = null;
      loading = false;
      retrying = false;
      void signalContentReady(reqSlug);
      if (wasShowingError && userInitiated) {
        await tick();
        if (!destroyed && opts.getSlug() === reqSlug) {
          opts.focusHeading();
        }
      }
    } catch (err: unknown) {
      if (destroyed || seq !== loadSeq || opts.getSlug() !== reqSlug) return;
      const classified = classifyDetailError(err, opts.kind, isBrowserOffline());
      if (classified.replaceLoaded) {
        detailResponseCache.delete(cacheKeyFor(reqSlug));
        detail = null;
        loadError = classified;
      } else if (!hasLoadedCurrent) {
        detail = null;
        loadError = classified;
      }
      loading = false;
      retrying = false;
      if (wasShowingError && userInitiated && loadError?.kind === 'error') {
        await tick();
        if (!destroyed && opts.getSlug() === reqSlug && document.activeElement === document.body) {
          opts.focusRetry();
        }
      }
    } finally {
      if (seq === loadSeq) {
        if (inFlightSlug === reqSlug) {
          inFlightSlug = null;
          inFlightStartedAt = 0;
        }
        if (!destroyed && opts.getSlug() === reqSlug && queuedReload) {
          queuedReload = false;
          void reload();
        }
      }
    }
  }

  $effect(() => {
    const currentSlug = opts.getSlug();
    untrack(() => {
      const isInitialMount = initializedSlug === null && currentSlug === initialSlug;
      initializedSlug = currentSlug;
      if (!isInitialMount) {
        inFlightSlug = null;
        inFlightStartedAt = 0;
        queuedReload = false;
        readySignaledForSlug = '';
        const cached = detailResponseCache.get(cacheKeyFor(currentSlug)) as TDetail | undefined;
        const pos = opts.getNavPos();
        const savedView =
          opts.getRestoreViewState() && pos != null
            ? (viewStateCache.get(pos) as TView | undefined)
            : undefined;
        detail = cached ?? null;
        loading = !cached;
        retrying = false;
        loadError = null;
        view = { ...opts.defaultViewState(), ...(savedView ?? {}) };
        opts.onResetForSlug?.();
      }
      if (detail != null && opts.getEntitySlug(detail) === currentSlug) {
        void signalContentReady(currentSlug);
      }
      void reload();
    });
  });

  onDestroy(() => {
    destroyed = true;
    loadSeq++;
    inFlightSlug = null;
    queuedReload = false;
  });

  return {
    get detail() {
      return detail;
    },
    get loading() {
      return loading;
    },
    get retrying() {
      return retrying;
    },
    get loadError() {
      return loadError;
    },
    get view() {
      return view;
    },
    updateView,
    reload,
  };
}
