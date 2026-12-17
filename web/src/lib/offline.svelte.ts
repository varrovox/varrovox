import {
  api,
  ApiError,
  bookCoverUrl,
  isAuthExpired,
  isNetworkError,
  makeClientId,
  type AlignmentFile,
  type AlignmentTrack,
  type AnnotationRow,
  type BookDetail,
  type BookProgressSummary,
  type BookSummary,
  type ProgressRow,
  type ServerMeta,
} from './api';
import { buildAudioStreamUrl, getChapterClips, needsCompatAAC } from './audioClips';
import {
  audioBlobKey,
  coverBlobKey,
  detachOfflineDbSession,
  epubBlobKey,
  getOfflineDbUser,
  idbClearCurrentUserDatabase,
  idbDeleteBlob,
  idbDeleteBookAndBlobs,
  idbDeleteSyncOp,
  idbDeleteSyncOpIfUnchanged,
  idbGetBlob,
  idbGetBook,
  idbGetMetaCache,
  idbHasBlob,
  idbListBooks,
  idbListSyncOps,
  idbPutBlob,
  idbPutBook,
  idbPutMetaCache,
  idbPutSyncOp,
  idbUpdateBook,
  idbUpdateSyncOp,
  isIndexedDBAvailable,
  isOfflineDbDetached,
  markOfflineDbDetached,
  normalizeOfflineUserId,
  setOfflineDbUser,
  type OfflineAudioEntry,
  type OfflineBookRecord,
  type SyncOp,
} from './offlineDb';

const LAST_OFFLINE_USER_KEY = 'varrovox:last_offline_user';

function readLastUserHint(): string | null {
  try {
    if (typeof localStorage === 'undefined') return null;
    const raw = localStorage.getItem(LAST_OFFLINE_USER_KEY);
    return raw ? normalizeOfflineUserId(raw) : null;
  } catch {
    return null;
  }
}

function writeLastUserHint(userId: string): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.setItem(LAST_OFFLINE_USER_KEY, normalizeOfflineUserId(userId));
  } catch {
    // ignore storage quota / private-browsing errors
  }
}

function clearLastUserHintStorage(): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.removeItem(LAST_OFFLINE_USER_KEY);
  } catch {
    // ignore private-browsing errors
  }
}

export interface OfflineBookSummary {
  slug: string;
  user_id: string;
  title: string;
  author: string;
  status: 'downloading' | 'complete' | 'partial';
  total_bytes: number;
  downloaded_chapters: number;
  expected_chapters: number;
  has_epub: boolean;
  has_cover: boolean;
  saved_at: string;
  updated_at: string;
  rendered_chapters_at_save: number;
  total_duration_ms_at_save: number;
  voice_at_save: string;
  lang_at_save: string;
  speed_at_save: number;
}

export interface DownloadProgress {
  slug: string;
  phase: 'metadata' | 'epub' | 'audio' | 'finalizing';
  completedChapters: number;
  totalChapters: number;
  bytesDownloaded: number;
  currentLabel: string;
}

export interface StorageStats {
  usedOfflineBytes: number;
  bookCount: number;
  quotaBytes?: number;
  usageBytes?: number;
  persisted?: boolean;
}

interface UniqueAudioDownloadItem {
  fname: string;
  label: string;
  duration_ms: number;
  compatAAC: boolean;
}

/**
 * Deduplicate downloadable audio files across AlignmentFile.tracks, chapter clips, and chapter.audio
 * so a 50-chapter single-file .m4b is downloaded ONCE and expected_audio_count matches unique blobs.
 */
function collectUniqueAudioFiles(alignment: AlignmentFile | null | undefined): UniqueAudioDownloadItem[] {
  if (!alignment) return [];
  const trackMeta = new Map<string, AlignmentTrack>();
  for (const t of alignment.tracks || []) trackMeta.set(t.file, t);

  const seen = new Set<string>();
  const items: UniqueAudioDownloadItem[] = [];
  const add = (fname: string, label: string, duration_ms: number) => {
    const clean = (fname || '').split('/').pop() || '';
    if (!clean || seen.has(clean)) return;
    seen.add(clean);
    const meta = trackMeta.get(clean);
    items.push({
      fname: clean,
      label: label || clean,
      duration_ms: meta?.duration_ms || duration_ms || 0,
      compatAAC: needsCompatAAC(clean, meta),
    });
  };

  for (const t of alignment.tracks || []) {
    add(t.file, t.file, t.duration_ms);
  }
  for (const ch of alignment.chapters || []) {
    for (const clip of getChapterClips(ch)) {
      add(clip.track_file, ch.title, ch.duration_ms);
    }
  }
  return items;
}

function guessAudioMime(fname: string, headerType?: string | null): string {
  const clean = (headerType || '').split(';')[0].trim().toLowerCase();
  if (clean && clean !== 'application/octet-stream') return clean;
  const lower = fname.toLowerCase();
  if (lower.endsWith('.m4a') || lower.endsWith('.mp4')) return 'audio/mp4';
  if (lower.endsWith('.mp3')) return 'audio/mpeg';
  if (lower.endsWith('.wav')) return 'audio/wav';
  if (lower.endsWith('.ogg')) return 'audio/ogg';
  return 'audio/mp4';
}

async function responseToTypedBlob(
  res: Response,
  fallbackType: string,
  opts?: { expectImage?: boolean }
): Promise<{ blob: Blob; contentType: string }> {
  const rawHeader = (res.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
  if (opts?.expectImage) {
    if (rawHeader && !rawHeader.startsWith('image/')) {
      throw new Error(`Unexpected cover content type (${rawHeader})`);
    }
  } else if (rawHeader.includes('text/html')) {
    throw new ApiError('Authentication session expired — please reload and sign in again.', 401);
  }
  const contentType =
    opts?.expectImage
      ? rawHeader || fallbackType
      : fallbackType;
  const rawBlob = await res.blob();
  const blob = rawBlob.type === contentType ? rawBlob : rawBlob.slice(0, rawBlob.size, contentType);
  return { blob, contentType };
}

function toSummary(rec: OfflineBookRecord): OfflineBookSummary {
  return {
    slug: rec.slug,
    user_id: rec.user_id || 'default',
    title: rec.detail.summary.title || rec.slug,
    author: rec.detail.summary.author || '',
    status: rec.status,
    total_bytes: rec.total_bytes,
    downloaded_chapters: Object.keys(rec.audio_files || {}).length,
    expected_chapters: rec.expected_audio_count,
    has_epub: rec.has_epub,
    has_cover: rec.has_cover,
    saved_at: rec.saved_at,
    updated_at: rec.updated_at,
    rendered_chapters_at_save: rec.rendered_chapters_at_save,
    total_duration_ms_at_save: rec.total_duration_ms_at_save,
    voice_at_save: rec.voice_at_save,
    lang_at_save: rec.lang_at_save,
    speed_at_save: rec.speed_at_save,
  };
}

function computeTotalBytes(rec: OfflineBookRecord): number {
  let total = (rec.epub_bytes || 0) + (rec.cover_bytes || 0);
  for (const a of Object.values(rec.audio_files || {})) {
    total += a.bytes || 0;
  }
  return total;
}

function makeProgressSummary(
  detail: BookDetail,
  chapterFile: string,
  sentenceId: string,
  positionMs: number,
  updatedAt: string,
  finishedAt?: string
): BookProgressSummary {
  const chapters = detail.chapters || [];
  const idx = chapters.findIndex((c) => c.file === chapterFile);
  let pct = 0;
  if (finishedAt) {
    pct = 100;
  } else if (idx >= 0 && chapters.length > 0) {
    const allTimed = chapters.every((c) => c.duration_ms > 0);
    if (allTimed) {
      let totalDur = 0;
      let beforeDur = 0;
      for (let i = 0; i < chapters.length; i++) {
        totalDur += chapters[i].duration_ms;
        if (i < idx) beforeDur += chapters[i].duration_ms;
      }
      if (totalDur > 0) {
        const clamped = Math.max(0, Math.min(positionMs, chapters[idx].duration_ms));
        pct = Math.round(((beforeDur + clamped) / totalDur) * 100);
      }
    } else {
      const chFrac =
        chapters[idx].duration_ms > 0 && positionMs > 0
          ? Math.min(1, positionMs / chapters[idx].duration_ms)
          : 0;
      pct = Math.round(((idx + chFrac) / chapters.length) * 100);
    }
    pct = Math.max(0, Math.min(100, pct));
    if (pct === 0 && (idx > 0 || positionMs > 0 || sentenceId)) pct = 1;
  }
  return {
    chapter_file: chapterFile,
    chapter_index: idx >= 0 ? idx + 1 : 0,
    chapter_title: idx >= 0 ? chapters[idx].title : '',
    sentence_id: sentenceId,
    position_ms: positionMs,
    percent: pct,
    finished_at: finishedAt || undefined,
    updated_at: updatedAt,
  };
}

type ProgressStamp = { updated_at?: string } | null | undefined;

/** Whichever progress was written last; a missing or unparseable timestamp loses. */
function newerProgress<P extends ProgressStamp>(a: P, b: P): P {
  if (!a) return b;
  if (!b) return a;
  const ta = Date.parse(a.updated_at || '');
  const tb = Date.parse(b.updated_at || '');
  return Number.isFinite(ta) && (!Number.isFinite(tb) || ta > tb) ? a : b;
}

function logIdbError(op: string, err: unknown): void {
  console.warn(`[offline] ${op} failed`, err);
}

// Statuses that mean the server will never accept this queued write: bad payload, target
// deleted, too large, or failed validation. Everything else (401, 403, 409, 429, 5xx) may
// succeed later, so the op stays queued rather than discarding the user's progress or notes.
const PERMANENT_SYNC_FAILURES = new Set([400, 404, 410, 413, 422]);

function friendlyStorageError(err: unknown): string {
  if (err && typeof err === 'object' && 'name' in err) {
    const name = String((err as { name: unknown }).name);
    if (name === 'QuotaExceededError') {
      return 'Device storage is full — remove an offline book to free space.';
    }
    if (name === 'AbortError') {
      return 'Download cancelled';
    }
  }
  if (err instanceof Error && err.message) return err.message;
  return 'Offline save failed';
}

class OfflineManager {
  supported = $state(isIndexedDBAvailable());
  ready = $state(false);
  private online = $state(typeof navigator === 'undefined' ? true : navigator.onLine);
  private serverReachable = $state(typeof navigator === 'undefined' ? true : navigator.onLine);
  private currentUserId = $state('default');
  savedBooks = $state<Record<string, OfflineBookSummary>>({});
  activeDownloads = $state<Record<string, DownloadProgress>>({});
  pendingSyncCount = $state(0);
  syncing = $state(false);
  storageStats = $state<StorageStats>({ usedOfflineBytes: 0, bookCount: 0 });

  private controllers = new Map<string, AbortController>();
  /** Resolves once a download has fully unwound (including after an abort). */
  private downloadSettled = new Map<string, Promise<void>>();
  /** Slugs being removed: an aborted download must not write its record back. */
  private removing = new Set<string>();
  private initPromise: Promise<void> | null = null;
  private userExplicitlySet = false;
  private userVerifiedOnline = false;
  private userVerifyPromise: Promise<boolean> | null = null;
  private userSwitchChain: Promise<void> = Promise.resolve();
  private flushPromise: Promise<{ syncedProgress: number; syncedAnnotations: number }> | null = null;
  private flushScopeSlug: string | undefined = undefined;
  private rerunFlushAll = false;

  get isOffline(): boolean {
    return !this.online || !this.serverReachable;
  }

  get savedCount(): number {
    return Object.keys(this.savedBooks).length;
  }

  get isDetached(): boolean {
    return isOfflineDbDetached();
  }

  hasSavedUserHint(): boolean {
    const hint = readLastUserHint();
    return Boolean(hint && hint !== 'default');
  }

  async init(): Promise<void> {
    if (this.initPromise) return this.initPromise;
    this.initPromise = this._init();
    return this.initPromise;
  }

  private async _init(): Promise<void> {
    this.supported = isIndexedDBAvailable();
    if (!this.supported) {
      this.ready = true;
      return;
    }
    try {
      if (!this.userExplicitlySet) {
        const hint = readLastUserHint();
        if (hint && hint !== this.currentUserId) {
          this.currentUserId = hint;
          await setOfflineDbUser(hint);
        }
      }
      // If a logout/401/invite flow detached offline storage before init completed, wait
      // until setCurrentUser() attaches a verified user instead of treating the lock as
      // unsupported IndexedDB.
      if (isOfflineDbDetached()) {
        return;
      }
      await this.reloadIndex();
      await this.refreshPendingCount();
      await this.refreshStorageStats();
    } catch {
      if (!isOfflineDbDetached()) {
        // IndexedDB unavailable (e.g. private browsing restrictions)
        this.supported = false;
      }
    } finally {
      this.ready = true;
    }
  }

  setOnline(isOnline: boolean) {
    this.online = isOnline;
    if (!isOnline) {
      this.serverReachable = false;
    }
  }

  setServerReachable(reachable: boolean) {
    this.serverReachable = reachable;
    if (reachable) {
      this.online = true;
    }
  }

  async verifyCurrentUser(opts?: { force?: boolean }): Promise<boolean> {
    if (!this.supported) return false;
    if (!opts?.force && this.userVerifiedOnline) {
      return true;
    }
    if (typeof navigator !== 'undefined' && !navigator.onLine) {
      return false;
    }
    if (this.userVerifyPromise) {
      return this.userVerifyPromise;
    }
    this.userVerifyPromise = (async () => {
      try {
        const meta = await api.meta();
        this.setServerReachable(true);
        await this.setCurrentUser(meta.current_user?.id || 'default');
        this.userVerifiedOnline = true;
        return true;
      } catch (e) {
        if (isAuthExpired(e)) {
          await this.detachSession();
        } else if (isNetworkError(e)) {
          this.setServerReachable(false);
        }
        return false;
      } finally {
        this.userVerifyPromise = null;
      }
    })();
    return this.userVerifyPromise;
  }

  async setCurrentUser(userId: string): Promise<void> {
    const norm = normalizeOfflineUserId(userId);
    const run = this.userSwitchChain.then(async () => {
      this.userExplicitlySet = true;
      writeLastUserHint(norm);
      if (!isOfflineDbDetached() && this.currentUserId === norm && getOfflineDbUser() === norm) {
        return;
      }
      // Cancel all in-flight downloads from the previous user and wait for them to unwind
      // BEFORE switching IndexedDB to the new user's isolated partition.
      const pendingSettled = Array.from(this.downloadSettled.values());
      for (const slug of Array.from(this.controllers.keys())) {
        this.cancelDownload(slug);
      }
      if (pendingSettled.length > 0) {
        await Promise.allSettled(pendingSettled);
      }
      this.currentUserId = norm;
      this.savedBooks = {};
      this.activeDownloads = {};
      this.pendingSyncCount = 0;
      this.storageStats = { usedOfflineBytes: 0, bookCount: 0 };
      await setOfflineDbUser(norm);
      if (this.supported) {
        try {
          await this.reloadIndex();
          await this.refreshPendingCount();
          await this.refreshStorageStats();
        } catch (e) {
          logIdbError('setCurrentUser reload', e);
        }
      }
    });
    this.userSwitchChain = run.catch(() => {});
    return run;
  }

  private async reloadIndex(): Promise<void> {
    if (!this.supported) return;
    const rows = await idbListBooks();
    const map: Record<string, OfflineBookSummary> = {};
    let totalBytes = 0;
    for (const r of rows) {
      // If a previous session crashed mid-download, downgrade 'downloading' to 'partial'
      if (r.status === 'downloading' && !this.controllers.has(r.slug)) {
        const epubReady = r.has_epub || r.detail.summary.has_epub === false;
        r.status = epubReady && Object.keys(r.audio_files || {}).length >= r.expected_audio_count ? 'complete' : 'partial';
        await idbPutBook(r).catch((e) => logIdbError('downgrade downloading book', e));
      }
      map[r.slug] = toSummary(r);
      totalBytes += r.total_bytes || 0;
    }
    this.savedBooks = map;
    this.storageStats = {
      ...this.storageStats,
      usedOfflineBytes: totalBytes,
      bookCount: rows.length,
    };
  }

  async refreshStorageStats(): Promise<void> {
    if (!this.supported) return;
    let totalBytes = 0;
    const list = Object.values(this.savedBooks);
    for (const b of list) totalBytes += b.total_bytes || 0;

    let quotaBytes: number | undefined;
    let usageBytes: number | undefined;
    let persisted: boolean | undefined;
    try {
      if (navigator.storage?.estimate) {
        const est = await navigator.storage.estimate();
        quotaBytes = est.quota;
        usageBytes = est.usage;
      }
      if (navigator.storage?.persisted) {
        persisted = await navigator.storage.persisted();
      }
    } catch {}

    this.storageStats = {
      usedOfflineBytes: totalBytes,
      bookCount: list.length,
      quotaBytes,
      usageBytes,
      persisted,
    };
  }

  async refreshPendingCount(): Promise<void> {
    if (!this.supported) {
      this.pendingSyncCount = 0;
      return;
    }
    try {
      const ops = await idbListSyncOps();
      const mine = ops.filter((op) => normalizeOfflineUserId(op.user_id) === this.currentUserId);
      this.pendingSyncCount = mine.length;
    } catch {
      this.pendingSyncCount = 0;
    }
  }

  async cacheServerMeta(meta: ServerMeta): Promise<void> {
    if (!this.supported) return;
    await this.setCurrentUser(meta.current_user?.id || 'default');
    this.userVerifiedOnline = true;
    try {
      await idbPutMetaCache('server_meta', meta);
    } catch (e) {
      logIdbError('cacheServerMeta', e);
    }
  }

  async getCachedServerMeta(): Promise<ServerMeta | null> {
    if (!this.supported) return null;
    try {
      return await idbGetMetaCache<ServerMeta>('server_meta');
    } catch (e) {
      logIdbError('getCachedServerMeta', e);
      return null;
    }
  }

  async listOfflineBooksAsSummaries(): Promise<BookSummary[]> {
    if (!this.supported || isOfflineDbDetached()) return [];
    let recs: OfflineBookRecord[];
    try {
      recs = await idbListBooks();
    } catch (e) {
      logIdbError('listOfflineBooksAsSummaries', e);
      return [];
    }
    const out: BookSummary[] = recs.map((r) => {
      const summary: BookSummary = { ...r.detail.summary };
      if (r.detail.progress) {
        summary.progress = makeProgressSummary(
          r.detail,
          r.detail.progress.chapter_file,
          r.detail.progress.sentence_id,
          r.detail.progress.position_ms,
          r.detail.progress.updated_at,
          r.detail.progress.finished_at
        );
      }
      return summary;
    });
    out.sort((a, b) => {
      const ap = a.progress?.updated_at || '';
      const bp = b.progress?.updated_at || '';
      if (ap && bp) return bp.localeCompare(ap);
      if (ap) return -1;
      if (bp) return 1;
      return a.title.localeCompare(b.title);
    });
    return out;
  }

  needsUpdate(summary: BookSummary | null | undefined): boolean {
    if (!summary) return false;
    const saved = this.savedBooks[summary.slug];
    if (!saved) return false;
    if (this.activeDownloads[summary.slug]) return false;
    if (saved.status === 'partial') return true;
    if (summary.rendered_chapters !== saved.rendered_chapters_at_save) return true;
    if (summary.total_duration_ms !== saved.total_duration_ms_at_save) return true;
    if (summary.voice !== saved.voice_at_save) return true;
    if (summary.lang !== saved.lang_at_save) return true;
    if (Math.abs((summary.speed || 1) - (saved.speed_at_save || 1)) > 0.005) return true;
    return false;
  }

  async getBookRecord(slug: string): Promise<OfflineBookRecord | null> {
    if (!this.supported) return null;
    try {
      return await idbGetBook(slug);
    } catch {
      return null;
    }
  }

  async getEpubFile(slug: string): Promise<File | null> {
    if (!this.supported) return null;
    try {
      const blob = await idbGetBlob(epubBlobKey(slug));
      if (!blob) return null;
      return new File([blob], `${slug}.epub`, { type: 'application/epub+zip' });
    } catch {
      return null;
    }
  }

  async getAudioBlob(slug: string, fname: string): Promise<Blob | null> {
    if (!this.supported || !fname) return null;
    try {
      return await idbGetBlob(audioBlobKey(slug, fname));
    } catch {
      return null;
    }
  }

  async getCoverBlob(slug: string): Promise<Blob | null> {
    if (!this.supported) return null;
    try {
      return await idbGetBlob(coverBlobKey(slug));
    } catch {
      return null;
    }
  }

  private setDownloadProgress(slug: string, p: DownloadProgress | null) {
    if (!p) {
      const next = { ...this.activeDownloads };
      delete next[slug];
      this.activeDownloads = next;
    } else {
      this.activeDownloads = { ...this.activeDownloads, [slug]: p };
    }
  }

  private updateSavedEntry(rec: OfflineBookRecord) {
    this.savedBooks = { ...this.savedBooks, [rec.slug]: toSummary(rec) };
  }

  private async storeAudioBlob(slug: string, fname: string, res: Response): Promise<OfflineAudioEntry> {
    const ctype = guessAudioMime(fname, res.headers.get('content-type'));
    const { blob: ablob } = await responseToTypedBlob(res, ctype);
    await idbPutBlob({
      key: audioBlobKey(slug, fname),
      slug,
      kind: 'audio',
      blob: ablob,
      bytes: ablob.size,
      content_type: ctype,
    });
    return {
      fname,
      bytes: ablob.size,
      content_type: ctype,
      last_modified: res.headers.get('last-modified') || undefined,
      downloaded_at: new Date().toISOString(),
    };
  }

  private handleOnlineWriteError(e: unknown, rethrowNonAuth: boolean): boolean {
    if (isNetworkError(e)) {
      this.setServerReachable(false);
      return true;
    }
    if (isAuthExpired(e)) {
      // Signed out: fall through and queue it, same as an offline write.
      return true;
    }
    if (rethrowNonAuth) throw e;
    return false;
  }

  private async clearCachedProgress(slug: string): Promise<void> {
    if (!this.supported || !this.savedBooks[slug]) return;
    try {
      await idbUpdateBook(slug, (rec) =>
        rec && {
          ...rec,
          detail: {
            ...rec.detail,
            summary: { ...rec.detail.summary, progress: null },
            progress: null,
          },
        }
      );
    } catch (e) {
      logIdbError('clearCachedProgress', e);
    }
  }

  cancelDownload(slug: string) {
    const ctrl = this.controllers.get(slug);
    if (ctrl) {
      ctrl.abort();
      this.controllers.delete(slug);
    }
  }

  async saveBookOffline(
    slug: string,
    opts?: { forceRefresh?: boolean }
  ): Promise<OfflineBookRecord | null> {
    await this.init();
    if (!this.supported) {
      throw new Error('Offline storage is not supported in this browser.');
    }
    if (this.controllers.has(slug)) {
      return null;
    }
    // A just-cancelled download for this book may still be unwinding; let it finish so its
    // cleanup can't clobber this run's state.
    await this.downloadSettled.get(slug);
    if (this.controllers.has(slug)) {
      return null;
    }
    if (!navigator.onLine) {
      throw new Error('Connect to your server to save this book offline.');
    }

    // Best-effort request persistent storage so iOS/Chrome avoids evicting downloaded books
    try {
      navigator.storage?.persist?.().catch(() => {});
    } catch {}

    const ownerUserId = this.currentUserId;
    const ctrl = new AbortController();
    this.controllers.set(slug, ctrl);
    const { signal } = ctrl;
    let settle!: () => void;
    this.downloadSettled.set(slug, new Promise<void>((resolve) => (settle = resolve)));

    let record: OfflineBookRecord | null = null;
    // The reader keeps writing progress and notes to this book's row while we download, so
    // every checkpoint merges onto the stored row instead of writing back our
    // start-of-download snapshot.
    let checkpointed = false;
    const checkpoint = async () => {
      const rec = record;
      if (!rec || this.currentUserId !== ownerUserId) return;
      await idbUpdateBook(slug, (cur) => {
        if (cur && normalizeOfflineUserId(cur.user_id) === ownerUserId) {
          if (checkpointed) {
            rec.annotations = cur.annotations;
          } else {
            // First write replaces the cached list with the server's, but keeps notes
            // created offline that have not synced yet.
            const known = new Set(rec.annotations.map((a) => a.id));
            const unsynced = (cur.annotations || []).filter((a) => a.id.startsWith('local-') && !known.has(a.id));
            rec.annotations = [...unsynced, ...rec.annotations];
          }
          rec.detail = { ...rec.detail, progress: newerProgress(cur.detail.progress, rec.detail.progress) };
        }
        return rec;
      });
      checkpointed = true;
      if (this.currentUserId === ownerUserId) {
        this.updateSavedEntry(rec);
      }
    };
    try {
      this.setDownloadProgress(slug, {
        slug,
        phase: 'metadata',
        completedChapters: 0,
        totalChapters: 0,
        bytesDownloaded: 0,
        currentLabel: 'Fetching book metadata…',
      });

      const existing = await idbGetBook(slug);
      const [detail, annsRes] = await Promise.all([api.getBook(slug), api.listAnnotations(slug)]);
      if (signal.aborted) throw new DOMException('Aborted', 'AbortError');

      if (detail.summary.is_legacy) {
        throw new Error('Single-file M4B audiobooks can’t be saved here — download the M4B file from the book page instead.');
      }

      let alignment: AlignmentFile | null = null;
      try {
        alignment = await api.getAlignment(slug);
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) {
          alignment = null;
        } else {
          throw e;
        }
      }
      if (signal.aborted) throw new DOMException('Aborted', 'AbortError');

      const voiceChanged =
        Boolean(existing) &&
        (existing!.voice_at_save !== detail.summary.voice ||
          existing!.lang_at_save !== detail.summary.lang ||
          Math.abs((existing!.speed_at_save || 1) - (detail.summary.speed || 1)) > 0.005);
      const forceAudioCheck = Boolean(opts?.forceRefresh || voiceChanged || existing?.status === 'complete');

      const uniqueAudioItems = collectUniqueAudioFiles(alignment);
      const now = new Date().toISOString();

      // Unsynced local progress newer than the server's is preserved by checkpoint().
      record = {
        slug,
        user_id: this.currentUserId,
        detail,
        alignment,
        annotations: annsRes.annotations || [],
        has_epub: Boolean(existing?.has_epub),
        epub_bytes: existing?.epub_bytes || 0,
        has_cover: Boolean(existing?.has_cover),
        cover_bytes: existing?.cover_bytes || 0,
        audio_files: voiceChanged ? {} : { ...(existing?.audio_files || {}) },
        total_bytes: 0,
        status: 'downloading',
        expected_audio_count: uniqueAudioItems.length,
        saved_at: existing?.saved_at || now,
        updated_at: now,
        rendered_chapters_at_save: detail.summary.rendered_chapters,
        total_duration_ms_at_save: detail.summary.total_duration_ms,
        voice_at_save: detail.summary.voice,
        lang_at_save: detail.summary.lang,
        speed_at_save: detail.summary.speed,
      };
      record.total_bytes = computeTotalBytes(record);
      await checkpoint();

      if (detail.summary.cover_path && (!record.has_cover || opts?.forceRefresh)) {
        try {
          const cres = await fetch(bookCoverUrl(slug), { signal });
          if (cres.ok) {
            const { blob: cblob, contentType: ctype } = await responseToTypedBlob(cres, 'image/jpeg', {
              expectImage: true,
            });
            await idbPutBlob({
              key: coverBlobKey(slug),
              slug,
              kind: 'cover',
              blob: cblob,
              bytes: cblob.size,
              content_type: ctype,
            });
            record.has_cover = true;
            record.cover_bytes = cblob.size;
            record.total_bytes = computeTotalBytes(record);
          }
        } catch (e) {
          if (signal.aborted) throw e;
        }
      }

      if (detail.summary.has_epub !== false && (!record.has_epub || opts?.forceRefresh)) {
        if (detail.summary.epub_extracted === false) {
          throw new Error('Open or prepare this external EPUB once before saving it offline.');
        }
        this.setDownloadProgress(slug, {
          slug,
          phase: 'epub',
          completedChapters: 0,
          totalChapters: uniqueAudioItems.length,
          bytesDownloaded: record.total_bytes,
          currentLabel: 'Saving segmented EPUB…',
        });
        const eres = await fetch(`/api/books/${encodeURIComponent(slug)}/segmented.epub`, { signal });
        if (!eres.ok) {
          throw new Error(`Could not download segmented EPUB (HTTP ${eres.status})`);
        }
        const { blob: eblob } = await responseToTypedBlob(eres, 'application/epub+zip');
        await idbPutBlob({
          key: epubBlobKey(slug),
          slug,
          kind: 'epub',
          blob: eblob,
          bytes: eblob.size,
          content_type: 'application/epub+zip',
        });
        record.has_epub = true;
        record.epub_bytes = eblob.size;
        record.total_bytes = computeTotalBytes(record);
        await checkpoint();
      }

      const keepFnames = new Set(uniqueAudioItems.map((it) => it.fname));
      const priorAudioFnames = new Set([
        ...Object.keys(existing?.audio_files || {}),
        ...Object.keys(record.audio_files),
      ]);
      for (const oldFname of priorAudioFnames) {
        if (voiceChanged || !keepFnames.has(oldFname)) {
          await idbDeleteBlob(audioBlobKey(slug, oldFname)).catch(() => {});
          delete record.audio_files[oldFname];
        }
      }

      // Download unique audio tracks sequentially so iOS WKWebView peak memory stays low
      // and single-file .m4b audiobooks are fetched once instead of once per chapter.
      let completed = 0;
      const total = uniqueAudioItems.length;

      const updateAudioProgress = (label: string) => {
        if (!record) return;
        this.setDownloadProgress(slug, {
          slug,
          phase: 'audio',
          completedChapters: completed,
          totalChapters: total,
          bytesDownloaded: record.total_bytes,
          currentLabel: label,
        });
      };

      updateAudioProgress(total > 0 ? `Downloading audio (0/${total})…` : 'Finalizing…');

      const existingUniqueDur = new Map(
        collectUniqueAudioFiles(existing?.alignment).map((it) => [it.fname, it.duration_ms])
      );

      for (let idx = 0; idx < total; idx++) {
        if (signal.aborted) throw new DOMException('Aborted', 'AbortError');
        const item = uniqueAudioItems[idx];
        const fname = item.fname;
        const prev = record.audio_files[fname];
        const prevDur = existingUniqueDur.get(fname);
        const sameDuration = prevDur !== undefined && prevDur === item.duration_ms;

        if (prev && !forceAudioCheck && sameDuration) {
          const exists = await idbHasBlob(audioBlobKey(slug, fname));
          if (exists) {
            completed++;
            updateAudioProgress(`Verified ${item.label} (${completed}/${total})`);
            continue;
          }
        }

        const headers: Record<string, string> = {};
        if (prev?.last_modified && !opts?.forceRefresh && !voiceChanged) {
          headers['If-Modified-Since'] = prev.last_modified;
        }

        const audioURL = buildAudioStreamUrl(slug, fname, undefined, item.compatAAC);
        updateAudioProgress(`Downloading ${item.label} (${completed}/${total})…`);
        let bodyRes = await fetch(audioURL, { signal, headers, cache: 'no-store' });

        if (bodyRes.status === 304 && prev) {
          if (await idbHasBlob(audioBlobKey(slug, fname))) {
            completed++;
            updateAudioProgress(`Up to date: ${item.label} (${completed}/${total})`);
            continue;
          }
          bodyRes = await fetch(audioURL, { signal, cache: 'no-store' });
        }

        if (!bodyRes.ok) {
          throw new Error(`Audio download failed for ${item.label} (HTTP ${bodyRes.status})`);
        }
        record.audio_files[fname] = await this.storeAudioBlob(slug, fname, bodyRes);

        record.total_bytes = computeTotalBytes(record);
        record.updated_at = new Date().toISOString();
        await checkpoint();
        completed++;
        updateAudioProgress(`Saved ${item.label} (${completed}/${total})`);
      }

      record.status = 'complete';
      record.updated_at = new Date().toISOString();
      record.total_bytes = computeTotalBytes(record);
      await checkpoint();
      await this.refreshStorageStats();
      return record;
    } catch (e: any) {
      // When the book is being removed or the signed-in user switched mid-download, never write
      // or delete inside the active IndexedDB partition.
      if (record && !this.removing.has(slug) && this.currentUserId === ownerUserId) {
        const hasAny = record.has_epub || Object.keys(record.audio_files).length > 0;
        if (hasAny) {
          record.status = 'partial';
          record.total_bytes = computeTotalBytes(record);
          record.updated_at = new Date().toISOString();
          await checkpoint().catch((err) => logIdbError('saveBookOffline partial checkpoint', err));
        } else {
          await idbDeleteBookAndBlobs(slug).catch((err) => logIdbError('saveBookOffline cleanup', err));
          await this.reloadIndex().catch((err) => logIdbError('saveBookOffline reloadIndex', err));
        }
        await this.refreshStorageStats().catch((err) => logIdbError('saveBookOffline refreshStorageStats', err));
      }
      if (e?.name === 'AbortError' || signal.aborted) {
        return null;
      }
      throw new Error(friendlyStorageError(e));
    } finally {
      if (this.controllers.get(slug) === ctrl) this.controllers.delete(slug);
      this.setDownloadProgress(slug, null);
      this.downloadSettled.delete(slug);
      settle();
    }
  }

  async refreshOfflineChapter(slug: string, chapterIndex: number): Promise<boolean> {
    if (!this.supported || !this.savedBooks[slug]) return false;
    const ownerUserId = this.currentUserId;
    try {
      const rec = await idbGetBook(slug);
      if (!rec || this.currentUserId !== ownerUserId) return false;
      const [detail, alignment] = await Promise.all([api.getBook(slug), api.getAlignment(slug)]);
      if (this.currentUserId !== ownerUserId) return false;
      const alignCh = alignment.chapters.find((c) => c.index === chapterIndex);
      if (!alignCh?.audio) return false;
      const fname = alignCh.audio.split('/').pop() || '';
      if (!fname) return false;

      const uniqueAudio = collectUniqueAudioFiles(alignment);
      const audioItem = uniqueAudio.find((it) => it.fname === fname);
      const res = await fetch(buildAudioStreamUrl(slug, fname, Date.now(), audioItem?.compatAAC ?? false), {
        cache: 'no-store',
      });
      if (!res.ok || this.currentUserId !== ownerUserId) return false;

      // Apply onto the row as stored now, not the copy read before the fetch above: the
      // reader may have saved progress or notes in the meantime.
      const entry = await this.storeAudioBlob(slug, fname, res);
      if (this.currentUserId !== ownerUserId) return false;
      const saved = await idbUpdateBook(slug, (cur) => {
        if (!cur || normalizeOfflineUserId(cur.user_id) !== ownerUserId) return null;
        const next: OfflineBookRecord = {
          ...cur,
          detail: { ...detail, progress: newerProgress(cur.detail.progress, detail.progress) },
          alignment,
          audio_files: { ...cur.audio_files, [fname]: entry },
          expected_audio_count: uniqueAudio.length,
          rendered_chapters_at_save: detail.summary.rendered_chapters,
          total_duration_ms_at_save: detail.summary.total_duration_ms,
          voice_at_save: detail.summary.voice,
          lang_at_save: detail.summary.lang,
          speed_at_save: detail.summary.speed,
          updated_at: new Date().toISOString(),
        };
        // A download in flight owns the status; otherwise derive it from what we hold.
        if (!this.controllers.has(slug)) {
          const epubReady = next.has_epub || next.detail.summary.has_epub === false;
          next.status =
            epubReady && Object.keys(next.audio_files).length >= next.expected_audio_count ? 'complete' : 'partial';
        }
        next.total_bytes = computeTotalBytes(next);
        return next;
      });
      if (!saved || this.currentUserId !== ownerUserId) return false;
      this.updateSavedEntry(saved);
      await this.refreshStorageStats();
      return true;
    } catch {
      return false;
    }
  }

  async syncCachedBookMetadata(
    slug: string,
    detail: BookDetail,
    alignment: AlignmentFile | null,
    annotations: AnnotationRow[]
  ): Promise<void> {
    if (!this.supported || !this.savedBooks[slug]) return;
    try {
      const ops = await idbListSyncOps().catch(() => [] as SyncOp[]);
      const hasPendingProgress = ops.some(
        (op) => op.slug === slug && (op.kind === 'progress' || op.kind === 'progress_reset')
      );
      const saved = await idbUpdateBook(slug, (cur) => {
        if (!cur) return null;
        const known = new Set(annotations.map((a) => a.id));
        const unsynced = (cur.annotations || []).filter((a) => a.id.startsWith('local-') && !known.has(a.id));
        const next: OfflineBookRecord = {
          ...cur,
          detail: {
            ...detail,
            progress: hasPendingProgress
              ? newerProgress(cur.detail.progress, detail.progress)
              : detail.progress ?? null,
          },
          annotations: [...unsynced, ...annotations],
          updated_at: new Date().toISOString(),
        };
        if (alignment) {
          next.alignment = alignment;
          next.expected_audio_count = collectUniqueAudioFiles(alignment).length;
        }
        return next;
      });
      if (saved) this.updateSavedEntry(saved);
    } catch (e) {
      logIdbError('syncCachedBookMetadata', e);
    }
  }

  clearLastUserHint() {
    clearLastUserHintStorage();
  }

  /**
   * Lock offline storage when a session expires (401) on a shared device: clears the
   * user hint and in-memory offline summaries, cancels in-flight downloads, and detaches
   * the IndexedDB handle without erasing the previous user's persisted offline data.
   */
  async detachSession(): Promise<void> {
    markOfflineDbDetached();
    clearLastUserHintStorage();
    this.userVerifiedOnline = false;
    this.userVerifyPromise = null;
    this.userExplicitlySet = false;
    this.savedBooks = {};
    this.activeDownloads = {};
    this.pendingSyncCount = 0;
    this.storageStats = { usedOfflineBytes: 0, bookCount: 0 };
    const run = this.userSwitchChain.then(async () => {
      const pendingSettled = Array.from(this.downloadSettled.values());
      for (const slug of Array.from(this.controllers.keys())) {
        this.cancelDownload(slug);
      }
      if (pendingSettled.length > 0) {
        await Promise.allSettled(pendingSettled);
      }
      this.savedBooks = {};
      this.activeDownloads = {};
      this.pendingSyncCount = 0;
      this.storageStats = { usedOfflineBytes: 0, bookCount: 0 };
      await detachOfflineDbSession();
    });
    this.userSwitchChain = run.catch(() => {});
    return run;
  }

  async clearAllOfflineData(): Promise<void> {
    const pendingSettled = Array.from(this.downloadSettled.values());
    for (const slug of Array.from(this.controllers.keys())) {
      this.cancelDownload(slug);
    }
    if (pendingSettled.length > 0) {
      await Promise.allSettled(pendingSettled);
    }
    if (this.supported) {
      await idbClearCurrentUserDatabase();
    }
    clearLastUserHintStorage();
    this.savedBooks = {};
    this.activeDownloads = {};
    this.pendingSyncCount = 0;
    await this.refreshStorageStats();
  }

  async removeBookOffline(slug: string): Promise<void> {
    this.removing.add(slug);
    try {
      this.cancelDownload(slug);
      // Wait for an aborted download to unwind: its in-flight blob and record writes would
      // otherwise land after the delete and leave orphaned audio or a resurrected book.
      await this.downloadSettled.get(slug);
      if (!this.supported) return;
      await idbDeleteBookAndBlobs(slug);
      const next = { ...this.savedBooks };
      delete next[slug];
      this.savedBooks = next;
      await this.refreshStorageStats();
    } finally {
      this.removing.delete(slug);
    }
  }

  async updateCachedProgress(slug: string, p: ProgressRow): Promise<void> {
    if (!this.supported || !this.savedBooks[slug]) return;
    try {
      await idbUpdateBook(slug, (rec) =>
        rec && {
          ...rec,
          detail: {
            ...rec.detail,
            progress: newerProgress(rec.detail.progress, p),
          },
        }
      );
    } catch (e) {
      logIdbError('updateCachedProgress', e);
    }
  }

  async saveProgress(
    slug: string,
    p: {
      chapter_file: string;
      sentence_id: string;
      position_ms: number;
      finished?: boolean;
      finished_at?: string;
      mode?: 'reading' | 'listening';
    }
  ): Promise<ProgressRow | null> {
    const now = new Date().toISOString();
    const userId = this.currentUserId || 'default';
    const finishedAt = p.finished ? p.finished_at || now : '';

    if (this.supported && this.savedBooks[slug]) {
      try {
        await idbUpdateBook(slug, (rec) =>
          rec && {
            ...rec,
            detail: {
              ...rec.detail,
              progress: {
                book_slug: slug,
                chapter_file: p.chapter_file,
                sentence_id: p.sentence_id,
                position_ms: p.position_ms,
                finished_at: finishedAt || undefined,
                updated_at: now,
              },
            },
          }
        );
      } catch (e) {
        logIdbError('saveProgress cache write', e);
      }
    }

    const opId = `progress:${userId}:${slug}`;
    if (!this.isOffline) {
      try {
        const res = await api.putProgress(slug, {
          ...p,
          finished: Boolean(finishedAt),
          finished_at: finishedAt || undefined,
        });
        this.setServerReachable(true);
        if (res.progress) {
          await this.updateCachedProgress(slug, res.progress);
        }
        if (this.supported) {
          await idbDeleteSyncOp(opId).catch(() => {});
          await this.refreshPendingCount();
        }
        return res.progress || null;
      } catch (e) {
        if (!this.handleOnlineWriteError(e, false)) return null;
      }
    }

    if (this.supported) {
      const op: SyncOp = {
        id: opId,
        kind: 'progress',
        user_id: userId,
        slug,
        chapter_file: p.chapter_file,
        sentence_id: p.sentence_id,
        position_ms: p.position_ms,
        finished: Boolean(finishedAt),
        finished_at: finishedAt || undefined,
        updated_at: now,
        created_at: now,
      };
      await idbPutSyncOp(op).catch((e) => logIdbError('queue progress sync op', e));
      await this.refreshPendingCount();
    }
    return null;
  }

  async markFinished(slug: string, detail: BookDetail): Promise<{ progress: ProgressRow; offlineQueued: boolean }> {
    const now = new Date().toISOString();
    const lastCh = detail.chapters[detail.chapters.length - 1];
    const chFile = lastCh?.file || detail.progress?.chapter_file || '';
    const posMS = lastCh?.duration_ms || detail.progress?.position_ms || 0;
    const saved = await this.saveProgress(slug, {
      chapter_file: chFile,
      sentence_id: '',
      position_ms: posMS,
      finished: true,
      finished_at: now,
    });
    if (saved) {
      return { progress: saved, offlineQueued: false };
    }
    return {
      progress: {
        book_slug: slug,
        chapter_file: chFile,
        sentence_id: '',
        position_ms: posMS,
        percentage: 1,
        finished_at: now,
        updated_at: now,
      },
      offlineQueued: true,
    };
  }

  async clearProgress(slug: string): Promise<{ offlineQueued: boolean }> {
    const now = new Date().toISOString();
    const userId = this.currentUserId || 'default';
    const opId = `progress:${userId}:${slug}`;

    await this.clearCachedProgress(slug);

    if (!this.isOffline) {
      try {
        await api.deleteProgress(slug);
        this.setServerReachable(true);
        if (this.supported) {
          await idbDeleteSyncOp(opId).catch(() => {});
          await this.refreshPendingCount();
        }
        return { offlineQueued: false };
      } catch (e) {
        this.handleOnlineWriteError(e, true);
      }
    }

    if (this.supported) {
      await idbPutSyncOp({
        id: opId,
        kind: 'progress_reset',
        user_id: userId,
        slug,
        created_at: now,
      }).catch((e) => logIdbError('queue progress_reset sync op', e));
      await this.refreshPendingCount();
    }
    return { offlineQueued: true };
  }

  async createAnnotation(
    slug: string,
    payload: {
      kind: 'highlight' | 'bookmark' | 'pronunciation_flag';
      chapter_file: string;
      sentence_id: string;
      quote_text: string;
      note?: string;
      color?: string;
    }
  ): Promise<{ row: AnnotationRow; offlineQueued: boolean }> {
    const userId = this.currentUserId || 'default';
    if (!this.isOffline) {
      try {
        const row = await api.createAnnotation(slug, payload);
        this.setServerReachable(true);
        await this.updateCachedAnnotations(slug, (prev) => [row, ...prev.filter((a) => a.id !== row.id)]);
        return { row, offlineQueued: false };
      } catch (e) {
        this.handleOnlineWriteError(e, true);
      }
    }

    if (!this.supported) {
      throw new Error('Offline storage unavailable');
    }
    const now = new Date().toISOString();
    const localId = makeClientId('local');
    const row: AnnotationRow = {
      id: localId,
      user_id: userId,
      book_slug: slug,
      kind: payload.kind,
      chapter_file: payload.chapter_file,
      sentence_id: payload.sentence_id,
      quote_text: payload.quote_text,
      note: payload.note || '',
      color: payload.color || (payload.kind === 'highlight' ? 'amber' : 'blue'),
      resolved: false,
      created_at: now,
      updated_at: now,
    };
    await this.updateCachedAnnotations(slug, (prev) => [row, ...prev]);
    await idbPutSyncOp({
      id: `ann-create:${localId}`,
      kind: 'annotation_create',
      user_id: userId,
      slug,
      local_id: localId,
      payload,
      created_at: now,
    });
    await this.refreshPendingCount();
    return { row, offlineQueued: true };
  }

  async updateAnnotation(
    slug: string,
    id: string,
    patch: { note?: string; color?: string; resolved?: boolean }
  ): Promise<{ offlineQueued: boolean }> {
    const userId = this.currentUserId || 'default';
    if (!this.isOffline && !id.startsWith('local-')) {
      try {
        const updated = await api.updateAnnotation(slug, id, patch);
        this.setServerReachable(true);
        await this.updateCachedAnnotations(slug, (prev) =>
          prev.map((a) => (a.id === id ? updated : a))
        );
        return { offlineQueued: false };
      } catch (e) {
        this.handleOnlineWriteError(e, true);
      }
    }

    if (!this.supported) {
      throw new Error('Offline storage unavailable');
    }
    const now = new Date().toISOString();
    await this.updateCachedAnnotations(slug, (prev) =>
      prev.map((a) =>
        a.id === id
          ? {
              ...a,
              note: patch.note !== undefined ? patch.note : a.note,
              color: patch.color !== undefined ? patch.color : a.color,
              resolved: patch.resolved !== undefined ? patch.resolved : a.resolved,
              updated_at: now,
            }
          : a
      )
    );

    if (id.startsWith('local-')) {
      // Patch the queued create payload atomically in place
      await idbUpdateSyncOp(`ann-create:${id}`, (cur) => {
        if (!cur || cur.kind !== 'annotation_create') return cur;
        return {
          ...cur,
          payload: {
            ...cur.payload,
            ...(patch.note !== undefined ? { note: patch.note } : {}),
            ...(patch.color !== undefined ? { color: patch.color } : {}),
          },
          created_at: now,
        };
      });
    } else {
      // Merge onto any existing queued update so editing `note` then `color` keeps both
      await idbUpdateSyncOp(`ann-update:${id}`, (cur) => {
        const mergedPatch =
          cur && cur.kind === 'annotation_update' ? { ...cur.patch, ...patch } : { ...patch };
        return {
          id: `ann-update:${id}`,
          kind: 'annotation_update',
          user_id: userId,
          slug,
          annotation_id: id,
          patch: mergedPatch,
          created_at: now,
        };
      });
    }
    await this.refreshPendingCount();
    return { offlineQueued: true };
  }

  async deleteAnnotation(slug: string, id: string): Promise<{ offlineQueued: boolean }> {
    const userId = this.currentUserId || 'default';
    if (!this.isOffline && !id.startsWith('local-')) {
      try {
        await api.deleteAnnotation(slug, id);
        this.setServerReachable(true);
        await this.updateCachedAnnotations(slug, (prev) => prev.filter((a) => a.id !== id));
        return { offlineQueued: false };
      } catch (e) {
        this.handleOnlineWriteError(e, true);
      }
    }

    if (!this.supported) {
      throw new Error('Offline storage unavailable');
    }
    await this.updateCachedAnnotations(slug, (prev) => prev.filter((a) => a.id !== id));
    if (id.startsWith('local-')) {
      await idbDeleteSyncOp(`ann-create:${id}`).catch(() => {});
    } else {
      await idbDeleteSyncOp(`ann-update:${id}`).catch(() => {});
      await idbPutSyncOp({
        id: `ann-delete:${id}`,
        kind: 'annotation_delete',
        user_id: userId,
        slug,
        annotation_id: id,
        created_at: new Date().toISOString(),
      });
    }
    await this.refreshPendingCount();
    return { offlineQueued: true };
  }

  private async updateCachedAnnotations(
    slug: string,
    fn: (prev: AnnotationRow[]) => AnnotationRow[]
  ): Promise<void> {
    if (!this.supported) return;
    try {
      await idbUpdateBook(slug, (rec) => rec && { ...rec, annotations: fn(rec.annotations || []) });
    } catch (e) {
      logIdbError('updateCachedAnnotations', e);
    }
  }

  async flushSyncQueue(opts?: { slug?: string; verifyUser?: boolean }): Promise<{
    syncedProgress: number;
    syncedAnnotations: number;
  }> {
    if (!this.supported || !navigator.onLine) {
      return { syncedProgress: 0, syncedAnnotations: 0 };
    }
    const verified = await this.verifyCurrentUser({ force: opts?.verifyUser });
    if (!verified) {
      return { syncedProgress: 0, syncedAnnotations: 0 };
    }
    if (this.flushPromise) {
      if (this.flushScopeSlug && (!opts?.slug || opts.slug !== this.flushScopeSlug)) {
        this.rerunFlushAll = true;
      }
      const first = await this.flushPromise;
      if (this.rerunFlushAll && !this.flushPromise) {
        this.rerunFlushAll = false;
        const second = await this.flushSyncQueue();
        return {
          syncedProgress: first.syncedProgress + second.syncedProgress,
          syncedAnnotations: first.syncedAnnotations + second.syncedAnnotations,
        };
      }
      return first;
    }
    this.flushScopeSlug = opts?.slug;
    this.flushPromise = this._flushSyncQueue(opts).finally(() => {
      this.flushPromise = null;
      this.flushScopeSlug = undefined;
    });
    return this.flushPromise;
  }

  private async _flushSyncQueue(opts?: { slug?: string }): Promise<{
    syncedProgress: number;
    syncedAnnotations: number;
  }> {
    this.syncing = true;
    const ownerUserId = this.currentUserId;
    let syncedProgress = 0;
    let syncedAnnotations = 0;
    try {
      const allOps = await idbListSyncOps();
      const ops = allOps.filter((op) => {
        if (opts?.slug && op.slug !== opts.slug) return false;
        return normalizeOfflineUserId(op.user_id) === ownerUserId;
      });
      if (ops.length === 0) return { syncedProgress: 0, syncedAnnotations: 0 };

      const idMap = new Map<string, string>();

      for (const op of ops) {
        if (this.currentUserId !== ownerUserId) break;
        try {
          if (op.kind === 'progress') {
            const res = await api.putProgress(op.slug, {
              chapter_file: op.chapter_file,
              sentence_id: op.sentence_id,
              position_ms: op.position_ms,
              finished: op.finished,
              finished_at: op.finished_at,
              updated_at: op.updated_at,
              only_if_newer: true,
            });
            this.setServerReachable(true);
            await idbDeleteSyncOpIfUnchanged(op.id, op.created_at);
            if (!res.skipped) syncedProgress++;
            if (res.progress) {
              await this.updateCachedProgress(op.slug, res.progress);
            }
          } else if (op.kind === 'progress_reset') {
            await api.deleteProgress(op.slug);
            this.setServerReachable(true);
            await idbDeleteSyncOpIfUnchanged(op.id, op.created_at);
            syncedProgress++;
            await this.clearCachedProgress(op.slug);
          } else if (op.kind === 'annotation_create') {
            const created = await api.createAnnotation(op.slug, op.payload);
            this.setServerReachable(true);
            idMap.set(op.local_id, created.id);
            await this.updateCachedAnnotations(op.slug, (prev) =>
              prev.map((a) => (a.id === op.local_id ? created : a))
            );
            await idbDeleteSyncOpIfUnchanged(op.id, op.created_at);
            syncedAnnotations++;
          } else if (op.kind === 'annotation_update') {
            const targetId = idMap.get(op.annotation_id) || op.annotation_id;
            const updated = await api.updateAnnotation(op.slug, targetId, op.patch);
            this.setServerReachable(true);
            await this.updateCachedAnnotations(op.slug, (prev) =>
              prev.map((a) => (a.id === targetId ? updated : a))
            );
            await idbDeleteSyncOpIfUnchanged(op.id, op.created_at);
            syncedAnnotations++;
          } else if (op.kind === 'annotation_delete') {
            const targetId = idMap.get(op.annotation_id) || op.annotation_id;
            await api.deleteAnnotation(op.slug, targetId);
            this.setServerReachable(true);
            await idbDeleteSyncOpIfUnchanged(op.id, op.created_at);
            syncedAnnotations++;
          }
        } catch (e) {
          if (isNetworkError(e)) {
            this.setServerReachable(false);
            break;
          }
          if (isAuthExpired(e)) break;
          if (e instanceof ApiError && PERMANENT_SYNC_FAILURES.has(e.status)) {
            await idbDeleteSyncOpIfUnchanged(op.id, op.created_at).catch(() => {});
          }
        }
      }
      return { syncedProgress, syncedAnnotations };
    } finally {
      this.syncing = false;
      await this.refreshPendingCount().catch(() => {});
    }
  }
}

export const offline = new OfflineManager();
