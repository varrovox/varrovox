<script lang="ts">
  import { onDestroy, onMount, tick, untrack } from 'svelte';
  import 'foliate-js/view.js';
  import {
    api,
    isNetworkError,
    type AlignmentChapter,
    type AlignmentFile,
    type AlignmentSegment,
    type AlignmentTrack,
    type AnnotationRow,
    type BookDetail,
    type ChapterStatus,
    type JobRow,
    type ProgressRow,
  } from '../lib/api';
  import {
    chapterMsToClipPos,
    chapterUsesClipOffsets,
    getChapterClips,
    trackPosToChapterMs,
  } from '../lib/audioClips';
  import {
    loadBookOfflineFirst,
    removeBookOfflineWithFeedback,
    saveBookOfflineWithFeedback,
  } from '../lib/bookLoader';
  import { covers } from '../lib/covers.svelte';
  import { hasOpenDialog, installPointerFocusTracking, isKeyboardFocusedControl } from '../lib/focus';
  import { displayBookTitle, fmtClock, isImportedBook } from '../lib/format';
  import { offline } from '../lib/offline.svelte';
  import {
    createAudioTrackCache,
    createMediaSessionController,
    createPlayBusyTracker,
    getProtectedTracks,
    isTextOrRangeTarget,
    preloadNextChapterTracks,
    saveAudioProgress,
    stripOneShotChapterFromUrl,
    syncExternalProgressState,
    type ResolvedTrackAudio,
  } from '../lib/playback.svelte';
  import {
    PROGRESS_SAVE_INTERVAL_MS,
    SKIP_BACK_SECONDS,
    SKIP_FORWARD_SECONDS,
    formatSpeed,
    loadSharedPlaybackSpeed,
    saveSharedPlaybackSpeed,
  } from '../lib/player';
  import {
    findSegmentAtTime,
    formatRemainingClock,
    HIGHLIGHT_LEAD_MS,
    readingSentenceId,
    resolveReaderTogglePlay,
    sanitizeExternalLinkUrl,
    seekStartMSForSeg,
    targetPageForWrappedSpan,
  } from '../lib/readerSync';
  import {
    classifyTapZone,
    computeFoliateLayoutAttrs,
    resolveReaderTapAction,
    type TapZone,
  } from '../lib/readerChrome';
  import {
    LEGACY_READER_PREFS_KEY,
    READER_PREFS_KEY,
    buildReaderContentCSS,
    defaultReaderPrefs,
    normalizeReaderPrefs,
    readContentPaletteFromStyle,
    themeScopeClass,
    type ReaderPrefs,
  } from '../lib/readerTheme';
  import { openRemoteEPUB, type EPUBManifest } from '../lib/remoteEpub';
  import {
    buildBookSharePayload,
    preferNativeShare,
    shareActionIcon,
    shareLink,
  } from '../lib/share';
  import { createSleepTimer } from '../lib/sleepTimer.svelte';
  import { Button, ConfirmDialog, Dialog, Icon, IconButton, StatusLine } from '../lib/ui';
  import PlaybackScrubber from './playback/PlaybackScrubber.svelte';
  import PlayerChaptersList, { type PlayerChapterItem } from './playback/PlayerChaptersList.svelte';
  import SleepSheet from './playback/SleepSheet.svelte';
  import SpeedSheet from './playback/SpeedSheet.svelte';
  import TransportControls from './playback/TransportControls.svelte';
  import QuickFixDialog from './pronunciation/QuickFixDialog.svelte';
  import AnnotationsDrawer from './AnnotationsDrawer.svelte';
  import {
    createGoToQueue,
    extractFirstVisibleSpan,
    isRendererDocMidParse,
    measureSelectedSentence,
    pruneDetachedDocs,
    registerSearchOutlineColorProvider,
    scrollElementIntoFoliateViewport,
  } from './reader/foliateController';
  import ReaderMoreSheet from './reader/ReaderMoreSheet.svelte';
  import ReaderNoteDialog from './reader/ReaderNoteDialog.svelte';
  import ReaderSearchDialog from './reader/ReaderSearchDialog.svelte';
  import ReaderSettingsSheet from './reader/ReaderSettingsSheet.svelte';

  let {
    slug,
    initialChapterFile = '',
    isAdmin = false,
    currentUserId = 'default',
    onBack,
    onSwitchToPlayer,
    onNotify,
  }: {
    slug: string;
    initialChapterFile?: string;
    isAdmin?: boolean;
    currentUserId?: string;
    onBack: () => void;
    onSwitchToPlayer?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  } = $props();

  // The book this instance was mounted for. App.svelte remounts the reader per book, and
  // while the old instance tears down its `slug` prop already names the next book (a playing
  // <audio> fires `pause` as it leaves the DOM), so writes must not read the live prop.
  const mountedSlug = untrack(() => slug);

  function parseSegId(segId: string): { spine: number; seq: number } | null {
    const m = /^p(\d+)-s(\d+)/.exec(segId);
    return m ? { spine: parseInt(m[1], 10), seq: parseInt(m[2], 10) } : null;
  }

  function parseSpineFromSegId(segId: string): number {
    return parseSegId(segId)?.spine ?? -1;
  }

  function loadPrefs(): ReaderPrefs {
    let base = defaultReaderPrefs();
    try {
      const raw =
        localStorage.getItem(READER_PREFS_KEY) ?? localStorage.getItem(LEGACY_READER_PREFS_KEY);
      if (raw) base = normalizeReaderPrefs(JSON.parse(raw));
    } catch {}
    return { ...base, playbackRate: loadSharedPlaybackSpeed() };
  }

  let prefs = $state<ReaderPrefs>(loadPrefs());
  let systemSchemeVersion = $state(0);
  let themeClass = $derived(themeScopeClass(prefs.theme));
  let detail = $state<BookDetail | null>(null);
  let alignment = $state<AlignmentFile | null>(null);
  let annotations = $state<AnnotationRow[]>([]);
  let loading = $state(true);
  let positionRestored = $state(false);
  let loadingLabel = $state('Opening segmented EPUB…');
  let loadError = $state('');
  let offlineError = $state('');
  let prepareWaiter: { jobId: string; resolve: () => void; reject: (err: Error) => void } | null = null;

  let viewEl = $state<any>(null);
  let loadedDocs = new Map<number, Document>();
  let visibleSpineIndex = $state<number>(-1);
  let visibleSegId = $state<string>('');
  let visibleQuote = $state<string>('');
  let bookFraction = $state<number>(-1);
  let canGoBack = $state<boolean>(false);
  let suppressRelocateUntil = 0;
  let chromeHidden = $state(true);
  let lastChromeLocKey = '';
  let chromeTapLockUntil = 0;
  let lastTouchTapAt = 0;
  let suppressClickUntil = 0;
  let shellEl = $state<HTMLDivElement | null>(null);
  let topBarEl = $state<HTMLElement | null>(null);
  let stageEl = $state<HTMLDivElement | null>(null);
  let transportEl = $state<HTMLElement | null>(null);

  let audioEl = $state<HTMLAudioElement | null>(null);
  let audioChapterFile = $state<string>('');
  let audioRev = $state<number>(Date.now());
  let playing = $state(false);
  let currentSec = $state(0);
  let durationSec = $state(0);
  let activeSegId = $state<string>('');
  let rafId = 0;
  let lastSavedMS = 0;
  let lastSegIdx = -1;
  let lastHighlightEl: WeakRef<Element> | null = null;
  let activeSpanWraps = false;
  let activeSpanTurnedPage = -1;
  let seekGuard = { segId: '', until: 0 };
  let navGuard = { spine: -1, until: 0 };
  let cleanupAudioReady: (() => void) | null = null;
  let progressSaveTimer: ReturnType<typeof setTimeout> | null = null;
  let pendingProgress: { chFile: string; segId: string; posMS: number } | null = null;
  let lastProgressUpdatedAt = '';
  let inFlightProgressSaves = 0;

  const sleepTimer = createSleepTimer({
    isPlaying: () => playing,
    onVolume: (v) => {
      if (audioEl) audioEl.volume = v;
    },
    onExpire: () => {
      audioEl?.pause();
    },
    onNotify: (msg) => onNotify(msg),
  });

  const playBusyTracker = createPlayBusyTracker({
    getAudioEl: () => audioEl,
    shouldShowBusy: () =>
      Boolean(playing || isClipTransitioning || (audioEl && audioEl.readyState < 3 && !audioEl.paused)),
  });

  let searchOpen = $state(false);
  let searchOutlineColor = '#16171a';
  const unregisterSearchOutlineColor = registerSearchOutlineColorProvider(() => searchOutlineColor);
  let lastAppliedReaderCSS = '';
  let pendingStyleApply = false;
  let rendererLoadWaiters: Array<() => void> = [];

  let localAudioFiles = $state<Set<string>>(new Set());
  let playingFromOffline = $state(false);
  let usingOfflineEpub = $state(false);
  let destroyed = false;
  let epubAbort: AbortController | null = null;
  let audioLoadSeq = 0;
  let currentLoadedSrc = '';
  let currentTrackFile = '';
  let currentClipIndex = 0;
  let isClipTransitioning = false;
  let isBookFinished = false;
  let chapterEndedAwaitingNext = false;
  let isScrubbing = false;
  let wasPlayingBeforeScrub = false;
  let pendingTrackSeekSec: number | null = null;

  const trackCache = createAudioTrackCache({
    getSlug: () => mountedSlug,
    getAudioRev: () => audioRev,
    getTrackMeta: (fname) => trackMetaByFile.get(fname),
    getProtectedFiles: () => {
      const chs: Array<AlignmentChapter | null | undefined> = [
        activeAudioChapter,
        visibleChapter?.file ? alignByFile.get(visibleChapter.file) : null,
      ];
      if (audioChapterFile && detail?.chapters) {
        const idx = detail.chapters.findIndex((c) => c.file === audioChapterFile);
        const next = idx >= 0 ? detail.chapters[idx + 1] : null;
        if (next) chs.push(alignByFile.get(next.file));
      }
      return getProtectedTracks(chs, [currentTrackFile]);
    },
    getCurrentLoadedSrc: () => currentLoadedSrc,
    onLocalFileDiscovered: (fname) => {
      if (!localAudioFiles.has(fname)) {
        const next = new Set(localAudioFiles);
        next.add(fname);
        localAudioFiles = next;
      }
    },
  });

  const mediaSession = createMediaSessionController({
    onPlay: () => togglePlay(),
    onPause: () => audioEl?.pause(),
    onSeekBackward: (sec) => seekToSec(getCurrentChapterMs() / 1000 - sec),
    onSeekForward: (sec) => seekToSec(getCurrentChapterMs() / 1000 + sec),
    onPrevTrack: () => stepChapter(-1),
    onNextTrack: () => stepChapter(1),
    onSeekTo: (sec) => seekToSec(sec),
  });

  const goToQueue = createGoToQueue({
    getViewEl: () => viewEl,
    isDestroyed: () => destroyed,
    waitForRendererBodyReady,
    onAudioFollowStart: (spineIndex) => {
      suppressRelocateUntil = Date.now() + 900;
      navGuard = { spine: spineIndex, until: Math.max(navGuard.until, Date.now() + 900) };
    },
    onSettled: (spineIndex, segId) => {
      visibleSpineIndex = spineIndex;
      if (segId) {
        visibleSegId = segId;
      } else {
        const firstSpan = loadedDocs.get(spineIndex)?.querySelector('span[id^="p"]');
        visibleSegId = firstSpan?.id || '';
        visibleQuote = firstSpan?.textContent?.trim() || '';
      }
    },
  });

  let tocOpen = $state(false);
  let tocScrollTrigger = $state(0);
  let annOpen = $state(false);
  let settingsOpen = $state(false);
  let moreOpen = $state(false);
  let speedOpen = $state(false);
  let sleepOpen = $state(false);
  let removeOfflineConfirmOpen = $state(false);
  let noteOpen = $state(false);
  let noteTarget = $state<{ id: string; text: string; chapterFile: string; existingId: string | null } | null>(null);
  let noteDraft = $state('');
  let noteSaving = $state(false);
  let switchingToPlayer = $state(false);
  let selectedSeg = $state<{ id: string; text: string; spineIndex: number; place: 'bottom' | 'top' } | null>(null);

  function syncSelectedBarWithViewport() {
    if (!selectedSeg) return;
    const doc = loadedDocs.get(selectedSeg.spineIndex) || null;
    const span = doc?.getElementById(selectedSeg.id) || null;
    const res = measureSelectedSentence(viewEl?.renderer, stageEl, span, doc, selectedSeg.spineIndex);
    if (!res.visible) {
      selectedSeg = null;
      return;
    }
    if (res.place !== selectedSeg.place) {
      selectedSeg = { ...selectedSeg, place: res.place };
    }
  }

  let bookPct = $derived(bookFraction >= 0 ? Math.min(100, Math.max(0, Math.round(bookFraction * 100))) : -1);

  async function jumpToSearchCfi(cfi: string) {
    try {
      await viewEl?.goTo?.(cfi);
      canGoBack = Boolean(viewEl?.history?.canGoBack);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not jump to search match', true);
    }
  }

  let fixOpen = $state(false);
  let fixSegId = $state('');
  let fixDisplayText = $state('');
  let fixChapterFile = $state('');
  let fixChapterIndex = $state(0);

  let synthState = $state<{ chapterIndex: number; title: string; percent: number; jobId?: string } | null>(null);
  let pendingPlay = $state<{ chapterIndex: number; segId: string; renderRest: boolean } | null>(null);
  let pendingHotSwap = $state<{ chapterIndex: number; segId: string; resume: boolean } | null>(null);
  let readyTapToPlay = $state<{ chapterFile: string; startMS: number } | null>(null);
  let renderRestAfter = $state(false);
  let isChromeHidden = $derived(chromeHidden && !loadError && !synthState && !readyTapToPlay);

  $effect(() => {
    if (!isChromeHidden) return;
    if (typeof document === 'undefined') return;
    const active = document.activeElement as HTMLElement | null;
    if (
      active &&
      (topBarEl?.contains(active) ||
        transportEl?.contains(active) ||
        active.classList.contains('page-edge'))
    ) {
      stageEl?.focus({ preventScroll: true });
    }
  });

  // Persist prefs without forcing foliate-js layout reflow when only playbackRate/autoFollow changes
  $effect(() => {
    try {
      localStorage.setItem(READER_PREFS_KEY, JSON.stringify(prefs));
    } catch {}
  });
  $effect(() => {
    prefs.theme;
    prefs.flow;
    prefs.font;
    prefs.margins;
    prefs.spread;
    prefs.fontSize;
    prefs.lineHeight;
    systemSchemeVersion;
    applyRendererStyle();
  });
  $effect(() => {
    const scope = themeClass;
    const root = document.documentElement;
    root.classList.remove('theme-light', 'theme-sepia', 'theme-dark');
    let meta: HTMLMetaElement | null = null;
    if (scope) {
      root.classList.add(scope);
      const bg = getComputedStyle(root).getPropertyValue('--color-bg').trim();
      if (bg) {
        meta = document.createElement('meta');
        meta.name = 'theme-color';
        meta.content = bg;
        const firstThemeMeta = document.head.querySelector('meta[name="theme-color"]');
        document.head.insertBefore(meta, firstThemeMeta);
      }
    }
    return () => {
      if (scope) root.classList.remove(scope);
      meta?.remove();
    };
  });
  $effect(() => {
    const rate = saveSharedPlaybackSpeed(prefs.playbackRate);
    if (audioEl) {
      audioEl.playbackRate = rate;
      syncMediaSessionPosition(true);
    }
  });

  let isImported = $derived(
    Boolean(
      isImportedBook(detail?.summary) ||
        isImportedBook(detail?.config) ||
        alignment?.source === 'imported' ||
        alignment?.source === 'external'
    )
  );

  let alignByFile = $derived.by(() => {
    const m = new Map<string, AlignmentChapter>();
    for (const ch of alignment?.chapters || []) m.set(ch.file, ch);
    return m;
  });

  function findNextAlignedChapter(fromIdx: number, delta: 1 | -1 = 1): ChapterStatus | null {
    const chs = detail?.chapters || [];
    for (let i = fromIdx + delta; i >= 0 && i < chs.length; i += delta) {
      if (alignByFile.has(chs[i].file)) return chs[i];
    }
    return null;
  }

  let segLookup = $derived.by(() => {
    const m = new Map<string, { chapter: AlignmentChapter; seg: AlignmentSegment & { id: string } }>();
    for (const ch of alignment?.chapters || []) {
      for (const seg of ch.segments) {
        if (seg.id) m.set(seg.id, { chapter: ch, seg: seg as AlignmentSegment & { id: string } });
      }
    }
    return m;
  });

  let chapterBySpine = $derived.by(() => {
    const m = new Map<number, ChapterStatus>();
    for (const ch of detail?.chapters || []) {
      for (const sp of ch.spine_indices || []) {
        if (!m.has(sp)) m.set(sp, ch);
      }
    }
    return m;
  });

  function chapterForLoc(spineIndex: number, segId?: string): ChapterStatus | null {
    const chs = detail?.chapters || [];
    if (segId) {
      const renderedHit = segLookup.get(segId);
      if (renderedHit) {
        const byFile = chs.find((c) => c.file === renderedHit.chapter.file);
        if (byFile) return byFile;
      }
      const parsed = parseSegId(segId);
      if (parsed) {
        const { spine: sp, seq } = parsed;
        for (const ch of chs) {
          for (const r of ch.seg_ranges || []) {
            if (r.spine === sp && seq >= r.first_seq && seq <= r.last_seq) return ch;
          }
        }
        const onSpine = chs.filter((c) => c.spine_indices?.includes(sp));
        if (onSpine.length === 1) return onSpine[0];
        if (onSpine.length > 1) {
          let best = onSpine[0];
          for (const ch of onSpine) {
            const r = ch.seg_ranges?.find((x) => x.spine === sp);
            if (r && r.first_seq <= seq) best = ch;
          }
          return best;
        }
      }
    }
    if (spineIndex >= 0) {
      return chapterBySpine.get(spineIndex) || null;
    }
    return null;
  }

  let activeAudioChapter = $derived<AlignmentChapter | null>(
    (audioChapterFile ? alignByFile.get(audioChapterFile) : null) || null
  );

  let trackMetaByFile = $derived.by(() => {
    const m = new Map<string, AlignmentTrack>();
    for (const t of alignment?.tracks || []) m.set(t.file, t);
    return m;
  });

  let visibleChapter = $derived<ChapterStatus | null>(
    chapterForLoc(visibleSpineIndex, visibleSegId) ||
      (audioChapterFile ? detail?.chapters.find((c) => c.file === audioChapterFile) || null : null) ||
      detail?.chapters[0] ||
      null
  );

  let visibleChapterIdx = $derived.by(() => {
    const chs = detail?.chapters || [];
    const curFile = visibleChapter?.file || audioChapterFile;
    return curFile ? chs.findIndex((c) => c.file === curFile) : -1;
  });
  let hasPrevChapter = $derived(visibleChapterIdx > 0);
  let hasNextChapter = $derived(
    visibleChapterIdx >= 0 && visibleChapterIdx + 1 < (detail?.chapters.length || 0)
  );
  let hasAnyAudio = $derived(
    Boolean((alignment?.chapters?.length || 0) > 0 || (detail?.summary.rendered_chapters || 0) > 0)
  );
  let showTextOnlyFooter = $derived(
    Boolean(!hasAnyAudio && !synthState && !readyTapToPlay && !loading)
  );
  let needsGenerate = $derived(
    Boolean(!playing && !isImported && visibleChapter && !visibleChapter.rendered)
  );
  let audioProgressPct = $derived(
    durationSec > 0 ? Math.min(100, Math.max(0, (currentSec / durationSec) * 100)) : 0
  );
  let quietChapterLabel = $derived(visibleChapter?.title || readerBookTitle() || '');
  let quietRemainingText = $derived(
    playing && durationSec > 0 ? formatRemainingClock(currentSec, durationSec, prefs.playbackRate) : ''
  );
  let quietReadingPosText = $derived.by(() => {
    if (bookPct >= 0) return `${bookPct}%`;
    if (visibleChapter && detail?.chapters.length) {
      return `${visibleChapter.index}/${detail.chapters.length}`;
    }
    return '';
  });

  let openFlagsCount = $derived(
    annotations.filter((a) => a.kind === 'pronunciation_flag' && !a.resolved).length
  );
  let notesAriaLabel = $derived.by(() => {
    const total = annotations.length;
    if (total === 0) return 'Notes and bookmarks';
    const savedPart = `${total} saved`;
    if (openFlagsCount > 0) {
      return `Notes and bookmarks (${savedPart}, ${openFlagsCount} open ${openFlagsCount === 1 ? 'flag' : 'flags'})`;
    }
    return `Notes and bookmarks (${savedPart})`;
  });

  let tocChapters = $derived(detail?.chapters || []);
  let tocItems = $derived.by<readonly PlayerChapterItem[]>(() =>
    tocChapters.map((ch, i) => {
      const chFiles = trackFilesForChapter(ch.file);
      const chSaved = chFiles.length > 0 && chFiles.every((f) => localAudioFiles.has(f));
      const chAlign = alignByFile.get(ch.file);
      const durSec =
        chAlign && chAlign.duration_ms > 0 ? chAlign.duration_ms / 1000 : (ch.duration_ms || 0) / 1000;
      const isCurrent = visibleChapter?.file === ch.file;
      const hasActiveAudio = isCurrent && audioChapterFile === ch.file && durationSec > 0;
      return {
        file: ch.file,
        index: ch.index,
        title: ch.title,
        durationText: durSec > 0 ? fmtClock(durSec) : ch.rendered ? '' : 'Text only',
        monoDuration: durSec > 0,
        current: isCurrent,
        earlier: visibleChapterIdx >= 0 && i < visibleChapterIdx,
        stateLine: isCurrent
          ? hasActiveAudio
            ? playing
              ? `Playing · ${fmtClock(currentSec)} of ${fmtClock(durationSec)}`
              : `Paused at ${fmtClock(currentSec)} of ${fmtClock(durationSec)}`
            : 'Current chapter'
          : '',
        progressPct: hasActiveAudio ? Math.round((currentSec / durationSec) * 100) : 0,
        savedLocally: chSaved,
        unavailableText: ch.rendered && offline.isOffline && !chSaved ? 'Not saved' : '',
        onSelect: () => {
          tocOpen = false;
          if (ch.spine_indices?.length) goToChapter(ch);
          if (alignByFile.has(ch.file) && isChapterPlayable(ch.file)) {
            prepareOrPlayChapter(ch.file, 0, { autoPlay: playing });
          }
        },
      };
    })
  );

  let currentSentenceId = $derived(readingSentenceId(playing, activeSegId, visibleSegId));

  let currentBookmark = $derived(
    currentSentenceId
      ? annotations.find((a) => a.kind === 'bookmark' && a.sentence_id === currentSentenceId) || null
      : null
  );

  let selectedHighlight = $derived(
    selectedSeg
      ? annotations.find((a) => a.kind === 'highlight' && a.sentence_id === selectedSeg!.id) || null
      : null
  );

  let selectedBookmark = $derived(
    selectedSeg
      ? annotations.find((a) => a.kind === 'bookmark' && a.sentence_id === selectedSeg!.id) || null
      : null
  );

  let selectedNoteOwner = $derived(selectedHighlight || selectedBookmark || null);

  let selectedChapterUnrendered = $derived.by(() => {
    if (!selectedSeg || isImported) return false;
    const ch = chapterForLoc(selectedSeg.spineIndex, selectedSeg.id) || visibleChapter;
    return Boolean(ch && !ch.rendered);
  });

  let offlineInfo = $derived(offline.savedBooks[mountedSlug] || null);
  let offlineDownload = $derived(offline.activeDownloads[mountedSlug] || null);
  let offlineNeedsUpdate = $derived(detail ? offline.needsUpdate(detail.summary) : false);

  function audioFilenameForChapter(chFile: string, localMS = 0): string {
    const ch = alignByFile.get(chFile);
    if (!ch) return '';
    const pos = chapterMsToClipPos(ch, localMS);
    if (pos?.clip.track_file) return pos.clip.track_file;
    if (!ch.audio) return '';
    return ch.audio.split('/').pop() || '';
  }

  function trackFilesForChapter(chFile: string): string[] {
    const ch = alignByFile.get(chFile);
    if (!ch) return [];
    const clips = getChapterClips(ch);
    const seen = new Set<string>();
    const out: string[] = [];
    for (const c of clips) {
      if (c.track_file && !seen.has(c.track_file)) {
        seen.add(c.track_file);
        out.push(c.track_file);
      }
    }
    if (out.length === 0 && ch.audio) {
      const f = ch.audio.split('/').pop() || '';
      if (f) out.push(f);
    }
    return out;
  }

  function isChapterPlayable(chFile: string): boolean {
    const files = trackFilesForChapter(chFile);
    if (files.length === 0) return false;
    if (!offline.isOffline) return true;
    return files.every((f) => localAudioFiles.has(f));
  }

  async function resolveChapterAudioUrl(chFile: string, localMS = 0): Promise<ResolvedTrackAudio | null> {
    const fname = audioFilenameForChapter(chFile, localMS);
    return fname ? trackCache.resolveTrack(fname) : null;
  }

  function preloadNextChapterAudio(currentChFile: string) {
    const chs = detail?.chapters || [];
    const idx = chs.findIndex((c) => c.file === currentChFile);
    const next = idx >= 0 ? (isImported ? findNextAlignedChapter(idx, 1) : chs[idx + 1] || null) : null;
    preloadNextChapterTracks(
      trackCache,
      [alignByFile.get(currentChFile), next ? alignByFile.get(next.file) : null],
      localAudioFiles
    );
  }

  function getCurrentChapterMs(): number {
    if (!audioEl) return Math.round(currentSec * 1000);
    if (activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter) && currentTrackFile) {
      const mapped = trackPosToChapterMs(
        activeAudioChapter,
        currentTrackFile,
        (audioEl.currentTime || 0) * 1000,
        currentClipIndex
      );
      if (mapped) return Math.round(mapped.localMs);
    }
    return Math.round((audioEl.currentTime || 0) * 1000);
  }

  function applyAudioElement(
    chFile: string,
    resolved: ResolvedTrackAudio,
    startMS: number,
    autoPlay: boolean,
    forceReload = false,
    gapless = false
  ) {
    if (!audioEl) {
      isClipTransitioning = false;
      return;
    }
    const ch = alignByFile.get(chFile) || null;
    const usesClips = ch ? chapterUsesClipOffsets(ch) : false;
    const clipPos = ch ? chapterMsToClipPos(ch, startMS) : null;
    const targetTrackSec = clipPos ? clipPos.trackMs / 1000 : startMS / 1000;
    const targetClipIdx = clipPos ? clipPos.clipIdx : 0;
    const chDurSec = ch && ch.duration_ms > 0 ? ch.duration_ms / 1000 : 0;

    const sameTrackUrl =
      !forceReload &&
      currentTrackFile === resolved.trackFile &&
      currentLoadedSrc === resolved.url &&
      Boolean(audioEl.src);
    // Only take the immediate same-track fast path when metadata is already loaded (`readyState >= 1`)!
    const sameTrackReady = sameTrackUrl && audioEl.readyState >= 1;

    isBookFinished = false;
    chapterEndedAwaitingNext = false;
    pendingTrackSeekSec = null;
    audioChapterFile = chFile;
    currentClipIndex = targetClipIdx;
    playingFromOffline = resolved.isOffline;
    lastSegIdx = -1;

    if (sameTrackReady) {
      if (cleanupAudioReady) {
        cleanupAudioReady();
        cleanupAudioReady = null;
      }
      isClipTransitioning = false;
      if (usesClips && chDurSec > 0) {
        durationSec = chDurSec;
      } else if (Number.isFinite(audioEl.duration) && audioEl.duration > 0) {
        durationSec = audioEl.duration;
      } else if (chDurSec > 0) {
        durationSec = chDurSec;
      }
      // Only skip small seeks during automatic gapless chapter transitions; explicit user taps always seek.
      if (!gapless || Math.abs((audioEl.currentTime || 0) - targetTrackSec) > 0.25) {
        try {
          audioEl.currentTime = targetTrackSec;
        } catch {
          pendingTrackSeekSec = targetTrackSec;
        }
      }
      currentSec = startMS / 1000;
      audioEl.playbackRate = prefs.playbackRate;
      if (autoPlay && audioEl.paused) {
        playBusyTracker.arm();
        audioEl.play().catch(() => {
          playBusyTracker.clear();
          readyTapToPlay = { chapterFile: chFile, startMS };
        });
      }
      updateMediaSession();
      syncMediaSessionPosition(true);
      preloadNextChapterAudio(chFile);
      return;
    }

    const el = audioEl;
    if (cleanupAudioReady) {
      cleanupAudioReady();
      cleanupAudioReady = null;
    }
    // Keep isClipTransitioning true across src/load so the synthetic pause event from el.load()
    // never saves corrupt progress or stalls playback.
    isClipTransitioning = true;
    currentTrackFile = resolved.trackFile;
    currentLoadedSrc = resolved.url;
    if (usesClips && chDurSec > 0) {
      durationSec = chDurSec;
    }
    currentSec = startMS / 1000;
    if (!sameTrackUrl) {
      el.src = resolved.url;
      el.load();
    }

    const onReady = () => {
      if (cleanupAudioReady) {
        cleanupAudioReady();
        cleanupAudioReady = null;
      }
      if (currentLoadedSrc !== resolved.url) return;
      if (usesClips && chDurSec > 0) {
        durationSec = chDurSec;
      } else {
        durationSec = Number.isFinite(el.duration) && el.duration > 0 ? el.duration : chDurSec;
      }
      const seekSec = pendingTrackSeekSec !== null ? pendingTrackSeekSec : targetTrackSec;
      pendingTrackSeekSec = null;
      if (seekSec > 0) {
        try {
          el.currentTime = seekSec;
        } catch {}
      }
      currentSec = startMS / 1000;
      el.playbackRate = prefs.playbackRate;
      el.volume = 1;
      if (autoPlay) {
        playBusyTracker.arm();
        el.play().catch(() => {
          playBusyTracker.clear();
          isClipTransitioning = false;
          readyTapToPlay = { chapterFile: chFile, startMS };
        });
      } else {
        playBusyTracker.clear();
        isClipTransitioning = false;
      }
      updateMediaSession();
      syncMediaSessionPosition(true);
      preloadNextChapterAudio(chFile);
    };

    const onErrCleanup = () => {
      isClipTransitioning = false;
      if (cleanupAudioReady) {
        cleanupAudioReady();
        cleanupAudioReady = null;
      }
    };

    if (el.readyState >= 1) {
      onReady();
    } else {
      el.addEventListener('loadedmetadata', onReady);
      el.addEventListener('error', onErrCleanup);
      cleanupAudioReady = () => {
        el.removeEventListener('loadedmetadata', onReady);
        el.removeEventListener('error', onErrCleanup);
      };
    }
  }

  async function saveCurrentBookOffline() {
    offlineError = '';
    const res = await saveBookOfflineWithFeedback(mountedSlug, {
      notify: (msg, isErr) => onNotify(msg, isErr),
      suppressNotify: () => moreOpen,
      isCancelled: () => destroyed,
    });
    if (destroyed) return;
    if (res.error) {
      if (moreOpen) {
        offlineError = res.error;
      }
      return;
    }
    if (res.record) {
      localAudioFiles = res.localAudioFiles ?? new Set();
      if (audioChapterFile && !playing) {
        const ms = Math.round(currentSec * 1000);
        const resolved = await resolveChapterAudioUrl(audioChapterFile, ms);
        if (resolved) {
          applyAudioElement(audioChapterFile, resolved, ms, false, false);
        }
      }
    }
  }

  $effect(() => {
    const chFile = visibleChapter?.file;
    const savedSet = localAudioFiles;
    if (!chFile) return;
    untrack(() => {
      const fname = audioFilenameForChapter(chFile);
      if (fname && savedSet.has(fname) && !trackCache.hasCachedBlob(fname)) {
        resolveChapterAudioUrl(chFile).catch(() => {});
      }
    });
  });

  function requestRemoveBookOffline() {
    moreOpen = false;
    removeOfflineConfirmOpen = true;
  }

  async function performRemoveBookOffline() {
    offlineError = '';
    const removed = await removeBookOfflineWithFeedback(mountedSlug, {
      notify: (msg, isErr) => onNotify(msg, isErr),
      isCancelled: () => destroyed,
    });
    if (!removed || destroyed) return;
    localAudioFiles = new Set();
    trackCache.revokeAll();
    currentLoadedSrc = '';
    currentTrackFile = '';
    currentClipIndex = 0;
    playingFromOffline = false;
    usingOfflineEpub = false;
    if (audioEl) {
      audioEl.pause();
      audioEl.removeAttribute('src');
      audioEl.load();
    }
  }

  function buildReaderCSS(p: ReaderPrefs): string {
    const target = shellEl || (typeof document !== 'undefined' ? document.documentElement : null);
    const cs = target && typeof window !== 'undefined' ? window.getComputedStyle(target) : null;
    const palette = readContentPaletteFromStyle((name) => cs?.getPropertyValue(name) || '');
    if (palette.ink) searchOutlineColor = palette.ink;
    return buildReaderContentCSS(p, palette);
  }

  function flushRendererLoadWaiters() {
    if (rendererLoadWaiters.length === 0) return;
    const list = rendererLoadWaiters;
    rendererLoadWaiters = [];
    for (const w of list) w();
  }

  function resetGoToQueue() {
    flushRendererLoadWaiters();
    goToQueue.reset();
  }

  async function waitForRendererBodyReady(): Promise<void> {
    if (destroyed || !isRendererDocMidParse(viewEl?.renderer)) return;
    await new Promise<void>((resolve) => {
      let settled = false;
      const done = () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        resolve();
      };
      const timer = setTimeout(done, 500);
      rendererLoadWaiters.push(done);
    });
  }

  function applyRendererStyle() {
    if (!viewEl?.renderer) return;
    const renderer = viewEl.renderer;
    // Foliate's Paginator triggers render() synchronously on attribute changes; if a section
    // iframe is mid-parse (doc exists without doc.body yet), defer until the load event fires.
    if (isRendererDocMidParse(renderer)) {
      pendingStyleApply = true;
      return;
    }
    pendingStyleApply = false;
    const viewportWidth = typeof window !== 'undefined' ? window.innerWidth : 1024;
    const viewportHeight = typeof window !== 'undefined' ? window.innerHeight : 768;
    const attrs = computeFoliateLayoutAttrs({
      flow: prefs.flow,
      margins: prefs.margins,
      spread: prefs.spread,
      viewportWidth,
      viewportHeight,
    });
    for (const [k, v] of Object.entries(attrs)) {
      if (renderer.getAttribute(k) !== v) {
        renderer.setAttribute(k, v);
      }
    }
    const nextCSS = buildReaderCSS(prefs);
    if (nextCSS !== lastAppliedReaderCSS) {
      lastAppliedReaderCSS = nextCSS;
      renderer.setStyles?.(nextCSS);
    }
  }

  function decorateDoc(doc: Document) {
    doc.querySelectorAll('.vv-hl-amber, .vv-hl-green, .vv-hl-blue, .vv-bookmark, .vv-flag, .vv-selected').forEach((el) => {
      el.classList.remove('vv-hl-amber', 'vv-hl-green', 'vv-hl-blue', 'vv-bookmark', 'vv-flag', 'vv-selected');
    });
    for (const a of annotations) {
      const el = doc.getElementById(a.sentence_id);
      if (!el) continue;
      if (a.kind === 'highlight') {
        const col = a.color === 'green' || a.color === 'blue' ? a.color : 'amber';
        el.classList.add(`vv-hl-${col}`);
      } else if (a.kind === 'bookmark') {
        el.classList.add('vv-bookmark');
      } else if (a.kind === 'pronunciation_flag' && !a.resolved) {
        el.classList.add('vv-flag');
      }
    }
    if (selectedSeg) {
      doc.getElementById(selectedSeg.id)?.classList.add('vv-selected');
    }
    const curActiveSeg = untrack(() => activeSegId);
    if (curActiveSeg) {
      const el = doc.getElementById(curActiveSeg);
      if (el) {
        el.classList.add('vv-active');
        lastHighlightEl = new WeakRef(el);
      }
    }
  }

  function decorateAllDocs() {
    for (const doc of loadedDocs.values()) {
      decorateDoc(doc);
    }
  }

  $effect(() => {
    annotations;
    selectedSeg;
    decorateAllDocs();
  });

  function getSpanText(segId: string): string {
    for (const doc of loadedDocs.values()) {
      const el = doc.getElementById(segId);
      if (el?.textContent) return el.textContent.trim();
    }
    return '';
  }

  function goToChapter(ch: ChapterStatus, fromAudioFollow = false) {
    if (!ch.spine_indices?.length) return Promise.resolve();
    return goToQueue.goTo(ch.spine_indices[0], ch.first_seg_id || undefined, fromAudioFollow);
  }

  async function refreshMetadata() {
    const loaded = await loadBookOfflineFirst(mountedSlug, {
      includeAlignment: true,
      allowMissingAlignment: true,
      includeAnnotations: true,
      syncCache: true,
    });
    localAudioFiles = loaded.localAudioFiles;
    if (!loaded.fromOffline && loaded.detail) {
      detail = loaded.detail;
      annotations = loaded.annotations;
      alignment = loaded.alignment;
      return;
    }
    if (loaded.localRec && loaded.localRec.has_epub && loaded.detail) {
      detail = loaded.detail;
      annotations = loaded.annotations;
      alignment = loaded.alignment;
      return;
    }
    throw new Error('You are offline and this book has not been saved on this device yet.');
  }

  async function reloadAnnotations() {
    if (!offline.isOffline) {
      try {
        annotations = (await api.listAnnotations(mountedSlug)).annotations;
        offline.setServerReachable(true);
        if (detail && offline.savedBooks[mountedSlug]) {
          await offline.syncCachedBookMetadata(mountedSlug, detail, alignment, annotations);
        }
        return;
      } catch (e) {
        if (!isNetworkError(e)) throw e;
        offline.setServerReachable(false);
      }
    }
    const rec = await offline.getBookRecord(mountedSlug);
    if (rec) {
      annotations = rec.annotations || [];
    }
  }

  async function ensureExternalEPUBPrepared(signal: AbortSignal): Promise<void> {
    loadingLabel = 'Preparing book for synced reading…';
    const prep = await api.prepareBook(mountedSlug);
    if (prep.ready || !prep.job) return;
    const jobId = prep.job.id;
    await new Promise<void>((resolve, reject) => {
      let settled = false;
      const finish = (err?: Error) => {
        if (settled) return;
        settled = true;
        clearInterval(pollTimer);
        signal.removeEventListener('abort', onAbort);
        if (prepareWaiter?.jobId === jobId) prepareWaiter = null;
        if (err) reject(err);
        else resolve();
      };
      const onAbort = () => finish(new DOMException('Aborted', 'AbortError'));
      signal.addEventListener('abort', onAbort, { once: true });
      prepareWaiter = {
        jobId,
        resolve: () => finish(),
        reject: (e) => finish(e),
      };
      const pollTimer = setInterval(async () => {
        const [freshBook, jobsRes] = await Promise.all([
          api.getBook(mountedSlug).catch(() => null),
          api.listJobs().catch(() => null),
        ]);
        if (freshBook?.summary.epub_extracted) {
          finish();
          return;
        }
        const j = jobsRes?.jobs.find((x) => x.id === jobId);
        if (!j) return;
        if (j.status === 'done') finish();
        else if (j.status === 'failed' || j.status === 'cancelled') {
          finish(new Error(j.error || 'Could not prepare EPUB'));
        }
      }, 1000);
    });
  }

  const LONG_PRESS_TOUCH_MS = 380;
  const LONG_PRESS_MOUSE_MS = 420;
  const LONG_PRESS_MOVE_PX = 10;

  function iframeClientXToViewportX(doc: Document, clientX: number): number {
    const frameEl = doc.defaultView?.frameElement as HTMLElement | null;
    const frameRect = frameEl?.getBoundingClientRect() ?? null;
    return frameRect ? frameRect.left + clientX : Number.NaN;
  }

  function selectSentenceSpan(span: HTMLElement, spineIndex: number, doc: Document) {
    chromeHidden = true;
    selectedSeg = {
      id: span.id,
      text: (span.textContent || '').trim(),
      spineIndex,
      place: measureSelectedSentence(viewEl?.renderer, stageEl, span, doc, spineIndex).place,
    };
    visibleSegId = span.id;
    visibleSpineIndex = spineIndex;
    visibleQuote = selectedSeg.text;
  }

  function turnPageFromEdge(dir: 'left' | 'right', deferForTouch: boolean) {
    let ran = false;
    const go = () => {
      if (ran || destroyed || !viewEl) return;
      ran = true;
      if (dir === 'left') viewEl.goLeft?.();
      else viewEl.goRight?.();
    };
    if (deferForTouch) {
      // Run strictly after foliate-js Paginator's touchend rAF snap() finishes, with a short
      // timer fallback for environments where rAF is paused/throttled.
      const fallback = setTimeout(go, 32);
      if (typeof requestAnimationFrame === 'function') {
        requestAnimationFrame(() => {
          setTimeout(() => {
            clearTimeout(fallback);
            go();
          }, 0);
        });
      }
    } else {
      go();
    }
  }

  function executeTapAtViewportX(viewportX: number, fromTouch: boolean) {
    const stageRect = stageEl?.getBoundingClientRect() ?? null;
    const paginated = prefs.flow === 'paginated' && !loading && !loadError;
    const zone: TapZone = stageRect
      ? classifyTapZone({
          clientX: viewportX,
          stageLeft: stageRect.left,
          stageWidth: stageRect.width,
          paginated,
        })
      : 'center';

    const action = resolveReaderTapAction({
      chromeHidden: isChromeHidden,
      hasSelection: Boolean(selectedSeg),
      hasTransientPopover: Boolean(settingsOpen || moreOpen),
      zone,
      paginated,
    });

    switch (action) {
      case 'dismiss-selection':
        selectedSeg = null;
        break;
      case 'dismiss-overlays':
        settingsOpen = false;
        moreOpen = false;
        break;
      case 'hide-chrome':
        chromeHidden = true;
        break;
      case 'show-chrome':
        chromeHidden = false;
        chromeTapLockUntil = Date.now() + 600;
        break;
      case 'turn-left':
        turnPageFromEdge('left', fromTouch);
        break;
      case 'turn-right':
        turnPageFromEdge('right', fromTouch);
        break;
    }
  }

  let rendererScrollCleanup: (() => void) | null = null;

  async function initReader() {
    loading = true;
    positionRestored = false;
    loadingLabel = 'Opening segmented EPUB…';
    loadError = '';
    lastAppliedReaderCSS = '';
    pendingStyleApply = false;
    resetGoToQueue();
    epubAbort?.abort();
    epubAbort = new AbortController();
    const signal = epubAbort.signal;
    try {
      // Kick off metadata + alignment + offline EPUB check in parallel, and prefetch the
      // lazy EPUB manifest right away when no local EPUB is stored in IndexedDB.
      const metaPromise = refreshMetadata();
      const offlineEpub = await offline.getEpubFile(mountedSlug);
      let manifestPromise: Promise<{ ok: true; manifest: EPUBManifest } | { ok: false; err: unknown }> | null = null;
      if (!offlineEpub && !offline.isOffline) {
        manifestPromise = api.getEPUBManifest(mountedSlug, signal).then(
          (manifest) => ({ ok: true as const, manifest }),
          (err) => ({ ok: false as const, err })
        );
      }

      await metaPromise;
      if (destroyed) return;
      if (!detail || detail.summary.is_legacy) {
        epubAbort.abort();
        loadError = 'This is a legacy pre-M1 book without segmented XHTML. Re-extract it to use the synced EPUB reader.';
        loading = false;
        return;
      }

      // Lazy on-demand extraction for external library EPUBs on first open
      let preparedNow = false;
      if (!offlineEpub && detail.summary.has_epub && detail.summary.epub_extracted === false) {
        if (offline.isOffline) {
          throw new Error('This book needs a brief one-time preparation online before offline reading.');
        }
        await ensureExternalEPUBPrepared(signal);
        if (destroyed) return;
        preparedNow = true;
        loadingLabel = 'Opening segmented EPUB…';
        await refreshMetadata();
        if (destroyed) return;
      }

      // Prefer offline EPUB from IndexedDB so saved books never hit the server;
      // otherwise open lazily via per-file endpoints so image-heavy EPUBs open instantly.
      if (offlineEpub) {
        usingOfflineEpub = true;
        await viewEl.open(offlineEpub);
      } else {
        if (offline.isOffline) {
          throw new Error('You are offline and this book has not been saved on this device yet.');
        }
        usingOfflineEpub = false;
        const manifestRes =
          manifestPromise && !preparedNow
            ? await manifestPromise
            : { ok: true as const, manifest: await api.getEPUBManifest(mountedSlug, signal) };
        if (!manifestRes.ok) throw manifestRes.err;
        const epubBook = await openRemoteEPUB(mountedSlug, manifestRes.manifest, signal);
        if (destroyed) {
          epubBook.destroy();
          return;
        }
        await viewEl.open(epubBook);
      }
      if (destroyed) return;
      applyRendererStyle();
      // Let foliate's Paginator deliver its mandatory initial ResizeObserver tick while its
      // section view is still unset, so it cannot fire mid-parse while iframe doc.body is null.
      // Race against a short timer so opening in a background/hidden tab (where rAF pauses)
      // never stalls on "Opening…".
      await new Promise<void>((resolve) => {
        let settled = false;
        let rafHandle = 0;
        let postRafTimer: ReturnType<typeof setTimeout> | null = null;
        const finish = () => {
          if (settled) return;
          settled = true;
          if (rafHandle) cancelAnimationFrame(rafHandle);
          if (postRafTimer !== null) clearTimeout(postRafTimer);
          clearTimeout(fallbackTimer);
          resolve();
        };
        const fallbackTimer = setTimeout(finish, 100);
        if (typeof requestAnimationFrame === 'function') {
          rafHandle = requestAnimationFrame(() => {
            rafHandle = 0;
            postRafTimer = setTimeout(finish, 0);
          });
        } else {
          postRafTimer = setTimeout(finish, 0);
        }
      });
      if (destroyed) return;

      // Track live scrolling in scrolled layout so the sentence bar flips or dismisses
      // smoothly before its sentence slides underneath it.
      rendererScrollCleanup?.();
      rendererScrollCleanup = null;
      const rendererForScroll = viewEl?.renderer;
      if (rendererForScroll?.addEventListener) {
        let scrollPlaceRaf = 0;
        const onRendererScroll = () => {
          if (!selectedSeg || !rendererForScroll.scrolled) return;
          if (scrollPlaceRaf) return;
          scrollPlaceRaf = requestAnimationFrame(() => {
            scrollPlaceRaf = 0;
            if (!destroyed) syncSelectedBarWithViewport();
          });
        };
        rendererForScroll.addEventListener('scroll', onRendererScroll);
        rendererScrollCleanup = () => {
          rendererForScroll.removeEventListener('scroll', onRendererScroll);
          if (scrollPlaceRaf) cancelAnimationFrame(scrollPlaceRaf);
        };
      }

      // Pre-resolve local cover blob for offline Lock Screen MediaSession artwork
      covers.ensureOffline(mountedSlug, { eager: true });

      // Intercept external links from untrusted EPUBs so only http(s)/mailto open with noopener,noreferrer.
      viewEl.addEventListener('external-link', (ev: CustomEvent) => {
        ev.preventDefault();
        const safeUrl = sanitizeExternalLinkUrl(ev.detail?.href);
        if (safeUrl) {
          window.open(safeUrl, '_blank', 'noopener,noreferrer');
        }
      });

      viewEl.addEventListener('load', (ev: CustomEvent) => {
        const { doc, index } = ev.detail as { doc: Document; index: number };
        loadedDocs.set(index, doc);
        pruneDetachedDocs(viewEl, loadedDocs);
        decorateDoc(doc);
        flushRendererLoadWaiters();
        if (pendingStyleApply) {
          applyRendererStyle();
        }

        // Forward reader keyboard shortcuts from inside the EPUB iframe to outer window handler
        doc.addEventListener('keydown', (ke: KeyboardEvent) => {
          onKeydown(ke);
        });
        doc.addEventListener('keyup', (ke: KeyboardEvent) => {
          onKeyup(ke);
        });

        // Tap center toggles overlaid chrome; left/right edge taps turn pages when paginated.
        // Long-press (touch/mouse hold) or right-click opens the sentence action bar.
        let docTouch: {
          x: number;
          y: number;
          t: number;
          multi: boolean;
          longPressed: boolean;
          timer: ReturnType<typeof setTimeout> | null;
        } | null = null;

        const clearDocTouchTimer = () => {
          if (docTouch?.timer) {
            clearTimeout(docTouch.timer);
            docTouch.timer = null;
          }
        };

        doc.addEventListener(
          'touchstart',
          (te: TouchEvent) => {
            clearDocTouchTimer();
            const touch = te.changedTouches[0];
            if (!touch) return;
            const multi = te.touches.length > 1;
            const state = {
              x: touch.clientX,
              y: touch.clientY,
              t: Date.now(),
              multi,
              longPressed: false,
              timer: null as ReturnType<typeof setTimeout> | null,
            };
            docTouch = state;
            if (multi) return;
            const target = te.target as Element | null;
            if (target?.closest?.('a[href]')) return;
            const span = target?.closest?.('span[id^="p"]') as HTMLElement | null;
            if (!span) return;
            state.timer = setTimeout(() => {
              state.timer = null;
              if (destroyed || docTouch !== state || state.multi) return;
              const sel = doc.getSelection?.();
              if (sel && sel.rangeCount > 0 && !sel.isCollapsed) return;
              state.longPressed = true;
              lastTouchTapAt = Date.now();
              suppressClickUntil = Date.now() + 700;
              try {
                doc.getSelection?.()?.removeAllRanges();
              } catch {}
              selectSentenceSpan(span, index, doc);
              try {
                navigator.vibrate?.(10);
              } catch {}
            }, LONG_PRESS_TOUCH_MS);
          },
          { passive: true }
        );

        doc.addEventListener(
          'touchmove',
          (te: TouchEvent) => {
            if (!docTouch) return;
            if (te.touches.length > 1) {
              docTouch.multi = true;
              clearDocTouchTimer();
              return;
            }
            const touch = te.changedTouches[0];
            if (!touch) return;
            if (Math.hypot(touch.clientX - docTouch.x, touch.clientY - docTouch.y) > LONG_PRESS_MOVE_PX) {
              clearDocTouchTimer();
            }
          },
          { passive: true }
        );

        doc.addEventListener(
          'touchcancel',
          () => {
            clearDocTouchTimer();
            docTouch = null;
          },
          { passive: true }
        );

        doc.addEventListener(
          'touchend',
          (te: TouchEvent) => {
            const st = docTouch;
            clearDocTouchTimer();
            docTouch = null;
            if (!st || st.multi || te.touches.length > 0) return;
            if (st.longPressed) {
              lastTouchTapAt = Date.now();
              suppressClickUntil = Date.now() + 600;
              return;
            }
            const touch = te.changedTouches[0];
            if (!touch) return;
            const dt = Date.now() - st.t;
            const dist = Math.hypot(touch.clientX - st.x, touch.clientY - st.y);
            if (dt > 350 || dist > 12) return;
            const target = te.target as Element | null;
            if (target?.closest?.('a[href]')) return;
            const sel = doc.getSelection?.();
            if (sel && sel.rangeCount > 0 && !sel.isCollapsed) return;
            lastTouchTapAt = Date.now();
            executeTapAtViewportX(iframeClientXToViewportX(doc, touch.clientX), true);
          },
          { passive: true }
        );

        let mouseHold: { x: number; y: number; timer: ReturnType<typeof setTimeout> | null } | null = null;
        const clearMouseHold = () => {
          if (mouseHold?.timer) {
            clearTimeout(mouseHold.timer);
            mouseHold.timer = null;
          }
          mouseHold = null;
        };

        doc.addEventListener('mousedown', (e: MouseEvent) => {
          clearMouseHold();
          if (e.button !== 0 || Date.now() - lastTouchTapAt < 500) return;
          const target = e.target as Element | null;
          if (target?.closest?.('a[href]')) return;
          const span = target?.closest?.('span[id^="p"]') as HTMLElement | null;
          if (!span) return;
          const hold = {
            x: e.clientX,
            y: e.clientY,
            timer: null as ReturnType<typeof setTimeout> | null,
          };
          mouseHold = hold;
          hold.timer = setTimeout(() => {
            hold.timer = null;
            if (destroyed || mouseHold !== hold) return;
            const sel = doc.getSelection?.();
            if (sel && sel.rangeCount > 0 && !sel.isCollapsed) return;
            suppressClickUntil = Date.now() + 600;
            selectSentenceSpan(span, index, doc);
          }, LONG_PRESS_MOUSE_MS);
        });

        doc.addEventListener('mousemove', (e: MouseEvent) => {
          if (!mouseHold) return;
          if (Math.hypot(e.clientX - mouseHold.x, e.clientY - mouseHold.y) > 6) {
            clearMouseHold();
          }
        });
        doc.addEventListener('mouseup', clearMouseHold);
        doc.addEventListener('mouseleave', clearMouseHold);

        doc.addEventListener('contextmenu', (e: MouseEvent) => {
          const target = e.target as Element | null;
          if (target?.closest?.('a[href]')) return;
          const sel = doc.getSelection?.();
          if (sel && sel.rangeCount > 0 && !sel.isCollapsed) return;
          const span = target?.closest?.('span[id^="p"]') as HTMLElement | null;
          if (!span) return;
          e.preventDefault();
          selectSentenceSpan(span, index, doc);
        });

        doc.addEventListener('click', (e: MouseEvent) => {
          if (Date.now() - lastTouchTapAt < 450 || Date.now() < suppressClickUntil) return;
          const target = e.target as Element | null;
          if (target?.closest?.('a[href]')) return;
          const sel = doc.getSelection?.();
          if (sel && sel.rangeCount > 0 && !sel.isCollapsed) return;
          executeTapAtViewportX(iframeClientXToViewportX(doc, e.clientX), false);
        });
      });

      viewEl.addEventListener('relocate', (ev: CustomEvent) => {
        const loc = ev.detail;
        pruneDetachedDocs(viewEl, loadedDocs);
        if (selectedSeg) {
          syncSelectedBarWithViewport();
        }
        if (typeof loc?.fraction === 'number' && Number.isFinite(loc.fraction)) {
          bookFraction = loc.fraction;
        }
        canGoBack = Boolean(viewEl?.history?.canGoBack);
        const idx =
          typeof loc?.section?.current === 'number'
            ? loc.section.current
            : typeof loc?.index === 'number'
              ? loc.index
              : viewEl.renderer?.getContents?.()?.[0]?.index;
        if (typeof idx === 'number') visibleSpineIndex = idx;
        const renderer = viewEl?.renderer;
        const locKey = renderer?.scrolled
          ? `${idx ?? -1}:${Math.round((typeof loc?.fraction === 'number' ? loc.fraction : 0) * 500)}`
          : `${idx ?? -1}:${typeof renderer?.page === 'number' ? renderer.page : -1}`;
        if (Date.now() < suppressRelocateUntil || loading) {
          lastChromeLocKey = locKey;
          if (Date.now() < suppressRelocateUntil) return;
        } else if (lastChromeLocKey && locKey !== lastChromeLocKey) {
          lastChromeLocKey = locKey;
          if (
            !tocOpen &&
            !searchOpen &&
            !settingsOpen &&
            !moreOpen &&
            !speedOpen &&
            !sleepOpen &&
            !annOpen &&
            !fixOpen &&
            !noteOpen &&
            !removeOfflineConfirmOpen &&
            !selectedSeg &&
            Date.now() > chromeTapLockUntil
          ) {
            chromeHidden = true;
          }
        } else {
          lastChromeLocKey = locKey;
        }

        const content = viewEl.renderer?.getContents?.()?.find((x: any) => x.index === idx);
        const sp = extractFirstVisibleSpan(loc?.range || null, content?.doc || null);
        if (sp) {
          // While the narrated sentence is still on screen it stays the reading focus, so pausing,
          // rotating or paging back to it keeps "Bookmark sentence" on the highlighted sentence.
          const activeEl = activeSegId ? content?.doc?.getElementById(activeSegId) : null;
          let focus: Element = sp;
          try {
            if (activeEl && loc?.range?.intersectsNode(activeEl)) focus = activeEl;
          } catch {}
          visibleSegId = focus.id;
          visibleQuote = (focus.textContent || '').trim();
          if (!playing) {
            const found = segLookup.get(focus.id);
            if (found) {
              const keepCurrentMS =
                focus.id === activeSegId &&
                activeAudioChapter &&
                found.chapter.file === activeAudioChapter.file &&
                currentSec > 0
                  ? Math.round(currentSec * 1000)
                  : found.seg.start_ms;
              scheduleProgressSave(found.chapter.file, focus.id, keepCurrentMS);
            } else {
              const locCh = chapterForLoc(idx, focus.id) || visibleChapter;
              if (locCh) scheduleProgressSave(locCh.file, focus.id, 0);
            }
          }
        }
      });

      // Decide initial target location: explicit chapter param -> saved progress (if not finished) -> first chapter
      const prog = detail.progress;
      lastProgressUpdatedAt = prog?.updated_at || '';
      const resumeProg = prog && !prog.finished_at ? prog : null;
      let startChFile = initialChapterFile || resumeProg?.chapter_file || detail.chapters[0]?.file || '';
      let startSegId = (!initialChapterFile || initialChapterFile === resumeProg?.chapter_file) ? resumeProg?.sentence_id || '' : '';

      const targetCh = detail.chapters.find((c) => c.file === startChFile) || detail.chapters[0];
      if (!startSegId && targetCh && resumeProg && resumeProg.chapter_file === targetCh.file && resumeProg.position_ms > 0 && alignByFile.has(targetCh.file)) {
        const hit = findSegmentAtTime(alignByFile.get(targetCh.file)!, resumeProg.position_ms);
        if (hit?.seg.id) startSegId = hit.seg.id;
      }
      if (startSegId) {
        const parsedSpine = parseSpineFromSegId(startSegId);
        const spIdx = parsedSpine >= 0 ? parsedSpine : targetCh?.spine_indices?.[0] ?? 0;
        await goToQueue.goTo(spIdx, startSegId, true);
      } else if (targetCh?.spine_indices?.length) {
        await goToChapter(targetCh, true);
      } else {
        await viewEl.init({ showTextStart: true });
      }
      if (initialChapterFile) {
        stripOneShotChapterFromUrl(mountedSlug, 'listen');
      }

      // Pre-select matching audio chapter if already rendered (and pre-resolve offline blob so Play is instant)
      if (targetCh && alignByFile.has(targetCh.file)) {
        const startMS =
          startSegId && segLookup.has(startSegId)
            ? segLookup.get(startSegId)!.seg.start_ms
            : resumeProg && resumeProg.chapter_file === targetCh.file
              ? resumeProg.position_ms
              : 0;
        currentSec = startMS / 1000;
        audioChapterFile = targetCh.file;
        const resolved = await resolveChapterAudioUrl(targetCh.file, startMS);
        if (resolved && audioEl) {
          applyAudioElement(targetCh.file, resolved, startMS, false, false);
        }
      }
      positionRestored = true;
      setupMediaSession();
    } catch (e: any) {
      if (destroyed || e?.name === 'AbortError') return;
      loadError = e.message || 'Could not open segmented EPUB';
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    initReader();
    installPointerFocusTracking();

    // Re-apply EPUB iframe tokens when system dark/light changes while on `auto` theme.
    const schemeMq =
      typeof window !== 'undefined' ? window.matchMedia('(prefers-color-scheme: dark)') : null;
    const onSchemeChange = () => {
      if (prefs.theme === 'auto') {
        systemSchemeVersion++;
      }
    };
    schemeMq?.addEventListener('change', onSchemeChange);

    // Re-apply renderer margins/gap on resize and orientation change without hiding chrome.
    let resizeRaf = 0;
    let resizePlaceRaf = 0;
    const onViewportChange = () => {
      suppressRelocateUntil = Math.max(suppressRelocateUntil, Date.now() + 600);
      if (resizeRaf) cancelAnimationFrame(resizeRaf);
      if (resizePlaceRaf) cancelAnimationFrame(resizePlaceRaf);
      resizeRaf = requestAnimationFrame(() => {
        resizeRaf = 0;
        if (!destroyed) {
          applyRendererStyle();
          // Re-check sentence bar one frame after style update so foliate has reflowed.
          resizePlaceRaf = requestAnimationFrame(() => {
            resizePlaceRaf = 0;
            if (!destroyed) syncSelectedBarWithViewport();
          });
        }
      });
    };
    window.addEventListener('resize', onViewportChange);
    window.addEventListener('orientationchange', onViewportChange);

    // Handle clean taps on the outer reader shell / margins in both hidden and visible chrome states
    // without conflicting with chrome controls, swipes, page-edge chevrons, or dialogs.
    const SHELL_TAP_IGNORE = '.r-top, .r-transport, .r-quiet-pause, .page-edge, .sel-bar, dialog, button, a[href]';
    const el = shellEl;
    if (!el) {
      return () => {
        schemeMq?.removeEventListener('change', onSchemeChange);
        window.removeEventListener('resize', onViewportChange);
        window.removeEventListener('orientationchange', onViewportChange);
        if (resizeRaf) cancelAnimationFrame(resizeRaf);
        if (resizePlaceRaf) cancelAnimationFrame(resizePlaceRaf);
      };
    }
    let shellTouch: { x: number; y: number; t: number; multi: boolean } | null = null;
    const onShellTouchStart = (te: TouchEvent) => {
      const target = te.target as Element | null;
      if (target?.closest?.(SHELL_TAP_IGNORE)) {
        shellTouch = null;
        return;
      }
      const touch = te.changedTouches[0];
      if (!touch) return;
      shellTouch = { x: touch.clientX, y: touch.clientY, t: Date.now(), multi: te.touches.length > 1 };
    };
    const onShellTouchEnd = (te: TouchEvent) => {
      const st = shellTouch;
      shellTouch = null;
      if (!st || st.multi || te.touches.length > 0) return;
      const target = te.target as Element | null;
      if (target?.closest?.(SHELL_TAP_IGNORE)) return;
      const touch = te.changedTouches[0];
      if (!touch) return;
      if (Date.now() - st.t > 350 || Math.hypot(touch.clientX - st.x, touch.clientY - st.y) > 12) return;
      lastTouchTapAt = Date.now();
      te.preventDefault();
      executeTapAtViewportX(touch.clientX, true);
    };
    const onShellClick = (e: MouseEvent) => {
      if (Date.now() - lastTouchTapAt < 450 || Date.now() < suppressClickUntil) return;
      const target = e.target as Element | null;
      if (target?.closest?.(SHELL_TAP_IGNORE)) return;
      executeTapAtViewportX(e.clientX, false);
    };
    el.addEventListener('touchstart', onShellTouchStart, { passive: true });
    el.addEventListener('touchend', onShellTouchEnd, { passive: false });
    el.addEventListener('click', onShellClick);
    return () => {
      schemeMq?.removeEventListener('change', onSchemeChange);
      window.removeEventListener('resize', onViewportChange);
      window.removeEventListener('orientationchange', onViewportChange);
      if (resizeRaf) cancelAnimationFrame(resizeRaf);
      if (resizePlaceRaf) cancelAnimationFrame(resizePlaceRaf);
      el.removeEventListener('touchstart', onShellTouchStart);
      el.removeEventListener('touchend', onShellTouchEnd);
      el.removeEventListener('click', onShellClick);
    };
  });

  onDestroy(() => {
    destroyed = true;
    unregisterSearchOutlineColor();
    resetGoToQueue();
    rendererScrollCleanup?.();
    rendererScrollCleanup = null;
    epubAbort?.abort();
    epubAbort = null;
    cancelAnimationFrame(rafId);
    flushPendingProgress();
    sleepTimer.destroy();
    if (cleanupAudioReady) {
      cleanupAudioReady();
      cleanupAudioReady = null;
    }
    loadedDocs.clear();
    try {
      viewEl?.close?.();
    } catch {}
    try {
      viewEl?.book?.destroy?.();
    } catch {}
  });

  export async function syncExternalProgress(incoming?: ProgressRow | null) {
    const prog = await syncExternalProgressState({
      slug: mountedSlug,
      incoming,
      lastUpdatedAt: lastProgressUpdatedAt,
      isBlocked: () =>
        Boolean(
          destroyed ||
            loading ||
            playing ||
            pendingProgress ||
            inFlightProgressSaves > 0 ||
            !detail ||
            !viewEl?.renderer
        ),
    });
    if (!prog || !detail) return;
    lastProgressUpdatedAt = prog.updated_at;
    detail = { ...detail, progress: prog };
    offline.updateCachedProgress(mountedSlug, prog).catch(() => {});

    const targetCh =
      (prog.chapter_file ? detail.chapters.find((c) => c.file === prog.chapter_file) : null) || null;
    let targetSegId = prog.sentence_id || '';
    if (!targetSegId && targetCh && prog.position_ms > 0 && alignByFile.has(targetCh.file)) {
      const hit = findSegmentAtTime(alignByFile.get(targetCh.file)!, prog.position_ms);
      if (hit?.seg.id) targetSegId = hit.seg.id;
    }

    const curCh = visibleChapter?.file || audioChapterFile;
    const curSeg = visibleSegId || activeSegId;
    const curPosMS = Math.round(currentSec * 1000);
    const sameChapter = !targetCh || targetCh.file === curCh;
    const sameSpot =
      sameChapter &&
      (targetSegId ? targetSegId === curSeg : Math.abs((prog.position_ms || 0) - curPosMS) < 3000);
    if (sameSpot) return;

    suppressRelocateUntil = Date.now() + 1200;
    if (targetSegId) {
      const parsedSpine = parseSpineFromSegId(targetSegId);
      const spIdx = parsedSpine >= 0 ? parsedSpine : targetCh?.spine_indices?.[0] ?? -1;
      if (spIdx >= 0) {
        await goToQueue.goTo(spIdx, targetSegId, true);
      }
    } else if (targetCh?.spine_indices?.length) {
      await goToChapter(targetCh, true);
    }
    suppressRelocateUntil = Math.max(suppressRelocateUntil, Date.now() + 1200);

    if (targetCh && alignByFile.has(targetCh.file)) {
      const startMS =
        targetSegId && segLookup.has(targetSegId)
          ? segLookup.get(targetSegId)!.seg.start_ms
          : prog.position_ms || 0;
      currentSec = startMS / 1000;
      audioChapterFile = targetCh.file;
      if (targetSegId) {
        highlightActiveSpan(targetSegId, segLookup.get(targetSegId)?.seg.spine_index, false);
      }
      const resolved = await resolveChapterAudioUrl(targetCh.file, startMS);
      if (resolved && audioEl && !destroyed && !playing) {
        applyAudioElement(targetCh.file, resolved, startMS, false, false);
      }
    }

    const src = prog.device && prog.device !== 'varrovox' && prog.device !== 'e2a' ? prog.device : 'another device';
    onNotify(`Synced position from ${src}`);
  }

  export function handleJobUpdate(job: JobRow) {
    if (prepareWaiter && job.id === prepareWaiter.jobId) {
      if (job.status === 'done') {
        prepareWaiter.resolve();
      } else if (job.status === 'failed' || job.status === 'cancelled') {
        prepareWaiter.reject(new Error(job.error || 'Could not prepare EPUB'));
      }
      return;
    }
    if (job.book_slug !== mountedSlug || job.kind !== 'render') return;
    if (synthState && (job.status === 'running' || job.status === 'queued')) {
      synthState = { ...synthState, percent: job.progress_pct };
    }
    if (job.status === 'failed' || job.status === 'cancelled') {
      if (synthState) synthState = null;
      pendingPlay = null;
      pendingHotSwap = null;
    }
  }

  export async function handleChapterRendered(chapterIndex: number) {
    // Keep offline copy in sync when a chapter finishes rendering / hot-fixing online
    if (offline.savedBooks[mountedSlug] && !offline.isOffline) {
      const updated = await offline.refreshOfflineChapter(mountedSlug, chapterIndex);
      if (updated) {
        const rec = await offline.getBookRecord(mountedSlug);
        if (rec) {
          localAudioFiles = new Set(Object.keys(rec.audio_files || {}));
          const chEntry = rec.alignment?.chapters.find((c) => c.index === chapterIndex);
          const fname = chEntry?.audio.split('/').pop() || '';
          if (fname) trackCache.revokeTrack(fname);
        }
      }
    }
    await refreshMetadata();

    if (pendingHotSwap && pendingHotSwap.chapterIndex === chapterIndex) {
      const target = pendingHotSwap;
      pendingHotSwap = null;
      synthState = null;
      audioRev = Date.now();
      const ch = detail?.chapters.find((c) => c.index === chapterIndex);
      if (ch && alignByFile.has(ch.file)) {
        const fname = audioFilenameForChapter(ch.file);
        if (fname) trackCache.revokeTrack(fname);
        const hit = segLookup.get(target.segId);
        const ms = hit ? seekStartMSForSeg(hit.chapter, hit.seg, isImported) : 0;
        if (hit) seekGuard = { segId: hit.seg.id, until: Date.now() + 600 };
        const resolved = await resolveChapterAudioUrl(ch.file);
        if (resolved) {
          applyAudioElement(ch.file, resolved, ms, target.resume, true);
        }
        onNotify('Updated chapter audio with your pronunciation fix');
      }
      return;
    }

    if (pendingPlay && pendingPlay.chapterIndex === chapterIndex) {
      const target = pendingPlay;
      pendingPlay = null;
      synthState = null;
      audioRev = Date.now();
      const ch = detail?.chapters.find((c) => c.index === chapterIndex);
      if (ch && alignByFile.has(ch.file)) {
        const fname = audioFilenameForChapter(ch.file);
        if (fname) trackCache.revokeTrack(fname);
        const hit = target.segId ? segLookup.get(target.segId) : null;
        const ms = hit ? seekStartMSForSeg(hit.chapter, hit.seg, isImported) : 0;
        if (hit) seekGuard = { segId: hit.seg.id, until: Date.now() + 600 };
        const resolved = await resolveChapterAudioUrl(ch.file);
        if (resolved) {
          applyAudioElement(ch.file, resolved, ms, true, true);
        }
        onNotify(`Chapter ${chapterIndex} ready!`);

        if (target.renderRest && isAdmin && detail) {
          const remaining = detail.chapters.filter((c) => !c.rendered).map((c) => c.index);
          if (remaining.length > 0) {
            api
              .startRender(mountedSlug, remaining, false)
              .then(() => {
                if (!destroyed) {
                  onNotify(`Queued ${remaining.length} remaining chapter(s) in background`);
                }
              })
              .catch((e: unknown) => {
                if (!destroyed) {
                  onNotify(
                    e instanceof Error && e.message
                      ? e.message
                      : 'Could not queue remaining chapters',
                    true
                  );
                }
              });
          }
        }
      }
    }
  }

  function syncSentenceForTime(ms: number, forceFollow = false): AlignmentSegment | null {
    if (!activeAudioChapter) return null;
    if (forceFollow) {
      seekGuard = { segId: '', until: 0 };
    } else if (seekGuard.segId && Date.now() < seekGuard.until) {
      const guarded = segLookup.get(seekGuard.segId);
      if (guarded && guarded.chapter.file === activeAudioChapter.file) {
        if (ms + HIGHLIGHT_LEAD_MS >= guarded.seg.start_ms) {
          seekGuard = { segId: '', until: 0 };
        } else {
          highlightActiveSpan(guarded.seg.id, guarded.seg.spine_index, false);
          visibleSegId = guarded.seg.id;
          return guarded.seg;
        }
      } else {
        seekGuard = { segId: '', until: 0 };
      }
    }
    const found = findSegmentAtTime(activeAudioChapter, ms, lastSegIdx);
    if (found) {
      lastSegIdx = found.index;
      if (found.seg.id) {
        highlightActiveSpan(found.seg.id, found.seg.spine_index, forceFollow);
        if (activeSpanWraps && prefs.autoFollow && found.seg.id === activeSegId) {
          followWrappedSpan(found.seg, ms);
        }
        visibleSegId = found.seg.id;
      }
      return found.seg;
    }
    return null;
  }

  function followWrappedSpan(seg: AlignmentSegment, ms: number) {
    const renderer = viewEl?.renderer;
    if (!renderer || renderer.scrolled) return;
    const el = lastHighlightEl?.deref();
    if (!el || !el.isConnected) {
      activeSpanWraps = false;
      return;
    }
    const dur = seg.end_ms - seg.start_ms;
    if (!(dur > 0)) return;
    const progress = (ms + HIGHLIGHT_LEAD_MS - seg.start_ms) / dur;
    const pageSize = typeof renderer.size === 'number' ? renderer.size : 0;
    const curPage = typeof renderer.page === 'number' ? renderer.page : -1;
    const rects = el.getClientRects ? Array.from(el.getClientRects()) : [];
    const { targetPage, spansMultiplePages } = targetPageForWrappedSpan(rects, pageSize, progress);
    if (!spansMultiplePages) {
      activeSpanWraps = false;
      return;
    }
    if (targetPage > curPage && curPage >= 0 && targetPage > activeSpanTurnedPage) {
      activeSpanTurnedPage = curPage + 1;
      suppressRelocateUntil = Date.now() + 600;
      renderer.next?.();
    }
  }

  function highlightActiveSpan(segId: string, spineIndex?: number, forceFollow = false) {
    if (segId === activeSegId && !forceFollow) return;
    if (segId !== activeSegId) {
      const prevEl = lastHighlightEl?.deref();
      if (prevEl) prevEl.classList.remove('vv-active');
      activeSegId = segId;
      activeSpanWraps = false;
      activeSpanTurnedPage = -1;
    }
    if (!segId) return;

    const targetSpine =
      typeof spineIndex === 'number' ? spineIndex : parseSpineFromSegId(segId);

    const curDoc = targetSpine >= 0 ? loadedDocs.get(targetSpine) : null;
    const el = curDoc?.getElementById(segId) || null;
    if (el) {
      el.classList.add('vv-active');
      lastHighlightEl = new WeakRef(el);
      if (prefs.autoFollow) {
        const renderer = viewEl?.renderer;
        const isCurrentSection = renderer?.getContents?.()?.some((x: any) => x.index === targetSpine);
        if (isCurrentSection && renderer && curDoc?.body && !goToQueue.isInFlight && !isRendererDocMidParse(renderer)) {
          const res = scrollElementIntoFoliateViewport(renderer, el);
          activeSpanWraps = res.spansMultiplePages;
          if (!renderer.scrolled) {
            activeSpanTurnedPage = res.firstPage > 0 ? res.firstPage : res.currentPage;
          }
          if (res.scrolledOrTurned) {
            suppressRelocateUntil = Date.now() + 600;
          }
        } else if (targetSpine >= 0) {
          if (navGuard.spine !== targetSpine || Date.now() >= navGuard.until) {
            navGuard = { spine: targetSpine, until: Date.now() + 800 };
            goToQueue.goTo(targetSpine, segId, true);
          }
        }
      }
    } else if (prefs.autoFollow && targetSpine >= 0) {
      if (navGuard.spine !== targetSpine || Date.now() >= navGuard.until) {
        navGuard = { spine: targetSpine, until: Date.now() + 800 };
        goToQueue.goTo(targetSpine, segId, true);
      }
    }
  }

  function handleChapterPlaybackEnded() {
    if (isClipTransitioning) return;
    isClipTransitioning = true;
    const chs = detail?.chapters || [];
    const curIdx = chs.findIndex((c) => c.file === audioChapterFile);
    const next = curIdx >= 0 ? (isImported ? findNextAlignedChapter(curIdx, 1) : chs[curIdx + 1]) : null;
    const reachedBookEnd = sleepTimer.mode !== 'chapter' && !next && Boolean(activeAudioChapter);
    if (activeAudioChapter) {
      const endMS = Math.round((durationSec || activeAudioChapter.duration_ms / 1000) * 1000);
      const lastSeg = activeAudioChapter.segments[activeAudioChapter.segments.length - 1];
      saveProgress(activeAudioChapter.file, lastSeg?.id || activeSegId || visibleSegId, endMS, reachedBookEnd);
    }
    if (sleepTimer.consumeChapterEnd()) {
      chapterEndedAwaitingNext = true;
      playing = false;
      mediaSession.setPlaybackState('paused');
      cancelAnimationFrame(rafId);
      audioEl?.pause();
      isClipTransitioning = false;
      return;
    }
    if (reachedBookEnd) {
      isBookFinished = true;
      chapterEndedAwaitingNext = false;
      playing = false;
      mediaSession.setPlaybackState('paused');
      cancelAnimationFrame(rafId);
      audioEl?.pause();
      isClipTransitioning = false;
      onNotify('Finished book — marked as read');
      return;
    }
    if (next && alignByFile.has(next.file) && isChapterPlayable(next.file)) {
      chapterEndedAwaitingNext = false;
      if (next.spine_indices?.length) goToChapter(next, true);
      prepareOrPlayChapter(next.file, 0, { autoPlay: true, gapless: true });
      return;
    }
    chapterEndedAwaitingNext = Boolean(next);
    playing = false;
    mediaSession.setPlaybackState('paused');
    cancelAnimationFrame(rafId);
    audioEl?.pause();
    isClipTransitioning = false;
  }

  function handlePlaybackClockTick(fromRaf: boolean) {
    if (!audioEl || !activeAudioChapter || isClipTransitioning || isScrubbing) return;
    playBusyTracker.checkProgress(audioEl.currentTime || 0);
    let ms: number;
    if (chapterUsesClipOffsets(activeAudioChapter) && currentTrackFile) {
      const mapped = trackPosToChapterMs(
        activeAudioChapter,
        currentTrackFile,
        (audioEl.currentTime || 0) * 1000,
        currentClipIndex
      );
      if (!mapped) return;
      const durMS = activeAudioChapter.duration_ms || durationSec * 1000;
      ms = Math.max(0, durMS > 0 ? Math.min(mapped.localMs, durMS) : mapped.localMs);
      currentSec = ms / 1000;
      if (playing && mapped.pastClipEnd) {
        const clips = getChapterClips(activeAudioChapter);
        if (mapped.clipIdx + 1 < clips.length) {
          isClipTransitioning = true;
          prepareOrPlayChapter(activeAudioChapter.file, clips[mapped.clipIdx + 1].chapter_offset_ms, {
            autoPlay: true,
            gapless: true,
          });
        } else {
          handleChapterPlaybackEnded();
        }
        return;
      }
    } else {
      currentSec = audioEl.currentTime;
      ms = currentSec * 1000;
    }

    if (!fromRaf && !playing) return;
    let segId = activeSegId || visibleSegId;
    if (fromRaf) {
      segId = syncSentenceForTime(ms, false)?.id || visibleSegId;
    } else {
      const found = findSegmentAtTime(activeAudioChapter, ms, lastSegIdx);
      if (found) lastSegIdx = found.index;
      segId = found?.seg.id || segId;
    }
    if (Math.abs(ms - lastSavedMS) >= PROGRESS_SAVE_INTERVAL_MS) {
      saveProgress(activeAudioChapter.file, segId, Math.round(ms));
      if (!fromRaf) syncMediaSessionPosition();
    }
  }

  function startTick() {
    cancelAnimationFrame(rafId);
    const tick = () => {
      handlePlaybackClockTick(true);
      if (playing) rafId = requestAnimationFrame(tick);
    };
    rafId = requestAnimationFrame(tick);
  }

  function cancelPendingProgressSave() {
    if (progressSaveTimer) {
      clearTimeout(progressSaveTimer);
      progressSaveTimer = null;
    }
    pendingProgress = null;
  }

  function saveProgress(chFile: string, segId: string, posMS: number, finished = false) {
    cancelPendingProgressSave();
    lastSavedMS = posMS;
    inFlightProgressSaves++;
    const mode = playing || Boolean(audioEl && !audioEl.paused) ? 'listening' : 'reading';
    void saveAudioProgress(
      mountedSlug,
      { chapterFile: chFile, sentenceId: segId, positionMs: posMS, finished, mode },
      (saved) => {
        if (
          saved?.updated_at &&
          (!lastProgressUpdatedAt || Date.parse(saved.updated_at) > Date.parse(lastProgressUpdatedAt))
        ) {
          lastProgressUpdatedAt = saved.updated_at;
        }
      },
      () => {
        inFlightProgressSaves = Math.max(0, inFlightProgressSaves - 1);
      }
    );
  }

  function scheduleProgressSave(chFile: string, segId: string, posMS: number, delayMs = 650) {
    pendingProgress = { chFile, segId, posMS };
    if (progressSaveTimer) clearTimeout(progressSaveTimer);
    progressSaveTimer = setTimeout(() => {
      progressSaveTimer = null;
      const p = pendingProgress;
      pendingProgress = null;
      if (p) saveProgress(p.chFile, p.segId, p.posMS);
    }, delayMs);
  }

  function cancelPendingProgress() {
    if (progressSaveTimer) {
      clearTimeout(progressSaveTimer);
      progressSaveTimer = null;
    }
    pendingProgress = null;
  }

  function flushPendingProgress() {
    if (progressSaveTimer) {
      clearTimeout(progressSaveTimer);
      progressSaveTimer = null;
    }
    const p = pendingProgress;
    pendingProgress = null;
    if (p) saveProgress(p.chFile, p.segId, p.posMS);
  }

  function playFromSegment(segId: string, spineIndex: number) {
    if (loading || !positionRestored) return;
    readyTapToPlay = null;
    selectedSeg = null;

    // Ensure segId actually belongs to the currently viewed spine section (never reuse stale ID from another chapter)
    let effectiveSegId = segId;
    if (effectiveSegId && spineIndex >= 0) {
      const parsedSpine = parseSpineFromSegId(effectiveSegId);
      if (parsedSpine >= 0 && parsedSpine !== spineIndex) {
        effectiveSegId = '';
      }
    }

    const ch = chapterForLoc(spineIndex, effectiveSegId) || visibleChapter;
    if (ch && !alignByFile.has(ch.file)) {
      if (isImported) {
        if (detail?.summary.has_external_audio && !detail?.summary.has_alignment) {
          onNotify(
            isAdmin
              ? 'This book has a linked audiobook — open Manage book → Narration and audio to sync it.'
              : 'This book’s audiobook isn’t synced to the text yet.'
          );
          return;
        }
        const chs = detail?.chapters || [];
        const curIdx = chs.findIndex((c) => c.file === ch.file);
        const nextAligned =
          (curIdx >= 0 ? findNextAlignedChapter(curIdx, 1) : null) ||
          chs.find((c) => alignByFile.has(c.file)) ||
          null;
        if (nextAligned && isChapterPlayable(nextAligned.file)) {
          if (nextAligned.spine_indices?.length) goToChapter(nextAligned, true);
          prepareOrPlayChapter(nextAligned.file, 0, { autoPlay: true });
          onNotify(`No audio for ${ch.title} — playing ${nextAligned.title}`);
        } else {
          onNotify(`No narration audio for ${ch.title}`);
        }
        return;
      }
      if (offline.isOffline) {
        onNotify('Offline — this chapter’s audio isn’t saved on this device.', true);
        return;
      }
      triggerPriorityChapterRender(ch, effectiveSegId);
      return;
    }

    if (ch && !isChapterPlayable(ch.file)) {
      onNotify('Offline — audio for this chapter was not downloaded yet.', true);
      return;
    }

    const hit = effectiveSegId ? segLookup.get(effectiveSegId) : null;
    if (hit && (!ch || hit.chapter.file === ch.file)) {
      const startMS = seekStartMSForSeg(hit.chapter, hit.seg, isImported);
      seekGuard = { segId: hit.seg.id, until: Date.now() + 500 };
      highlightActiveSpan(hit.seg.id, hit.seg.spine_index, true);
      visibleSegId = hit.seg.id;
      prepareOrPlayChapter(hit.chapter.file, startMS, { autoPlay: true });
      return;
    }
    if (!ch) {
      onNotify('Navigate to a chapter page to start listening', true);
      return;
    }
    prepareOrPlayChapter(ch.file, 0, { autoPlay: true });
  }

  async function triggerPriorityChapterRender(ch: ChapterStatus, targetSegId: string) {
    if (isImported) {
      onNotify(`No narration audio for ${ch.title}`);
      return;
    }
    if (offline.isOffline) {
      onNotify('Reconnect to generate audio for this chapter', true);
      return;
    }
    try {
      const job = await api.startRender(mountedSlug, [ch.index], true);
      synthState = { chapterIndex: ch.index, title: ch.title, percent: 0, jobId: job.id };
      pendingPlay = { chapterIndex: ch.index, segId: targetSegId, renderRest: renderRestAfter };
      onNotify(`Generating audio for chapter ${ch.index} — it will start playing when ready`);
    } catch (e: any) {
      onNotify(e.message || 'Could not start audio generation', true);
    }
  }

  function prepareOrPlayChapter(
    chFile: string,
    startMS = 0,
    opts?: { autoPlay?: boolean; gapless?: boolean }
  ) {
    const autoPlay = opts?.autoPlay ?? true;
    const gapless = opts?.gapless ?? false;
    if (autoPlay && !audioEl) {
      isClipTransitioning = false;
      return;
    }
    const fname = audioFilenameForChapter(chFile, startMS);
    // Fast synchronous path (keeps iOS user gesture & background onended playback alive!)
    const syncResolved = fname ? trackCache.resolveTrackSync(fname, localAudioFiles) : null;
    if (syncResolved) {
      audioLoadSeq++;
      applyAudioElement(chFile, syncResolved, startMS, autoPlay, false, gapless);
      return;
    }
    // Async IndexedDB blob lookup path (only hit when jumping to a non-preloaded offline chapter)
    const seq = ++audioLoadSeq;
    resolveChapterAudioUrl(chFile, startMS)
      .then((resolved) => {
        if (seq !== audioLoadSeq) return;
        if (!resolved) {
          isClipTransitioning = false;
          if (autoPlay) {
            onNotify('Offline — audio for this chapter is not saved on this device.', true);
          }
          return;
        }
        applyAudioElement(chFile, resolved, startMS, autoPlay, false, gapless);
      })
      .catch(() => {
        if (seq === audioLoadSeq) isClipTransitioning = false;
      });
  }

  function togglePlay() {
    if (loading || !positionRestored) return;
    readyTapToPlay = null;
    if (playing && audioEl) {
      audioEl.pause();
      return;
    }
    const chs = detail?.chapters || [];
    const curIdx = activeAudioChapter ? chs.findIndex((c) => c.file === activeAudioChapter.file) : -1;
    const nextCh = curIdx >= 0 ? (isImported ? findNextAlignedChapter(curIdx, 1) : chs[curIdx + 1]) : null;
    const nextPlayable = Boolean(nextCh && alignByFile.has(nextCh.file) && isChapterPlayable(nextCh.file));
    const hasActiveOnVisible = Boolean(
      audioEl && currentLoadedSrc && activeAudioChapter && visibleChapter?.file === activeAudioChapter.file
    );
    const visibleHit = visibleSegId ? segLookup.get(visibleSegId) : null;
    const visibleSegStartMS =
      visibleHit && activeAudioChapter && visibleHit.chapter.file === activeAudioChapter.file
        ? visibleHit.seg.start_ms
        : null;

    const decision = resolveReaderTogglePlay({
      isBookFinished,
      chapterEndedAwaitingNext,
      audioEnded: Boolean(audioEl?.ended),
      hasActiveAudioOnVisibleChapter: hasActiveOnVisible,
      currentSec,
      durationSec,
      visibleSegStartMS,
      hasNextPlayableChapter: nextPlayable,
    });

    if (decision === 'restart-book') {
      isBookFinished = false;
      chapterEndedAwaitingNext = false;
      const firstCh = chs.find((c) => alignByFile.has(c.file) && isChapterPlayable(c.file));
      if (firstCh) {
        if (firstCh.spine_indices?.length) goToChapter(firstCh, true);
        prepareOrPlayChapter(firstCh.file, 0, { autoPlay: true });
        return;
      }
    }

    if (decision === 'advance-next-chapter' && nextCh && nextPlayable) {
      chapterEndedAwaitingNext = false;
      if (nextCh.spine_indices?.length) goToChapter(nextCh, true);
      prepareOrPlayChapter(nextCh.file, 0, { autoPlay: true });
      return;
    }

    if (decision === 'jump-to-visible-segment' && visibleHit) {
      isBookFinished = false;
      chapterEndedAwaitingNext = false;
      const startMS = seekStartMSForSeg(visibleHit.chapter, visibleHit.seg, isImported);
      seekGuard = { segId: visibleHit.seg.id, until: Date.now() + 500 };
      highlightActiveSpan(visibleHit.seg.id, visibleHit.seg.spine_index, true);
      prepareOrPlayChapter(visibleHit.chapter.file, startMS, { autoPlay: true });
      return;
    }

    if (decision === 'resume-current' && audioEl) {
      isBookFinished = false;
      chapterEndedAwaitingNext = false;
      audioEl.volume = 1;
      playBusyTracker.arm();
      audioEl.play().catch((err: any) => {
        playBusyTracker.clear();
        if (err?.name !== 'AbortError') {
          onNotify(err?.message || 'Could not start audio playback', true);
        }
      });
      return;
    }

    isBookFinished = false;
    chapterEndedAwaitingNext = false;
    playFromSegment(visibleSegId, visibleSpineIndex);
  }

  function restoreScrubPosition(restoreSec: number) {
    if (!audioEl || !activeAudioChapter) {
      currentSec = restoreSec;
      return;
    }
    const clamped = Math.max(0, durationSec > 0 ? Math.min(restoreSec, durationSec) : restoreSec);
    const ms = Math.round(clamped * 1000);
    if (chapterUsesClipOffsets(activeAudioChapter)) {
      const pos = chapterMsToClipPos(activeAudioChapter, ms);
      if (pos && pos.clip.track_file === currentTrackFile && currentLoadedSrc) {
        currentClipIndex = pos.clipIdx;
        const targetTrackSec = pos.trackMs / 1000;
        if (audioEl.readyState >= 1) {
          audioEl.currentTime = targetTrackSec;
        } else {
          pendingTrackSeekSec = targetTrackSec;
        }
      }
    } else if (audioEl.readyState >= 1) {
      audioEl.currentTime = clamped;
    }
    currentSec = clamped;
    syncSentenceForTime(ms, true);
    syncMediaSessionPosition(true);
  }

  function seekToSec(sec: number, debounceSave = false, deferCrossTrack = false) {
    if (!audioEl || loading || !positionRestored || !activeAudioChapter || durationSec <= 0) return;
    isBookFinished = false;
    chapterEndedAwaitingNext = false;
    const clamped = Math.max(0, Math.min(sec, durationSec || sec));
    const ms = Math.round(clamped * 1000);
    const wantPlay = playing || (isScrubbing && wasPlayingBeforeScrub);
    if (activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter)) {
      const pos = chapterMsToClipPos(activeAudioChapter, ms);
      if (pos) {
        currentSec = clamped;
        const hit = syncSentenceForTime(ms, true);
        if (pos.clip.track_file === currentTrackFile && currentLoadedSrc) {
          currentClipIndex = pos.clipIdx;
          const targetTrackSec = pos.trackMs / 1000;
          if (audioEl.readyState >= 1) {
            audioEl.currentTime = targetTrackSec;
          } else {
            pendingTrackSeekSec = targetTrackSec;
          }
          syncMediaSessionPosition(true);
        } else if (!deferCrossTrack) {
          prepareOrPlayChapter(activeAudioChapter.file, ms, { autoPlay: wantPlay });
        }
        const sid = hit?.id || activeSegId || visibleSegId;
        if (debounceSave) {
          scheduleProgressSave(activeAudioChapter.file, sid, ms, 450);
        } else {
          saveProgress(activeAudioChapter.file, sid, ms);
        }
        return;
      }
    }
    audioEl.currentTime = clamped;
    currentSec = clamped;
    const hit = syncSentenceForTime(ms, true);
    syncMediaSessionPosition(true);
    if (activeAudioChapter) {
      const sid = hit?.id || activeSegId || visibleSegId;
      if (debounceSave) {
        scheduleProgressSave(activeAudioChapter.file, sid, ms, 450);
      } else {
        saveProgress(activeAudioChapter.file, sid, ms);
      }
    }
  }

  function stepChapter(delta: number) {
    if (loading || !positionRestored) return;
    const chs = detail?.chapters || [];
    const curFile = visibleChapter?.file || audioChapterFile;
    const idx = chs.findIndex((c) => c.file === curFile);
    const next =
      isImported && playing && (delta === 1 || delta === -1)
        ? findNextAlignedChapter(idx, delta) || chs[idx + delta]
        : chs[idx + delta];
    if (!next) return;
    if (next.spine_indices?.length) {
      goToChapter(next);
    }
    if (playing) {
      if (alignByFile.has(next.file) && isChapterPlayable(next.file)) {
        prepareOrPlayChapter(next.file, 0, { autoPlay: true });
      } else {
        audioEl?.pause();
        if (isImported) {
          onNotify(`No narration audio for ${next.title}`);
        } else if (offline.isOffline) {
          onNotify('Offline — next chapter audio is not saved on this device.', true);
        } else {
          triggerPriorityChapterRender(next, '');
        }
      }
    }
  }

  async function removeAnnotationById(id: string, label: string) {
    try {
      const res = await offline.deleteAnnotation(mountedSlug, id);
      annotations = annotations.filter((a) => a.id !== id);
      selectedSeg = null;
      if (label !== 'highlight') {
        onNotify(res.offlineQueued ? `Removed ${label} (will sync when online)` : `Removed ${label}`);
      }
    } catch (e: any) {
      onNotify(e.message || 'Could not remove annotation', true);
    }
  }

  async function toggleBookmarkCurrent() {
    if (currentBookmark) {
      await removeAnnotationById(currentBookmark.id, 'bookmark');
    } else {
      await createQuickAnnotation('bookmark');
    }
  }

  async function createQuickAnnotation(
    kind: 'highlight' | 'bookmark' | 'pronunciation_flag',
    segIdOverride?: string,
    quoteOverride?: string,
    colorOverride?: string
  ) {
    // A pronunciation flag is about what was heard, so it follows the narration; bookmarks follow
    // the page being read.
    const sid =
      segIdOverride ||
      (kind === 'pronunciation_flag' ? activeSegId || visibleSegId : currentSentenceId);
    if (!sid) {
      onNotify('No sentence selected or active yet', true);
      return;
    }
    const quote =
      quoteOverride || getSpanText(sid) || (sid === visibleSegId ? visibleQuote : '') || sid;
    const chFile = segLookup.get(sid)?.chapter.file || visibleChapter?.file || audioChapterFile || '';
    try {
      const { row, offlineQueued } = await offline.createAnnotation(mountedSlug, {
        kind,
        chapter_file: chFile,
        sentence_id: sid,
        quote_text: quote,
        color: colorOverride || (kind === 'highlight' ? 'amber' : 'blue'),
      });
      annotations = [row, ...annotations.filter((a) => a.id !== row.id)];
      selectedSeg = null;
      if (kind !== 'highlight') {
        const base =
          kind === 'bookmark' ? 'Saved bookmark' : 'Flagged pronunciation for later review';
        onNotify(offlineQueued ? `${base} (will sync when online)` : base);
      }
    } catch (e: any) {
      onNotify(e.message || 'Could not save annotation', true);
    }
  }

  function openSentenceNote(sel: { id: string; text: string; spineIndex: number }) {
    const existing =
      annotations.find((a) => a.kind === 'highlight' && a.sentence_id === sel.id) ||
      annotations.find((a) => a.kind === 'bookmark' && a.sentence_id === sel.id) ||
      null;
    const chFile =
      segLookup.get(sel.id)?.chapter.file ||
      chapterForLoc(sel.spineIndex, sel.id)?.file ||
      visibleChapter?.file ||
      audioChapterFile ||
      '';
    noteTarget = {
      id: sel.id,
      text: sel.text || getSpanText(sel.id) || sel.id,
      chapterFile: chFile,
      existingId: existing?.id || null,
    };
    noteDraft = existing?.note || '';
    selectedSeg = null;
    noteOpen = true;
  }

  async function saveSentenceNote() {
    const target = noteTarget;
    if (!target || noteSaving) return;
    const text = noteDraft.trim();
    if (!text && !target.existingId) {
      noteOpen = false;
      return;
    }
    noteSaving = true;
    try {
      if (target.existingId) {
        const res = await offline.updateAnnotation(mountedSlug, target.existingId, { note: text });
        await reloadAnnotations();
        onNotify(res.offlineQueued ? 'Saved note (will sync when online)' : 'Saved note');
      } else {
        const { row, offlineQueued } = await offline.createAnnotation(mountedSlug, {
          kind: 'highlight',
          chapter_file: target.chapterFile,
          sentence_id: target.id,
          quote_text: target.text,
          color: 'amber',
          note: text,
        });
        annotations = [row, ...annotations.filter((a) => a.id !== row.id)];
        onNotify(offlineQueued ? 'Saved highlight and note (will sync when online)' : 'Saved note');
      }
      noteOpen = false;
    } catch (e: any) {
      onNotify(e?.message || 'Could not save note', true);
    } finally {
      noteSaving = false;
    }
  }

  async function switchToListenOnlyPlayer() {
    if (!onSwitchToPlayer || switchingToPlayer || !hasAnyAudio) return;
    switchingToPlayer = true;
    try {
      if (audioEl && !audioEl.paused) {
        audioEl.pause();
      }
      cancelPendingProgressSave();
      const chFile = activeAudioChapter?.file || visibleChapter?.file || '';
      const segId = activeSegId || visibleSegId || '';
      const posMs = activeAudioChapter ? Math.round(getCurrentChapterMs()) : 0;
      if (chFile) {
        await saveAudioProgress(mountedSlug, {
          chapterFile: chFile,
          sentenceId: segId,
          positionMs: posMs,
          finished: isBookFinished,
        });
      }
      onSwitchToPlayer();
    } finally {
      switchingToPlayer = false;
    }
  }

  function openQuickFix(segId: string, text: string, spineIndex?: number, chapterFileOverride?: string) {
    const parsedSpine = parseSpineFromSegId(segId);
    const spIdx =
      typeof spineIndex === 'number'
        ? spineIndex
        : parsedSpine >= 0
          ? parsedSpine
          : visibleSpineIndex;
    if (!isAdmin || isImported) return;
    const ch =
      (chapterFileOverride ? detail?.chapters.find((c) => c.file === chapterFileOverride) : null) ||
      chapterForLoc(spIdx, segId) ||
      visibleChapter;
    if (!ch) {
      onNotify('Could not determine chapter for this sentence', true);
      return;
    }
    selectedSeg = null;
    fixSegId = segId;
    fixDisplayText = text || getSpanText(segId);
    fixChapterFile = ch.file;
    fixChapterIndex = ch.index;
    fixOpen = true;
  }

  function onHotfixSaved(chIdx: number, segId: string, jobId?: string) {
    const ch = detail?.chapters.find((c) => c.index === chIdx);
    const wasPlaying = playing;
    if (playing) audioEl?.pause();
    synthState = { chapterIndex: chIdx, title: ch?.title || `Chapter ${chIdx}`, percent: 5, jobId };
    pendingHotSwap = { chapterIndex: chIdx, segId, resume: wasPlaying };
  }

  function jumpToAnnotation(a: AnnotationRow) {
    const spIdx = parseSpineFromSegId(a.sentence_id);
    if (spIdx >= 0) {
      goToQueue.goTo(spIdx, a.sentence_id);
    }
    const hit = segLookup.get(a.sentence_id);
    if (hit && isChapterPlayable(hit.chapter.file)) {
      const startMS = seekStartMSForSeg(hit.chapter, hit.seg, isImported);
      currentSec = startMS / 1000;
      seekGuard = { segId: hit.seg.id, until: Date.now() + 500 };
      highlightActiveSpan(hit.seg.id, hit.seg.spine_index, false);
      prepareOrPlayChapter(hit.chapter.file, startMS, { autoPlay: playing });
    }
  }

  function syncMediaSessionPosition(force = false) {
    if (!audioEl) return;
    const usesClips = Boolean(activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter));
    const dur = usesClips
      ? durationSec || (activeAudioChapter ? activeAudioChapter.duration_ms / 1000 : 0)
      : Number.isFinite(audioEl.duration) && audioEl.duration > 0
        ? audioEl.duration
        : durationSec;
    const pos = usesClips ? currentSec : audioEl.currentTime || 0;
    mediaSession.syncPosition(dur, pos, audioEl.playbackRate || prefs.playbackRate || 1.0, force);
  }

  function setupMediaSession() {
    mediaSession.register();
    updateMediaSession();
    syncMediaSessionPosition(true);
  }

  const nativeShare = preferNativeShare();
  const shareIcon = shareActionIcon(nativeShare);

  async function handleShareFromReader(includeChapter: boolean) {
    const ch = includeChapter ? visibleChapter : null;
    const payload = buildBookSharePayload({
      slug: mountedSlug,
      title: readerBookTitle() || detail?.summary.title || 'Book',
      author: detail?.summary.author,
      chapterFile: ch?.file,
      chapterTitle: ch?.title,
    });
    const res = await shareLink(payload, { preferNative: nativeShare });
    if (destroyed) return;
    if (res.outcome === 'copied') {
      onNotify(ch?.file ? 'Chapter link copied' : 'Link copied');
    } else if (res.outcome === 'error') {
      onNotify(res.error || 'Could not copy link', true);
    }
  }

  function readerBookTitle(): string {
    if (!detail) return '';
    return displayBookTitle(
      detail.summary.title,
      detail.summary.subtitle,
      detail.summary.series || detail.series_links?.[0]?.series_name
    );
  }

  function updateMediaSession() {
    if (!detail) return;
    const displayTitle = readerBookTitle() || detail.summary.title;
    mediaSession.updateMetadata({
      book: detail.summary,
      title: activeAudioChapter?.title || visibleChapter?.title || displayTitle,
      artist: detail.summary.author || 'Varrovox',
      album: displayTitle,
    });
  }

  function findButtonOrLinkTarget(target: EventTarget | null): HTMLElement | null {
    if (!target || typeof (target as HTMLElement).closest !== 'function') return null;
    return (target as HTMLElement).closest('button, a[href], [role="button"]') as HTMLElement | null;
  }

  function findVisibleFocusables(root: HTMLElement | null): HTMLElement[] {
    if (!root) return [];
    const nodes = root.querySelectorAll<HTMLElement>(
      'button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    );
    const out: HTMLElement[] = [];
    for (const el of nodes) {
      const style = window.getComputedStyle(el);
      if (style.display === 'none' || style.visibility === 'hidden') continue;
      const rect = el.getBoundingClientRect();
      if (rect.width === 0 && rect.height === 0) continue;
      out.push(el);
    }
    return out;
  }

  function hasAnyOverlayOpen(): boolean {
    return (
      tocOpen ||
      searchOpen ||
      settingsOpen ||
      moreOpen ||
      speedOpen ||
      sleepOpen ||
      annOpen ||
      fixOpen ||
      noteOpen ||
      removeOfflineConfirmOpen ||
      hasOpenDialog()
    );
  }

  let swallowSpaceKeyup = false;

  function onKeyup(e: KeyboardEvent) {
    if (e.code === 'Space' && swallowSpaceKeyup) {
      swallowSpaceKeyup = false;
      e.preventDefault();
      e.stopPropagation();
    }
  }

  function onKeydown(e: KeyboardEvent) {
    // All reader overlays are native <dialog> modals and own their own Escape/focus handling.
    if (hasAnyOverlayOpen()) {
      return;
    }

    // Tab while chrome is hidden reveals chrome first so focus never lands on invisible controls.
    if (e.code === 'Tab' && isChromeHidden) {
      e.preventDefault();
      chromeHidden = false;
      chromeTapLockUntil = Date.now() + 600;
      const backwards = e.shiftKey;
      requestAnimationFrame(() => {
        if (backwards) {
          const list = findVisibleFocusables(transportEl);
          const fallback = findVisibleFocusables(topBarEl);
          (list[list.length - 1] || fallback[fallback.length - 1])?.focus();
        } else {
          const list = findVisibleFocusables(topBarEl);
          (list[0] || findVisibleFocusables(transportEl)[0])?.focus();
        }
      });
      return;
    }

    // Text entry, selects, range sliders, switches, and radios keep all of their own keys.
    if (isTextOrRangeTarget(e.target)) {
      if (e.code === 'Escape') {
        if (selectedSeg) {
          e.preventDefault();
          selectedSeg = null;
        } else if (chromeHidden) {
          e.preventDefault();
          chromeHidden = false;
        }
      }
      return;
    }

    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'f') {
      e.preventDefault();
      moreOpen = false;
      settingsOpen = false;
      searchOpen = true;
      return;
    }

    const btnOrLink = findButtonOrLinkTarget(e.target);

    if (e.code === 'Space') {
      // On a button/link, Space activates the control only when it was reached by keyboard;
      // otherwise (clicked, or focus returned after a pointer-opened dialog) Space toggles playback.
      if (isKeyboardFocusedControl(btnOrLink)) return;
      e.preventDefault();
      swallowSpaceKeyup = true;
      togglePlay();
    } else if (e.code === 'ArrowRight' && !e.altKey && !e.metaKey && !e.ctrlKey) {
      e.preventDefault();
      if (prefs.flow === 'paginated') viewEl?.next();
      else seekToSec(currentSec + SKIP_FORWARD_SECONDS);
    } else if (e.code === 'ArrowLeft' && !e.altKey && !e.metaKey && !e.ctrlKey) {
      e.preventDefault();
      if (prefs.flow === 'paginated') viewEl?.prev();
      else seekToSec(currentSec - SKIP_BACK_SECONDS);
    } else if (e.code === 'Escape') {
      if (selectedSeg) {
        e.preventDefault();
        selectedSeg = null;
      } else {
        e.preventDefault();
        chromeHidden = !chromeHidden;
        if (!chromeHidden) chromeTapLockUntil = Date.now() + 600;
      }
    }
  }
</script>

<svelte:window onkeydown={onKeydown} onkeyup={onKeyup} onblur={() => (swallowSpaceKeyup = false)} />

<div
  bind:this={shellEl}
  class={['reader-shell', themeClass, { 'chrome-hidden': isChromeHidden }]}
  data-theme={prefs.theme}
>
  <h1 class="sr-only">{readerBookTitle() || mountedSlug}</h1>

  <header bind:this={topBarEl} class="r-top" inert={isChromeHidden}>
    <div class="r-top-left">
      <IconButton icon="arrow-left" label="Back to book" onclick={onBack} />
      <IconButton
        icon="list"
        label="Chapters"
        expanded={tocOpen}
        onclick={() => {
          moreOpen = false;
          settingsOpen = false;
          tocOpen = !tocOpen;
          if (tocOpen) tocScrollTrigger++;
        }}
      />
      {#if canGoBack}
        <IconButton
          icon="undo"
          label="Return to previous location"
          onclick={() => {
            viewEl?.history?.back?.();
            canGoBack = Boolean(viewEl?.history?.canGoBack);
          }}
        />
      {/if}
    </div>

    <div class="r-title">
      {#if offline.isOffline}
        <span class="r-off-status" title="Reading and playing from offline storage">
          <Icon name="wifi-off" size="sm" label="Offline" />
        </span>
      {/if}
      <span class="r-book">{readerBookTitle() || mountedSlug}</span>
      {#if visibleChapter}
        <span class="r-ch"> · {visibleChapter.title}</span>
      {/if}
      {#if bookPct >= 0}
        <span class="r-pct">{bookPct}%</span>
      {/if}
    </div>

    <div class="r-top-right">
      <IconButton
        icon="search"
        label="Search book"
        title="Search book (Ctrl/Cmd+F)"
        expanded={searchOpen}
        onclick={() => {
          moreOpen = false;
          settingsOpen = false;
          tocOpen = false;
          searchOpen = !searchOpen;
        }}
      />
      <button
        type="button"
        class={['r-top-btn', 'r-notes-btn', { 'is-active': annOpen }]}
        aria-label={notesAriaLabel}
        aria-expanded={annOpen}
        title={notesAriaLabel}
        onclick={() => {
          moreOpen = false;
          settingsOpen = false;
          annOpen = true;
        }}
      >
        <Icon name="bookmark" size="md" />
        {#if annotations.length > 0}
          <span class="r-flag-count" aria-hidden="true">{annotations.length}</span>
        {/if}
      </button>
      <button
        type="button"
        class={['r-top-btn', 'r-aa-btn', { 'is-active': settingsOpen }]}
        aria-label="Appearance"
        aria-expanded={settingsOpen}
        title="Appearance"
        onclick={() => {
          moreOpen = false;
          settingsOpen = !settingsOpen;
        }}
      >
        Aa
      </button>
    </div>
  </header>

  <div bind:this={stageEl} class="r-stage" tabindex="-1">
    {#if loadError}
      <div class="r-msg">
        <p class="r-msg-copy">{loadError}</p>
        <Button variant="secondary" icon="arrow-left" onclick={onBack}>Back to book</Button>
      </div>
    {:else}
      {#if loading}
        <div class="r-loading">{loadingLabel}</div>
      {/if}
      <foliate-view bind:this={viewEl} class="foliate-host"></foliate-view>
      {#if prefs.flow === 'paginated' && !loading}
        <button
          type="button"
          class="page-edge left"
          aria-label="Previous page"
          tabindex={isChromeHidden ? -1 : 0}
          onclick={(e) => {
            e.stopPropagation();
            chromeHidden = true;
            viewEl?.goLeft?.();
          }}
        >
          <Icon name="chevron-left" size="lg" />
        </button>
        <button
          type="button"
          class="page-edge right"
          aria-label="Next page"
          tabindex={isChromeHidden ? -1 : 0}
          onclick={(e) => {
            e.stopPropagation();
            chromeHidden = true;
            viewEl?.goRight?.();
          }}
        >
          <Icon name="chevron-right" size="lg" />
        </button>
      {/if}
    {/if}

    {#if selectedSeg}
      {@const sel = selectedSeg}
      {@const playActionFull = selectedChapterUnrendered ? 'Generate & play' : 'Play from here'}
      {@const playActionShort = selectedChapterUnrendered ? 'Generate' : 'Play'}
      <div
        class={['sel-bar', { 'sel-bar-top': sel.place === 'top' }]}
        role="toolbar"
        aria-label="Sentence actions"
      >
        <div class="sel-row-main">
          <button
            type="button"
            class="sel-btn sel-btn-primary"
            aria-label={playActionFull}
            title={playActionFull}
            onclick={() => playFromSegment(sel.id, sel.spineIndex)}
          >
            <Icon name="play" size="md" />
            <span class="sel-lbl-short" aria-hidden="true">{playActionShort}</span>
            <span class="sel-lbl-full" aria-hidden="true">{playActionFull}</span>
          </button>

          <button
            type="button"
            class={['sel-btn', 'sel-btn-secondary', { 'is-active': Boolean(selectedBookmark) }]}
            aria-label={selectedBookmark ? 'Remove bookmark' : 'Bookmark sentence'}
            aria-pressed={Boolean(selectedBookmark)}
            title={selectedBookmark ? 'Remove bookmark' : 'Bookmark sentence'}
            onclick={() => {
              if (selectedBookmark) {
                removeAnnotationById(selectedBookmark.id, 'bookmark');
              } else {
                createQuickAnnotation('bookmark', sel.id, sel.text);
              }
            }}
          >
            <Icon name={selectedBookmark ? 'bookmark-filled' : 'bookmark'} size="md" />
            <span class="sel-lbl-full" aria-hidden="true">
              {selectedBookmark ? 'Bookmarked' : 'Bookmark'}
            </span>
          </button>

          <button
            type="button"
            class={['sel-btn', 'sel-btn-secondary', { 'is-active': Boolean(selectedNoteOwner?.note) }]}
            aria-label={selectedNoteOwner?.note ? 'Edit note' : 'Add note'}
            title={selectedNoteOwner?.note ? 'Edit note' : 'Add note'}
            onclick={() => openSentenceNote(sel)}
          >
            <Icon name="pencil" size="md" />
            <span class="sel-lbl-full" aria-hidden="true">
              {selectedNoteOwner?.note ? 'Edit note' : 'Add note'}
            </span>
          </button>

          {#if !isImported && hasAnyAudio}
            {#if isAdmin && !offline.isOffline}
              <button
                type="button"
                class="sel-btn sel-btn-secondary"
                aria-label="Fix pronunciation"
                title="Fix pronunciation"
                onclick={() => openQuickFix(sel.id, sel.text, sel.spineIndex)}
              >
                <Icon name="narrator" size="md" />
                <span class="sel-lbl-full" aria-hidden="true">Fix audio</span>
              </button>
            {:else}
              <button
                type="button"
                class="sel-btn sel-btn-secondary"
                aria-label="Flag pronunciation"
                title="Flag pronunciation"
                onclick={() => createQuickAnnotation('pronunciation_flag', sel.id, sel.text)}
              >
                <Icon name="flag" size="md" />
                <span class="sel-lbl-full" aria-hidden="true">Flag audio</span>
              </button>
            {/if}
          {/if}

          <span class="sel-dismiss">
            <IconButton icon="x" label="Dismiss" onclick={() => (selectedSeg = null)} />
          </span>
        </div>

        <div class="sel-row-hl">
          {#if selectedHighlight}
            <button
              type="button"
              class="sel-btn sel-btn-danger"
              aria-label="Remove highlight"
              title="Remove highlight"
              onclick={() => removeAnnotationById(selectedHighlight!.id, 'highlight')}
            >
              <Icon name="highlighter" size="md" />
              <span class="sel-lbl-short" aria-hidden="true">Remove highlight</span>
              <span class="sel-lbl-full" aria-hidden="true">Remove highlight</span>
            </button>
          {:else}
            <span class="sel-hl-label" aria-hidden="true">Highlight</span>
            <div class="hl-swatches" role="group" aria-label="Highlight color">
              <button
                type="button"
                class="swatch-btn"
                aria-label="Highlight yellow"
                title="Highlight yellow"
                onclick={() => createQuickAnnotation('highlight', sel.id, sel.text, 'amber')}
              >
                <span class="swatch-dot swatch-yellow" aria-hidden="true"></span>
              </button>
              <button
                type="button"
                class="swatch-btn"
                aria-label="Highlight green"
                title="Highlight green"
                onclick={() => createQuickAnnotation('highlight', sel.id, sel.text, 'green')}
              >
                <span class="swatch-dot swatch-green" aria-hidden="true"></span>
              </button>
              <button
                type="button"
                class="swatch-btn"
                aria-label="Highlight blue"
                title="Highlight blue"
                onclick={() => createQuickAnnotation('highlight', sel.id, sel.text, 'blue')}
              >
                <span class="swatch-dot swatch-blue" aria-hidden="true"></span>
              </button>
            </div>
          {/if}
        </div>
      </div>
    {/if}
  </div>

  <!-- Hidden persistent audio element (reused across chapters for iOS background playback) -->
  <audio
    bind:this={audioEl}
    preload="metadata"
    onloadedmetadata={() => {
      // When applyAudioElement has an active onReady handler (`cleanupAudioReady !== null`),
      // let onReady handle pendingTrackSeekSec + durationSec once so the two listeners never race.
      if (audioEl && !cleanupAudioReady) {
        const usesClips = Boolean(activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter));
        if (!usesClips && Number.isFinite(audioEl.duration) && audioEl.duration > 0) {
          durationSec = audioEl.duration;
        } else if (activeAudioChapter && activeAudioChapter.duration_ms > 0) {
          durationSec = activeAudioChapter.duration_ms / 1000;
        }
        if (pendingTrackSeekSec !== null) {
          const seekSec = pendingTrackSeekSec;
          pendingTrackSeekSec = null;
          try {
            audioEl.currentTime = seekSec;
          } catch {}
        }
        audioEl.playbackRate = prefs.playbackRate;
        syncMediaSessionPosition(true);
      }
    }}
    onplay={() => {
      playing = true;
      isClipTransitioning = false;
      isBookFinished = false;
      readyTapToPlay = null;
      if (audioEl && sleepTimer.mode !== 'timed') audioEl.volume = 1;
      mediaSession.setPlaybackState('playing');
      updateMediaSession();
      syncMediaSessionPosition(true);
      startTick();
      if (audioChapterFile) preloadNextChapterAudio(audioChapterFile);
    }}
    onplaying={() => {
      playBusyTracker.clear();
    }}
    oncanplay={() => {
      playBusyTracker.clear();
    }}
    onwaiting={() => {
      if (playing) playBusyTracker.arm();
    }}
    onpause={() => {
      playing = false;
      playBusyTracker.clear();
      mediaSession.setPlaybackState('paused');
      cancelAnimationFrame(rafId);
      if (audioEl && activeAudioChapter && !isBookFinished && !isClipTransitioning) {
        const ms = getCurrentChapterMs();
        const hit = findSegmentAtTime(activeAudioChapter, ms, lastSegIdx);
        saveProgress(activeAudioChapter.file, hit?.seg.id || activeSegId || visibleSegId, ms);
        syncMediaSessionPosition(true);
      }
    }}
    ontimeupdate={() => {
      // Runs even when screen is locked / backgrounded (when rAF is suspended on iOS),
      // keeping currentSec, clip transitions, lock-screen MediaSession skips, and saved progress accurate.
      handlePlaybackClockTick(false);
    }}
    onseeked={() => {
      if (audioEl) {
        const ms = getCurrentChapterMs();
        currentSec = ms / 1000;
        if (!seekGuard.segId || Date.now() >= seekGuard.until) {
          syncSentenceForTime(ms, true);
        }
        syncMediaSessionPosition(true);
      }
    }}
    onerror={() => {
      playing = false;
      playBusyTracker.clear();
      mediaSession.setPlaybackState('paused');
      isClipTransitioning = false;
      cancelAnimationFrame(rafId);
      if (currentLoadedSrc && !destroyed) {
        onNotify(
          offline.isOffline
            ? 'Offline — could not play local chapter audio.'
            : 'Audio failed to load — tap Play to retry.',
          true
        );
      }
    }}
    onended={() => {
      playBusyTracker.clear();
      if (isClipTransitioning) return;
      if (activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter)) {
        const clips = getChapterClips(activeAudioChapter);
        if (currentClipIndex + 1 < clips.length) {
          isClipTransitioning = true;
          prepareOrPlayChapter(activeAudioChapter.file, clips[currentClipIndex + 1].chapter_offset_ms, {
            autoPlay: true,
            gapless: true,
          });
          return;
        }
      }
      handleChapterPlaybackEnded();
    }}
  ></audio>

  {#if !loading && !loadError}
    <div
      class={['r-quiet-bar', { 'is-visible': isChromeHidden, 'is-playing': playing }]}
      aria-hidden={!isChromeHidden}
    >
      {#if playing}
        <div class="r-quiet-track" aria-hidden="true">
          <div class="r-quiet-fill" style={`width: ${audioProgressPct}%`}></div>
        </div>
      {/if}
      <div class="r-quiet-inner">
        <div class="r-quiet-left">
          {#if offline.isOffline}
            <span class="r-quiet-off" aria-hidden="true">
              <Icon name="wifi-off" size="sm" />
            </span>
          {/if}
          {#if quietChapterLabel}
            <span class="r-quiet-ch">{quietChapterLabel}</span>
          {/if}
          {#if quietRemainingText}
            <span class="r-quiet-clock">{quietRemainingText}</span>
          {/if}
        </div>
        <div class="r-quiet-right">
          {#if playing}
            <button
              type="button"
              class="r-quiet-pause"
              tabindex="-1"
              aria-label="Pause narration"
              title="Pause narration"
              onclick={(e) => {
                e.stopPropagation();
                audioEl?.pause();
              }}
            >
              <span class="r-quiet-pause-pill">
                <Icon name="pause" size="sm" />
                <span>Pause</span>
              </span>
            </button>
          {:else if quietReadingPosText}
            <span class="r-quiet-pct">{quietReadingPosText}</span>
          {/if}
        </div>
      </div>
    </div>
  {/if}

  <footer
    bind:this={transportEl}
    class={['r-transport', { 'r-transport-quiet': showTextOnlyFooter }]}
    inert={isChromeHidden}
  >
    {#if synthState}
      <div class="t-banner">
        <StatusLine icon="activity" text={`Generating ${synthState.title}… ${synthState.percent}%`} />
      </div>
    {:else if readyTapToPlay}
      <div class="t-banner">
        <StatusLine icon="narrator" text="Audio ready" />
        <Button
          variant="primary"
          icon="play"
          onclick={() => {
            const r = readyTapToPlay!;
            readyTapToPlay = null;
            prepareOrPlayChapter(r.chapterFile, r.startMS, { autoPlay: true });
          }}
        >
          Tap to play
        </Button>
      </div>
    {:else if sleepTimer.active && !showTextOnlyFooter}
      <div class="t-banner t-mob-banner">
        <button
          type="button"
          class="t-sleep-pill"
          aria-label={
            sleepTimer.mode === 'timed'
              ? `Sleep timer: ${fmtClock(sleepTimer.remainingSec)} left. Tap to adjust`
              : 'Sleep timer: end of chapter. Tap to adjust'
          }
          onclick={() => {
            settingsOpen = false;
            moreOpen = false;
            sleepOpen = true;
          }}
        >
          <Icon name="moon" size="sm" />
          <span class={sleepTimer.mode === 'timed' ? 't-mono-val' : 't-extra-lbl'}>
            {sleepTimer.mode === 'timed'
              ? `Sleep · ${fmtClock(sleepTimer.remainingSec)}`
              : 'Sleep · end of chapter'}
          </span>
        </button>
      </div>
    {/if}

    {#if showTextOnlyFooter}
      <div class="t-textonly-row">
        <div class="t-textonly-pos">
          {#if visibleChapter && detail}
            <span class="t-textonly-ch">
              Ch. {visibleChapter.index} of {detail.chapters.length}
            </span>
            <span class="t-textonly-title">
              <span aria-hidden="true">·</span>
              {visibleChapter.title}
            </span>
          {:else}
            <span class="t-textonly-ch">Text only</span>
          {/if}
        </div>
        <div class="t-textonly-actions">
          {#if !isImported && visibleChapter && !offline.isOffline}
            <Button
              variant="secondary"
              icon="narrator"
              disabled={loading || !positionRestored}
              onclick={togglePlay}
            >
              Generate audio
            </Button>
          {/if}
          <button
            type="button"
            class={['t-aux-btn', 't-more-btn', { 'is-active': moreOpen }]}
            aria-label={currentBookmark ? 'More options (bookmarked)' : 'More options'}
            aria-expanded={moreOpen}
            title="More options"
            onclick={() => {
              settingsOpen = false;
              moreOpen = !moreOpen;
            }}
          >
            <Icon name="more" size="md" />
            {#if currentBookmark}
              <span class="t-dot" aria-hidden="true"></span>
            {/if}
          </button>
        </div>
      </div>
    {:else}
      <div class="t-row">
        <div class="t-controls">
          <TransportControls
            variant="docked"
            {playing}
            busy={playBusyTracker.busy}
            playText={needsGenerate ? 'Generate' : ''}
            playLabel={playing ? 'Pause' : needsGenerate ? 'Generate audio and play' : 'Play'}
            backSeconds={SKIP_BACK_SECONDS}
            forwardSeconds={SKIP_FORWARD_SECONDS}
            canPrevChapter={hasPrevChapter}
            canNextChapter={hasNextChapter}
            disabled={loading || !positionRestored || !detail}
            skipDisabled={loading || !positionRestored || !activeAudioChapter}
            onPrevChapter={() => stepChapter(-1)}
            onSkipBack={() => seekToSec(currentSec - SKIP_BACK_SECONDS)}
            onTogglePlay={togglePlay}
            onSkipForward={() => seekToSec(currentSec + SKIP_FORWARD_SECONDS)}
            onNextChapter={() => stepChapter(1)}
          >
            {#snippet leading()}
              <button
                type="button"
                class="t-aux-btn t-mob-only"
                aria-label={`Playback speed ${formatSpeed(prefs.playbackRate)}`}
                title="Playback speed"
                onclick={() => {
                  settingsOpen = false;
                  moreOpen = false;
                  speedOpen = true;
                }}
              >
                <span class="t-mono-val">{formatSpeed(prefs.playbackRate)}</span>
              </button>
            {/snippet}

            {#snippet trailing()}
              <button
                type="button"
                class={['t-aux-btn', 't-more-btn', 't-mob-only', { 'is-active': moreOpen }]}
                aria-label={currentBookmark ? 'More options (bookmarked)' : 'More options'}
                aria-expanded={moreOpen}
                title="More options"
                onclick={() => {
                  settingsOpen = false;
                  moreOpen = !moreOpen;
                }}
              >
                <Icon name="more" size="md" />
                {#if currentBookmark}
                  <span class="t-dot" aria-hidden="true"></span>
                {/if}
              </button>
            {/snippet}
          </TransportControls>
        </div>

        <div class="t-scrub">
          <PlaybackScrubber
            variant="docked"
            {currentSec}
            {durationSec}
            playbackRate={prefs.playbackRate}
            disabled={loading || !positionRestored || !activeAudioChapter}
            label="Audio playback position"
            scrubKey={audioChapterFile}
            onScrubStart={() => {
              if (!isScrubbing) {
                isScrubbing = true;
                wasPlayingBeforeScrub = playing;
              }
            }}
            onScrubPreview={(sec) => {
              if (!isScrubbing) {
                isScrubbing = true;
                wasPlayingBeforeScrub = playing;
              }
              seekToSec(sec, true, true);
            }}
            onScrubCommit={(sec) => {
              seekToSec(sec, false, false);
              isScrubbing = false;
              wasPlayingBeforeScrub = false;
            }}
            onScrubCancel={(restoreSec) => {
              cancelPendingProgress();
              isScrubbing = false;
              wasPlayingBeforeScrub = false;
              restoreScrubPosition(restoreSec);
            }}
          />
        </div>

        <div class="t-extras">
          <button
            type="button"
            class="t-aux-btn"
            aria-label={`Playback speed ${formatSpeed(prefs.playbackRate)}`}
            title="Playback speed"
            onclick={() => {
              settingsOpen = false;
              moreOpen = false;
              speedOpen = true;
            }}
          >
            <span class="t-mono-val">{formatSpeed(prefs.playbackRate)}</span>
          </button>

          <button
            type="button"
            class={['t-aux-btn', { 'is-active': sleepTimer.active }]}
            aria-label={
              sleepTimer.mode === 'timed'
                ? `Sleep timer: ${fmtClock(sleepTimer.remainingSec)} left`
                : sleepTimer.mode === 'chapter'
                  ? 'Sleep timer: end of chapter'
                  : 'Sleep timer'
            }
            title={
              sleepTimer.mode === 'timed'
                ? `Sleep timer: ${fmtClock(sleepTimer.remainingSec)} left`
                : sleepTimer.mode === 'chapter'
                  ? 'Sleep timer: end of chapter'
                  : 'Sleep timer'
            }
            onclick={() => {
              settingsOpen = false;
              moreOpen = false;
              sleepOpen = true;
            }}
          >
            <Icon name="moon" size="md" />
            {#if sleepTimer.mode === 'timed'}
              <span class="t-mono-val">{fmtClock(sleepTimer.remainingSec)}</span>
            {:else if sleepTimer.mode === 'chapter'}
              <span class="t-extra-lbl">End ch</span>
            {/if}
          </button>

          {#if hasAnyAudio && onSwitchToPlayer}
            <button
              type="button"
              class="t-aux-btn"
              disabled={switchingToPlayer}
              aria-label="Listen-only audio player"
              title="Switch to listen-only player"
              onclick={() => void switchToListenOnlyPlayer()}
            >
              <Icon name="headphones" size="md" />
            </button>
          {/if}

          <button
            type="button"
            class={['t-aux-btn', { 'is-active': Boolean(currentBookmark) }]}
            aria-label={currentBookmark ? 'Remove bookmark' : 'Bookmark sentence'}
            aria-pressed={Boolean(currentBookmark)}
            title={currentBookmark ? 'Remove bookmark on current sentence' : 'Bookmark current sentence'}
            onclick={toggleBookmarkCurrent}
          >
            <Icon name={currentBookmark ? 'bookmark-filled' : 'bookmark'} size="md" />
          </button>

          {#if !isImported && hasAnyAudio}
            <button
              type="button"
              class="t-aux-btn"
              aria-label="Flag pronunciation"
              title="Flag current sentence pronunciation"
              onclick={() => createQuickAnnotation('pronunciation_flag')}
            >
              <Icon name="flag" size="md" />
              <span class="t-extra-lbl">Flag</span>
            </button>
          {/if}

          <button
            type="button"
            class={['t-aux-btn', 't-more-btn', { 'is-active': moreOpen }]}
            aria-label="More options"
            aria-expanded={moreOpen}
            title="More options"
            onclick={() => {
              settingsOpen = false;
              moreOpen = !moreOpen;
            }}
          >
            <Icon name="more" size="md" />
          </button>
        </div>
      </div>
    {/if}
  </footer>

  <ReaderSettingsSheet bind:open={settingsOpen} bind:prefs />

  <ReaderMoreSheet
    bind:open={moreOpen}
    slug={mountedSlug}
    hasDetail={Boolean(detail)}
    {visibleChapter}
    {showTextOnlyFooter}
    {hasPrevChapter}
    {hasNextChapter}
    hasBookmark={Boolean(currentBookmark)}
    {isAdmin}
    {isImported}
    {hasAnyAudio}
    canSwitchToPlayer={Boolean(onSwitchToPlayer)}
    {switchingToPlayer}
    playbackRate={prefs.playbackRate}
    sleepMode={sleepTimer.mode}
    sleepRemainingSec={sleepTimer.remainingSec}
    bind:autoFollow={prefs.autoFollow}
    bind:renderRestAfter
    {nativeShare}
    {shareIcon}
    {offlineInfo}
    {offlineDownload}
    {offlineNeedsUpdate}
    {playingFromOffline}
    {usingOfflineEpub}
    bind:offlineError
    onStepChapter={(d) => stepChapter(d)}
    onToggleBookmark={toggleBookmarkCurrent}
    onFlagAudio={() => createQuickAnnotation('pronunciation_flag')}
    onSwitchToPlayer={() => void switchToListenOnlyPlayer()}
    onOpenSpeed={() => (speedOpen = true)}
    onOpenSleep={() => (sleepOpen = true)}
    onShare={(inc) => void handleShareFromReader(inc)}
    onSaveOffline={saveCurrentBookOffline}
    onRequestRemoveOffline={requestRemoveBookOffline}
  />

<ConfirmDialog
  bind:open={removeOfflineConfirmOpen}
  title="Remove offline copy?"
  message="This removes the downloaded text and audio for this book from this device. Your reading position and notes stay saved."
  confirmLabel="Remove"
  tone="danger"
  onconfirm={performRemoveBookOffline}
/>

<SpeedSheet
  bind:open={speedOpen}
  rate={prefs.playbackRate}
  onSelect={(rate) => (prefs.playbackRate = rate)}
/>

<SleepSheet
  bind:open={sleepOpen}
  mode={sleepTimer.mode}
  remainingSec={sleepTimer.remainingSec}
  onOff={() => sleepTimer.clear(true)}
  onMinutes={(mins) => sleepTimer.setMinutes(mins)}
  onEndOfChapter={() => sleepTimer.setEndOfChapter()}
  onExtend={(mins) => sleepTimer.extend(mins)}
/>

  <ReaderSearchDialog
    bind:open={searchOpen}
    {viewEl}
    onJump={jumpToSearchCfi}
    {onNotify}
  />

  <Dialog
    bind:open={tocOpen}
    title="Chapters"
    subtitle={detail ? `${detail.chapters.length} ${detail.chapters.length === 1 ? 'chapter' : 'chapters'}` : undefined}
    placement="start"
  >
    <PlayerChaptersList items={tocItems} scrollTrigger={tocScrollTrigger} stickyFilter />
  </Dialog>

  <ReaderNoteDialog
    bind:open={noteOpen}
    quote={noteTarget?.text || ''}
    editing={Boolean(noteTarget?.existingId)}
    bind:noteDraft
    saving={noteSaving}
    onSave={saveSentenceNote}
  />

{#if isAdmin && !isImported}
  <QuickFixDialog
    bind:open={fixOpen}
    slug={mountedSlug}
    lang={detail?.config.lang || 'b'}
    chapterFile={fixChapterFile}
    chapterIndex={fixChapterIndex}
    segId={fixSegId}
    displayText={fixDisplayText}
    onSaved={onHotfixSaved}
    onRestoreFocus={() => stageEl?.focus({ preventScroll: true })}
    {onNotify}
  />
{/if}

<AnnotationsDrawer
  bind:open={annOpen}
  slug={mountedSlug}
  {annotations}
  chapters={detail?.chapters || []}
  {isAdmin}
  {isImported}
  hasAudio={hasAnyAudio}
  {currentUserId}
  onJump={jumpToAnnotation}
  onFixFlag={(a) => openQuickFix(a.sentence_id, a.quote_text, undefined, a.chapter_file)}
  onChanged={reloadAnnotations}
  {onNotify}
/>
</div>

<style>
  :global(html.qs:has(.reader-shell)) {
    scrollbar-gutter: auto;
    overflow: hidden;
  }

  .reader-shell {
    position: fixed;
    inset: 0;
    z-index: var(--z-chrome);
    display: flex;
    flex-direction: column;
    background: var(--color-bg);
    color: var(--color-ink);
    font-family: var(--font-sans);
  }

  .r-top {
    position: fixed;
    top: 0;
    left: 0;
    right: 0;
    z-index: 6;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-1);
    height: calc(var(--topbar-height) + var(--border-hairline) + var(--safe-top));
    padding: calc(var(--space-1) + var(--safe-top))
      calc(var(--space-1) + env(safe-area-inset-right, 0px))
      var(--space-1)
      calc(var(--space-1) + env(safe-area-inset-left, 0px));
    background: var(--color-surface);
    color: var(--color-ink);
    border-bottom: var(--border-hairline) solid var(--color-line);
    box-shadow: var(--shadow-overlay);
    transition:
      transform var(--duration-ui) var(--ease-out),
      opacity var(--duration-ui) var(--ease-out);
  }
  .reader-shell.chrome-hidden .r-top {
    transform: translateY(-100%);
    opacity: 0;
    box-shadow: none;
    pointer-events: none;
  }
  .reader-shell.chrome-hidden .page-edge {
    opacity: 0;
  }
  .r-top-left,
  .r-top-right {
    display: flex;
    align-items: center;
    gap: 0;
    flex-shrink: 0;
  }
  .r-top-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-1);
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: var(--border-hairline) solid transparent;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: 1;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition:
      background var(--duration-press) var(--ease-out),
      color var(--duration-press) var(--ease-out);
  }
  .r-top-btn:active {
    opacity: var(--opacity-press);
  }
  .r-top-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }
  .r-top-btn.is-active {
    background: var(--color-surface-subtle);
    color: var(--color-ink);
  }
  .r-aa-btn {
    letter-spacing: var(--tracking-tight);
  }
  .r-flag-count {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-secondary);
    line-height: 1;
  }
  .r-title {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-1);
    overflow: hidden;
    padding: 0 var(--space-1);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
  }
  .r-off-status {
    display: inline-flex;
    align-items: center;
    color: var(--color-ink-tertiary);
    flex-shrink: 0;
  }
  .r-pct {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
    flex-shrink: 0;
    margin-left: var(--space-1);
  }
  .r-book,
  .r-ch {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .r-ch {
    flex-shrink: 1;
    color: var(--color-ink-secondary);
    display: none;
  }
  .hl-swatches {
    display: inline-flex;
    align-items: center;
    gap: 0;
  }
  .swatch-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0;
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }
  .swatch-btn:active {
    background: var(--color-surface-subtle);
    transform: scale(var(--press-scale));
  }
  .swatch-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }
  .swatch-dot {
    width: var(--icon-brand);
    height: var(--icon-brand);
    border-radius: var(--radius-lg);
    border: var(--border-hairline) solid var(--color-line-strong);
    display: block;
  }
  .swatch-yellow {
    background: var(--color-hl-yellow-swatch);
  }
  .swatch-green {
    background: var(--color-hl-green-swatch);
  }
  .swatch-blue {
    background: var(--color-hl-blue-swatch);
  }
  .r-stage {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow: hidden;
    box-sizing: border-box;
    padding: var(--safe-top)
      env(safe-area-inset-right, 0px)
      calc(var(--reader-status-height) + var(--safe-bottom))
      env(safe-area-inset-left, 0px);
  }
  .r-stage:focus {
    outline: none;
  }
  .foliate-host {
    display: block;
    width: 100%;
    height: 100%;
  }
  .r-loading {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    pointer-events: none;
    color: var(--color-ink-secondary);
    font-size: var(--text-sm);
  }
  .r-msg {
    max-width: var(--prose-max);
    margin: calc(var(--topbar-height) + var(--space-12)) auto var(--space-14);
    padding: 0 var(--space-5);
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--space-4);
    text-align: center;
  }
  .r-msg-copy {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }
  .page-edge {
    display: none;
    position: absolute;
    top: var(--safe-top);
    bottom: calc(var(--reader-status-height) + var(--safe-bottom));
    margin-block: auto;
    align-items: center;
    justify-content: center;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    width: var(--tap-min);
    height: calc(var(--tap-min) + var(--space-8));
    border-radius: var(--radius-lg);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface);
    color: var(--color-ink-secondary);
    cursor: pointer;
    opacity: var(--opacity-disabled);
    transition:
      opacity var(--duration-ui) var(--ease-out),
      color var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out);
    z-index: 5;
    touch-action: manipulation;
  }
  .page-edge:focus-visible {
    opacity: 1;
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }
  .page-edge.left { left: calc(var(--space-3) + env(safe-area-inset-left, 0px)); }
  .page-edge.right { right: calc(var(--space-3) + env(safe-area-inset-right, 0px)); }

  @media (min-width: 640px) {
    .r-top {
      padding: calc(var(--space-1) + var(--safe-top))
        calc(var(--space-3) + env(safe-area-inset-right, 0px))
        var(--space-1)
        calc(var(--space-3) + env(safe-area-inset-left, 0px));
      gap: var(--space-2);
    }
    .r-top-left,
    .r-top-right {
      gap: var(--space-1);
    }
    .r-title {
      font-size: var(--text-sm);
    }
    .r-ch {
      display: inline;
    }
    .page-edge {
      display: inline-flex;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .r-top-btn:hover {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
    .page-edge:hover {
      opacity: 1;
      color: var(--color-ink);
      border-color: var(--color-line-strong);
    }
    .reader-shell.chrome-hidden .page-edge:hover {
      opacity: var(--opacity-press);
    }
  }

  .sel-bar {
    position: absolute;
    left: 50%;
    bottom: calc(var(--reader-status-height) + var(--safe-bottom) + var(--space-2));
    transform: translateX(-50%);
    z-index: 5;
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: var(--space-1);
    width: max-content;
    max-width: calc(100% - var(--space-4));
    padding: var(--space-1);
    border-radius: var(--radius-lg);
    background: var(--color-surface);
    color: var(--color-ink);
    border: var(--border-hairline) solid var(--color-line-strong);
    box-shadow: var(--shadow-overlay);
  }
  .sel-bar.sel-bar-top {
    top: calc(var(--safe-top) + var(--space-3));
    bottom: auto;
  }
  .sel-row-main,
  .sel-row-hl {
    display: flex;
    flex-wrap: nowrap;
    align-items: center;
    justify-content: center;
    gap: 0;
  }
  .sel-row-hl {
    border-top: var(--border-hairline) solid var(--color-line);
    padding-top: var(--space-1);
    gap: var(--space-1);
  }
  .sel-hl-label {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink-tertiary);
    padding-left: var(--space-2);
  }
  .sel-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-1);
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: var(--border-hairline) solid transparent;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: 1;
    white-space: nowrap;
    flex-shrink: 0;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }
  .sel-btn:active {
    transform: scale(var(--press-scale));
  }
  .sel-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }
  .sel-btn-primary {
    background: var(--color-btn-bg);
    border-color: var(--color-btn-bg);
    color: var(--color-btn-ink);
    font-weight: var(--weight-semibold);
    margin-right: var(--space-1);
  }
  .sel-btn-secondary {
    color: var(--color-ink-secondary);
  }
  .sel-btn-secondary.is-active {
    background: var(--color-surface-subtle);
    color: var(--color-ink);
  }
  .sel-btn-danger {
    color: var(--color-danger);
    border-color: var(--color-danger-line);
  }
  .sel-dismiss {
    display: inline-flex;
    align-items: center;
  }
  .sel-lbl-short {
    display: inline;
  }
  .sel-lbl-full {
    display: none;
  }

  .r-quiet-bar {
    position: fixed;
    left: 0;
    right: 0;
    bottom: 0;
    z-index: 3;
    height: calc(var(--reader-status-height) + var(--safe-bottom));
    padding: 0
      calc(var(--space-4) + env(safe-area-inset-right, 0px))
      var(--safe-bottom)
      calc(var(--space-4) + env(safe-area-inset-left, 0px));
    box-sizing: border-box;
    display: flex;
    flex-direction: column;
    justify-content: flex-end;
    background: transparent;
    color: var(--color-ink-tertiary);
    opacity: 0;
    pointer-events: none;
    transition: opacity var(--duration-ui) var(--ease-out);
  }
  .r-quiet-bar.is-visible {
    opacity: 1;
  }
  .r-quiet-track {
    position: absolute;
    top: 0;
    left: 0;
    right: 0;
    height: var(--border-indicator);
    background: var(--color-narrator-track);
    overflow: hidden;
  }
  .r-quiet-fill {
    height: 100%;
    background: var(--color-narrator);
    transition: width var(--duration-press) linear;
  }
  .r-quiet-inner {
    width: 100%;
    max-width: var(--container-max);
    height: var(--reader-status-height);
    margin: 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
  }
  .r-quiet-left {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    min-width: 0;
    flex: 1;
  }
  .r-quiet-off {
    display: inline-flex;
    align-items: center;
    color: var(--color-ink-tertiary);
    flex-shrink: 0;
  }
  .r-quiet-ch {
    font-size: var(--text-xs);
    line-height: 1;
    color: var(--color-ink-tertiary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .r-quiet-clock,
  .r-quiet-pct {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: 1;
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
    white-space: nowrap;
    flex-shrink: 0;
  }
  .r-quiet-right {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    height: 100%;
    flex-shrink: 0;
  }
  .r-quiet-pause {
    align-self: flex-end;
    display: inline-flex;
    align-items: flex-end;
    justify-content: flex-end;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    margin-right: calc(var(--space-2) * -1);
    padding: 0 var(--space-2) var(--space-1);
    border: 0;
    background: transparent;
    cursor: pointer;
    pointer-events: none;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
  }
  .r-quiet-bar.is-visible .r-quiet-pause {
    pointer-events: auto;
  }
  .r-quiet-pause-pill {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    padding: var(--space-1) var(--space-2);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line);
    background: var(--color-surface);
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: 1;
    transition:
      background var(--duration-press) var(--ease-out),
      border-color var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }
  .r-quiet-pause:active .r-quiet-pause-pill {
    background: var(--color-surface-subtle);
    transform: scale(var(--press-scale));
  }

  .r-transport {
    position: fixed;
    left: 0;
    right: 0;
    bottom: 0;
    z-index: 6;
    background: var(--color-surface);
    color: var(--color-ink);
    border-top: var(--border-hairline) solid var(--color-line);
    box-shadow: var(--shadow-overlay);
    padding: var(--space-1)
      calc(var(--space-3) + env(safe-area-inset-right, 0px))
      max(var(--space-5), var(--safe-bottom))
      calc(var(--space-3) + env(safe-area-inset-left, 0px));
    transition:
      transform var(--duration-ui) var(--ease-out),
      opacity var(--duration-ui) var(--ease-out);
  }
  .reader-shell.chrome-hidden .r-transport {
    transform: translateY(100%);
    opacity: 0;
    box-shadow: none;
    pointer-events: none;
  }
  .t-banner {
    max-width: var(--container-max);
    margin: 0 auto var(--space-1);
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-3);
    flex-wrap: wrap;
  }
  .t-mob-banner {
    margin-bottom: 0;
  }
  .t-sleep-pill {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    cursor: pointer;
    touch-action: manipulation;
  }
  .t-sleep-pill:active {
    background: var(--color-surface-subtle);
  }
  .t-sleep-pill:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }
  .r-transport-quiet {
    padding-top: var(--space-1);
    padding-bottom: max(var(--space-2), var(--safe-bottom));
  }
  .t-textonly-row {
    max-width: var(--container-max);
    margin: 0 auto;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    min-height: var(--tap-min);
  }
  .t-textonly-pos {
    display: flex;
    align-items: baseline;
    gap: var(--space-1);
    min-width: 0;
    overflow: hidden;
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }
  .t-textonly-ch {
    font-variant-numeric: tabular-nums;
    font-weight: var(--weight-medium);
    white-space: nowrap;
    flex-shrink: 0;
  }
  .t-textonly-title {
    display: none;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--color-ink-tertiary);
  }
  .t-textonly-actions {
    display: flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
  }
  .t-row {
    max-width: var(--container-max);
    margin: 0 auto;
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 0;
  }
  .t-scrub {
    order: -1;
    width: 100%;
    min-width: 0;
  }
  .t-controls {
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .t-extras {
    display: none;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
  }
  .t-aux-btn {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-1);
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    border: var(--border-hairline) solid transparent;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    transition:
      background var(--duration-press) var(--ease-out),
      color var(--duration-press) var(--ease-out),
      transform var(--duration-press) var(--ease-out);
  }
  .t-aux-btn.is-active {
    background: var(--color-surface-subtle);
    color: var(--color-ink);
  }
  .t-aux-btn:active {
    background: var(--color-surface-subtle);
    transform: scale(var(--press-scale));
  }
  .t-aux-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }
  .t-mono-val {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    font-weight: var(--weight-medium);
    white-space: nowrap;
  }
  .t-extra-lbl {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    white-space: nowrap;
  }
  .t-mob-only {
    display: inline-flex;
  }
  .t-more-btn .t-dot {
    position: absolute;
    top: var(--space-2);
    right: var(--space-2);
    width: var(--space-2);
    height: var(--space-2);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
  }

  @media (min-width: 640px) {
    .sel-bar {
      flex-direction: row;
      align-items: center;
      gap: var(--space-1);
      padding: var(--space-1) var(--space-2);
      max-width: calc(100% - var(--space-6));
    }
    .sel-row-main {
      display: contents;
    }
    .sel-row-hl {
      order: 2;
      border-top: 0;
      border-left: var(--border-hairline) solid var(--color-line);
      padding-top: 0;
      padding-left: var(--space-2);
    }
    .sel-dismiss {
      order: 3;
    }
    .sel-hl-label {
      display: none;
    }
    .sel-btn {
      gap: var(--space-1);
      padding: 0 var(--space-2);
    }
    .sel-btn-primary {
      margin-right: 0;
    }
    .sel-btn-secondary {
      border-color: var(--color-line-strong);
      color: var(--color-ink);
    }
    .r-transport {
      padding: var(--space-2)
        calc(var(--space-4) + env(safe-area-inset-right, 0px))
        max(var(--space-3), var(--safe-bottom))
        calc(var(--space-4) + env(safe-area-inset-left, 0px));
    }
    .t-mob-banner {
      display: none;
    }
    .t-textonly-title {
      display: inline;
    }
    .t-row {
      flex-direction: row;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: var(--space-1) var(--space-3);
    }
    .t-scrub {
      order: -1;
      flex: 1 0 100%;
    }
    .t-mob-only {
      display: none;
    }
    .t-extras {
      display: flex;
    }
  }

  @media (min-width: 860px) {
    .sel-bar {
      gap: var(--space-2);
    }
    .sel-btn {
      gap: var(--space-2);
      padding: 0 var(--space-3);
    }
    .sel-lbl-short {
      display: none;
    }
    .sel-lbl-full {
      display: inline;
    }
  }

  @media (min-width: 960px) {
    .t-row {
      flex-wrap: nowrap;
      gap: var(--space-3);
    }
    .t-scrub {
      order: 0;
      flex: 1 1 auto;
      width: auto;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .t-aux-btn:hover,
    .swatch-btn:hover,
    .sel-btn-secondary:hover {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
    .r-quiet-pause:hover .r-quiet-pause-pill {
      background: var(--color-surface-subtle);
      border-color: var(--color-line-strong);
    }
    .sel-btn-primary:hover {
      background: var(--color-btn-bg-hover);
      border-color: var(--color-btn-bg-hover);
    }
    .sel-btn-danger:hover {
      background: var(--color-danger-bg);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .r-top,
    .r-transport,
    .r-quiet-bar,
    .r-quiet-fill,
    .r-quiet-pause-pill,
    .r-top-btn,
    .t-aux-btn,
    .swatch-btn,
    .sel-btn,
    .page-edge {
      transition-duration: 0.01ms;
    }
    .reader-shell.chrome-hidden .r-top,
    .reader-shell.chrome-hidden .r-transport {
      transform: none;
    }
    .r-top-btn:active,
    .t-aux-btn:active,
    .swatch-btn:active,
    .sel-btn:active,
    .r-quiet-pause:active .r-quiet-pause-pill {
      transform: none;
    }
  }
</style>
