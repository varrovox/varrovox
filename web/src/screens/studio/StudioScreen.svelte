<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    bookCoverUrl,
    isNetworkError,
    type BookDetail,
    type ChapterScriptView,
    type JobRow,
    type LexiconDoc,
    type LexiconEntry,
    type ProposalRow,
    type SayOverride,
    type ScanReport,
    type ServerMeta,
    type SharedLexiconRecommendation,
  } from '../../lib/api';
  import { createAudioPreviewPlayer } from '../../lib/audioPreview.svelte';
  import { pushBackLayer } from '../../lib/backStack';
  import { leaveGuard } from '../../lib/leaveGuard';
  import { offline } from '../../lib/offline.svelte';
  import { splitDisplayTitle } from '../../lib/shelf';
  import {
    computeManageAudioState,
    findActiveAudioJob,
    inferVoiceOption,
    voiceDisplayName,
  } from '../../lib/manageAudio';
  import {
    buildChapterScopeOptions,
    collectProposalScriptChapters,
    computeStudioTabCounts,
    countUnknownByFreq,
    countUrlUnknowns,
    defaultChapterScope,
    defaultSymbolsSubTab,
    defaultUnknownFreqMode,
    describeStudioRegenPrompt,
    detectBackmatterChapters,
    draftFromLexiconEntry,
    emptyPendingRegen,
    filterHeteronyms,
    filterNumericItems,
    filterRefsOrSymbols,
    filterUnknownWords,
    findActiveStudioJob,
    formatBulkProposalResult,
    hasScanReport,
    recordLexiconChangeForRegen,
    recordScriptChangeForRegen,
    removeLexiconEntryFromDoc,
    scopeScanReport,
    summarizeProposal,
    upsertLexiconEntry,
    type ChapterScope,
    type PronunciationFixDraft,
    type StudioPendingRegen,
    type StudioTab,
    type SymbolsSubTab,
    type UnknownFreqMode,
  } from '../../lib/studio';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Dialog,
    ProgressBar,
    Select,
    Tabs,
    focusIsLost,
    type TabItem,
  } from '../../lib/ui';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import PronunciationFixForm from './PronunciationFixForm.svelte';
  import StudioFixes from './StudioFixes.svelte';
  import StudioHeteronyms from './StudioHeteronyms.svelte';
  import StudioScanList, { type ScanListItem } from './StudioScanList.svelte';
  import StudioScript from './StudioScript.svelte';
  import StudioSuggestions from './StudioSuggestions.svelte';
  import StudioSymbols from './StudioSymbols.svelte';

  interface Props {
    slug: string;
    meta: ServerMeta | null;
    jobs?: readonly JobRow[];
    backLabel?: string;
    onBack: () => void;
    onOpenBook: (slug: string) => void;
    onOpenAudio?: (slug: string) => void;
    onBackToLibrary: () => void;
    onJobCreated?: (job: JobRow) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    meta,
    jobs = [],
    backLabel = 'Narration and audio',
    onBack,
    onOpenBook,
    onOpenAudio,
    onBackToLibrary,
    onJobCreated,
    onNotify,
  }: Props = $props();

  let detail = $state<BookDetail | null>(null);
  let scan = $state<ScanReport | null>(null);
  let lexicon = $state<LexiconDoc | null>(null);
  let proposals = $state<ProposalRow[]>([]);
  let recommendedLexicons = $state<SharedLexiconRecommendation[]>([]);
  let enablingLexicon = $state('');

  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);

  let tab = $state<StudioTab>('proposals');
  let tabInitialized = false;

  // Filter state kept per tab while on the same book.
  let chapterScope = $state<ChapterScope>('all');
  let chapterScopeInitialized = false;
  let unknownFreqMode = $state<UnknownFreqMode>('all');
  let freqModeInitialized = false;
  let showPhonemes = $state(false);
  let unknownQuery = $state('');
  let hideUrls = $state(false);
  let hetQuery = $state('');
  let numericQuery = $state('');
  let symbolsSubTab = $state<SymbolsSubTab>('refs');
  let symbolsSubInitialized = false;
  let symbolsQuery = $state('');

  // Script chapter state.
  let activeChapter = $state('');
  let scriptView = $state<ChapterScriptView | null>(null);
  let scriptFetching = $state(false);
  let proposalScripts = $state<Record<string, ChapterScriptView | null>>({});
  const proposalScriptRequested = new Set<string>();

  // Header job triggers & proof reel metadata.
  let scanSubmitting = $state(false);
  let prepSubmitting = $state(false);
  let proofCount = $state(0);

  // Pronunciation fix dialog state.
  let fixDialogOpen = $state(false);
  let fixInitialDraft = $state<PronunciationFixDraft>(
    draftFromLexiconEntry(undefined, '', '', 'b', 'book')
  );
  let fixEditingOriginalWord = $state<string | undefined>(undefined);
  let savingFix = $state(false);
  let fixSaveError = $state('');
  let fixBackTick = $state(0);

  let pendingJump = $state<{ chapterFile: string; segId: string | null } | null>(null);
  let jumpConfirmOpen = $state(false);

  // Post-fix audio regeneration prompt state (session-local for current book).
  let pendingRegen = $state<StudioPendingRegen>(emptyPendingRegen());
  let hasAnyFixSavedInSession = $state(false);
  let regenDismissed = $state(false);
  let startingRegen = $state(false);
  let regenAllConfirmOpen = $state(false);
  let scriptEditDirty = $state(false);

  let shellRef = $state<ManagePageShell | null>(null);
  let scriptCompRef = $state<StudioScript | null>(null);

  let destroyed = false;
  let reloadSeq = 0;
  let scriptLoadSeq = 0;
  let scriptInflight: { slug: string; file: string; done: Promise<void> } | null = null;
  const leaveGuardId = leaveGuard.createId('studio');

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, scriptEditDirty);
  });

  const preview = createAudioPreviewPlayer({
    defaultLoadError: 'Couldn’t make a preview.',
    defaultPlaybackError: 'Couldn’t make a preview.',
    defaultBlockedError: 'Couldn’t play the preview. Try again.',
  });

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    scriptLoadSeq++;
    preview.destroy();
    leaveGuard.unregister(leaveGuardId);
  });

  // Back button closes the fix dialog unless a save is in flight.
  $effect(() => {
    void fixBackTick;
    if (!fixDialogOpen) return;
    return pushBackLayer(() => {
      if (savingFix) {
        fixBackTick++;
        return;
      }
      fixDialogOpen = false;
    });
  });

  let bookSeriesName = $derived(
    detail?.summary.series || detail?.series_links?.[0]?.series_name || ''
  );
  let titleParts = $derived(
    detail
      ? splitDisplayTitle(detail.summary.title, detail.summary.subtitle, bookSeriesName)
      : { main: '', sub: '' }
  );
  let coverSrc = $derived(
    detail?.summary.cover_path
      ? bookCoverUrl(detail.summary.slug, detail.summary.updated_at, detail.summary.cover_path)
      : ''
  );
  let bookLang = $derived(detail?.config.lang || 'b');

  let llmEnabled = $derived(Boolean(meta?.llm_enabled));
  let activeScanJob = $derived(findActiveStudioJob(jobs, slug, 'scan'));
  let activePrepJob = $derived(findActiveStudioJob(jobs, slug, 'prep_ai'));
  let activeRenderJob = $derived(findActiveAudioJob(jobs, slug));
  let scanBusy = $derived(scanSubmitting || Boolean(activeScanJob));
  let prepBusy = $derived(prepSubmitting || Boolean(activePrepJob));

  let audioState = $derived(detail ? computeManageAudioState(detail) : null);
  let activeVoiceName = $derived.by(() => {
    const voiceId = (detail?.config.voice || detail?.summary.voice || '').trim();
    if (!voiceId) return '';
    const lang = (detail?.config.lang || detail?.summary.lang || 'b').trim() || 'b';
    return voiceDisplayName(inferVoiceOption(voiceId, meta?.voices || [], lang));
  });
  let regenPrompt = $derived(
    detail && audioState && !regenDismissed && !activeRenderJob
      ? describeStudioRegenPrompt(pendingRegen, {
          isImported: audioState.isImported,
          renderedChapters: audioState.renderedChapters,
          totalChapters: audioState.totalChapters,
          canGenerate: audioState.canGenerate,
          hasAnyFixSavedInSession,
          voiceName: activeVoiceName,
        })
      : null
  );

  let chapters = $derived(detail?.chapters || []);
  let backmatterCount = $derived(detectBackmatterChapters(chapters).size);
  let chapterScopeOptions = $derived(buildChapterScopeOptions(chapters));
  let scopedScan = $derived(scopeScanReport(scan, chapters, chapterScope));
  let isScanTab = $derived(
    tab === 'unknown' || tab === 'heteronyms' || tab === 'numeric' || tab === 'symbols'
  );

  let counts = $derived(computeStudioTabCounts(scopedScan, proposals, lexicon));
  let scanned = $derived(hasScanReport(scan));
  let lexiconCount = $derived(counts.fixes);
  let lexiconWords = $derived(
    new Set((lexicon?.entries || []).map((e) => e.word.toLowerCase()))
  );

  let tabItems = $derived<TabItem[]>([
    {
      id: 'proposals',
      label: 'Suggestions',
      count: counts.pendingProposals > 0 ? counts.pendingProposals : undefined,
    },
    {
      id: 'fixes',
      label: 'Fixes',
      count: counts.fixes > 0 ? counts.fixes : undefined,
    },
    {
      id: 'unknown',
      label: 'Unknown words',
      count: scanned ? counts.unknown : undefined,
    },
    {
      id: 'heteronyms',
      label: 'Heteronyms',
      count: scanned ? counts.heteronyms : undefined,
    },
    {
      id: 'numeric',
      label: 'Numbers',
      count: scanned ? counts.numeric : undefined,
    },
    {
      id: 'symbols',
      label: 'Symbols',
      count: scanned ? counts.symbols : undefined,
    },
    {
      id: 'script',
      label: 'Script',
      count: detail ? detail.chapters.length : undefined,
    },
  ]);

  let unknownFreqCounts = $derived(countUnknownByFreq(scopedScan?.unknown || []));
  let urlUnknownCount = $derived(countUrlUnknowns(scopedScan));
  let unknownScanItems = $derived<ScanListItem[]>(
    filterUnknownWords(scopedScan, unknownQuery, hideUrls, unknownFreqMode).map((u) => ({
      word: u.word,
      count: u.count,
      phonemesText: (u.phonemes || []).map((p) => `/${p}/`).join(' · '),
      exampleContext: u.occurrences[0]?.context || '',
    }))
  );
  let numericScanItems = $derived<ScanListItem[]>(
    filterNumericItems(scopedScan, numericQuery).map((n) => ({
      word: n.word,
      count: n.count,
      phonemesText: n.phonemes ? `/${n.phonemes}/` : '',
      exampleContext: n.occurrences[0]?.context || '',
    }))
  );
  let filteredHeteronyms = $derived(filterHeteronyms(scopedScan, hetQuery));
  let filteredSymbols = $derived(filterRefsOrSymbols(scopedScan, symbolsSubTab, symbolsQuery));

  let proofLoading = $derived(preview.isLoading('proof'));
  let proofPlaying = $derived(preview.isPlaying('proof'));
  let proofError = $derived(preview.errorFor('proof'));

  export async function reload(forceAttempt = false) {
    const reqSlug = slug;
    const seq = ++reloadSeq;
    const retryingFromError = Boolean(loadError && !detail);

    if (!forceAttempt && typeof navigator !== 'undefined' && navigator.onLine === false) {
      loading = false;
      return;
    }

    const sameBook = detail?.summary.slug === reqSlug;
    if (!sameBook || retryingFromError) {
      loading = true;
    }

    try {
      const [d, s, lx, pr, recs] = await Promise.all([
        api.getBook(reqSlug),
        api.getScan(reqSlug),
        api.getBookLexicon(reqSlug),
        api.listProposals(reqSlug),
        api.getRecommendedLexicons(reqSlug).catch(() => ({ recommendations: [] })),
      ]);
      if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
      offline.setServerReachable(true);
      detail = d;
      scan = s;
      lexicon = lx;
      proposals = pr.proposals || [];
      recommendedLexicons = recs.recommendations || [];
      loadError = '';
      notFound = false;

      if (!chapterScopeInitialized) {
        chapterScopeInitialized = true;
        chapterScope = defaultChapterScope(d.chapters);
      } else if (
        chapterScope !== 'all' &&
        chapterScope !== 'main' &&
        !d.chapters.some((c) => c.file === chapterScope)
      ) {
        chapterScope = defaultChapterScope(d.chapters);
      }

      const initialScoped = scopeScanReport(s, d.chapters, chapterScope);
      if (!freqModeInitialized && hasScanReport(s)) {
        freqModeInitialized = true;
        unknownFreqMode = defaultUnknownFreqMode(initialScoped?.unknown || []);
      }

      if (!tabInitialized) {
        tabInitialized = true;
        const pending = (pr.proposals || []).filter((p) => p.status === 'pending').length;
        if (pending > 0 || (!hasScanReport(s) && llmEnabled)) {
          tab = 'proposals';
        } else if ((lx?.entries?.length || 0) > 0 && (initialScoped?.unknown?.length || 0) === 0) {
          tab = 'fixes';
        } else {
          tab = 'unknown';
        }
      }

      if (d.chapters.length > 0) {
        const stillExists = activeChapter && d.chapters.some((c) => c.file === activeChapter);
        if (!stillExists) {
          activeChapter = d.chapters[0].file;
        }
      } else {
        activeChapter = '';
        scriptView = null;
      }

      if (!symbolsSubInitialized) {
        symbolsSubInitialized = true;
        symbolsSubTab = defaultSymbolsSubTab(initialScoped);
      }

      if (retryingFromError) {
        await tick();
        shellRef?.focusHeading();
      }
    } catch (e: unknown) {
      if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
      if (e instanceof ApiError && e.status === 404) {
        detail = null;
        scan = null;
        lexicon = null;
        proposals = [];
        loadError = '';
        notFound = true;
        return;
      }
      if (isNetworkError(e)) {
        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
          offline.setServerReachable(false);
          return;
        }
        if (!detail || detail.summary.slug !== reqSlug) {
          loadError = 'Couldn’t reach the server. Check your connection and try again.';
        }
        return;
      }
      const msg =
        e instanceof Error && e.message ? e.message : 'Couldn’t load narration studio.';
      // Keep an already-loaded book on screen if a background refresh fails.
      if (!detail || detail.summary.slug !== reqSlug) {
        loadError = msg;
      }
    } finally {
      if (!destroyed && seq === reloadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    void slug;
    untrack(() => {
      preview.stop();
      preview.clearError();
      detail = null;
      scan = null;
      lexicon = null;
      proposals = [];
      recommendedLexicons = [];
      enablingLexicon = '';
      loadError = '';
      notFound = false;
      tab = 'proposals';
      tabInitialized = false;
      chapterScope = 'all';
      chapterScopeInitialized = false;
      unknownFreqMode = 'all';
      freqModeInitialized = false;
      showPhonemes = false;
      unknownQuery = '';
      hideUrls = false;
      hetQuery = '';
      numericQuery = '';
      symbolsSubInitialized = false;
      symbolsSubTab = 'refs';
      symbolsQuery = '';
      activeChapter = '';
      scriptView = null;
      scriptFetching = false;
      scriptInflight = null;
      scriptLoadSeq++;
      proposalScripts = {};
      proposalScriptRequested.clear();
      scanSubmitting = false;
      prepSubmitting = false;
      proofCount = 0;
      fixDialogOpen = false;
      fixSaveError = '';
      savingFix = false;
      pendingJump = null;
      jumpConfirmOpen = false;
      pendingRegen = emptyPendingRegen();
      hasAnyFixSavedInSession = false;
      regenDismissed = false;
      startingRegen = false;
      regenAllConfirmOpen = false;
      void reload(false);
    });
  });

  // Once a render/align job starts for this book, clear the pending post-fix prompt.
  $effect(() => {
    if (!activeRenderJob) return;
    untrack(() => {
      if (pendingRegen.bookWide || pendingRegen.chapterIndices.length > 0 || hasAnyFixSavedInSession) {
        pendingRegen = emptyPendingRegen();
        hasAnyFixSavedInSession = false;
        regenDismissed = false;
      }
    });
  });

  function noteLexiconChange() {
    hasAnyFixSavedInSession = true;
    regenDismissed = false;
    const rendered = detail?.summary.rendered_chapters || 0;
    pendingRegen = recordLexiconChangeForRegen(pendingRegen, rendered);
  }

  function noteScriptChange(chapterFile: string) {
    hasAnyFixSavedInSession = true;
    regenDismissed = false;
    if (chapterFile) {
      pendingRegen = recordScriptChangeForRegen(pendingRegen, chapterFile, chapters);
    } else {
      pendingRegen = recordLexiconChangeForRegen(
        pendingRegen,
        detail?.summary.rendered_chapters || 0
      );
    }
  }

  function dismissRegenPrompt() {
    regenDismissed = true;
    void tick().then(() => {
      if (!destroyed && focusIsLost()) shellRef?.focusHeading();
    });
  }

  async function triggerRegenChapters(indices: number[]) {
    if (startingRegen || activeRenderJob || indices.length === 0) return;
    const reqSlug = slug;
    startingRegen = true;
    try {
      const job = await api.startRender(reqSlug, indices, true);
      if (destroyed || slug !== reqSlug) return;
      onJobCreated?.(job);
      pendingRegen = emptyPendingRegen();
      hasAnyFixSavedInSession = false;
      onNotify(
        indices.length === 1
          ? `Regenerating chapter ${indices[0]}.`
          : `Regenerating ${indices.length} chapters.`
      );
      await tick();
      if (!destroyed && focusIsLost()) shellRef?.focusHeading();
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg =
          e instanceof Error && e.message ? e.message : 'Could not start audio generation.';
        onNotify(msg, true);
      }
    } finally {
      if (!destroyed && slug === reqSlug) startingRegen = false;
    }
  }

  async function triggerGenerateAll(confirming = false) {
    if ((startingRegen && !confirming) || activeRenderJob) return;
    const reqSlug = slug;
    startingRegen = true;
    try {
      const job = await api.startRender(reqSlug, undefined);
      if (destroyed || slug !== reqSlug) return;
      onJobCreated?.(job);
      pendingRegen = emptyPendingRegen();
      hasAnyFixSavedInSession = false;
      onNotify('Generating audio for all chapters.');
      await tick();
      if (!destroyed && focusIsLost()) shellRef?.focusHeading();
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg =
          e instanceof Error && e.message ? e.message : 'Could not start audio generation.';
        onNotify(msg, true);
      }
      if (confirming) throw e;
    } finally {
      if (!destroyed && slug === reqSlug) startingRegen = false;
    }
  }

  function loadScript(file: string, force = false): Promise<void> {
    const reqSlug = slug;
    if (!file) return Promise.resolve();
    if (!force && scriptInflight && scriptInflight.slug === reqSlug && scriptInflight.file === file) {
      return scriptInflight.done;
    }
    if (!force && scriptView?.chapter_file === file && detail?.summary.slug === reqSlug) {
      return Promise.resolve();
    }
    const seq = ++scriptLoadSeq;
    scriptFetching = true;
    const entry = { slug: reqSlug, file, done: Promise.resolve() };
    entry.done = (async () => {
      try {
        const view = await api.getScript(reqSlug, file);
        if (!destroyed && seq === scriptLoadSeq && slug === reqSlug) {
          scriptView = view;
          proposalScripts = { ...proposalScripts, [file]: view };
        }
      } catch (e: unknown) {
        if (!destroyed && seq === scriptLoadSeq && slug === reqSlug) {
          const msg = e instanceof Error && e.message ? e.message : 'Couldn’t load chapter script.';
          onNotify(msg, true);
        }
      } finally {
        if (scriptInflight === entry) {
          scriptInflight = null;
        }
        if (!destroyed && seq === scriptLoadSeq) {
          scriptFetching = false;
        }
      }
    })();
    scriptInflight = entry;
    return entry.done;
  }

  $effect(() => {
    const ch = activeChapter;
    if (!ch || !detail) return;
    untrack(() => {
      void loadScript(ch, false);
    });
  });

  // Lazily look up each referenced chapter script once when Suggestions is opened,
  // so sentence_edit and sentence_skip proposals show the current sentence as "Before".
  $effect(() => {
    if (tab !== 'proposals' || !detail) return;
    const reqSlug = slug;
    const needed = collectProposalScriptChapters(proposals);
    untrack(() => {
      for (const ch of needed) {
        if (ch in proposalScripts || proposalScriptRequested.has(ch)) continue;
        if (scriptView?.chapter_file === ch) {
          proposalScripts = { ...proposalScripts, [ch]: scriptView };
          continue;
        }
        proposalScriptRequested.add(ch);
        api
          .getScript(reqSlug, ch)
          .then((view) => {
            if (destroyed || slug !== reqSlug) return;
            proposalScripts = { ...proposalScripts, [ch]: view };
          })
          .catch(() => {
            if (destroyed || slug !== reqSlug) return;
            proposalScripts = { ...proposalScripts, [ch]: null };
          })
          .finally(() => {
            proposalScriptRequested.delete(ch);
          });
      }
    });
  });

  function handleListen(key: string, text: string, override?: SayOverride) {
    const trimmed = text.trim();
    if (!trimmed) return;
    const reqSlug = slug;
    void preview.play(
      key,
      () => api.say(reqSlug, { text: trimmed, raw: false, override }),
      {
        checkStillActive: () => !destroyed && slug === reqSlug,
      }
    );
  }

  function handleListenFix(key: string, entry: LexiconEntry) {
    const text = (entry.example || entry.word).trim();
    if (!text) return;
    handleListen(key, text);
  }

  function handleHearFixes() {
    if (proofLoading || lexiconCount === 0) return;
    if (proofPlaying) {
      preview.stop();
      return;
    }
    const reqSlug = slug;
    void preview.play(
      'proof',
      () => api.proof(reqSlug, true),
      {
        checkStillActive: () => !destroyed && slug === reqSlug,
        onLoaded: (res, isCurrent) => {
          if (isCurrent) {
            proofCount = res.entries?.length || 0;
          }
        },
      }
    );
  }

  async function handleEnableSharedLexicon(name: string) {
    if (!detail || enablingLexicon) return;
    const reqSlug = slug;
    enablingLexicon = name;
    try {
      const current = detail.config.lexicons || [];
      const next = current.includes(name) ? current : [...current, name];
      const updated = await api.patchConfig(reqSlug, { lexicons: next });
      if (destroyed || slug !== reqSlug) return;
      detail = updated;
      recommendedLexicons = recommendedLexicons.filter((r) => r.name !== name);
      noteLexiconChange();
      onNotify(`Enabled “${name}” dictionary. Scan book to refresh counts.`);
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg =
          e instanceof Error && e.message ? e.message : `Couldn’t enable “${name}” dictionary.`;
        onNotify(msg, true);
      }
    } finally {
      if (!destroyed && slug === reqSlug) {
        enablingLexicon = '';
      }
    }
  }

  function handleChapterScopeChange(e: Event) {
    const nextScope = (e.currentTarget as HTMLSelectElement).value as ChapterScope;
    chapterScope = nextScope;
    const nextScoped = scopeScanReport(scan, chapters, nextScope);
    unknownFreqMode = defaultUnknownFreqMode(nextScoped?.unknown || []);
  }

  async function triggerScan() {
    if (scanBusy) return;
    const reqSlug = slug;
    scanSubmitting = true;
    try {
      const job = await api.runScan(reqSlug);
      if (destroyed || slug !== reqSlug) return;
      onJobCreated?.(job);
      onNotify('Scanning book…');
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg = e instanceof Error && e.message ? e.message : 'Couldn’t start book scan.';
        onNotify(msg, true);
      }
    } finally {
      if (!destroyed && slug === reqSlug) {
        scanSubmitting = false;
      }
    }
  }

  async function triggerAIPrep() {
    if (prepBusy || !llmEnabled) return;
    const reqSlug = slug;
    prepSubmitting = true;
    try {
      const job = await api.startPrep(reqSlug);
      if (destroyed || slug !== reqSlug) return;
      onJobCreated?.(job);
      tab = 'proposals';
      onNotify('Suggesting pronunciation fixes…');
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg = e instanceof Error && e.message ? e.message : 'Couldn’t start suggestions.';
        onNotify(msg, true);
      }
    } finally {
      if (!destroyed && slug === reqSlug) {
        prepSubmitting = false;
      }
    }
  }

  function openFixForWord(word: string, example = '') {
    const existing = lexicon?.entries.find((e) => e.word.toLowerCase() === word.toLowerCase());
    fixEditingOriginalWord = existing?.word;
    fixInitialDraft = draftFromLexiconEntry(existing, word, example, bookLang, 'book');
    fixSaveError = '';
    fixDialogOpen = true;
  }

  function openNewFix() {
    fixEditingOriginalWord = undefined;
    fixInitialDraft = draftFromLexiconEntry(undefined, '', '', bookLang, 'book');
    fixSaveError = '';
    fixDialogOpen = true;
  }

  function openEditFix(entry: LexiconEntry) {
    fixEditingOriginalWord = entry.word;
    fixInitialDraft = draftFromLexiconEntry(entry, entry.word, '', bookLang, 'book');
    fixSaveError = '';
    fixDialogOpen = true;
  }

  function handleFixDialogClose() {
    if (preview.activeKey === 'fix-form' || preview.loadingKey === 'fix-form') {
      preview.stop();
    }
    if (preview.errorKey === 'fix-form') {
      preview.clearError();
    }
    fixSaveError = '';
    void tick().then(() => {
      if (!destroyed && focusIsLost()) {
        shellRef?.focusHeading();
      }
    });
  }

  async function handleSaveFix(draft: PronunciationFixDraft) {
    if (savingFix) return;
    const reqSlug = slug;
    const lang = bookLang;
    savingFix = true;
    fixSaveError = '';
    try {
      const isBook = draft.target === 'book';
      const currentDoc = isBook
        ? await api.getBookLexicon(reqSlug)
        : await api.getSharedLexicon(draft.target);
      if (destroyed || slug !== reqSlug) return;
      const { doc: nextDoc, entry } = upsertLexiconEntry(
        currentDoc,
        draft,
        lang,
        isBook ? fixEditingOriginalWord : undefined
      );
      if (isBook) {
        await api.putBookLexicon(reqSlug, nextDoc);
        if (destroyed || slug !== reqSlug) return;
        lexicon = nextDoc;
        noteLexiconChange();
        onNotify(`Saved fix for “${entry.word}”.`);
      } else {
        await api.putSharedLexicon(draft.target, nextDoc);
        if (destroyed || slug !== reqSlug) return;
        noteLexiconChange();
        onNotify(`Saved fix for “${entry.word}” to “${draft.target}”.`);
      }
      fixDialogOpen = false;
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        fixSaveError =
          e instanceof Error && e.message ? e.message : 'Couldn’t save pronunciation fix.';
      }
    } finally {
      if (!destroyed && slug === reqSlug) {
        savingFix = false;
      }
    }
  }

  async function handleRemoveFix(word: string) {
    if (!lexicon) return;
    const reqSlug = slug;
    // Start from the saved document, as Save does: the copy on screen can be
    // behind after a suggestion was accepted and its refresh failed.
    const currentDoc = await api.getBookLexicon(reqSlug);
    if (destroyed || slug !== reqSlug) return;
    const nextDoc = removeLexiconEntryFromDoc(currentDoc, word);
    await api.putBookLexicon(reqSlug, nextDoc);
    if (destroyed || slug !== reqSlug) return;
    lexicon = nextDoc;
    noteLexiconChange();
    onNotify(`Removed fix for “${word}”.`);
  }

  async function patchVisibleChapter(
    patch: Parameters<typeof api.patchScript>[2]
  ): Promise<boolean> {
    const reqSlug = slug;
    const file = scriptView?.chapter_file;
    if (!file) return false;
    try {
      const view = await api.patchScript(reqSlug, file, patch);
      if (destroyed || slug !== reqSlug) return false;
      if (scriptView?.chapter_file === file) {
        scriptView = view;
      }
      proposalScripts = { ...proposalScripts, [file]: view };
      noteScriptChange(file);
      return true;
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg = e instanceof Error && e.message ? e.message : 'Couldn’t update sentence.';
        onNotify(msg, true);
      }
      return false;
    }
  }

  async function handleSaveSentenceEdit(segId: string, nextText: string): Promise<boolean> {
    const ok = await patchVisibleChapter({ seg_id: segId, text: nextText });
    if (ok) onNotify('Saved sentence edit.');
    return ok;
  }

  async function handleRestoreSentence(segId: string): Promise<boolean> {
    const ok = await patchVisibleChapter({ seg_id: segId, restore: true });
    if (ok) onNotify('Restored original sentence.');
    return ok;
  }

  async function handleSkipSentence(segId: string): Promise<boolean> {
    const ok = await patchVisibleChapter({ seg_id: segId, skip: true });
    if (ok) onNotify('Skipped sentence.');
    return ok;
  }

  async function performJumpToSentence(chapterFile: string, segId: string | null) {
    tab = 'script';
    if (activeChapter !== chapterFile) {
      activeChapter = chapterFile;
    }
    await loadScript(chapterFile, false);
    await tick();
    if (destroyed) return;
    if (segId) {
      await scriptCompRef?.focusAndEditSentence(segId);
    }
  }

  async function jumpToSentence(chapterFile: string, segId: string | null) {
    const activeEdit = scriptCompRef?.getActiveEdit() ?? null;
    const sameSentence =
      activeEdit !== null &&
      activeEdit.chapterFile === chapterFile &&
      segId !== null &&
      activeEdit.segId === segId;
    if (activeEdit?.dirty && !sameSentence) {
      pendingJump = { chapterFile, segId };
      jumpConfirmOpen = true;
      return;
    }
    await performJumpToSentence(chapterFile, segId);
  }

  function handleConfirmJumpDiscard() {
    const target = pendingJump;
    pendingJump = null;
    scriptCompRef?.discardActiveEdit();
    if (target) {
      void performJumpToSentence(target.chapterFile, target.segId);
    }
  }

  let applyingAll = $state(false);

  async function handleApplyOneProposal(id: string, action: 'accept' | 'reject') {
    if (applyingAll) return;
    const reqSlug = slug;
    const prop = proposals.find((p) => p.id === id);
    try {
      await api.applyProposal(reqSlug, id, action);
      if (destroyed || slug !== reqSlug) return;
      // The change is made; a failed refresh must not read as a failed change.
      const [pr, lx] = await Promise.all([
        api.listProposals(reqSlug).catch(() => null),
        api.getBookLexicon(reqSlug).catch(() => null),
      ]);
      if (destroyed || slug !== reqSlug) return;
      if (pr) {
        proposals = pr.proposals || [];
      } else {
        proposals = proposals.map((p) =>
          p.id === id ? { ...p, status: action === 'accept' ? 'accepted' : 'rejected' } : p
        );
      }
      if (lx) lexicon = lx;
      if (
        action === 'accept' &&
        prop &&
        (prop.kind === 'sentence_edit' || prop.kind === 'sentence_skip') &&
        activeChapter
      ) {
        await loadScript(activeChapter, true).catch(() => {});
      }
      if (action === 'accept' && prop) {
        if (prop.kind === 'lexicon') {
          noteLexiconChange();
        } else {
          noteScriptChange(summarizeProposal(prop, proposalScripts).chapterFile);
        }
      }
      onNotify(action === 'accept' ? 'Accepted suggestion.' : 'Rejected suggestion.');
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg = e instanceof Error && e.message ? e.message : 'Couldn’t update suggestion.';
        onNotify(msg, true);
      }
    }
  }

  async function handleApplyAllProposals(action: 'accept' | 'reject') {
    if (applyingAll) return;
    applyingAll = true;
    try {
      await applyAllProposals(action);
    } finally {
      applyingAll = false;
    }
  }

  async function applyAllProposals(action: 'accept' | 'reject') {
    const reqSlug = slug;
    const pending = proposals.filter((p) => p.status === 'pending');
    if (pending.length === 0) return;

    let ok = 0;
    let fail = 0;
    let updatedProposals: ProposalRow[] | null = null;
    try {
      const res = await api.applyAllProposals(reqSlug, action);
      if (destroyed || slug !== reqSlug) return;
      ok = res.applied || 0;
      fail = res.failed || 0;
      updatedProposals = res.proposals || null;
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg = e instanceof Error && e.message ? e.message : 'Couldn’t update suggestions.';
        onNotify(msg, true);
      }
      return;
    }

    const lx = await api.getBookLexicon(reqSlug).catch(() => null);
    if (destroyed || slug !== reqSlug) return;
    if (updatedProposals) {
      proposals = updatedProposals;
    } else {
      const pr = await api.listProposals(reqSlug).catch(() => null);
      if (destroyed || slug !== reqSlug) return;
      if (pr) proposals = pr.proposals || [];
    }
    if (lx) lexicon = lx;
    if (action === 'accept' && activeChapter) {
      await loadScript(activeChapter, true);
    }
    if (action === 'accept' && ok > 0) {
      for (const p of pending) {
        if (p.kind === 'lexicon') noteLexiconChange();
        else noteScriptChange(summarizeProposal(p, proposalScripts).chapterFile);
      }
    }
    onNotify(formatBulkProposalResult(action, ok, fail), fail > 0);
  }
</script>

<ManagePageShell
  bind:this={shellRef}
  title="Narration studio"
  {backLabel}
  offlineMessage="You’re offline. Narration studio needs the server."
  loadingLabel="Loading narration studio"
  notFoundTitle="Book not found"
  notFoundMessage="This book is no longer in your library."
  notFoundBackLabel="Back to library"
  errorTitle="Couldn’t load narration studio"
  errorBackLabel={`Back to ${backLabel}`}
  isOffline={offline.isOffline}
  {loading}
  hasData={Boolean(detail)}
  {notFound}
  {loadError}
  itemHref={detail ? `#/books/${encodeURIComponent(detail.summary.slug)}` : ''}
  itemTitle={titleParts.main}
  itemSubtitle={titleParts.sub}
  itemMeta={detail?.summary.author || ''}
  {onBack}
  onNotFoundBack={onBackToLibrary}
  onRetry={() => void reload(true)}
  onOpenItem={detail ? () => onOpenBook(detail!.summary.slug) : undefined}
>
  {#snippet itemMedia()}
    {#if detail}
      <Cover src={coverSrc} title={detail.summary.title} size="thumb" />
    {/if}
  {/snippet}

  {#if detail}
    <div class="st-actions-wrap">
      <div class="st-actions">
        {#if llmEnabled}
          <Button
            variant={!scanned && counts.pendingProposals === 0 ? 'primary' : 'secondary'}
            busy={prepBusy}
            onclick={() => void triggerAIPrep()}
          >
            {prepBusy
              ? 'Checking…'
              : scanned
                ? 'Suggest fixes'
                : 'Find & suggest fixes'}
          </Button>
        {/if}

        <Button
          variant={llmEnabled ? 'ghost' : 'secondary'}
          busy={scanBusy}
          onclick={() => void triggerScan()}
        >
          {scanBusy ? 'Scanning…' : scanned ? 'Rescan' : llmEnabled ? 'Scan only' : 'Scan book'}
        </Button>

        <span class="st-proof-group">
          <Button
            variant="secondary"
            busy={proofLoading}
            disabled={lexiconCount === 0}
            ariaLabel={lexiconCount === 0 ? 'Hear fixes — no fixes yet' : undefined}
            onclick={handleHearFixes}
          >
            {proofLoading ? 'Preparing…' : proofPlaying ? 'Stop' : 'Hear fixes'}
          </Button>
          {#if lexiconCount === 0}
            <span class="st-action-note" aria-hidden="true">No fixes yet.</span>
          {/if}
        </span>
      </div>

      {#if proofPlaying}
        <p class="st-proof-status" role="status">
          {proofCount > 0
            ? `Playing · ${proofCount} ${proofCount === 1 ? 'example' : 'examples'}`
            : 'Playing'}
        </p>
      {/if}
      {#if proofError}
        <p class="st-proof-error" role="alert">{proofError}</p>
      {/if}

      {#if activeScanJob}
        <div class="st-job" role="status">
          <div class="st-job-head">
            <span>{activeScanJob.progress_msg || 'Scanning book…'}</span>
            {#if activeScanJob.status === 'running' && activeScanJob.progress_pct > 0}
              <span class="st-job-pct">{Math.round(activeScanJob.progress_pct)}%</span>
            {/if}
          </div>
          <ProgressBar
            label="Scanning book"
            tone="neutral"
            value={activeScanJob.progress_pct || 0}
            indeterminate={activeScanJob.status === 'queued' || (activeScanJob.progress_pct || 0) <= 0}
          />
        </div>
      {/if}

      {#if activePrepJob && tab !== 'proposals'}
        <div class="st-job" role="status">
          <div class="st-job-head">
            <span>{activePrepJob.progress_msg || 'Suggesting pronunciation fixes…'}</span>
            {#if activePrepJob.status === 'running' && activePrepJob.progress_pct > 0}
              <span class="st-job-pct">{Math.round(activePrepJob.progress_pct)}%</span>
            {/if}
          </div>
          <ProgressBar
            label="Suggesting pronunciation fixes"
            tone="neutral"
            value={activePrepJob.progress_pct || 0}
            indeterminate={activePrepJob.status === 'queued' || (activePrepJob.progress_pct || 0) <= 0}
          />
        </div>
      {/if}

      {#if activeRenderJob}
        <div class="st-job" role="status">
          <div class="st-job-head">
            <span>{activeRenderJob.progress_msg || 'Generating audio…'}</span>
            {#if activeRenderJob.status === 'running' && activeRenderJob.progress_pct > 0}
              <span class="st-job-pct">{Math.round(activeRenderJob.progress_pct)}%</span>
            {/if}
          </div>
          <ProgressBar
            label="Generating audio"
            tone="neutral"
            value={activeRenderJob.progress_pct || 0}
            indeterminate={activeRenderJob.status === 'queued' ||
              (activeRenderJob.progress_pct || 0) <= 0}
          />
        </div>
      {/if}
    </div>

    {#if regenPrompt}
      <section class="st-regen" role="status" aria-label="Audio update">
        <p class="st-regen-copy">{regenPrompt.message}</p>
        <div class="st-regen-actions">
          {#if regenPrompt.mode === 'chapters'}
            {@const targetChapters = regenPrompt.chapterIndices}
            <Button
              variant="secondary"
              busy={startingRegen}
              onclick={() => void triggerRegenChapters(targetChapters)}
            >
              {startingRegen ? 'Starting…' : regenPrompt.primaryLabel}
            </Button>
            {#if onOpenAudio}
              <Button variant="ghost" disabled={startingRegen} onclick={() => onOpenAudio(slug)}>
                Narration and audio
              </Button>
            {/if}
          {:else if regenPrompt.mode === 'book-wide'}
            {#if onOpenAudio}
              <Button variant="secondary" disabled={startingRegen} onclick={() => onOpenAudio(slug)}>
                Choose chapters
              </Button>
            {/if}
            <Button
              variant={onOpenAudio ? 'ghost' : 'secondary'}
              busy={startingRegen}
              onclick={() => (regenAllConfirmOpen = true)}
            >
              {regenPrompt.regenerateAllLabel}
            </Button>
          {:else if regenPrompt.mode === 'unrendered-ready'}
            <Button
              variant="secondary"
              busy={startingRegen}
              onclick={() => void triggerGenerateAll(false)}
            >
              {startingRegen ? 'Starting…' : regenPrompt.primaryLabel}
            </Button>
            {#if onOpenAudio}
              <Button variant="ghost" disabled={startingRegen} onclick={() => onOpenAudio(slug)}>
                Change voice
              </Button>
            {/if}
          {/if}
          <Button variant="ghost" disabled={startingRegen} onclick={dismissRegenPrompt}>
            Dismiss
          </Button>
        </div>
      </section>
    {/if}

    {#if recommendedLexicons.length > 0}
      <section class="st-recs" aria-label="Matching shared dictionaries">
        <h2 class="st-recs-title">Matching shared dictionaries</h2>
        <div class="st-recs-list">
          {#each recommendedLexicons as rec (rec.name)}
            <div class="st-rec-row">
              <div class="st-rec-body">
                <div class="st-rec-head">
                  <span class="st-rec-name">{rec.name}</span>
                  <span class="st-rec-meta">
                    {rec.match_count} {rec.match_count === 1 ? 'word' : 'words'} · {rec.total_occurrences} {rec.total_occurrences === 1 ? 'time' : 'times'}
                  </span>
                </div>
                {#if rec.sample_words.length > 0}
                  <p class="st-rec-samples">Includes {rec.sample_words.join(', ')}</p>
                {/if}
              </div>
              <div class="st-rec-action">
                <Button
                  variant="secondary"
                  busy={enablingLexicon === rec.name}
                  disabled={Boolean(enablingLexicon) && enablingLexicon !== rec.name}
                  onclick={() => void handleEnableSharedLexicon(rec.name)}
                >
                  {enablingLexicon === rec.name ? 'Enabling…' : 'Enable'}
                </Button>
              </div>
            </div>
          {/each}
        </div>
      </section>
    {/if}

    <div class="st-tabs">
      <Tabs items={tabItems} bind:value={tab} label="Narration studio views" idPrefix="studio" />
    </div>

    {#if isScanTab && scanned && chapters.length > 1}
      <div class="st-scope">
        <div class="st-scope-select">
          <Select
            label="Chapters in scan"
            options={chapterScopeOptions}
            value={chapterScope}
            onchange={handleChapterScopeChange}
          />
        </div>
        {#if chapterScope === 'main' && backmatterCount > 0}
          <p class="st-scope-note">
            Hiding {backmatterCount} {backmatterCount === 1 ? 'front or back matter chapter' : 'front and back matter chapters'}.
          </p>
        {/if}
      </div>
    {/if}

    <div
      class="st-panel"
      role="tabpanel"
      id={`studio-panel-${tab}`}
      aria-labelledby={`studio-tab-${tab}`}
    >
      {#if tab === 'unknown'}
        <StudioScanList
          kind="unknown"
          {scanned}
          {scanBusy}
          items={unknownScanItems}
          totalBeforeFilter={scopedScan?.unknown?.length || 0}
          {lexiconWords}
          bind:query={unknownQuery}
          bind:hideUrls
          urlCount={urlUnknownCount}
          bind:freqMode={unknownFreqMode}
          freqCounts={unknownFreqCounts}
          bind:showPhonemes
          {preview}
          onScan={() => void triggerScan()}
          onListen={(key, text) => handleListen(key, text)}
          onFix={openFixForWord}
        />
      {:else if tab === 'heteronyms'}
        <StudioHeteronyms
          {scanned}
          {scanBusy}
          items={filteredHeteronyms}
          totalBeforeFilter={scopedScan?.heteronyms?.length || 0}
          bind:query={hetQuery}
          {preview}
          onScan={() => void triggerScan()}
          onListen={(key, text) => handleListen(key, text)}
          onJumpToSentence={(chapterFile, segId) => void jumpToSentence(chapterFile, segId)}
        />
      {:else if tab === 'numeric'}
        <StudioScanList
          kind="numeric"
          {scanned}
          {scanBusy}
          items={numericScanItems}
          totalBeforeFilter={scopedScan?.numeric?.length || 0}
          {lexiconWords}
          bind:query={numericQuery}
          bind:showPhonemes
          {preview}
          onScan={() => void triggerScan()}
          onListen={(key, text) => handleListen(key, text)}
          onFix={openFixForWord}
        />
      {:else if tab === 'symbols'}
        <StudioSymbols
          {scanned}
          {scanBusy}
          bind:subTab={symbolsSubTab}
          refsCount={scopedScan?.refs?.length || 0}
          symbolsCount={scopedScan?.symbols?.length || 0}
          idIssues={scopedScan?.id_issues || []}
          items={filteredSymbols}
          bind:query={symbolsQuery}
          {preview}
          onScan={() => void triggerScan()}
          onListen={(key, text) => handleListen(key, text)}
          onJumpToSentence={(chapterFile, segId) => void jumpToSentence(chapterFile, segId)}
        />
      {:else if tab === 'proposals'}
        <StudioSuggestions
          {proposals}
          scriptsByChapter={proposalScripts}
          {llmEnabled}
          prepJob={activePrepJob}
          {prepBusy}
          {scanned}
          {preview}
          onSuggest={() => void triggerAIPrep()}
          onListen={(key, text, override) => handleListen(key, text, override)}
          onApplyOne={handleApplyOneProposal}
          onApplyAll={handleApplyAllProposals}
          bulkBusy={applyingAll}
          onRestoreFocus={() => shellRef?.focusHeading()}
        />
      {:else if tab === 'fixes'}
        <StudioFixes
          {lexicon}
          lang={bookLang}
          {preview}
          onAddFix={openNewFix}
          onEditFix={openEditFix}
          onRemoveFix={handleRemoveFix}
          onListenFix={handleListenFix}
        />
      {/if}
      <!-- Stays mounted so a sentence being edited, the search and the filter
           survive a look at another view. -->
      <div hidden={tab !== 'script'}>
        <StudioScript
          bind:this={scriptCompRef}
          chapters={detail.chapters}
          bind:activeChapter
          {scriptView}
          loading={scriptFetching}
          {preview}
          onListen={(key, text) => handleListen(key, text)}
          onSaveEdit={handleSaveSentenceEdit}
          onRestoreSentence={handleRestoreSentence}
          onSkipSentence={handleSkipSentence}
          onDirtyChange={(dirty) => (scriptEditDirty = dirty)}
        />
      </div>
    </div>
  {/if}
</ManagePageShell>

<Dialog
  bind:open={fixDialogOpen}
  title="Pronunciation fix"
  dismissible={!savingFix}
  onclose={handleFixDialogClose}
>
  <PronunciationFixForm
    {slug}
    lang={bookLang}
    initialEntry={fixInitialDraft}
    sharedLexicons={meta?.shared_lexicons || []}
    saving={savingFix}
    error={fixSaveError}
    {preview}
    onSave={handleSaveFix}
    onCancel={() => (fixDialogOpen = false)}
  />
</Dialog>

<ConfirmDialog
  bind:open={jumpConfirmOpen}
  title="Discard unsaved sentence edit?"
  message="You have an unsaved edit in Script. Jumping to another sentence will discard it."
  confirmLabel="Discard and jump"
  cancelLabel="Keep editing"
  tone="danger"
  onconfirm={() => {}}
  onafterconfirm={handleConfirmJumpDiscard}
  oncancel={() => {
    pendingJump = null;
  }}
/>

<ConfirmDialog
  bind:open={regenAllConfirmOpen}
  title={audioState && audioState.totalChapters === 1
    ? 'Generate this chapter again?'
    : `Generate all ${audioState?.totalChapters || 0} chapters again?`}
  message="Existing audio is replaced chapter by chapter."
  confirmLabel="Generate again"
  onconfirm={() => triggerGenerateAll(true)}
/>

<style>
  .st-actions-wrap {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-4) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .st-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2) var(--space-3);
  }

  .st-proof-group {
    display: inline-flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .st-action-note {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .st-proof-status {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .st-proof-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .st-job {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-top: var(--space-2);
  }

  .st-job-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }

  .st-job-pct {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .st-regen {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .st-regen-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
  }

  .st-regen-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .st-recs {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .st-recs-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .st-recs-list {
    display: flex;
    flex-direction: column;
  }

  .st-rec-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .st-rec-row:first-child {
    border-top: 0;
    padding-top: var(--space-1);
  }

  .st-rec-row:last-child {
    padding-bottom: 0;
  }

  .st-rec-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
    flex: 1 1 auto;
  }

  .st-rec-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-1) var(--space-3);
  }

  .st-rec-name {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .st-rec-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .st-rec-samples {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .st-rec-action {
    flex-shrink: 0;
  }

  .st-scope {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0 var(--space-1);
  }

  .st-scope-select {
    max-width: var(--sidebar-width);
  }

  .st-scope-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .st-tabs {
    padding-top: var(--space-1);
  }

  .st-panel {
    min-width: 0;
  }

  @media (min-width: 640px) {
    .st-rec-row {
      flex-direction: row;
      align-items: center;
      justify-content: space-between;
      gap: var(--space-4);
    }
  }
</style>
