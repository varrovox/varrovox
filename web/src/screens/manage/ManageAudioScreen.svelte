<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    bookCoverUrl,
    clampVoiceSpeed,
    type BookDetail,
    type JobRow,
    type ServerMeta,
    type VoicePreviewEntry,
  } from '../../lib/api';
  import { createManageDraftController } from '../../lib/manageDraft.svelte';
  import { offline } from '../../lib/offline.svelte';
  import {
    buildNarrationSettingsPatch,
    computeManageAudioState,
    DEFAULT_VOICE_SAMPLE_TEXT,
    describeAutoPrepProvider,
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
  import { splitDisplayTitle } from '../../lib/format';
  import { Cover, Icon, ListRow, RadioList, focusFirstInvalidField } from '../../lib/ui';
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

  let voiceSavedHint = $state(false);
  let pacingOpen = $state(false);
  let pacingInitialized = false;
  let choosingChapters = $state(false);
  let setupMode = $state<'ai' | 'audiobook'>('ai');
  let autoPrep = $state(true);
  let autoPrepTouched = false;

  // Shared preview sample state & cache between Voice section and CompareVoicesDialog.
  let sampleMode = $state<'book' | 'standard' | 'custom'>('standard');
  let customText = $state('');
  let previewCache = $state<Record<string, VoicePreviewEntry>>({});
  let compareOpen = $state(false);

  let shellRef = $state<ManagePageShell | null>(null);

  const ctrl = createManageDraftController<BookDetail, NarrationDraft>({
    guardScope: 'manage-audio',
    getSlug: () => slug,
    fetchDetail: (s) => api.getBook(s),
    getEntitySlug: (d) => d.summary.slug,
    createDraft: (d) => draftFromNarrationConfig(d.config),
    rebaseDraft: (draft, prev, next) => rebaseNarrationDraft(draft, prev.config, next.config),
    isDirty: (d, draft) => {
      const st = computeManageAudioState(d);
      if (isFirstTimeNarrationSetup(st, findActiveAudioJob(jobs, slug)) && setupMode !== 'ai') {
        return false;
      }
      return st.showVoice && isNarrationSettingsDirty(d.config, draft);
    },
    loadErrorFallback: 'Couldn’t load narration settings.',
    onAdopted: (updated, { reset, sameSlug }) => {
      if (reset || !sameSlug) {
        sampleMode = updated.sample_text?.trim() ? 'book' : 'standard';
        customText = updated.sample_text?.trim() || DEFAULT_VOICE_SAMPLE_TEXT;
      }
      if (!pacingInitialized || !sameSlug) {
        pacingOpen = hasNonDefaultPacing(updated.config, meta?.voices || []);
        pacingInitialized = true;
      }
    },
    onResetForSlug: () => {
      voiceSavedHint = false;
      pacingOpen = false;
      pacingInitialized = false;
      choosingChapters = false;
      setupMode = 'ai';
      autoPrepTouched = false;
      autoPrep = describeAutoPrepProvider(meta?.llm_provider).defaultAutoPrep;
      compareOpen = false;
      previewCache = {};
      sampleMode = 'standard';
      customText = '';
    },
    focusHeading: () => shellRef?.focusHeading(),
  });

  let detail = $derived(ctrl.detail);
  let audioState = $derived(detail ? computeManageAudioState(detail) : null);
  let activeJob = $derived(findActiveAudioJob(jobs, slug));
  let isFirstTimeSetup = $derived(
    audioState ? isFirstTimeNarrationSetup(audioState, activeJob) : false
  );
  let pageTitle = $derived(isFirstTimeSetup ? 'Add audio' : 'Narration and audio');
  let llmEnabled = $derived(Boolean(meta?.llm_enabled));
  let llmProvider = $derived(meta?.llm_provider || '');
  let autoPrepDefault = $derived(describeAutoPrepProvider(llmProvider).defaultAutoPrep);

  $effect(() => {
    const def = autoPrepDefault;
    if (!autoPrepTouched) {
      autoPrep = def;
    }
  });
  const setupModeOptions = [
    { value: 'ai', label: 'AI narration' },
    { value: 'audiobook', label: 'Existing audiobook' },
  ];
  let activeVoiceName = $derived.by(() => {
    const voiceId = (ctrl.draft?.voice || detail?.config.voice || detail?.summary.voice || '').trim();
    if (!voiceId) return '';
    const lang = (ctrl.draft?.lang || detail?.config.lang || detail?.summary.lang || 'b').trim() || 'b';
    return voiceDisplayName(inferVoiceOption(voiceId, meta?.voices || [], lang));
  });
  let studioSummary = $derived(detail ? summarizeStudioRow(detail) : '');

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

  export async function reload(resetDraftState = false, forceAttempt = false) {
    await ctrl.reload(resetDraftState, forceAttempt);
  }

  async function handleSave(opts: { silent?: boolean } = {}): Promise<boolean> {
    if (!detail || !ctrl.draft || ctrl.saving) return false;
    const reqSlug = slug;
    const errs = validateNarrationDraft(ctrl.draft, detail.config);
    if (Object.keys(errs).length > 0) {
      if (!pacingOpen) {
        pacingOpen = true;
        await tick();
      }
      focusFirstInvalidField(shellRef?.getPageEl());
      return false;
    }
    const patch = buildNarrationSettingsPatch(detail.config, ctrl.draft);
    if (Object.keys(patch).length === 0) return true;

    const prevConfig = detail.config;
    ctrl.beginSave();
    try {
      const updated = await api.patchConfig(reqSlug, patch);
      if (ctrl.destroyed || slug !== reqSlug) return false;
      ctrl.adoptDetail(updated, true, false);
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
        void ctrl.restoreLostFocus();
      }
      return true;
    } catch (e: unknown) {
      if (ctrl.destroyed || slug !== reqSlug) return false;
      const msg =
        e instanceof Error && e.message ? e.message : 'Could not save narration settings.';
      ctrl.saveError = msg;
      onNotify(msg, true);
      void reload();
      return false;
    } finally {
      ctrl.finishSave(reqSlug);
    }
  }

  async function ensureSavedBeforeRender(): Promise<boolean> {
    if (!ctrl.isDirty) return true;
    return await handleSave({ silent: true });
  }

  async function handleSyncFromStatus() {
    if (!detail) return;
    const reqSlug = slug;
    try {
      const job = await api.alignBook(reqSlug, {
        narrator: (detail.summary.narrator || '').trim() || undefined,
      });
      if (!ctrl.destroyed && slug === reqSlug) {
        onJobCreated?.(job);
        onNotify('Syncing audiobook in the background.');
      }
    } catch (e: unknown) {
      if (!ctrl.destroyed && slug === reqSlug) {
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
    if (!ctrl.draft) return;
    ctrl.draft.voice = voice;
    ctrl.draft.lang = lang;
    ctrl.draft.speed = clampVoiceSpeed(speed);
  }

  function handleDetailUpdated(updated: BookDetail) {
    ctrl.adoptDetail(updated);
    onOrganizationChanged?.();
  }

  async function handleOpenStudio() {
    if (!detail || !audioState || ctrl.saving) return;
    if (ctrl.isDirty) {
      const savedOk = await ensureSavedBeforeRender();
      if (!savedOk || ctrl.destroyed) return;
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
  loading={ctrl.loading}
  hasData={Boolean(detail && ctrl.draft && audioState)}
  notFound={ctrl.notFound}
  loadError={ctrl.loadError}
  hasBottomBar={ctrl.isDirty || choosingChapters}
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

  {#if detail && ctrl.draft && audioState}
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
        {llmProvider}
        bind:autoPrep
        onAutoPrepTouched={() => {
          autoPrepTouched = true;
        }}
        hasUnsavedSettings={ctrl.isDirty}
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

    {#snippet voiceSection()}
      {#if detail && ctrl.draft && audioState?.showVoice}
        <AudioVoice
          {slug}
          bind:draft={ctrl.draft}
          voices={meta?.voices || []}
          bookSampleText={detail.sample_text || ''}
          bookSampleSource={detail.sample_source || ''}
          bind:sampleMode
          bind:customText
          {previewCache}
          saving={ctrl.saving}
          onCachePreview={handleCachePreview}
          onPreviewFailed={handlePreviewFailed}
          onOpenCompare={() => (compareOpen = true)}
        />
      {/if}
    {/snippet}

    {#snippet pacingSection()}
      {#if detail && ctrl.draft && audioState?.showPacing}
        <AudioPacing
          bind:draft={ctrl.draft}
          savedConfig={detail.config}
          sharedLexicons={meta?.shared_lexicons || []}
          bind:open={pacingOpen}
          saving={ctrl.saving}
          isDirty={ctrl.isDirty}
          onSave={() => void handleSave()}
        />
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
              disabled={ctrl.saving}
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
        {@render voiceSection()}
        {@render statusSection()}
        {@render pacingSection()}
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
      {@render voiceSection()}
      {@render pacingSection()}
      {@render pairingSection()}
    {/if}

    {#if ctrl.isDirty && !choosingChapters}
      <SaveBar
        label="Unsaved changes"
        error={ctrl.saveError}
        secondaryLabel="Discard"
        primaryLabel={ctrl.saving ? 'Saving…' : 'Save'}
        primaryBusy={ctrl.saving}
        onSecondary={() => ctrl.discard()}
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
        selectedVoice={ctrl.draft.voice}
        selectedLang={ctrl.draft.lang}
        speed={ctrl.draft.speed}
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
