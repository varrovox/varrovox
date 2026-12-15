<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    ApiError,
    bookCoverUrl,
    clampVoiceSpeed,
    isNetworkError,
    type BookDetail,
    type JobRow,
    type ServerMeta,
    type VoicePreviewEntry,
  } from '../../lib/api';
  import { offline } from '../../lib/offline.svelte';
  import { leaveGuard } from '../../lib/leaveGuard';
  import {
    buildNarrationSettingsPatch,
    computeManageAudioState,
    DEFAULT_VOICE_SAMPLE_TEXT,
    draftFromNarrationConfig,
    findActiveAudioJob,
    hasNonDefaultPacing,
    hasVoiceOrSpeedChanged,
    inferVoiceOption,
    isFirstTimeNarrationSetup,
    isNarrationSettingsDirty,
    rebaseNarrationDraft,
    summarizeStudioRow,
    validateNarrationDraft,
    voiceDisplayName,
    type NarrationDraft,
  } from '../../lib/manageAudio';
  import { splitDisplayTitle } from '../../lib/shelf';
  import { Cover, Icon, ListRow, RadioList, focusIsLost } from '../../lib/ui';
  import ManagePageShell from '../../shell/ManagePageShell.svelte';
  import SaveBar from '../../shell/SaveBar.svelte';
  import AudioChapters from './AudioChapters.svelte';
  import AudioPairing from './AudioPairing.svelte';
  import AudioPacing from './AudioPacing.svelte';
  import AudioStatus from './AudioStatus.svelte';
  import AudioVoice from './AudioVoice.svelte';
  import CompareVoicesDialog from './CompareVoicesDialog.svelte';

  interface Props {
    slug: string;
    meta: ServerMeta | null;
    jobs?: readonly JobRow[];
    backLabel?: string;
    onBack: () => void;
    onOpenBook: (slug: string) => void;
    onOpenManageAudio: (slug: string) => void;
    onOpenStudio: (slug: string) => void;
    onRemovedToLibrary: () => void;
    onJobCreated?: (job: JobRow) => void;
    onOrganizationChanged?: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    meta,
    jobs = [],
    backLabel = 'Book settings',
    onBack,
    onOpenBook,
    onOpenManageAudio,
    onOpenStudio,
    onRemovedToLibrary,
    onJobCreated,
    onOrganizationChanged,
    onNotify,
  }: Props = $props();

  let detail = $state<BookDetail | null>(null);
  let draft = $state<NarrationDraft | null>(null);
  let loading = $state(false);
  let loadError = $state('');
  let notFound = $state(false);
  let saving = $state(false);
  let saveError = $state('');
  let voiceSavedHint = $state(false);
  let pacingOpen = $state(false);
  let pacingInitialized = false;
  let choosingChapters = $state(false);
  let setupMode = $state<'ai' | 'audiobook'>('ai');
  let autoPrep = $state(true);

  // Shared preview sample state & cache between Voice section and CompareVoicesDialog.
  let sampleMode = $state<'book' | 'standard' | 'custom'>('standard');
  let customText = $state('');
  let previewCache = $state<Record<string, VoicePreviewEntry>>({});
  let compareOpen = $state(false);

  let shellRef = $state<ManagePageShell | null>(null);

  let destroyed = false;
  let reloadSeq = 0;
  const leaveGuardId = leaveGuard.createId('manage-audio');

  onDestroy(() => {
    destroyed = true;
    reloadSeq++;
    leaveGuard.unregister(leaveGuardId);
  });

  let audioState = $derived(detail ? computeManageAudioState(detail) : null);
  let activeJob = $derived(findActiveAudioJob(jobs, slug));
  let isFirstTimeSetup = $derived(
    audioState ? isFirstTimeNarrationSetup(audioState, activeJob) : false
  );
  let pageTitle = $derived(isFirstTimeSetup ? 'Add audio' : 'Narration and audio');
  let llmEnabled = $derived(Boolean(meta?.llm_enabled));
  const setupModeOptions = [
    { value: 'ai', label: 'AI narration' },
    { value: 'audiobook', label: 'Existing audiobook' },
  ];
  let activeVoiceName = $derived.by(() => {
    const voiceId = (draft?.voice || detail?.config.voice || detail?.summary.voice || '').trim();
    if (!voiceId) return '';
    const lang = (draft?.lang || detail?.config.lang || detail?.summary.lang || 'b').trim() || 'b';
    return voiceDisplayName(inferVoiceOption(voiceId, meta?.voices || [], lang));
  });
  let studioSummary = $derived(detail ? summarizeStudioRow(detail) : '');
  let isDirty = $derived(
    Boolean(
      detail &&
        draft &&
        audioState?.showVoice &&
        isNarrationSettingsDirty(detail.config, draft)
    )
  );

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, isDirty);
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

  function adoptDetail(updated: BookDetail, reset = false, fromReload = false) {
    if (!fromReload) {
      reloadSeq++;
      loading = false;
    }
    const prev = detail;
    const sameSlug = Boolean(prev && prev.summary.slug === updated.summary.slug);
    detail = updated;
    draft =
      !reset && sameSlug && prev && draft
        ? rebaseNarrationDraft(draft, prev.config, updated.config)
        : draftFromNarrationConfig(updated.config);
    if (!isNarrationSettingsDirty(updated.config, draft)) {
      saveError = '';
    }
    if (reset || !sameSlug) {
      sampleMode = updated.sample_text?.trim() ? 'book' : 'standard';
      customText = updated.sample_text?.trim() || DEFAULT_VOICE_SAMPLE_TEXT;
    }
    if (!pacingInitialized || !sameSlug) {
      pacingOpen = hasNonDefaultPacing(updated.config, meta?.voices || []);
      pacingInitialized = true;
    }
  }

  async function restoreLostFocus(target?: HTMLElement | null) {
    await tick();
    if (!focusIsLost()) return;
    if (target) target.focus({ preventScroll: true });
    else shellRef?.focusHeading();
  }

  export async function reload(resetDraftState = false, forceAttempt = false) {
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
      const d = await api.getBook(reqSlug);
      if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
      offline.setServerReachable(true);
      adoptDetail(d, resetDraftState, true);
      loadError = '';
      notFound = false;

      if (retryingFromError) {
        await tick();
        shellRef?.focusHeading();
      }
    } catch (e: unknown) {
      if (destroyed || seq !== reloadSeq || slug !== reqSlug) return;
      if (e instanceof ApiError && e.status === 404) {
        detail = null;
        draft = null;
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
        e instanceof Error && e.message ? e.message : 'Couldn’t load narration settings.';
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
      detail = null;
      draft = null;
      loadError = '';
      notFound = false;
      saving = false;
      saveError = '';
      voiceSavedHint = false;
      pacingOpen = false;
      pacingInitialized = false;
      choosingChapters = false;
      setupMode = 'ai';
      autoPrep = true;
      compareOpen = false;
      previewCache = {};
      sampleMode = 'standard';
      customText = '';
      void reload(true);
    });
  });

  function handleDiscard() {
    if (!detail || saving) return;
    draft = draftFromNarrationConfig(detail.config);
    saveError = '';
    void restoreLostFocus();
  }

  async function handleSave(opts: { silent?: boolean } = {}): Promise<boolean> {
    if (!detail || !draft || saving) return false;
    const reqSlug = slug;
    const errs = validateNarrationDraft(draft, detail.config);
    if (Object.keys(errs).length > 0) {
      if (!pacingOpen) {
        pacingOpen = true;
        await tick();
      }
      shellRef?.getPageEl()?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
      return false;
    }
    const patch = buildNarrationSettingsPatch(detail.config, draft);
    if (Object.keys(patch).length === 0) return true;

    const prevConfig = detail.config;
    saving = true;
    saveError = '';
    reloadSeq++;
    loading = false;
    try {
      const updated = await api.patchConfig(reqSlug, patch);
      if (destroyed || slug !== reqSlug) return false;
      detail = updated;
      draft = draftFromNarrationConfig(updated.config);
      if (
        !opts.silent &&
        hasVoiceOrSpeedChanged(prevConfig, updated.config) &&
        updated.summary.rendered_chapters > 0
      ) {
        voiceSavedHint = true;
      }
      onOrganizationChanged?.();
      if (!opts.silent) {
        onNotify('Narration settings saved.');
        void restoreLostFocus();
      }
      return true;
    } catch (e: unknown) {
      if (destroyed || slug !== reqSlug) return false;
      const msg =
        e instanceof Error && e.message ? e.message : 'Could not save narration settings.';
      saveError = msg;
      onNotify(msg, true);
      void reload();
      return false;
    } finally {
      if (!destroyed && slug === reqSlug) saving = false;
    }
  }

  async function ensureSavedBeforeRender(): Promise<boolean> {
    if (!isDirty) return true;
    return await handleSave({ silent: true });
  }

  async function handleSyncFromStatus() {
    if (!detail) return;
    const reqSlug = slug;
    try {
      const job = await api.alignBook(reqSlug, {
        narrator: (detail.summary.narrator || '').trim() || undefined,
      });
      if (!destroyed && slug === reqSlug) {
        onJobCreated?.(job);
        onNotify('Syncing audiobook in the background.');
      }
    } catch (e: unknown) {
      if (!destroyed && slug === reqSlug) {
        const msg =
          e instanceof Error && e.message ? e.message : 'Could not start audiobook sync.';
        onNotify(msg, true);
      }
      throw e;
    }
  }

  function handleCachePreview(key: string, entry: VoicePreviewEntry) {
    previewCache = { ...previewCache, [key]: entry };
  }

  /** The server keeps only its newest preview files; forget one that no longer plays so it is made again. */
  function handlePreviewFailed(audioUrl: string) {
    previewCache = Object.fromEntries(
      Object.entries(previewCache).filter(([, entry]) => entry.audio_url !== audioUrl)
    );
  }

  // Choosing chapters hides the save bar; it must not outlive the chapter list.
  $effect(() => {
    if (choosingChapters && audioState && !audioState.showChapters) choosingChapters = false;
  });

  function handleApplyAudition(voice: string, lang: string, speed: number) {
    if (!draft) return;
    draft.voice = voice;
    draft.lang = lang;
    draft.speed = clampVoiceSpeed(speed);
  }

  function handleDetailUpdated(updated: BookDetail) {
    adoptDetail(updated);
    onOrganizationChanged?.();
  }

  async function handleOpenStudio() {
    if (!detail || !audioState || saving) return;
    if (isDirty) {
      const savedOk = await ensureSavedBeforeRender();
      if (!savedOk || destroyed) return;
    }
    onOpenStudio(slug);
  }
</script>

<ManagePageShell
  bind:this={shellRef}
  title={pageTitle}
  {backLabel}
  offlineMessage="You’re offline. Narration settings need the server."
  loadingLabel="Loading narration and audio"
  notFoundTitle="Book not found"
  notFoundMessage="This book is no longer in the library."
  notFoundBackLabel="Back to library"
  notFoundIcon="library"
  errorTitle="Couldn’t load narration settings"
  errorBackLabel={`Back to ${backLabel}`}
  isOffline={offline.isOffline}
  {loading}
  hasData={Boolean(detail && draft && audioState)}
  {notFound}
  {loadError}
  hasBottomBar={isDirty || choosingChapters}
  itemHref={`#/books/${encodeURIComponent(slug)}`}
  itemTitle={detail ? titleParts.main || detail.summary.title : ''}
  itemSubtitle={detail ? titleParts.sub : ''}
  itemMeta={detail ? detail.summary.author || 'Unknown author' : ''}
  {onBack}
  onNotFoundBack={onRemovedToLibrary}
  onRetry={() => void reload(true, true)}
  onOpenItem={() => onOpenBook(slug)}
>
  {#snippet itemMedia()}
    {#if detail}
      <Cover
        src={coverSrc}
        title={titleParts.main || detail.summary.title}
        size="thumb"
        decorative
      />
    {/if}
  {/snippet}

  {#if detail && draft && audioState}
    {#snippet statusSection()}
      <AudioStatus
        {slug}
        detail={detail!}
        state={audioState!}
        {activeJob}
        heading={isFirstTimeSetup ? 'Generate audio' : 'Audio'}
        voiceName={activeVoiceName}
        {isFirstTimeSetup}
        {llmEnabled}
        bind:autoPrep
        hasUnsavedSettings={isDirty}
        {voiceSavedHint}
        onBeforeRender={ensureSavedBeforeRender}
        onReviewPronunciations={audioState!.showStudio ? handleOpenStudio : undefined}
        onSyncAudiobook={handleSyncFromStatus}
        {onJobCreated}
        onRenderStarted={() => {
          voiceSavedHint = false;
        }}
        {onNotify}
      />
    {/snippet}

    {#snippet chaptersSection()}
      {#if audioState!.showChapters}
        <AudioChapters
          {slug}
          detail={detail!}
          state={audioState!}
          bind:choosing={choosingChapters}
          onBeforeRender={ensureSavedBeforeRender}
          onRenderStarted={() => {
            voiceSavedHint = false;
          }}
          {onNotify}
        />
      {/if}
    {/snippet}

    {#snippet voiceAndPacingSection()}
      {#if detail && draft && audioState}
        {#if audioState.showVoice}
          <AudioVoice
            {slug}
            bind:draft
            voices={meta?.voices || []}
            bookSampleText={detail.sample_text || ''}
            bookSampleSource={detail.sample_source || ''}
            bind:sampleMode
            bind:customText
            {previewCache}
            {saving}
            onCachePreview={handleCachePreview}
            onPreviewFailed={handlePreviewFailed}
            onOpenCompare={() => (compareOpen = true)}
          />
        {/if}

        {#if audioState.showPacing}
          <AudioPacing
            bind:draft
            savedConfig={detail.config}
            sharedLexicons={meta?.shared_lexicons || []}
            bind:open={pacingOpen}
            {saving}
            {isDirty}
            onSave={() => void handleSave()}
          />
        {/if}
      {/if}
    {/snippet}

    {#snippet studioSection()}
      {#if audioState!.showStudio}
        <section class="ma-section" aria-labelledby="ma-studio-heading">
          <h2 id="ma-studio-heading" class="ma-section-title">
            {isFirstTimeSetup ? 'Proof pronunciation' : 'Pronunciation and script'}
          </h2>
          <div class="ma-row-wrap">
            <ListRow
              title="Narration studio"
              subtitle={studioSummary}
              disabled={saving}
              onclick={() => void handleOpenStudio()}
            >
              {#snippet trailing()}<Icon name="chevron-right" size="sm" />{/snippet}
            </ListRow>
          </div>
        </section>
      {/if}
    {/snippet}

    {#snippet pairingSection()}
      {#if audioState!.pairingMode !== 'none'}
        <AudioPairing
          {slug}
          bookTitle={titleParts.main || detail!.summary.title}
          detail={detail!}
          state={audioState!}
          {activeJob}
          onUpdated={handleDetailUpdated}
          {onOpenManageAudio}
          {onJobCreated}
          onReload={() => reload(true)}
          {onNotify}
        />
      {/if}
    {/snippet}

    {#if isFirstTimeSetup}
      <div class="ma-mode-bar">
        <RadioList
          legend="Audio source"
          layout="inline"
          options={setupModeOptions}
          value={setupMode}
          onchange={(v) => (setupMode = v as 'ai' | 'audiobook')}
        />
      </div>

      {#if setupMode === 'ai'}
        {#if audioState.showVoice}
          <AudioVoice
            {slug}
            bind:draft
            voices={meta?.voices || []}
            bookSampleText={detail.sample_text || ''}
            bookSampleSource={detail.sample_source || ''}
            bind:sampleMode
            bind:customText
            {previewCache}
            {saving}
            onCachePreview={handleCachePreview}
            onPreviewFailed={handlePreviewFailed}
            onOpenCompare={() => (compareOpen = true)}
          />
        {/if}
        {@render statusSection()}
        {#if audioState.showPacing}
          <AudioPacing
            bind:draft
            savedConfig={detail.config}
            sharedLexicons={meta?.shared_lexicons || []}
            bind:open={pacingOpen}
            {saving}
            {isDirty}
            onSave={() => void handleSave()}
          />
        {/if}
        {@render chaptersSection()}
      {:else}
        {@render pairingSection()}
      {/if}
    {:else if audioState.isImported}
      {@render statusSection()}
      {@render pairingSection()}
      {@render chaptersSection()}
    {:else}
      {@render statusSection()}
      {@render studioSection()}
      {@render chaptersSection()}
      {@render voiceAndPacingSection()}
      {@render pairingSection()}
    {/if}

    {#if isDirty && !choosingChapters}
      <SaveBar
        label="Unsaved changes"
        error={saveError}
        secondaryLabel="Discard"
        primaryLabel={saving ? 'Saving…' : 'Save'}
        primaryBusy={saving}
        onSecondary={handleDiscard}
        onPrimary={() => void handleSave()}
      />
    {/if}

    {#if audioState.showVoice}
      <CompareVoicesDialog
        bind:open={compareOpen}
        {slug}
        bookTitle={titleParts.main || detail.summary.title}
        voices={meta?.voices || []}
        savedVoice={detail.config.voice}
        selectedVoice={draft.voice}
        selectedLang={draft.lang}
        speed={draft.speed}
        bookSampleText={detail.sample_text || ''}
        bookSampleSource={detail.sample_source || ''}
        bind:sampleMode
        bind:customText
        {previewCache}
        onCachePreview={handleCachePreview}
        onPreviewFailed={handlePreviewFailed}
        onApply={handleApplyAudition}
      />
    {/if}
  {/if}
</ManagePageShell>

<style>
  .ma-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ma-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .ma-row-wrap {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ma-mode-bar {
    padding: var(--space-4) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
