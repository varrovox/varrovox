<script lang="ts">
  import { onMount, tick } from 'svelte';
  import {
    api,
    ApiError,
    CLIENT_ID,
    isAudioOnlyBook,
    isNetworkError,
    jobKindLabel,
    parseJobParams,
    type ActiveImportState,
    type AuthorSummary,
    type BookSummary,
    type ClearableJobStatus,
    type CollectionSummary,
    type JobRow,
    type RemoteWorkerInfo,
    type SeriesSummary,
    type ServerMeta,
  } from './lib/api';
  import { findUnresolvedFailedJobs, upsertJobList } from './lib/activity';
  import {
    getCurrentBackLayerId,
    initBackStack,
    isCurrentBackLayerOrphaned,
    pushBackLayer,
  } from './lib/backStack';
  import { LEAVE_GUARD_COPY, leaveGuard } from './lib/leaveGuard';
  import { slugRenames, type RenamableKind } from './lib/slugRenames';
  import {
    NAV_STATE_KEY,
    NavMemory,
    bookBackLabelForPath,
    detailBackLabelForPath,
    evictAllDetailCache,
    evictDetailCacheForBook,
    navPathname,
    normalizeNavPath,
    readNavStamp,
    resolveAudioReturnTarget,
    resolveStudioReturnTarget,
    type ArrivalKind,
  } from './lib/navMemory';
  import { offline } from './lib/offline.svelte';
  import { parseRouteHash, type AppRoute } from './lib/readerSync';
  import { setRouteSignals } from './lib/routeSignals';
  import { formatPageTitle, resolveKnownEntityTitle } from './lib/routeTitle';
  import { preferNativeShare, shareActionIcon, shareActionLabel } from './lib/share';
  import { computeAvailableGenres, displayBookTitle } from './lib/shelf';
  import {
    configureRouteUrlSync,
    extractHashQuery,
    flushPendingRouteUrlSync,
    resyncActiveRouteUrl,
  } from './lib/shelfUrl';
  import { isBookManageAudioHash } from './lib/manageAudio';
  import EpubReader from './components/EpubReader.svelte';
  import TopBar, { resolveActiveSection } from './shell/TopBar.svelte';
  import TabBar from './shell/TabBar.svelte';
  import ManageSheet from './shell/ManageSheet.svelte';
  import AddBookDialog from './shell/AddBookDialog.svelte';
  import OfflineSheet from './shell/OfflineSheet.svelte';
  import EreaderSyncDialog from './shell/EreaderSyncDialog.svelte';
  import ApiTokensDialog from './shell/ApiTokensDialog.svelte';
  import InstallAppDialog from './shell/InstallAppDialog.svelte';
  import RequestsSheet from './shell/RequestsSheet.svelte';
  import ActivitySheet from './shell/ActivitySheet.svelte';
  import LibrariesSheet from './shell/LibrariesSheet.svelte';
  import OrganizeSheet from './shell/OrganizeSheet.svelte';
  import UsersSheet from './shell/UsersSheet.svelte';
  import Toasts from './shell/Toasts.svelte';
  import {
    ConfirmDialog,
    Icon,
    IconButton,
    captureFocusDescriptor,
    findFocusTarget,
    focusPageHeading,
    focusRespectingModality,
    type FocusDescriptor,
  } from './lib/ui';
  import ShelfScreen from './screens/shelf/ShelfScreen.svelte';
  import SeriesScreen from './screens/shelf/SeriesScreen.svelte';
  import AuthorsScreen from './screens/shelf/AuthorsScreen.svelte';
  import CollectionsScreen from './screens/shelf/CollectionsScreen.svelte';
  import BookScreen from './screens/book/BookScreen.svelte';
  import PlayerScreen from './screens/player/PlayerScreen.svelte';
  import SeriesDetailScreen from './screens/detail/SeriesDetailScreen.svelte';
  import AuthorDetailScreen from './screens/detail/AuthorDetailScreen.svelte';
  import CollectionDetailScreen from './screens/detail/CollectionDetailScreen.svelte';
  import ManageBookScreen from './screens/manage/ManageBookScreen.svelte';
  import ManageAudioScreen from './screens/manage/ManageAudioScreen.svelte';
  import SeriesManageScreen from './screens/organize/SeriesManageScreen.svelte';
  import CollectionManageScreen from './screens/organize/CollectionManageScreen.svelte';
  import AuthorManageScreen from './screens/organize/AuthorManageScreen.svelte';
  import StudioScreen from './screens/studio/StudioScreen.svelte';

  function parseHash(): AppRoute {
    return parseRouteHash(window.location.hash);
  }

  function routesEqual(a: AppRoute, b: AppRoute): boolean {
    if (a.name !== b.name) return false;
    switch (a.name) {
      case 'shelf':
        return b.name === 'shelf' && a.tab === b.tab;
      case 'series':
        return b.name === 'series' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage);
      case 'collection':
        return (
          b.name === 'collection' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage)
        );
      case 'author':
        return b.name === 'author' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage);
      case 'book':
        return b.name === 'book' && a.slug === b.slug && Boolean(a.manage) === Boolean(b.manage);
      case 'studio':
        return b.name === 'studio' && a.slug === b.slug;
      case 'read':
        return (
          b.name === 'read' &&
          a.slug === b.slug &&
          a.file === b.file &&
          (a.mode || '') === (b.mode || '')
        );
    }
  }

  function isListenHash(hash: string): boolean {
    return /^#?\/books\/[^/]+\/listen(?:\/|\?|$)/.test(hash || '');
  }

  function currentHashPath(): string {
    return normalizeNavPath(window.location.hash);
  }

  function isAsyncContentRoute(r: AppRoute): boolean {
    if (r.name === 'book' || r.name === 'series' || r.name === 'author' || r.name === 'collection') {
      return !r.manage;
    }
    return false;
  }

  const BACK_SAFETY_TIMEOUT_MS = 2000;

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

  function classicRedirectPath(hash: string): string | null {
    const pathOnly = navPathname(hash);
    const parts = pathOnly
      .split('/')
      .filter(Boolean)
      .map((p) => {
        try {
          return decodeURIComponent(p);
        } catch {
          return p;
        }
      });
    if (parts[0] === 'manage' && parts[1] === 'library') {
      return '/';
    }
    if (parts[0] === 'books' && parts[1] && parts[2] === 'manage' && parts[3] === 'classic') {
      return `/books/${encodeURIComponent(parts[1])}/manage/audio`;
    }
    return null;
  }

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
    timer: ReturnType<typeof setTimeout>;
  }

  interface PendingOrphanReturn {
    pos: number;
    path: string;
    cameFromPendingBack: boolean;
    timer: ReturnType<typeof setTimeout>;
  }

  let pendingScrollRestore: PendingScrollRestore | null = null;
  let pendingRouteFocus: PendingRouteFocus | null = null;
  let pendingBack: PendingBack | null = null;
  let pendingOrphanReturn: PendingOrphanReturn | null = null;
  let scrollRestoreRaf = 0;
  let inProgrammaticHashNav = false;
  let lastInputWasKeyboard = false;
  let shellEl = $state<HTMLElement | null>(null);
  let mainPageEl = $state<HTMLElement | null>(null);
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

  let route = $state<AppRoute>(parseHash());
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
      clearTimeout(pendingBack.timer);
      pendingBack = null;
    }
  }

  function clearPendingOrphanReturn() {
    if (pendingOrphanReturn) {
      clearTimeout(pendingOrphanReturn.timer);
      pendingOrphanReturn = null;
    }
  }

  function handleShelfUrlSynced(path: string) {
    navMemory.replaceCurrent(path);
    syncNavDerived();
  }

  function saveOutgoingScroll() {
    const curPos = navMemory.currentPos();
    // Capture the active control (in-page or shell nav) before leaving so Back can restore focus to it.
    const focusDesc = captureFocusDescriptor(document.activeElement, shellEl ?? mainPageEl);
    navMemory.saveFocus(curPos, focusDesc);
    // Do not overwrite a page's real saved scroll with a skeleton's 0 while its restore is pending.
    if (pendingScrollRestore && pendingScrollRestore.pos === curPos) {
      return;
    }
    navMemory.saveScroll(curPos, window.scrollY);
  }

  function isReaderRouteTarget(r: AppRoute, listenHash: boolean): boolean {
    if (r.name !== 'read') return false;
    const b = books.find((item) => item.slug === r.slug) || null;
    if (r.mode === 'player') {
      const canUsePlayer = !b || isAudioOnlyBook(b) || b.rendered_chapters > 0;
      if (canUsePlayer) return false;
    }
    const audioOnly = b ? isAudioOnlyBook(b) : listenHash;
    return !audioOnly;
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
    if (isQuietReaderRoute || document.querySelector('dialog[open]')) {
      pendingRouteFocus = null;
      return;
    }
    if (!mainPageEl) return;

    if (pending.kind === 'history') {
      const saved = navMemory.getFocus<FocusDescriptor>(curPos);
      const target = findFocusTarget(shellEl ?? mainPageEl, saved);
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
    clearTimeout(pb.timer);
    pb.timer = setTimeout(() => {
      if (pendingBack !== pb || pb.sawPopState) return;
      const expected = pb.target;
      pendingBack = null;
      if (currentHashPath() !== expected) {
        navigate(expected);
      }
    }, BACK_SAFETY_TIMEOUT_MS);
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
    route = parseHash();
    routeHashQuery = extractHashQuery(window.location.hash);
    isListenRoute = isListenHash(window.location.hash);
    isBookManageAudio = isBookManageAudioHash(window.location.hash);
    if (pushed.kind === 'push') {
      armPendingRouteFocus(pushed.pos, dest, 'push', route, isListenRoute);
    }
    if (route.name === 'shelf' && prevRoute.name !== 'shelf') {
      refreshBooks();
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

  let pendingReplaceCleanup: (() => void) | null = null;
  let pendingDeleteReplace: {
    expectedPos: number;
    listPath: string;
    timer: ReturnType<typeof setTimeout>;
  } | null = null;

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
        // Overwrite the outgoing manage entry first so Forward cannot revisit it either.
        const st =
          window.history.state && typeof window.history.state === 'object'
            ? { ...window.history.state }
            : {};
        delete st.__vvBackLayer;
        st[NAV_STATE_KEY] = navMemory.currentPos();
        const targetUrl = `${window.location.pathname}${window.location.search}#${dest}`;
        try {
          window.history.replaceState(st, '', targetUrl);
        } catch {}
        navMemory.replaceCurrent(dest);

        const pdr = {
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
      // Wait one microtask so backStack/App popstate listeners skip any orphaned layers first.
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

  function replaceCurrentRoute(path: string, focusHeadingAfter = false) {
    cancelPendingReplaceAfterDialog();
    clearPendingBack();
    clearPendingOrphanReturn();
    cancelPendingScrollRestore();
    const dest = normalizeNavPath(path);
    const prevState =
      window.history.state && typeof window.history.state === 'object'
        ? { ...window.history.state }
        : {};
    delete prevState.__vvBackLayer;
    prevState[NAV_STATE_KEY] = navMemory.currentPos();
    const targetUrl = `${window.location.pathname}${window.location.search}#${dest}`;
    try {
      window.history.replaceState(prevState, '', targetUrl);
    } catch {
      window.location.hash = '#' + dest;
    }
    navMemory.replaceCurrent(dest);
    syncNavDerived();
    route = parseHash();
    routeHashQuery = extractHashQuery(window.location.hash);
    isListenRoute = isListenHash(window.location.hash);
    isBookManageAudio = isBookManageAudioHash(window.location.hash);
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
   * A rename changed this page's slug: fix the current entry now, and remember the change so
   * older history entries for the old address are corrected when Back or Forward reaches them.
   */
  function handleSlugRenamed(kind: RenamableKind, from: string, to: string) {
    slugRenames.record(kind, from, to);
    // The lists refresh a moment later; until then they would still claim the old slug is in use.
    if (kind === 'series') seriesList = seriesList.map((x) => (x.slug === from ? { ...x, slug: to } : x));
    else if (kind === 'authors') authorsList = authorsList.map((x) => (x.slug === from ? { ...x, slug: to } : x));
    else collectionsList = collectionsList.map((x) => (x.slug === from ? { ...x, slug: to } : x));
    navMemory.rewritePaths((p) => slugRenames.resolve(p));
    if (correctRenamedUrl()) {
      navMemory.replaceCurrent(currentHashPath());
      syncNavDerived();
      route = parseHash();
      routeHashQuery = extractHashQuery(window.location.hash);
    }
  }

  /**
   * Point the current history entry at the new address when it still names a renamed slug.
   * Only the URL changes: the entry's state stays, including a back-layer marker, because the
   * unsaved-changes sentinel or a dialog may own this entry and must still pop normally.
   */
  function correctRenamedUrl(): boolean {
    const moved = slugRenames.resolve(currentHashPath(), slugInUse);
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

  function slugInUse(kind: RenamableKind, slug: string): boolean {
    const list = kind === 'series' ? seriesList : kind === 'authors' ? authorsList : collectionsList;
    return list.some((x) => x.slug === slug);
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
      timer: 0 as unknown as ReturnType<typeof setTimeout>,
    };
    armPendingBackTimer(pb);
    pendingBack = pb;
    window.history.back();
  }
  let books = $state<BookSummary[]>([]);
  let allGenres = $derived(computeAvailableGenres(books).map((g) => g.name));
  let seriesList = $state<SeriesSummary[]>([]);
  let collectionsList = $state<CollectionSummary[]>([]);
  let authorsList = $state<AuthorSummary[]>([]);
  let booksLoaded = $state(false);
  let jobs = $state<JobRow[]>([]);
  let downloadingGutenbergIds = $state<Set<number>>(new Set());
  let downloadingRequestIds = $state<Set<string>>(new Set());
  let meta = $state<ServerMeta | null>(null);
  let jobsOpen = $state(false);
  let librariesOpen = $state(false);
  let organizeOpen = $state(false);
  let usersOpen = $state(false);
  let requestsOpen = $state(false);
  let offlineOpen = $state(false);
  let installOpen = $state(false);
  let syncOpen = $state(false);
  let tokensOpen = $state(false);
  let addBookOpen = $state(false);
  let pendingDropFiles = $state<File[] | null>(null);
  let shelfChoosing = $state(false);
  let manageOpen = $state(false);

  function openAddBook(files?: File[]) {
    pendingDropFiles = files && files.length > 0 ? files : null;
    addBookOpen = true;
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

  function enterChooseBooks() {
    if (!isAdmin || offline.isOffline) return;
    if (route.name !== 'shelf' || route.tab !== 'library') {
      leaveGuard.requestLeave(() => {
        navigate('/');
        shelfChoosing = true;
      });
      return;
    }
    shelfChoosing = true;
  }

  $effect(() => {
    if (!jobsOpen) return;
    return pushBackLayer(() => (jobsOpen = false));
  });
  $effect(() => {
    if (!librariesOpen) return;
    return pushBackLayer(() => (librariesOpen = false));
  });
  $effect(() => {
    if (!organizeOpen) return;
    return pushBackLayer(() => (organizeOpen = false));
  });
  $effect(() => {
    if (!usersOpen) return;
    return pushBackLayer(() => (usersOpen = false));
  });
  $effect(() => {
    if (!requestsOpen) return;
    return pushBackLayer(() => (requestsOpen = false));
  });
  $effect(() => {
    if (!offlineOpen) return;
    return pushBackLayer(() => (offlineOpen = false));
  });
  $effect(() => {
    if (!installOpen) return;
    return pushBackLayer(() => (installOpen = false));
  });
  $effect(() => {
    if (!syncOpen) return;
    return pushBackLayer(() => (syncOpen = false));
  });
  $effect(() => {
    if (!tokensOpen) return;
    return pushBackLayer(() => (tokensOpen = false));
  });
  $effect(() => {
    if (!addBookOpen) return;
    return pushBackLayer(() => (addBookOpen = false));
  });
  // Declared before manageOpen so handing off from Manage -> Choose books pushes the
  // choosing Back layer before ManageSheet's layer releases.
  $effect(() => {
    if (!shelfChoosing) return;
    return pushBackLayer(() => (shelfChoosing = false));
  });
  $effect(() => {
    if (
      shelfChoosing &&
      (route.name !== 'shelf' || route.tab !== 'library' || !isAdmin || offline.isOffline)
    ) {
      shelfChoosing = false;
    }
  });
  $effect(() => {
    if (!manageOpen) return;
    return pushBackLayer(() => (manageOpen = false));
  });
  let pendingRequests = $state(0);
  let pendingMatches = $state(0);
  let requestsVersion = $state(0);
  let deferredInstallPrompt = $state<any>(null);
  let isStandalone = $state(false);
  let toasts = $state<Array<{ id: number; msg: string; isErr: boolean }>>([]);
  let toastSeq = 0;

  let rescanning = $state(false);

  let newShelfRef = $state<ShelfScreen | null>(null);
  let seriesListRef = $state<SeriesScreen | null>(null);
  let authorsListRef = $state<AuthorsScreen | null>(null);
  let collectionsListRef = $state<CollectionsScreen | null>(null);
  let bookScreenRef = $state<BookScreen | null>(null);
  let manageBookRef = $state<ManageBookScreen | null>(null);
  let manageAudioRef = $state<ManageAudioScreen | null>(null);
  let bookSheetOpen = $state(false);
  let bookSheetPendingMatches = $state(0);
  let bookSheetReady = $state(false);
  let playerChapterCount = $state(0);
  let playerChaptersOpen = $state(false);
  let playerChromeReady = $state(false);
  let isDesktop = $state(
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(min-width: 960px)').matches
      : false
  );
  let seriesScreenRef = $state<SeriesDetailScreen | null>(null);
  let collectionScreenRef = $state<CollectionDetailScreen | null>(null);
  let authorScreenRef = $state<AuthorDetailScreen | null>(null);
  let seriesManageRef = $state<SeriesManageScreen | null>(null);
  let collectionManageRef = $state<CollectionManageScreen | null>(null);
  let authorManageRef = $state<AuthorManageScreen | null>(null);
  let detailCanManage = $state(false);
  let detailCanShare = $state(false);
  const detailNativeShare = preferNativeShare();
  const detailShareLabel = shareActionLabel(detailNativeShare);
  const detailShareIcon = shareActionIcon(detailNativeShare);
  let studioRef = $state<StudioScreen | null>(null);
  let readerRef = $state<EpubReader | PlayerScreen | null>(null);
  let requestsRef = $state<RequestsSheet | null>(null);
  let librariesRef = $state<LibrariesSheet | null>(null);
  let organizeRef = $state<OrganizeSheet | null>(null);

  let activeJobs = $derived(jobs.filter((j) => j.status === 'running' || j.status === 'queued'));
  let activeEnrichJob = $derived(
    jobs.find((j) => j.kind === 'enrich_metadata' && (j.status === 'running' || j.status === 'queued')) ?? null
  );
  let activeGutenbergImports = $derived.by(() => {
    const map: Record<number, ActiveImportState> = {};
    for (const gtId of downloadingGutenbergIds) {
      map[gtId] = { phase: 'downloading', pct: 0 };
    }
    for (const j of jobs) {
      if (j.kind !== 'extract' || (j.status !== 'queued' && j.status !== 'running')) continue;
      const p = parseJobParams(j);
      if (p.gutenberg_id && (!map[p.gutenberg_id] || map[p.gutenberg_id].phase === 'downloading')) {
        map[p.gutenberg_id] = {
          phase: j.status === 'running' ? 'running' : 'queued',
          pct: j.progress_pct || 0,
          jobId: j.id,
        };
      }
    }
    return map;
  });
  let activeRequestImports = $derived.by(() => {
    const map: Record<string, ActiveImportState> = {};
    for (const reqId of downloadingRequestIds) {
      map[reqId] = { phase: 'downloading', pct: 0 };
    }
    for (const j of jobs) {
      if (j.kind !== 'extract' || (j.status !== 'queued' && j.status !== 'running')) continue;
      const p = parseJobParams(j);
      if (p.request_id && (!map[p.request_id] || map[p.request_id].phase === 'downloading')) {
        map[p.request_id] = {
          phase: j.status === 'running' ? 'running' : 'queued',
          pct: j.progress_pct || 0,
          jobId: j.id,
        };
      }
    }
    return map;
  });
  let activeDownloads = $derived(Object.values(offline.activeDownloads));
  let activeDownload = $derived(activeDownloads[0] ?? null);
  let activeJob = $derived(activeJobs[0] ?? null);
  let activeJobLabel = $derived(activeJob ? jobKindLabel(activeJob.kind, true) : '');
  let activeJobPct = $derived(activeJob ? activeJob.progress_pct : 0);
  let activeSection = $derived(resolveActiveSection(route, bookReturnPath));
  let activeReadBook = $derived.by(() => {
    if (route.name !== 'read') return null;
    const readSlug = route.slug;
    return books.find((b) => b.slug === readSlug) || null;
  });
  let activeReadAudioOnly = $derived.by(() => {
    if (route.name !== 'read') return false;
    if (route.mode === 'player') {
      return !activeReadBook || isAudioOnlyBook(activeReadBook) || activeReadBook.rendered_chapters > 0;
    }
    return activeReadBook ? isAudioOnlyBook(activeReadBook) : isListenRoute;
  });
  let isQuietBookRoute = $derived(route.name === 'book' && !route.manage);
  let isQuietBookManageRoute = $derived(
    route.name === 'book' && Boolean(route.manage) && !isBookManageAudio
  );
  let isQuietBookManageAudioRoute = $derived(
    route.name === 'book' && Boolean(route.manage) && isBookManageAudio
  );
  let isQuietSeriesRoute = $derived(route.name === 'series' && !route.manage);
  let isQuietSeriesManageRoute = $derived(route.name === 'series' && Boolean(route.manage));
  let isQuietAuthorRoute = $derived(route.name === 'author' && !route.manage);
  let isQuietAuthorManageRoute = $derived(route.name === 'author' && Boolean(route.manage));
  let isQuietCollectionRoute = $derived(route.name === 'collection' && !route.manage);
  let isQuietCollectionManageRoute = $derived(
    route.name === 'collection' && Boolean(route.manage)
  );
  let isQuietDetailRoute = $derived(
    isQuietSeriesRoute || isQuietAuthorRoute || isQuietCollectionRoute
  );
  let isQuietOrganizeRoute = $derived(
    isQuietSeriesManageRoute || isQuietAuthorManageRoute || isQuietCollectionManageRoute
  );
  let isQuietStudioRoute = $derived(route.name === 'studio');
  let isQuietPlayerRoute = $derived(
    route.name === 'read' && (booksLoaded || Boolean(activeReadBook)) && activeReadAudioOnly
  );
  let isQuietReaderRoute = $derived(
    route.name === 'read' && (booksLoaded || Boolean(activeReadBook)) && !activeReadAudioOnly
  );
  let isReadLoading = $derived(route.name === 'read' && !booksLoaded && !activeReadBook);
  let usePhoneBookTopBar = $derived(isQuietBookRoute && !isDesktop);
  let usePhoneManageBookTopBar = $derived(isQuietBookManageRoute && !isDesktop);
  let usePhoneManageAudioTopBar = $derived(isQuietBookManageAudioRoute && !isDesktop);
  let usePhoneStudioTopBar = $derived(isQuietStudioRoute && !isDesktop);
  let usePhoneOrganizeTopBar = $derived(isQuietOrganizeRoute && !isDesktop);
  let usePhonePlayerTopBar = $derived(isQuietPlayerRoute && !isDesktop);
  let usePhoneDetailTopBar = $derived(isQuietDetailRoute && !isDesktop);
  let showTabBar = $derived(route.name !== 'read' && route.name !== 'studio');
  let pageTitle = $derived.by(() => {
    const entityName = resolveKnownEntityTitle(route, {
      books,
      seriesList,
      authorsList,
      collectionsList,
      loadedEntity: loadedEntityTitle,
      formatBookTitle: (b) => displayBookTitle(b.title, b.subtitle, b.series),
    });
    return formatPageTitle(route, {
      isBookManageAudio,
      isAudioOnly: activeReadAudioOnly,
      entityName,
    });
  });

  $effect(() => {
    if (typeof document !== 'undefined') {
      document.title = pageTitle;
    }
  });

  function reloadActiveBook() {
    bookScreenRef?.reload();
    manageBookRef?.reload();
    manageAudioRef?.reload();
  }

  function reloadActiveDetail(
    bookSlug?: string,
    opts?: { force?: boolean; skipManage?: boolean }
  ) {
    if (route.name === 'series') {
      if (!opts?.skipManage) seriesManageRef?.reload();
      if (!bookSlug || seriesScreenRef?.containsBook(bookSlug)) {
        seriesScreenRef?.reload(opts);
      }
    } else if (route.name === 'collection') {
      if (!opts?.skipManage) collectionManageRef?.reload();
      if (!bookSlug || collectionScreenRef?.containsBook(bookSlug)) {
        collectionScreenRef?.reload(opts);
      }
    } else if (route.name === 'author') {
      if (!opts?.skipManage) authorManageRef?.reload();
      if (!bookSlug || authorScreenRef?.containsBook(bookSlug)) {
        authorScreenRef?.reload(opts);
      }
    }
  }

  function handleBookProgressChanged(bookSlug: string) {
    if (bookSlug) {
      evictDetailCacheForBook(bookSlug);
    }
    refreshBooks();
  }
  // The top bar only shows status that needs attention; everything else lives in the Manage sheet.
  let showOfflineStatus = $derived(
    offline.supported && (offline.isOffline || activeDownloads.length > 0 || offline.pendingSyncCount > 0)
  );
  let currentUser = $derived(meta?.current_user ?? null);
  let isAdmin = $derived(currentUser?.is_admin ?? false);
  let remoteWorkers = $derived<RemoteWorkerInfo[]>(isAdmin ? (meta?.worker?.remote ?? []) : []);

  $effect(() => {
    if (!(meta !== null || booksLoaded) || isAdmin) return;
    if (route.name === 'book' && route.manage) {
      replaceCurrentRoute(`/books/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'studio') {
      replaceCurrentRoute(`/books/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'series' && route.manage) {
      replaceCurrentRoute(`/series/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'author' && route.manage) {
      replaceCurrentRoute(`/authors/${encodeURIComponent(route.slug)}`);
    } else if (route.name === 'collection' && route.manage) {
      const colSlug = route.slug;
      const known = collectionsList.find((c) => c.slug === colSlug);
      if (known && !known.can_edit) {
        replaceCurrentRoute(`/collections/${encodeURIComponent(colSlug)}`);
      }
    }
  });
  let showIdentity = $derived(
    Boolean(currentUser && (meta?.auth_mode !== 'none' || currentUser.id !== 'default'))
  );
  // A failure only needs attention until a later run of the same job on the same book supersedes it.
  let failedJobs = $derived(findUnresolvedFailedJobs(jobs).length);

  function refreshJobs() {
    api
      .listJobs()
      .then((res) => {
        jobs = res.jobs;
      })
      .catch(() => {});
  }

  function handleJobRemoved(id: string) {
    jobs = jobs.filter((j) => j.id !== id);
    refreshJobs();
  }

  function handleJobsCleared(statuses: readonly ClearableJobStatus[]) {
    const cleared = new Set<string>(statuses);
    jobs = jobs.filter((j) => !cleared.has(j.status));
    refreshJobs();
  }

  function handleQueuedCancelled() {
    jobs = jobs.filter((j) => j.status !== 'queued');
    refreshJobs();
  }

  function upsertJob(j: JobRow) {
    jobs = upsertJobList(jobs, j);
  }

  function upsertJobs(list: readonly JobRow[]) {
    if (list.length === 0) return;
    jobs = upsertJobList(jobs, list);
  }

  async function startGutenbergImport(req: {
    gutenberg_id: number;
    title?: string;
    author?: string;
    request_id?: string;
  }): Promise<boolean> {
    const gtId = req.gutenberg_id;
    if (!gtId || downloadingGutenbergIds.has(gtId) || activeGutenbergImports[gtId]) {
      return false;
    }
    const nextGt = new Set(downloadingGutenbergIds);
    nextGt.add(gtId);
    downloadingGutenbergIds = nextGt;
    if (req.request_id) {
      const nextReq = new Set(downloadingRequestIds);
      nextReq.add(req.request_id);
      downloadingRequestIds = nextReq;
    }
    try {
      const job = await api.discoverImport(req);
      upsertJob(job);
      notify(`Adding "${req.title || 'book'}" from Project Gutenberg…`);
      return true;
    } catch (e: any) {
      if (e instanceof ApiError && e.status === 409) {
        api
          .listJobs()
          .then((res) => {
            jobs = res.jobs;
          })
          .catch(() => {});
        notify(e.message || 'This book is already being added to your library');
      } else {
        notify(e?.message || 'Import from Project Gutenberg failed', true);
      }
      return false;
    } finally {
      const doneGt = new Set(downloadingGutenbergIds);
      doneGt.delete(gtId);
      downloadingGutenbergIds = doneGt;
      if (req.request_id) {
        const doneReq = new Set(downloadingRequestIds);
        doneReq.delete(req.request_id);
        downloadingRequestIds = doneReq;
      }
    }
  }

  async function rescanLibrary() {
    if (rescanning) return;
    rescanning = true;
    try {
      await api.syncBooks();
      evictAllDetailCache();
      await refreshBooks();
      newShelfRef?.resetCovers();
      seriesListRef?.resetCovers();
      authorsListRef?.resetCovers();
      collectionsListRef?.resetCovers();
      notify('Library rescanned');
    } catch (e: any) {
      notify(e.message || 'Rescan failed', true);
    } finally {
      rescanning = false;
    }
  }

  function notify(msg: string, isErr = false) {
    const id = ++toastSeq;
    toasts = [...toasts, { id, msg, isErr }];
    setTimeout(() => {
      toasts = toasts.filter((t) => t.id !== id);
    }, 4000);
  }

  async function syncPendingOffline(silent = false) {
    if (!navigator.onLine) return;
    const { syncedProgress, syncedAnnotations } = await offline.flushSyncQueue();
    if (!silent && (syncedProgress > 0 || syncedAnnotations > 0)) {
      const parts: string[] = [];
      if (syncedProgress > 0) parts.push('reading progress');
      if (syncedAnnotations > 0) {
        parts.push(`${syncedAnnotations} note${syncedAnnotations === 1 ? '' : 's'}`);
      }
      notify(`Synced offline ${parts.join(' & ')}`);
    }
    if (syncedProgress > 0 || syncedAnnotations > 0) {
      if (syncedProgress > 0) evictAllDetailCache();
      await refreshBooks();
    }
  }

  async function loadOfflineFallback() {
    if (!meta) {
      const cachedMeta = await offline.getCachedServerMeta();
      if (cachedMeta) {
        meta = cachedMeta;
        offline.setCurrentUser(cachedMeta.current_user?.id || 'default');
      }
    }
    books = await offline.listOfflineBooksAsSummaries();
  }

  async function refreshOrganization() {
    if (offline.isOffline) return;
    const [sr, cr, ar] = await Promise.all([
      api.listSeries().catch(() => null),
      api.listCollections().catch(() => null),
      api.listAuthors().catch(() => null),
    ]);
    if (sr) seriesList = sr.series || [];
    if (cr) collectionsList = cr.collections || [];
    if (ar) authorsList = ar.authors || [];
  }

  async function refreshBooks() {
    await offline.init();
    if (!offline.isOffline) {
      try {
        const res = await api.listBooks();
        offline.setServerReachable(true);
        books = res.books;
        offline.cacheBooksSnapshot(res.books).catch(() => {});
        refreshOrganization().catch(() => {});
        return;
      } catch (e: any) {
        if (!isNetworkError(e)) {
          notify(e.message || 'Failed to load books', true);
          return;
        }
        offline.setServerReachable(false);
      }
    }
    await loadOfflineFallback();
  }

  function handleOrganizationChanged(opts?: { skipActiveManageReload?: boolean }) {
    evictAllDetailCache();
    refreshBooks();
    api.meta().then((m) => (meta = m)).catch(() => {});
    if (route.name === 'series' || route.name === 'collection' || route.name === 'author') {
      reloadActiveDetail(undefined, { force: true, skipManage: opts?.skipActiveManageReload });
    } else if (route.name === 'book') {
      reloadActiveBook();
    }
  }

  async function refreshAll(silentOffline = false) {
    try {
      await loadAll(silentOffline);
    } finally {
      booksLoaded = true;
    }
  }

  async function loadAll(silentOffline: boolean) {
    await offline.init();
    if (!navigator.onLine) {
      offline.setOnline(false);
      await loadOfflineFallback();
      return;
    }
    try {
      const [b, j, m, sr, cr, ar] = await Promise.all([
        api.listBooks(),
        api.listJobs(),
        api.meta(),
        api.listSeries().catch(() => null),
        api.listCollections().catch(() => null),
        api.listAuthors().catch(() => null),
      ]);
      offline.setServerReachable(true);
      books = b.books;
      jobs = j.jobs;
      meta = m;
      if (sr) seriesList = sr.series || [];
      if (cr) collectionsList = cr.collections || [];
      if (ar) authorsList = ar.authors || [];
      pendingRequests = m.pending_requests_count ?? 0;
      pendingMatches = m.pending_matches_count ?? 0;
      await Promise.all([
        offline.cacheServerMeta(m),
        offline.cacheBooksSnapshot(b.books),
      ]);
      const { syncedProgress, syncedAnnotations } = await offline.flushSyncQueue();
      if (syncedProgress > 0 || syncedAnnotations > 0) {
        if (syncedProgress > 0) evictAllDetailCache();
        const refreshed = await api.listBooks().catch(() => null);
        if (refreshed) books = refreshed.books;
        const parts: string[] = [];
        if (syncedProgress > 0) parts.push('reading progress');
        if (syncedAnnotations > 0) {
          parts.push(`${syncedAnnotations} note${syncedAnnotations === 1 ? '' : 's'}`);
        }
        notify(`Synced offline ${parts.join(' & ')}`);
      }
    } catch (e: any) {
      if (isNetworkError(e)) {
        offline.setServerReachable(false);
        await loadOfflineFallback();
        if (!silentOffline && books.length === 0) {
          notify('Offline — no books saved on this device yet.', true);
        }
        return;
      }
      if (!silentOffline) {
        notify(e.message || 'Failed to connect to server', true);
      }
    }
  }

  let es: EventSource | null = null;
  let sseRetryTimer: ReturnType<typeof setTimeout> | null = null;
  let sseBackoffMs = 2000;

  function clearSSERetry() {
    if (sseRetryTimer) {
      clearTimeout(sseRetryTimer);
      sseRetryTimer = null;
    }
  }

  function disconnectSSE() {
    clearSSERetry();
    if (es) {
      es.close();
      es = null;
    }
  }

  function scheduleSSEReconnect() {
    if (sseRetryTimer || !navigator.onLine) return;
    const delay = sseBackoffMs;
    sseBackoffMs = Math.min(15000, Math.round(sseBackoffMs * 1.8));
    sseRetryTimer = setTimeout(() => {
      sseRetryTimer = null;
      connectSSE();
    }, delay);
  }

  function connectSSE() {
    if (!navigator.onLine) return;
    if (es && es.readyState !== EventSource.CLOSED) return;
    if (es) {
      es.close();
      es = null;
    }
    clearSSERetry();
    const src = new EventSource('/api/events');
    es = src;
    src.onopen = () => {
      sseBackoffMs = 2000;
      offline.setServerReachable(true);
      refreshRequestsCount();
      // Events sent while the stream was down are not replayed: a job that finished meanwhile
      // would stay "running" here and keep its book's actions held back.
      refreshJobs();
    };
    src.onerror = () => {
      if (es !== src) return;
      if (src.readyState === EventSource.CLOSED) {
        src.close();
        es = null;
        scheduleSSEReconnect();
      }
    };
    src.addEventListener('job_updated', (ev: MessageEvent) => {
      try {
        const j: JobRow = JSON.parse(ev.data);
        upsertJob(j);
        if (j.status === 'done') {
          if (
            (j.kind === 'prep_ai' || j.kind === 'scan') &&
            route.name === 'studio' &&
            route.slug === j.book_slug
          ) {
            studioRef?.reload();
          }
          if (j.kind === 'package' && route.name === 'book' && route.slug === j.book_slug) {
            reloadActiveBook();
          }
        }
        if (j.status === 'failed' && j.error) {
          notify(`${jobKindLabel(j.kind)} failed: ${j.error}`, true);
        }
        if (route.name === 'read' && route.slug === j.book_slug) {
          readerRef?.handleJobUpdate(j);
        }
      } catch {}
    });
    src.addEventListener('jobs_cleared', () => {
      refreshJobs();
    });
    src.addEventListener('chapter_rendered', (ev: MessageEvent) => {
      try {
        const d = JSON.parse(ev.data);
        if (
          typeof d.chapter === 'number' &&
          route.name === 'read' &&
          (!d.slug || d.slug === route.slug)
        ) {
          readerRef?.handleChapterRendered(d.chapter);
        }
      } catch {}
    });
    src.addEventListener('progress_updated', (ev: MessageEvent) => {
      try {
        const d = JSON.parse(ev.data);
        const evSlug = typeof d?.slug === 'string' ? d.slug : '';
        // Evict cached detail responses containing this book even for this tab's own playback.
        if (evSlug) {
          evictDetailCacheForBook(evSlug);
        }
        if (d?.client_id && d.client_id === CLIENT_ID) return;
        if (route.name === 'shelf') {
          refreshBooks();
        } else if (route.name === 'book' && evSlug && evSlug === route.slug) {
          reloadActiveBook();
        } else if (route.name === 'series' || route.name === 'collection' || route.name === 'author') {
          reloadActiveDetail(evSlug || undefined);
        } else if (route.name === 'read' && evSlug && evSlug === route.slug && d?.progress) {
          readerRef?.syncExternalProgress(d.progress);
        }
      } catch {}
    });
    src.addEventListener('library_updated', (ev: MessageEvent) => {
      let evSlug = '*';
      try {
        const d = JSON.parse(ev.data);
        if (typeof d?.slug === 'string' && d.slug) evSlug = d.slug;
      } catch {}
      evictAllDetailCache();
      refreshBooks();
      if (evSlug === '*') {
        if (librariesOpen) {
          librariesRef?.reload(true);
        } else if (isAdmin) {
          api.listMatches().then((res) => (pendingMatches = (res.matches || []).length)).catch(() => {});
        }
        if (organizeOpen) {
          organizeRef?.reload(true);
        }
      }
      if (route.name === 'book' && (evSlug === '*' || evSlug === route.slug)) {
        reloadActiveBook();
      }
      if (route.name === 'series' || route.name === 'collection' || route.name === 'author') {
        reloadActiveDetail();
      }
      if (route.name === 'studio' && (evSlug === '*' || evSlug === route.slug)) {
        studioRef?.reload();
      }
    });
    src.addEventListener('library_scan_progress', (ev: MessageEvent) => {
      try {
        const d = JSON.parse(ev.data);
        librariesRef?.handleScanProgress(d);
      } catch {}
    });
    src.addEventListener('requests_updated', () => {
      requestsVersion++;
      refreshRequestsCount();
      if (requestsOpen) {
        requestsRef?.reload();
      }
    });
    src.addEventListener('workers_updated', (ev: MessageEvent) => {
      try {
        const d = JSON.parse(ev.data);
        if (meta && Array.isArray(d?.workers)) {
          meta = {
            ...meta,
            worker: {
              ...meta.worker,
              remote: d.workers as RemoteWorkerInfo[],
            },
          };
        }
      } catch {}
    });
  }

  async function refreshRequestsCount() {
    if (offline.isOffline) return;
    try {
      const res = await api.listRequests();
      pendingRequests = res.pending_count || 0;
    } catch {}
  }

  async function handleReconnect() {
    offline.setOnline(navigator.onLine);
    if (!navigator.onLine) {
      notify('Still offline — check your network connection', true);
      return;
    }
    await refreshAll(false);
    if (!offline.isOffline) {
      connectSSE();
      reloadActiveBook();
      reloadActiveDetail(undefined, { force: true });
      if (route.name === 'studio') studioRef?.reload();
      notify('Reconnected to server');
    }
  }

  onMount(() => {
    if ('scrollRestoration' in window.history) {
      window.history.scrollRestoration = 'manual';
    }

    refreshAll(false);

    const desktopMq = window.matchMedia('(min-width: 960px)');
    isDesktop = desktopMq.matches;
    const onDesktopMq = (e: MediaQueryListEvent) => {
      isDesktop = e.matches;
    };
    desktopMq.addEventListener('change', onDesktopMq);

    isStandalone =
      window.matchMedia('(display-mode: standalone)').matches ||
      (window.navigator as any).standalone === true;

    const onBeforeInstall = (e: Event) => {
      e.preventDefault();
      deferredInstallPrompt = e;
    };
    const onInstalled = () => {
      isStandalone = true;
      deferredInstallPrompt = null;
      installOpen = false;
      notify('Varrovox installed!');
    };
    window.addEventListener('beforeinstallprompt', onBeforeInstall);
    window.addEventListener('appinstalled', onInstalled);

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
    const onGlobalKeydown = (e: KeyboardEvent) => {
      if (NAV_KEYS.has(e.key)) {
        lastInputWasKeyboard = true;
      }
    };
    const onGlobalPointerdown = () => {
      lastInputWasKeyboard = false;
    };
    window.addEventListener('keydown', onGlobalKeydown, true);
    window.addEventListener('pointerdown', onGlobalPointerdown, true);

    const SCROLL_KEYS = new Set([
      'ArrowUp',
      'ArrowDown',
      'PageUp',
      'PageDown',
      'Home',
      'End',
      ' ',
    ]);
    const onUserScrollIntent = () => {
      if (pendingScrollRestore || scrollRestoreRaf) {
        cancelPendingScrollRestore();
      }
    };
    const onUserScrollKey = (e: KeyboardEvent) => {
      if (!pendingScrollRestore && !scrollRestoreRaf) return;
      if (SCROLL_KEYS.has(e.key)) {
        cancelPendingScrollRestore();
      }
    };
    window.addEventListener('wheel', onUserScrollIntent, { passive: true });
    window.addEventListener('touchmove', onUserScrollIntent, { passive: true });
    window.addEventListener('keydown', onUserScrollKey, { passive: true });

    const handleBrowserArrival = (fromPopState: boolean, ignoreOrphan = false) => {
      if (inProgrammaticHashNav) return;
      // An entry for a series, author or collection renamed since it was visited: fix its
      // address first, then handle the arrival as usual (scroll, view state, focus).
      correctRenamedUrl();
      const nextHashPath = currentHashPath();
      const incomingStamp = readNavStamp(window.history.state);
      const next = parseHash();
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
          clearTimeout(pb.timer);
        }
        // Still on the outgoing entry's stamp (e.g. backStack dismissed a layer on the outgoing page).
        if (incomingStamp === pb.fromPos) {
          if (fromPopState) {
            queueMicrotask(() => {
              if (pendingBack !== pb) return;
              if (readNavStamp(window.history.state) !== pb.fromPos) return;
              const st = window.history.state;
              const hasLayerState = Boolean(
                st &&
                  typeof st === 'object' &&
                  typeof st.__vvBackLayer === 'number' &&
                  st.__vvBackLayer > 0
              );
              if (!hasLayerState && pb.hopsLeft > 0) {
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
        // Left the outgoing entry: cancel pendingBack BEFORE changing route / tearing down the screen.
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

      // Cross-route Back onto an orphaned backStack layer (e.g. returning from a book onto a
      // searched shelf's synthetic search layer): capture the layer's URL query string and let
      // backStack step onto the base entry before mounting the screen so its new search layer
      // never races with backStack's history.back().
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

      // Same-entry popstate (e.g. sheet closed via backStack) or async hashchange after navigate().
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
        route = next;
        routeHashQuery = effectiveQuery;
        isListenRoute = nextListen;
        isBookManageAudio = nextBookManageAudio;
        armPendingRouteFocus(outcome.pos, outcome.path, 'history', next, nextListen);
        if (route.name === 'shelf' && prevRoute.name !== 'shelf') {
          refreshBooks();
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
        route = next;
        routeHashQuery = effectiveQuery;
        isListenRoute = nextListen;
        isBookManageAudio = nextBookManageAudio;
        armPendingRouteFocus(outcome.pos, outcome.path, 'push', next, nextListen);
        if (route.name === 'shelf' && prevRoute.name !== 'shelf') {
          refreshBooks();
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
        route = next;
        routeHashQuery = effectiveQuery;
        isListenRoute = nextListen;
        isBookManageAudio = nextBookManageAudio;
      }
    };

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
    // Register backStack's popstate listener AFTER App's so App processes route
    // arrivals before backStack steps past orphaned layer entries, and register
    // onPostPopState AFTER backStack so closing a sheet or search layer resyncs
    // the base history entry's URL to the live query/filter state.
    initBackStack();
    window.addEventListener('popstate', onPostPopState);

    const onOnline = async () => {
      offline.setOnline(true);
      connectSSE();
      await refreshAll(true);
      if (!offline.isOffline) {
        reloadActiveBook();
        reloadActiveDetail(undefined, { force: true });
        if (route.name === 'studio') studioRef?.reload();
      }
    };
    const onOffline = () => {
      offline.setOnline(false);
      disconnectSSE();
      if (route.name === 'shelf') {
        loadOfflineFallback();
      }
    };
    const onVisibility = () => {
      if (document.visibilityState === 'visible' && navigator.onLine) {
        if (!es || es.readyState === EventSource.CLOSED) {
          connectSSE();
        }
        if (offline.pendingSyncCount > 0) {
          syncPendingOffline(false).catch(() => {});
        }
        refreshJobs();
        if (route.name === 'shelf') {
          refreshBooks();
          refreshRequestsCount();
        } else if (route.name === 'book') {
          reloadActiveBook();
        } else if (route.name === 'studio') {
          studioRef?.reload();
        } else if (route.name === 'series' || route.name === 'collection' || route.name === 'author') {
          reloadActiveDetail();
        } else if (route.name === 'read') {
          readerRef?.syncExternalProgress();
        }
      }
    };
    window.addEventListener('online', onOnline);
    window.addEventListener('offline', onOffline);
    document.addEventListener('visibilitychange', onVisibility);
    // A page the browser sets aside for Back/Forward keeps its event stream open, and each one
    // holds one of the few connections the browser allows per server: after several, every
    // request from the live page stalls. Let go of the stream on the way out, and take it up
    // again if the page is brought back.
    const onPageHide = () => disconnectSSE();
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) connectSSE();
    };
    window.addEventListener('pagehide', onPageHide);
    window.addEventListener('pageshow', onPageShow);

    connectSSE();

    return () => {
      offLeavePrompt();
      clearPendingBack();
      clearPendingOrphanReturn();
      cancelPendingScrollRestore();
      desktopMq.removeEventListener('change', onDesktopMq);
      window.removeEventListener('keydown', onGlobalKeydown, true);
      window.removeEventListener('pointerdown', onGlobalPointerdown, true);
      window.removeEventListener('wheel', onUserScrollIntent);
      window.removeEventListener('touchmove', onUserScrollIntent);
      window.removeEventListener('keydown', onUserScrollKey);
      window.removeEventListener('popstate', onPopState);
      window.removeEventListener('popstate', onPostPopState);
      window.removeEventListener('hashchange', onHash);
      window.removeEventListener('beforeinstallprompt', onBeforeInstall);
      window.removeEventListener('appinstalled', onInstalled);
      window.removeEventListener('online', onOnline);
      window.removeEventListener('offline', onOffline);
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('pagehide', onPageHide);
      window.removeEventListener('pageshow', onPageShow);
      disconnectSSE();
    };
  });

  async function triggerNativeInstall() {
    if (!deferredInstallPrompt) return;
    deferredInstallPrompt.prompt();
    const choice = await deferredInstallPrompt.userChoice;
    if (choice?.outcome === 'accepted') {
      deferredInstallPrompt = null;
    }
  }
</script>

{#snippet bookPhoneLeading()}
  <button
    type="button"
    class="qs-book-back"
    onclick={() => goBack(bookReturnPath)}
  >
    <Icon name="arrow-left" size="md" />
    <span>{bookReturnLabel}</span>
  </button>
{/snippet}

{#snippet bookPhoneTrailing()}
  {#if bookSheetReady}
    <button
      type="button"
      class="qs-book-manage"
      aria-haspopup="dialog"
      aria-expanded={bookSheetOpen}
      aria-label={bookSheetPendingMatches > 0
        ? `${isAdmin ? 'Manage book' : 'More'}, ${bookSheetPendingMatches} suggested ${bookSheetPendingMatches === 1 ? 'match' : 'matches'}`
        : undefined}
      onclick={() => bookScreenRef?.openSheet()}
    >
      <span class="qs-book-manage-icon">
        <Icon name={isAdmin ? 'sliders' : 'more'} size="md" />
        {#if bookSheetPendingMatches > 0}
          <span class="qs-book-attention-dot" aria-hidden="true"></span>
        {/if}
      </span>
      <span>{isAdmin ? 'Manage book' : 'More'}</span>
    </button>
  {/if}
{/snippet}

{#snippet manageBookPhoneLeading()}
  <button
    type="button"
    class="qs-book-back"
    onclick={() => {
      if (route.name === 'book') guardedGoBack(`/books/${encodeURIComponent(route.slug)}`);
    }}
  >
    <Icon name="arrow-left" size="md" />
    <span>Book</span>
  </button>
{/snippet}

{#snippet manageAudioPhoneLeading()}
  <button
    type="button"
    class="qs-book-back"
    onclick={() => {
      if (route.name === 'book') {
        guardedGoBack(
          audioReturnTarget?.path ?? `/books/${encodeURIComponent(route.slug)}/manage`
        );
      }
    }}
  >
    <Icon name="arrow-left" size="md" />
    <span>{audioReturnTarget?.label ?? 'Book settings'}</span>
  </button>
{/snippet}

{#snippet studioPhoneLeading()}
  <button
    type="button"
    class="qs-book-back"
    onclick={() => {
      if (route.name === 'studio') {
        guardedGoBack(
          studioReturnTarget?.path ?? `/books/${encodeURIComponent(route.slug)}/manage/audio`
        );
      }
    }}
  >
    <Icon name="arrow-left" size="md" />
    <span>{studioReturnTarget?.label ?? 'Narration and audio'}</span>
  </button>
{/snippet}

{#snippet organizePhoneLeading()}
  {#if route.name === 'series'}
    {@const activeSlug = route.slug}
    <button
      type="button"
      class="qs-book-back"
      onclick={() => guardedGoBack(`/series/${encodeURIComponent(activeSlug)}`)}
    >
      <Icon name="arrow-left" size="md" />
      <span>Series</span>
    </button>
  {:else if route.name === 'collection'}
    {@const activeSlug = route.slug}
    <button
      type="button"
      class="qs-book-back"
      onclick={() => guardedGoBack(`/collections/${encodeURIComponent(activeSlug)}`)}
    >
      <Icon name="arrow-left" size="md" />
      <span>Collection</span>
    </button>
  {:else if route.name === 'author'}
    {@const activeSlug = route.slug}
    <button
      type="button"
      class="qs-book-back"
      onclick={() => guardedGoBack(`/authors/${encodeURIComponent(activeSlug)}`)}
    >
      <Icon name="arrow-left" size="md" />
      <span>Author</span>
    </button>
  {/if}
{/snippet}

{#snippet playerPhoneLeading()}
  <button
    type="button"
    class="qs-book-back"
    onclick={() => {
      if (route.name === 'read') goBack(`/books/${encodeURIComponent(route.slug)}`);
    }}
  >
    <Icon name="arrow-left" size="md" />
    <span>Book</span>
  </button>
{/snippet}

{#snippet playerPhoneTrailing()}
  {#if playerChromeReady && playerChapterCount > 0}
    <button
      type="button"
      class="qs-book-manage"
      aria-haspopup="dialog"
      aria-expanded={playerChaptersOpen}
      onclick={() => {
        if (readerRef && 'openChapters' in readerRef) {
          readerRef.openChapters();
        }
      }}
    >
      <Icon name="list" size="md" />
      <span>Chapters</span>
    </button>
  {/if}
{/snippet}

{#snippet detailPhoneLeading()}
  {#if route.name === 'series'}
    <button type="button" class="qs-book-back" onclick={() => goBack(seriesReturnPath)}>
      <Icon name="arrow-left" size="md" />
      <span>{seriesReturnLabel}</span>
    </button>
  {:else if route.name === 'author'}
    <button type="button" class="qs-book-back" onclick={() => goBack(authorReturnPath)}>
      <Icon name="arrow-left" size="md" />
      <span>{authorReturnLabel}</span>
    </button>
  {:else if route.name === 'collection'}
    <button type="button" class="qs-book-back" onclick={() => goBack(collectionReturnPath)}>
      <Icon name="arrow-left" size="md" />
      <span>{collectionReturnLabel}</span>
    </button>
  {/if}
{/snippet}

{#snippet detailPhoneTrailing()}
  {#if detailCanShare || detailCanManage}
    <div class="qs-detail-trailing">
      {#if detailCanShare}
        <IconButton
          icon={detailShareIcon}
          label={detailShareLabel}
          variant="ghost"
          onclick={() => {
            if (route.name === 'series') void seriesScreenRef?.shareCurrent();
            else if (route.name === 'author') void authorScreenRef?.shareCurrent();
            else if (route.name === 'collection') void collectionScreenRef?.shareCurrent();
          }}
        />
      {/if}
      {#if detailCanManage && route.name === 'series'}
        {@const activeSlug = route.slug}
        <button
          type="button"
          class="qs-book-manage"
          onclick={() => navigate(`/series/${encodeURIComponent(activeSlug)}/manage`)}
        >
          <Icon name="organize" size="md" />
          <span>Organize series</span>
        </button>
      {:else if detailCanManage && route.name === 'author'}
        {@const activeSlug = route.slug}
        <button
          type="button"
          class="qs-book-manage"
          onclick={() => navigate(`/authors/${encodeURIComponent(activeSlug)}/manage`)}
        >
          <Icon name="pencil" size="md" />
          <span>Edit author</span>
        </button>
      {:else if detailCanManage && route.name === 'collection'}
        {@const activeSlug = route.slug}
        <button
          type="button"
          class="qs-book-manage"
          onclick={() => navigate(`/collections/${encodeURIComponent(activeSlug)}/manage`)}
        >
          <Icon name="pencil" size="md" />
          <span>Edit collection</span>
        </button>
      {/if}
    </div>
  {/if}
{/snippet}

<div class="qs-shell" bind:this={shellEl}>
  {#if !isQuietReaderRoute}
    <TopBar
      {activeSection}
      {isAdmin}
      {manageOpen}
      {failedJobs}
      {pendingRequests}
      {pendingMatches}
      {showOfflineStatus}
      isOffline={offline.isOffline}
      hasActiveDownload={activeDownloads.length > 0}
      savingCompleted={activeDownload?.completedChapters ?? 0}
      savingTotal={activeDownload?.totalChapters ?? 0}
      hasActiveJob={!offline.isOffline && activeJobs.length > 0}
      {activeJobLabel}
      {activeJobPct}
      onNavigate={guardedNavigate}
      onOpenOffline={() => (offlineOpen = true)}
      onOpenJobs={() => (jobsOpen = true)}
      onOpenManage={() => (manageOpen = true)}
      leading={usePhoneBookTopBar
        ? bookPhoneLeading
        : usePhoneManageBookTopBar
          ? manageBookPhoneLeading
          : usePhoneManageAudioTopBar
            ? manageAudioPhoneLeading
            : usePhoneStudioTopBar
              ? studioPhoneLeading
              : usePhoneOrganizeTopBar
              ? organizePhoneLeading
              : usePhonePlayerTopBar
                ? playerPhoneLeading
                : usePhoneDetailTopBar
                  ? detailPhoneLeading
                  : undefined}
      trailing={usePhoneBookTopBar
        ? bookPhoneTrailing
        : usePhonePlayerTopBar
          ? playerPhoneTrailing
          : usePhoneDetailTopBar
            ? detailPhoneTrailing
            : undefined}
    />
  {/if}

  {#if isQuietReaderRoute && route.name === 'read'}
    {@const activeSlug = route.slug}
    <!-- Remount per book: the reader loads its book once on mount, so reusing the instance
         would keep showing the old book and save its position under the new slug -->
    {#key activeSlug}
      <EpubReader
        bind:this={readerRef}
        slug={activeSlug}
        initialChapterFile={route.file}
        {isAdmin}
        currentUserId={currentUser?.id || 'default'}
        onBack={() => goBack(`/books/${encodeURIComponent(activeSlug)}`)}
        onSwitchToPlayer={() =>
          replaceCurrentRoute(`/books/${encodeURIComponent(activeSlug)}/player`, true)
        }
        onNotify={notify}
      />
    {/key}
  {:else}
    <main class="qs-page" bind:this={mainPageEl}>
      <div class="qs-container">
        {#if isReadLoading}
          <p class="qs-read-loading">Loading book…</p>
        {:else if route.name === 'read'}
          {@const activeSlug = route.slug}
          {@const canReadAlong = Boolean(activeReadBook && !isAudioOnlyBook(activeReadBook))}
          {#key activeSlug}
            <PlayerScreen
              bind:this={readerRef}
              slug={activeSlug}
              initialChapterFile={route.file}
              explicitPlayerMode={route.mode === 'player'}
              {isAdmin}
              currentUserId={currentUser?.id || 'default'}
              onBack={() => goBack(`/books/${encodeURIComponent(activeSlug)}`)}
              onSwitchToReader={canReadAlong
                ? () =>
                    replaceCurrentRoute(`/books/${encodeURIComponent(activeSlug)}/listen`, false)
                : undefined}
              onNotify={notify}
              onChromeChange={({ chapterCount, chaptersOpen: chOpen, ready }) => {
                playerChapterCount = chapterCount;
                playerChaptersOpen = chOpen;
                playerChromeReady = ready;
              }}
            />
          {/key}
        {:else if route.name === 'studio'}
          {@const activeStudioSlug = route.slug}
          {#if isAdmin}
            {#key activeStudioSlug}
              <StudioScreen
                bind:this={studioRef}
                slug={activeStudioSlug}
                {meta}
                {jobs}
                backLabel={studioReturnTarget?.label ?? 'Narration and audio'}
                onBack={() =>
                  guardedGoBack(
                    studioReturnTarget?.path ??
                      `/books/${encodeURIComponent(activeStudioSlug)}/manage/audio`
                  )
                }
                onOpenBook={(s) => guardedNavigate(`/books/${encodeURIComponent(s)}`)}
                onOpenAudio={(s) => guardedGoBack(`/books/${encodeURIComponent(s)}/manage/audio`)}
                onBackToLibrary={() => guardedNavigate('/')}
                onJobCreated={upsertJob}
                onNotify={notify}
              />
            {/key}
          {:else if !meta && !booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'book' && isQuietBookManageAudioRoute}
          {@const activeAudioSlug = route.slug}
          {#if isAdmin}
            {#key currentNavPos}
              <ManageAudioScreen
                bind:this={manageAudioRef}
                slug={activeAudioSlug}
                {meta}
                {jobs}
                backLabel={audioReturnTarget?.label ?? 'Book settings'}
                onBack={() =>
                  guardedGoBack(
                    audioReturnTarget?.path ??
                      `/books/${encodeURIComponent(activeAudioSlug)}/manage`
                  )
                }
                onOpenBook={(s) => guardedNavigate(`/books/${encodeURIComponent(s)}`)}
                onOpenManageAudio={(s) => {
                  leaveGuard.clearAllForProgrammaticExit();
                  navigate(`/books/${encodeURIComponent(s)}/manage/audio`);
                }}
                onOpenStudio={(s) => guardedGoBack(`/books/${encodeURIComponent(s)}/studio`)}
                onRemovedToLibrary={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  replaceRouteAfterDialog('/', `/books/${encodeURIComponent(activeAudioSlug)}`);
                }}
                onJobCreated={upsertJob}
                onOrganizationChanged={handleOrganizationChanged}
                onNotify={notify}
              />
            {/key}
          {:else if !meta && !booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'book' && isQuietBookManageRoute}
          {@const activeManageSlug = route.slug}
          {#if isAdmin}
            {#key currentNavPos}
              <ManageBookScreen
                bind:this={manageBookRef}
                slug={activeManageSlug}
                {meta}
                allSeries={seriesList}
                {allGenres}
                {jobs}
                onBack={() => guardedGoBack(`/books/${encodeURIComponent(activeManageSlug)}`)}
                onOpenBook={(s) => guardedNavigate(`/books/${encodeURIComponent(s)}`)}
                onOpenManageBook={(s) => {
                  leaveGuard.clearAllForProgrammaticExit();
                  navigate(`/books/${encodeURIComponent(s)}/manage`);
                }}
                onOpenAudio={(s) => guardedNavigate(`/books/${encodeURIComponent(s)}/manage/audio`)}
                onOpenStudio={(s) => guardedGoBack(`/books/${encodeURIComponent(s)}/studio`)}
                onRemovedToLibrary={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  replaceRouteAfterDialog('/', `/books/${encodeURIComponent(activeManageSlug)}`);
                }}
                onJobCreated={upsertJob}
                onOrganizationChanged={handleOrganizationChanged}
                onNotify={notify}
              />
            {/key}
          {:else if !meta && !booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'book'}
          {@const activeBookSlug = route.slug}
          {#key currentNavPos}
            <BookScreen
              bind:this={bookScreenRef}
              slug={activeBookSlug}
              {isAdmin}
              voices={meta?.voices || []}
              allCollections={collectionsList}
              {jobs}
              onBack={() => goBack(bookReturnPath)}
              onOpenBook={(s) => navigate(`/books/${encodeURIComponent(s)}`)}
              onOpenSeries={(s) => navigate(`/series/${encodeURIComponent(s)}`)}
              onOpenCollection={(s) => navigate(`/collections/${encodeURIComponent(s)}`)}
              onOpenAuthor={(s) => navigate(`/authors/${encodeURIComponent(s)}`)}
              onOpenGenre={(g) => navigate(`/?genre=${encodeURIComponent(g)}`)}
              onOpenListen={(s, f) =>
                navigate(
                  f
                    ? `/books/${encodeURIComponent(s)}/listen/${encodeURIComponent(f)}`
                    : `/books/${encodeURIComponent(s)}/listen`
                )
              }
              onOpenPlayer={(s, f) =>
                navigate(
                  f
                    ? `/books/${encodeURIComponent(s)}/player/${encodeURIComponent(f)}`
                    : `/books/${encodeURIComponent(s)}/player`
                )
              }
              onOpenBookSettings={(s) => navigate(`/books/${encodeURIComponent(s)}/manage`)}
              onOpenAudio={(s) => navigate(`/books/${encodeURIComponent(s)}/manage/audio`)}
              onOpenStudio={(s) => navigate(`/books/${encodeURIComponent(s)}/studio`)}
              onJobCreated={upsertJob}
              onProgressChanged={() => handleBookProgressChanged(activeBookSlug)}
              onOrganizationChanged={handleOrganizationChanged}
              onNotify={notify}
              onSheetMetaChange={({ sheetOpen: open, pendingMatches: matches, ready }) => {
                bookSheetOpen = open;
                bookSheetPendingMatches = matches;
                bookSheetReady = ready;
              }}
              onContentReady={handleAsyncContentReady}
            />
          {/key}
        {:else if route.name === 'series' && isQuietSeriesManageRoute}
          {@const activeSeriesSlug = route.slug}
          {#if isAdmin}
            {#key currentNavPos}
              <SeriesManageScreen
                bind:this={seriesManageRef}
                slug={activeSeriesSlug}
                {meta}
                allBooks={books}
                allSeries={seriesList}
                allCollections={collectionsList}
                {jobs}
                onBack={() => guardedGoBack(`/series/${encodeURIComponent(activeSeriesSlug)}`)}
                onOpenSeries={(s) => guardedNavigate(`/series/${encodeURIComponent(s)}`)}
                onSlugChanged={(next) => handleSlugRenamed('series', activeSeriesSlug, next)}
                onDeletedToList={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  replaceRouteAfterDialog('/series', `/series/${encodeURIComponent(activeSeriesSlug)}`);
                }}
                onJobCreated={upsertJob}
                onOrganizationChanged={() =>
                  handleOrganizationChanged({ skipActiveManageReload: true })
                }
                onNotify={notify}
              />
            {/key}
          {:else if !meta && !booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'series'}
          {#key currentNavPos}
            <SeriesDetailScreen
              bind:this={seriesScreenRef}
              slug={route.slug}
              {books}
              {isAdmin}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              onBack={() => goBack(seriesReturnPath)}
              onOpenBook={(s) => navigate(`/books/${encodeURIComponent(s)}`)}
              onResumeBook={(s) => navigate(`/books/${encodeURIComponent(s)}/listen`)}
              onOpenCollection={(s) => navigate(`/collections/${encodeURIComponent(s)}`)}
              onOpenManage={(s) => navigate(`/series/${encodeURIComponent(s)}/manage`)}
              onChromeChange={({ canManage, canShare }) => {
                detailCanManage = canManage;
                detailCanShare = canShare;
              }}
              onContentReady={handleAsyncContentReady}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'author' && isQuietAuthorManageRoute}
          {@const activeAuthorSlug = route.slug}
          {#if isAdmin}
            {#key currentNavPos}
              <AuthorManageScreen
                bind:this={authorManageRef}
                slug={activeAuthorSlug}
                allAuthors={authorsList}
                onBack={() => guardedGoBack(`/authors/${encodeURIComponent(activeAuthorSlug)}`)}
                onOpenAuthor={(s) => guardedNavigate(`/authors/${encodeURIComponent(s)}`)}
                onSlugChanged={(next) => handleSlugRenamed('authors', activeAuthorSlug, next)}
                onDeletedToList={() => {
                  leaveGuard.clearAllForProgrammaticExit();
                  replaceRouteAfterDialog('/authors', `/authors/${encodeURIComponent(activeAuthorSlug)}`);
                }}
                onOrganizationChanged={() =>
                  handleOrganizationChanged({ skipActiveManageReload: true })
                }
                onNotify={notify}
              />
            {/key}
          {:else if !meta && !booksLoaded}
            <p class="qs-read-loading">Loading…</p>
          {/if}
        {:else if route.name === 'author'}
          {#key currentNavPos}
            <AuthorDetailScreen
              bind:this={authorScreenRef}
              slug={route.slug}
              {books}
              {isAdmin}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              onBack={() => goBack(authorReturnPath)}
              onOpenBook={(s) => navigate(`/books/${encodeURIComponent(s)}`)}
              onOpenSeries={(s) => navigate(`/series/${encodeURIComponent(s)}`)}
              onOpenManage={(s) => navigate(`/authors/${encodeURIComponent(s)}/manage`)}
              onChromeChange={({ canManage, canShare }) => {
                detailCanManage = canManage;
                detailCanShare = canShare;
              }}
              onContentReady={handleAsyncContentReady}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'collection' && isQuietCollectionManageRoute}
          {@const activeColSlug = route.slug}
          {@const knownCol = collectionsList.find((c) => c.slug === activeColSlug)}
          {#if isAdmin || knownCol?.can_edit !== false}
            {#if meta !== null || booksLoaded}
              {#key currentNavPos}
                <CollectionManageScreen
                  bind:this={collectionManageRef}
                  slug={activeColSlug}
                  {isAdmin}
                  {meta}
                  allBooks={books}
                  allSeries={seriesList}
                  onBack={() => guardedGoBack(`/collections/${encodeURIComponent(activeColSlug)}`)}
                  onOpenCollection={(s) => guardedNavigate(`/collections/${encodeURIComponent(s)}`)}
                  onSlugChanged={(next) => handleSlugRenamed('collections', activeColSlug, next)}
                  onDeletedToList={() => {
                    leaveGuard.clearAllForProgrammaticExit();
                    replaceRouteAfterDialog(
                      '/collections',
                      `/collections/${encodeURIComponent(activeColSlug)}`
                    );
                  }}
                  onForbidden={() =>
                    replaceCurrentRoute(`/collections/${encodeURIComponent(activeColSlug)}`)
                  }
                  onOrganizationChanged={() =>
                    handleOrganizationChanged({ skipActiveManageReload: true })
                  }
                  onNotify={notify}
                />
              {/key}
            {:else}
              <p class="qs-read-loading">Loading…</p>
            {/if}
          {/if}
        {:else if route.name === 'collection'}
          {#key currentNavPos}
            <CollectionDetailScreen
              bind:this={collectionScreenRef}
              slug={route.slug}
              {books}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              onBack={() => goBack(collectionReturnPath)}
              onOpenBook={(s) => navigate(`/books/${encodeURIComponent(s)}`)}
              onOpenSeries={(s) => navigate(`/series/${encodeURIComponent(s)}`)}
              onOpenManage={(s) => navigate(`/collections/${encodeURIComponent(s)}/manage`)}
              onChromeChange={({ canManage, canShare }) => {
                detailCanManage = canManage;
                detailCanShare = canShare;
              }}
              onContentReady={handleAsyncContentReady}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'shelf' && route.tab === 'series'}
          {#key currentNavPos}
            <SeriesScreen
              bind:this={seriesListRef}
              {seriesList}
              {books}
              loading={!booksLoaded}
              {isAdmin}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              initialQueryString={routeHashQuery}
              onUrlSynced={handleShelfUrlSynced}
              onOpenSeries={(slug) => navigate(`/series/${encodeURIComponent(slug)}`)}
              onOrganizationChanged={handleOrganizationChanged}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'shelf' && route.tab === 'authors'}
          {#key currentNavPos}
            <AuthorsScreen
              bind:this={authorsListRef}
              {authorsList}
              {books}
              loading={!booksLoaded}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              initialQueryString={routeHashQuery}
              onUrlSynced={handleShelfUrlSynced}
              onOpenAuthor={(slug) => navigate(`/authors/${encodeURIComponent(slug)}`)}
              onNotify={notify}
            />
          {/key}
        {:else if route.name === 'shelf' && route.tab === 'collections'}
          {#key currentNavPos}
            <CollectionsScreen
              bind:this={collectionsListRef}
              {collectionsList}
              {books}
              loading={!booksLoaded}
              {isAdmin}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              initialQueryString={routeHashQuery}
              onUrlSynced={handleShelfUrlSynced}
              onOpenCollection={(slug) => navigate(`/collections/${encodeURIComponent(slug)}`)}
              onOrganizationChanged={handleOrganizationChanged}
              onNotify={notify}
            />
          {/key}
        {:else}
          {#key currentNavPos}
            <ShelfScreen
              bind:this={newShelfRef}
              bind:choosing={shelfChoosing}
              {books}
              {seriesList}
              {collectionsList}
              {authorsList}
              allTags={meta?.all_tags || []}
              {jobs}
              {activeGutenbergImports}
              loading={!booksLoaded}
              {isAdmin}
              discoverEnabled={Boolean(meta?.discover_enabled)}
              {requestsVersion}
              navPos={currentNavPos}
              restoreViewState={arrivalKind === 'history'}
              initialQueryString={routeHashQuery}
              onUrlSynced={handleShelfUrlSynced}
              onImportGutenberg={startGutenbergImport}
              onJobCreated={upsertJob}
              onJobsCreated={upsertJobs}
              onOrganizationChanged={handleOrganizationChanged}
              onOpenBook={(slug) => guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
              onResumeBook={(slug, chapterFile) =>
                navigate(
                  chapterFile
                    ? `/books/${encodeURIComponent(slug)}/listen/${encodeURIComponent(chapterFile)}`
                    : `/books/${encodeURIComponent(slug)}/listen`
                )
              }
              onOpenSeries={(slug) => navigate(`/series/${encodeURIComponent(slug)}`)}
              onOpenCollection={(slug) => navigate(`/collections/${encodeURIComponent(slug)}`)}
              onOpenAuthor={(slug) => navigate(`/authors/${encodeURIComponent(slug)}`)}
              onReconnect={handleReconnect}
              onOpenOffline={() => (offlineOpen = true)}
              onOpenAddBook={openAddBook}
              onRequestChanged={refreshRequestsCount}
              onNotify={notify}
            />
          {/key}
        {/if}
      </div>
    </main>
  {/if}

  {#if showTabBar}
    <TabBar {activeSection} onNavigate={guardedNavigate} />
  {/if}
</div>

<ConfirmDialog
  bind:open={leavePromptOpen}
  title={LEAVE_GUARD_COPY.title}
  message={LEAVE_GUARD_COPY.message}
  confirmLabel={LEAVE_GUARD_COPY.confirmLabel}
  cancelLabel={LEAVE_GUARD_COPY.cancelLabel}
  tone="danger"
  manageBackLayer={false}
  onconfirm={async () => {
    leaveGuard.prepareConfirmLeave();
    await tick();
  }}
  onafterconfirm={() => leaveGuard.finishConfirmLeave()}
  oncancel={() => leaveGuard.cancelPrompt()}
/>

<ManageSheet
  bind:open={manageOpen}
  {isAdmin}
  {showIdentity}
  userName={currentUser?.display_name || currentUser?.id || ''}
  offlineSupported={offline.supported}
  savedOfflineCount={offline.savedCount}
  isOffline={offline.isOffline}
  {isStandalone}
  discoverEnabled={Boolean(meta?.discover_enabled)}
  {pendingRequests}
  {pendingMatches}
  externalLibrariesCount={meta?.external_libraries_count || 0}
  activeJobsCount={activeJobs.length}
  failedJobsCount={failedJobs}
  {remoteWorkers}
  {rescanning}
  watchDirEnabled={Boolean(meta?.watch_dir_enabled)}
  onOpenOffline={() => (offlineOpen = true)}
  onReconnect={handleReconnect}
  onOpenSync={() => (syncOpen = true)}
  onInstall={() => {
    if (deferredInstallPrompt) triggerNativeInstall();
    else installOpen = true;
  }}
  onOpenRequests={() => (requestsOpen = true)}
  onOpenAddBook={() => openAddBook()}
  onOpenLibraries={() => (librariesOpen = true)}
  onOpenCleanup={() => (organizeOpen = true)}
  onChooseBooks={enterChooseBooks}
  onOpenJobs={() => (jobsOpen = true)}
  onOpenUsers={() => (usersOpen = true)}
  onOpenTokens={() => (tokensOpen = true)}
  onRescan={rescanLibrary}
/>

{#if isAdmin}
  <AddBookDialog
    bind:open={addBookOpen}
    initialFiles={pendingDropFiles}
    onConsumeInitialFiles={() => (pendingDropFiles = null)}
    onJobCreated={upsertJob}
    onNotify={notify}
  />
{/if}

<ActivitySheet
  bind:open={jobsOpen}
  {jobs}
  {books}
  {seriesList}
  {isAdmin}
  {remoteWorkers}
  onNavigate={guardedNavigate}
  onJobRemoved={handleJobRemoved}
  onJobsCleared={handleJobsCleared}
  onQueuedCancelled={handleQueuedCancelled}
  onNotify={notify}
/>
<RequestsSheet
  bind:this={requestsRef}
  bind:open={requestsOpen}
  {isAdmin}
  {activeGutenbergImports}
  {activeRequestImports}
  onImportGutenberg={startGutenbergImport}
  onJobCreated={upsertJob}
  onOpenBook={(slug) => guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
  onNotify={notify}
  onCountChange={(n) => {
    if (n !== pendingRequests) {
      requestsVersion++;
    }
    pendingRequests = n;
  }}
/>
<OfflineSheet
  bind:open={offlineOpen}
  {books}
  onOpenBook={(slug) => guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
  onSyncNow={() => syncPendingOffline(false)}
  onNotify={notify}
/>
<InstallAppDialog
  bind:open={installOpen}
  canNativeInstall={!!deferredInstallPrompt}
  onNativeInstall={triggerNativeInstall}
/>
<EreaderSyncDialog bind:open={syncOpen} onNotify={notify} />

{#if isAdmin}
  <ApiTokensDialog
    bind:open={tokensOpen}
    authMode={meta?.auth_mode}
    onNotify={notify}
  />
  <LibrariesSheet
    bind:this={librariesRef}
    bind:open={librariesOpen}
    onOpenBook={(slug) => guardedNavigate(`/books/${encodeURIComponent(slug)}`)}
    onMatchesChanged={(n) => (pendingMatches = n)}
    onLibraryChanged={handleOrganizationChanged}
    onNotify={notify}
  />
  <OrganizeSheet
    bind:this={organizeRef}
    bind:open={organizeOpen}
    {activeEnrichJob}
    onLibraryChanged={handleOrganizationChanged}
    onJobCreated={upsertJob}
    onNotify={notify}
  />
  <UsersSheet
    bind:open={usersOpen}
    currentUserId={currentUser?.id || 'default'}
    onNotify={notify}
  />
{/if}

<Toasts items={toasts} hasTabBar={showTabBar} />

<style>
  .qs-shell {
    min-height: 100dvh;
    display: flex;
    flex-direction: column;
  }

  .qs-page {
    flex: 1 0 auto;
    width: 100%;
    background: var(--color-bg);
  }

  .qs-read-loading {
    margin: var(--space-10) 0;
    color: var(--color-ink-secondary);
    font-size: var(--text-sm);
    text-align: center;
  }

  .qs-container {
    max-width: var(--container-max);
    width: 100%;
    margin: 0 auto;
    padding: 0 var(--space-4);
  }

  .qs-book-back,
  .qs-book-manage {
    --icon-cutout: var(--color-bg);
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-tight);
    white-space: nowrap;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }

  .qs-book-back {
    margin-left: calc(var(--space-2) * -1);
    color: var(--color-ink);
  }

  .qs-book-manage {
    margin-right: calc(var(--space-2) * -1);
    color: var(--color-ink-secondary);
  }

  .qs-detail-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    margin-right: calc(var(--space-2) * -1);
  }

  .qs-detail-trailing .qs-book-manage {
    margin-right: 0;
  }

  .qs-book-back:active,
  .qs-book-manage:active {
    --icon-cutout: var(--color-surface-subtle);
    background: var(--color-surface-subtle);
    color: var(--color-ink);
    transform: scale(var(--press-scale));
  }

  .qs-book-back:focus-visible,
  .qs-book-manage:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .qs-book-manage-icon {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }

  .qs-book-attention-dot {
    position: absolute;
    top: calc(var(--space-1) * -1);
    right: calc(var(--space-1) * -1);
    width: var(--space-2);
    height: var(--space-2);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-bg);
  }

  @media (hover: hover) and (pointer: fine) {
    .qs-book-back:hover,
    .qs-book-manage:hover {
      --icon-cutout: var(--color-surface-subtle);
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qs-book-back,
    .qs-book-manage {
      transition-duration: 0.01ms;
    }

    .qs-book-back:active,
    .qs-book-manage:active {
      transform: none;
    }
  }

  @media (min-width: 640px) {
    .qs-container {
      padding: 0 var(--space-6);
    }
  }

  @media (min-width: 960px) {
    .qs-container {
      padding: 0 var(--space-8);
    }
  }
</style>
