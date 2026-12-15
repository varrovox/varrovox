<script lang="ts">
  import { onDestroy, onMount, tick, untrack } from 'svelte';
  import {
    api,
    bookCoverUrl,
    fmtBytes,
    fmtClock,
    fmtDuration,
    isNetworkError,
    type AlignmentChapter,
    type AlignmentFile,
    type AlignmentTrack,
    type BookDetail,
    type JobRow,
    type ProgressRow,
  } from '../../lib/api';
  import {
    buildAudioStreamUrl,
    chapterMsToClipPos,
    chapterUsesClipOffsets,
    getChapterClips,
    needsCompatAAC,
  } from '../../lib/audioClips';
  import { pushBackLayer } from '../../lib/backStack';
  import { offline } from '../../lib/offline.svelte';
  import { getRouteSignals } from '../../lib/routeSignals';
  import {
    PLAY_BUSY_DELAY_MS,
    PROGRESS_SAVE_INTERVAL_MS,
    SKIP_BACK_SECONDS,
    SKIP_FORWARD_SECONDS,
    chapterMatchesTrackFile,
    computeBookPlaybackProgress,
    formatSpeed,
    getChapterMsFromAudio,
    isAlignmentChapterSavedLocally,
    isAudioElementAtChapterEnd,
    loadSharedPlaybackSpeed,
    resolveChapterCompleteAction,
    resolveInitialPlaybackStart,
    resolveNextClipAtClipEnd,
    resolvePlayAction,
    resolveSkipTarget,
    resolveTrackPosition,
    saveSharedPlaybackSpeed,
  } from '../../lib/player';
  import { splitDisplayTitle } from '../../lib/shelf';
  import { createSleepTimer } from '../../lib/sleepTimer.svelte';
  import { Button, ConfirmDialog, Cover, Dialog, Icon, Skeleton, StatusLine } from '../../lib/ui';
  import PlaybackScrubber from './PlaybackScrubber.svelte';
  import PlayerChaptersList from './PlayerChaptersList.svelte';
  import SleepSheet from './SleepSheet.svelte';
  import SpeedSheet from './SpeedSheet.svelte';
  import TransportControls from './TransportControls.svelte';

  interface Props {
    slug: string;
    initialChapterFile?: string;
    explicitPlayerMode?: boolean;
    isAdmin?: boolean;
    currentUserId?: string;
    onBack: () => void;
    onSwitchToReader?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
    onChromeChange?: (info: {
      title: string;
      chapterCount: number;
      chaptersOpen: boolean;
      ready: boolean;
    }) => void;
  }

  let {
    slug,
    initialChapterFile = '',
    explicitPlayerMode = false,
    isAdmin: _isAdmin = false,
    currentUserId: _currentUserId = 'default',
    onBack,
    onSwitchToReader,
    onNotify,
    onChromeChange,
  }: Props = $props();

  const MEDIA_POS_SYNC_INTERVAL_MS = 5000;

  let detail = $state<BookDetail | null>(null);
  let alignment = $state<AlignmentFile | null>(null);
  let loading = $state(true);
  let loadError = $state('');

  let audioEl = $state<HTMLAudioElement | null>(null);
  let activeFile = $state('');
  let activeClipIdx = $state(0);
  let playing = $state(false);
  let playBusy = $state(false);
  let isFinished = $state(false);
  let currentSec = $state(0);
  let durationSec = $state(0);
  let playbackRate = $state(loadSharedPlaybackSpeed());

  let chaptersOpen = $state(false);
  let chaptersScrollTrigger = $state(0);
  let speedOpen = $state(false);
  let sleepOpen = $state(false);
  let removeOfflineConfirmOpen = $state(false);
  let switchingMode = $state(false);

  let coverFailed = $state(false);
  let coverBlobUrl = $state<string | null>(null);
  let localAudioFiles = $state<Set<string>>(new Set());
  let hasOfflineRecord = $state(false);
  let playingFromOffline = $state(false);

  interface SettledChapterState {
    activeFile: string;
    activeClipIdx: number;
    durationSec: number;
    currentSec: number;
    isFinished: boolean;
    lastSavedMS: number;
    sleepStoppedChapterFile: string;
    offlineStoppedChapterFile: string;
    pausedAtEndChapterFile: string;
  }

  const mountedSlug = untrack(() => slug);
  const routeSignals = getRouteSignals();
  let readySignaled = false;
  let destroyed = false;

  $effect(() => {
    const name = titleParts.main?.trim() || detail?.summary?.title?.trim() || '';
    if (name && mountedSlug) {
      routeSignals?.reportTitle(`book:${mountedSlug}`, name);
    }
  });

  $effect(() => {
    if (readySignaled) return;
    if (!loading && (loadError || (detail && activeChapter))) {
      readySignaled = true;
      void tick().then(() => routeSignals?.reportReady());
    }
  });
  let isTransitioning = false;
  let isScrubbing = false;
  let scrubChapterFile = '';
  let hasLoadedSrc = false;
  let audioReady = false;
  let loadedTrackFile = '';
  let loadedAudioSeq = 0;
  /** Single source of truth for listener intent: true = wants to play, false = wants to pause. */
  let desiredPlaying = false;
  let pendingSeekSec: number | null = null;
  let pendingParkAtEnd = false;
  let settledState: SettledChapterState | null = null;
  let sleepStoppedChapterFile = '';
  let offlineStoppedChapterFile = '';
  let pausedAtEndChapterFile = '';
  let hasInteracted = false;
  let busyArmedTrackSec = -1;
  let playRequestToken = 0;
  let ignoringSwapPause = false;
  let mutedForPendingSeek = false;
  let unmuteCleanup: (() => void) | null = null;
  let lastMediaPosSyncAt = 0;
  let audioRev = Date.now();
  let lastSavedMS = 0;
  let lastProgressUpdatedAt = '';
  let rafId = 0;
  let busyTimer: ReturnType<typeof setTimeout> | null = null;
  let resolvedBlobs = new Map<string, string>();
  let loadSeq = 0;

  const sleep = createSleepTimer({
    isPlaying: () => playing,
    onVolume: (v) => {
      if (audioEl) audioEl.volume = v;
    },
    onExpire: () => {
      desiredPlaying = false;
      reconcilePlaybackState({ enforceElement: true });
    },
    onNotify: (msg) => onNotify(msg),
  });

  let chapters = $derived(alignment?.chapters || []);
  let trackMetaByFile = $derived.by(() => {
    const m = new Map<string, AlignmentTrack>();
    for (const t of alignment?.tracks || []) m.set(t.file, t);
    return m;
  });
  let activeChapter = $derived<AlignmentChapter | null>(
    chapters.find((c) => c.file === activeFile) || chapters[0] || null
  );
  let activeIdx = $derived(
    activeChapter ? chapters.findIndex((c) => c.file === activeChapter!.file) : -1
  );
  let titleParts = $derived(
    detail
      ? splitDisplayTitle(
          detail.summary.title,
          detail.summary.subtitle,
          detail.summary.series || detail.series_links?.[0]?.series_name
        )
      : { main: '', sub: '' }
  );
  let coverSrc = $derived(
    coverBlobUrl ||
      (!offline.isOffline && detail?.summary.cover_path && !coverFailed
        ? bookCoverUrl(mountedSlug, detail.summary.updated_at, detail.summary.cover_path)
        : null)
  );
  let bookProgress = $derived(
    computeBookPlaybackProgress(chapters, activeIdx, currentSec, playbackRate)
  );
  let authorNarratorLine = $derived.by(() => {
    if (!detail) return '';
    const author = detail.summary.author || 'Unknown author';
    return detail.summary.narrator ? `${author} · Narrated by ${detail.summary.narrator}` : author;
  });
  let sleepButtonLabel = $derived(
    sleep.mode === 'timed'
      ? `Sleep · ${fmtClock(sleep.remainingSec)}`
      : sleep.mode === 'chapter'
        ? 'Sleep · end of chapter'
        : 'Sleep timer'
  );
  let offlineInfo = $derived(offline.savedBooks[mountedSlug] || null);
  let offlineDownload = $derived(offline.activeDownloads[mountedSlug] || null);
  let offlineNeedsUpdate = $derived(detail ? offline.needsUpdate(detail.summary) : false);
  let offlineDownloadPct = $derived(
    offlineDownload && offlineDownload.totalChapters > 0
      ? Math.round((offlineDownload.completedChapters / offlineDownload.totalChapters) * 100)
      : 0
  );
  let canSwitchToReader = $derived(
    Boolean(onSwitchToReader && detail && detail.summary.has_epub !== false && !detail.summary.is_legacy)
  );

  // Only re-runs when playbackRate changes (never on every clock tick).
  $effect(() => {
    const rate = saveSharedPlaybackSpeed(playbackRate);
    untrack(() => {
      if (audioEl) {
        audioEl.playbackRate = rate;
        syncMediaSessionPosition(undefined, true);
      }
    });
  });

  $effect(() => {
    onChromeChange?.({
      title: titleParts.main,
      chapterCount: chapters.length,
      chaptersOpen,
      ready: Boolean(!loading && !loadError && detail && activeChapter),
    });
  });

  // Back-button dismissal for phone Chapters sheet (SpeedSheet & SleepSheet manage their own).
  $effect(() => {
    if (!chaptersOpen) return;
    return pushBackLayer(() => (chaptersOpen = false));
  });

  export function openChapters() {
    if (chapters.length === 0) return;
    chaptersOpen = true;
    chaptersScrollTrigger++;
  }

  function armPlayBusy() {
    if (destroyed) return;
    if (busyArmedTrackSec < 0 && audioEl && Number.isFinite(audioEl.currentTime)) {
      busyArmedTrackSec = audioEl.currentTime;
    }
    if (playBusy || busyTimer !== null) return;
    busyTimer = setTimeout(() => {
      busyTimer = null;
      if (!destroyed && desiredPlaying) playBusy = true;
    }, PLAY_BUSY_DELAY_MS);
  }

  function clearPlayBusy() {
    if (busyTimer !== null) {
      clearTimeout(busyTimer);
      busyTimer = null;
    }
    busyArmedTrackSec = -1;
    playBusy = false;
  }

  function cancelActiveScrub() {
    isScrubbing = false;
    scrubChapterFile = '';
  }

  function clearPendingSeekMute() {
    unmuteCleanup?.();
    unmuteCleanup = null;
    if (mutedForPendingSeek) {
      mutedForPendingSeek = false;
      if (audioEl) audioEl.muted = false;
    }
  }

  function armPendingSeekMute() {
    if (!audioEl) return;
    unmuteCleanup?.();
    unmuteCleanup = null;
    mutedForPendingSeek = true;
    audioEl.muted = true;
  }

  function releasePendingSeekMuteAfterSeek() {
    if (!mutedForPendingSeek || !audioEl) return;
    const el = audioEl;
    if (!el.seeking) {
      clearPendingSeekMute();
      return;
    }
    unmuteCleanup?.();
    const finish = () => clearPendingSeekMute();
    const timer = setTimeout(finish, 300);
    el.addEventListener('seeked', finish, { once: true });
    unmuteCleanup = () => {
      clearTimeout(timer);
      el.removeEventListener('seeked', finish);
    };
  }

  function captureSettledState() {
    settledState = {
      activeFile,
      activeClipIdx,
      durationSec,
      currentSec,
      isFinished,
      lastSavedMS,
      sleepStoppedChapterFile,
      offlineStoppedChapterFile,
      pausedAtEndChapterFile,
    };
  }

  function setMediaPlaybackState(state: MediaSessionPlaybackState) {
    if (!('mediaSession' in navigator)) return;
    try {
      navigator.mediaSession.playbackState = state;
    } catch {}
  }

  /**
   * Single reconciliation point keeping `<audio>`, `playing`, the Play/Pause button,
   * the rAF clock loop, and `mediaSession.playbackState` in agreement with `desiredPlaying`.
   */
  function reconcilePlaybackState(opts: { enforceElement?: boolean } = {}) {
    if (destroyed) {
      cancelAnimationFrame(rafId);
      clearPlayBusy();
      return;
    }
    const el = audioEl;
    if (opts.enforceElement && el) {
      if (!desiredPlaying) {
        if (!el.paused) {
          el.pause();
        }
      } else if (el.paused && hasLoadedSrc && !isTransitioning) {
        startPlaybackRequest();
      }
    }

    const elPlaying = Boolean(el && !el.paused && !el.ended);
    const nextPlaying = isTransitioning
      ? desiredPlaying && (elPlaying || !playBusy)
      : desiredPlaying && elPlaying;

    playing = nextPlaying;
    if (nextPlaying) {
      if (el && sleep.mode !== 'timed') el.volume = 1;
      setMediaPlaybackState('playing');
      startRafSmoothClock();
    } else {
      cancelAnimationFrame(rafId);
      if (!desiredPlaying) {
        clearPlayBusy();
      }
      setMediaPlaybackState('paused');
    }
  }

  function isChapterAvailable(ch: AlignmentChapter | null | undefined): boolean {
    if (!ch) return false;
    return !offline.isOffline || isAlignmentChapterSavedLocally(ch, localAudioFiles);
  }

  /**
   * Authoritative guard: only read or save `<audio>.currentTime` under `activeChapter`
   * when metadata is ready, no transition is in flight, and the loaded track belongs to `activeChapter`.
   */
  function canTrustAudioElement(): boolean {
    return Boolean(
      audioEl &&
        activeChapter &&
        hasLoadedSrc &&
        audioReady &&
        !isTransitioning &&
        chapterMatchesTrackFile(activeChapter, loadedTrackFile)
    );
  }

  function readCurrentPositionMs(): number {
    const fallbackSec = pendingSeekSec !== null ? pendingSeekSec : currentSec;
    if (!audioEl || !activeChapter) {
      return Math.max(0, Math.round(fallbackSec * 1000));
    }
    return getChapterMsFromAudio(
      activeChapter,
      loadedTrackFile,
      audioEl.currentTime,
      activeClipIdx,
      fallbackSec,
      canTrustAudioElement()
    );
  }

  function activeChapterDurationMs(): number {
    if (
      audioEl &&
      audioReady &&
      !chapterUsesClipOffsets(activeChapter) &&
      chapterMatchesTrackFile(activeChapter, loadedTrackFile) &&
      Number.isFinite(audioEl.duration) &&
      audioEl.duration > 0
    ) {
      return Math.round(audioEl.duration * 1000);
    }
    if (durationSec > 0) return Math.round(durationSec * 1000);
    return Math.max(0, Math.round(activeChapter?.duration_ms || 0));
  }

  async function resolveTrackUrl(
    trackFile: string
  ): Promise<{ url: string; isOffline: boolean } | null> {
    if (!trackFile) return null;
    const cached = resolvedBlobs.get(trackFile);
    if (cached) return { url: cached, isOffline: true };
    const blob = await offline.getAudioBlob(mountedSlug, trackFile);
    if (destroyed) return null;
    if (blob) {
      const url = URL.createObjectURL(blob);
      resolvedBlobs.set(trackFile, url);
      return { url, isOffline: true };
    }
    if (offline.isOffline) return null;
    const compat = needsCompatAAC(trackFile, trackMetaByFile.get(trackFile));
    return {
      url: buildAudioStreamUrl(mountedSlug, trackFile, audioRev, compat),
      isOffline: false,
    };
  }

  function saveProgress(chFile: string, posMS: number, finished = false) {
    if (!chFile) return;
    const clamped = Math.max(0, Math.round(posMS));
    lastSavedMS = clamped;
    offline
      .saveProgress(mountedSlug, {
        chapter_file: chFile,
        sentence_id: '',
        position_ms: clamped,
        finished,
      })
      .then((saved) => {
        if (saved?.updated_at) lastProgressUpdatedAt = saved.updated_at;
      })
      .catch(() => {});
  }

  function syncMediaSessionMetadata() {
    if (!('mediaSession' in navigator) || !detail) return;
    const artwork: MediaImage[] = [];
    if (coverBlobUrl) {
      artwork.push({ src: coverBlobUrl, sizes: '512x512', type: 'image/jpeg' });
    } else if (detail.summary.cover_path && !offline.isOffline) {
      artwork.push({
        src: bookCoverUrl(mountedSlug, detail.summary.updated_at, detail.summary.cover_path),
        sizes: '512x512',
        type: 'image/jpeg',
      });
    }
    try {
      navigator.mediaSession.metadata = new MediaMetadata({
        title: activeChapter?.title || titleParts.main || detail.summary.title,
        artist: detail.summary.narrator
          ? `${detail.summary.author || ''} · ${detail.summary.narrator}`.replace(/^ · /, '')
          : detail.summary.author || 'Audiobook',
        album: titleParts.main || detail.summary.title,
        artwork,
      });
    } catch {}
  }

  function syncMediaSessionPosition(posSecOverride?: number, force = false) {
    if (!('mediaSession' in navigator) || !audioEl) return;
    const now = Date.now();
    if (!force && now - lastMediaPosSyncAt < MEDIA_POS_SYNC_INTERVAL_MS) return;
    const dur = activeChapterDurationMs() / 1000;
    if (dur <= 0) return;
    lastMediaPosSyncAt = now;
    const pos = posSecOverride ?? currentSec;
    try {
      navigator.mediaSession.setPositionState({
        duration: dur,
        playbackRate: audioEl.playbackRate || playbackRate,
        position: Math.min(dur, Math.max(0, pos || 0)),
      });
    } catch {}
  }

  function startPlaybackRequest() {
    if (!audioEl || destroyed) return;
    hasInteracted = true;
    audioEl.playbackRate = playbackRate;
    const token = ++playRequestToken;
    armPlayBusy();
    audioEl.play().catch((err: any) => {
      if (destroyed || token !== playRequestToken) return;
      clearPlayBusy();
      clearPendingSeekMute();
      if (err?.name === 'AbortError') return;
      desiredPlaying = false;
      reconcilePlaybackState({ enforceElement: true });
    });
  }

  async function loadChapter(
    ch: AlignmentChapter,
    startMS = 0,
    autoplay = false,
    saveOnStart = false,
    opts?: { parkAtEnd?: boolean; onSettled?: () => void }
  ): Promise<boolean> {
    if (!audioEl || destroyed) return false;
    if (!isChapterAvailable(ch)) {
      desiredPlaying = false;
      reconcilePlaybackState({ enforceElement: true });
      onNotify('Offline — audio for this chapter is not saved on this device.', true);
      return false;
    }
    const pos = chapterMsToClipPos(ch, startMS);
    if (!pos) {
      desiredPlaying = false;
      reconcilePlaybackState({ enforceElement: true });
      return false;
    }

    const seq = ++loadSeq;
    const clampedStartMS = Math.max(0, Math.round(startMS));
    pendingParkAtEnd = Boolean(opts?.parkAtEnd);
    cancelActiveScrub();
    clearPendingSeekMute();
    isFinished = false;
    sleepStoppedChapterFile = '';
    offlineStoppedChapterFile = '';
    pausedAtEndChapterFile = pendingParkAtEnd ? ch.file : '';
    isTransitioning = true;
    desiredPlaying = autoplay;
    pendingSeekSec = clampedStartMS / 1000;
    activeFile = ch.file;
    activeClipIdx = pos.clipIdx;
    durationSec = (ch.duration_ms || 0) / 1000;
    currentSec = clampedStartMS / 1000;
    if (!saveOnStart) {
      lastSavedMS = clampedStartMS;
    }
    if (!desiredPlaying && !audioEl.paused) {
      audioEl.pause();
    }
    syncMediaSessionMetadata();

    const resolved = await resolveTrackUrl(pos.clip.track_file);
    if (destroyed || seq !== loadSeq || !audioEl) return false;
    if (!resolved) {
      cancelActiveScrub();
      clearPendingSeekMute();
      // Restore the last truly settled chapter state and live audio position when still valid.
      if (settledState) {
        activeFile = settledState.activeFile;
        activeClipIdx = settledState.activeClipIdx;
        durationSec = settledState.durationSec;
        isFinished = settledState.isFinished;
        lastSavedMS = settledState.lastSavedMS;
        sleepStoppedChapterFile = settledState.sleepStoppedChapterFile;
        offlineStoppedChapterFile = settledState.offlineStoppedChapterFile;
        pausedAtEndChapterFile = settledState.pausedAtEndChapterFile;
        const restoredCh = chapters.find((c) => c.file === settledState!.activeFile) ?? null;
        if (restoredCh && hasLoadedSrc && audioReady && chapterMatchesTrackFile(restoredCh, loadedTrackFile)) {
          currentSec =
            getChapterMsFromAudio(
              restoredCh,
              loadedTrackFile,
              audioEl.currentTime,
              activeClipIdx,
              settledState.currentSec,
              true
            ) / 1000;
        } else {
          currentSec = settledState.currentSec;
        }
      }
      isTransitioning = false;
      desiredPlaying = false;
      pendingSeekSec = null;
      pendingParkAtEnd = false;
      reconcilePlaybackState({ enforceElement: true });
      syncMediaSessionMetadata();
      onNotify('Offline — audio for this chapter is not saved on this device.', true);
      return false;
    }

    playingFromOffline = resolved.isOffline;
    const sameTrack = loadedTrackFile === pos.clip.track_file && hasLoadedSrc && audioReady;
    loadedAudioSeq = seq;
    if (!sameTrack) {
      // Suppress any synthetic pause event queued by the media element load algorithm on src swap;
      // cleared immediately on play/loadstart so a later external pause always clears intent.
      ignoringSwapPause = Boolean(desiredPlaying && !audioEl.paused);
      audioReady = false;
      hasLoadedSrc = true;
      loadedTrackFile = pos.clip.track_file;
      audioEl.src = resolved.url;
      audioEl.load();
    }
    audioEl.playbackRate = playbackRate;

    if (saveOnStart) {
      hasInteracted = true;
      saveProgress(ch.file, clampedStartMS, false);
    }

    const applySeekAndPlay = () => {
      if (!audioEl || destroyed || seq !== loadSeq) return;
      if (!chapterUsesClipOffsets(ch) && Number.isFinite(audioEl.duration) && audioEl.duration > 0) {
        durationSec = audioEl.duration;
      }
      const targetChapterSec = pendingSeekSec !== null ? pendingSeekSec : clampedStartMS / 1000;
      const resolvedTargetPos = chapterMsToClipPos(ch, targetChapterSec * 1000) ?? pos;
      const desiredTrackSec = Math.max(0, resolvedTargetPos.trackMs / 1000);
      pendingSeekSec = null;
      activeClipIdx = resolvedTargetPos.clipIdx;

      if (Math.abs(audioEl.currentTime - desiredTrackSec) > 0.25) {
        try {
          const maxTrackSec =
            Number.isFinite(audioEl.duration) && audioEl.duration > 0 ? audioEl.duration : desiredTrackSec;
          audioEl.currentTime = Math.min(desiredTrackSec, maxTrackSec);
        } catch {}
      }
      releasePendingSeekMuteAfterSeek();

      audioReady = true;
      if (playBusy || busyTimer !== null) {
        busyArmedTrackSec = audioEl.currentTime;
      }
      const liveMs = getChapterMsFromAudio(
        ch,
        loadedTrackFile,
        audioEl.currentTime,
        activeClipIdx,
        targetChapterSec,
        true
      );
      currentSec = liveMs / 1000;
      if (!saveOnStart) {
        lastSavedMS = liveMs;
      }
      pausedAtEndChapterFile = pendingParkAtEnd && !desiredPlaying ? ch.file : '';
      pendingParkAtEnd = false;
      isTransitioning = false;
      captureSettledState();
      opts?.onSettled?.();
      syncMediaSessionPosition(currentSec, true);
      reconcilePlaybackState({ enforceElement: true });
    };

    if (sameTrack && audioEl.readyState >= 1) {
      applySeekAndPlay();
    } else {
      audioEl.addEventListener('loadedmetadata', applySeekAndPlay, { once: true });
      if (desiredPlaying) {
        const targetChapterSec = pendingSeekSec !== null ? pendingSeekSec : clampedStartMS / 1000;
        const targetPos = chapterMsToClipPos(ch, targetChapterSec * 1000) ?? pos;
        if (targetPos.trackMs > 250) {
          armPendingSeekMute();
        }
        startPlaybackRequest();
      }
    }
    return true;
  }

  function resolveChapterEndDurationMs(ch: AlignmentChapter, endMsOverride?: number): number {
    if (typeof endMsOverride === 'number' && Number.isFinite(endMsOverride) && endMsOverride > 0) {
      return Math.round(endMsOverride);
    }
    if (activeChapter && ch.file === activeChapter.file) {
      return activeChapterDurationMs() || Math.round(ch.duration_ms || 0);
    }
    return Math.round(ch.duration_ms || 0);
  }

  function syncEndedChapterSelection(ch: AlignmentChapter, endMs: number) {
    if (ch.file !== activeFile) {
      activeFile = ch.file;
      activeClipIdx = Math.max(0, getChapterClips(ch).length - 1);
      durationSec = Math.max((ch.duration_ms || 0) / 1000, endMs / 1000);
      syncMediaSessionMetadata();
    } else if (endMs / 1000 > durationSec) {
      durationSec = endMs / 1000;
    }
    currentSec = endMs / 1000;
  }

  function handleEndOfBook(ch: AlignmentChapter | null, endMsOverride?: number) {
    if (isFinished) return;
    loadSeq++;
    isTransitioning = false;
    pendingSeekSec = null;
    pendingParkAtEnd = false;
    cancelActiveScrub();
    clearPendingSeekMute();
    if (sleep.mode !== 'off') {
      sleep.clear(true);
    }
    isFinished = true;
    desiredPlaying = false;
    sleepStoppedChapterFile = '';
    offlineStoppedChapterFile = '';
    pausedAtEndChapterFile = '';
    reconcilePlaybackState({ enforceElement: true });
    if (ch) {
      const endMs = resolveChapterEndDurationMs(ch, endMsOverride);
      syncEndedChapterSelection(ch, endMs);
      saveProgress(ch.file, endMs, true);
    }
    captureSettledState();
    onNotify('Finished audiobook — marked as finished');
  }

  function handleSleepChapterStop(ch: AlignmentChapter | null, endMsOverride?: number) {
    const chFile = ch?.file || activeFile;
    if (sleepStoppedChapterFile && sleepStoppedChapterFile === chFile) return;
    cancelActiveScrub();
    clearPendingSeekMute();
    sleepStoppedChapterFile = chFile;
    desiredPlaying = false;
    reconcilePlaybackState({ enforceElement: true });
    if (ch) {
      const endMs = resolveChapterEndDurationMs(ch, endMsOverride);
      syncEndedChapterSelection(ch, endMs);
      saveProgress(ch.file, endMs, false);
    }
    captureSettledState();
    sleep.consumeChapterEnd();
  }

  function handleOfflineNextUnavailable(ch: AlignmentChapter | null, endMsOverride?: number) {
    const chFile = ch?.file || activeFile;
    if (offlineStoppedChapterFile && offlineStoppedChapterFile === chFile) return;
    cancelActiveScrub();
    clearPendingSeekMute();
    offlineStoppedChapterFile = chFile;
    desiredPlaying = false;
    reconcilePlaybackState({ enforceElement: true });
    if (ch) {
      const endMs = resolveChapterEndDurationMs(ch, endMsOverride);
      syncEndedChapterSelection(ch, endMs);
      saveProgress(ch.file, endMs, false);
    }
    captureSettledState();
    onNotify('Offline — next chapter is not saved on this device.', true);
  }

  function handleOfflineClipUnavailable(ch: AlignmentChapter | null, nextClipOffsetMs: number) {
    cancelActiveScrub();
    clearPendingSeekMute();
    desiredPlaying = false;
    reconcilePlaybackState({ enforceElement: true });
    if (ch) {
      const clampedMs = Math.max(0, Math.round(nextClipOffsetMs));
      currentSec = clampedMs / 1000;
      saveProgress(ch.file, clampedMs, false);
    }
    captureSettledState();
    onNotify('Offline — the rest of this chapter is not saved on this device.', true);
  }

  function handleChapterComplete() {
    if (isTransitioning || isFinished) return;
    cancelActiveScrub();
    const ch = activeChapter;
    const hasNext = activeIdx >= 0 && activeIdx + 1 < chapters.length;
    const nextCh = hasNext ? chapters[activeIdx + 1] : null;
    const action = resolveChapterCompleteAction({
      sleepMode: sleep.mode,
      hasNext,
      nextAvailable: isChapterAvailable(nextCh),
      wantsToPlay: desiredPlaying,
    });
    if (action === 'finish') {
      handleEndOfBook(ch);
      return;
    }
    if (action === 'sleep_stop') {
      handleSleepChapterStop(ch);
      return;
    }
    if (action === 'offline_stop') {
      handleOfflineNextUnavailable(ch);
      return;
    }
    if (nextCh) {
      void loadChapter(nextCh, 0, action === 'advance_playing', true);
    }
  }

  /**
   * Core playback tick:
   * - Called on `<audio>` `timeupdate` (`fromRaf = false`): drives position, periodic progress
   *   saves (only while playing), clip/chapter transitions, and end-of-chapter sleep even when locked.
   * - Called on `requestAnimationFrame` (`fromRaf = true`): smooths the visible on-screen clock.
   */
  function handlePlaybackClockTick(fromRaf: boolean) {
    if (!audioEl || !activeChapter || isScrubbing || destroyed) return;
    if (!canTrustAudioElement()) return;
    if (sleepStoppedChapterFile && sleepStoppedChapterFile === activeChapter.file) return;
    if (offlineStoppedChapterFile && offlineStoppedChapterFile === activeChapter.file) return;

    const rawSec = audioEl.currentTime;
    if (
      (playBusy || busyTimer !== null) &&
      !audioEl.paused &&
      busyArmedTrackSec >= 0 &&
      Math.abs(rawSec - busyArmedTrackSec) > 0.05
    ) {
      clearPlayBusy();
    }

    const trackMs = rawSec * 1000;
    const res = resolveTrackPosition(chapters, activeIdx, loadedTrackFile, trackMs, activeClipIdx, {
      sleepAtChapterEnd: sleep.mode === 'chapter',
    });

    // Never save or overwrite state if the loaded track doesn't resolve against the active chapter.
    if (!res) return;

    const activelyPlaying = playing && !audioEl.paused;

    if (res.kind === 'same_chapter') {
      activeClipIdx = res.clipIdx;
      currentSec = res.localMs / 1000;
      if (!fromRaf && activelyPlaying && !isFinished) {
        if (Math.abs(res.localMs - lastSavedMS) >= PROGRESS_SAVE_INTERVAL_MS) {
          saveProgress(activeChapter.file, res.localMs, false);
        }
        syncMediaSessionPosition(currentSec, false);
      }
      return;
    }

    // Boundary transitions only run while actively playing — never overwrite a paused seek!
    if (!activelyPlaying) return;

    if (res.kind === 'next_clip') {
      if (!res.seekRequired) {
        activeClipIdx = res.clipIdx;
        currentSec = res.localMs / 1000;
        if (!fromRaf && !isFinished && Math.abs(res.localMs - lastSavedMS) >= PROGRESS_SAVE_INTERVAL_MS) {
          saveProgress(activeChapter.file, res.localMs, false);
        }
      } else {
        if (offline.isOffline && !localAudioFiles.has(res.trackFile)) {
          handleOfflineClipUnavailable(activeChapter, res.localMs);
          return;
        }
        void loadChapter(activeChapter, res.localMs, true, false);
      }
      return;
    }

    if (res.kind === 'sleep_chapter_end') {
      handleSleepChapterStop(chapters[res.chapterIdx] ?? activeChapter, res.localMs);
      return;
    }

    if (res.kind === 'end_of_book') {
      handleEndOfBook(chapters[res.chapterIdx] ?? activeChapter, res.localMs);
      return;
    }

    if (res.kind === 'next_chapter') {
      const nextCh = chapters[res.chapterIdx];
      if (!nextCh) return;
      if (!res.seekRequired) {
        // Shared-file gapless handoff: audio already crossed into nextCh — follow without seeking.
        cancelActiveScrub();
        isFinished = false;
        activeFile = nextCh.file;
        activeClipIdx = res.clipIdx;
        durationSec = (nextCh.duration_ms || 0) / 1000;
        currentSec = res.localMs / 1000;
        captureSettledState();
        syncMediaSessionMetadata();
        syncMediaSessionPosition(currentSec, true);
        saveProgress(nextCh.file, res.localMs, false);
      } else {
        if (!isChapterAvailable(nextCh)) {
          handleOfflineNextUnavailable(activeChapter);
          return;
        }
        void loadChapter(nextCh, res.localMs, true, true);
      }
    }
  }

  function startRafSmoothClock() {
    cancelAnimationFrame(rafId);
    const tick = () => {
      handlePlaybackClockTick(true);
      if (playing && !destroyed) {
        rafId = requestAnimationFrame(tick);
      }
    };
    rafId = requestAnimationFrame(tick);
  }

  function playAudio() {
    if (!audioEl || !activeChapter) return;
    hasInteracted = true;

    const isLastChapter = activeIdx === chapters.length - 1 && chapters.length > 0;
    const nextCh = !isLastChapter && activeIdx >= 0 ? chapters[activeIdx + 1] : null;
    const firstCh = chapters[0] ?? null;
    const sourceLoadedForActive = Boolean(
      hasLoadedSrc && audioEl.src && chapterMatchesTrackFile(activeChapter, loadedTrackFile)
    );
    const nextClipAtEnd = resolveNextClipAtClipEnd(
      activeChapter,
      loadedTrackFile,
      audioEl.currentTime,
      audioEl.duration,
      audioEl.ended,
      audioReady,
      activeClipIdx
    );
    const elementAtEnd = isAudioElementAtChapterEnd(
      activeChapter,
      loadedTrackFile,
      audioEl.currentTime,
      audioEl.duration,
      audioEl.ended,
      audioReady,
      activeClipIdx
    );

    const action = resolvePlayAction({
      isFinished,
      sleepStopped: Boolean(
        sleepStoppedChapterFile && sleepStoppedChapterFile === activeChapter.file
      ),
      offlineStopped: Boolean(
        offlineStoppedChapterFile && offlineStoppedChapterFile === activeChapter.file
      ),
      parkedAtEnd: Boolean(
        pausedAtEndChapterFile && pausedAtEndChapterFile === activeChapter.file
      ),
      atNonLastClipEnd: Boolean(nextClipAtEnd),
      nextClipAvailable: Boolean(
        nextClipAtEnd && (!offline.isOffline || localAudioFiles.has(nextClipAtEnd.nextClip.track_file))
      ),
      elementAtEnd,
      isLastChapter,
      firstAvailable: isChapterAvailable(firstCh),
      nextAvailable: isChapterAvailable(nextCh),
      activeAvailable: isChapterAvailable(activeChapter),
      sourceLoadedForActive,
      isTransitioning,
    });

    switch (action.kind) {
      case 'restart_book':
        if (firstCh) {
          isFinished = false;
          void loadChapter(firstCh, 0, true, true);
        }
        return;
      case 'advance_next':
        if (nextCh) {
          sleepStoppedChapterFile = '';
          offlineStoppedChapterFile = '';
          pausedAtEndChapterFile = '';
          void loadChapter(nextCh, 0, true, true);
        }
        return;
      case 'advance_next_clip':
        if (nextClipAtEnd) {
          void loadChapter(activeChapter, nextClipAtEnd.offsetMs, true, false);
        }
        return;
      case 'finish_book':
        sleepStoppedChapterFile = '';
        offlineStoppedChapterFile = '';
        pausedAtEndChapterFile = '';
        handleEndOfBook(activeChapter);
        return;
      case 'notify_offline':
        desiredPlaying = false;
        reconcilePlaybackState({ enforceElement: true });
        onNotify(
          action.scope === 'next'
            ? 'Offline — next chapter is not saved on this device.'
            : action.scope === 'clip'
              ? 'Offline — the rest of this chapter is not saved on this device.'
              : 'Offline — audio for this chapter is not saved on this device.',
          true
        );
        return;
      case 'play_during_transition': {
        desiredPlaying = true;
        const targetSec = pendingSeekSec !== null ? pendingSeekSec : currentSec;
        const targetPos = chapterMsToClipPos(activeChapter, targetSec * 1000);
        const desiredTrackSec = targetPos ? targetPos.trackMs / 1000 : targetSec;
        const elTime = Number.isFinite(audioEl.currentTime) ? audioEl.currentTime : 0;
        if ((!audioReady && desiredTrackSec > 0.25) || Math.abs(elTime - desiredTrackSec) > 0.25) {
          armPendingSeekMute();
        }
        startPlaybackRequest();
        reconcilePlaybackState();
        return;
      }
      case 'record_intent_during_transition':
        desiredPlaying = true;
        armPlayBusy();
        reconcilePlaybackState();
        return;
      case 'reload_active':
        isFinished = false;
        void loadChapter(activeChapter, Math.round(currentSec * 1000), true, false);
        return;
      case 'resume_element':
        desiredPlaying = true;
        isFinished = false;
        if (audioEl.paused) {
          startPlaybackRequest();
        }
        reconcilePlaybackState();
        return;
    }
  }

  function pauseAudio() {
    desiredPlaying = false;
    clearPendingSeekMute();
    reconcilePlaybackState({ enforceElement: true });
  }

  function togglePlay() {
    if (desiredPlaying || playing || (audioEl && !audioEl.paused)) {
      pauseAudio();
    } else {
      playAudio();
    }
  }

  function seekToSec(sec: number, commitSave: boolean, markPausedAtBookEnd = false) {
    if (!audioEl || !activeChapter) return;
    if (commitSave) {
      isFinished = false;
      sleepStoppedChapterFile = '';
      offlineStoppedChapterFile = '';
      pausedAtEndChapterFile = markPausedAtBookEnd ? activeChapter.file : '';
      if (isTransitioning) {
        pendingParkAtEnd = markPausedAtBookEnd;
      }
    }

    const maxDur = activeChapterDurationMs() / 1000;
    const clamped = maxDur > 0 ? Math.max(0, Math.min(sec, maxDur)) : Math.max(0, sec);
    const pos = chapterMsToClipPos(activeChapter, clamped * 1000);
    if (!pos) return;

    if (commitSave) hasInteracted = true;

    // Cross-file seek inside a multi-file chapter or after error/unloaded source.
    if (!hasLoadedSrc || pos.clip.track_file !== loadedTrackFile) {
      if (offline.isOffline && !localAudioFiles.has(pos.clip.track_file)) {
        onNotify('Offline — audio for this chapter is not saved on this device.', true);
        return;
      }
      currentSec = clamped;
      if (commitSave) {
        void loadChapter(activeChapter, Math.round(clamped * 1000), desiredPlaying, true, {
          parkAtEnd: markPausedAtBookEnd,
        });
      }
      return;
    }

    activeClipIdx = pos.clipIdx;
    currentSec = clamped;
    if (audioReady && audioEl.readyState >= 1) {
      try {
        const maxTrackSec =
          Number.isFinite(audioEl.duration) && audioEl.duration > 0 ? audioEl.duration : pos.trackMs / 1000;
        audioEl.currentTime = Math.min(pos.trackMs / 1000, maxTrackSec);
      } catch {}
      if (playBusy || busyTimer !== null) {
        busyArmedTrackSec = audioEl.currentTime;
      }
    } else {
      pendingSeekSec = clamped;
    }
    syncMediaSessionPosition(clamped, true);
    if (commitSave) {
      saveProgress(activeChapter.file, Math.round(clamped * 1000), false);
      if (!isTransitioning) captureSettledState();
    }
  }

  function skipSeconds(deltaSec: number) {
    if (!audioEl || !activeChapter || activeIdx < 0) return;
    hasInteracted = true;
    const liveMs = readCurrentPositionMs();
    const target = resolveSkipTarget(
      chapters,
      activeIdx,
      liveMs,
      Math.round(deltaSec * 1000),
      activeChapterDurationMs()
    );
    if (!target) return;

    // Check offline availability BEFORE pausing or mutating playback state.
    if (target.crossedChapter && !isChapterAvailable(target.chapter)) {
      if (deltaSec < 0) {
        seekToSec(0, true, false);
        if (liveMs < 500) {
          onNotify('Offline — previous chapter is not saved on this device.', true);
        }
      } else {
        onNotify('Offline — audio for this chapter is not saved on this device.', true);
      }
      return;
    }

    const wasPlaying = desiredPlaying || playing || !audioEl.paused;

    // Clamping at the end of the book via skip never marks the book finished.
    if (target.clampedAtEnd) {
      if (wasPlaying) {
        pauseAudio();
      }
      if (target.crossedChapter) {
        void loadChapter(target.chapter, target.offsetMs, false, true, { parkAtEnd: true });
      } else {
        seekToSec(target.offsetMs / 1000, true, true);
      }
      return;
    }

    if (target.crossedChapter) {
      void loadChapter(target.chapter, target.offsetMs, wasPlaying, true);
      return;
    }

    seekToSec(target.offsetMs / 1000, true, false);
  }

  function stepChapter(delta: -1 | 1) {
    if (activeIdx < 0) return;
    const next = chapters[activeIdx + delta];
    if (!next) return;
    if (!isChapterAvailable(next)) {
      onNotify('Offline — audio for this chapter is not saved on this device.', true);
      return;
    }
    hasInteracted = true;
    void loadChapter(next, 0, desiredPlaying || playing, true);
  }

  function selectChapterFromList(ch: AlignmentChapter) {
    chaptersOpen = false;
    hasInteracted = true;
    void loadChapter(ch, 0, true, true);
  }

  export async function syncExternalProgress(incoming?: ProgressRow | null) {
    if (!detail || destroyed || desiredPlaying || playing || isScrubbing || isTransitioning) return;
    if (audioEl && !audioEl.paused) return;
    let prog = incoming;
    if (prog === undefined) {
      if (offline.isOffline) return;
      try {
        prog = (await api.getProgress(mountedSlug)).progress;
      } catch {
        return;
      }
    }
    // Re-check after awaiting the fetch so play/scrub/chapter-change started mid-flight wins.
    if (
      destroyed ||
      !detail ||
      desiredPlaying ||
      playing ||
      isScrubbing ||
      isTransitioning ||
      (audioEl && !audioEl.paused)
    ) {
      return;
    }
    if (!prog?.updated_at || !prog.chapter_file) return;
    if (lastProgressUpdatedAt && Date.parse(prog.updated_at) <= Date.parse(lastProgressUpdatedAt)) {
      return;
    }
    const target = chapters.find((c) => c.file === prog!.chapter_file);
    if (!target) return;
    const syncedUpdatedAt = prog.updated_at;
    const syncedFinished = Boolean(prog.finished_at);
    await loadChapter(target, prog.position_ms || 0, false, false, {
      onSettled: () => {
        if (desiredPlaying) return;
        lastProgressUpdatedAt = syncedUpdatedAt;
        if (syncedFinished) {
          isFinished = true;
          captureSettledState();
        }
        onNotify('Synced listening position');
      },
    });
  }

  export function handleJobUpdate(_job: JobRow) {}
  export async function handleChapterRendered(_chapterIndex: number) {}

  async function initPlayer() {
    loading = true;
    loadError = '';
    try {
      await offline.init();
      if (destroyed) return;
      const localRec = await offline.getBookRecord(mountedSlug);
      if (destroyed) return;
      hasOfflineRecord = Boolean(localRec);
      localAudioFiles = new Set(Object.keys(localRec?.audio_files || {}));

      if (!offline.isOffline) {
        try {
          await offline.flushSyncQueue({ slug: mountedSlug }).catch(() => {});
          if (destroyed) return;
          const d = await api.getBook(mountedSlug);
          const al = await api.getAlignment(mountedSlug);
          if (destroyed) return;
          offline.setServerReachable(true);
          detail = d;
          alignment = al;
          if (localRec) {
            await offline.syncCachedBookMetadata(mountedSlug, d, al, localRec.annotations || []);
          }
        } catch (e) {
          if (destroyed) return;
          if (!isNetworkError(e)) throw e;
          offline.setServerReachable(false);
        }
      }

      if (!detail && localRec) {
        detail = localRec.detail;
        alignment = localRec.alignment;
      }
      if (!detail || !alignment || alignment.chapters.length === 0) {
        loadError = offline.isOffline
          ? 'You are offline and this audiobook has not been saved on this device yet.'
          : 'No playable audio chapters found for this book.';
        loading = false;
        return;
      }

      const cblob = await offline.getCoverBlob(mountedSlug);
      if (!destroyed && cblob) {
        coverBlobUrl = URL.createObjectURL(cblob);
      }

      const prog = detail.progress;
      if (prog?.updated_at) lastProgressUpdatedAt = prog.updated_at;
      const hadExplicitChapter = Boolean(initialChapterFile);
      const initial = resolveInitialPlaybackStart(alignment.chapters, initialChapterFile, prog);
      if (initial) {
        activeFile = initial.chapter.file;
        durationSec = (initial.chapter.duration_ms || 0) / 1000;
        currentSec = initial.startMs / 1000;
        lastSavedMS = initial.startMs;
        playingFromOffline =
          hasOfflineRecord && isAlignmentChapterSavedLocally(initial.chapter, localAudioFiles);
        captureSettledState();
      }

      loading = false;
      // Wait a microtask so `<audio bind:this={audioEl}>` mounts
      await Promise.resolve();
      if (!destroyed && initial) {
        const ok = await loadChapter(initial.chapter, initial.startMs, false, false);
        // One-shot explicit chapter URL: strip the chapter file so reloads or iOS PWA
        // evictions resume from saved progress instead of jumping back to 0:00.
        if (
          ok &&
          hadExplicitChapter &&
          !destroyed &&
          typeof window !== 'undefined' &&
          window.history?.replaceState
        ) {
          try {
            window.history.replaceState(
              window.history.state,
              '',
              `#/books/${encodeURIComponent(mountedSlug)}/${explicitPlayerMode ? 'player' : 'listen'}`
            );
          } catch {}
        }
      }
    } catch (e: any) {
      if (destroyed) return;
      loadError = e?.message || 'Could not open audiobook';
      loading = false;
    }
  }

  function isInteractiveFocusTarget(target: EventTarget | null): boolean {
    const el = target instanceof Element ? target : null;
    if (!el) return false;
    return Boolean(
      el.closest(
        'button, a, input, select, textarea, summary, dialog, [role="button"], [role="slider"], [role="switch"], [contenteditable="true"]'
      )
    );
  }

  function handleKeydown(e: KeyboardEvent) {
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
    if (chaptersOpen || speedOpen || sleepOpen) return;
    if (typeof document !== 'undefined' && document.querySelector('dialog[open]')) return;
    if (isInteractiveFocusTarget(e.target) || isInteractiveFocusTarget(document.activeElement)) {
      return;
    }
    if (e.code === 'Space') {
      e.preventDefault();
      togglePlay();
    } else if (e.code === 'ArrowLeft') {
      e.preventDefault();
      skipSeconds(-SKIP_BACK_SECONDS);
    } else if (e.code === 'ArrowRight') {
      e.preventDefault();
      skipSeconds(SKIP_FORWARD_SECONDS);
    }
  }

  async function switchToReadAlong() {
    if (!onSwitchToReader || switchingMode) return;
    switchingMode = true;
    try {
      desiredPlaying = false;
      reconcilePlaybackState({ enforceElement: true });
      if (activeChapter) {
        const liveMs = readCurrentPositionMs();
        await offline
          .saveProgress(mountedSlug, {
            chapter_file: activeChapter.file,
            sentence_id: '',
            position_ms: liveMs,
            finished: isFinished,
          })
          .catch(() => {});
      }
      onSwitchToReader();
    } finally {
      switchingMode = false;
    }
  }

  async function handleSaveOffline() {
    if (offline.isOffline) {
      onNotify('Reconnect to save this book offline.', true);
      return;
    }
    try {
      const rec = await offline.saveBookOffline(mountedSlug, {
        forceRefresh: Boolean(offlineNeedsUpdate),
      });
      if (destroyed) return;
      if (rec) {
        hasOfflineRecord = true;
        localAudioFiles = new Set(Object.keys(rec.audio_files || {}));
        onNotify(`Saved offline (${fmtBytes(rec.total_bytes)})`);
      } else {
        onNotify('Offline download cancelled');
      }
    } catch (e: unknown) {
      if (!destroyed) {
        onNotify(e instanceof Error && e.message ? e.message : 'Offline save failed', true);
      }
    }
  }

  async function performRemoveOffline() {
    try {
      await offline.removeBookOffline(mountedSlug);
      if (destroyed) return;
      hasOfflineRecord = false;
      localAudioFiles = new Set();
      playingFromOffline = false;
      onNotify('Removed offline copy from this device');
    } catch (e: unknown) {
      if (!destroyed) {
        onNotify(e instanceof Error && e.message ? e.message : 'Could not remove offline copy', true);
      }
    }
  }

  function handleBackLink(e: MouseEvent) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    onBack();
  }

  function handleCoverError() {
    if (coverBlobUrl) {
      URL.revokeObjectURL(coverBlobUrl);
      coverBlobUrl = null;
      if (offline.isOffline) coverFailed = true;
    } else {
      coverFailed = true;
    }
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

  onMount(() => {
    void initPlayer();
    window.addEventListener('keydown', handleKeydown);
    if ('mediaSession' in navigator) {
      try {
        navigator.mediaSession.setActionHandler('play', () => playAudio());
        navigator.mediaSession.setActionHandler('pause', () => pauseAudio());
        navigator.mediaSession.setActionHandler('seekbackward', (details) => {
          skipSeconds(-(details?.seekOffset || SKIP_BACK_SECONDS));
        });
        navigator.mediaSession.setActionHandler('seekforward', (details) => {
          skipSeconds(details?.seekOffset || SKIP_FORWARD_SECONDS);
        });
        navigator.mediaSession.setActionHandler('previoustrack', () => stepChapter(-1));
        navigator.mediaSession.setActionHandler('nexttrack', () => stepChapter(1));
        navigator.mediaSession.setActionHandler('seekto', (details) => {
          if (typeof details?.seekTime === 'number') {
            seekToSec(details.seekTime, true);
          }
        });
      } catch {}
    }
  });

  onDestroy(() => {
    destroyed = true;
    cancelAnimationFrame(rafId);
    clearPlayBusy();
    clearPendingSeekMute();
    sleep.destroy();
    window.removeEventListener('keydown', handleKeydown);
    onChromeChange?.({ title: '', chapterCount: 0, chaptersOpen: false, ready: false });

    if ('mediaSession' in navigator) {
      for (const action of MEDIA_ACTIONS) {
        try {
          navigator.mediaSession.setActionHandler(action, null);
        } catch {}
      }
      try {
        navigator.mediaSession.playbackState = 'none';
      } catch {}
    }

    if (!isFinished && !audioEl?.ended && canTrustAudioElement() && activeChapter) {
      const liveMs = readCurrentPositionMs();
      const movedWhileUsing =
        playing || (audioEl && !audioEl.paused) || (hasInteracted && Math.abs(liveMs - lastSavedMS) >= 500);
      if (movedWhileUsing && liveMs > 0) {
        offline
          .saveProgress(mountedSlug, {
            chapter_file: activeChapter.file,
            sentence_id: '',
            position_ms: liveMs,
            finished: false,
          })
          .catch(() => {});
      }
    }
    if (coverBlobUrl) URL.revokeObjectURL(coverBlobUrl);
    for (const url of resolvedBlobs.values()) URL.revokeObjectURL(url);
    resolvedBlobs.clear();
  });
</script>

{#if loading}
  <div class="player-layout" aria-busy="true" aria-label="Loading audiobook">
    <div class="player-stage">
      <div class="player-stage-upper">
        <div class="player-back-desktop player-skeleton-back" aria-hidden="true">
          <Skeleton variant="line" width="short" size="sm" />
        </div>
        <div class="player-cover-slot">
          <Skeleton variant="cover" />
        </div>
        <div class="player-info player-info-skeleton">
          <div class="player-ch-title-slot">
            <Skeleton variant="line" width="title" size="md" />
          </div>
          <Skeleton variant="line" width="short" size="sm" />
          <Skeleton variant="line" width="title" size="sm" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      </div>
      <div class="player-controls-block" aria-hidden="true">
        <div class="player-scrub-skeleton">
          <Skeleton variant="line" width="full" size="sm" />
        </div>
        <div class="player-transport-skeleton">
          <Skeleton variant="line" width="title" size="md" />
        </div>
        <div class="player-extras-skeleton">
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      </div>
    </div>

    <div class="player-chapters-col" aria-hidden="true">
      <div class="player-chapters-head">
        <Skeleton variant="line" width="short" size="md" />
      </div>
      <div class="player-chapters-skeleton">
        {#each [1, 2, 3, 4, 5, 6] as idx (idx)}
          <div class="player-ch-sk-row">
            <Skeleton variant="line" width="full" size="md" />
          </div>
        {/each}
      </div>
    </div>
  </div>
{:else if loadError}
  <section class="player-state-page" aria-label="Audiobook unavailable">
    <span class="player-state-icon" aria-hidden="true">
      <Icon name={offline.isOffline ? 'wifi-off' : 'headphones'} size="lg" />
    </span>
    <h1 class="player-state-title" tabindex="-1">
      {offline.isOffline ? 'Not saved on this device' : 'No playable chapters'}
    </h1>
    <p class="player-state-copy">{loadError}</p>
    <Button variant="secondary" icon="arrow-left" onclick={onBack}>Back to book</Button>
  </section>
{:else if detail && activeChapter}
  <div class="player-layout">
    <section class="player-stage" aria-label="Now playing">
      <div class="player-stage-upper">
        <a
          href={`#/books/${encodeURIComponent(mountedSlug)}`}
          class="player-back-desktop"
          onclick={handleBackLink}
        >
          <Icon name="arrow-left" size="md" />
          <span class="player-back-title">{titleParts.main}</span>
        </a>

        <div class="player-cover-slot">
          <Cover
            src={coverSrc}
            title={titleParts.main}
            author={detail.summary.author}
            size="fluid"
            loading="eager"
            onerror={handleCoverError}
          />
        </div>

        <div class="player-info">
          <h1 class="player-ch-title" tabindex="-1">{activeChapter.title}</h1>
          <p class="player-book-title">{titleParts.main}</p>
          <p class="player-progress-line">
            Chapter {activeIdx + 1} of {chapters.length}{#if bookProgress.remainingMS > 0}{' · '}{fmtDuration(bookProgress.remainingMS)} left{/if}
          </p>
          <p class="player-author-line">{authorNarratorLine}</p>
          {#if isFinished}
            <div class="player-status-line">
              <StatusLine icon="check" text="Finished" />
            </div>
          {:else if playingFromOffline}
            <div class="player-status-line">
              <StatusLine icon="download" text="Playing from this device" />
            </div>
          {/if}
        </div>
      </div>

      <div class="player-controls-block">
        <PlaybackScrubber
          {currentSec}
          {durationSec}
          {playbackRate}
          scrubKey={activeFile}
          onScrubStart={() => {
            isScrubbing = true;
            scrubChapterFile = activeFile;
          }}
          onScrubPreview={(sec) => {
            if (isScrubbing && scrubChapterFile && scrubChapterFile !== activeFile) return;
            seekToSec(sec, false);
          }}
          onScrubCommit={(sec) => {
            const stale = scrubChapterFile !== '' && scrubChapterFile !== activeFile;
            cancelActiveScrub();
            if (stale) return;
            seekToSec(sec, true);
          }}
          onScrubCancel={(restoreSec) => {
            if (!isScrubbing) return;
            const stale = scrubChapterFile !== '' && scrubChapterFile !== activeFile;
            cancelActiveScrub();
            if (stale || !audioEl || !activeChapter) return;
            if (canTrustAudioElement() && Math.abs(currentSec - restoreSec) > 0.05) {
              seekToSec(restoreSec, false);
            } else {
              currentSec = restoreSec;
              if (isTransitioning || !audioReady) {
                pendingSeekSec = restoreSec;
              }
            }
          }}
        />

        <TransportControls
          {playing}
          busy={playBusy}
          backSeconds={SKIP_BACK_SECONDS}
          forwardSeconds={SKIP_FORWARD_SECONDS}
          canPrevChapter={activeIdx > 0}
          canNextChapter={activeIdx >= 0 && activeIdx < chapters.length - 1}
          onPrevChapter={() => stepChapter(-1)}
          onSkipBack={() => skipSeconds(-SKIP_BACK_SECONDS)}
          onTogglePlay={togglePlay}
          onSkipForward={() => skipSeconds(SKIP_FORWARD_SECONDS)}
          onNextChapter={() => stepChapter(1)}
        />

        <div class="player-extras">
          <Button
            variant="ghost"
            icon="gauge"
            onclick={() => (speedOpen = true)}
          >
            Speed · {formatSpeed(playbackRate)}
          </Button>
          <Button
            variant="ghost"
            icon="moon"
            onclick={() => (sleepOpen = true)}
          >
            {sleepButtonLabel}
          </Button>
          {#if canSwitchToReader}
            <Button
              variant="ghost"
              icon="library"
              disabled={switchingMode}
              onclick={() => void switchToReadAlong()}
            >
              Read along
            </Button>
          {/if}
          {#if offline.supported}
            {#if offlineDownload}
              <Button
                variant="ghost"
                icon="download"
                title="Tap to cancel offline download"
                onclick={() => offline.cancelDownload(mountedSlug)}
              >
                Saving {offlineDownloadPct}%
              </Button>
            {:else if offlineInfo && !offlineNeedsUpdate && offlineInfo.status === 'complete'}
              <Button
                variant="ghost"
                icon="check"
                title={`Saved offline (${fmtBytes(offlineInfo.total_bytes)}) — tap to remove`}
                onclick={() => (removeOfflineConfirmOpen = true)}
              >
                Saved offline
              </Button>
            {:else if !offline.isOffline}
              <Button
                variant="ghost"
                icon={offlineNeedsUpdate ? 'refresh' : 'download'}
                onclick={() => void handleSaveOffline()}
              >
                {offlineNeedsUpdate
                  ? 'Update offline'
                  : offlineInfo?.status === 'partial'
                    ? 'Finish saving'
                    : 'Save offline'}
              </Button>
            {/if}
          {/if}
        </div>
      </div>
    </section>

    <section class="player-chapters-col" aria-labelledby="player-chapters-heading">
      <div class="player-chapters-head">
        <h2 id="player-chapters-heading" class="player-chapters-heading">Chapters</h2>
        <span class="player-chapters-count">{chapters.length}</span>
      </div>
      <PlayerChaptersList
        {chapters}
        {activeFile}
        {activeIdx}
        {playing}
        {currentSec}
        {durationSec}
        isOffline={offline.isOffline}
        {hasOfflineRecord}
        savedAudioFiles={localAudioFiles}
        onSelectChapter={selectChapterFromList}
      />
    </section>
  </div>

  <Dialog
    bind:open={chaptersOpen}
    title="Chapters"
    subtitle={`${chapters.length} ${chapters.length === 1 ? 'chapter' : 'chapters'}`}
  >
    <PlayerChaptersList
      {chapters}
      {activeFile}
      {activeIdx}
      {playing}
      {currentSec}
      {durationSec}
      isOffline={offline.isOffline}
      {hasOfflineRecord}
      savedAudioFiles={localAudioFiles}
      scrollTrigger={chaptersScrollTrigger}
      stickyFilter
      onSelectChapter={selectChapterFromList}
    />
  </Dialog>

  <SpeedSheet
    bind:open={speedOpen}
    rate={playbackRate}
    onSelect={(rate) => (playbackRate = rate)}
  />

  <SleepSheet
    bind:open={sleepOpen}
    mode={sleep.mode}
    remainingSec={sleep.remainingSec}
    showExtend={true}
    onOff={() => sleep.clear(true)}
    onMinutes={(mins) => sleep.setMinutes(mins)}
    onEndOfChapter={() => sleep.setEndOfChapter()}
    onExtend={(mins) => sleep.extend(mins)}
  />

  <ConfirmDialog
    bind:open={removeOfflineConfirmOpen}
    title="Remove offline copy?"
    message="This removes the downloaded audiobook files from this device. Your listening position stays saved."
    confirmLabel="Remove"
    tone="danger"
    onconfirm={performRemoveOffline}
  />
{/if}

<audio
  bind:this={audioEl}
  preload="metadata"
  onloadstart={() => {
    ignoringSwapPause = false;
  }}
  onplay={() => {
    if (destroyed) return;
    ignoringSwapPause = false;
    if (isTransitioning && !desiredPlaying) {
      reconcilePlaybackState({ enforceElement: true });
      return;
    }
    desiredPlaying = true;
    isFinished = false;
    pausedAtEndChapterFile = '';
    reconcilePlaybackState();
    syncMediaSessionPosition(undefined, true);
  }}
  onplaying={() => {
    ignoringSwapPause = false;
    clearPlayBusy();
    reconcilePlaybackState();
  }}
  oncanplay={() => {
    if (desiredPlaying && audioEl && !audioEl.paused) clearPlayBusy();
  }}
  onwaiting={() => {
    if (desiredPlaying || (audioEl && !audioEl.paused)) armPlayBusy();
  }}
  onpause={() => {
    if (destroyed) return;
    if (ignoringSwapPause) {
      ignoringSwapPause = false;
    } else if (!audioEl?.ended) {
      desiredPlaying = false;
      clearPendingSeekMute();
    }
    // Never skip bookkeeping during transitions — only skip saving.
    reconcilePlaybackState();
    if (!isTransitioning && !isFinished && !audioEl?.ended && canTrustAudioElement() && activeChapter) {
      const liveMs = readCurrentPositionMs();
      currentSec = liveMs / 1000;
      saveProgress(activeChapter.file, liveMs, false);
      captureSettledState();
      syncMediaSessionPosition(currentSec, true);
    }
  }}
  ontimeupdate={() => {
    // Authoritative clock tick: runs even when rAF is paused (locked screen / hidden tab).
    handlePlaybackClockTick(false);
  }}
  onloadedmetadata={() => {
    if (
      audioEl &&
      !isTransitioning &&
      !chapterUsesClipOffsets(activeChapter) &&
      chapterMatchesTrackFile(activeChapter, loadedTrackFile) &&
      Number.isFinite(audioEl.duration) &&
      audioEl.duration > 0
    ) {
      durationSec = audioEl.duration;
      syncMediaSessionPosition(undefined, true);
    }
  }}
  onerror={() => {
    if (destroyed) return;
    // Ignore stale error events if a newer chapter load is already in flight.
    if (loadedAudioSeq !== loadSeq) return;
    const hadSrc = hasLoadedSrc;
    ignoringSwapPause = false;
    clearPendingSeekMute();
    desiredPlaying = false;
    isTransitioning = false;
    hasLoadedSrc = false;
    audioReady = false;
    loadedTrackFile = '';
    pendingSeekSec = null;
    pendingParkAtEnd = false;
    reconcilePlaybackState({ enforceElement: true });
    if (hadSrc) {
      audioRev = Date.now();
      onNotify(
        offline.isOffline
          ? 'Offline — could not play local chapter audio.'
          : 'Audio failed to load — tap Play to retry.',
        true
      );
    }
  }}
  onended={() => {
    if (isTransitioning || isFinished) return;
    if (sleepStoppedChapterFile && sleepStoppedChapterFile === activeFile) return;
    if (offlineStoppedChapterFile && offlineStoppedChapterFile === activeFile) return;
    if (pausedAtEndChapterFile && pausedAtEndChapterFile === activeFile) return;
    cancelActiveScrub();
    cancelAnimationFrame(rafId);
    if (activeChapter && chapterUsesClipOffsets(activeChapter)) {
      const clips = getChapterClips(activeChapter);
      if (activeClipIdx + 1 < clips.length) {
        const nextClip = clips[activeClipIdx + 1];
        if (offline.isOffline && !localAudioFiles.has(nextClip.track_file)) {
          handleOfflineClipUnavailable(activeChapter, nextClip.chapter_offset_ms);
          return;
        }
        void loadChapter(activeChapter, nextClip.chapter_offset_ms, desiredPlaying, false);
        return;
      }
    }
    handleChapterComplete();
  }}
></audio>

<style>
  .player-state-page {
    padding: var(--space-10) 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .player-state-icon {
    color: var(--color-ink-tertiary);
    display: inline-flex;
  }

  .player-state-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .player-state-copy {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  /* Phones: fill viewport below TopBar so controls anchor to the bottom within thumb reach,
     while the cover scales cleanly between hero-sm and hero-lg in the remaining space. */
  .player-layout {
    min-height: calc(100dvh - var(--topbar-height) - var(--border-hairline) - env(safe-area-inset-top, 0px));
    padding-top: var(--space-4);
    padding-bottom: calc(var(--space-5) + env(safe-area-inset-bottom, 0px));
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  :global(html.ios-standalone) .player-layout {
    min-height: calc(
      100dvh - var(--topbar-height) - var(--border-hairline) - var(--space-8) - env(safe-area-inset-top, 0px)
    );
  }

  .player-stage {
    flex: 1 0 auto;
    width: 100%;
    max-width: var(--dialog-max-w);
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-4);
    min-width: 0;
  }

  .player-stage-upper {
    flex: 1 1 auto;
    width: 100%;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--space-4);
    min-width: 0;
  }

  .player-back-desktop {
    display: none;
    align-items: center;
    gap: var(--space-2);
    align-self: flex-start;
    min-height: var(--tap-min);
    max-width: 100%;
    padding: 0 var(--space-2);
    margin-left: calc(var(--space-2) * -1);
    border-radius: var(--radius-md);
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    text-decoration: none;
    touch-action: manipulation;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out);
  }

  .player-back-desktop:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .player-back-title {
    min-width: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .player-skeleton-back {
    width: var(--cover-min-w);
  }

  /* Cover scales to available vertical space between hero-sm (92px) and hero-lg (212px)
     so 320x700 fits with zero scrolling and taller phones showcase the artwork generously. */
  .player-cover-slot {
    width: clamp(
      var(--cover-hero-sm),
      calc((100dvh - var(--topbar-height) - var(--space-14) * 7) * 2 / 3),
      var(--cover-hero-lg)
    );
    flex-shrink: 0;
  }

  .player-info {
    width: 100%;
    min-height: calc(
      var(--text-lg) * var(--leading-tight) * 2 +
      var(--text-sm) * var(--leading-snug) +
      var(--text-xs) * var(--leading-snug) * 2 +
      var(--space-1) * 3
    );
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: var(--space-1);
    min-width: 0;
  }

  .player-info-skeleton {
    gap: var(--space-2);
  }

  .player-ch-title,
  .player-ch-title-slot {
    margin: 0;
    width: 100%;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
    display: -webkit-box;
    line-clamp: 2;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    text-wrap: balance;
  }

  .player-ch-title-slot {
    display: flex;
    align-items: center;
    justify-content: center;
  }

  .player-book-title {
    margin: 0;
    max-width: 100%;
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .player-progress-line {
    margin: 0;
    max-width: 100%;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .player-author-line {
    margin: 0;
    max-width: 100%;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .player-status-line {
    margin-top: var(--space-1);
  }

  .player-controls-block {
    flex-shrink: 0;
    width: 100%;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--space-3);
  }

  .player-extras {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .player-scrub-skeleton {
    width: 100%;
    min-height: var(--tap-min);
    display: flex;
    align-items: center;
  }

  .player-transport-skeleton {
    width: 100%;
    min-height: var(--space-14);
    display: flex;
    align-items: center;
    justify-content: center;
  }

  .player-extras-skeleton {
    width: 100%;
    min-height: var(--tap-min);
    display: flex;
    align-items: center;
    justify-content: center;
  }

  .player-chapters-col {
    display: none;
    min-width: 0;
  }

  .player-chapters-head {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
    margin-bottom: var(--space-3);
  }

  .player-chapters-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .player-chapters-count {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .player-chapters-skeleton {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .player-ch-sk-row {
    min-height: var(--tap-min);
    display: flex;
    align-items: center;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  /* Portrait tablets (640px–959px): let the cover grow up to ~300px so tall screens stay balanced. */
  @media (min-width: 640px) {
    .player-cover-slot {
      width: clamp(
        var(--cover-hero-sm),
        calc((100dvh - var(--topbar-height) - var(--space-14) * 7) * 2 / 3),
        calc(var(--sidebar-width) - var(--space-5))
      );
    }
  }

  /* Phone landscape (car-mount case): two columns inside left/right safe areas, zero scrolling. */
  @media (orientation: landscape) and (max-height: 500px) {
    .player-layout {
      padding-top: var(--space-3);
      padding-bottom: calc(var(--space-3) + env(safe-area-inset-bottom, 0px));
      padding-left: env(safe-area-inset-left, 0px);
      padding-right: env(safe-area-inset-right, 0px);
    }

    .player-stage {
      max-width: none;
      display: grid;
      grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
      column-gap: var(--space-6);
      align-items: center;
    }

    .player-stage-upper {
      flex-direction: row;
      align-items: center;
      justify-content: flex-start;
      gap: var(--space-4);
    }

    .player-cover-slot {
      width: clamp(var(--cover-hero-sm), 32%, var(--cover-min-w));
    }

    .player-info {
      min-height: 0;
      flex: 1 1 auto;
      align-items: flex-start;
      text-align: left;
    }

    .player-ch-title-slot {
      justify-content: flex-start;
    }

    .player-controls-block {
      justify-content: center;
    }
  }

  @media (min-width: 960px) {
    /* Same editorial two-column split as BookScreen: sticky 320px left, 56px gutter, chapters right */
    .player-layout {
      min-height: 0;
      display: grid;
      grid-template-columns: var(--sidebar-width) minmax(0, 1fr);
      column-gap: var(--space-14);
      align-items: start;
      padding-top: var(--space-8);
      padding-bottom: var(--space-10);
    }

    .player-stage {
      flex: initial;
      position: sticky;
      top: calc(var(--topbar-height) + var(--space-6));
      max-width: none;
      margin: 0;
      align-items: flex-start;
      justify-content: flex-start;
    }

    .player-stage-upper {
      flex: 0 0 auto;
      align-items: flex-start;
      justify-content: flex-start;
    }

    .player-back-desktop {
      display: inline-flex;
    }

    .player-cover-slot {
      width: var(--cover-hero-lg);
    }

    .player-info {
      align-items: flex-start;
      text-align: left;
    }

    .player-ch-title-slot {
      justify-content: flex-start;
    }

    .player-chapters-col {
      display: block;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .player-back-desktop:hover {
      color: var(--color-ink);
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .player-back-desktop {
      transition-duration: 0.01ms;
    }
  }
</style>
