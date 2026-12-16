<script lang="ts">
  import { tick, untrack } from 'svelte';
  import { api, type SharedLexiconSummary } from '../../lib/api';
  import { isIMEComposing } from '../../lib/format';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import {
    buildAppliesToOptions,
    buildSayOverrideFromDraft,
    validatePronunciationFixDraft,
    type PronunciationFixDraft,
  } from '../../lib/studio';
  import {
    Button,
    Disclosure,
    Field,
    ToggleRow,
    focusFirstInvalidField,
  } from '../../lib/ui';

  interface Props {
    slug: string;
    lang?: string;
    initialEntry: PronunciationFixDraft;
    sharedLexicons?: readonly SharedLexiconSummary[];
    showTarget?: boolean;
    showExample?: boolean;
    /** Off where the keyboard would cover what the form sits under. */
    autofocusWord?: boolean;
    exampleFallback?: string;
    submitLabel?: string;
    saving?: boolean;
    error?: string;
    preview: AudioPreviewController;
    previewKey?: string;
    onSave: (draft: PronunciationFixDraft) => void | Promise<void>;
    onCancel?: () => void;
  }

  let {
    slug,
    lang = 'b',
    initialEntry,
    sharedLexicons = [],
    showTarget = true,
    showExample = true,
    autofocusWord = true,
    exampleFallback = '',
    submitLabel = 'Save fix',
    saving = false,
    error = '',
    preview,
    previewKey = 'fix-form',
    onSave,
    onCancel,
  }: Props = $props();

  let draft = $state<PronunciationFixDraft>({
    ...untrack(() => initialEntry),
  });
  let phoneticOpen = $state(
    Boolean(untrack(() => initialEntry.ipa || initialEntry.ph))
  );
  let validationError = $state('');
  let invalidField = $state<'' | 'word' | 'respell'>('');
  let formEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    const next = initialEntry;
    untrack(() => {
      draft = { ...next };
      phoneticOpen = Boolean(next.ipa || next.ph);
      validationError = '';
      invalidField = '';
      preview.clearError();
    });
  });

  /** Changes the word and keeps whatever else has been typed. */
  export function setWord(word: string) {
    draft.word = word;
    validationError = '';
  }

  let appliesToOptions = $derived(buildAppliesToOptions(sharedLexicons));
  let ipaLabel = $derived(
    lang === 'a' ? 'IPA (American)' : 'IPA (British)'
  );
  let displayError = $derived(validationError || error);

  let isPreparing = $derived(preview.isLoading(previewKey));
  let isPlaying = $derived(preview.isPlaying(previewKey));
  let previewError = $derived(preview.errorFor(previewKey));
  let hearText = $derived((draft.example || exampleFallback || draft.word).trim());

  async function handleHear() {
    if (isPreparing) return;
    if (isPlaying) {
      preview.stop();
      return;
    }
    const text = hearText;
    if (!text) return;
    const override = buildSayOverrideFromDraft(draft, lang);
    await preview.play(previewKey, () => api.say(slug, { text, raw: false, override }));
  }

  async function handleSubmit() {
    if (saving) return;
    const check = validatePronunciationFixDraft(draft);
    if (!check.ok) {
      validationError = check.error;
      invalidField = !draft.word.trim() ? 'word' : 'respell';
      await tick();
      focusFirstInvalidField(formEl, 'input');
      return;
    }
    validationError = '';
    invalidField = '';
    await onSave({ ...draft });
  }

  function submitOnEnter(e: KeyboardEvent) {
    if (e.key === 'Enter' && !isIMEComposing(e)) {
      e.preventDefault();
      void handleSubmit();
    }
  }
</script>

<div class="pf-form" bind:this={formEl}>
  {#if showTarget}
    <Field
      as="select"
      label="Applies to"
      options={appliesToOptions}
      disabled={saving}
      bind:value={draft.target}
    />
  {/if}

  <div data-invalid={invalidField === 'word' ? 'true' : undefined}>
    <Field
      label="Word or phrase"
      placeholder="e.g. Nicklaus"
      required
      autofocus={autofocusWord}
      readonly={saving}
      bind:value={draft.word}
      oninput={() => {
        if (validationError) validationError = '';
        if (invalidField) invalidField = '';
      }}
      onkeydown={submitOnEnter}
    />
  </div>

  <div class="pf-row">
    <div data-invalid={invalidField === 'respell' ? 'true' : undefined}>
      <Field
        label="Sounds like"
        placeholder="e.g. NICK-lus"
        readonly={saving}
        bind:value={draft.respell}
        oninput={() => {
          if (validationError) validationError = '';
          if (invalidField) invalidField = '';
        }}
        onkeydown={submitOnEnter}
      />
    </div>
    <Field
      label="Or say instead"
      placeholder="e.g. Junior"
      readonly={saving}
      bind:value={draft.say}
      oninput={() => {
        if (validationError) validationError = '';
      }}
      onkeydown={submitOnEnter}
    />
  </div>

  <div class="pf-disclosure">
    <Disclosure label="Phonetic spelling" bind:open={phoneticOpen}>
      <div class="pf-phonetics" dir="ltr">
        <Field
          label={ipaLabel}
          placeholder="e.g. ˈnɪkləs"
          mono
          readonly={saving}
          bind:value={draft.ipa}
          oninput={() => {
            if (validationError) validationError = '';
          }}
          onkeydown={submitOnEnter}
        />
        <Field
          label="Direct phonemes"
          placeholder="e.g. nˈɪkləs"
          hint="Overrides IPA when set."
          mono
          readonly={saving}
          bind:value={draft.ph}
          oninput={() => {
            if (validationError) validationError = '';
          }}
          onkeydown={submitOnEnter}
        />
      </div>
    </Disclosure>
  </div>

  {#if showExample}
    <Field
      label="Example sentence"
      placeholder="I played with Jack Nicklaus."
      readonly={saving}
      bind:value={draft.example}
      onkeydown={submitOnEnter}
    />
  {/if}

  <div class="pf-toggle">
    <ToggleRow
      label="Match capital letters exactly"
      disabled={saving}
      bind:checked={draft.caseSensitive}
    />
  </div>

  {#if isPlaying}
    <p class="pf-playing" role="status">
      <span>Playing</span>
      {#if preview.activePhonemes}
        <span class="pf-phonemes" dir="ltr">{preview.activePhonemes}</span>
      {/if}
    </p>
  {/if}

  {#if previewError}
    <p class="pf-error" role="alert">{previewError}</p>
  {/if}

  {#if displayError}
    <p class="pf-error" role="alert">{displayError}</p>
  {/if}

  <div class="pf-actions">
    <Button
      variant="secondary"
      busy={isPreparing}
      disabled={saving || !hearText}
      onclick={() => void handleHear()}
    >
      {isPreparing ? 'Preparing…' : isPlaying ? 'Stop' : 'Hear it'}
    </Button>

    <div class="pf-actions-end">
      {#if onCancel}
        <Button variant="ghost" disabled={saving} onclick={onCancel}>Cancel</Button>
      {/if}
      <Button variant="primary" busy={saving} onclick={() => void handleSubmit()}>
        {saving ? 'Saving…' : submitLabel}
      </Button>
    </div>
  </div>
</div>

<style>
  .pf-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .pf-row {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--space-4);
  }

  .pf-disclosure {
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .pf-phonetics {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-3);
  }

  .pf-toggle {
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .pf-playing {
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

  .pf-phonemes {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink);
    user-select: text;
    -webkit-user-select: text;
    overflow-wrap: anywhere;
  }

  .pf-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
  }

  .pf-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .pf-actions-end {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-left: auto;
  }

  @media (min-width: 640px) {
    .pf-row {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
</style>
