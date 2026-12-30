<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import {
    api,
    clampVoiceSpeed,
    voicePreviewKey,
    type VoiceOption,
    type VoicePreviewEntry,
  } from '../../lib/api';
  import { fmtDuration } from '../../lib/format';
  import { createAudioPreviewPlayer } from '../../lib/audioPreview.svelte';
  import {
    accentLabel,
    DEFAULT_VOICE_SAMPLE_TEXT,
    formatSpeedLabel,
    groupVoicesByAccent,
    inferVoiceOption,
    voiceDisplayName,
    type NarrationDraft,
  } from '../../lib/manageAudio';
  import { Button, Field } from '../../lib/ui';

  type SampleMode = 'book' | 'standard' | 'custom';

  interface Props {
    slug: string;
    draft: NarrationDraft;
    voices: readonly VoiceOption[];
    bookSampleText?: string;
    bookSampleSource?: string;
    sampleMode?: SampleMode;
    customText?: string;
    previewCache: Record<string, VoicePreviewEntry>;
    saving?: boolean;
    onCachePreview: (key: string, entry: VoicePreviewEntry) => void;
    onPreviewFailed?: (audioUrl: string) => void;
    onOpenCompare: () => void;
  }

  let {
    slug,
    draft = $bindable(),
    voices,
    bookSampleText = '',
    bookSampleSource = '',
    sampleMode = $bindable<SampleMode>('standard'),
    customText = $bindable(''),
    previewCache,
    saving = false,
    onCachePreview,
    onPreviewFailed,
    onOpenCompare,
  }: Props = $props();

  let activePreview = $state<VoicePreviewEntry | null>(null);
  let validationError = $state('');

  const preview = createAudioPreviewPlayer({
    defaultLoadError: 'Voice preview failed.',
    defaultPlaybackError: 'Could not play voice preview. Try again.',
    defaultBlockedError: 'Playback was blocked by the browser. Tap Preview again.',
    onAudioError: (url) => {
      onPreviewFailed?.(url);
      activePreview = null;
    },
  });

  let previewBusy = $derived(preview.isLoading('voice'));
  let playing = $derived(preview.isPlaying('voice'));
  let previewError = $derived(validationError || preview.errorMessage);

  function stopPreview() {
    preview.stop();
  }

  onDestroy(() => {
    preview.destroy();
  });

  $effect(() => {
    void slug;
    untrack(() => {
      preview.stop();
      preview.clearError();
      activePreview = null;
      validationError = '';
    });
  });

  let voiceGroups = $derived(groupVoicesByAccent(voices, draft.voice, draft.lang));
  let useOptGroups = $derived(voiceGroups.length > 1 || (voiceGroups.length === 1 && Boolean(voiceGroups[0].lang)));

  let hasBookSample = $derived(Boolean(bookSampleText.trim()));
  let sampleOptions = $derived(
    hasBookSample
      ? [
          { value: 'book', label: 'From this book' },
          { value: 'standard', label: 'Standard passage' },
          { value: 'custom', label: 'Your own text' },
        ]
      : [
          { value: 'standard', label: 'Standard passage' },
          { value: 'custom', label: 'Your own text' },
        ]
  );

  let activeSampleText = $derived.by(() => {
    if (sampleMode === 'book' && hasBookSample) return bookSampleText.trim();
    if (sampleMode === 'custom') return customText.trim();
    return DEFAULT_VOICE_SAMPLE_TEXT;
  });
  let sampleIsRaw = $derived(sampleMode === 'standard');

  let previewMatchesDraft = $derived.by(() => {
    if (!activePreview) return false;
    return (
      activePreview.voice === draft.voice &&
      activePreview.lang === draft.lang &&
      Math.abs(activePreview.speed - clampVoiceSpeed(draft.speed)) < 0.005 &&
      activePreview.raw === sampleIsRaw &&
      activePreview.text === activeSampleText
    );
  });

  function handleVoiceChange(e: Event) {
    const nextId = (e.target as HTMLSelectElement).value;
    draft.voice = nextId;
    const found = voices.find((v) => v.id === nextId);
    if (found?.lang) {
      draft.lang = found.lang;
    }
    validationError = '';
    preview.clearError();
  }

  function handleSampleModeChange(e: Event) {
    const next = (e.target as HTMLSelectElement).value as SampleMode;
    if (next === 'custom' && !customText.trim()) {
      customText = activeSampleText || DEFAULT_VOICE_SAMPLE_TEXT;
    }
    sampleMode = next;
    validationError = '';
    preview.clearError();
  }

  async function handlePreviewClick() {
    if (previewBusy) return;
    validationError = '';
    preview.clearError();

    if (playing && previewMatchesDraft) {
      stopPreview();
      return;
    }

    const text = activeSampleText;
    if (!text) {
      validationError = 'Enter sample text to preview the voice.';
      return;
    }
    if (text.length > 1000) {
      validationError = 'Keep sample text under 1,000 characters.';
      return;
    }

    const voice = draft.voice;
    const lang = draft.lang || 'b';
    const spd = clampVoiceSpeed(draft.speed);
    const raw = sampleIsRaw;
    const key = voicePreviewKey({ voice, lang, speed: spd, text, raw });
    const hit = previewCache[key];

    if (hit) {
      activePreview = hit;
      await preview.playUrl('voice', hit.audio_url);
      return;
    }

    await preview.play(
      'voice',
      () => api.say(slug, { text, raw, voice, lang, speed: spd }),
      {
        onLoaded: (res, isCurrent) => {
          const entry: VoicePreviewEntry = {
            audio_url: res.audio_url,
            duration_ms: res.duration_ms,
            phonemes: res.phonemes,
            voice,
            lang,
            speed: spd,
            text,
            raw,
          };
          onCachePreview(key, entry);
          if (isCurrent) {
            activePreview = entry;
          }
        },
        formatError: (e) => (e instanceof Error && e.message ? e.message : 'Voice preview failed.'),
      }
    );
  }

  function handleCompareClick() {
    stopPreview();
    onOpenCompare();
  }

  let activeVoiceName = $derived(
    activePreview
      ? voiceDisplayName(inferVoiceOption(activePreview.voice, voices, activePreview.lang))
      : ''
  );
</script>

<section class="av-section" aria-labelledby="ma-voice-heading">
  <h2 id="ma-voice-heading" class="av-heading" tabindex="-1">Voice</h2>

  <div class="av-controls">
    <Field
      as="select"
      label="Voice"
      value={draft.voice}
      disabled={saving}
      onchange={handleVoiceChange}
    >
      {#if useOptGroups}
        {#each voiceGroups as grp (grp.lang)}
          <optgroup label={grp.label}>
            {#each grp.voices as v (v.id)}
              <option value={v.id}>{v.label || v.name || v.id}</option>
            {/each}
          </optgroup>
        {/each}
      {:else}
        {#each voiceGroups.flatMap((g) => g.voices) as v (v.id)}
          <option value={v.id}>{v.label || v.name || v.id}</option>
        {/each}
      {/if}
    </Field>

    <Field
      as="select"
      label="Sample"
      value={sampleMode}
      options={sampleOptions}
      onchange={handleSampleModeChange}
    />

    {#if sampleMode === 'custom'}
      <Field
        as="textarea"
        label="Sample text"
        rows={3}
        maxlength={1000}
        placeholder="Enter a passage to hear in this voice…"
        hint={`Book dictionaries apply · ${customText.trim().length} / 1,000`}
        bind:value={customText}
      />
    {:else if sampleMode === 'book' && bookSampleSource}
      <p class="av-hint">From {bookSampleSource}. Book dictionaries apply.</p>
    {/if}

    <div class="av-actions">
      <Button
        variant="secondary"
        busy={previewBusy}
        onclick={() => void handlePreviewClick()}
      >
        {previewBusy ? 'Preparing…' : playing && previewMatchesDraft ? 'Stop' : 'Preview'}
      </Button>
      <Button variant="secondary" onclick={handleCompareClick}>
        Compare voices
      </Button>
    </div>

    {#if activePreview && !previewBusy && playing && previewMatchesDraft}
      <p class="av-playing" role="status">
        Playing {activeVoiceName} · {accentLabel(activePreview.lang)} · {formatSpeedLabel(activePreview.speed)} · {fmtDuration(activePreview.duration_ms)}
      </p>
    {/if}

    {#if previewError}
      <p class="av-error" role="alert">{previewError}</p>
    {/if}
  </div>
</section>

<style>
  .av-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .av-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .av-heading:focus {
    outline: none;
  }

  .av-controls {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .av-hint {
    margin: calc(var(--space-2) * -1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .av-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .av-playing {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .av-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }
</style>
