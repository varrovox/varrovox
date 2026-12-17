import { findUnresolvedFailedJobs, upsertJobList } from './activity';
import {
  api,
  ApiError,
  CLIENT_ID,
  isAuthExpired,
  isNetworkError,
  jobKindLabel,
  parseJobParams,
  setOnUnauthorized,
  type ActiveImportState,
  type AuthMode,
  type AuthorSummary,
  type BookSummary,
  type ClearableJobStatus,
  type CollectionSummary,
  type JobRow,
  type ProgressRow,
  type RemoteWorkerInfo,
  type SeriesSummary,
  type ServerMeta,
} from './api';
import { covers } from './covers.svelte';
import { computeAvailableGenres } from './genre';
import { evictAllDetailCache, evictDetailCacheForBook, viewStateCache } from './navMemory';
import { offline } from './offline.svelte';
import type { AppRoute } from './router';
import type { RenamableKind } from './slugRenames';

const LAST_AUTH_MODE_KEY = 'varrovox:last_auth_mode';
const PENDING_LOGOUT_KEY = 'varrovox:pending_logout';

function readStoredAuthMode(): AuthMode | null {
  try {
    if (typeof localStorage === 'undefined') return null;
    const raw = localStorage.getItem(LAST_AUTH_MODE_KEY);
    if (raw === 'local' || raw === 'none' || raw === 'cloudflare' || raw === 'proxy') return raw;
    return null;
  } catch {
    return null;
  }
}

function writeStoredAuthMode(mode: AuthMode): void {
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(LAST_AUTH_MODE_KEY, mode);
  } catch {}
}

function hasPendingLogout(): boolean {
  try {
    return typeof localStorage !== 'undefined' && localStorage.getItem(PENDING_LOGOUT_KEY) === '1';
  } catch {
    return false;
  }
}

function setPendingLogout(pending: boolean): void {
  try {
    if (typeof localStorage === 'undefined') return;
    if (pending) localStorage.setItem(PENDING_LOGOUT_KEY, '1');
    else localStorage.removeItem(PENDING_LOGOUT_KEY);
  } catch {}
}

function parseEventJSON<T = any>(ev: MessageEvent): T | null {
  try {
    return JSON.parse(ev.data) as T;
  } catch {
    return null;
  }
}

function formatOfflineSyncToast(syncedProgress: number, syncedAnnotations: number): string {
  const parts: string[] = [];
  if (syncedProgress > 0) parts.push('reading progress');
  if (syncedAnnotations > 0) {
    parts.push(`${syncedAnnotations} note${syncedAnnotations === 1 ? '' : 's'}`);
  }
  return `Synced offline ${parts.join(' & ')}`;
}

export interface LibraryStoreOptions {
  getRoute: () => AppRoute;
  onNotify: (msg: string, isErr?: boolean) => void;
  isLibrariesOpen: () => boolean;
  isOrganizeOpen: () => boolean;
  isRequestsOpen: () => boolean;
  onReloadActiveBook: () => void;
  onReloadActiveDetail: (
    bookSlug?: string,
    opts?: { force?: boolean; skipManage?: boolean }
  ) => void;
  onReloadStudio: () => void;
  onReaderJobUpdate: (job: JobRow) => void;
  onReaderChapterRendered: (chapter: number) => void;
  onExternalProgress: (progress?: ProgressRow) => void;
  onLibrariesScanProgress: (data: any) => void;
  onLibrariesReload: () => void;
  onOrganizeReload: () => void;
  onRequestsReload: () => void;
  onAdminOverviewReload?: () => void;
  onAuthExpired?: () => void;
}

export type AuthGateState = 'loading' | 'none' | 'setup' | 'login' | 'recovery';

export function createLibraryStore(opts: LibraryStoreOptions) {
  let books = $state<BookSummary[]>([]);
  let allGenres = $derived(computeAvailableGenres(books).map((g) => g.name));
  let seriesList = $state<SeriesSummary[]>([]);
  let collectionsList = $state<CollectionSummary[]>([]);
  let authorsList = $state<AuthorSummary[]>([]);
  let booksLoaded = $state(false);
  let authExpired = $state(false);
  let authMode = $state<AuthMode | null>(readStoredAuthMode());
  let authGate = $state<AuthGateState>(
    typeof navigator !== 'undefined' && !navigator.onLine
      ? readStoredAuthMode() === 'local' && !offline.hasSavedUserHint()
        ? 'login'
        : 'none'
      : 'loading'
  );
  let canMigrateDefault = $state(false);
  let sessionEpoch = 0;
  let signingOut = false;
  let sseAuthProbing = false;
  let jobs = $state<JobRow[]>([]);
  let downloadingGutenbergIds = $state<Set<number>>(new Set());
  let downloadingRequestIds = $state<Set<string>>(new Set());
  let meta = $state<ServerMeta | null>(null);
  let pendingRequests = $state(0);
  let pendingMatches = $state(0);
  let unresolvedFlags = $state(0);
  let requestsVersion = $state(0);
  let rescanning = $state(false);

  let currentUser = $derived(meta?.current_user ?? null);
  let isAdmin = $derived(currentUser?.is_admin ?? false);
  let remoteWorkers = $derived<RemoteWorkerInfo[]>(isAdmin ? (meta?.worker?.remote ?? []) : []);
  let showIdentity = $derived(
    Boolean(currentUser && (meta?.auth_mode !== 'none' || currentUser.id !== 'default'))
  );

  let activeJobs = $derived(jobs.filter((j) => j.status === 'running' || j.status === 'queued'));
  let activeEnrichJob = $derived(
    jobs.find((j) => j.kind === 'enrich_metadata' && (j.status === 'running' || j.status === 'queued')) ?? null
  );
  let activeJob = $derived(activeJobs[0] ?? null);
  let activeJobLabel = $derived(activeJob ? jobKindLabel(activeJob.kind, true) : '');
  let activeJobPct = $derived(activeJob ? activeJob.progress_pct : 0);
  let failedJobs = $derived(findUnresolvedFailedJobs(jobs).length);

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

  function isSlugInUse(kind: RenamableKind, slug: string): boolean {
    const list = kind === 'series' ? seriesList : kind === 'authors' ? authorsList : collectionsList;
    return list.some((x) => x.slug === slug);
  }

  function applyLocalSlugRename(kind: RenamableKind, from: string, to: string) {
    if (kind === 'series') {
      seriesList = seriesList.map((x) => (x.slug === from ? { ...x, slug: to } : x));
    } else if (kind === 'authors') {
      authorsList = authorsList.map((x) => (x.slug === from ? { ...x, slug: to } : x));
    } else {
      collectionsList = collectionsList.map((x) => (x.slug === from ? { ...x, slug: to } : x));
    }
  }

  function refreshJobs() {
    if (authExpired || authGate !== 'none') return;
    const epoch = sessionEpoch;
    api
      .listJobs()
      .then((res) => {
        if (epoch !== sessionEpoch) return;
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
      opts.onNotify(`Adding "${req.title || 'book'}" from Project Gutenberg…`);
      return true;
    } catch (e: any) {
      if (e instanceof ApiError && e.status === 409) {
        refreshJobs();
        opts.onNotify(e.message || 'This book is already being added to your library');
      } else {
        opts.onNotify(e?.message || 'Import from Project Gutenberg failed', true);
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

  function clearSessionMemory() {
    sessionEpoch++;
    disconnectSSE();
    void offline.detachSession();
    books = [];
    jobs = [];
    meta = null;
    seriesList = [];
    collectionsList = [];
    authorsList = [];
    pendingRequests = 0;
    pendingMatches = 0;
    unresolvedFlags = 0;
    evictAllDetailCache();
    viewStateCache.clear();
    covers.invalidate();
  }

  function handleAuthExpired(e: any, silent = false) {
    const isLocal = (authMode ?? meta?.auth_mode) === 'local';
    const wasAlreadyGated = isLocal ? authGate === 'login' : authExpired;
    clearSessionMemory();
    if (isLocal) {
      authExpired = false;
      authGate = 'login';
      booksLoaded = true;
      opts.onAuthExpired?.();
      if (!silent && !wasAlreadyGated) {
        opts.onNotify('Session expired — please sign in again', true);
      }
      return;
    }
    authExpired = true;
    authGate = 'none';
    booksLoaded = true;
    if (!silent && !wasAlreadyGated) {
      opts.onNotify(e?.message || 'Sign-in required', true);
    }
  }

  async function loadOfflineFallback() {
    if (authExpired || authGate !== 'none' || offline.isDetached) return;
    const epoch = sessionEpoch;
    if (!meta) {
      const cachedMeta = await offline.getCachedServerMeta();
      if (epoch !== sessionEpoch || offline.isDetached) return;
      if (cachedMeta) {
        meta = cachedMeta;
        authMode = cachedMeta.auth_mode;
        await offline.setCurrentUser(cachedMeta.current_user?.id || 'default');
        if (epoch !== sessionEpoch || offline.isDetached) return;
      }
    }
    try {
      const offlineSummaries = await offline.listOfflineBooksAsSummaries();
      if (epoch !== sessionEpoch || offline.isDetached) return;
      books = offlineSummaries;
    } catch {
      if (epoch === sessionEpoch) books = [];
    }
  }

  async function refreshOrganization() {
    if (offline.isOffline || authExpired || authGate !== 'none') return;
    const epoch = sessionEpoch;
    const [sr, cr, ar] = await Promise.all([
      api.listSeries().catch(() => null),
      api.listCollections().catch(() => null),
      api.listAuthors().catch(() => null),
    ]);
    if (epoch !== sessionEpoch) return;
    if (sr) seriesList = sr.series || [];
    if (cr) collectionsList = cr.collections || [];
    if (ar) authorsList = ar.authors || [];
  }

  async function refreshBooks() {
    if (authExpired || authGate !== 'none') return;
    const epoch = sessionEpoch;
    await offline.init();
    if (epoch !== sessionEpoch) return;
    if (!offline.isOffline) {
      try {
        const res = await api.listBooks();
        if (epoch !== sessionEpoch) return;
        authExpired = false;
        offline.setServerReachable(true);
        books = res.books;
        refreshOrganization().catch(() => {});
        return;
      } catch (e: any) {
        if (epoch !== sessionEpoch) return;
        if (isAuthExpired(e)) {
          handleAuthExpired(e, false);
          return;
        }
        if (!isNetworkError(e)) {
          opts.onNotify(e.message || 'Failed to load books', true);
          return;
        }
        offline.setServerReachable(false);
      }
    }
    await loadOfflineFallback();
  }

  async function refreshRequestsCount() {
    if (offline.isOffline || authExpired || authGate !== 'none') return;
    const epoch = sessionEpoch;
    try {
      const res = await api.listRequests();
      if (epoch !== sessionEpoch) return;
      pendingRequests = res.pending_count || 0;
    } catch {}
  }

  async function syncPendingOffline(silent = false, syncOpts?: { verifyUser?: boolean }) {
    if (!navigator.onLine || authExpired || authGate !== 'none') return;
    const epoch = sessionEpoch;
    const { syncedProgress, syncedAnnotations } = await offline.flushSyncQueue({
      verifyUser: syncOpts?.verifyUser,
    });
    if (epoch !== sessionEpoch) return;
    if (!silent && (syncedProgress > 0 || syncedAnnotations > 0)) {
      opts.onNotify(formatOfflineSyncToast(syncedProgress, syncedAnnotations));
    }
    if (syncedProgress > 0 || syncedAnnotations > 0) {
      if (syncedProgress > 0) evictAllDetailCache();
      await refreshBooks();
    }
  }

  function hasUsableOfflineSession(): boolean {
    if (offline.isDetached) return false;
    if (meta !== null) return true;
    const storedMode = authMode ?? readStoredAuthMode();
    if (storedMode === 'local') {
      return offline.hasSavedUserHint();
    }
    return true;
  }

  async function loadAll(silentOffline: boolean) {
    const epoch = sessionEpoch;
    if (!navigator.onLine) {
      offline.setOnline(false);
      if (!hasUsableOfflineSession()) {
        authGate = 'login';
        return;
      }
      await offline.init();
      if (epoch !== sessionEpoch) return;
      authGate = 'none';
      await loadOfflineFallback();
      return;
    }
    try {
      // Complete any deferred sign-out before checking authStatus so an offline sign-out can
      // never silently re-authenticate the previous user on reconnect.
      if (hasPendingLogout()) {
        await api.authLogout();
        setPendingLogout(false);
        if (epoch !== sessionEpoch) return;
      }

      const status = await api.authStatus();
      if (epoch !== sessionEpoch) return;
      authMode = status.auth_mode;
      writeStoredAuthMode(status.auth_mode);
      canMigrateDefault = Boolean(status.can_migrate_default);
      if (!status.authenticated) {
        if (status.auth_mode === 'local') {
          clearSessionMemory();
          authExpired = false;
          authGate = status.setup_required
            ? 'setup'
            : status.recovery_required
              ? 'recovery'
              : 'login';
          return;
        }
        handleAuthExpired(new ApiError('Sign-in required', 401), silentOffline);
        return;
      }

      const [b, j, m, sr, cr, ar] = await Promise.all([
        api.listBooks(),
        api.listJobs(),
        api.meta(),
        api.listSeries().catch(() => null),
        api.listCollections().catch(() => null),
        api.listAuthors().catch(() => null),
      ]);
      if (epoch !== sessionEpoch) return;
      authExpired = false;
      authMode = m.auth_mode;
      writeStoredAuthMode(m.auth_mode);
      offline.setServerReachable(true);
      books = b.books;
      jobs = j.jobs;
      meta = m;
      if (sr) seriesList = sr.series || [];
      if (cr) collectionsList = cr.collections || [];
      if (ar) authorsList = ar.authors || [];
      pendingRequests = m.pending_requests_count ?? 0;
      pendingMatches = m.pending_matches_count ?? 0;
      unresolvedFlags = m.unresolved_flags_count ?? 0;
      await offline.init();
      if (epoch !== sessionEpoch) return;
      await offline.cacheServerMeta(m);
      if (epoch !== sessionEpoch) return;
      authGate = 'none';
      connectSSE();
      const { syncedProgress, syncedAnnotations } = await offline.flushSyncQueue();
      if (epoch !== sessionEpoch) return;
      if (syncedProgress > 0 || syncedAnnotations > 0) {
        if (syncedProgress > 0) evictAllDetailCache();
        const refreshed = await api.listBooks().catch(() => null);
        if (epoch !== sessionEpoch) return;
        if (refreshed) books = refreshed.books;
        opts.onNotify(formatOfflineSyncToast(syncedProgress, syncedAnnotations));
      }
    } catch (e: any) {
      if (epoch !== sessionEpoch) return;
      if (isAuthExpired(e)) {
        handleAuthExpired(e, silentOffline);
        return;
      }
      if (isNetworkError(e)) {
        offline.setServerReachable(false);
        if (!hasUsableOfflineSession()) {
          authGate = authGate === 'setup' || authGate === 'recovery' ? authGate : 'login';
          if (!silentOffline) {
            opts.onNotify('Server unreachable — check your connection and try again.', true);
          }
          return;
        }
        await offline.init();
        if (epoch !== sessionEpoch) return;
        authGate = 'none';
        await loadOfflineFallback();
        if (!silentOffline && books.length === 0) {
          opts.onNotify('Offline — no books saved on this device yet.', true);
        }
        return;
      }
      if (authGate === 'loading' && !hasUsableOfflineSession()) {
        authGate = 'login';
      } else if (authGate === 'loading') {
        authGate = 'none';
      }
      if (!silentOffline) {
        opts.onNotify(e.message || 'Failed to connect to server', true);
      }
    }
  }

  async function completeLocalAuth() {
    setPendingLogout(false);
    // Synchronously wipe any prior user's memory, detail/view caches, offline handle, and SSE stream
    // before loading the newly signed-in user (prevents cross-user SSE/UI leaks on invite switches).
    clearSessionMemory();
    authMode = 'local';
    writeStoredAuthMode('local');
    authExpired = false;
    authGate = 'loading';
    canMigrateDefault = false;
    booksLoaded = false;
    await refreshAll(false);
  }

  async function signOut(): Promise<boolean> {
    if (signingOut) return false;
    signingOut = true;
    const prevEpoch = sessionEpoch;
    try {
      let serverLoggedOut = false;
      try {
        await api.authLogout();
        serverLoggedOut = true;
        setPendingLogout(false);
      } catch {
        // Persist pending_logout so reconnect revokes the HttpOnly cookie before checking authStatus.
        setPendingLogout(true);
      }
      clearSessionMemory();
      await offline.detachSession();
      authMode = 'local';
      writeStoredAuthMode('local');
      authExpired = false;
      authGate = 'login';
      booksLoaded = true;
      return serverLoggedOut && prevEpoch >= 0;
    } finally {
      signingOut = false;
    }
  }

  async function refreshAll(silentOffline = false) {
    try {
      await loadAll(silentOffline);
    } finally {
      booksLoaded = true;
    }
  }

  async function rescanLibrary() {
    if (rescanning) return;
    rescanning = true;
    try {
      await api.syncBooks();
      evictAllDetailCache();
      await refreshBooks();
      covers.invalidate();
      opts.onNotify('Library rescanned');
    } catch (e: any) {
      opts.onNotify(e.message || 'Rescan failed', true);
    } finally {
      rescanning = false;
    }
  }

  function handleOrganizationChanged(changeOpts?: { skipActiveManageReload?: boolean }) {
    evictAllDetailCache();
    void refreshBooks();
    api.meta().then((m) => (meta = m)).catch(() => {});
    const r = opts.getRoute();
    if (r.name === 'series' || r.name === 'collection' || r.name === 'author') {
      opts.onReloadActiveDetail(undefined, {
        force: true,
        skipManage: changeOpts?.skipActiveManageReload,
      });
    } else if (r.name === 'book') {
      opts.onReloadActiveBook();
    }
  }

  function handleBookProgressChanged(bookSlug: string) {
    if (bookSlug) {
      evictDetailCacheForBook(bookSlug);
    }
    void refreshBooks();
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
    if (sseRetryTimer || !navigator.onLine || authExpired || authGate !== 'none') return;
    const delay = sseBackoffMs;
    sseBackoffMs = Math.min(15000, Math.round(sseBackoffMs * 1.8));
    sseRetryTimer = setTimeout(() => {
      sseRetryTimer = null;
      connectSSE();
    }, delay);
  }

  function connectSSE() {
    if (!navigator.onLine || authExpired || authGate !== 'none') return;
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
      void refreshRequestsCount();
      refreshJobs();
    };
    src.onerror = () => {
      if (es !== src) return;
      if (src.readyState === EventSource.CLOSED) {
        src.close();
        es = null;
        if (navigator.onLine && !sseAuthProbing && authGate === 'none' && !authExpired) {
          const epoch = sessionEpoch;
          sseAuthProbing = true;
          void api
            .authStatus()
            .then((st) => {
              if (epoch !== sessionEpoch) return;
              if (!st.authenticated) {
                authMode = st.auth_mode;
                handleAuthExpired(new ApiError('Session expired', 401), false);
              } else {
                scheduleSSEReconnect();
              }
            })
            .catch(() => {
              if (epoch === sessionEpoch) scheduleSSEReconnect();
            })
            .finally(() => {
              sseAuthProbing = false;
            });
          return;
        }
        scheduleSSEReconnect();
      }
    };
    src.addEventListener('job_updated', (ev: MessageEvent) => {
      const j = parseEventJSON<JobRow>(ev);
      if (!j) return;
      const r = opts.getRoute();
      upsertJob(j);
      if (j.status === 'done') {
        if ((j.kind === 'prep_ai' || j.kind === 'scan') && r.name === 'studio' && r.slug === j.book_slug) {
          opts.onReloadStudio();
        }
        if (j.kind === 'package' && r.name === 'book' && r.slug === j.book_slug) {
          opts.onReloadActiveBook();
        }
      }
      if (j.status === 'failed' && j.error) {
        opts.onNotify(`${jobKindLabel(j.kind)} failed: ${j.error}`, true);
      }
      if (r.name === 'read' && r.slug === j.book_slug) {
        opts.onReaderJobUpdate(j);
      }
    });
    src.addEventListener('jobs_cleared', () => {
      refreshJobs();
    });
    src.addEventListener('chapter_rendered', (ev: MessageEvent) => {
      const d = parseEventJSON<{ chapter?: number; slug?: string }>(ev);
      if (!d || typeof d.chapter !== 'number') return;
      const r = opts.getRoute();
      if (r.name === 'read' && (!d.slug || d.slug === r.slug)) {
        opts.onReaderChapterRendered(d.chapter);
      }
    });
    src.addEventListener('progress_updated', (ev: MessageEvent) => {
      const d = parseEventJSON<{ slug?: string; client_id?: string; progress?: ProgressRow }>(ev);
      if (!d) return;
      const evSlug = typeof d.slug === 'string' ? d.slug : '';
      if (evSlug) {
        evictDetailCacheForBook(evSlug);
      }
      if (d.client_id && d.client_id === CLIENT_ID) return;
      const r = opts.getRoute();
      if (r.name === 'shelf') {
        void refreshBooks();
      } else if (r.name === 'book' && evSlug && evSlug === r.slug) {
        opts.onReloadActiveBook();
      } else if (r.name === 'series' || r.name === 'collection' || r.name === 'author') {
        opts.onReloadActiveDetail(evSlug || undefined);
      } else if (r.name === 'read' && evSlug && evSlug === r.slug && d.progress) {
        opts.onExternalProgress(d.progress);
      }
    });
    src.addEventListener('library_updated', (ev: MessageEvent) => {
      const d = parseEventJSON<{ slug?: string }>(ev);
      const evSlug = typeof d?.slug === 'string' && d.slug ? d.slug : '*';
      evictAllDetailCache();
      void refreshBooks();
      if (evSlug === '*') {
        if (opts.isLibrariesOpen()) {
          opts.onLibrariesReload();
        } else if (isAdmin) {
          api
            .listMatches()
            .then((res) => {
              pendingMatches = (res.matches || []).length;
            })
            .catch(() => {});
        }
        if (opts.isOrganizeOpen()) {
          opts.onOrganizeReload();
        }
      }
      const r = opts.getRoute();
      if (r.name === 'book' && (evSlug === '*' || evSlug === r.slug)) {
        opts.onReloadActiveBook();
      }
      if (r.name === 'series' || r.name === 'collection' || r.name === 'author') {
        opts.onReloadActiveDetail();
      }
      if (r.name === 'studio' && (evSlug === '*' || evSlug === r.slug)) {
        opts.onReloadStudio();
      }
      if (r.name === 'admin' && r.tab === 'overview') {
        opts.onAdminOverviewReload?.();
      }
    });
    src.addEventListener('admin_activity', () => {
      if (!isAdmin) return;
      const r = opts.getRoute();
      if (r.name === 'admin' && r.tab === 'overview') {
        opts.onAdminOverviewReload?.();
      }
    });
    src.addEventListener('flags_updated', () => {
      if (!isAdmin) return;
      api
        .meta()
        .then((m) => {
          meta = m;
          unresolvedFlags = m.unresolved_flags_count ?? 0;
        })
        .catch(() => {});
      const r = opts.getRoute();
      if (r.name === 'admin' && r.tab === 'overview') {
        opts.onAdminOverviewReload?.();
      }
    });
    src.addEventListener('library_scan_progress', (ev: MessageEvent) => {
      const d = parseEventJSON(ev);
      if (d) opts.onLibrariesScanProgress(d);
    });
    src.addEventListener('requests_updated', () => {
      requestsVersion++;
      void refreshRequestsCount();
      if (opts.isRequestsOpen()) {
        opts.onRequestsReload();
      }
      const r = opts.getRoute();
      if (r.name === 'admin' && r.tab === 'overview') {
        opts.onAdminOverviewReload?.();
      }
    });
    src.addEventListener('workers_updated', (ev: MessageEvent) => {
      const d = parseEventJSON<{ workers?: RemoteWorkerInfo[] }>(ev);
      if (d && meta && Array.isArray(d.workers)) {
        meta = {
          ...meta,
          worker: {
            ...meta.worker,
            remote: d.workers,
          },
        };
      }
    });
  }

  async function handleReconnect() {
    offline.setOnline(navigator.onLine);
    if (!navigator.onLine) {
      opts.onNotify('Still offline — check your network connection', true);
      return;
    }
    await refreshAll(false);
    if (!offline.isOffline && authGate === 'none' && !authExpired) {
      connectSSE();
      opts.onReloadActiveBook();
      opts.onReloadActiveDetail(undefined, { force: true });
      if (opts.getRoute().name === 'studio') opts.onReloadStudio();
      opts.onNotify('Reconnected to server');
    }
  }

  function mount(): () => void {
    setOnUnauthorized((_url, err) => {
      if (authGate === 'none' && !authExpired) {
        handleAuthExpired(err, false);
      }
    });

    if (opts.getRoute().name !== 'invite') {
      void refreshAll(false);
    }

    const onOnline = async () => {
      offline.setOnline(true);
      if (opts.getRoute().name === 'invite') return;
      await refreshAll(true);
      if (!offline.isOffline && authGate === 'none' && !authExpired) {
        connectSSE();
        opts.onReloadActiveBook();
        opts.onReloadActiveDetail(undefined, { force: true });
        if (opts.getRoute().name === 'studio') opts.onReloadStudio();
      }
    };
    const onOffline = () => {
      offline.setOnline(false);
      disconnectSSE();
      if (opts.getRoute().name === 'shelf' && authGate === 'none') {
        void loadOfflineFallback();
      }
    };
    const onVisibility = () => {
      if (
        document.visibilityState !== 'visible' ||
        !navigator.onLine ||
        authExpired ||
        authGate !== 'none' ||
        opts.getRoute().name === 'invite'
      ) {
        return;
      }
      if (!es || es.readyState === EventSource.CLOSED) {
        connectSSE();
      }
      if (offline.pendingSyncCount > 0) {
        syncPendingOffline(false, { verifyUser: true }).catch(() => {});
      }
      refreshJobs();
      const r = opts.getRoute();
      if (r.name === 'shelf') {
        void refreshBooks();
        void refreshRequestsCount();
      } else if (r.name === 'book') {
        opts.onReloadActiveBook();
      } else if (r.name === 'studio') {
        opts.onReloadStudio();
      } else if (r.name === 'series' || r.name === 'collection' || r.name === 'author') {
        opts.onReloadActiveDetail();
      } else if (r.name === 'read') {
        opts.onExternalProgress();
      }
    };
    // Release the SSE stream on bfcache hide so multiple cached tabs cannot exhaust browser
    // per-origin HTTP/1.1 connection slots; re-establish if the page is restored.
    const onPageHide = () => disconnectSSE();
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted && authGate === 'none' && !authExpired && opts.getRoute().name !== 'invite') {
        connectSSE();
      }
    };

    window.addEventListener('online', onOnline);
    window.addEventListener('offline', onOffline);
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('pagehide', onPageHide);
    window.addEventListener('pageshow', onPageShow);

    return () => {
      setOnUnauthorized(null);
      window.removeEventListener('online', onOnline);
      window.removeEventListener('offline', onOffline);
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('pagehide', onPageHide);
      window.removeEventListener('pageshow', onPageShow);
      disconnectSSE();
    };
  }

  return {
    get books() {
      return books;
    },
    get allGenres() {
      return allGenres;
    },
    get seriesList() {
      return seriesList;
    },
    get collectionsList() {
      return collectionsList;
    },
    get authorsList() {
      return authorsList;
    },
    get booksLoaded() {
      return booksLoaded;
    },
    get authExpired() {
      return authExpired;
    },
    get authMode() {
      return authMode ?? meta?.auth_mode ?? null;
    },
    get authGate() {
      return authGate;
    },
    get canMigrateDefault() {
      return canMigrateDefault;
    },
    get jobs() {
      return jobs;
    },
    get meta() {
      return meta;
    },
    get currentUser() {
      return currentUser;
    },
    get isAdmin() {
      return isAdmin;
    },
    get remoteWorkers() {
      return remoteWorkers;
    },
    get showIdentity() {
      return showIdentity;
    },
    get activeJobs() {
      return activeJobs;
    },
    get activeEnrichJob() {
      return activeEnrichJob;
    },
    get activeJobLabel() {
      return activeJobLabel;
    },
    get activeJobPct() {
      return activeJobPct;
    },
    get failedJobs() {
      return failedJobs;
    },
    get activeGutenbergImports() {
      return activeGutenbergImports;
    },
    get activeRequestImports() {
      return activeRequestImports;
    },
    get pendingRequests() {
      return pendingRequests;
    },
    set pendingRequests(n: number) {
      if (n !== pendingRequests) requestsVersion++;
      pendingRequests = n;
    },
    get pendingMatches() {
      return pendingMatches;
    },
    set pendingMatches(n: number) {
      pendingMatches = n;
    },
    get unresolvedFlags() {
      return unresolvedFlags;
    },
    set unresolvedFlags(n: number) {
      unresolvedFlags = n;
    },
    get requestsVersion() {
      return requestsVersion;
    },
    get rescanning() {
      return rescanning;
    },
    isSlugInUse,
    applyLocalSlugRename,
    refreshBooks,
    refreshRequestsCount,
    syncPendingOffline,
    handleReconnect,
    refreshAll,
    completeLocalAuth,
    signOut,
    clearSessionMemory,
    rescanLibrary,
    handleOrganizationChanged,
    handleBookProgressChanged,
    startGutenbergImport,
    upsertJob,
    upsertJobs,
    handleJobRemoved,
    handleJobsCleared,
    handleQueuedCancelled,
    mount,
  };
}
