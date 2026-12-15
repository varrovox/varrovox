<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { api, type LexiconEntry } from '../../lib/api';
  import { createAudioPreviewPlayer } from '../../lib/audioPreview.svelte';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    buildLexiconEntryFromDraft,
    draftFromLexiconEntry,
    extractSentenceWords,
    type PronunciationFixDraft,
  } from '../../lib/studio';
  import {
    Button,
    ConfirmDialog,
    Dialog,
    Field,
    Tabs,
    focusIsLost,
    type TabItem,
  } from '../../lib/ui';
  import PronunciationFixForm from '../studio/PronunciationFixForm.svelte';

  type FixMode = 'lexicon' | 'sentence';

  interface Props {
    open?: boolean;
    slug: string;
    lang: string;
    chapterFile: string;
    chapterIndex: number;
    segId: string;
    displayText: string;
    onSaved: (chapterIndex: number, segId: string, jobId?: string) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    slug,
    lang,
    chapterFile,
    chapterIndex,
    segId,
    displayText,
    onSaved,
    onNotify,
  }: Props = $props();

  const uid = $props.id();
  const wordsLabelId = `${uid}-words-label`;

  const modeTabs: readonly TabItem[] = [
    { id: 'lexicon', label: 'This word, everywhere' },
    { id: 'sentence', label: 'This sentence only' },
  ];

  let mode = $state<FixMode>('lexicon');
  let loadingScript = $state(false);
  let scriptLoadFailed = $state(false);
  let formRef = $state<{ setWord: (word: string) => void } | null>(null);
  let scriptText = $state('');
  let sourceText = $state('');

  let pickedWord = $state('');
  let fixInitialEntry = $state<PronunciationFixDraft>(
    draftFromLexiconEntry(undefined, '', '', 'b', 'book')
  );

  let saving = $state(false);
  let lexiconSaveError = $state('');
  let sentenceSaveError = $state('');
  let skipConfirmOpen = $state(false);
  let backTick = $state(0);

  let destroyed = false;
  let scriptLoadSeq = 0;
  let wasOpen = false;
  let lastSessionKey = '';
  let pendingSkipResult: { chapterIndex: number; segId: string; jobId?: string } | null = null;

  const preview = createAudioPreviewPlayer({
    defaultLoadError: 'Couldn’t make a preview.',
    defaultPlaybackError: 'Couldn’t make a preview.',
    defaultBlockedError: 'Couldn’t play the preview. Try again.',
  });

  onDestroy(() => {
    destroyed = true;
    scriptLoadSeq++;
    preview.destroy();
  });

  // Back button closes the dialog unless a save is running.
  $effect(() => {
    void backTick;
    if (!open) return;
    return pushBackLayer(() => {
      if (saving) {
        backTick++;
        return;
      }
      open = false;
    });
  });

  // Reset form and fetch authoritative chapter script whenever opened or switched to another sentence.
  $effect(() => {
    const isOpen = open;
    const reqSlug = slug;
    const reqLang = lang || 'b';
    const reqChapter = chapterFile;
    const reqSegId = segId;
    const reqDisplay = displayText;
    const sessionKey = `${reqSlug}\0${reqChapter}\0${reqSegId}`;

    untrack(() => {
      if (!isOpen) {
        if (wasOpen) {
          wasOpen = false;
          scriptLoadSeq++;
          loadingScript = false;
          skipConfirmOpen = false;
          pendingSkipResult = null;
          preview.stop();
          preview.clearError();
        }
        return;
      }

      if (wasOpen && sessionKey === lastSessionKey) return;
      wasOpen = true;
      lastSessionKey = sessionKey;

      const seq = ++scriptLoadSeq;
      mode = 'lexicon';
      pickedWord = '';
      lexiconSaveError = '';
      sentenceSaveError = '';
      saving = false;
      skipConfirmOpen = false;
      pendingSkipResult = null;
      scriptText = reqDisplay;
      sourceText = reqDisplay;
      fixInitialEntry = draftFromLexiconEntry(undefined, '', '', reqLang, 'book');
      preview.stop();
      preview.clearError();

      if (reqChapter && reqSegId) {
        loadingScript = true;
        scriptLoadFailed = false;
        api
          .getScript(reqSlug, reqChapter)
          .then((sv) => {
            if (
              destroyed ||
              !open ||
              seq !== scriptLoadSeq ||
              slug !== reqSlug ||
              segId !== reqSegId
            ) {
              return;
            }
            const found = sv.sentences.find((s) => s.seg_id === reqSegId);
            if (found) {
              scriptText = found.script_text || found.source_text;
              sourceText = found.source_text || reqDisplay;
            }
          })
          .catch(() => {
            // Without the saved wording a save would overwrite it blind.
            if (!destroyed && seq === scriptLoadSeq) scriptLoadFailed = true;
          })
          .finally(() => {
            if (!destroyed && seq === scriptLoadSeq) {
              loadingScript = false;
            }
          });
      } else {
        loadingScript = false;
        scriptLoadFailed = false;
      }
    });
  });

  // Shown as prose: emphasis asterisks and link targets are script markup.
  let quoteText = $derived(
    (sourceText || displayText).replace(/\[([^\]]+)\]\([^)]*\)/g, '$1').replace(/\*/g, '')
  );
  let sentenceWords = $derived(extractSentenceWords(sourceText || displayText || scriptText));
  let sentenceDiffers = $derived(
    Boolean(sourceText.trim() && scriptText.trim() !== sourceText.trim())
  );

  let sentencePreparing = $derived(preview.isLoading('qfix-sentence'));
  let sentencePlaying = $derived(preview.isPlaying('qfix-sentence'));
  let sentencePreviewError = $derived(preview.errorFor('qfix-sentence'));

  function pickWord(word: string) {
    if (saving) return;
    pickedWord = word;
    lexiconSaveError = '';
    formRef?.setWord(word);
  }

  function handleDialogClose() {
    preview.stop();
    preview.clearError();
    lexiconSaveError = '';
    sentenceSaveError = '';
    if (!destroyed && focusIsLost()) {
      document.querySelector<HTMLElement>('.r-stage[tabindex="-1"]')?.focus({
        preventScroll: true,
      });
    }
  }

  async function handleHearSentence() {
    if (sentencePreparing) return;
    if (sentencePlaying) {
      preview.stop();
      return;
    }
    const text = scriptText.trim();
    if (!text) return;
    const reqSlug = slug;
    await preview.play('qfix-sentence', () => api.say(reqSlug, { text }), {
      checkStillActive: () => !destroyed && open && slug === reqSlug,
    });
  }

  async function handleSaveLexicon(draft: PronunciationFixDraft) {
    if (saving) return;
    const reqSlug = slug;
    const reqChapterFile = chapterFile;
    const reqChapterIndex = chapterIndex;
    const reqSegId = segId;
    const targetLang = lang || 'b';

    const baseEntry = buildLexiconEntryFromDraft(draft, targetLang);
    const example = (sourceText || displayText).slice(0, 180) || undefined;
    const lexiconEntry: LexiconEntry = {
      ...baseEntry,
      example,
    };

    saving = true;
    lexiconSaveError = '';
    try {
      const res = await api.hotfix(reqSlug, {
        mode: 'lexicon',
        chapter_file: reqChapterFile,
        chapter_index: reqChapterIndex,
        seg_id: reqSegId,
        lexicon_entry: lexiconEntry,
        rerender: true,
      });
      if (destroyed) return;
      open = false;
      onNotify('Fix saved. Updating the audio for this passage…');
      onSaved(reqChapterIndex, reqSegId, res.job?.id);
    } catch (e: unknown) {
      if (!destroyed) {
        lexiconSaveError =
          e instanceof Error && e.message
            ? e.message
            : 'Couldn’t save this fix. Try again.';
      }
    } finally {
      if (!destroyed) {
        saving = false;
      }
    }
  }

  async function handleSaveSentence() {
    if (saving || loadingScript || scriptLoadFailed) return;
    const reqSlug = slug;
    const reqChapterFile = chapterFile;
    const reqChapterIndex = chapterIndex;
    const reqSegId = segId;

    saving = true;
    sentenceSaveError = '';
    try {
      const res = await api.hotfix(reqSlug, {
        mode: 'sentence',
        chapter_file: reqChapterFile,
        chapter_index: reqChapterIndex,
        seg_id: reqSegId,
        text: scriptText,
        rerender: true,
      });
      if (destroyed) return;
      open = false;
      onNotify('Fix saved. Updating the audio for this passage…');
      onSaved(reqChapterIndex, reqSegId, res.job?.id);
    } catch (e: unknown) {
      if (!destroyed) {
        sentenceSaveError =
          e instanceof Error && e.message
            ? e.message
            : 'Couldn’t save this sentence. Try again.';
      }
    } finally {
      if (!destroyed) {
        saving = false;
      }
    }
  }

  async function handleConfirmSkip() {
    const reqSlug = slug;
    const reqChapterFile = chapterFile;
    const reqChapterIndex = chapterIndex;
    const reqSegId = segId;

    saving = true;
    sentenceSaveError = '';
    pendingSkipResult = null;
    try {
      const res = await api.hotfix(reqSlug, {
        mode: 'skip',
        chapter_file: reqChapterFile,
        chapter_index: reqChapterIndex,
        seg_id: reqSegId,
        rerender: true,
      });
      pendingSkipResult = {
        chapterIndex: reqChapterIndex,
        segId: reqSegId,
        jobId: res.job?.id,
      };
    } finally {
      if (!destroyed) {
        saving = false;
      }
    }
  }

  function handleAfterSkipConfirm() {
    const result = pendingSkipResult;
    pendingSkipResult = null;
    if (!result || destroyed) return;
    open = false;
    onNotify('Fix saved. Updating the audio for this passage…');
    onSaved(result.chapterIndex, result.segId, result.jobId);
  }
</script>

<Dialog
  bind:open
  title="Fix this sentence"
  dismissible={!saving}
  onclose={handleDialogClose}
>
  <div class="qf-body">
    {#if quoteText}
      <blockquote class="qf-quote">{quoteText}</blockquote>
    {/if}

    <div class="qf-tabs">
      <Tabs items={modeTabs} bind:value={mode} label="What to fix" idPrefix="qfix" />
    </div>

    <div
      class="qf-panel"
      role="tabpanel"
      id="qfix-panel-lexicon"
      aria-labelledby="qfix-tab-lexicon"
      hidden={mode !== 'lexicon'}
    >
      {#if sentenceWords.length > 0}
        <div class="qf-words-section">
          <p id={wordsLabelId} class="qf-prompt">Tap the word that sounds wrong</p>
          <div class="qf-words" role="group" aria-labelledby={wordsLabelId}>
            {#each sentenceWords as w (w)}
              <button
                type="button"
                class={['qf-word', { 'qf-word-active': pickedWord === w }]}
                aria-pressed={pickedWord === w}
                disabled={saving}
                onclick={() => pickWord(w)}
              >
                {w}
              </button>
            {/each}
          </div>
        </div>
      {/if}

      <PronunciationFixForm
        bind:this={formRef}
        {slug}
        lang={lang || 'b'}
        initialEntry={fixInitialEntry}
        showTarget={false}
        showExample={false}
        autofocusWord={false}
        exampleFallback={quoteText}
        submitLabel="Save and update audio"
        {saving}
        error={lexiconSaveError}
        {preview}
        previewKey="qfix-lexicon"
        onSave={handleSaveLexicon}
      />
    </div>

    <div
      class="qf-panel"
      role="tabpanel"
      id="qfix-panel-sentence"
      aria-labelledby="qfix-tab-sentence"
      hidden={mode !== 'sentence'}
    >
      <div class="qf-sentence-form">
        <Field
          as="textarea"
          label="Spoken sentence"
          rows={3}
          hint={loadingScript
            ? 'Loading sentence…'
            : scriptLoadFailed
              ? 'Couldn’t load this sentence. Close and try again.'
              : 'You can use [word](/phonemes/) inline.'}
          disabled={loadingScript || scriptLoadFailed}
          readonly={saving}
          bind:value={scriptText}
          oninput={() => {
            if (sentenceSaveError) sentenceSaveError = '';
          }}
        />

        {#if sentenceDiffers}
          <p class="qf-original">Original: {sourceText}</p>
        {/if}

        {#if sentencePlaying}
          <p class="qf-playing" role="status">
            <span>Playing</span>
            {#if preview.activePhonemes}
              <span class="qf-phonemes" dir="ltr">{preview.activePhonemes}</span>
            {/if}
          </p>
        {/if}

        {#if sentencePreviewError}
          <p class="qf-error" role="alert">{sentencePreviewError}</p>
        {/if}

        {#if sentenceSaveError}
          <p class="qf-error" role="alert">{sentenceSaveError}</p>
        {/if}

        <div class="qf-actions">
          <Button
            variant="secondary"
            busy={sentencePreparing}
            disabled={saving || loadingScript || !scriptText.trim()}
            onclick={() => void handleHearSentence()}
          >
            {sentencePreparing ? 'Preparing…' : sentencePlaying ? 'Stop' : 'Hear it'}
          </Button>
          <Button
            variant="primary"
            busy={saving}
            disabled={loadingScript || scriptLoadFailed}
            onclick={() => void handleSaveSentence()}
          >
            {saving ? 'Saving…' : 'Save and update audio'}
          </Button>
        </div>

        <div class="qf-skip">
          <div class="qf-skip-btn">
            <Button
              variant="ghost"
              disabled={saving || loadingScript}
              onclick={() => (skipConfirmOpen = true)}
            >
              Leave this sentence out of the audio
            </Button>
          </div>
        </div>
      </div>
    </div>
  </div>
</Dialog>

<ConfirmDialog
  bind:open={skipConfirmOpen}
  title="Leave this sentence out of the audio?"
  message="The narrator will skip this sentence. You can include it again later in Narration studio."
  confirmLabel="Leave out"
  onconfirm={handleConfirmSkip}
  onafterconfirm={handleAfterSkipConfirm}
/>

<style>
  .qf-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    min-width: 0;
  }

  .qf-quote {
    margin: 0;
    padding-left: var(--space-3);
    border-left: var(--border-indicator) solid var(--color-line-strong);
    font-family: var(--font-serif);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .qf-tabs {
    min-width: 0;
  }

  .qf-panel {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    min-width: 0;
  }

  .qf-panel[hidden] {
    display: none;
  }

  .qf-words-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    padding-bottom: var(--space-2);
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .qf-prompt {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .qf-words {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    column-gap: var(--space-2);
    row-gap: 0;
    margin-left: calc(var(--space-1) * -1);
  }

  .qf-word {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: var(--tap-min);
    min-height: var(--tap-min);
    max-width: 100%;
    padding: 0 var(--space-1);
    border: 0;
    background: transparent;
    color: var(--color-ink-secondary);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-regular);
    line-height: var(--leading-snug);
    overflow-wrap: anywhere;
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: color var(--duration-press) var(--ease-out);
  }

  .qf-word-active {
    color: var(--color-ink);
    font-weight: var(--weight-semibold);
  }

  .qf-word-active::after {
    content: '';
    position: absolute;
    left: var(--space-1);
    right: var(--space-1);
    bottom: var(--space-2);
    height: var(--border-indicator);
    background: var(--color-ink);
  }

  .qf-word:disabled {
    opacity: var(--opacity-disabled);
    cursor: not-allowed;
  }

  .qf-word:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: calc(var(--focus-offset) * -1);
    border-radius: var(--radius-sm);
  }

  .qf-sentence-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    min-width: 0;
  }

  .qf-original {
    margin: 0;
    padding-left: var(--space-3);
    border-left: var(--border-indicator) solid var(--color-line-strong);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .qf-playing {
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .qf-phonemes {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink);
    user-select: text;
    -webkit-user-select: text;
    overflow-wrap: anywhere;
  }

  .qf-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .qf-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .qf-skip {
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .qf-skip-btn {
    margin-left: calc(var(--space-3) * -1);
  }

  @media (hover: hover) and (pointer: fine) {
    .qf-word:hover:not(:disabled):not(.qf-word-active) {
      color: var(--color-ink);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .qf-word {
      transition-duration: 0.01ms;
    }
  }
</style>
