import { onDestroy } from 'svelte';
import {
  api,
  bookCoverUrl,
  type AlignmentChapter,
  type AlignmentTrack,
  type BookSummary,
  type ProgressRow,
} from './api';
import { buildAudioStreamUrl, getChapterClips, needsCompatAAC } from './audioClips';
import { covers } from './covers.svelte';
import { offline } from './offline.svelte';
import { PLAY_BUSY_DELAY_MS, SKIP_BACK_SECONDS, SKIP_FORWARD_SECONDS } from './player';

const MAX_CACHED_AUDIO_BLOBS = 3;
const MEDIA_POS_SYNC_INTERVAL_MS = 5000;

export interface ResolvedTrackAudio {
  url: string;
  isOffline: boolean;
  trackFile: string;
}

export interface AudioTrackCacheOptions {
  getSlug: () => string;
  getAudioRev: () => number;
  getTrackMeta: (trackFile: string) => AlignmentTrack | undefined;
  /** Files that must not be evicted by LRU pruning (e.g. currently playing + adjacent chapter). */
  getProtectedFiles?: () => Iterable<string>;
  getCurrentLoadedSrc?: () => string;
  /** Called when an offline blob is discovered in IndexedDB for `trackFile`. */
  onLocalFileDiscovered?: (trackFile: string) => void;
  maxCachedBlobs?: number;
}

/**
 * Bounded LRU audio Blob URL cache + streaming URL resolver shared by EpubReader and PlayerScreen.
 * Prevents unbounded Blob URL memory growth on long multi-file audiobooks and handles Safari Ogg
 * `?compat=aac` and `audioRev` cache-busting uniformly.
 */
export function createAudioTrackCache(opts: AudioTrackCacheOptions) {
  const maxCached = opts.maxCachedBlobs ?? MAX_CACHED_AUDIO_BLOBS;
  const resolvedBlobUrls = new Map<string, string>();
  const pendingLoads = new Map<string, Promise<ResolvedTrackAudio | null>>();
  let blobEpoch = 0;
  let destroyed = false;

  function touchLru(fname: string) {
    const existing = resolvedBlobUrls.get(fname);
    if (!existing) return;
    resolvedBlobUrls.delete(fname);
    resolvedBlobUrls.set(fname, existing);
  }

  function prune(extraKeep?: Iterable<string>) {
    if (resolvedBlobUrls.size <= maxCached) return;
    const keep = new Set<string>(extraKeep);
    if (opts.getProtectedFiles) {
      for (const f of opts.getProtectedFiles()) {
        if (f) keep.add(f);
      }
    }
    const activeSrc = opts.getCurrentLoadedSrc?.() || '';
    for (const [fname, url] of resolvedBlobUrls) {
      if (resolvedBlobUrls.size <= maxCached) break;
      if (keep.has(fname) || (activeSrc && url === activeSrc)) continue;
      URL.revokeObjectURL(url);
      resolvedBlobUrls.delete(fname);
    }
  }

  async function resolveTrack(trackFile: string): Promise<ResolvedTrackAudio | null> {
    if (!trackFile || destroyed) return null;
    const existing = resolvedBlobUrls.get(trackFile);
    if (existing) {
      touchLru(trackFile);
      return { url: existing, isOffline: true, trackFile };
    }
    const inflight = pendingLoads.get(trackFile);
    if (inflight) return inflight;

    const epoch = blobEpoch;
    const slug = opts.getSlug();
    const prom = (async (): Promise<ResolvedTrackAudio | null> => {
      try {
        const blob = await offline.getAudioBlob(slug, trackFile);
        if (destroyed || epoch !== blobEpoch) return null;
        if (blob) {
          const already = resolvedBlobUrls.get(trackFile);
          if (already) {
            touchLru(trackFile);
            return { url: already, isOffline: true, trackFile };
          }
          const url = URL.createObjectURL(blob);
          resolvedBlobUrls.set(trackFile, url);
          prune([trackFile]);
          opts.onLocalFileDiscovered?.(trackFile);
          return { url, isOffline: true, trackFile };
        }
      } catch {
        if (destroyed || epoch !== blobEpoch) return null;
      }
      if (offline.isOffline) return null;
      const compat = needsCompatAAC(trackFile, opts.getTrackMeta(trackFile));
      return {
        url: buildAudioStreamUrl(slug, trackFile, opts.getAudioRev(), compat),
        isOffline: false,
        trackFile,
      };
    })().finally(() => {
      if (pendingLoads.get(trackFile) === prom) {
        pendingLoads.delete(trackFile);
      }
    });

    pendingLoads.set(trackFile, prom);
    return prom;
  }

  function hasCachedBlob(trackFile: string): boolean {
    return resolvedBlobUrls.has(trackFile);
  }

  function getCachedBlobUrl(trackFile: string): string | null {
    const url = resolvedBlobUrls.get(trackFile);
    if (!url) return null;
    touchLru(trackFile);
    return url;
  }

  /**
   * Synchronous resolver for iOS user-gesture / background-onended playback fast paths.
   * Returns `null` when an offline blob exists in IndexedDB and still needs async lookup.
   */
  function resolveTrackSync(
    trackFile: string,
    localAudioFiles: ReadonlySet<string>
  ): ResolvedTrackAudio | null {
    if (!trackFile || destroyed) return null;
    const cachedBlob = getCachedBlobUrl(trackFile);
    if (cachedBlob) {
      return { url: cachedBlob, isOffline: true, trackFile };
    }
    if (localAudioFiles.has(trackFile)) return null;
    if (offline.isOffline) return null;
    const compat = needsCompatAAC(trackFile, opts.getTrackMeta(trackFile));
    return {
      url: buildAudioStreamUrl(opts.getSlug(), trackFile, opts.getAudioRev(), compat),
      isOffline: false,
      trackFile,
    };
  }

  function preloadOfflineTracks(trackFiles: Iterable<string>, savedFiles: ReadonlySet<string>) {
    for (const fname of trackFiles) {
      if (fname && savedFiles.has(fname) && !resolvedBlobUrls.has(fname)) {
        void resolveTrack(fname).catch(() => {});
      }
    }
  }

  function revokeTrack(trackFile: string) {
    blobEpoch++;
    pendingLoads.delete(trackFile);
    const old = resolvedBlobUrls.get(trackFile);
    if (old) {
      URL.revokeObjectURL(old);
      resolvedBlobUrls.delete(trackFile);
    }
  }

  function revokeAll() {
    blobEpoch++;
    pendingLoads.clear();
    for (const url of resolvedBlobUrls.values()) {
      URL.revokeObjectURL(url);
    }
    resolvedBlobUrls.clear();
  }

  function destroy() {
    destroyed = true;
    revokeAll();
  }

  onDestroy(destroy);

  return {
    resolveTrack,
    resolveTrackSync,
    hasCachedBlob,
    getCachedBlobUrl,
    preloadOfflineTracks,
    revokeTrack,
    revokeAll,
  };
}

export function getProtectedTracks(
  chapters: ReadonlyArray<AlignmentChapter | null | undefined>,
  extraFiles?: ReadonlyArray<string | null | undefined>
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const add = (fname: string | null | undefined) => {
    if (!fname || seen.has(fname)) return;
    seen.add(fname);
    out.push(fname);
  };
  if (extraFiles) {
    for (const f of extraFiles) add(f);
  }
  for (const ch of chapters) {
    if (!ch) continue;
    for (const c of getChapterClips(ch)) add(c.track_file);
  }
  return out;
}

export function preloadNextChapterTracks(
  trackCache: { preloadOfflineTracks: (trackFiles: Iterable<string>, savedFiles: ReadonlySet<string>) => void },
  chapters: ReadonlyArray<AlignmentChapter | null | undefined>,
  savedFiles: ReadonlySet<string>
): void {
  trackCache.preloadOfflineTracks(getProtectedTracks(chapters), savedFiles);
}

export function saveAudioProgress(
  slug: string,
  payload: {
    chapterFile: string;
    sentenceId?: string;
    positionMs: number;
    finished?: boolean;
    mode?: 'reading' | 'listening';
  },
  onSaved?: (saved: ProgressRow | null) => void,
  onFinally?: () => void
): Promise<ProgressRow | null> {
  const clamped = Math.max(0, Math.round(payload.positionMs));
  return offline
    .saveProgress(slug, {
      chapter_file: payload.chapterFile,
      sentence_id: payload.sentenceId || '',
      position_ms: clamped,
      finished: Boolean(payload.finished),
      mode: payload.mode,
    })
    .then((saved) => {
      onSaved?.(saved);
      return saved;
    })
    .catch(() => null)
    .finally(() => {
      onFinally?.();
    });
}

export async function syncExternalProgressState(opts: {
  slug: string;
  incoming?: ProgressRow | null;
  lastUpdatedAt: string;
  isBlocked: () => boolean;
}): Promise<ProgressRow | null> {
  if (opts.isBlocked()) return null;
  let prog = opts.incoming ?? null;
  if (opts.incoming === undefined) {
    if (offline.isOffline) return null;
    try {
      prog = (await api.getProgress(opts.slug)).progress;
    } catch {
      return null;
    }
  }
  // Re-check after awaiting the fetch so play/scrub/chapter-change started mid-flight wins.
  if (opts.isBlocked()) return null;
  if (!prog?.updated_at) return null;
  const incomingMs = Date.parse(prog.updated_at);
  const localMs = Date.parse(opts.lastUpdatedAt || '');
  if (Number.isFinite(localMs) && (!Number.isFinite(incomingMs) || incomingMs <= localMs)) {
    return null;
  }
  return prog;
}

/**
 * Strip the one-shot chapter segment from `/books/:slug/listen/:file` or `/player/:file`
 * so page reloads or iOS PWA evictions resume from saved progress instead of jumping back.
 */
export function stripOneShotChapterFromUrl(slug: string, mode: 'listen' | 'player'): void {
  if (typeof window === 'undefined' || !window.history?.replaceState) return;
  try {
    window.history.replaceState(
      window.history.state,
      '',
      `#/books/${encodeURIComponent(slug)}/${mode}`
    );
  } catch {}
}

export interface PlayBusyTrackerOptions {
  getAudioEl: () => HTMLAudioElement | null;
  shouldShowBusy: () => boolean;
  delayMs?: number;
}

/**
 * Shared delayed spinner controller for `<audio>` play/buffering transitions.
 * Arms after `PLAY_BUSY_DELAY_MS` (400 ms) so instant/cached playback never flashes a spinner,
 * and clears automatically once `currentTime` advances past `armedTrackSec`.
 */
export function createPlayBusyTracker(opts: PlayBusyTrackerOptions) {
  const delayMs = opts.delayMs ?? PLAY_BUSY_DELAY_MS;
  let busy = $state(false);
  let timer: ReturnType<typeof setTimeout> | null = null;
  let armedTrackSec: number | null = null;
  let destroyed = false;

  function arm() {
    if (destroyed) return;
    const el = opts.getAudioEl();
    if (armedTrackSec === null && el && Number.isFinite(el.currentTime)) {
      armedTrackSec = el.currentTime;
    }
    if (busy || timer !== null) return;
    timer = setTimeout(() => {
      timer = null;
      if (!destroyed && opts.shouldShowBusy()) {
        busy = true;
      }
    }, delayMs);
  }

  function rearmAnchor() {
    if (!busy && timer === null) return;
    const el = opts.getAudioEl();
    if (el && Number.isFinite(el.currentTime)) {
      armedTrackSec = el.currentTime;
    }
  }

  function clear() {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    armedTrackSec = null;
    busy = false;
  }

  function checkProgress(currentTimeSec: number): boolean {
    if ((busy || timer !== null) && armedTrackSec !== null && Math.abs(currentTimeSec - armedTrackSec) >= 0.05) {
      clear();
      return true;
    }
    return false;
  }

  function destroy() {
    destroyed = true;
    clear();
  }

  onDestroy(destroy);

  return {
    get busy(): boolean {
      return busy;
    },
    get active(): boolean {
      return busy || timer !== null;
    },
    arm,
    rearmAnchor,
    clear,
    checkProgress,
  };
}

const MEDIA_ACTIONS: readonly MediaSessionAction[] = [
  'play',
  'pause',
  'seekbackward',
  'seekforward',
  'previoustrack',
  'nexttrack',
  'seekto',
];

export interface MediaSessionHandlers {
  onPlay: () => void;
  onPause: () => void;
  onSeekBackward: (offsetSec: number) => void;
  onSeekForward: (offsetSec: number) => void;
  onPrevTrack: () => void;
  onNextTrack: () => void;
  onSeekTo: (seekTimeSec: number) => void;
}

export interface MediaSessionMetadataInput {
  book: Pick<BookSummary, 'slug' | 'title' | 'author' | 'cover_path' | 'updated_at'>;
  title: string;
  artist: string;
  album: string;
}

/**
 * Shared MediaSession controller for lock-screen / Bluetooth metadata, action handlers,
 * `playbackState`, and throttled `setPositionState` updates.
 */
export function createMediaSessionController(handlers: MediaSessionHandlers) {
  let lastPosSyncAt = 0;

  function register() {
    if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
    const ms = navigator.mediaSession;
    try {
      ms.setActionHandler('play', () => handlers.onPlay());
      ms.setActionHandler('pause', () => handlers.onPause());
      ms.setActionHandler('seekbackward', (details) => {
        handlers.onSeekBackward(details?.seekOffset || SKIP_BACK_SECONDS);
      });
      ms.setActionHandler('seekforward', (details) => {
        handlers.onSeekForward(details?.seekOffset || SKIP_FORWARD_SECONDS);
      });
      ms.setActionHandler('previoustrack', () => handlers.onPrevTrack());
      ms.setActionHandler('nexttrack', () => handlers.onNextTrack());
      ms.setActionHandler('seekto', (details) => {
        if (typeof details?.seekTime === 'number' && Number.isFinite(details.seekTime)) {
          handlers.onSeekTo(details.seekTime);
        }
      });
    } catch {}
  }

  function updateMetadata(meta: MediaSessionMetadataInput) {
    if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
    const coverSrc =
      covers.forBook(meta.book) ||
      (!offline.isOffline && meta.book.cover_path
        ? bookCoverUrl(meta.book.slug, meta.book.updated_at, meta.book.cover_path)
        : null);
    const artwork: MediaImage[] = coverSrc
      ? [{ src: coverSrc, sizes: '512x512', type: 'image/jpeg' }]
      : [];
    try {
      navigator.mediaSession.metadata = new MediaMetadata({
        title: meta.title,
        artist: meta.artist,
        album: meta.album,
        artwork,
      });
    } catch {}
  }

  function setPlaybackState(state: MediaSessionPlaybackState) {
    if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
    try {
      navigator.mediaSession.playbackState = state;
    } catch {}
  }

  function syncPosition(durationSec: number, positionSec: number, playbackRate: number, force = false) {
    if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
    const now = Date.now();
    if (!force && now - lastPosSyncAt < MEDIA_POS_SYNC_INTERVAL_MS) return;
    if (!Number.isFinite(durationSec) || durationSec <= 0) return;
    lastPosSyncAt = now;
    try {
      navigator.mediaSession.setPositionState({
        duration: durationSec,
        playbackRate: Number.isFinite(playbackRate) && playbackRate > 0 ? playbackRate : 1,
        position: Math.min(durationSec, Math.max(0, Number.isFinite(positionSec) ? positionSec : 0)),
      });
    } catch {}
  }

  function teardown(clearMetadata = false) {
    if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
    const ms = navigator.mediaSession;
    for (const action of MEDIA_ACTIONS) {
      try {
        ms.setActionHandler(action, null);
      } catch {}
    }
    try {
      ms.playbackState = 'none';
      if (clearMetadata) ms.metadata = null;
    } catch {}
  }

  onDestroy(() => teardown(true));

  return {
    register,
    updateMetadata,
    setPlaybackState,
    syncPosition,
  };
}

/** True when `target` is inside a form input, range slider, switch, or radio that owns key presses. */
export function isTextOrRangeTarget(target: EventTarget | null): boolean {
  if (!target || typeof (target as HTMLElement).tagName !== 'string') return false;
  const el = target as HTMLElement;
  const tag = el.tagName;
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (el.isContentEditable) return true;
  return Boolean(
    el.closest?.(
      'input, textarea, select, [contenteditable="true"], [role="switch"], [role="radio"], [role="slider"], [role="textbox"], [role="combobox"], [role="spinbutton"]'
    )
  );
}

/** True when `target` sits inside any interactive control (button, link, form field, dialog). */
export function isInteractivePlaybackTarget(target: EventTarget | null): boolean {
  const el = target instanceof Element ? target : null;
  if (!el) return false;
  return Boolean(
    el.closest(
      'button, a, input, select, textarea, summary, dialog, [role="button"], [role="slider"], [role="switch"], [contenteditable="true"]'
    )
  );
}
