<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    bookCoverUrl,
    fmtBytes,
    fmtDuration,
    getBookKobo,
    isNetworkError,
    jobKindLabel,
    setBookKobo,
    type BookDetail,
    type CollectionSummary,
    type JobRow,
    type MatchSuggestionRow,
    type VoiceOption,
  } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { offline } from '../../lib/offline.svelte';
  import { getRouteSignals } from '../../lib/routeSignals';
  import {
    buildHeroMetaFacts,
    computeBookFlags,
    computeBookPosition,
    computeHeroStatus,
    primaryBookActionLabel,
  } from '../../lib/book';
  import { parseGenres } from '../../lib/genre';
  import {
    buildBookSharePayload,
    preferNativeShare,
    shareActionIcon,
    shareActionLabel,
    shareLink,
  } from '../../lib/share';
  import { displayBookTitle, fmtSeq, splitDisplayTitle } from '../../lib/shelf';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Icon,
    ProgressBar,
    Skeleton,
    StatusLine,
    focusIsLost,
  } from '../../lib/ui';
  import { measureClamp } from '../detail/clamp';
  import BookSheet from './BookSheet.svelte';
  import ChapterList from './ChapterList.svelte';

  interface Props {
    slug: string;
    isAdmin?: boolean;
    voices?: readonly VoiceOption[];
    allCollections?: CollectionSummary[];
    jobs?: readonly JobRow[];
    onBack: () => void;
    onOpenBook?: (slug: string) => void;
    onOpenSeries?: (slug: string) => void;
    onOpenCollection?: (slug: string) => void;
    onOpenAuthor?: (slug: string) => void;
    onOpenGenre?: (genre: string) => void;
    onOpenListen: (slug: string, chapterFile: string) => void;
    onOpenPlayer?: (slug: string, chapterFile: string) => void;
    onOpenBookSettings: (slug: string) => void;
    onOpenAudio?: (slug: string) => void;
    onOpenStudio?: (slug: string) => void;
    onJobCreated?: (job: JobRow) => void;
    onProgressChanged?: () => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
    onSheetMetaChange?: (info: { sheetOpen: boolean; pendingMatches: number; ready: boolean }) => void;
    onContentReady?: () => void;
  }

  let {
    slug,
    isAdmin = false,
    voices = [],
    allCollections = [],
    jobs = [],
    onBack,
    onOpenBook,
    onOpenSeries,
    onOpenCollection,
    onOpenAuthor,
    onOpenGenre,
    onOpenListen,
    onOpenPlayer,
    onOpenBookSettings,
    onOpenAudio,
    onOpenStudio,
    onJobCreated,
    onProgressChanged,
    onOrganizationChanged,
    onNotify,
    onSheetMetaChange,
    onContentReady,
  }: Props = $props();

  let detail = $state<BookDetail | null>(null);
  let coverFailed = $state(false);
  let offlineCoverUrl = $state<string | null>(null);
  let offlineMissing = $state(false);
  let localAudioFiles = $state<Set<string>>(new Set());
  let onKobo = $state(false);
  let koboBusy = $state(false);
  let markingFinished = $state(false);
  let resettingProgress = $state(false);
  let removingOffline = $state(false);
  let syncingAudiobook = $state(false);
  let matchBusy = $state<'' | 'accept' | 'dismiss'>('');
  let dismissMatchTarget = $state<MatchSuggestionRow | null>(null);
  let dismissMatchConfirmOpen = $state(false);
  let colBusySlug = $state('');
  let pendingMatches = $state<MatchSuggestionRow[]>([]);
  let descExpanded = $state(false);
  let descOverflows = $state(false);

  let sheetOpen = $state(false);
  let confirmRemoveOpen = $state(false);
  let confirmUnreadOpen = $state(false);

  let destroyed = false;
  let reloadSeq = 0;
  let readySignaledForSlug = '';
  const routeSignals = getRouteSignals();

  $effect(() => {
    const name = titleParts.main?.trim() || detail?.summary?.title?.trim() || '';
    if (name && slug) {
      routeSignals?.reportTitle(`book:${slug}`, name);
    }
  });

  $effect(() => {
    if (offlineMissing) {
      void tick().then(() => routeSignals?.reportReady());
    }
  });

  async function signalContentReady(reqSlug: string) {
    if (readySignaledForSlug === reqSlug) return;
    readySignaledForSlug = reqSlug;
    await tick();
    if (!destroyed && slug === reqSlug) {
      onContentReady?.();
    }
  }

  let flags = $derived(computeBookFlags(detail));
  let position = $derived(computeBookPosition(detail));
  let heroMetaFacts = $derived(detail ? buildHeroMetaFacts(detail) : []);
  let heroGenres = $derived(detail ? parseGenres(detail.summary.genre) : []);
  let heroStatus = $derived(detail ? computeHeroStatus(detail) : null);
  let primaryLabel = $derived(detail ? primaryBookActionLabel(detail) : null);
  let bookSeriesName = $derived(
    detail?.summary.series || detail?.series_links?.[0]?.series_name || ''
  );
  let titleParts = $derived(
    detail
      ? splitDisplayTitle(detail.summary.title, detail.summary.subtitle, bookSeriesName)
      : { main: '', sub: '' }
  );

  let offlineInfo = $derived(offline.savedBooks[slug] || null);
  let offlineDownload = $derived(offline.activeDownloads[slug] || null);
  let offlineNeedsUpdate = $derived(detail ? offline.needsUpdate(detail.summary) : false);
  let offlineDownloadPct = $derived(
    offlineDownload && offlineDownload.totalChapters > 0
      ? Math.round((offlineDownload.completedChapters / offlineDownload.totalChapters) * 100)
      : 0
  );

  let heroCoverSrc = $derived(
    (offlineInfo && offlineCoverUrl) ||
      (!offline.isOffline && detail?.summary.cover_path && !coverFailed
        ? bookCoverUrl(slug, detail.summary.updated_at, detail.summary.cover_path)
        : null)
  );

  let editableCollections = $derived(allCollections.filter((c) => c.can_edit));
  let bookCollectionSlugs = $derived(new Set((detail?.collections || []).map((c) => c.slug)));
  let narratorYearLine = $derived.by(() => {
    if (!detail) return '';
    const parts: string[] = [];
    if (detail.summary.narrator) parts.push(`Narrated by ${detail.summary.narrator}`);
    if (detail.summary.year) parts.push(String(detail.summary.year));
    return parts.join(' · ');
  });

  let hasAboutBlock = $derived(
    Boolean(
      detail &&
        (detail.config.description?.trim() ||
          (detail.collections || []).length > 0 ||
          (detail.summary.tags || []).length > 0)
    )
  );

  let sheetEntryLabel = $derived(isAdmin ? 'Manage book' : 'More');
  let sheetAttentionCount = $derived(isAdmin && !offline.isOffline ? pendingMatches.length : 0);

  let activeBookJob = $derived.by(() => {
    let queued: JobRow | null = null;
    for (const j of jobs) {
      if (j.book_slug !== slug) continue;
      if (
        j.kind !== 'render' &&
        j.kind !== 'align' &&
        j.kind !== 'extract' &&
        j.kind !== 'prep_ai' &&
        j.kind !== 'scan'
      ) {
        continue;
      }
      if (j.status === 'running') return j;
      if (j.status === 'queued' && !queued) queued = j;
    }
    return queued;
  });

  let activeJobPct = $derived(
    activeBookJob ? Math.max(0, Math.min(100, Math.round(activeBookJob.progress_pct || 0))) : 0
  );
  let activeJobIndeterminate = $derived(
    Boolean(activeBookJob && (activeBookJob.status === 'queued' || activeJobPct <= 0))
  );
  let activeJobLabel = $derived(
    activeBookJob ? activeBookJob.progress_msg || jobKindLabel(activeBookJob.kind, true) : ''
  );

  let showQuickSync = $derived(
    Boolean(isAdmin && !offline.isOffline && !activeBookJob && flags.isReadyToSync)
  );
  let showQuickAddAudio = $derived(
    Boolean(
      isAdmin &&
        !offline.isOffline &&
        !activeBookJob &&
        onOpenAudio &&
        flags.hasEPUB &&
        !flags.isImported &&
        !flags.isLegacy &&
        (detail?.summary.rendered_chapters || 0) === 0
    )
  );
  let showQuickPairEbook = $derived(
    Boolean(
      isAdmin &&
        !offline.isOffline &&
        !activeBookJob &&
        onOpenAudio &&
        flags.isAudioOnly
    )
  );
  let primaryMatch = $derived(
    isAdmin && !offline.isOffline && !activeBookJob && pendingMatches.length > 0
      ? pendingMatches[0]
      : null
  );
  let primaryMatchCounterpart = $derived.by(() => {
    if (!primaryMatch) return null;
    const isEpubSide = primaryMatch.epub_slug === slug;
    const book = isEpubSide ? primaryMatch.audio_book : primaryMatch.epub_book;
    const counterpartSlug = isEpubSide ? primaryMatch.audio_slug : primaryMatch.epub_slug;
    const title = book
      ? displayBookTitle(book.title, book.subtitle, book.series)
      : counterpartSlug;
    const meta = [
      book?.author || '',
      isEpubSide && book?.narrator ? `Narrated by ${book.narrator}` : '',
      isEpubSide && book?.total_duration_ms ? fmtDuration(book.total_duration_ms) : '',
    ]
      .filter(Boolean)
      .join(' · ');
    return {
      isEpubSide,
      slug: counterpartSlug,
      heading: isEpubSide ? 'Matching audiobook in library' : 'Matching ebook in library',
      title,
      meta,
      scorePct: Math.round(primaryMatch.score * 100),
    };
  });

  $effect(() => {
    onSheetMetaChange?.({ sheetOpen, pendingMatches: sheetAttentionCount, ready: Boolean(detail) });
  });

  // Back-button dismissal for sheet (ConfirmDialog manages its own Back layer with busy lock).
  $effect(() => {
    if (!sheetOpen) return;
    return pushBackLayer(() => (sheetOpen = false));
  });

  // Clear local offline file set and cover blob if the saved copy disappears (BookDetail.svelte:940–947).
  $effect(() => {
    if (!offlineInfo) {
      untrack(() => {
        if (localAudioFiles.size > 0) localAudioFiles = new Set();
        revokeOfflineCover();
      });
    }
  });

  function revokeOfflineCover() {
    if (offlineCoverUrl) {
      URL.revokeObjectURL(offlineCoverUrl);
      offlineCoverUrl = null;
    }
  }

  function setOfflineCover(blob: Blob | null) {
    revokeOfflineCover();
    if (!destroyed && blob) {
      offlineCoverUrl = URL.createObjectURL(blob);
    }
  }

  function handleHeroCoverError() {
    if (offlineCoverUrl) {
      revokeOfflineCover();
      if (offline.isOffline) coverFailed = true;
    } else {
      coverFailed = true;
    }
  }

  let copied = $state(false);
  let copiedTimer: ReturnType<typeof setTimeout> | null = null;
  const nativeShare = preferNativeShare();
  const shareLabel = shareActionLabel(nativeShare);
  const shareIcon = shareActionIcon(nativeShare);

  function clearCopiedTimer() {
    if (copiedTimer) {
      clearTimeout(copiedTimer);
      copiedTimer = null;
    }
  }

  async function handleShareBook() {
    if (!detail) return;
    const payload = buildBookSharePayload({
      slug,
      title: titleParts.main || detail.summary.title,
      author: detail.summary.author,
    });
    const res = await shareLink(payload, { preferNative: nativeShare });
    if (destroyed) return;
    if (res.outcome === 'copied') {
      copied = true;
      clearCopiedTimer();
      copiedTimer = setTimeout(() => {
        copiedTimer = null;
        copied = false;
      }, 2000);
      onNotify('Link copied');
    } else if (res.outcome === 'error') {
      onNotify(res.error || 'Could not copy link', true);
    }
  }

  onDestroy(() => {
    destroyed = true;
    clearCopiedTimer();
    reloadSeq++;
    revokeOfflineCover();
    onSheetMetaChange?.({ sheetOpen: false, pendingMatches: 0, ready: false });
  });

  /**
   * Exact legacy loading semantics (BookDetail.svelte:505–585):
   * offline record first, sync-queue flush, api.getBook, network-error fallback,
   * offlineMissing state, stale-response guards, Kobo lookup, and pending matches.
   */
  export async function reload(_resetDraftState = false) {
    const reqSlug = slug;
    const seq = ++reloadSeq;
    await offline.init();
    if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;

    const localRec = await offline.getBookRecord(reqSlug);
    if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;

    localAudioFiles = new Set(Object.keys(localRec?.audio_files || {}));
    if (localRec?.has_cover) {
      if (!offlineCoverUrl) {
        const cblob = await offline.getCoverBlob(reqSlug);
        if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
        if (cblob && !offlineCoverUrl) {
          setOfflineCover(cblob);
        }
      }
    } else if (offlineCoverUrl) {
      revokeOfflineCover();
    }

    if (!offline.isOffline) {
      try {
        await offline.flushSyncQueue({ slug: reqSlug }).catch(() => {});
        if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
        const sameBook = detail?.summary.slug === reqSlug;
        if (!sameBook) {
          onKobo = false;
        }
        const d = await api.getBook(reqSlug);
        if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
        offline.setServerReachable(true);
        offlineMissing = false;
        detail = d;
        coverFailed = false;
        void signalContentReady(reqSlug);
        getBookKobo(reqSlug)
          .then((res) => {
            if (!destroyed && slug === reqSlug) onKobo = !!res.on_kobo;
          })
          .catch(() => {});
        if (isAdmin && !offline.isOffline) {
          api
            .listMatches(reqSlug)
            .then((res) => {
              if (!destroyed && slug === reqSlug) pendingMatches = res.matches || [];
            })
            .catch(() => {});
        } else {
          pendingMatches = [];
        }
        return;
      } catch (e: any) {
        if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
        if (!isNetworkError(e)) {
          onNotify(e.message || 'Failed to load book', true);
          return;
        }
        offline.setServerReachable(false);
      }
    }

    if (localRec) {
      offlineMissing = false;
      detail = localRec.detail;
      coverFailed = false;
      void signalContentReady(reqSlug);
    } else {
      offlineMissing = true;
      detail = null;
      sheetOpen = false;
      confirmRemoveOpen = false;
      confirmUnreadOpen = false;
      void signalContentReady(reqSlug);
    }
  }

  export function openSheet() {
    if (detail) sheetOpen = true;
  }

  $effect(() => {
    void slug;
    untrack(() => {
      detail = null;
      offlineMissing = false;
      descExpanded = false;
      descOverflows = false;
      sheetOpen = false;
      confirmRemoveOpen = false;
      confirmUnreadOpen = false;
      pendingMatches = [];
      syncingAudiobook = false;
      matchBusy = '';
      dismissMatchTarget = null;
      dismissMatchConfirmOpen = false;
      coverFailed = false;
      copied = false;
      clearCopiedTimer();
      readySignaledForSlug = '';
      revokeOfflineCover();
      reload();
    });
  });

  async function toggleKobo() {
    if (koboBusy) return;
    const reqSlug = slug;
    koboBusy = true;
    const next = !onKobo;
    try {
      const res = await setBookKobo(reqSlug, next);
      if (destroyed || slug !== reqSlug) return;
      onKobo = !!res.on_kobo;
      onNotify(onKobo ? 'Added to your Kobo sync shelf' : 'Removed from your Kobo sync shelf');
    } catch (e: any) {
      if (!destroyed && slug === reqSlug) {
        onNotify(e?.message || 'Failed to update Kobo shelf', true);
      }
    } finally {
      koboBusy = false;
    }
  }

  async function saveOffline(forceRefresh = false) {
    const reqSlug = slug;
    try {
      const rec = await offline.saveBookOffline(reqSlug, { forceRefresh });
      if (destroyed || slug !== reqSlug) return;
      if (rec) {
        localAudioFiles = new Set(Object.keys(rec.audio_files || {}));
        if (rec.has_cover && (!offlineCoverUrl || forceRefresh)) {
          const cblob = await offline.getCoverBlob(reqSlug);
          if (!destroyed && slug === reqSlug && cblob) {
            setOfflineCover(cblob);
          }
        }
        onNotify(`Saved offline (${fmtBytes(rec.total_bytes)})`);
      } else {
        onNotify('Offline download cancelled');
      }
    } catch (e: any) {
      onNotify(e.message || 'Offline save failed', true);
    }
  }

  async function confirmRemoveOffline() {
    if (removingOffline) return;
    const reqSlug = slug;
    removingOffline = true;
    try {
      await offline.removeBookOffline(reqSlug);
      if (destroyed || slug !== reqSlug) return;
      localAudioFiles = new Set();
      revokeOfflineCover();
      onNotify('Removed offline copy from this device');
    } catch (e: any) {
      if (!destroyed && slug === reqSlug) {
        onNotify(e?.message || 'Could not remove offline copy', true);
      }
    } finally {
      removingOffline = false;
    }
  }

  async function markBookFinished() {
    const reqDetail = detail;
    if (!reqDetail || markingFinished) return;
    const reqSlug = slug;
    markingFinished = true;
    try {
      const { progress, offlineQueued } = await offline.markFinished(reqSlug, reqDetail);
      onProgressChanged?.();
      if (destroyed || slug !== reqSlug || !detail) return;
      const lastCh = detail.chapters[detail.chapters.length - 1];
      detail = {
        ...detail,
        summary: {
          ...detail.summary,
          progress: {
            chapter_file: progress.chapter_file,
            chapter_index: lastCh ? lastCh.index : detail.chapters.length,
            chapter_title: lastCh ? lastCh.title : '',
            sentence_id: progress.sentence_id || '',
            position_ms: progress.position_ms,
            percent: 100,
            finished_at: progress.finished_at,
            updated_at: progress.updated_at,
          },
        },
        progress,
      };
      onNotify(offlineQueued ? 'Marked as finished (will sync when online)' : 'Marked as finished');
    } catch (e: any) {
      if (!destroyed && slug === reqSlug) {
        onNotify(e?.message || 'Could not mark book as finished', true);
      }
    } finally {
      markingFinished = false;
    }
  }

  async function confirmResetProgress() {
    if (!detail || !detail.progress || resettingProgress) return;
    const reqSlug = slug;
    resettingProgress = true;
    try {
      const { offlineQueued } = await offline.clearProgress(reqSlug);
      onProgressChanged?.();
      if (destroyed || slug !== reqSlug || !detail) return;
      detail = {
        ...detail,
        summary: { ...detail.summary, progress: null },
        progress: null,
      };
      onNotify(offlineQueued ? 'Marked as unread (will sync when online)' : 'Marked as unread');
    } catch (e: any) {
      if (!destroyed && slug === reqSlug) {
        onNotify(e?.message || 'Could not reset reading progress', true);
      }
    } finally {
      resettingProgress = false;
    }
  }

  async function toggleCollectionMembership(colSlug: string) {
    if (colBusySlug || !detail) return;
    const reqSlug = slug;
    colBusySlug = colSlug;
    const inCol = bookCollectionSlugs.has(colSlug);
    try {
      if (inCol) {
        await api.removeCollectionItems(colSlug, { books: [reqSlug] });
      } else {
        await api.addCollectionItems(colSlug, { books: [reqSlug] });
      }
      if (destroyed || slug !== reqSlug) return;
      await reload(false);
      onOrganizationChanged?.();
    } catch (e: any) {
      if (!destroyed && slug === reqSlug) {
        onNotify(e?.message || 'Could not update collection', true);
      }
    } finally {
      colBusySlug = '';
    }
  }

  async function startQuickSync() {
    if (!detail || syncingAudiobook || activeBookJob) return;
    const targetSlug = slug;
    syncingAudiobook = true;
    try {
      const job = await api.alignBook(targetSlug, {
        narrator: (detail.summary.narrator || '').trim() || undefined,
      });
      if (destroyed || slug !== targetSlug) return;
      onJobCreated?.(job);
      onNotify('Syncing audiobook in the background.');
    } catch (e: unknown) {
      if (!destroyed && slug === targetSlug) {
        onNotify(
          e instanceof Error && e.message ? e.message : 'Could not start audiobook sync.',
          true
        );
      }
    } finally {
      if (!destroyed && slug === targetSlug) syncingAudiobook = false;
    }
  }

  async function acceptPrimaryMatch(m: MatchSuggestionRow) {
    if (matchBusy) return;
    const targetSlug = slug;
    matchBusy = 'accept';
    try {
      const res = await api.acceptMatch(m.id, { sync: true });
      if (destroyed || slug !== targetSlug) return;
      pendingMatches = pendingMatches.filter(
        (x) => x.id !== m.id && x.epub_slug !== m.epub_slug && x.audio_slug !== m.audio_slug
      );
      if (res.job) onJobCreated?.(res.job);
      onOrganizationChanged?.();
      if (res.sync_error) {
        onNotify(`Linked, but sync could not start: ${res.sync_error}`, true);
      } else if (res.job) {
        onNotify('Linked and syncing audiobook in the background.');
      } else {
        onNotify('Linked. Ready to sync.');
      }
      if (res.epub_slug && res.epub_slug !== targetSlug) {
        onOpenBook?.(res.epub_slug);
        return;
      }
      if (res.book) {
        detail = res.book;
      } else {
        await reload(false);
      }
      await tick();
      if (!destroyed && focusIsLost()) {
        document.querySelector<HTMLElement>('.book-title')?.focus({ preventScroll: true });
      }
    } catch (e: unknown) {
      if (!destroyed && slug === targetSlug) {
        onNotify(e instanceof Error && e.message ? e.message : 'Could not link match.', true);
      }
    } finally {
      if (!destroyed && slug === targetSlug) matchBusy = '';
    }
  }

  function requestDismissPrimaryMatch(m: MatchSuggestionRow) {
    if (matchBusy) return;
    dismissMatchTarget = m;
    dismissMatchConfirmOpen = true;
  }

  async function confirmDismissPrimaryMatch() {
    const m = dismissMatchTarget;
    if (!m) return;
    const targetSlug = slug;
    matchBusy = 'dismiss';
    try {
      await api.dismissMatch(m.id);
      if (destroyed || slug !== targetSlug) return;
      pendingMatches = pendingMatches.filter((x) => x.id !== m.id);
      onOrganizationChanged?.();
      onNotify('Match dismissed.');
    } catch (e: unknown) {
      if (!destroyed && slug === targetSlug) {
        onNotify(e instanceof Error && e.message ? e.message : 'Could not dismiss match.', true);
      }
      throw e;
    } finally {
      if (!destroyed && slug === targetSlug) {
        matchBusy = '';
        dismissMatchTarget = null;
      }
    }
  }

  function handleNavLink(e: MouseEvent, fn?: () => void) {
    if (!fn || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    e.preventDefault();
    fn();
  }
</script>

{#if offlineMissing}
  <section class="book-state-page" aria-label="Book unavailable offline">
    <span class="book-state-icon" aria-hidden="true">
      <Icon name="wifi-off" size="lg" />
    </span>
    <h1 class="book-state-title" tabindex="-1">Not saved on this device</h1>
    <p class="book-state-copy">
      You are offline and this book hasn’t been saved on this device yet.
    </p>
    <Button variant="secondary" icon="arrow-left" onclick={onBack}>Back to library</Button>
  </section>
{:else if !detail}
  <div class="book-layout" aria-busy="true" aria-label="Loading book">
    <div class="book-dossier">
      <div class="book-hero-top">
        <div class="book-cover-slot">
          <Skeleton variant="cover" />
        </div>
        <div class="book-hero-skeleton">
          <Skeleton variant="line" width="full" size="md" />
          <Skeleton variant="line" width="title" size="md" />
          <Skeleton variant="line" width="short" size="sm" />
        </div>
      </div>
    </div>
    <div class="book-chapters-col">
      <div class="book-chapters-skeleton">
        {#each [1, 2, 3, 4, 5, 6] as idx (idx)}
          <div class="book-chapter-sk-row" aria-hidden="true">
            <Skeleton variant="line" width="full" size="md" />
          </div>
        {/each}
      </div>
    </div>
  </div>
{:else}
  <div class="book-layout">
    <aside class="book-dossier" aria-label="Book overview">
      <div class="book-hero-top">
        <div class="book-cover-slot">
          <Cover
            src={heroCoverSrc}
            title={titleParts.main}
            author={detail.summary.author}
            size="hero"
            loading="eager"
            onerror={handleHeroCoverError}
          />
        </div>

        <div class="book-hero-info">
          <h1 class="book-title" tabindex="-1">{titleParts.main}</h1>
          {#if titleParts.sub}
            <p class="book-subtitle">{titleParts.sub}</p>
          {/if}

          <p class="book-author">
            {#if (detail.authors || []).length > 0 && onOpenAuthor && !offline.isOffline}
              {#each detail.authors || [] as a, i (a.author_slug + ':' + i)}
                {#if i > 0}, {/if}
                <a
                  href={`#/authors/${encodeURIComponent(a.author_slug)}`}
                  class="inline-link inline-link-hit"
                  onclick={(e) => handleNavLink(e, () => onOpenAuthor?.(a.author_slug))}
                >
                  {a.author_name}
                </a>
              {/each}
            {:else}
              {detail.summary.author || 'Unknown author'}
            {/if}
          </p>

          {#if narratorYearLine}
            <p class="book-meta-line">{narratorYearLine}</p>
          {/if}

          {#if heroMetaFacts.length > 0 || heroGenres.length > 0}
            <p class="book-meta-line">
              {#if heroMetaFacts.length > 0}{heroMetaFacts.join(' · ')}{/if}{#if heroMetaFacts.length > 0 && heroGenres.length > 0}{' · '}{/if}{#each heroGenres as g, i (g.toLowerCase())}{#if i > 0}, {/if}{#if onOpenGenre}<a
                    href={`#/?genre=${encodeURIComponent(g)}`}
                    class="inline-link inline-link-hit"
                    onclick={(e) => handleNavLink(e, () => onOpenGenre?.(g))}
                  >{g}</a>{:else}<span>{g}</span>{/if}{/each}
            </p>
          {/if}

          {#if (detail.series_links || []).length > 0}
            <p class="book-series-line">
              {#each detail.series_links || [] as sl, i (sl.series_slug)}
                {#if i > 0} · {/if}
                {@const seqText =
                  sl.sequence > 0
                    ? ` #${fmtSeq(sl.sequence)}`
                    : sl.sequence_label
                      ? ` ${sl.sequence_label}`
                      : ''}
                {#if onOpenSeries && !offline.isOffline}
                  <a
                    href={`#/series/${encodeURIComponent(sl.series_slug)}`}
                    class="inline-link inline-link-hit"
                    onclick={(e) => handleNavLink(e, () => onOpenSeries?.(sl.series_slug))}
                  >
                    {sl.series_name}{seqText}
                  </a>
                {:else}
                  <span>{sl.series_name}{seqText}</span>
                {/if}
              {/each}
            </p>
          {:else if detail.summary.series}
            {@const seqText = detail.summary.series_index
              ? ` #${fmtSeq(detail.summary.series_index)}`
              : ''}
            <p class="book-series-line">
              {#if detail.summary.series_slug && onOpenSeries && !offline.isOffline}
                <a
                  href={`#/series/${encodeURIComponent(detail.summary.series_slug)}`}
                  class="inline-link inline-link-hit"
                  onclick={(e) => handleNavLink(e, () => onOpenSeries?.(detail!.summary.series_slug!))}
                >
                  {detail.summary.series}{seqText}
                </a>
              {:else}
                <span>{detail.summary.series}{seqText}</span>
              {/if}
            </p>
          {/if}

          {#if heroStatus}
            <div class="book-hero-status">
              <StatusLine icon={heroStatus.icon} text={heroStatus.text} />
            </div>
          {/if}
        </div>
      </div>

      {#if position && (position.percent !== null || position.heroSummary || position.heroClock)}
        <div class="book-position" aria-label="Reading position">
          {#if position.percent !== null}
            <ProgressBar
              value={position.percent}
              label={`Narrator progress: ${position.percent}%`}
            />
          {/if}
          {#if position.heroSummary || position.heroClock}
            <div class="book-position-row">
              {#if position.heroSummary}
                <span class="book-position-summary">{position.heroSummary}</span>
              {/if}
              {#if position.heroClock}
                <span class="book-position-clock">{position.heroClock}</span>
              {/if}
            </div>
          {/if}
        </div>
      {/if}

      {#if primaryLabel}
        <div class="book-primary-action">
          <Button
            variant="primary"
            icon={primaryLabel === 'Start reading' ? 'library' : 'play'}
            fullWidth
            onclick={() => onOpenListen(slug, '')}
          >
            {primaryLabel}
          </Button>
        </div>
      {/if}

      {#if !flags.isLegacy}
        <div class="book-secondary-area">
          {#if offline.supported && offlineDownload}
            <div class="book-saving-row" role="status">
              <div class="book-saving-top">
                <span class="book-saving-label">
                  Saving {offlineDownloadPct}% · {fmtBytes(offlineDownload.bytesDownloaded)}
                </span>
                <Button variant="ghost" onclick={() => offline.cancelDownload(slug)}>Cancel</Button>
              </div>
              <div class="book-saving-track" aria-hidden="true">
                <span class="book-saving-fill" style={`width: ${offlineDownloadPct}%`}></span>
              </div>
              {#if offlineDownload.currentLabel}
                <span class="book-saving-sub">{offlineDownload.currentLabel}</span>
              {/if}
            </div>
          {/if}

          <div class="book-secondary-row">
            {#if showQuickSync}
              <Button
                variant="secondary"
                icon="refresh"
                busy={syncingAudiobook}
                onclick={() => void startQuickSync()}
              >
                {syncingAudiobook ? 'Starting…' : 'Sync audiobook'}
              </Button>
            {:else if showQuickAddAudio && onOpenAudio}
              <Button
                variant="secondary"
                icon="headphones"
                onclick={() => onOpenAudio(slug)}
              >
                Add audio
              </Button>
            {:else if showQuickPairEbook && onOpenAudio}
              <Button
                variant="secondary"
                icon="library"
                onclick={() => onOpenAudio(slug)}
              >
                Pair with ebook
              </Button>
            {/if}

            {#if flags.hasEPUB && detail.summary.rendered_chapters > 0 && onOpenPlayer}
              <Button
                variant="secondary"
                icon="headphones"
                title="Open audio player without text"
                onclick={() => onOpenPlayer(slug, '')}
              >
                Listen only
              </Button>
            {/if}

            {#if offline.supported && !offlineDownload}
              {#if !offlineInfo}
                <Button
                  variant="secondary"
                  icon="download"
                  disabled={offline.isOffline}
                  title={offline.isOffline
                    ? 'Reconnect to save this book offline'
                    : flags.isAudioOnly
                      ? 'Keep the audiobook on this device'
                      : 'Keep the text and audio on this device'}
                  onclick={() => void saveOffline(false)}
                >
                  Save offline
                </Button>
              {:else if offlineInfo.status === 'partial'}
                <Button
                  variant="secondary"
                  icon="download"
                  disabled={offline.isOffline}
                  onclick={() => void saveOffline(false)}
                >
                  Finish saving
                </Button>
              {:else if offlineNeedsUpdate}
                <Button
                  variant="secondary"
                  icon="refresh"
                  disabled={offline.isOffline}
                  onclick={() => void saveOffline(false)}
                >
                  Update
                </Button>
              {:else}
                <span class="book-saved-status">
                  <StatusLine
                    icon="check"
                    text={`Saved offline · ${fmtBytes(offlineInfo.total_bytes)}`}
                  />
                </span>
              {/if}
            {/if}

            {#if !flags.isFinished}
              <Button
                variant="ghost"
                icon="check"
                disabled={markingFinished || resettingProgress}
                onclick={() => void markBookFinished()}
              >
                {markingFinished ? 'Saving…' : 'Mark finished'}
              </Button>
            {:else}
              <Button
                variant="ghost"
                disabled={resettingProgress || markingFinished}
                onclick={() => (confirmUnreadOpen = true)}
              >
                {resettingProgress ? 'Resetting…' : 'Mark unread'}
              </Button>
            {/if}

            <Button
              variant="ghost"
              icon={copied ? 'check' : shareIcon}
              onclick={() => void handleShareBook()}
            >
              {copied ? 'Copied' : shareLabel}
            </Button>
          </div>

          {#if activeBookJob}
            <div class="book-job-status" role="status" aria-live="polite">
              <div class="book-job-head">
                <span class="book-job-msg">{activeJobLabel}</span>
                {#if !activeJobIndeterminate}
                  <span class="book-job-pct">{activeJobPct}%</span>
                {/if}
              </div>
              <ProgressBar
                tone="neutral"
                value={activeJobPct}
                indeterminate={activeJobIndeterminate}
                label={activeJobLabel || 'Background job progress'}
              />
            </div>
          {/if}

          {#if primaryMatch && primaryMatchCounterpart}
            <section class="book-match-prompt" aria-label={primaryMatchCounterpart.heading}>
              <div class="book-match-head">
                <span class="book-match-label">{primaryMatchCounterpart.heading}</span>
                <span class="book-match-score">{primaryMatchCounterpart.scorePct}%</span>
              </div>
              <p class="book-match-title">
                {#if onOpenBook}
                  <a
                    href={`#/books/${encodeURIComponent(primaryMatchCounterpart.slug)}`}
                    class="inline-link inline-link-hit"
                    onclick={(e) =>
                      handleNavLink(e, () => onOpenBook?.(primaryMatchCounterpart!.slug))}
                  >
                    {primaryMatchCounterpart.title}
                  </a>
                {:else}
                  {primaryMatchCounterpart.title}
                {/if}
              </p>
              {#if primaryMatchCounterpart.meta}
                <p class="book-match-meta">{primaryMatchCounterpart.meta}</p>
              {/if}
              <div class="book-match-actions">
                <Button
                  variant="secondary"
                  icon="refresh"
                  busy={matchBusy === 'accept'}
                  disabled={matchBusy === 'dismiss'}
                  onclick={() => void acceptPrimaryMatch(primaryMatch!)}
                >
                  {matchBusy === 'accept' ? 'Linking…' : 'Link & sync'}
                </Button>
                <Button
                  variant="ghost"
                  busy={matchBusy === 'dismiss'}
                  disabled={matchBusy === 'accept'}
                  onclick={() => requestDismissPrimaryMatch(primaryMatch!)}
                >
                  Dismiss
                </Button>
                {#if pendingMatches.length > 1}
                  <Button
                    variant="ghost"
                    disabled={Boolean(matchBusy)}
                    onclick={() => onOpenBookSettings(slug)}
                  >
                    All {pendingMatches.length} matches
                  </Button>
                {/if}
              </div>
            </section>
          {/if}

          {#if offline.supported && !offlineDownload && !offlineInfo && offline.isOffline}
            <p class="book-offline-reason">Reconnect to save this book offline.</p>
          {:else if offline.supported && !offlineDownload && offlineInfo?.status === 'partial'}
            <p class="book-offline-reason">
              Partly saved ({offlineInfo.expected_chapters > 0
                ? `${offlineInfo.downloaded_chapters}/${offlineInfo.expected_chapters} ch`
                : 'EPUB text'} · {fmtBytes(offlineInfo.total_bytes)}).
            </p>
          {:else if offline.supported && !offlineDownload && offlineInfo && offlineNeedsUpdate}
            <p class="book-offline-reason">
              Update available ({fmtBytes(offlineInfo.total_bytes)} on this device).
            </p>
          {/if}
        </div>
      {/if}

      <!-- Desktop-only Manage book / More entry on its own quiet row -->
      <div class="book-manage-desktop">
        <button
          type="button"
          class="book-manage-btn"
          aria-haspopup="dialog"
          aria-expanded={sheetOpen}
          onclick={() => (sheetOpen = true)}
        >
          <span class="book-manage-icon">
            <Icon name={isAdmin ? 'sliders' : 'more'} size="md" />
            {#if sheetAttentionCount > 0}
              <span class="book-attention-dot" aria-hidden="true"></span>
            {/if}
          </span>
          <span>{sheetEntryLabel}</span>
          {#if sheetAttentionCount > 0}
            <span class="book-manage-meta">
              · {sheetAttentionCount} suggested {sheetAttentionCount === 1 ? 'match' : 'matches'}
            </span>
          {/if}
        </button>
      </div>

      {#if hasAboutBlock}
        <section class="book-about" aria-label="About this book">
          {#if detail.config.description?.trim()}
            {@const descText = detail.config.description.trim()}
            <p
              class={['book-desc', { 'book-desc-clamped': !descExpanded }]}
              use:measureClamp={{
                text: descText,
                expanded: descExpanded,
                onChange: (overflows) => (descOverflows = overflows),
              }}
            >
              {descText}
            </p>
            {#if descOverflows || descExpanded}
              <button
                type="button"
                class="book-desc-toggle"
                aria-expanded={descExpanded}
                onclick={() => (descExpanded = !descExpanded)}
              >
                {descExpanded ? 'Show less' : 'Read more'}
              </button>
            {/if}
          {/if}

          {#if (detail.collections || []).length > 0}
            <p class="book-about-meta">
              <span class="book-about-label">Collections:</span>
              {#each detail.collections || [] as col, i (col.slug)}
                {#if i > 0}, {/if}
                {#if onOpenCollection && !offline.isOffline}
                  <a
                    href={`#/collections/${encodeURIComponent(col.slug)}`}
                    class="inline-link inline-link-hit"
                    onclick={(e) => handleNavLink(e, () => onOpenCollection?.(col.slug))}
                  >
                    {col.name}
                  </a>
                {:else}
                  <span>{col.name}</span>
                {/if}
              {/each}
            </p>
          {/if}

          {#if (detail.summary.tags || []).length > 0}
            <p class="book-about-meta">
              <span class="book-about-label">Tags:</span>
              {(detail.summary.tags || []).join(', ')}
            </p>
          {/if}
        </section>
      {/if}

      {#if detail.series_nav && !offline.isOffline}
        {@const nav = detail.series_nav}
        <nav class="series-nav" aria-label="Series navigation">
          <div class="snav-head">
            {#if onOpenSeries}
              <a
                href={`#/series/${encodeURIComponent(nav.series_slug)}`}
                class="snav-series inline-link inline-link-hit"
                onclick={(e) => handleNavLink(e, () => onOpenSeries?.(nav.series_slug))}
              >
                {nav.series_name}
              </a>
            {:else}
              <span class="snav-series">{nav.series_name}</span>
            {/if}
            <span class="snav-pos">Book {nav.position} of {nav.total}</span>
          </div>

          <div class="snav-links">
            {#if nav.prev_book}
              {@const prev = nav.prev_book}
              <a
                href={`#/books/${encodeURIComponent(prev.slug)}`}
                class="snav-link"
                onclick={(e) => handleNavLink(e, () => onOpenBook?.(prev.slug))}
              >
                <span class="snav-dir">
                  <Icon name="arrow-left" size="sm" />
                  Previous
                </span>
                <span class="snav-title">
                  {displayBookTitle(prev.title, prev.subtitle, nav.series_name || prev.series)}
                </span>
              </a>
            {:else}
              <span class="snav-empty">First in series</span>
            {/if}

            {#if nav.next_book}
              {@const next = nav.next_book}
              <a
                href={`#/books/${encodeURIComponent(next.slug)}`}
                class="snav-link snav-link-next"
                onclick={(e) => handleNavLink(e, () => onOpenBook?.(next.slug))}
              >
                <span class="snav-dir">
                  Next
                  <Icon name="arrow-right" size="sm" />
                </span>
                <span class="snav-title">
                  {displayBookTitle(next.title, next.subtitle, nav.series_name || next.series)}
                </span>
              </a>
            {:else}
              <span class="snav-empty snav-empty-right">Latest in series</span>
            {/if}
          </div>
        </nav>
      {/if}
    </aside>

    <div class="book-chapters-col">
      <ChapterList
        {slug}
        {detail}
        {flags}
        {position}
        {isAdmin}
        isOffline={offline.isOffline}
        hasOfflineRecord={Boolean(offlineInfo)}
        savedAudioFiles={localAudioFiles}
        onOpenChapter={(file) => onOpenListen(slug, file)}
      />
    </div>
  </div>

  <BookSheet
    bind:open={sheetOpen}
    {detail}
    {flags}
    {isAdmin}
    isOffline={offline.isOffline}
    {voices}
    {onKobo}
    {koboBusy}
    {offlineInfo}
    {offlineNeedsUpdate}
    offlineDownloading={Boolean(offlineDownload)}
    {editableCollections}
    {bookCollectionSlugs}
    {colBusySlug}
    pendingMatchesCount={sheetAttentionCount}
    onToggleKobo={() => void toggleKobo()}
    onCheckOfflineUpdates={() => void saveOffline(false)}
    onRequestRemoveOffline={() => (confirmRemoveOpen = true)}
    onRequestMarkUnread={() => (confirmUnreadOpen = true)}
    onShare={() => void handleShareBook()}
    onToggleCollection={(colSlug) => void toggleCollectionMembership(colSlug)}
    onOpenBookSettings={() => onOpenBookSettings(slug)}
    onOpenAudio={onOpenAudio ? () => onOpenAudio(slug) : undefined}
    onOpenStudio={onOpenStudio ? () => onOpenStudio(slug) : undefined}
  />

  <ConfirmDialog
    bind:open={confirmRemoveOpen}
    title="Remove offline copy?"
    message="This removes the saved copy from this device. The book remains in your library."
    confirmLabel="Remove"
    tone="danger"
    busy={removingOffline}
    onconfirm={confirmRemoveOffline}
  />

  <ConfirmDialog
    bind:open={confirmUnreadOpen}
    title="Mark as unread?"
    message={`Reset your reading position in “${titleParts.main}” to the beginning? Highlights and bookmarks stay intact.`}
    confirmLabel="Mark unread"
    busy={resettingProgress}
    onconfirm={confirmResetProgress}
  />

  <ConfirmDialog
    bind:open={dismissMatchConfirmOpen}
    title="Dismiss suggested match?"
    message={dismissMatchTarget
      ? `“${dismissMatchTarget.epub_book?.title || dismissMatchTarget.epub_slug}” and “${dismissMatchTarget.audio_book?.title || dismissMatchTarget.audio_slug}” will not be suggested as a pair again. You can still link them manually later from Narration and audio.`
      : ''}
    confirmLabel="Dismiss match"
    cancelLabel="Keep"
    tone="danger"
    busy={matchBusy === 'dismiss'}
    onconfirm={confirmDismissPrimaryMatch}
    oncancel={() => {
      dismissMatchTarget = null;
    }}
  />
{/if}

<style>
  .book-state-page {
    padding: var(--space-10) 0;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    max-width: var(--prose-max);
  }

  .book-state-icon {
    color: var(--color-ink-tertiary);
    display: inline-flex;
  }

  .book-state-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .book-state-copy {
    margin: 0;
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .book-layout {
    display: flex;
    flex-direction: column;
    padding-top: var(--space-4);
    padding-bottom: var(--space-10);
  }

  .book-dossier {
    padding-bottom: var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .book-hero-top {
    display: flex;
    align-items: flex-start;
    gap: var(--space-4);
  }

  .book-cover-slot {
    width: var(--cover-hero-sm);
    flex-shrink: 0;
  }

  .book-hero-skeleton {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-top: var(--space-1);
  }

  .book-hero-info {
    flex: 1;
    min-width: 0;
  }

  .book-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
    text-wrap: balance;
    overflow-wrap: anywhere;
  }

  /* Subtitle Rule: 14px clamped to 3 lines on phones, 16px unclamped from 640px up. */
  .book-subtitle {
    margin: var(--space-1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-regular);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    display: -webkit-box;
    line-clamp: 3;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .book-author {
    margin: var(--space-2) 0 0;
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .book-meta-line {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .book-series-line {
    margin: var(--space-1) 0 0;
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .book-hero-status {
    margin-top: var(--space-2);
  }

  .inline-link {
    color: inherit;
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    transition: color var(--duration-press) var(--ease-out);
  }

  /* 44px touch hit area without shifting surrounding text layout. */
  .inline-link-hit {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    min-width: var(--tap-min);
    padding: var(--space-3) var(--space-1);
    margin: calc(var(--space-3) * -1) calc(var(--space-1) * -1);
    vertical-align: middle;
    touch-action: manipulation;
  }

  .inline-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  /* Position bar — amber marks narrator progress only. */
  .book-position {
    margin-top: var(--space-4);
  }

  .book-position-row {
    margin-top: var(--space-2);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .book-position-clock {
    font-family: var(--font-mono);
    color: var(--color-ink-tertiary);
    white-space: nowrap;
  }

  .book-primary-action {
    margin-top: var(--space-3);
  }

  .book-secondary-area {
    margin-top: var(--space-2);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .book-secondary-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .book-saved-status {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    padding-right: var(--space-2);
  }

  /* Offline download progress uses neutral ink — never amber. */
  .book-saving-row {
    padding: var(--space-2) 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .book-saving-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .book-saving-label {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .book-saving-track {
    width: 100%;
    height: var(--border-indicator);
    border-radius: var(--radius-sm);
    background: var(--color-line);
    overflow: hidden;
  }

  .book-saving-fill {
    display: block;
    height: 100%;
    background: var(--color-ink);
    transition: width var(--duration-ui) var(--ease-out);
  }

  .book-saving-sub,
  .book-offline-reason {
    margin: 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .book-job-status {
    margin-top: var(--space-2);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .book-job-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .book-job-msg {
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    min-width: 0;
    overflow-wrap: break-word;
  }

  .book-job-pct {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .book-match-prompt {
    margin-top: var(--space-2);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .book-match-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .book-match-label {
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .book-match-score {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .book-match-title {
    margin: 0;
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .book-match-meta {
    margin: 0;
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .book-match-actions {
    margin-top: var(--space-2);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .book-manage-desktop {
    display: none;
    margin-top: var(--space-3);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .book-manage-btn {
    --icon-cutout: var(--color-bg);
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: 0 var(--space-2);
    margin-left: calc(var(--space-2) * -1);
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    transition:
      color var(--duration-press) var(--ease-out),
      background var(--duration-press) var(--ease-out);
  }

  .book-manage-btn:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .book-manage-icon {
    position: relative;
    display: inline-flex;
  }

  .book-attention-dot {
    position: absolute;
    top: calc(var(--space-1) * -1);
    right: calc(var(--space-1) * -1);
    width: var(--space-2);
    height: var(--space-2);
    border-radius: var(--radius-lg);
    background: var(--color-ink);
    border: var(--border-indicator) solid var(--color-bg);
  }

  .book-manage-meta {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-weight: var(--weight-regular);
  }

  .book-about {
    margin-top: var(--space-4);
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .book-desc {
    margin: 0;
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .book-desc-clamped {
    display: -webkit-box;
    line-clamp: 3;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .book-desc-toggle {
    align-self: flex-start;
    min-height: var(--tap-min);
    padding: 0;
    margin: calc(var(--space-2) * -1) 0;
    border: 0;
    background: transparent;
    color: var(--color-ink);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    text-decoration: underline;
    text-decoration-color: var(--color-line-strong);
    text-underline-offset: var(--underline-offset);
    cursor: pointer;
    touch-action: manipulation;
  }

  .book-desc-toggle:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .book-about-meta {
    margin: 0;
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .book-about-label {
    color: var(--color-ink-tertiary);
    margin-right: var(--space-1);
  }

  /* Quiet Series navigation row */
  .series-nav {
    margin-top: var(--space-4);
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .snav-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .snav-series {
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    color: var(--color-ink);
  }

  .snav-pos {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }

  .snav-links {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--space-3);
  }

  .snav-link {
    display: flex;
    flex-direction: column;
    justify-content: center;
    gap: var(--space-1);
    min-height: var(--tap-min);
    padding: var(--space-1) 0;
    color: var(--color-ink);
    text-decoration: none;
    min-width: 0;
    touch-action: manipulation;
  }

  .snav-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .snav-link-next {
    text-align: right;
    align-items: flex-end;
  }

  .snav-dir {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .snav-title {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    max-width: 100%;
  }

  .snav-empty {
    display: flex;
    align-items: center;
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .snav-empty-right {
    justify-content: flex-end;
  }

  .book-chapters-col {
    padding-top: var(--space-4);
    min-width: 0;
  }

  .book-chapters-skeleton {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .book-chapter-sk-row {
    min-height: var(--tap-min);
    padding: 0 var(--space-3);
    display: flex;
    align-items: center;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  @media (min-width: 640px) {
    .book-chapter-sk-row {
      padding: 0 var(--space-4);
    }

    .book-subtitle {
      font-size: var(--text-base);
      display: block;
      -webkit-line-clamp: unset;
      line-clamp: unset;
      overflow: visible;
    }
  }

  @media (min-width: 960px) {
    /* Deliberate desktop editorial two-column split: sticky 320px left, 56px gutter, chapters right */
    .book-layout {
      display: grid;
      grid-template-columns: var(--sidebar-width) minmax(0, 1fr);
      column-gap: var(--space-14);
      align-items: start;
      padding-top: var(--space-8);
    }

    .book-dossier {
      position: sticky;
      top: calc(var(--topbar-height) + var(--space-6));
      padding-bottom: 0;
      border-bottom: 0;
    }

    .book-hero-top {
      flex-direction: column;
      gap: var(--space-5);
    }

    .book-cover-slot {
      width: var(--cover-hero-lg);
    }

    .book-title {
      font-size: var(--text-xl);
    }

    .book-manage-desktop {
      display: block;
    }

    .book-chapters-col {
      padding-top: 0;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .inline-link:hover,
    .book-desc-toggle:hover,
    .snav-link:hover .snav-title {
      color: var(--color-ink);
      text-decoration: underline;
      text-decoration-color: var(--color-ink);
      text-underline-offset: var(--underline-offset);
    }

    .book-manage-btn:hover {
      --icon-cutout: var(--color-surface-subtle);
      background: var(--color-surface-subtle);
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .book-saving-fill,
    .book-manage-btn,
    .inline-link {
      transition-duration: 0.01ms;
    }
  }
</style>
