<script lang="ts">
  import { tick } from 'svelte';
  import { api, jobKindLabel, type BookDetail, type JobRow } from '../../lib/api';
  import { formatGenerateMissingLabel, type ManageAudioState } from '../../lib/manageAudio';
  import { Button, ConfirmDialog, ProgressBar, ToggleRow, focusIsLost } from '../../lib/ui';

  interface Props {
    slug: string;
    detail: BookDetail;
    state: ManageAudioState;
    activeJob: JobRow | null;
    heading?: string;
    voiceName?: string;
    isFirstTimeSetup?: boolean;
    llmEnabled?: boolean;
    autoPrep?: boolean;
    hasUnsavedSettings?: boolean;
    voiceSavedHint?: boolean;
    onBeforeRender?: () => Promise<boolean>;
    onReviewPronunciations?: () => Promise<void> | void;
    onSyncAudiobook: () => Promise<void>;
    onJobCreated?: (job: JobRow) => void;
    onRenderStarted: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    detail,
    state: audioState,
    activeJob,
    heading = 'Audio',
    voiceName = '',
    isFirstTimeSetup = false,
    llmEnabled = false,
    autoPrep = $bindable(true),
    hasUnsavedSettings = false,
    voiceSavedHint = false,
    onBeforeRender,
    onReviewPronunciations,
    onSyncAudiobook,
    onJobCreated,
    onRenderStarted,
    onNotify,
  }: Props = $props();

  let startingRender = $state(false);
  let startingSync = $state(false);
  let stoppingJob = $state(false);
  let actionError = $state('');
  let regenConfirmOpen = $state(false);
  let headingEl = $state<HTMLHeadingElement | null>(null);
  let refocusOnJobClear = false;
  let hadActiveJob = false;

  $effect(() => {
    void slug;
    startingRender = false;
    startingSync = false;
    stoppingJob = false;
    actionError = '';
    regenConfirmOpen = false;
    refocusOnJobClear = false;
    hadActiveJob = false;
  });

  // Restore focus to the Audio section heading when the active job finishes/cancels and removes Stop.
  $effect(() => {
    const hasJob = Boolean(activeJob);
    if (hadActiveJob && !hasJob) {
      refocusOnJobClear = false;
      void tick().then(() => {
        if (focusIsLost()) {
          headingEl?.focus({ preventScroll: true });
        }
      });
    } else if (refocusOnJobClear && !hasJob) {
      refocusOnJobClear = false;
      void tick().then(() => {
        if (focusIsLost()) {
          headingEl?.focus({ preventScroll: true });
        }
      });
    }
    hadActiveJob = hasJob;
  });

  let jobProgressPct = $derived(
    activeJob ? Math.max(0, Math.min(100, Math.round(activeJob.progress_pct || 0))) : 0
  );
  let jobIndeterminate = $derived(
    Boolean(activeJob && (activeJob.status === 'queued' || jobProgressPct <= 0))
  );
  let jobLabel = $derived(
    activeJob ? activeJob.progress_msg || jobKindLabel(activeJob.kind, true) : ''
  );
  let generateMissingButtonLabel = $derived.by(() => {
    if (isFirstTimeSetup && llmEnabled && autoPrep) {
      return voiceName.trim() ? `Auto-prep & generate with ${voiceName.trim()}` : 'Auto-prep & generate';
    }
    return formatGenerateMissingLabel(
      audioState.unrenderedCount,
      voiceName,
      audioState.renderedChapters > 0,
      audioState.needsExtract
    );
  });
  let showVoiceMetaLine = $derived(
    Boolean(!audioState.isImported && !audioState.needsExtract && voiceName && audioState.renderedChapters > 0)
  );
  let showAutoPrepToggle = $derived(Boolean(isFirstTimeSetup && llmEnabled && !activeJob));

  async function handleGenerateMissing() {
    if (startingRender || activeJob) return;
    const missing = detail.chapters.filter((c) => !c.rendered).map((c) => c.index);
    const wholeBook = audioState.needsExtract || missing.length === detail.chapters.length;
    if (!wholeBook && missing.length === 0) return;
    const useAutoPrep = Boolean(isFirstTimeSetup && llmEnabled && autoPrep && wholeBook);
    startingRender = true;
    actionError = '';
    try {
      if (onBeforeRender) {
        const savedOk = await onBeforeRender();
        if (!savedOk) return;
      }
      const job = await api.startRender(
        slug,
        wholeBook ? undefined : missing,
        false,
        useAutoPrep ? { autoPrep: true } : undefined
      );
      onJobCreated?.(job);
      onRenderStarted();
      onNotify(
        useAutoPrep
          ? 'Checking pronunciations and generating audio in the background.'
          : wholeBook
            ? 'Generating audio for the whole book.'
            : `Generating audio for ${missing.length} remaining chapter${missing.length === 1 ? '' : 's'}.`
      );
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not start audio generation.';
      actionError = msg;
      onNotify(msg, true);
    } finally {
      startingRender = false;
    }
  }

  async function confirmRegenerateAll() {
    actionError = '';
    try {
      if (onBeforeRender) {
        const savedOk = await onBeforeRender();
        if (!savedOk) return;
      }
      const job = await api.startRender(slug, undefined);
      onJobCreated?.(job);
      onRenderStarted();
      onNotify('Generating audio for all chapters.');
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not start audio generation.';
      actionError = msg;
      onNotify(msg, true);
      throw e;
    }
  }

  async function handleSyncClick() {
    if (startingSync || activeJob) return;
    startingSync = true;
    actionError = '';
    try {
      await onSyncAudiobook();
    } catch (e: unknown) {
      actionError =
        e instanceof Error && e.message ? e.message : 'Could not start audiobook sync.';
    } finally {
      startingSync = false;
    }
  }

  async function handleStopJob() {
    if (!activeJob || stoppingJob) return;
    stoppingJob = true;
    actionError = '';
    refocusOnJobClear = true;
    try {
      await api.cancelJob(activeJob.id);
      onNotify('Stopping the job.');
    } catch (e: unknown) {
      refocusOnJobClear = false;
      const msg = e instanceof Error && e.message ? e.message : 'Could not stop the job.';
      actionError = msg;
      onNotify(msg, true);
    } finally {
      stoppingJob = false;
    }
  }
</script>

<section class="as-section" aria-labelledby="ma-audio-heading">
  <h2 id="ma-audio-heading" class="as-heading" tabindex="-1" bind:this={headingEl}>{heading}</h2>

  {#if !isFirstTimeSetup}
    <p class="as-sentence">{audioState.statusSentence}</p>
  {/if}

  {#if showAutoPrepToggle}
    <div class="as-prep-toggle">
      <ToggleRow
        label="Auto-prep pronunciations"
        hint="Scan and apply curated pronunciation fixes automatically before generating"
        bind:checked={autoPrep}
      />
    </div>
  {/if}

  {#if showVoiceMetaLine && !voiceSavedHint}
    <p class="as-hint">
      Voice: {voiceName}{hasUnsavedSettings ? ' (unsaved changes will save when you generate)' : ''}.
    </p>
  {:else if hasUnsavedSettings && !activeJob && audioState.canGenerate}
    <p class="as-hint">Your voice and pacing changes save automatically when you generate.</p>
  {/if}

  {#if voiceSavedHint && audioState.renderedChapters > 0}
    <p class="as-hint">Existing audio keeps the old voice. Generate again to hear the change.</p>
  {/if}

  {#if activeJob}
    <div class="as-job" role="status" aria-live="polite">
      <div class="as-job-head">
        <span class="as-job-msg">{jobLabel}</span>
        {#if !jobIndeterminate}
          <span class="as-job-pct">{jobProgressPct}%</span>
        {/if}
      </div>
      <ProgressBar
        tone="neutral"
        value={jobProgressPct}
        indeterminate={jobIndeterminate}
        label={jobLabel || 'Audio job progress'}
      />
      <div class="as-job-actions">
        <Button variant="ghost" busy={stoppingJob} onclick={() => void handleStopJob()}>
          {stoppingJob ? 'Stopping…' : 'Stop'}
        </Button>
      </div>
    </div>
  {:else if audioState.canGenerateMissing}
    <div class="as-actions">
      <Button variant="primary" busy={startingRender} onclick={() => void handleGenerateMissing()}>
        {startingRender ? 'Starting…' : generateMissingButtonLabel}
      </Button>
      {#if isFirstTimeSetup && onReviewPronunciations}
        <Button
          variant="secondary"
          disabled={startingRender}
          onclick={() => void onReviewPronunciations()}
        >
          Review pronunciations
        </Button>
      {/if}
    </div>
  {:else if audioState.canGenerateAgain}
    <div class="as-actions">
      <Button variant="secondary" onclick={() => (regenConfirmOpen = true)}>
        Generate again
      </Button>
    </div>
  {:else if audioState.canSyncFromStatus}
    <div class="as-actions">
      <Button variant="primary" busy={startingSync} onclick={() => void handleSyncClick()}>
        {startingSync ? 'Starting…' : 'Sync audiobook'}
      </Button>
    </div>
  {/if}

  {#if actionError}
    <p class="as-error" role="alert">{actionError}</p>
  {/if}
</section>

<ConfirmDialog
  bind:open={regenConfirmOpen}
  title={audioState.totalChapters === 1
    ? 'Generate this chapter again?'
    : `Generate all ${audioState.totalChapters} chapters again?`}
  message="Existing audio is replaced chapter by chapter."
  confirmLabel="Generate again"
  onconfirm={confirmRegenerateAll}
/>

<style>
  .as-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .as-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .as-heading:focus {
    outline: none;
  }

  .as-sentence {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink);
  }

  .as-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .as-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .as-prep-toggle {
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .as-job {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-top: var(--space-1);
  }

  .as-job-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .as-job-msg {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    min-width: 0;
    overflow-wrap: break-word;
  }

  .as-job-pct {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .as-job-actions {
    display: flex;
    align-items: center;
  }

  .as-job-actions :global(.vv-btn-ghost) {
    margin-left: calc(var(--space-3) * -1);
  }

  .as-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }
</style>
