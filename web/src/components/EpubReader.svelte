<script module lang="ts">
  // @ts-expect-error -- foliate-js/overlayer.js has no bundled TypeScript declarations
  import { Overlayer } from 'foliate-js/overlayer.js';

  let activeSearchOutlineColor = '#16171a';
  const baseOutline = Overlayer?.outline;
  if (typeof baseOutline === 'function' && !(baseOutline as { __vvWrapped?: boolean }).__vvWrapped) {
    const wrapped = (rects: DOMRect[], options: Record<string, unknown> = {}) =>
      baseOutline(rects, { color: activeSearchOutlineColor, width: 2, ...options });
    (wrapped as { __vvWrapped?: boolean }).__vvWrapped = true;
    Overlayer.outline = wrapped;
  }
</script>

<script lang="ts">
  import { onDestroy, onMount, tick, untrack } from 'svelte';
  import 'foliate-js/view.js';
  import {
    api,
    fmtBytes,
    fmtClock,
    isImportedBook,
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
    buildAudioStreamUrl,
    chapterMsToClipPos,
    chapterUsesClipOffsets,
    getChapterClips,
    needsCompatAAC,
    trackPosToChapterMs,
  } from '../lib/audioClips';
  import { offline } from '../lib/offline.svelte';
  import { pushBackLayer } from '../lib/backStack';
  import {
    SKIP_BACK_SECONDS,
    SKIP_FORWARD_SECONDS,
    formatSpeed,
    loadSharedPlaybackSpeed,
    saveSharedPlaybackSpeed,
  } from '../lib/player';
  import {
    findSegmentAtTime,
    HIGHLIGHT_LEAD_MS,
    seekStartMSForSeg,
    targetPageForWrappedSpan,
  } from '../lib/readerSync';
  import {
    LEGACY_READER_PREFS_KEY,
    READER_PREFS_KEY,
    READER_THEME_OPTIONS,
    buildReaderContentCSS,
    defaultReaderPrefs,
    normalizeReaderPrefs,
    readContentPaletteFromStyle,
    themeScopeClass,
    type ReaderFlow,
    type ReaderFontChoice,
    type ReaderPrefs,
    type ReaderTheme,
  } from '../lib/readerTheme';
  import { openRemoteEPUB, type EPUBManifest } from '../lib/remoteEpub';
  import {
    buildBookSharePayload,
    preferNativeShare,
    shareActionIcon,
    shareLink,
  } from '../lib/share';
  import { displayBookTitle } from '../lib/shelf';
  import { createSleepTimer } from '../lib/sleepTimer.svelte';
  import { Button, ConfirmDialog, Dialog, Field, Icon, IconButton, ListRow, RadioList, StatusLine, ToggleRow, type RadioOption } from '../lib/ui';
  import ChapterRow from '../screens/book/ChapterRow.svelte';
  import PlaybackScrubber from '../screens/player/PlaybackScrubber.svelte';
  import SleepSheet from '../screens/player/SleepSheet.svelte';
  import SpeedSheet from '../screens/player/SpeedSheet.svelte';
  import TransportControls from '../screens/player/TransportControls.svelte';
  import QuickFixDialog from '../screens/player/QuickFixDialog.svelte';
  import AnnotationsDrawer from './AnnotationsDrawer.svelte';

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

  type Theme = ReaderTheme;
  type FontChoice = ReaderFontChoice;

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
  let offlineSectionEl = $state<HTMLElement | null>(null);
  let wasOfflineDownloading = false;
  let prepareWaiter: { jobId: string; resolve: () => void; reject: (err: Error) => void } | null = null;

  // Foliate DOM & navigation state
  let viewEl = $state<any>(null);
  let loadedDocs = new Map<number, Document>();
  let visibleSpineIndex = $state<number>(-1);
  let visibleSegId = $state<string>('');
  let visibleQuote = $state<string>('');
  let bookFraction = $state<number>(-1);
  let canGoBack = $state<boolean>(false);
  let suppressRelocateUntil = 0;
  let chromeHidden = $state(false);
  let lastChromeLocKey = '';
  let chromeTapLockUntil = 0;
  let lastTouchTapAt = 0;
  let shellEl = $state<HTMLDivElement | null>(null);
  let topBarEl = $state<HTMLElement | null>(null);
  let stageEl = $state<HTMLDivElement | null>(null);
  let transportEl = $state<HTMLElement | null>(null);

  // Audio playback state
  let audioEl = $state<HTMLAudioElement | null>(null);
  let audioChapterFile = $state<string>('');
  let audioRev = $state<number>(Date.now());
  let playing = $state(false);
  let isChromeHidden = $derived(chromeHidden && !playing);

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

  // Sleep timer controller (shared with audio-only player)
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

  // Playback busy indicator (arms after 400ms on waiting/play request; never on stalled)
  let playBusy = $state(false);
  let playBusyTimer: ReturnType<typeof setTimeout> | null = null;
  let playBusyArmedAtTime: number | null = null;

  function armPlayBusy() {
    if (playBusyTimer) clearTimeout(playBusyTimer);
    playBusyArmedAtTime = audioEl && Number.isFinite(audioEl.currentTime) ? audioEl.currentTime : null;
    playBusyTimer = setTimeout(() => {
      playBusyTimer = null;
      if (!destroyed && (playing || isClipTransitioning || (audioEl && audioEl.readyState < 3 && !audioEl.paused))) {
        playBusy = true;
      }
    }, 400);
  }

  function clearPlayBusy() {
    if (playBusyTimer) {
      clearTimeout(playBusyTimer);
      playBusyTimer = null;
    }
    playBusy = false;
    playBusyArmedAtTime = null;
  }

  // In-book full-text search state (uses foliate-js built-in search)
  interface SearchHit {
    cfi: string;
    label: string;
    before: string;
    match: string;
    after: string;
  }
  let searchOpen = $state(false);
  let searchQuery = $state('');
  let lastSearchedQuery = $state('');
  let searchError = $state('');
  let searching = $state(false);
  let searchHits = $state<SearchHit[]>([]);
  let searchSeq = 0;
  let searchFormEl = $state<HTMLFormElement | null>(null);
  let keepSearchHighlightsOnClose = false;
  let lastAppliedReaderCSS = '';
  let pendingStyleApply = false;
  type GoToTask = {
    spineIndex: number;
    segId?: string;
    fromAudioFollow: boolean;
    resolvers: Array<() => void>;
  };
  let goToInFlight: { spineIndex: number; segId?: string } | null = null;
  let goToActiveResolvers: Array<() => void> = [];
  let pendingGoTo: GoToTask | null = null;
  let rendererLoadWaiters: Array<() => void> = [];

  // Offline media state (Blob URLs for local IndexedDB audio & cover)
  const MAX_CACHED_AUDIO_BLOBS = 3;
  let localAudioFiles = $state<Set<string>>(new Set());
  let playingFromOffline = $state(false);
  let usingOfflineEpub = $state(false);
  let resolvedBlobUrls = new Map<string, string>();
  let pendingAudioBlobs = new Map<string, Promise<{ url: string; offline: boolean; trackFile: string } | null>>();
  let coverBlobUrl: string | null = null;
  let blobEpoch = 0;
  let destroyed = false;
  let epubAbort: AbortController | null = null;
  let audioLoadSeq = 0;
  let currentLoadedSrc = '';
  let currentTrackFile = '';
  let currentClipIndex = 0;
  let isClipTransitioning = false;
  let isBookFinished = false;
  let isScrubbing = false;
  let wasPlayingBeforeScrub = false;
  let pendingTrackSeekSec: number | null = null;

  // Drawers, popovers & modals
  let tocOpen = $state(false);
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
  let tocQuery = $state('');
  let selectedSeg = $state<{ id: string; text: string; spineIndex: number; place: 'bottom' | 'top' } | null>(null);

  function measureSelectedSentence(
    span: HTMLElement | null,
    doc: Document | null,
    spineIndex?: number
  ): { visible: boolean; place: 'bottom' | 'top' } {
    if (!span || !span.isConnected || !stageEl) return { visible: false, place: 'bottom' };
    const stageRect = stageEl.getBoundingClientRect();
    if (stageRect.height <= 0) return { visible: false, place: 'bottom' };
    const renderer = viewEl?.renderer;
    if (typeof spineIndex === 'number' && renderer?.getContents) {
      const activeContents = renderer.getContents() as Array<{ index: number }> | undefined;
      if (activeContents && activeContents.length > 0 && !activeContents.some((c) => c.index === spineIndex)) {
        return { visible: false, place: 'bottom' };
      }
    }
    const frameEl = doc?.defaultView?.frameElement as HTMLElement | null;
    const frameRect = frameEl?.getBoundingClientRect() ?? null;
    const offsetY = frameRect ? frameRect.top : 0;
    const rawRects = span.getClientRects ? Array.from(span.getClientRects()) : [];
    const isPaginated = Boolean(renderer && !renderer.scrolled);
    const pageSize = isPaginated && typeof renderer.size === 'number' ? renderer.size : 0;
    const curPage = isPaginated && typeof renderer.page === 'number' ? renderer.page : -1;
    const visibleRects = rawRects
      .filter((r) => {
        if (!(r.width > 0 && r.height > 0)) return false;
        if (isPaginated && pageSize > 0 && curPage >= 0) {
          // foliate-js lays out all columns in one wide iframe; keep only rects on the
          // visible column so a sentence wrapping to the next page does not pollute selTop.
          const page = Math.floor((r.left + Math.min(2, r.width / 2)) / pageSize) + 1;
          if (page !== curPage) return false;
        }
        const top = offsetY + r.top;
        const bottom = offsetY + r.bottom;
        return bottom > stageRect.top && top < stageRect.bottom;
      })
      .map((r) => ({
        top: offsetY + r.top,
        bottom: offsetY + r.bottom,
      }));
    if (visibleRects.length === 0) {
      return { visible: false, place: 'bottom' };
    }
    const selTop = Math.min(...visibleRects.map((r) => r.top));
    const selBottom = Math.max(...visibleRects.map((r) => r.bottom));
    // Single-row desktop sentence bar is ~54px tall; two-row phone sentence bar is ~108px tall.
    const barZone = typeof window !== 'undefined' && window.innerWidth < 640 ? 124 : 84;
    if (selBottom <= stageRect.bottom - barZone) return { visible: true, place: 'bottom' };
    const topClearance = selTop - stageRect.top;
    const bottomClearance = stageRect.bottom - selBottom;
    return {
      visible: true,
      place: topClearance >= barZone || topClearance > bottomClearance ? 'top' : 'bottom',
    };
  }

  function computeSelBarPlacement(span: HTMLElement | null, doc: Document | null): 'bottom' | 'top' {
    return measureSelectedSentence(span, doc).place;
  }

  function syncSelectedBarWithViewport() {
    if (!selectedSeg) return;
    const doc = loadedDocs.get(selectedSeg.spineIndex) || null;
    const span = doc?.getElementById(selectedSeg.id) || null;
    const res = measureSelectedSentence(span, doc, selectedSeg.spineIndex);
    if (!res.visible) {
      selectedSeg = null;
      return;
    }
    if (res.place !== selectedSeg.place) {
      selectedSeg = { ...selectedSeg, place: res.place };
    }
  }

  const LAYOUT_OPTIONS: readonly RadioOption[] = [
    { value: 'paginated', label: 'Paginated' },
    { value: 'scrolled', label: 'Scrolled' },
  ];
  const FONT_OPTIONS: readonly RadioOption[] = [
    { value: 'serif', label: 'Serif' },
    { value: 'sans', label: 'Sans' },
    { value: 'publisher', label: 'Publisher' },
  ];

  let fontSizePct = $derived(Math.min(100, Math.max(0, ((prefs.fontSize - 85) / (150 - 85)) * 100)));
  let lineHeightPct = $derived(Math.min(100, Math.max(0, ((prefs.lineHeight - 1.3) / (2.1 - 1.3)) * 100)));

  let tocListEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    if (!moreOpen) return;
    return pushBackLayer(() => (moreOpen = false));
  });
  $effect(() => {
    if (!settingsOpen) return;
    return pushBackLayer(() => (settingsOpen = false));
  });
  $effect(() => {
    if (!tocOpen) return;
    tocQuery = '';
    const unreg = pushBackLayer(() => (tocOpen = false));
    const raf = requestAnimationFrame(() => {
      const cur = tocListEl?.querySelector<HTMLElement>('.is-current');
      cur?.scrollIntoView({ block: 'center' });
    });
    return () => {
      cancelAnimationFrame(raf);
      unreg();
    };
  });
  $effect(() => {
    if (!searchOpen) return;
    const unreg = pushBackLayer(() => closeSearch());
    const raf = requestAnimationFrame(() => {
      searchFormEl?.querySelector<HTMLInputElement>('input')?.focus();
    });
    return () => {
      cancelAnimationFrame(raf);
      unreg();
    };
  });
  $effect(() => {
    if (!noteOpen) return;
    return pushBackLayer(() => {
      if (!noteSaving) noteOpen = false;
    });
  });

  let bookPct = $derived(bookFraction >= 0 ? Math.min(100, Math.max(0, Math.round(bookFraction * 100))) : -1);

  async function runBookSearch() {
    const q = searchQuery.trim();
    const seq = ++searchSeq;
    searchError = '';
    if (!q || !viewEl?.search) {
      searchHits = [];
      lastSearchedQuery = '';
      searching = false;
      return;
    }
    searching = true;
    searchHits = [];
    lastSearchedQuery = '';
    const results: SearchHit[] = [];
    try {
      for await (const item of viewEl.search({ query: q })) {
        if (seq !== searchSeq || destroyed) return;
        if (item === 'done') break;
        if (item?.subitems && Array.isArray(item.subitems)) {
          const sectionLabel = item.label || '';
          for (const sub of item.subitems) {
            if (!sub?.cfi) continue;
            results.push({
              cfi: sub.cfi,
              label: sectionLabel,
              before: sub.excerpt?.pre || '',
              match: sub.excerpt?.match || q,
              after: sub.excerpt?.post || '',
            });
            if (results.length >= 120) break;
          }
          searchHits = [...results];
          if (results.length >= 120) break;
        } else if (item?.cfi) {
          results.push({
            cfi: item.cfi,
            label: item.label || '',
            before: item.excerpt?.pre || '',
            match: item.excerpt?.match || q,
            after: item.excerpt?.post || '',
          });
          searchHits = [...results];
          if (results.length >= 120) break;
        }
      }
      if (seq === searchSeq && !destroyed) {
        lastSearchedQuery = q;
      }
    } catch (e: any) {
      if (seq === searchSeq) {
        const msg = e?.message || 'Search failed';
        searchError = msg;
        if (!searchOpen) onNotify(msg, true);
      }
    } finally {
      if (seq === searchSeq) {
        searching = false;
      }
    }
  }

  async function jumpToSearchHit(hit: SearchHit) {
    keepSearchHighlightsOnClose = true;
    searchOpen = false;
    try {
      await viewEl?.goTo?.(hit.cfi);
      canGoBack = Boolean(viewEl?.history?.canGoBack);
    } catch (e: any) {
      onNotify(e?.message || 'Could not jump to search match', true);
    }
  }

  function closeSearch() {
    searchSeq++;
    searching = false;
    lastSearchedQuery = '';
    searchError = '';
    searchOpen = false;
    try {
      viewEl?.clearSearch?.();
    } catch {}
  }

  function handleSearchDialogClose() {
    if (keepSearchHighlightsOnClose) {
      keepSearchHighlightsOnClose = false;
      searchSeq++;
      searching = false;
      return;
    }
    closeSearch();
  }

  // Quick Fix Modal state
  let fixOpen = $state(false);
  let fixSegId = $state('');
  let fixDisplayText = $state('');
  let fixChapterFile = $state('');
  let fixChapterIndex = $state(0);

  // Pending progressive synthesis & hot-swap state
  let synthState = $state<{ chapterIndex: number; title: string; percent: number; jobId?: string } | null>(null);
  let pendingPlay = $state<{ chapterIndex: number; segId: string; renderRest: boolean } | null>(null);
  let pendingHotSwap = $state<{ chapterIndex: number; segId: string; resume: boolean } | null>(null);
  let readyTapToPlay = $state<{ chapterFile: string; startMS: number } | null>(null);
  let renderRestAfter = $state(false);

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
    prefs.fontSize;
    prefs.lineHeight;
    systemSchemeVersion;
    applyRendererStyle();
  });
  $effect(() => {
    const rate = saveSharedPlaybackSpeed(prefs.playbackRate);
    if (audioEl) {
      audioEl.playbackRate = rate;
      syncMediaSessionPosition();
    }
  });

  // Lookup maps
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
      const m = /^p(\d+)-s(\d+)/.exec(segId);
      if (m) {
        const sp = parseInt(m[1], 10);
        const seq = parseInt(m[2], 10);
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
  let showTocFilter = $derived(tocChapters.length > 10);
  let normalizedTocQuery = $derived(tocQuery.trim().toLowerCase());
  let filteredTocEntries = $derived.by(() => {
    const out: Array<{ ch: ChapterStatus; origIdx: number }> = [];
    for (let i = 0; i < tocChapters.length; i++) {
      const ch = tocChapters[i];
      if (normalizedTocQuery) {
        const hay = `${ch.index} ${String(ch.index).padStart(2, '0')} ${ch.title}`.toLowerCase();
        if (!hay.includes(normalizedTocQuery)) continue;
      }
      out.push({ ch, origIdx: i });
    }
    return out;
  });

  let currentSentenceId = $derived(activeSegId || visibleSegId);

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

  let offlineInfo = $derived(offline.savedBooks[slug] || null);
  let offlineDownload = $derived(offline.activeDownloads[slug] || null);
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

  function getSyncAudioUrl(chFile: string, localMS = 0): { url: string; offline: boolean; trackFile: string } | null {
    const fname = audioFilenameForChapter(chFile, localMS);
    if (!fname) return null;
    const cachedBlob = resolvedBlobUrls.get(fname);
    if (cachedBlob) {
      touchBlobLru(fname);
      return { url: cachedBlob, offline: true, trackFile: fname };
    }
    if (localAudioFiles.has(fname)) return null; // Needs async IDB blob resolution
    if (offline.isOffline) return null;
    const compat = needsCompatAAC(fname, trackMetaByFile.get(fname));
    return {
      url: buildAudioStreamUrl(slug, fname, audioRev, compat),
      offline: false,
      trackFile: fname,
    };
  }

  function touchBlobLru(fname: string) {
    const existing = resolvedBlobUrls.get(fname);
    if (!existing) return;
    resolvedBlobUrls.delete(fname);
    resolvedBlobUrls.set(fname, existing);
  }

  function pruneAudioBlobUrls(protectedFnames?: Set<string>) {
    if (resolvedBlobUrls.size <= MAX_CACHED_AUDIO_BLOBS) return;
    const keep = new Set<string>(protectedFnames || []);
    if (currentTrackFile) keep.add(currentTrackFile);
    if (audioChapterFile) {
      for (const f of trackFilesForChapter(audioChapterFile)) keep.add(f);
    }
    if (visibleChapter?.file) {
      for (const f of trackFilesForChapter(visibleChapter.file)) keep.add(f);
    }
    if (audioChapterFile && detail?.chapters) {
      const idx = detail.chapters.findIndex((c) => c.file === audioChapterFile);
      const next = idx >= 0 ? detail.chapters[idx + 1] : null;
      if (next) {
        for (const f of trackFilesForChapter(next.file)) keep.add(f);
      }
    }

    for (const [fname, url] of resolvedBlobUrls) {
      if (resolvedBlobUrls.size <= MAX_CACHED_AUDIO_BLOBS) break;
      if (keep.has(fname) || url === currentLoadedSrc) continue;
      URL.revokeObjectURL(url);
      resolvedBlobUrls.delete(fname);
    }
  }

  async function resolveTrackAudioUrl(fname: string): Promise<{ url: string; offline: boolean; trackFile: string } | null> {
    if (!fname) return null;
    const existing = resolvedBlobUrls.get(fname);
    if (existing) {
      touchBlobLru(fname);
      return { url: existing, offline: true, trackFile: fname };
    }
    const inflight = pendingAudioBlobs.get(fname);
    if (inflight) return inflight;

    const epoch = blobEpoch;
    const prom = (async () => {
      const blob = await offline.getAudioBlob(slug, fname);
      if (destroyed || epoch !== blobEpoch) return null;
      if (blob) {
        const already = resolvedBlobUrls.get(fname);
        if (already) {
          touchBlobLru(fname);
          return { url: already, offline: true, trackFile: fname };
        }
        const url = URL.createObjectURL(blob);
        resolvedBlobUrls.set(fname, url);
        pruneAudioBlobUrls(new Set([fname]));
        if (!localAudioFiles.has(fname)) {
          const next = new Set(localAudioFiles);
          next.add(fname);
          localAudioFiles = next;
        }
        return { url, offline: true, trackFile: fname };
      }
      if (offline.isOffline) return null;
      const compat = needsCompatAAC(fname, trackMetaByFile.get(fname));
      return {
        url: buildAudioStreamUrl(slug, fname, audioRev, compat),
        offline: false,
        trackFile: fname,
      };
    })().finally(() => {
      if (pendingAudioBlobs.get(fname) === prom) {
        pendingAudioBlobs.delete(fname);
      }
    });
    pendingAudioBlobs.set(fname, prom);
    return prom;
  }

  async function resolveChapterAudioUrl(chFile: string, localMS = 0): Promise<{ url: string; offline: boolean; trackFile: string } | null> {
    const fname = audioFilenameForChapter(chFile, localMS);
    return resolveTrackAudioUrl(fname);
  }

  function preloadNextChapterAudio(currentChFile: string) {
    const curFiles = trackFilesForChapter(currentChFile);
    for (const f of curFiles) {
      if (f && localAudioFiles.has(f) && !resolvedBlobUrls.has(f)) {
        resolveTrackAudioUrl(f).catch(() => {});
      }
    }
    const chs = detail?.chapters || [];
    const idx = chs.findIndex((c) => c.file === currentChFile);
    const next = idx >= 0 ? (isImported ? findNextAlignedChapter(idx, 1) : chs[idx + 1] || null) : null;
    if (!next) return;
    const fname = audioFilenameForChapter(next.file, 0);
    if (fname && localAudioFiles.has(fname) && !resolvedBlobUrls.has(fname)) {
      resolveTrackAudioUrl(fname).catch(() => {});
    }
  }

  function revokeChapterBlob(fname: string) {
    blobEpoch++;
    pendingAudioBlobs.delete(fname);
    const old = resolvedBlobUrls.get(fname);
    if (old) {
      URL.revokeObjectURL(old);
      resolvedBlobUrls.delete(fname);
    }
  }

  function revokeAllBlobUrls() {
    blobEpoch++;
    pendingAudioBlobs.clear();
    for (const url of resolvedBlobUrls.values()) {
      URL.revokeObjectURL(url);
    }
    resolvedBlobUrls.clear();
    if (coverBlobUrl) {
      URL.revokeObjectURL(coverBlobUrl);
      coverBlobUrl = null;
    }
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
    resolved: { url: string; offline: boolean; trackFile: string },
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
    pendingTrackSeekSec = null;
    audioChapterFile = chFile;
    currentClipIndex = targetClipIdx;
    playingFromOffline = resolved.offline;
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
        armPlayBusy();
        audioEl.play().catch(() => {
          clearPlayBusy();
          readyTapToPlay = { chapterFile: chFile, startMS };
        });
      }
      updateMediaSession();
      syncMediaSessionPosition();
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
        armPlayBusy();
        el.play().catch(() => {
          clearPlayBusy();
          isClipTransitioning = false;
          readyTapToPlay = { chapterFile: chFile, startMS };
        });
      } else {
        clearPlayBusy();
        isClipTransitioning = false;
      }
      updateMediaSession();
      syncMediaSessionPosition();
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
    try {
      const res = await offline.saveBookOffline(slug);
      if (res) {
        localAudioFiles = new Set(Object.keys(res.audio_files || {}));
        if (!moreOpen) {
          onNotify(`Saved offline (${fmtBytes(res.total_bytes)})`);
        }
        if (audioChapterFile && !playing) {
          const ms = Math.round(currentSec * 1000);
          const resolved = await resolveChapterAudioUrl(audioChapterFile, ms);
          if (resolved) {
            applyAudioElement(audioChapterFile, resolved, ms, false, false);
          }
        }
      } else if (!moreOpen) {
        onNotify('Offline download cancelled');
      }
    } catch (e: any) {
      const rawMsg = typeof e?.message === 'string' ? e.message.trim() : '';
      const isRawNetErr =
        isNetworkError(e) ||
        /^(?:failed to fetch|load failed|networkerror\b|network request failed|network unavailable)/i.test(
          rawMsg
        );
      const msg = isRawNetErr
        ? 'Couldn’t save for offline. Check your connection and try again.'
        : rawMsg || 'Offline save failed';
      if (moreOpen) {
        offlineError = msg;
        tick().then(() => {
          offlineSectionEl?.querySelector('.sheet-error')?.scrollIntoView({ block: 'nearest' });
        });
      } else {
        onNotify(msg, true);
      }
    }
  }

  $effect(() => {
    const downloading = Boolean(offlineDownload);
    if (!moreOpen) {
      offlineError = '';
      wasOfflineDownloading = downloading;
      return;
    }
    if (downloading && !wasOfflineDownloading) {
      tick().then(() => {
        if (moreOpen && offlineDownload) {
          offlineSectionEl?.querySelector<HTMLButtonElement>('.offline-progress-row button')?.focus();
        }
      });
    } else if (!downloading && wasOfflineDownloading) {
      tick().then(() => {
        if (!moreOpen || offlineDownload) return;
        const active = document.activeElement;
        if (!active || active === document.body || !offlineSectionEl?.contains(active)) {
          offlineSectionEl?.querySelector<HTMLButtonElement>('button:not([disabled])')?.focus();
        }
      });
    }
    wasOfflineDownloading = downloading;
  });

  $effect(() => {
    const chFile = visibleChapter?.file;
    const savedSet = localAudioFiles;
    if (!chFile) return;
    untrack(() => {
      const fname = audioFilenameForChapter(chFile);
      if (fname && savedSet.has(fname) && !resolvedBlobUrls.has(fname)) {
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
    await offline.removeBookOffline(slug);
    localAudioFiles = new Set();
    revokeAllBlobUrls();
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
    onNotify('Removed offline copy from this device');
  }

  function buildReaderCSS(p: ReaderPrefs): string {
    const target = shellEl || (typeof document !== 'undefined' ? document.documentElement : null);
    const cs = target && typeof window !== 'undefined' ? window.getComputedStyle(target) : null;
    const palette = readContentPaletteFromStyle((name) => cs?.getPropertyValue(name) || '');
    if (palette.ink) activeSearchOutlineColor = palette.ink;
    return buildReaderContentCSS(p, palette);
  }

  function isRendererDocMidParse(): boolean {
    const contents = viewEl?.renderer?.getContents?.();
    return Array.isArray(contents) && contents.some((c: any) => c?.doc && !c.doc.body);
  }

  function flushRendererLoadWaiters() {
    if (rendererLoadWaiters.length === 0) return;
    const list = rendererLoadWaiters;
    rendererLoadWaiters = [];
    for (const w of list) w();
  }

  function resetGoToQueue() {
    flushRendererLoadWaiters();
    const allResolvers = [...goToActiveResolvers, ...(pendingGoTo?.resolvers || [])];
    goToActiveResolvers = [];
    pendingGoTo = null;
    goToInFlight = null;
    for (const r of allResolvers) r();
  }

  async function waitForRendererBodyReady(): Promise<void> {
    if (destroyed || !isRendererDocMidParse()) return;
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
    if (isRendererDocMidParse()) {
      pendingStyleApply = true;
      return;
    }
    pendingStyleApply = false;
    const narrow = typeof window !== 'undefined' && window.innerWidth <= 640;
    const attrs: Record<string, string> = {
      flow: prefs.flow,
      'max-inline-size': '720px',
      'max-column-count': '1',
      margin: narrow ? '18px' : '30px',
      gap: narrow ? '4%' : '5%',
    };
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
    // Clear previous annotation/selected classes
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

  function extractFirstVisibleSpan(range: Range | null, doc: Document | null): Element | null {
    if (!doc) return null;
    if (range) {
      const startNode = range.startContainer;
      const startEl = startNode.nodeType === 1 ? (startNode as Element) : startNode.parentElement;
      const direct = startEl?.closest?.('span[id^="p"]');
      if (direct) return direct;
      const spans = doc.querySelectorAll('span[id^="p"]');
      for (const sp of spans) {
        try {
          if (range.intersectsNode(sp)) return sp;
        } catch {}
      }
    }
    return doc.querySelector('span[id^="p"]');
  }

  function getSpanText(segId: string): string {
    for (const doc of loadedDocs.values()) {
      const el = doc.getElementById(segId);
      if (el?.textContent) return el.textContent.trim();
    }
    return '';
  }

  function goToChapter(ch: ChapterStatus, fromAudioFollow = false) {
    if (!ch.spine_indices?.length) return Promise.resolve();
    return goToSpineOrSeg(ch.spine_indices[0], ch.first_seg_id || undefined, fromAudioFollow);
  }

  const GOTO_WATCHDOG_MS = 10000;

  /** True when `p` settles (either way) within `ms`; false when it does not. A rejection is rethrown. */
  function settleOrTimeout(p: Promise<unknown>, ms: number): Promise<boolean> {
    return new Promise<boolean>((resolve, reject) => {
      const timer = setTimeout(() => resolve(false), ms);
      p.then(
        () => {
          clearTimeout(timer);
          resolve(true);
        },
        (err) => {
          clearTimeout(timer);
          reject(err);
        }
      );
    });
  }

  /** The last place navigation was asked to show; a page turn that answers late is checked against it. */
  let lastRequestedGoTo: { spineIndex: number; segId?: string } | null = null;

  function goToSpineOrSeg(spineIndex: number, segId?: string, fromAudioFollow = false): Promise<void> {
    if (!viewEl?.renderer || spineIndex < 0 || destroyed) return Promise.resolve();
    lastRequestedGoTo = { spineIndex, segId };
    if (fromAudioFollow) {
      suppressRelocateUntil = Date.now() + 900;
      navGuard = { spine: spineIndex, until: Math.max(navGuard.until, Date.now() + 900) };
    }

    return new Promise<void>((resolve) => {
      if (goToInFlight) {
        if (
          !pendingGoTo &&
          goToInFlight.spineIndex === spineIndex &&
          goToInFlight.segId === segId
        ) {
          goToActiveResolvers.push(resolve);
          return;
        }
        if (pendingGoTo) {
          pendingGoTo.spineIndex = spineIndex;
          pendingGoTo.segId = segId;
          pendingGoTo.fromAudioFollow = fromAudioFollow;
          pendingGoTo.resolvers.push(resolve);
        } else {
          pendingGoTo = { spineIndex, segId, fromAudioFollow, resolvers: [resolve] };
        }
        return;
      }

      const runQueue = async (first: GoToTask) => {
        let task: GoToTask | null = first;
        while (task) {
          if (destroyed || !viewEl?.renderer) {
            for (const r of task.resolvers) r();
            break;
          }
          goToInFlight = { spineIndex: task.spineIndex, segId: task.segId };
          goToActiveResolvers = task.resolvers;
          if (task.fromAudioFollow) {
            suppressRelocateUntil = Date.now() + 900;
            navGuard = {
              spine: task.spineIndex,
              until: Math.max(navGuard.until, Date.now() + 900),
            };
          }
          await waitForRendererBodyReady();
          if (!destroyed && viewEl?.renderer) {
            try {
              const targetSegId = task.segId;
              const turn: Promise<unknown> = targetSegId
                ? viewEl.renderer.goTo({
                    index: task.spineIndex,
                    anchor: (doc: Document) => doc.getElementById(targetSegId) || doc.body,
                  })
                : viewEl.renderer.goTo({ index: task.spineIndex });
              const settled = await settleOrTimeout(turn, GOTO_WATCHDOG_MS);
              if (!settled) {
                // The renderer never answered. Before the queue this stalled one caller; now it
                // would stall every later navigation and audio follow, so let the queue move on.
                console.warn('goTo did not settle; releasing the navigation queue');
                // If it answers after all (a slow section load), it shows its own section over
                // whatever came later. Go back to the place that was asked for last.
                const lateSpine = task.spineIndex;
                const lateSeg = task.segId;
                void turn.then(
                  () => {
                    const want = lastRequestedGoTo;
                    if (destroyed || !want) return;
                    if (want.spineIndex !== lateSpine || want.segId !== lateSeg) {
                      void goToSpineOrSeg(want.spineIndex, want.segId);
                    } else {
                      visibleSpineIndex = lateSpine;
                      if (lateSeg) visibleSegId = lateSeg;
                    }
                  },
                  () => {}
                );
              } else if (!destroyed) {
                visibleSpineIndex = task.spineIndex;
                if (task.segId) {
                  visibleSegId = task.segId;
                } else {
                  const firstSpan = loadedDocs.get(task.spineIndex)?.querySelector('span[id^="p"]');
                  visibleSegId = firstSpan?.id || '';
                  visibleQuote = firstSpan?.textContent?.trim() || '';
                }
              }
            } catch (e) {
              console.warn('goTo failed', e);
            }
          }
          const finishedResolvers = goToActiveResolvers;
          goToActiveResolvers = [];
          const next = pendingGoTo;
          pendingGoTo = null;
          if (next) {
            for (const r of finishedResolvers) r();
            task = next;
          } else {
            goToInFlight = null;
            for (const r of finishedResolvers) r();
            task = null;
          }
        }
      };

      void runQueue({ spineIndex, segId, fromAudioFollow, resolvers: [resolve] });
    });
  }

  async function refreshMetadata() {
    await offline.init();
    const localRec = await offline.getBookRecord(slug);
    localAudioFiles = new Set(Object.keys(localRec?.audio_files || {}));

    if (!offline.isOffline) {
      try {
        await offline.flushSyncQueue({ slug }).catch(() => {});
        const [d, anns, al] = await Promise.all([
          api.getBook(slug),
          api.listAnnotations(slug),
          api.getAlignment(slug).catch((e) => {
            if (isNetworkError(e)) throw e;
            return null;
          }),
        ]);
        offline.setServerReachable(true);
        detail = d;
        annotations = anns.annotations;
        alignment = al;
        if (localRec) {
          await offline.syncCachedBookMetadata(slug, d, alignment, anns.annotations);
        }
        return;
      } catch (e) {
        if (!isNetworkError(e)) throw e;
        offline.setServerReachable(false);
      }
    }

    if (localRec && localRec.has_epub) {
      detail = localRec.detail;
      annotations = localRec.annotations || [];
      alignment = localRec.alignment;
      return;
    }
    throw new Error('You are offline and this book has not been saved on this device yet.');
  }

  async function reloadAnnotations() {
    if (!offline.isOffline) {
      try {
        annotations = (await api.listAnnotations(slug)).annotations;
        offline.setServerReachable(true);
        if (detail && offline.savedBooks[slug]) {
          await offline.syncCachedBookMetadata(slug, detail, alignment, annotations);
        }
        return;
      } catch (e) {
        if (!isNetworkError(e)) throw e;
        offline.setServerReachable(false);
      }
    }
    const rec = await offline.getBookRecord(slug);
    if (rec) {
      annotations = rec.annotations || [];
    }
  }

  async function ensureExternalEPUBPrepared(signal: AbortSignal): Promise<void> {
    loadingLabel = 'Preparing book for synced reading…';
    const prep = await api.prepareBook(slug);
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
        try {
          const [freshBook, jobsRes] = await Promise.all([
            api.getBook(slug).catch(() => null),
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
        } catch {}
      }, 1000);
    });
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
      const offlineEpub = await offline.getEpubFile(slug);
      let manifestPromise: Promise<{ ok: true; manifest: EPUBManifest } | { ok: false; err: unknown }> | null = null;
      if (!offlineEpub && !offline.isOffline) {
        manifestPromise = api.getEPUBManifest(slug, signal).then(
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
            : { ok: true as const, manifest: await api.getEPUBManifest(slug, signal) };
        if (!manifestRes.ok) throw manifestRes.err;
        const epubBook = await openRemoteEPUB(slug, manifestRes.manifest, signal);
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
      if (!coverBlobUrl && !destroyed) {
        const cblob = await offline.getCoverBlob(slug);
        if (!destroyed && !coverBlobUrl && cblob) coverBlobUrl = URL.createObjectURL(cblob);
      }

      function pruneDetachedDocs() {
        const activeIndices = new Set<number>(
          (viewEl?.renderer?.getContents?.() || []).map((x: any) => x.index)
        );
        if (activeIndices.size === 0) return;
        for (const [k, d] of loadedDocs) {
          if (!activeIndices.has(k) || !d.defaultView) {
            loadedDocs.delete(k);
          }
        }
      }

      viewEl.addEventListener('load', (ev: CustomEvent) => {
        const { doc, index } = ev.detail as { doc: Document; index: number };
        loadedDocs.set(index, doc);
        pruneDetachedDocs();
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

        const handleReaderTap = (target: Element | null) => {
          if (target?.closest?.('a[href]')) return;
          if (chromeHidden) {
            chromeHidden = false;
            chromeTapLockUntil = Date.now() + 600;
            return;
          }
          const span = target?.closest?.('span[id^="p"]') as HTMLElement | null;
          if (span) {
            // Tapping the already-selected sentence toggles the action bar cleanly off
            if (selectedSeg?.id === span.id) {
              selectedSeg = null;
              return;
            }
            selectedSeg = {
              id: span.id,
              text: (span.textContent || '').trim(),
              spineIndex: index,
              place: computeSelBarPlacement(span, doc),
            };
            visibleSegId = span.id;
            visibleSpineIndex = index;
            visibleQuote = selectedSeg.text;
            return;
          }
          // Tap outside a sentence: dismiss floating action bar / popovers, or hide reading chrome when not listening
          if (selectedSeg || settingsOpen || moreOpen) {
            selectedSeg = null;
            settingsOpen = false;
            moreOpen = false;
          } else if (!playing) {
            chromeHidden = true;
          }
        };

        // Detect clean single-finger taps on touch devices even when paginator.js calls
        // preventDefault() on tiny touchmove jitter (which suppresses synthetic click on iOS).
        let docTouch: { x: number; y: number; t: number; multi: boolean } | null = null;
        doc.addEventListener(
          'touchstart',
          (te: TouchEvent) => {
            const touch = te.changedTouches[0];
            if (!touch) return;
            docTouch = { x: touch.clientX, y: touch.clientY, t: Date.now(), multi: te.touches.length > 1 };
          },
          { passive: true }
        );
        doc.addEventListener(
          'touchend',
          (te: TouchEvent) => {
            const st = docTouch;
            docTouch = null;
            if (!st || st.multi || te.touches.length > 0) return;
            const touch = te.changedTouches[0];
            if (!touch) return;
            const dt = Date.now() - st.t;
            const dist = Math.hypot(touch.clientX - st.x, touch.clientY - st.y);
            if (dt > 350 || dist > 12) return;
            const sel = doc.getSelection?.();
            if (sel && sel.rangeCount > 0 && !sel.isCollapsed) return;
            lastTouchTapAt = Date.now();
            handleReaderTap(te.target as Element | null);
          },
          { passive: true }
        );

        doc.addEventListener('click', (e: MouseEvent) => {
          if (Date.now() - lastTouchTapAt < 450) return;
          handleReaderTap(e.target as Element | null);
        });
      });

      viewEl.addEventListener('relocate', (ev: CustomEvent) => {
        const loc = ev.detail;
        pruneDetachedDocs();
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
            !playing &&
            !tocOpen &&
            !searchOpen &&
            !settingsOpen &&
            !moreOpen &&
            !speedOpen &&
            !sleepOpen &&
            !annOpen &&
            !fixOpen &&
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
          visibleSegId = sp.id;
          visibleQuote = (sp.textContent || '').trim();
          if (!playing) {
            const found = segLookup.get(sp.id);
            if (found) {
              scheduleProgressSave(found.chapter.file, sp.id, found.seg.start_ms);
            } else {
              const locCh = chapterForLoc(idx, sp.id) || visibleChapter;
              if (locCh) scheduleProgressSave(locCh.file, sp.id, 0);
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
        const spMatch = /^p(\d+)-s\d+/.exec(startSegId);
        const spIdx = spMatch ? parseInt(spMatch[1], 10) : targetCh?.spine_indices?.[0] ?? 0;
        await goToSpineOrSeg(spIdx, startSegId, true);
      } else if (targetCh?.spine_indices?.length) {
        await goToChapter(targetCh, true);
      } else {
        await viewEl.init({ showTextStart: true });
      }
      // Normalize explicit chapter hash to canonical /listen so future page reloads resume
      // from the latest server/e-reader synced progress instead of jumping back to an old chapter.
      if (initialChapterFile && typeof window !== 'undefined' && window.history?.replaceState) {
        try {
          window.history.replaceState(
            window.history.state,
            '',
            `#/books/${encodeURIComponent(slug)}/listen`
          );
        } catch {}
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

  // The book this instance was mounted for. App.svelte remounts the reader per book, and
  // while the old instance tears down its `slug` prop already names the next book (a playing
  // <audio> fires `pause` as it leaves the DOM), so progress writes must not read the live prop.
  let mountedSlug = '';

  onMount(() => {
    mountedSlug = slug;
    initReader();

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

    // Allow tapping anywhere on the outer reader shell (hidden top/bottom bar areas or margins)
    // to bring reading chrome back cleanly without conflicting with swipes or page-edge buttons.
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
      const touch = te.changedTouches[0];
      if (!touch) return;
      shellTouch = { x: touch.clientX, y: touch.clientY, t: Date.now(), multi: te.touches.length > 1 };
    };
    const onShellTouchEnd = (te: TouchEvent) => {
      const st = shellTouch;
      shellTouch = null;
      if (!chromeHidden || !st || st.multi || te.touches.length > 0) return;
      const target = te.target as Element | null;
      if (target?.closest?.('.page-edge, dialog')) return;
      const touch = te.changedTouches[0];
      if (!touch) return;
      if (Date.now() - st.t > 350 || Math.hypot(touch.clientX - st.x, touch.clientY - st.y) > 12) return;
      lastTouchTapAt = Date.now();
      te.preventDefault();
      chromeHidden = false;
      chromeTapLockUntil = Date.now() + 600;
    };
    const onShellClick = (e: MouseEvent) => {
      if (!chromeHidden || Date.now() - lastTouchTapAt < 450) return;
      const target = e.target as Element | null;
      if (target?.closest?.('.page-edge, dialog')) return;
      chromeHidden = false;
      chromeTapLockUntil = Date.now() + 600;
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
    resetGoToQueue();
    rendererScrollCleanup?.();
    rendererScrollCleanup = null;
    epubAbort?.abort();
    epubAbort = null;
    cancelAnimationFrame(rafId);
    flushPendingProgress();
    clearPlayBusy();
    sleepTimer.destroy();
    if (cleanupAudioReady) {
      cleanupAudioReady();
      cleanupAudioReady = null;
    }
    teardownMediaSession();
    revokeAllBlobUrls();
    loadedDocs.clear();
    try {
      viewEl?.close?.();
      viewEl?.book?.destroy?.();
    } catch {}
  });

  // External SSE hooks called by App.svelte
  export async function syncExternalProgress(incoming?: ProgressRow | null) {
    if (destroyed || loading || playing || pendingProgress || inFlightProgressSaves > 0 || !detail || !viewEl?.renderer) {
      return;
    }
    let prog = incoming ?? null;
    if (incoming === undefined) {
      if (offline.isOffline) return;
      try {
        const res = await api.getProgress(slug);
        prog = res.progress;
      } catch {
        return;
      }
    }
    if (destroyed || playing || pendingProgress || inFlightProgressSaves > 0) return;
    if (!prog || !prog.updated_at) return;
    const incomingMs = Date.parse(prog.updated_at);
    const localMs = Date.parse(lastProgressUpdatedAt || '');
    if (Number.isFinite(localMs) && (!Number.isFinite(incomingMs) || incomingMs <= localMs)) {
      return;
    }
    lastProgressUpdatedAt = prog.updated_at;
    detail = { ...detail, progress: prog };
    offline.updateCachedProgress(slug, prog).catch(() => {});

    const targetCh =
      (prog.chapter_file ? detail.chapters.find((c) => c.file === prog!.chapter_file) : null) || null;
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
      const spMatch = /^p(\d+)-s\d+/.exec(targetSegId);
      const spIdx = spMatch ? parseInt(spMatch[1], 10) : targetCh?.spine_indices?.[0] ?? -1;
      if (spIdx >= 0) {
        await goToSpineOrSeg(spIdx, targetSegId, true);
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
    if (job.book_slug !== slug || job.kind !== 'render') return;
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
    if (offline.savedBooks[slug] && !offline.isOffline) {
      const updated = await offline.refreshOfflineChapter(slug, chapterIndex);
      if (updated) {
        const rec = await offline.getBookRecord(slug);
        if (rec) {
          localAudioFiles = new Set(Object.keys(rec.audio_files || {}));
          const chEntry = rec.alignment?.chapters.find((c) => c.index === chapterIndex);
          const fname = chEntry?.audio.split('/').pop() || '';
          if (fname) revokeChapterBlob(fname);
        }
      }
    }
    await refreshMetadata();

    // 1. Live tap-to-fix hot-swap!
    if (pendingHotSwap && pendingHotSwap.chapterIndex === chapterIndex) {
      const target = pendingHotSwap;
      pendingHotSwap = null;
      synthState = null;
      audioRev = Date.now();
      const ch = detail?.chapters.find((c) => c.index === chapterIndex);
      if (ch && alignByFile.has(ch.file)) {
        const fname = audioFilenameForChapter(ch.file);
        if (fname) revokeChapterBlob(fname);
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

    // 2. Chapter-first progressive synthesis finished!
    if (pendingPlay && pendingPlay.chapterIndex === chapterIndex) {
      const target = pendingPlay;
      pendingPlay = null;
      synthState = null;
      audioRev = Date.now();
      const ch = detail?.chapters.find((c) => c.index === chapterIndex);
      if (ch && alignByFile.has(ch.file)) {
        const fname = audioFilenameForChapter(ch.file);
        if (fname) revokeChapterBlob(fname);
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
            api.startRender(slug, remaining, false).catch(() => {});
            onNotify(`Queued ${remaining.length} remaining chapter(s) in background`);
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
      typeof spineIndex === 'number'
        ? spineIndex
        : (() => {
            const m = /^p(\d+)-s\d+/.exec(segId);
            return m ? parseInt(m[1], 10) : -1;
          })();

    const curDoc = targetSpine >= 0 ? loadedDocs.get(targetSpine) : null;
    const el = curDoc?.getElementById(segId) || null;
    if (el) {
      el.classList.add('vv-active');
      lastHighlightEl = new WeakRef(el);
      if (prefs.autoFollow) {
        const renderer = viewEl?.renderer;
        const isCurrentSection = renderer?.getContents?.()?.some((x: any) => x.index === targetSpine);
        if (isCurrentSection && renderer && curDoc?.body && !goToInFlight && !isRendererDocMidParse()) {
          if (!renderer.scrolled) {
            // Paginated mode: foliate-js lays out the entire chapter in a wide multi-column
            // iframe, so compare the span's column page against renderer.page (not win.innerWidth).
            const rects = el.getClientRects ? Array.from(el.getClientRects()) : [];
            const pageSize = typeof renderer.size === 'number' ? renderer.size : 0;
            const curPage = typeof renderer.page === 'number' ? renderer.page : -1;
            const { firstPage, spansMultiplePages } = targetPageForWrappedSpan(rects, pageSize, 0);
            activeSpanWraps = spansMultiplePages;
            activeSpanTurnedPage = firstPage > 0 ? firstPage : curPage;
            if (firstPage < 0 || firstPage !== curPage) {
              suppressRelocateUntil = Date.now() + 600;
              renderer.scrollToAnchor?.(el, false);
            }
          } else {
            // Scrolled mode: foliate-js stretches the iframe to full document height and
            // scrolls its container from renderer.start to renderer.end.
            const rect = el.getBoundingClientRect();
            const viewStart = typeof renderer.start === 'number' ? renderer.start : 0;
            const viewEnd =
              typeof renderer.end === 'number' ? renderer.end : viewStart + (renderer.size || 0);
            const offscreen =
              viewEnd <= viewStart || rect.top < viewStart + 20 || rect.bottom > viewEnd - 44;
            if (offscreen) {
              suppressRelocateUntil = Date.now() + 600;
              renderer.scrollToAnchor?.(el, false);
            }
          }
        } else if (targetSpine >= 0) {
          if (navGuard.spine !== targetSpine || Date.now() >= navGuard.until) {
            navGuard = { spine: targetSpine, until: Date.now() + 800 };
            goToSpineOrSeg(targetSpine, segId, true);
          }
        }
      }
    } else if (prefs.autoFollow && targetSpine >= 0) {
      if (navGuard.spine !== targetSpine || Date.now() >= navGuard.until) {
        navGuard = { spine: targetSpine, until: Date.now() + 800 };
        goToSpineOrSeg(targetSpine, segId, true);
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
      playing = false;
      cancelAnimationFrame(rafId);
      audioEl?.pause();
      isClipTransitioning = false;
      return;
    }
    if (reachedBookEnd) {
      isBookFinished = true;
      playing = false;
      cancelAnimationFrame(rafId);
      audioEl?.pause();
      isClipTransitioning = false;
      onNotify('Finished book — marked as read');
      return;
    }
    if (next && alignByFile.has(next.file) && isChapterPlayable(next.file)) {
      if (next.spine_indices?.length) goToChapter(next, true);
      loadAndPlayChapter(next.file, 0, true);
      return;
    }
    playing = false;
    cancelAnimationFrame(rafId);
    audioEl?.pause();
    isClipTransitioning = false;
  }

  function handlePlaybackClockTick(fromRaf: boolean) {
    if (!audioEl || !activeAudioChapter || isClipTransitioning || isScrubbing) return;
    if (
      (playBusy || playBusyTimer !== null) &&
      playBusyArmedAtTime !== null &&
      Math.abs((audioEl.currentTime || 0) - playBusyArmedAtTime) >= 0.05
    ) {
      clearPlayBusy();
    }
    if (chapterUsesClipOffsets(activeAudioChapter) && currentTrackFile) {
      const mapped = trackPosToChapterMs(
        activeAudioChapter,
        currentTrackFile,
        (audioEl.currentTime || 0) * 1000,
        currentClipIndex
      );
      if (!mapped) return;
      const durMS = activeAudioChapter.duration_ms || durationSec * 1000;
      const clampedMs = Math.max(0, durMS > 0 ? Math.min(mapped.localMs, durMS) : mapped.localMs);
      currentSec = clampedMs / 1000;
      if (playing && mapped.pastClipEnd) {
        const clips = getChapterClips(activeAudioChapter);
        if (mapped.clipIdx + 1 < clips.length) {
          isClipTransitioning = true;
          loadAndPlayChapter(activeAudioChapter.file, clips[mapped.clipIdx + 1].chapter_offset_ms, true);
        } else {
          handleChapterPlaybackEnded();
        }
        return;
      }
      if (fromRaf) {
        const hit = syncSentenceForTime(clampedMs, false);
        if (Math.abs(clampedMs - lastSavedMS) >= 3500) {
          saveProgress(activeAudioChapter.file, hit?.id || visibleSegId, Math.round(clampedMs));
        }
      } else if (playing) {
        const found = findSegmentAtTime(activeAudioChapter, clampedMs, lastSegIdx);
        if (found) lastSegIdx = found.index;
        if (Math.abs(clampedMs - lastSavedMS) >= 3500) {
          saveProgress(activeAudioChapter.file, found?.seg.id || activeSegId || visibleSegId, Math.round(clampedMs));
          syncMediaSessionPosition();
        }
      }
      return;
    }

    currentSec = audioEl.currentTime;
    const ms = currentSec * 1000;
    if (fromRaf) {
      const hit = syncSentenceForTime(ms, false);
      if (Math.abs(ms - lastSavedMS) >= 3500) {
        saveProgress(activeAudioChapter.file, hit?.id || visibleSegId, Math.round(ms));
      }
    } else if (playing) {
      const found = findSegmentAtTime(activeAudioChapter, ms, lastSegIdx);
      if (found) lastSegIdx = found.index;
      if (Math.abs(ms - lastSavedMS) >= 3500) {
        saveProgress(activeAudioChapter.file, found?.seg.id || activeSegId || visibleSegId, Math.round(ms));
        syncMediaSessionPosition();
      }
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

  function saveProgress(chFile: string, segId: string, posMS: number, finished = false) {
    if (progressSaveTimer) {
      clearTimeout(progressSaveTimer);
      progressSaveTimer = null;
    }
    pendingProgress = null;
    lastSavedMS = posMS;
    inFlightProgressSaves++;
    offline
      .saveProgress(mountedSlug || slug, {
        chapter_file: chFile,
        sentence_id: segId,
        position_ms: posMS,
        finished,
      })
      .then((saved) => {
        if (
          saved?.updated_at &&
          (!lastProgressUpdatedAt || Date.parse(saved.updated_at) > Date.parse(lastProgressUpdatedAt))
        ) {
          lastProgressUpdatedAt = saved.updated_at;
        }
      })
      .catch(() => {})
      .finally(() => {
        inFlightProgressSaves = Math.max(0, inFlightProgressSaves - 1);
      });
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
      const m = /^p(\d+)-s\d+/.exec(effectiveSegId);
      if (m && parseInt(m[1], 10) !== spineIndex) {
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
          loadAndPlayChapter(nextAligned.file, 0);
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
      // Chapter-first progressive synthesis!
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
      loadAndPlayChapter(hit.chapter.file, startMS);
      return;
    }
    if (!ch) {
      onNotify('Navigate to a chapter page to start listening', true);
      return;
    }
    loadAndPlayChapter(ch.file, 0);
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
      const job = await api.startRender(slug, [ch.index], true);
      synthState = { chapterIndex: ch.index, title: ch.title, percent: 0, jobId: job.id };
      pendingPlay = { chapterIndex: ch.index, segId: targetSegId, renderRest: renderRestAfter };
      onNotify(`Generating audio for chapter ${ch.index} — it will start playing when ready`);
    } catch (e: any) {
      onNotify(e.message || 'Could not start audio generation', true);
    }
  }

  function loadAndPlayChapter(chFile: string, startMS: number, gapless = false) {
    if (!audioEl) {
      isClipTransitioning = false;
      return;
    }
    // Fast synchronous path (keeps iOS user gesture & background onended playback alive!)
    const syncResolved = getSyncAudioUrl(chFile, startMS);
    if (syncResolved) {
      audioLoadSeq++;
      applyAudioElement(chFile, syncResolved, startMS, true, false, gapless);
      return;
    }
    // Async IndexedDB blob lookup path (only hit when jumping to a non-preloaded offline chapter)
    const seq = ++audioLoadSeq;
    resolveChapterAudioUrl(chFile, startMS)
      .then((resolved) => {
        if (seq !== audioLoadSeq) return;
        if (!resolved) {
          isClipTransitioning = false;
          onNotify('Offline — audio for this chapter is not saved on this device.', true);
          return;
        }
        applyAudioElement(chFile, resolved, startMS, true, false, gapless);
      })
      .catch(() => {
        if (seq === audioLoadSeq) isClipTransitioning = false;
      });
  }

  function prepareAudioChapter(chFile: string, startMS = 0) {
    const syncResolved = getSyncAudioUrl(chFile, startMS);
    if (syncResolved) {
      audioLoadSeq++;
      applyAudioElement(chFile, syncResolved, startMS, false, false);
      return;
    }
    const seq = ++audioLoadSeq;
    resolveChapterAudioUrl(chFile, startMS)
      .then((resolved) => {
        if (seq !== audioLoadSeq) return;
        if (!resolved) {
          isClipTransitioning = false;
          return;
        }
        applyAudioElement(chFile, resolved, startMS, false, false);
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
    // If paused on the currently visible chapter, resume right where we paused;
    // if the user flipped to a different page/chapter while paused, play from the visible sentence!
    if (audioEl && currentLoadedSrc && activeAudioChapter && visibleChapter?.file === activeAudioChapter.file && currentSec > 0) {
      const visibleHit = visibleSegId ? segLookup.get(visibleSegId) : null;
      if (visibleHit && visibleHit.chapter.file === activeAudioChapter.file) {
        const diffMS = Math.abs(visibleHit.seg.start_ms - currentSec * 1000);
        if (diffMS > 12000) {
          const startMS = seekStartMSForSeg(visibleHit.chapter, visibleHit.seg, isImported);
          seekGuard = { segId: visibleHit.seg.id, until: Date.now() + 500 };
          highlightActiveSpan(visibleHit.seg.id, visibleHit.seg.spine_index, true);
          loadAndPlayChapter(visibleHit.chapter.file, startMS);
          return;
        }
      }
      audioEl.volume = 1;
      armPlayBusy();
      audioEl.play().catch((err: any) => {
        clearPlayBusy();
        if (err?.name !== 'AbortError') {
          onNotify(err?.message || 'Could not start audio playback', true);
        }
      });
      return;
    }
    playFromSegment(visibleSegId, visibleSpineIndex);
  }

  function seekToSec(sec: number, debounceSave = false, deferCrossTrack = false) {
    if (!audioEl || loading || !positionRestored) return;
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
          syncMediaSessionPosition();
        } else if (!deferCrossTrack) {
          if (wantPlay) loadAndPlayChapter(activeAudioChapter.file, ms);
          else prepareAudioChapter(activeAudioChapter.file, ms);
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
    syncMediaSessionPosition();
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
        loadAndPlayChapter(next.file, 0);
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

  // Annotations & Quick Fix handlers
  async function removeAnnotationById(id: string, label: string) {
    try {
      const res = await offline.deleteAnnotation(slug, id);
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
    const sid = segIdOverride || activeSegId || visibleSegId;
    if (!sid) {
      onNotify('No sentence selected or active yet', true);
      return;
    }
    const quote = quoteOverride || getSpanText(sid) || visibleQuote || sid;
    const chFile = segLookup.get(sid)?.chapter.file || visibleChapter?.file || audioChapterFile || '';
    try {
      const { row, offlineQueued } = await offline.createAnnotation(slug, {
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
        const res = await offline.updateAnnotation(slug, target.existingId, { note: text });
        await reloadAnnotations();
        onNotify(res.offlineQueued ? 'Saved note (will sync when online)' : 'Saved note');
      } else {
        const { row, offlineQueued } = await offline.createAnnotation(slug, {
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
      const chFile = activeAudioChapter?.file || visibleChapter?.file || '';
      const segId = activeSegId || visibleSegId || '';
      const posMs = activeAudioChapter ? Math.round(getCurrentChapterMs()) : 0;
      if (chFile) {
        await offline
          .saveProgress(mountedSlug || slug, {
            chapter_file: chFile,
            sentence_id: segId,
            position_ms: posMs,
            finished: isBookFinished,
          })
          .catch(() => {});
      }
      onSwitchToPlayer();
    } finally {
      switchingToPlayer = false;
    }
  }

  function openQuickFix(segId: string, text: string, spineIndex?: number, chapterFileOverride?: string) {
    const spIdx =
      typeof spineIndex === 'number'
        ? spineIndex
        : (() => {
            const m = /^p(\d+)-s\d+/.exec(segId);
            return m ? parseInt(m[1], 10) : visibleSpineIndex;
          })();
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
    const spMatch = /^p(\d+)-s\d+/.exec(a.sentence_id);
    const spIdx = spMatch ? parseInt(spMatch[1], 10) : -1;
    if (spIdx >= 0) {
      goToSpineOrSeg(spIdx, a.sentence_id);
    }
    const hit = segLookup.get(a.sentence_id);
    if (hit && isChapterPlayable(hit.chapter.file)) {
      const startMS = seekStartMSForSeg(hit.chapter, hit.seg, isImported);
      currentSec = startMS / 1000;
      seekGuard = { segId: hit.seg.id, until: Date.now() + 500 };
      highlightActiveSpan(hit.seg.id, hit.seg.spine_index, false);
      if (playing) loadAndPlayChapter(hit.chapter.file, startMS);
      else prepareAudioChapter(hit.chapter.file, startMS);
    }
  }

  // Media Session API for iPhone lock screen, AirPods, CarPlay Bluetooth
  function syncMediaSessionPosition() {
    if (!('mediaSession' in navigator) || !audioEl) return;
    const usesClips = Boolean(activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter));
    const dur = usesClips
      ? durationSec || (activeAudioChapter ? activeAudioChapter.duration_ms / 1000 : 0)
      : Number.isFinite(audioEl.duration) && audioEl.duration > 0
        ? audioEl.duration
        : durationSec;
    if (!Number.isFinite(dur) || dur <= 0) return;
    const pos = Math.max(0, Math.min(usesClips ? currentSec : audioEl.currentTime || 0, dur));
    try {
      navigator.mediaSession.setPositionState?.({
        duration: dur,
        playbackRate: audioEl.playbackRate || prefs.playbackRate || 1.0,
        position: pos,
      });
    } catch {}
  }

  function setupMediaSession() {
    if (!('mediaSession' in navigator)) return;
    const ms = navigator.mediaSession;
    const nowSec = () => getCurrentChapterMs() / 1000;
    ms.setActionHandler('play', () => togglePlay());
    ms.setActionHandler('pause', () => audioEl?.pause());
    ms.setActionHandler('seekbackward', (d) => seekToSec(nowSec() - (d?.seekOffset || SKIP_BACK_SECONDS)));
    ms.setActionHandler('seekforward', (d) => seekToSec(nowSec() + (d?.seekOffset || SKIP_FORWARD_SECONDS)));
    try {
      ms.setActionHandler('seekto', (d) => {
        if (typeof d?.seekTime === 'number' && Number.isFinite(d.seekTime)) {
          seekToSec(d.seekTime);
        }
      });
    } catch {}
    ms.setActionHandler('previoustrack', () => stepChapter(-1));
    ms.setActionHandler('nexttrack', () => stepChapter(1));
    updateMediaSession();
    syncMediaSessionPosition();
  }

  function teardownMediaSession() {
    if (!('mediaSession' in navigator)) return;
    const ms = navigator.mediaSession;
    for (const action of ['play', 'pause', 'seekbackward', 'seekforward', 'seekto', 'previoustrack', 'nexttrack'] as const) {
      try {
        ms.setActionHandler(action, null);
      } catch {}
    }
    try {
      ms.metadata = null;
    } catch {}
  }

  const nativeShare = preferNativeShare();
  const shareIcon = shareActionIcon(nativeShare);

  async function handleShareFromReader(includeChapter: boolean) {
    const ch = includeChapter ? visibleChapter : null;
    const payload = buildBookSharePayload({
      slug,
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
    if (!('mediaSession' in navigator) || !detail) return;
    const displayTitle = readerBookTitle() || detail.summary.title;
    const coverUrl =
      coverBlobUrl ||
      (!offline.isOffline && detail.summary.cover_path
        ? `${window.location.origin}/api/books/${encodeURIComponent(slug)}/cover`
        : undefined);
    navigator.mediaSession.metadata = new MediaMetadata({
      title: activeAudioChapter?.title || visibleChapter?.title || displayTitle,
      artist: detail.summary.author || 'Varrovox',
      album: displayTitle,
      artwork: coverUrl ? [{ src: coverUrl, sizes: '512x512', type: 'image/jpeg' }] : [],
    });
  }

  function isTextOrRangeTarget(target: EventTarget | null): boolean {
    if (!target || typeof (target as HTMLElement).tagName !== 'string') return false;
    const el = target as HTMLElement;
    const tag = el.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
      return true;
    }
    if (el.isContentEditable) return true;
    return Boolean(
      el.closest?.(
        'input, textarea, select, [contenteditable="true"], [role="switch"], [role="radio"], [role="slider"], [role="textbox"], [role="combobox"], [role="spinbutton"]'
      )
    );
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

  function hasNativeModalOpen(): boolean {
    return typeof document !== 'undefined' && Boolean(document.querySelector('dialog[open]'));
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
      hasNativeModalOpen()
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
    if (hasAnyOverlayOpen()) {
      if (e.code === 'Escape') {
        // Native <dialog> handles Escape on its own topmost layer.
        if (hasNativeModalOpen()) return;
        e.preventDefault();
        if (fixOpen) {
          fixOpen = false;
        } else if (searchOpen) {
          closeSearch();
        } else if (tocOpen) {
          tocOpen = false;
        } else if (settingsOpen) {
          settingsOpen = false;
        } else if (annOpen) {
          annOpen = false;
        }
      }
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
      setTimeout(() => searchFormEl?.querySelector<HTMLInputElement>('input')?.focus(), 20);
      return;
    }

    const btnOrLink = findButtonOrLinkTarget(e.target);

    if (e.code === 'Space') {
      // On a button/link, Space activates the control only when focused via keyboard (:focus-visible
      // and not pointer-opened dialog focus return); otherwise Space toggles playback.
      const isKeyboardControlFocus = Boolean(
        btnOrLink &&
          btnOrLink.matches(':focus-visible') &&
          !btnOrLink.hasAttribute('data-vv-pointer-focus')
      );
      if (isKeyboardControlFocus) return;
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
      } else if (chromeHidden) {
        e.preventDefault();
        chromeHidden = false;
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
  <h1 class="r-sr-only">{readerBookTitle() || slug}</h1>

  <!-- Top Reader Bar -->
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
        }}
      />
      {#if canGoBack}
        <IconButton
          icon="undo"
          label="Return to previous location"
          onclick={() => {
            viewEl?.history?.back?.();
            setTimeout(() => (canGoBack = Boolean(viewEl?.history?.canGoBack)), 80);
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
      <span class="r-book">{readerBookTitle() || slug}</span>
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
          if (searchOpen) {
            setTimeout(() => searchFormEl?.querySelector<HTMLInputElement>('input')?.focus(), 20);
          }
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

  <!-- Main Foliate Viewport -->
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
            if (!playing) chromeHidden = true;
            viewEl?.prev();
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
            if (!playing) chromeHidden = true;
            viewEl?.next();
          }}
        >
          <Icon name="chevron-right" size="lg" />
        </button>
      {/if}
    {/if}

    <!-- Floating Sentence Action Bar (when user taps a sentence in the EPUB) -->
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
        syncMediaSessionPosition();
      }
    }}
    onplay={() => {
      playing = true;
      isClipTransitioning = false;
      isBookFinished = false;
      chromeHidden = false;
      readyTapToPlay = null;
      if (audioEl && sleepTimer.mode !== 'timed') audioEl.volume = 1;
      updateMediaSession();
      syncMediaSessionPosition();
      startTick();
      if (audioChapterFile) preloadNextChapterAudio(audioChapterFile);
    }}
    onplaying={() => {
      clearPlayBusy();
    }}
    oncanplay={() => {
      clearPlayBusy();
    }}
    onwaiting={() => {
      if (playing) armPlayBusy();
    }}
    onpause={() => {
      playing = false;
      clearPlayBusy();
      cancelAnimationFrame(rafId);
      if (audioEl && activeAudioChapter && !isBookFinished && !isClipTransitioning) {
        const ms = getCurrentChapterMs();
        const hit = findSegmentAtTime(activeAudioChapter, ms, lastSegIdx);
        saveProgress(activeAudioChapter.file, hit?.seg.id || activeSegId || visibleSegId, ms);
        syncMediaSessionPosition();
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
        syncMediaSessionPosition();
      }
    }}
    onerror={() => {
      playing = false;
      clearPlayBusy();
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
      clearPlayBusy();
      if (isClipTransitioning) return;
      if (activeAudioChapter && chapterUsesClipOffsets(activeAudioChapter)) {
        const clips = getChapterClips(activeAudioChapter);
        if (currentClipIndex + 1 < clips.length) {
          isClipTransitioning = true;
          loadAndPlayChapter(activeAudioChapter.file, clips[currentClipIndex + 1].chapter_offset_ms, true);
          return;
        }
      }
      handleChapterPlaybackEnded();
    }}
  ></audio>

  <!-- Sticky Bottom Transport Bar -->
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
            loadAndPlayChapter(r.chapterFile, r.startMS);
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
            busy={playBusy}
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
              isScrubbing = false;
              wasPlayingBeforeScrub = false;
              if (audioEl && activeAudioChapter) {
                currentSec = getCurrentChapterMs() / 1000;
              } else {
                currentSec = restoreSec;
              }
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

  <Dialog bind:open={settingsOpen} title="Appearance" placement="end" scrim="none">
    <div class="appear-body">
      <RadioList
        legend="Theme"
        layout="inline"
        options={READER_THEME_OPTIONS}
        value={prefs.theme}
        onchange={(val) => (prefs.theme = val as Theme)}
      />
      <RadioList
        legend="Layout"
        layout="inline"
        options={LAYOUT_OPTIONS}
        value={prefs.flow}
        onchange={(val) => (prefs.flow = val as ReaderFlow)}
      />
      <RadioList
        legend="Font"
        layout="inline"
        options={FONT_OPTIONS}
        value={prefs.font}
        onchange={(val) => (prefs.font = val as FontChoice)}
      />
      <div class="appear-slider">
        <div class="appear-slider-head">
          <label for="reader-size-range" class="appear-slider-lbl">Size</label>
          <span class="appear-slider-val" aria-hidden="true">{prefs.fontSize}%</span>
        </div>
        <input
          id="reader-size-range"
          class="neutral-range"
          type="range"
          min="85"
          max="150"
          step="5"
          bind:value={prefs.fontSize}
          aria-valuetext={`${prefs.fontSize} percent`}
          style={`--pct: ${fontSizePct}%`}
        />
      </div>
      <div class="appear-slider">
        <div class="appear-slider-head">
          <label for="reader-lh-range" class="appear-slider-lbl">Line spacing</label>
          <span class="appear-slider-val" aria-hidden="true">{prefs.lineHeight.toFixed(1)}</span>
        </div>
        <input
          id="reader-lh-range"
          class="neutral-range"
          type="range"
          min="1.3"
          max="2.1"
          step="0.1"
          bind:value={prefs.lineHeight}
          aria-valuetext={`${prefs.lineHeight.toFixed(1)}`}
          style={`--pct: ${lineHeightPct}%`}
        />
      </div>
    </div>
  </Dialog>

  <Dialog bind:open={moreOpen} title="More" placement="end">
  <div class="sheet-groups">
    <section
      class={['sheet-group', { 'more-mob-only': !showTextOnlyFooter }]}
      aria-labelledby="reader-more-chapter"
    >
      <h3 id="reader-more-chapter" class="sheet-group-label">This chapter</h3>
      <div class="sheet-list">
        <ListRow
          title="Previous chapter"
          disabled={!hasPrevChapter}
          onclick={() => {
            moreOpen = false;
            stepChapter(-1);
          }}
        >
          {#snippet leading()}<Icon name="skip-back" size="md" />{/snippet}
        </ListRow>
        <ListRow
          title="Next chapter"
          disabled={!hasNextChapter}
          onclick={() => {
            moreOpen = false;
            stepChapter(1);
          }}
        >
          {#snippet leading()}<Icon name="skip-forward" size="md" />{/snippet}
        </ListRow>
        <ListRow
          title={currentBookmark ? 'Remove bookmark' : 'Bookmark'}
          onclick={() => {
            moreOpen = false;
            toggleBookmarkCurrent();
          }}
        >
          {#snippet leading()}
            <Icon name={currentBookmark ? 'bookmark-filled' : 'bookmark'} size="md" />
          {/snippet}
        </ListRow>
        {#if !isImported && hasAnyAudio}
          <ListRow
            title="Flag audio"
            subtitle="Mark the current sentence for pronunciation review"
            onclick={() => {
              moreOpen = false;
              createQuickAnnotation('pronunciation_flag');
            }}
          >
            {#snippet leading()}<Icon name="flag" size="md" />{/snippet}
          </ListRow>
        {/if}
      </div>
    </section>

    {#if hasAnyAudio}
      <section class="sheet-group" aria-labelledby="reader-more-listening">
        <h3 id="reader-more-listening" class="sheet-group-label">Listening</h3>
        <div class="sheet-list">
          {#if onSwitchToPlayer}
            <ListRow
              title="Listen-only player"
              subtitle="Large controls for commuting or bedtime"
              disabled={switchingToPlayer}
              onclick={() => {
                moreOpen = false;
                void switchToListenOnlyPlayer();
              }}
            >
              {#snippet leading()}<Icon name="headphones" size="md" />{/snippet}
            </ListRow>
          {/if}
          <div class="more-mob-only">
            <ListRow
              title="Playback speed"
              meta={formatSpeed(prefs.playbackRate)}
              metaMono
              onclick={() => {
                moreOpen = false;
                speedOpen = true;
              }}
            >
              {#snippet leading()}<Icon name="gauge" size="md" />{/snippet}
            </ListRow>
            <ListRow
              title="Sleep timer"
              meta={
                sleepTimer.mode === 'timed'
                  ? fmtClock(sleepTimer.remainingSec)
                  : sleepTimer.mode === 'chapter'
                    ? 'End of chapter'
                    : 'Off'
              }
              metaMono={sleepTimer.mode === 'timed'}
              onclick={() => {
                moreOpen = false;
                sleepOpen = true;
              }}
            >
              {#snippet leading()}<Icon name="moon" size="md" />{/snippet}
            </ListRow>
          </div>
          <ToggleRow
            label="Turn pages while listening"
            bind:checked={prefs.autoFollow}
          />
        </div>
      </section>
    {/if}

    {#if isAdmin && !isImported}
      <section class="sheet-group" aria-labelledby="reader-more-narration">
        <h3 id="reader-more-narration" class="sheet-group-label">Narration</h3>
        <div class="sheet-list">
          <ToggleRow
            label="Continue with the rest of the book"
            hint="When generating audio for a chapter, queue the remaining chapters automatically"
            bind:checked={renderRestAfter}
          />
        </div>
      </section>
    {/if}

    {#if detail}
      <section class="sheet-group" aria-labelledby="reader-more-share">
        <h3 id="reader-more-share" class="sheet-group-label">Share</h3>
        <div class="sheet-list">
          <ListRow
            title={nativeShare ? 'Share book' : 'Copy book link'}
            onclick={() => {
              moreOpen = false;
              void handleShareFromReader(false);
            }}
          >
            {#snippet leading()}<Icon name={shareIcon} size="md" />{/snippet}
          </ListRow>
          {#if visibleChapter?.file}
            <ListRow
              title={nativeShare ? 'Share this chapter' : 'Copy chapter link'}
              subtitle={visibleChapter.title || undefined}
              onclick={() => {
                moreOpen = false;
                void handleShareFromReader(true);
              }}
            >
              {#snippet leading()}<Icon name={shareIcon} size="md" />{/snippet}
            </ListRow>
          {/if}
        </div>
      </section>
    {/if}

    {#if offline.supported}
      <section bind:this={offlineSectionEl} class="sheet-group" aria-labelledby="reader-more-device">
        <h3 id="reader-more-device" class="sheet-group-label">This device</h3>
        <div class="sheet-list">
          {#if offlineDownload}
            <div class="offline-progress-row">
              <StatusLine
                icon="download"
                text={offlineDownload.currentLabel || 'Saving offline…'}
              />
              <Button variant="ghost" onclick={() => offline.cancelDownload(slug)}>Cancel</Button>
            </div>
          {:else if offlineInfo}
            {@const offlineSummary =
              offlineInfo.status === 'complete'
                ? `${offlineInfo.expected_chapters > 0 ? `Saved (${offlineInfo.downloaded_chapters} ch)` : 'Saved (EPUB text)'} · ${fmtBytes(offlineInfo.total_bytes)}${playingFromOffline || usingOfflineEpub ? ' · Using local copy' : ''}`
                : `Partial (${offlineInfo.downloaded_chapters}/${offlineInfo.expected_chapters} ch) · ${fmtBytes(offlineInfo.total_bytes)}${playingFromOffline || usingOfflineEpub ? ' · Using local copy' : ''}`}
            {#if !offline.isOffline && offlineNeedsUpdate}
              <ListRow
                title={offlineInfo.status === 'partial' ? 'Resume offline download' : 'Update offline copy'}
                subtitle={offlineSummary}
                onclick={saveCurrentBookOffline}
              >
                {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
              </ListRow>
            {/if}
            {#if offlineError}
              <p class="sheet-error" role="alert">{offlineError}</p>
            {/if}
            <ListRow
              title="Remove offline copy"
              subtitle={offlineSummary}
              onclick={requestRemoveBookOffline}
            >
              {#snippet leading()}<Icon name="trash" size="md" />{/snippet}
            </ListRow>
          {:else}
            <ListRow
              title={offline.isOffline ? 'Reconnect to save offline' : 'Save book offline'}
              disabled={offline.isOffline}
              onclick={saveCurrentBookOffline}
            >
              {#snippet leading()}<Icon name="download" size="md" />{/snippet}
            </ListRow>
            {#if offlineError}
              <p class="sheet-error" role="alert">{offlineError}</p>
            {/if}
          {/if}
        </div>
      </section>
    {/if}
  </div>
</Dialog>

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
  showExtend={true}
  onOff={() => sleepTimer.clear(true)}
  onMinutes={(mins) => sleepTimer.setMinutes(mins)}
  onEndOfChapter={() => sleepTimer.setEndOfChapter()}
  onExtend={(mins) => sleepTimer.extend(mins)}
/>

  <!-- In-Book Full-Text Search Side / Bottom Sheet -->
  <Dialog
    bind:open={searchOpen}
    title="Search book"
    subtitle={
      searchHits.length > 0
        ? `${searchHits.length} ${searchHits.length === 1 ? 'match' : 'matches'}`
        : undefined
    }
    placement="end"
    onclose={handleSearchDialogClose}
  >
    <form
      bind:this={searchFormEl}
      class="search-form"
      onsubmit={(e) => {
        e.preventDefault();
        runBookSearch();
      }}
    >
      <div class="search-field-wrap">
        <Field
          label="Search text in this book"
          hideLabel
          type="search"
          leadingIcon="search"
          placeholder="Search text in this book…"
          enterkeyhint="search"
          autofocus
          bind:value={searchQuery}
          oninput={() => {
            if (searchError) searchError = '';
          }}
        />
      </div>
      <Button variant="primary" type="submit" disabled={searching || !searchQuery.trim()}>
        {searching ? '…' : 'Find'}
      </Button>
    </form>

    <div class="search-results">
      {#if searching && searchHits.length === 0}
        <p class="search-empty">Searching book…</p>
      {:else if searchError}
        <p class="sheet-error" role="alert">{searchError}</p>
      {:else if !searching && lastSearchedQuery && lastSearchedQuery === searchQuery.trim() && searchHits.length === 0}
        <p class="search-empty">No matches found.</p>
      {:else}
        {#each searchHits as hit, i (hit.cfi + ':' + i)}
          <button type="button" class="search-hit" onclick={() => jumpToSearchHit(hit)}>
            {#if hit.label}
              <span class="hit-label">{hit.label}</span>
            {/if}
            <span class="hit-excerpt">
              {hit.before}<mark>{hit.match}</mark>{hit.after}
            </span>
          </button>
        {/each}
      {/if}
    </div>
  </Dialog>

  <!-- Chapters Side / Bottom Sheet -->
  <Dialog
    bind:open={tocOpen}
    title="Chapters"
    subtitle={detail ? `${detail.chapters.length} ${detail.chapters.length === 1 ? 'chapter' : 'chapters'}` : undefined}
    placement="start"
  >
    {#if showTocFilter}
      <div class="toc-filter">
        <Field
          label="Filter chapters"
          hideLabel
          type="search"
          leadingIcon="search"
          placeholder="Filter chapters"
          enterkeyhint="search"
          bind:value={tocQuery}
        />
      </div>
    {/if}

    <div bind:this={tocListEl} class="toc-rows">
      {#if filteredTocEntries.length === 0 && normalizedTocQuery}
        <div class="toc-empty">
          <p class="search-empty">No chapters match “{tocQuery.trim()}”.</p>
          <Button variant="ghost" onclick={() => (tocQuery = '')}>Clear filter</Button>
        </div>
      {:else}
        {#each filteredTocEntries as { ch, origIdx: i } (ch.file)}
          {@const chFiles = trackFilesForChapter(ch.file)}
          {@const chSaved = chFiles.length > 0 && chFiles.every((f) => localAudioFiles.has(f))}
          {@const chAlign = alignByFile.get(ch.file)}
          {@const durSec = chAlign && chAlign.duration_ms > 0 ? chAlign.duration_ms / 1000 : (ch.duration_ms || 0) / 1000}
          {@const isCurrent = visibleChapter?.file === ch.file}
          {@const hasActiveAudio = isCurrent && audioChapterFile === ch.file && durationSec > 0}
          <ChapterRow
            index={ch.index}
            title={ch.title}
            durationText={durSec > 0 ? fmtClock(durSec) : ch.rendered ? '' : 'Text only'}
            monoDuration={durSec > 0}
            current={isCurrent}
            earlier={visibleChapterIdx >= 0 && i < visibleChapterIdx}
            stateLine={
              isCurrent
                ? hasActiveAudio
                  ? playing
                    ? `Playing · ${fmtClock(currentSec)} of ${fmtClock(durationSec)}`
                    : `Paused at ${fmtClock(currentSec)} of ${fmtClock(durationSec)}`
                  : 'Current chapter'
                : ''
            }
            progressPct={hasActiveAudio ? Math.round((currentSec / durationSec) * 100) : 0}
            savedLocally={chSaved}
            unavailableText={ch.rendered && offline.isOffline && !chSaved ? 'Not saved' : ''}
            onclick={() => {
              tocOpen = false;
              if (ch.spine_indices?.length) goToChapter(ch);
              if (alignByFile.has(ch.file) && isChapterPlayable(ch.file)) {
                if (playing) loadAndPlayChapter(ch.file, 0);
                else prepareAudioChapter(ch.file, 0);
              }
            }}
          />
        {/each}
      {/if}
    </div>
  </Dialog>

  <Dialog
    bind:open={noteOpen}
    title={noteTarget?.existingId ? 'Edit note' : 'Add note'}
    dismissible={!noteSaving}
  >
    {#if noteTarget}
      <div class="note-dialog-body">
        <p class="note-dialog-quote">“{noteTarget.text}”</p>
        <Field
          as="textarea"
          label="Note"
          hideLabel
          rows={4}
          placeholder="Write a note about this passage…"
          autofocus
          disabled={noteSaving}
          bind:value={noteDraft}
        />
      </div>
    {/if}
    {#snippet footer()}
      <Button variant="ghost" disabled={noteSaving} onclick={() => (noteOpen = false)}>Cancel</Button>
      <Button
        variant="primary"
        disabled={noteSaving || (!noteTarget?.existingId && !noteDraft.trim())}
        onclick={() => void saveSentenceNote()}
      >
        {noteSaving ? 'Saving…' : 'Save note'}
      </Button>
    {/snippet}
  </Dialog>

{#if isAdmin && !isImported}
  <QuickFixDialog
    bind:open={fixOpen}
    {slug}
    lang={detail?.config.lang || 'b'}
    chapterFile={fixChapterFile}
    chapterIndex={fixChapterIndex}
    segId={fixSegId}
    displayText={fixDisplayText}
    onSaved={onHotfixSaved}
    {onNotify}
  />
{/if}

<AnnotationsDrawer
  bind:open={annOpen}
  {slug}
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

  .r-sr-only {
    position: absolute;
    width: var(--border-hairline);
    height: var(--border-hairline);
    padding: 0;
    margin: calc(var(--border-hairline) * -1);
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
    border: 0;
  }

  .r-top {
    position: sticky;
    top: 0;
    z-index: 2;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-1);
    padding: calc(var(--space-1) + env(safe-area-inset-top, 0px)) var(--space-1) var(--space-1);
    background: var(--color-bg);
    color: var(--color-ink);
    border-bottom: var(--border-hairline) solid var(--color-line);
    flex-shrink: 0;
    transition:
      transform var(--duration-ui) var(--ease-out),
      opacity var(--duration-ui) var(--ease-out);
  }
  .reader-shell.chrome-hidden .r-top {
    transform: translateY(calc(var(--space-2) * -1));
    opacity: 0;
    pointer-events: none;
  }
  .reader-shell.chrome-hidden .page-edge {
    opacity: 0;
  }
  :global(html.ios-standalone) .r-top {
    padding-top: calc(var(--space-8) + env(safe-area-inset-top, 0px));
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
  .search-form {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    padding-bottom: var(--space-3);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }
  .search-field-wrap {
    flex: 1 1 auto;
    min-width: 0;
  }
  .toc-filter {
    position: sticky;
    top: calc(var(--space-4) * -1);
    z-index: 1;
    background: var(--color-surface);
    padding: var(--space-4) 0 var(--space-3);
    margin: calc(var(--space-4) * -1) 0 0;
  }
  .toc-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-2);
    padding: var(--space-4) 0;
  }
  .note-dialog-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }
  .note-dialog-quote {
    margin: 0;
    padding-left: var(--space-3);
    border-left: var(--border-indicator) solid var(--color-line-strong);
    font-family: var(--font-serif);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }
  .search-results {
    display: flex;
    flex-direction: column;
  }
  .search-empty {
    margin: 0;
    padding: var(--space-4) 0;
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }
  .search-hit {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    width: 100%;
    min-height: var(--tap-min);
    padding: var(--space-3) 0;
    border: 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
    transition: background var(--duration-press) var(--ease-out);
  }
  .search-hit:last-child {
    border-bottom: 0;
  }
  .search-hit:active {
    background: var(--color-surface-subtle);
  }
  .search-hit:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }
  .hit-label {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }
  .hit-excerpt {
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
  }
  .hit-excerpt mark {
    background: var(--color-selection);
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
    border-radius: var(--radius-sm);
    padding: 0 var(--space-1);
  }
  .r-stage {
    position: relative;
    flex: 1;
    min-height: 0;
    overflow: hidden;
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
    margin: var(--space-14) auto;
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
    top: 0;
    bottom: 0;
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
  .page-edge.left { left: var(--space-3); }
  .page-edge.right { right: var(--space-3); }

  @media (min-width: 640px) {
    .r-top {
      padding: calc(var(--space-1) + env(safe-area-inset-top, 0px)) var(--space-3) var(--space-1);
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

  .appear-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }
  .appear-slider {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }
  .appear-slider-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }
  .appear-slider-lbl {
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }
  .appear-slider-val {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }
  .neutral-range {
    appearance: none;
    -webkit-appearance: none;
    width: 100%;
    height: var(--tap-min);
    margin: 0;
    padding: 0;
    background: transparent;
    cursor: pointer;
    touch-action: pan-y;
  }
  .neutral-range:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }
  .neutral-range::-webkit-slider-runnable-track {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: linear-gradient(
      to right,
      var(--color-ink) 0%,
      var(--color-ink) var(--pct, 0%),
      var(--color-line) var(--pct, 0%),
      var(--color-line) 100%
    );
  }
  .neutral-range::-webkit-slider-thumb {
    -webkit-appearance: none;
    appearance: none;
    width: var(--space-4);
    height: var(--space-4);
    margin-top: calc((var(--space-4) - var(--bar-height)) / -2);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-surface);
  }
  .neutral-range::-moz-range-track {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-line);
  }
  .neutral-range::-moz-range-progress {
    height: var(--bar-height);
    border-radius: var(--radius-sm);
    background: var(--color-ink);
  }
  .neutral-range::-moz-range-thumb {
    width: var(--space-4);
    height: var(--space-4);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-surface);
  }

  .sel-bar {
    position: absolute;
    left: 50%;
    bottom: var(--space-3);
    transform: translateX(-50%);
    z-index: 3;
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
    top: var(--space-3);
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

  .r-transport {
    position: relative;
    z-index: 2;
    flex-shrink: 0;
    background: var(--color-bg);
    color: var(--color-ink);
    border-top: var(--border-hairline) solid var(--color-line);
    padding: var(--space-1) var(--space-3) max(var(--space-5), env(safe-area-inset-bottom, 0px));
    transition:
      transform var(--duration-ui) var(--ease-out),
      opacity var(--duration-ui) var(--ease-out);
  }
  .reader-shell.chrome-hidden .r-transport {
    transform: translateY(var(--space-2));
    opacity: 0;
    pointer-events: none;
  }
  :global(html.ios-standalone-clipped) .r-transport {
    padding-bottom: var(--space-5);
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
    padding-bottom: max(var(--space-2), env(safe-area-inset-bottom, 0px));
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
      padding: var(--space-2) var(--space-4) max(var(--space-3), env(safe-area-inset-bottom, 0px));
    }
    .t-mob-banner {
      display: none;
    }
    .t-textonly-title {
      display: inline;
    }
    .more-mob-only {
      display: none;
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
    .search-hit:hover,
    .sel-btn-secondary:hover {
      background: var(--color-surface-subtle);
      color: var(--color-ink);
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
    .r-top-btn,
    .t-aux-btn,
    .swatch-btn,
    .sel-btn,
    .search-hit,
    .page-edge {
      transition-duration: 0.01ms;
    }
    .r-top-btn:active,
    .t-aux-btn:active,
    .swatch-btn:active,
    .sel-btn:active {
      transform: none;
    }
  }

  .sheet-groups {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }
  .sheet-group {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }
  .sheet-group-label {
    margin: 0;
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }
  .sheet-list {
    display: flex;
    flex-direction: column;
  }
  .offline-progress-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
  }
  .sheet-error {
    margin: var(--space-2) 0 0;
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-danger);
  }

  @media (min-width: 640px) {
    .more-mob-only,
    .sheet-group.more-mob-only {
      display: none;
    }
  }
  .toc-rows {
    display: flex;
    flex-direction: column;
  }
</style>
