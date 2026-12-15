<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import {
    api,
    clampVoiceSpeed,
    fmtDuration,
    voicePreviewKey,
    type VoiceOption,
    type VoicePreviewEntry,
  } from '../../lib/api';
  import { createAudioPreviewPlayer } from '../../lib/audioPreview.svelte';
  import { pushBackLayer } from '../../lib/backStack';
  import {
    accentLabel,
    DEFAULT_VOICE_SAMPLE_TEXT,
    formatSpeedLabel,
    inferVoiceOption,
    voiceDisplayName,
    voiceGender,
  } from '../../lib/manageAudio';
  import { Button, Dialog, Field, Select } from '../../lib/ui';
  import { focusIsLost } from '../../lib/ui/focus';

  type SampleMode = 'book' | 'standard' | 'custom';
  type AccentFilter = 'all' | 'b' | 'a';
  type GenderFilter = 'all' | 'male' | 'female';

  interface Props {
    open?: boolean;
    slug: string;
    bookTitle: string;
    voices: readonly VoiceOption[];
    savedVoice: string;
    selectedVoice: string;
    selectedLang: string;
    speed?: number;
    bookSampleText?: string;
    bookSampleSource?: string;
    sampleMode?: SampleMode;
    customText?: string;
    previewCache?: Record<string, VoicePreviewEntry>;
    onCachePreview: (key: string, entry: VoicePreviewEntry) => void;
    onPreviewFailed?: (audioUrl: string) => void;
    onApply: (voice: string, lang: string, speed: number) => void;
  }

  let {
    open = $bindable(false),
    slug,
    bookTitle,
    voices,
    savedVoice,
    selectedVoice,
    selectedLang,
    speed = 1.0,
    bookSampleText = '',
    bookSampleSource = '',
    sampleMode = $bindable<SampleMode>('standard'),
    customText = $bindable(''),
    previewCache = {},
    onCachePreview,
    onPreviewFailed,
    onApply,
  }: Props = $props();

  const uid = $props.id();
  const speedId = `${uid}-speed`;

  let pickedVoice = $state('');
  let pickedLang = $state('b');
  let modalSpeed = $state(1.0);
  let accentFilter = $state<AccentFilter>('all');
  let genderFilter = $state<GenderFilter>('all');
  let activeEntry = $state<VoicePreviewEntry | null>(null);
  let validationError = $state('');
  let bodyEl = $state<HTMLDivElement | null>(null);

  let wasOpen = false;

  const preview = createAudioPreviewPlayer({
    defaultPlaybackError: 'Could not play voice sample. Try again.',
    defaultBlockedError: 'Playback was blocked by the browser. Tap Preview again.',
    onAudioError: (url) => {
      onPreviewFailed?.(url);
      activeEntry = null;
    },
  });

  let loadingVoiceId = $derived(preview.loadingKey);
  let isPlaying = $derived(Boolean(preview.playingKey));
  let previewError = $derived(validationError || preview.errorMessage);

  onDestroy(() => {
    preview.destroy();
  });

  let allVoices = $derived.by(() => {
    const list = [...voices];
    for (const id of [selectedVoice, savedVoice]) {
      if (id && !list.some((v) => v.id === id)) {
        list.unshift(inferVoiceOption(id, voices, selectedLang));
      }
    }
    return list;
  });

  let britishCount = $derived(allVoices.filter((v) => v.lang === 'b').length);
  let americanCount = $derived(allVoices.filter((v) => v.lang === 'a').length);

  let filteredVoices = $derived.by(() => {
    return allVoices.filter((v) => {
      if (accentFilter !== 'all' && v.lang !== accentFilter) return false;
      if (genderFilter !== 'all' && voiceGender(v) !== genderFilter) return false;
      return true;
    });
  });

  let hasBookSample = $derived(Boolean(bookSampleText.trim()));
  let effectiveSpeed = $derived(clampVoiceSpeed(modalSpeed));
  let sampleIsRaw = $derived(sampleMode === 'standard');
  let activeSampleText = $derived.by(() => {
    if (sampleMode === 'book' && hasBookSample) return bookSampleText.trim();
    if (sampleMode === 'custom') return customText.trim();
    return DEFAULT_VOICE_SAMPLE_TEXT;
  });

  let pickedVoiceOption = $derived(
    inferVoiceOption(pickedVoice || selectedVoice, allVoices, pickedLang || selectedLang)
  );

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

  let accentOptions = $derived([
    { value: 'all', label: `All (${allVoices.length})` },
    { value: 'b', label: `British (${britishCount})` },
    { value: 'a', label: `American (${americanCount})` },
  ]);

  const genderOptions = [
    { value: 'all', label: 'All' },
    { value: 'male', label: 'Male' },
    { value: 'female', label: 'Female' },
  ];

  $effect(() => {
    if (open && !wasOpen) {
      wasOpen = true;
      untrack(() => {
        pickedVoice = selectedVoice;
        pickedLang = selectedLang || inferVoiceOption(selectedVoice, voices).lang;
        modalSpeed = clampVoiceSpeed(speed);
        if (sampleMode === 'book' && !hasBookSample) {
          sampleMode = 'standard';
        }
        if (!customText.trim()) {
          customText = bookSampleText.trim() || DEFAULT_VOICE_SAMPLE_TEXT;
        }
        accentFilter = 'all';
        genderFilter = 'all';
        activeEntry = null;
        validationError = '';
        preview.stop();
        preview.clearError();
      });
    } else if (!open && wasOpen) {
      wasOpen = false;
      preview.stop();
    }
  });

  $effect(() => {
    if (!open) return;
    return pushBackLayer(() => {
      closeDialog();
    });
  });

  function closeDialog() {
    preview.stop();
    open = false;
  }

  function cachedFor(v: VoiceOption): VoicePreviewEntry | undefined {
    const text = activeSampleText;
    if (!text) return undefined;
    const key = voicePreviewKey({
      voice: v.id,
      lang: v.lang,
      speed: effectiveSpeed,
      text,
      raw: sampleIsRaw,
    });
    return previewCache[key];
  }

  function isVoiceActive(v: VoiceOption): boolean {
    if (!activeEntry) return false;
    return (
      activeEntry.voice === v.id &&
      activeEntry.lang === v.lang &&
      Math.abs(activeEntry.speed - effectiveSpeed) < 0.005 &&
      activeEntry.raw === sampleIsRaw &&
      activeEntry.text === activeSampleText
    );
  }

  async function togglePreview(v: VoiceOption) {
    if (loadingVoiceId === v.id) return;
    validationError = '';
    preview.clearError();
    const text = activeSampleText;
    if (!text) {
      validationError = 'Enter sample text to preview a voice.';
      return;
    }
    if (text.length > 1000) {
      validationError = 'Keep sample text under 1,000 characters.';
      return;
    }

    if (isVoiceActive(v) && preview.isPlaying(v.id)) {
      preview.stop();
      return;
    }

    const spd = effectiveSpeed;
    const raw = sampleIsRaw;
    const key = voicePreviewKey({ voice: v.id, lang: v.lang, speed: spd, text, raw });
    const hit = previewCache[key];

    if (hit) {
      activeEntry = hit;
      await preview.playUrl(v.id, hit.audio_url);
      return;
    }

    await preview.play(
      v.id,
      () =>
        api.say(slug, {
          text,
          raw,
          voice: v.id,
          lang: v.lang,
          speed: spd,
        }),
      {
        checkStillActive: () => open,
        onLoaded: (res, isCurrent) => {
          const entry: VoicePreviewEntry = {
            audio_url: res.audio_url,
            duration_ms: res.duration_ms,
            phonemes: res.phonemes,
            voice: v.id,
            lang: v.lang,
            speed: spd,
            text,
            raw,
          };
          onCachePreview(key, entry);
          if (isCurrent) {
            activeEntry = entry;
          }
        },
        formatError: (e) =>
          e instanceof Error && e.message
            ? e.message
            : `Could not preview ${voiceDisplayName(v)}.`,
      }
    );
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

  function pickVoice(v: VoiceOption) {
    pickedVoice = v.id;
    pickedLang = v.lang;
  }

  function applySelection() {
    if (!pickedVoiceOption.id) return;
    const v = pickedVoiceOption;
    preview.stop();
    open = false;
    onApply(v.id, pickedLang || v.lang, effectiveSpeed);
  }
</script>

<div class="cv-sheet-scope">
  <Dialog
    bind:open
    title="Compare voices"
    subtitle={bookTitle}
    placement="end"
    onclose={() => {
      preview.stop();
    }}
  >
  <div class="cv-body" bind:this={bodyEl}>
    <div class="cv-controls">
      <Select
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
          placeholder="Type or paste a passage to hear in each voice…"
          hint={`Book dictionaries apply · ${customText.trim().length} / 1,000`}
          bind:value={customText}
        />
      {:else}
        <p class="cv-quote">“{activeSampleText}”</p>
        {#if sampleMode === 'book' && bookSampleSource}
          <p class="cv-note">From {bookSampleSource}. Book dictionaries apply.</p>
        {/if}
      {/if}

      <div class="cv-speed">
        <div class="cv-speed-head">
          <label class="cv-speed-label" for={speedId}>Speed</label>
          <span class="cv-speed-val">{formatSpeedLabel(effectiveSpeed)}</span>
        </div>
        <div class="cv-speed-row">
          <input
            id={speedId}
            class="cv-range"
            type="range"
            min="0.5"
            max="2.0"
            step="0.05"
            aria-valuetext={formatSpeedLabel(effectiveSpeed)}
            bind:value={modalSpeed}
          />
          {#if Math.abs(effectiveSpeed - 1.0) > 0.005}
            <Button variant="ghost" onclick={() => (modalSpeed = 1.0)}>Reset</Button>
          {/if}
        </div>
      </div>

      <div class="cv-filters">
        <Select label="Accent" bind:value={accentFilter} options={accentOptions} />
        <Select label="Voice type" bind:value={genderFilter} options={genderOptions} />
      </div>
    </div>

    {#if previewError}
      <p class="cv-error" role="alert">{previewError}</p>
    {/if}

    {#if allVoices.length === 0}
      <p class="cv-empty">No voices available.</p>
    {:else if filteredVoices.length === 0}
      <div class="cv-empty-block">
        <p class="cv-empty">No voices match these filters.</p>
        <Button
          variant="ghost"
          onclick={async () => {
            accentFilter = 'all';
            genderFilter = 'all';
            await tick();
            if (focusIsLost()) {
              bodyEl?.querySelector<HTMLElement>('.cv-pick')?.focus({ preventScroll: true });
            }
          }}
        >
          Show all voices
        </Button>
      </div>
    {:else}
      <div class="cv-list">
        {#each filteredVoices as v (v.id)}
          {@const vName = voiceDisplayName(v)}
          {@const vGender = voiceGender(v)}
          {@const cached = cachedFor(v)}
          {@const rowLoading = loadingVoiceId === v.id}
          {@const rowPlaying = isPlaying && isVoiceActive(v)}
          {@const rowPicked = pickedVoice === v.id}
          {@const rowSaved = savedVoice === v.id}
          {@const metaParts = [
            accentLabel(v.lang),
            vGender ? `${vGender[0].toUpperCase()}${vGender.slice(1)}` : '',
            rowSaved ? 'Saved' : '',
            cached && !rowPlaying && !rowLoading ? fmtDuration(cached.duration_ms) : '',
          ].filter(Boolean)}
          {@const stateText = rowLoading
            ? 'Preparing…'
            : rowPlaying
              ? 'Playing'
              : rowPicked
                ? 'Selected'
                : ''}

          <div class={['cv-row', { 'cv-row-picked': rowPicked }]}>
            <button
              type="button"
              class="cv-pick"
              aria-pressed={rowPicked}
              onclick={() => pickVoice(v)}
            >
              <span class="cv-pick-info">
                <span class="cv-name">{vName}</span>
                <span class="cv-meta">{metaParts.join(' · ')}</span>
              </span>
              {#if stateText}
                <span class="cv-state">{stateText}</span>
              {/if}
            </button>
            <div class="cv-row-action">
              <Button
                variant="secondary"
                busy={rowLoading}
                ariaLabel={rowPlaying ? `Stop ${vName}` : `Preview ${vName}`}
                onclick={() => void togglePreview(v)}
              >
                {rowLoading ? 'Preparing…' : rowPlaying ? 'Stop' : 'Preview'}
              </Button>
            </div>
          </div>
        {/each}
      </div>
    {/if}
  </div>

  {#snippet footer()}
    <div class="cv-footer">
      <span class="cv-foot-note">Updates the draft. Save on the page to keep it.</span>
      <div class="cv-foot-actions">
        <Button variant="ghost" onclick={closeDialog}>Cancel</Button>
        <Button
          variant="primary"
          disabled={!pickedVoiceOption.id}
          onclick={applySelection}
        >
          Use this voice
        </Button>
      </div>
    </div>
  {/snippet}
  </Dialog>
</div>

<style>
  .cv-sheet-scope {
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .cv-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .cv-controls {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .cv-quote {
    margin: 0;
    font-family: var(--font-serif);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    display: -webkit-box;
    -webkit-line-clamp: 3;
    line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .cv-note {
    margin: calc(var(--space-2) * -1) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .cv-speed {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .cv-speed-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .cv-speed-label {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .cv-speed-val {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .cv-speed-row {
    display: flex;
    align-items: center;
    gap: var(--space-2);
  }

  .cv-range {
    flex: 1 1 auto;
    min-width: 0;
    height: var(--tap-min);
    margin: 0;
    accent-color: var(--color-ink);
    cursor: pointer;
    touch-action: manipulation;
  }

  .cv-range:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .cv-filters {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--space-3);
  }

  .cv-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .cv-empty-block {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-2);
    padding: var(--space-4) 0;
  }

  .cv-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }

  .cv-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .cv-row {
    display: flex;
    align-items: center;
    gap: var(--space-2);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .cv-row:last-child {
    border-bottom: 0;
  }

  .cv-pick {
    flex: 1 1 auto;
    min-width: 0;
    min-height: var(--tap-min);
    padding: var(--space-1) var(--space-2);
    margin-left: calc(var(--space-2) * -1);
    border: 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--color-ink);
    text-align: left;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    cursor: pointer;
    touch-action: manipulation;
    transition: background var(--duration-press) var(--ease-out);
  }

  .cv-pick:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .cv-pick-info {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .cv-name {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .cv-row-picked .cv-name {
    font-weight: var(--weight-semibold);
  }

  .cv-state {
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    white-space: nowrap;
  }

  .cv-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
    overflow-wrap: break-word;
  }

  .cv-row-action {
    flex-shrink: 0;
  }

  .cv-footer {
    width: 100%;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2) var(--space-3);
  }

  .cv-foot-note {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .cv-foot-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-left: auto;
  }

  @media (min-width: 640px) {
    .cv-filters {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .cv-pick:hover {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .cv-pick {
      transition-duration: 0.01ms;
    }
  }
</style>
