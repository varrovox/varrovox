import { tick } from 'svelte';
import type { BookSummary } from './api';
import {
  getCurrentBackLayerId,
  hasBackLayerState,
  initBackStack,
  isCurrentBackLayerOrphaned,
  pushBackLayer,
  stripBackLayerState,
} from './backStack';
import { isAudioOnlyBook } from './format';
import { leaveGuard } from './leaveGuard';
import {
  NavMemory,
  bookBackLabelForPath,
  detailBackLabelForPath,
  evictDetailCacheForBook,
  resolveAudioReturnTarget,
  resolveStudioReturnTarget,
  type ArrivalKind,
} from './navMemory';
import {
  NAV_STATE_KEY,
  classicRedirectPath,
  isBookManageAudioHash,
  isListenHash,
  navPathname,
  normalizeNavPath,
  parseRouteHash,
  readNavStamp,
  routesEqual,
  type AppRoute,
} from './router';
import { setRouteSignals } from './routeSignals';
import {
  configureRouteUrlSync,
  extractHashQuery,
  flushPendingRouteUrlSync,
  resyncActiveRouteUrl,
} from './shelfUrl';
import { slugRenames, type RenamableKind } from './slugRenames';
import {
  captureFocusDescriptor,
  findFocusTarget,
  focusPageHeading,
  focusRespectingModality,
  hasOpenDialog,
  type FocusDescriptor,
} from './focus';

const BACK_SAFETY_TIMEOUT_MS = 2000;

const NAV_KEYS = new Set([
  'Tab',
  'Enter',
  ' ',
  'ArrowUp',
  'ArrowDown',
  'ArrowLeft',
  'ArrowRight',
  'Home',
  'End',
  'PageUp',
  'PageDown',
  'Escape',
  'Backspace',
]);

const SCROLL_KEYS = new Set([
  'ArrowUp',
  'ArrowDown',
  'PageUp',
  'PageDown',
  'Home',
  'End',
  ' ',
]);

function currentHashPath(): string {
  return normalizeNavPath(window.location.hash);
}

function isAsyncContentRoute(r: AppRoute): boolean {
  if (r.name === 'book' || r.name === 'series' || r.name === 'author' || r.name === 'collection') {
    return !r.manage;
  }
  return false;
}

function stampCurrentEntry(pos: number) {
  if (typeof window === 'undefined' || !window.history?.replaceState) return;
  const prev =
    window.history.state && typeof window.history.state === 'object'
      ? { ...window.history.state }
      : {};
  prev[NAV_STATE_KEY] = pos;
  try {
    window.history.replaceState(prev, '');
  } catch {}
}

export function isAudioOnlyRoute(
  r: AppRoute,
  book: Pick<BookSummary, 'has_epub' | 'is_legacy' | 'audio_source' | 'rendered_chapters'> | null,
  listenHash: boolean
): boolean {
  if (r.name !== 'read') return false;
  if (r.mode === 'player') {
    return !book || isAudioOnlyBook(book) || book.rendered_chapters > 0;
  }
  return book ? isAudioOnlyBook(book) : listenHash;
}

interface PendingScrollRestore {
  pos: number;
  path: string;
  y: number;
}

interface PendingRouteFocus {
  pos: number;
  path: string;
  kind: ArrivalKind;
  viaKeyboard: boolean;
}

interface PendingBack {
  fromPos: number;
  target: string;
  hopsLeft: number;
  sawPopState: boolean;
  timer: ReturnType<typeof setTimeout> | null;
}

interface PendingOrphanReturn {
  pos: number;
  path: string;
  cameFromPendingBack: boolean;
  timer: ReturnType<typeof setTimeout>;
}

interface PendingDeleteReplace {
  expectedPos: number;
  listPath: string;
  timer: ReturnType<typeof setTimeout>;
}

export interface NavigationOptions {
  getBookBySlug: (slug: string) => BookSummary | null;
  isSlugInUse: (kind: RenamableKind, slug: string) => boolean;
  onSlugRenamedLocal: (kind: RenamableKind, from: string, to: string) => void;
  onReturnedToShelf: () => void;
  getShellEl: () => HTMLElement | null;
  getMainPageEl: () => HTMLElement | null;
  isQuietReaderRoute: () => boolean;
}

export function createAppNavigation(opts: NavigationOptions) {
  if (typeof window !== 'undefined') {
    const initialClassicDest = classicRedirectPath(window.location.hash);
    if (initialClassicDest) {
      const targetUrl = `${window.location.pathname}${window.location.search}#${initialClassicDest}`;
      try {
        window.history.replaceState(window.history.state, '', targetUrl);
      } catch {
        window.location.hash = '#' + initialClassicDest;
      }
    }
  }

  const initialStamp =
    typeof window !== 'undefined' ? readNavStamp(window.history.state) : null;
  const navMemory = new NavMemory(currentHashPath(), { initialStamp });
  if (navMemory.initialNeedsStamp) {
    stampCurrentEntry(navMemory.currentPos());
  }

  let pendingScrollRestore: PendingScrollRestore | null = null;
  let pendingRouteFocus: PendingRouteFocus | null = null;
  let pendingBack: PendingBack | null = null;
  let pendingOrphanReturn: PendingOrphanReturn | null = null;
  let pendingReplaceCleanup: (() => void) | null = null;
  let pendingDeleteReplace: PendingDeleteReplace | null = null;
  let scrollRestoreRaf = 0;
  let inProgrammaticHashNav = false;
  let lastInputWasKeyboard = false;

  let loadedEntityTitle = $state<{ key: string; name: string } | null>(null);
  let leavePromptOpen = $state(false);

  leaveGuard.configure({
    pushBackLayer,
    getLayerId: getCurrentBackLayerId,
  });
  configureRouteUrlSync({
    isBackLayerOrphaned: isCurrentBackLayerOrphaned,
    readNavStamp,
    normalizePath: normalizeNavPath,
  });

  let route = $state<AppRoute>(parseRouteHash(window.location.hash));
  let routeHashQuery = $state(extractHashQuery(window.location.hash));
  let arrivalKind = $state<ArrivalKind>('push');
  let currentNavPos = $state(navMemory.currentPos());
  let previousNavPath = $state<string | null>(navMemory.previousPath());
  let bookReturnPath = $state(navMemory.resolveBookReturnPath());
  let bookReturnLabel = $derived(bookBackLabelForPath(bookReturnPath));
  let seriesReturnPath = $state(navMemory.resolveDetailReturnPath('/series'));
  let authorReturnPath = $state(navMemory.resolveDetailReturnPath('/authors'));
  let collectionReturnPath = $state(navMemory.resolveDetailReturnPath('/collections'));
  let seriesReturnLabel = $derived(detailBackLabelForPath(seriesReturnPath, 'Series'));
  let authorReturnLabel = $derived(detailBackLabelForPath(authorReturnPath, 'Authors'));
  let collectionReturnLabel = $derived(detailBackLabelForPath(collectionReturnPath, 'Collections'));
  let audioReturnTarget = $derived(
    route.name === 'book' ? resolveAudioReturnTarget(previousNavPath, route.slug) : null
  );
  let studioReturnTarget = $derived(
    route.name === 'studio' ? resolveStudioReturnTarget(previousNavPath, route.slug) : null
  );
  let isListenRoute = $state(isListenHash(window.location.hash));
  let isBookManageAudio = $state(isBookManageAudioHash(window.location.hash));

  function syncNavDerived() {
    currentNavPos = navMemory.currentPos();
    previousNavPath = navMemory.previousPath();
    bookReturnPath = navMemory.resolveBookReturnPath();
    seriesReturnPath = navMemory.resolveDetailReturnPath('/series');
    authorReturnPath = navMemory.resolveDetailReturnPath('/authors');
    collectionReturnPath = navMemory.resolveDetailReturnPath('/collections');
  }

  function cancelPendingScrollRestore() {
    pendingScrollRestore = null;
    if (scrollRestoreRaf) {
      cancelAnimationFrame(scrollRestoreRaf);
      scrollRestoreRaf = 0;
    }
  }

  function clearPendingBack() {
    if (pendingBack) {
      if (pendingBack.timer !== null) clearTimeout(pendingBack.timer);
      pendingBack = null;
    }
  }

  function clearPendingOrphanReturn() {
    if (pendingOrphanReturn) {
      clearTimeout(pendingOrphanReturn.timer);
      pendingOrphanReturn = null;
    }
  }

  function cancelPendingReplaceAfterDialog() {
    if (pendingReplaceCleanup) {
      pendingReplaceCleanup();
      pendingReplaceCleanup = null;
    }
    if (pendingDeleteReplace) {
      clearTimeout(pendingDeleteReplace.timer);
      pendingDeleteReplace = null;
    }
  }

  function handleShelfUrlSynced(path: string) {
    navMemory.replaceCurrent(path);
    syncNavDerived();
  }

  function saveOutgoingScroll() {
    const curPos = navMemory.currentPos();
    const container = opts.getShellEl() ?? opts.getMainPageEl();
    const focusDesc = captureFocusDescriptor(document.activeElement, container);
    navMemory.saveFocus(curPos, focusDesc);
    if (pendingScrollRestore && pendingScrollRestore.pos === curPos) {
      return;
    }
    navMemory.saveScroll(curPos, window.scrollY);
  }

  function assignRouteState(
    nextRoute: AppRoute,
    query: string,
    listen: boolean,
    bookManageAudio: boolean
  ) {
    route = nextRoute;
    routeHashQuery = query;
    isListenRoute = listen;
    isBookManageAudio = bookManageAudio;
  }

  function syncRouteFromWindowHash() {
    const hash = window.location.hash;
    assignRouteState(
      parseRouteHash(hash),
      extractHashQuery(hash),
      isListenHash(hash),
      isBookManageAudioHash(hash)
    );
  }

  function isReaderRouteTarget(r: AppRoute, listenHash: boolean): boolean {
    if (r.name !== 'read') return false;
    return !isAudioOnlyRoute(r, opts.getBookBySlug(r.slug), listenHash);
  }

  function armPendingRouteFocus(
    pos: number,
    path: string,
    kind: ArrivalKind,
    r: AppRoute,
    listenHash: boolean
  ) {
    if (isReaderRouteTarget(r, listenHash)) {
      pendingRouteFocus = null;
      return;
    }
    pendingRouteFocus = {
      pos,
      path: normalizeNavPath(path),
      kind,
      viaKeyboard: lastInputWasKeyboard,
    };
  }

  function applyPendingRouteFocus() {
    const pending = pendingRouteFocus;
    if (!pending) return;
    const curPath = currentHashPath();
    const curPos = navMemory.currentPos();
    if (pending.pos !== curPos || navPathname(pending.path) !== navPathname(curPath)) {
      pendingRouteFocus = null;
      return;
    }
    if (opts.isQuietReaderRoute() || hasOpenDialog()) {
      pendingRouteFocus = null;
      return;
    }
    const mainPageEl = opts.getMainPageEl();
    if (!mainPageEl) return;

    if (pending.kind === 'history') {
      const saved = navMemory.getFocus<FocusDescriptor>(curPos);
      const target = findFocusTarget(opts.getShellEl() ?? mainPageEl, saved);
      if (target) {
        pendingRouteFocus = null;
        focusRespectingModality(target, pending.viaKeyboard);
        return;
      }
    }

    if (focusPageHeading(mainPageEl, pending.viaKeyboard)) {
      pendingRouteFocus = null;
    }
  }

  function applyPendingScroll(expectedPath?: string) {
    const pending = pendingScrollRestore;
    if (!pending) return;
    const curPath = currentHashPath();
    const curPos = navMemory.currentPos();
    if (pending.pos !== curPos || navPathname(pending.path) !== navPathname(curPath)) return;
    if (expectedPath && navPathname(expectedPath) !== navPathname(curPath)) return;
    const targetY = pending.y;
    cancelPendingScrollRestore();
    window.scrollTo(0, targetY);
    scrollRestoreRaf = requestAnimationFrame(() => {
      scrollRestoreRaf = 0;
      if (
        navMemory.currentPos() === curPos &&
        navPathname(currentHashPath()) === navPathname(curPath) &&
        Math.abs(window.scrollY - targetY) > 2
      ) {
        window.scrollTo(0, targetY);
      }
    });
  }

  function handleAsyncContentReady() {
    applyPendingScroll();
    applyPendingRouteFocus();
  }

  setRouteSignals({
    reportTitle(entityKey: string, name: string) {
      const clean = name.trim();
      if (!entityKey || !clean) return;
      if (loadedEntityTitle?.key === entityKey && loadedEntityTitle.name === clean) return;
      loadedEntityTitle = { key: entityKey, name: clean };
    },
    reportReady() {
      applyPendingRouteFocus();
    },
  });

  function armPendingBackTimer(pb: PendingBack) {
    if (pb.timer !== null) clearTimeout(pb.timer);
    pb.timer = setTimeout(() => {
      if (pendingBack !== pb || pb.sawPopState) return;
      const expected = pb.target;
      pendingBack = null;
      if (currentHashPath() !== expected) {
        navigate(expected);
      }
    }, BACK_SAFETY_TIMEOUT_MS);
  }

  function navigate(path: string) {
    flushPendingRouteUrlSync();
    cancelPendingReplaceAfterDialog();
    clearPendingBack();
    clearPendingOrphanReturn();
    const prevRoute = route;
    const classicDest = classicRedirectPath(path);
    const dest = normalizeNavPath(classicDest ?? path);
    navMemory.replaceCurrent(currentHashPath());
    saveOutgoingScroll();
    cancelPendingScrollRestore();
    if (prevRoute.name === 'read') {
      evictDetailCacheForBook(prevRoute.slug);
    }
    const pushed = navMemory.recordPush(dest);
    arrivalKind = 'push';
    syncNavDerived();
    if (pushed.kind === 'push') {
      inProgrammaticHashNav = true;
      try {
        window.location.hash = '#' + dest;
        stampCurrentEntry(pushed.pos);
      } finally {
        inProgrammaticHashNav = false;
      }
    }
    syncRouteFromWindowHash();
    if (pushed.kind === 'push') {
      armPendingRouteFocus(pushed.pos, dest, 'push', route, isListenRoute);
    }
    if (route.name === 'shelf' && prevRoute.name !== 'shelf') {
      opts.onReturnedToShelf();
    }
    void tick().then(() => {
      if (!pendingScrollRestore) {
        window.scrollTo(0, 0);
      }
      if (!isAsyncContentRoute(route) && route.name !== 'read') {
        applyPendingRouteFocus();
      }
    });
  }

  function replaceCurrentRoute(path: string, focusHeadingAfter = false) {
    cancelPendingReplaceAfterDialog();
    clearPendingBack();
    clearPendingOrphanReturn();
    cancelPendingScrollRestore();
    const dest = normalizeNavPath(path);
    const prevState = stripBackLayerState(window.history.state);
    prevState[NAV_STATE_KEY] = navMemory.currentPos();
    const targetUrl = `${window.location.pathname}${window.location.search}#${dest}`;
    try {
      window.history.replaceState(prevState, '', targetUrl);
    } catch {
      window.location.hash = '#' + dest;
    }
    navMemory.replaceCurrent(dest);
    syncNavDerived();
    syncRouteFromWindowHash();
    if (focusHeadingAfter) {
      armPendingRouteFocus(navMemory.currentPos(), dest, 'push', route, isListenRoute);
      void tick().then(() => {
        if (!pendingScrollRestore) window.scrollTo(0, 0);
        if (!isAsyncContentRoute(route) && route.name !== 'read') {
          applyPendingRouteFocus();
        }
      });
    }
  }

  /**
   * Replace the current route after a closing ConfirmDialog's backStack `history.back()`
   * finishes stepping off its synthetic layer entry. When `deletedDetailPath` sits
   * directly below the manage page in session history, overwrite the manage entry, step
   * back onto the deleted detail entry without flashing its 404, and replace that entry
   * with `path` too so Back lands on the list (or prior screen) instead of a 404.
   */
  function replaceRouteAfterDialog(path: string, deletedDetailPath?: string) {
    cancelPendingReplaceAfterDialog();
    const dest = normalizeNavPath(path);
    const deletedNorm = deletedDetailPath ? normalizeNavPath(deletedDetailPath) : '';

    const applyReplace = () => {
      const prevPath = navMemory.previousPath();
      const prevPos = navMemory.previousPos();
      if (deletedNorm && prevPath === deletedNorm && prevPos !== null) {
        const st = stripBackLayerState(window.history.state);
        st[NAV_STATE_KEY] = navMemory.currentPos();
        const targetUrl = `${window.location.pathname}${window.location.search}#${dest}`;
        try {
          window.history.replaceState(st, '', targetUrl);
        } catch {}
        navMemory.replaceCurrent(dest);

        const pdr: PendingDeleteReplace = {
          expectedPos: prevPos,
          listPath: dest,
          timer: setTimeout(() => {
            if (pendingDeleteReplace !== pdr) return;
            pendingDeleteReplace = null;
            replaceCurrentRoute(dest, true);
          }, 400),
        };
        pendingDeleteReplace = pdr;
        window.history.back();
        return;
      }
      replaceCurrentRoute(dest, true);
    };

    if (getCurrentBackLayerId() === 0) {
      applyReplace();
      return;
    }
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      if (pendingReplaceCleanup) {
        pendingReplaceCleanup();
        pendingReplaceCleanup = null;
      }
      applyReplace();
    };
    const onPop = () => {
      queueMicrotask(() => {
        if (getCurrentBackLayerId() === 0) finish();
      });
    };
    const timer = setTimeout(finish, 250);
    window.addEventListener('popstate', onPop);
    pendingReplaceCleanup = () => {
      clearTimeout(timer);
      window.removeEventListener('popstate', onPop);
    };
  }

  function correctRenamedUrl(): boolean {
    const moved = slugRenames.resolve(currentHashPath(), (k, s) => opts.isSlugInUse(k, s));
    if (!moved) return false;
    try {
      window.history.replaceState(
        window.history.state,
        '',
        `${window.location.pathname}${window.location.search}#${moved}`
      );
    } catch {
      return false;
    }
    return true;
  }

  function handleSlugRenamed(kind: RenamableKind, from: string, to: string) {
    slugRenames.record(kind, from, to);
    opts.onSlugRenamedLocal(kind, from, to);
    navMemory.rewritePaths((p) => slugRenames.resolve(p));
    if (correctRenamedUrl()) {
      navMemory.replaceCurrent(currentHashPath());
      syncNavDerived();
      route = parseRouteHash(window.location.hash);
      routeHashQuery = extractHashQuery(window.location.hash);
    }
  }

  function goBack(target: string) {
    if (pendingBack) return;
    flushPendingRouteUrlSync();
    clearPendingOrphanReturn();
    const dest = normalizeNavPath(target);
    navMemory.replaceCurrent(currentHashPath());
    if (!navMemory.canGoBackTo(dest)) {
      navigate(dest);
      return;
    }
    saveOutgoingScroll();
    const pb: PendingBack = {
      fromPos: navMemory.currentPos(),
      target: dest,
      hopsLeft: 5,
      sawPopState: false,
      timer: null,
    };
    armPendingBackTimer(pb);
    pendingBack = pb;
    window.history.back();
  }

  function guardedNavigate(path: string) {
    flushPendingRouteUrlSync();
    const dest = normalizeNavPath(classicRedirectPath(path) ?? path);
    if (dest === currentHashPath()) return;
    leaveGuard.requestLeave(() => navigate(path));
  }

  function guardedGoBack(target: string) {
    leaveGuard.requestLeave(() => goBack(target));
  }

  function handleBrowserArrival(fromPopState: boolean, ignoreOrphan = false) {
    if (inProgrammaticHashNav) return;
    correctRenamedUrl();
    const nextHashPath = currentHashPath();
    const incomingStamp = readNavStamp(window.history.state);
    const next = parseRouteHash(window.location.hash);
    const nextListen = isListenHash(window.location.hash);
    const nextClassicDest = classicRedirectPath(window.location.hash);
    const nextBookManageAudio = isBookManageAudioHash(window.location.hash);

    if (pendingDeleteReplace) {
      const pdr = pendingDeleteReplace;
      if (fromPopState && incomingStamp === pdr.expectedPos) {
        clearTimeout(pdr.timer);
        pendingDeleteReplace = null;
        navMemory.recordArrival(nextHashPath, incomingStamp);
        syncNavDerived();
        replaceCurrentRoute(pdr.listPath, true);
        return;
      }
      clearTimeout(pdr.timer);
      pendingDeleteReplace = null;
    }

    let cameFromPendingBack = false;
    if (pendingBack) {
      const pb = pendingBack;
      if (fromPopState) {
        pb.sawPopState = true;
        if (pb.timer !== null) {
          clearTimeout(pb.timer);
          pb.timer = null;
        }
      }
      if (incomingStamp === pb.fromPos) {
        if (fromPopState) {
          queueMicrotask(() => {
            if (pendingBack !== pb) return;
            if (readNavStamp(window.history.state) !== pb.fromPos) return;
            if (!hasBackLayerState(window.history.state) && pb.hopsLeft > 0) {
              pb.hopsLeft--;
              pb.sawPopState = false;
              armPendingBackTimer(pb);
              window.history.back();
            } else {
              clearPendingBack();
            }
          });
        }
        return;
      }
      clearPendingBack();
      if (nextHashPath !== pb.target) {
        const mismatch = navMemory.recordArrival(nextHashPath, incomingStamp);
        if (mismatch.needsStamp) stampCurrentEntry(mismatch.pos);
        syncNavDerived();
        navigate(pb.target);
        return;
      }
      cameFromPendingBack = true;
    }

    const prevPos = navMemory.currentPos();
    const prevRoute = route;

    if (
      !ignoreOrphan &&
      incomingStamp !== null &&
      incomingStamp !== prevPos &&
      isCurrentBackLayerOrphaned()
    ) {
      if (fromPopState) {
        if (pendingOrphanReturn && pendingOrphanReturn.pos === incomingStamp) {
          clearTimeout(pendingOrphanReturn.timer);
          pendingOrphanReturn.cameFromPendingBack ||= cameFromPendingBack;
          pendingOrphanReturn.timer = setTimeout(() => {
            if (!pendingOrphanReturn || pendingOrphanReturn.pos !== incomingStamp) return;
            handleBrowserArrival(false, true);
          }, 200);
        } else {
          clearPendingOrphanReturn();
          pendingOrphanReturn = {
            pos: incomingStamp,
            path: nextHashPath,
            cameFromPendingBack,
            timer: setTimeout(() => {
              if (!pendingOrphanReturn || pendingOrphanReturn.pos !== incomingStamp) return;
              handleBrowserArrival(false, true);
            }, 200),
          };
        }
        return;
      }
      if (pendingOrphanReturn && pendingOrphanReturn.pos === incomingStamp) {
        return;
      }
    }

    let effectiveHashPath = nextHashPath;
    if (pendingOrphanReturn) {
      if (pendingOrphanReturn.pos === incomingStamp) {
        effectiveHashPath = pendingOrphanReturn.path;
        cameFromPendingBack = cameFromPendingBack || pendingOrphanReturn.cameFromPendingBack;
      }
      clearPendingOrphanReturn();
    }

    if (
      !cameFromPendingBack &&
      !nextClassicDest &&
      incomingStamp !== null &&
      incomingStamp === prevPos &&
      routesEqual(route, next) &&
      isBookManageAudio === nextBookManageAudio
    ) {
      if (isListenRoute !== nextListen) isListenRoute = nextListen;
      navMemory.replaceCurrent(effectiveHashPath);
      syncNavDerived();
      return;
    }

    if (!cameFromPendingBack) {
      saveOutgoingScroll();
    }
    cancelPendingScrollRestore();
    if (prevRoute.name === 'read') {
      evictDetailCacheForBook(prevRoute.slug);
    }

    const outcome = navMemory.recordArrival(effectiveHashPath, incomingStamp);
    if (outcome.needsStamp) {
      stampCurrentEntry(outcome.pos);
    }
    syncNavDerived();

    if (nextClassicDest) {
      arrivalKind = outcome.kind === 'history' ? 'history' : 'push';
      replaceCurrentRoute(nextClassicDest);
      void tick().then(() => {
        if (!pendingScrollRestore) {
          window.scrollTo(0, 0);
        }
      });
      return;
    }

    const effectiveQuery = extractHashQuery(effectiveHashPath);
    if (outcome.kind === 'history') {
      arrivalKind = 'history';
      const savedY = navMemory.getScroll(outcome.pos);
      pendingScrollRestore = { pos: outcome.pos, path: outcome.path, y: savedY };
      assignRouteState(next, effectiveQuery, nextListen, nextBookManageAudio);
      armPendingRouteFocus(outcome.pos, outcome.path, 'history', next, nextListen);
      if (route.name === 'shelf' && prevRoute.name !== 'shelf') {
        opts.onReturnedToShelf();
      }
      if (!isAsyncContentRoute(next)) {
        void tick().then(() => {
          applyPendingScroll(outcome.path);
          if (next.name !== 'read') {
            applyPendingRouteFocus();
          }
        });
      }
    } else if (outcome.kind === 'push') {
      arrivalKind = 'push';
      assignRouteState(next, effectiveQuery, nextListen, nextBookManageAudio);
      armPendingRouteFocus(outcome.pos, outcome.path, 'push', next, nextListen);
      if (route.name === 'shelf' && prevRoute.name !== 'shelf') {
        opts.onReturnedToShelf();
      }
      void tick().then(() => {
        if (!pendingScrollRestore) {
          window.scrollTo(0, 0);
        }
        if (!isAsyncContentRoute(next) && next.name !== 'read') {
          applyPendingRouteFocus();
        }
      });
    } else {
      assignRouteState(next, effectiveQuery, nextListen, nextBookManageAudio);
    }
  }

  function mount(): () => void {
    if ('scrollRestoration' in window.history) {
      window.history.scrollRestoration = 'manual';
    }

    const onGlobalKeydown = (e: KeyboardEvent) => {
      if (NAV_KEYS.has(e.key)) lastInputWasKeyboard = true;
    };
    const onGlobalPointerdown = () => {
      lastInputWasKeyboard = false;
    };
    const onUserScrollIntent = () => {
      if (pendingScrollRestore || scrollRestoreRaf) cancelPendingScrollRestore();
    };
    const onUserScrollKey = (e: KeyboardEvent) => {
      if (!pendingScrollRestore && !scrollRestoreRaf) return;
      if (SCROLL_KEYS.has(e.key)) cancelPendingScrollRestore();
    };

    window.addEventListener('keydown', onGlobalKeydown, true);
    window.addEventListener('pointerdown', onGlobalPointerdown, true);
    window.addEventListener('wheel', onUserScrollIntent, { passive: true });
    window.addEventListener('touchmove', onUserScrollIntent, { passive: true });
    window.addEventListener('keydown', onUserScrollKey, { passive: true });

    const offLeavePrompt = leaveGuard.onPromptChange((open) => {
      leavePromptOpen = open;
    });

    const onPopState = () => handleBrowserArrival(true);
    const onHash = () => handleBrowserArrival(false);
    const onPostPopState = () => {
      resyncActiveRouteUrl();
    };
    window.addEventListener('popstate', onPopState);
    window.addEventListener('hashchange', onHash);
    // Register backStack's popstate listener AFTER navigation's so route arrivals run
    // before backStack steps past orphaned layers, and register onPostPopState AFTER
    // backStack so closing a sheet or search layer resyncs the base history entry URL.
    initBackStack();
    window.addEventListener('popstate', onPostPopState);

    return () => {
      offLeavePrompt();
      cancelPendingReplaceAfterDialog();
      clearPendingBack();
      clearPendingOrphanReturn();
      cancelPendingScrollRestore();
      window.removeEventListener('keydown', onGlobalKeydown, true);
      window.removeEventListener('pointerdown', onGlobalPointerdown, true);
      window.removeEventListener('wheel', onUserScrollIntent);
      window.removeEventListener('touchmove', onUserScrollIntent);
      window.removeEventListener('keydown', onUserScrollKey);
      window.removeEventListener('popstate', onPopState);
      window.removeEventListener('popstate', onPostPopState);
      window.removeEventListener('hashchange', onHash);
    };
  }

  return {
    get route() {
      return route;
    },
    get routeHashQuery() {
      return routeHashQuery;
    },
    get arrivalKind() {
      return arrivalKind;
    },
    get currentNavPos() {
      return currentNavPos;
    },
    get bookReturnPath() {
      return bookReturnPath;
    },
    get bookReturnLabel() {
      return bookReturnLabel;
    },
    get seriesReturnPath() {
      return seriesReturnPath;
    },
    get seriesReturnLabel() {
      return seriesReturnLabel;
    },
    get authorReturnPath() {
      return authorReturnPath;
    },
    get authorReturnLabel() {
      return authorReturnLabel;
    },
    get collectionReturnPath() {
      return collectionReturnPath;
    },
    get collectionReturnLabel() {
      return collectionReturnLabel;
    },
    get audioReturnTarget() {
      return audioReturnTarget;
    },
    get studioReturnTarget() {
      return studioReturnTarget;
    },
    get isListenRoute() {
      return isListenRoute;
    },
    get isBookManageAudio() {
      return isBookManageAudio;
    },
    get loadedEntityTitle() {
      return loadedEntityTitle;
    },
    get leavePromptOpen() {
      return leavePromptOpen;
    },
    set leavePromptOpen(v: boolean) {
      leavePromptOpen = v;
    },
    navigate,
    guardedNavigate,
    goBack,
    guardedGoBack,
    replaceCurrentRoute,
    replaceRouteAfterDialog,
    handleSlugRenamed,
    handleShelfUrlSynced,
    handleAsyncContentReady,
    mount,
  };
}
