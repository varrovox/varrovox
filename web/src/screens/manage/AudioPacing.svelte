<script lang="ts">
  import { tick } from 'svelte';
  import type { BookConfig, SharedLexiconSummary } from '../../lib/api';
  import { isIMEComposing } from '../../lib/format';
  import {
    formatSpeedLabel,
    PAUSE_FIELDS,
    validateNarrationDraft,
    type NarrationDraft,
  } from '../../lib/manageAudio';
  import { Button, Disclosure, Field, RadioList, ToggleRow, focusIsLost } from '../../lib/ui';

  interface Props {
    draft: NarrationDraft;
    savedConfig: BookConfig;
    sharedLexicons: readonly SharedLexiconSummary[];
    open?: boolean;
    saving?: boolean;
    isDirty?: boolean;
    onSave: () => void;
  }

  let {
    draft = $bindable(),
    savedConfig,
    sharedLexicons,
    open = $bindable(false),
    saving = false,
    isDirty = false,
    onSave,
  }: Props = $props();

  const uid = $props.id();
  const speedId = `${uid}-speed`;
  let speedInputEl = $state<HTMLInputElement | null>(null);

  const accentOptions = [
    { value: 'b', label: 'British' },
    { value: 'a', label: 'American' },
  ];

  let fieldErrors = $derived(validateNarrationDraft(draft, savedConfig));
  let isCustomSpeed = $derived(Math.abs(draft.speed - 1.0) > 0.005);

  function toggleLexicon(name: string, nextChecked: boolean) {
    if (saving) return;
    const cur = draft.lexicons || [];
    if (nextChecked) {
      if (!cur.includes(name)) {
        draft.lexicons = [...cur, name];
      }
    } else {
      draft.lexicons = cur.filter((x) => x !== name);
    }
  }

  async function resetSpeed() {
    draft.speed = 1.0;
    await tick();
    if (focusIsLost()) {
      speedInputEl?.focus({ preventScroll: true });
    }
  }

  function handlePauseKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !isIMEComposing(e) && !saving && isDirty) {
      e.preventDefault();
      onSave();
    }
  }
</script>

<section class="ap-section" aria-label="Pronunciation and pacing">
  <Disclosure label="Pronunciation and pacing" bind:open>
    <div class="ap-body">
      <RadioList
        legend="Accent"
        layout="inline"
        options={accentOptions}
        bind:value={draft.lang}
      />

      <div class="ap-speed">
        <div class="ap-speed-head">
          <label class="ap-group-label" for={speedId}>Speed</label>
          <span class="ap-speed-val">{formatSpeedLabel(draft.speed)}</span>
        </div>
        <div class="ap-speed-row">
          <input
            bind:this={speedInputEl}
            id={speedId}
            class="ap-range"
            type="range"
            min="0.5"
            max="2.0"
            step="0.05"
            disabled={saving}
            aria-valuetext={formatSpeedLabel(draft.speed)}
            bind:value={draft.speed}
          />
          {#if isCustomSpeed}
            <Button variant="ghost" disabled={saving} onclick={() => void resetSpeed()}>
              Reset
            </Button>
          {/if}
        </div>
      </div>

      <div class="ap-group">
        <span class="ap-group-label">Dictionaries</span>
        {#if sharedLexicons.length === 0}
          <p class="ap-empty">No shared dictionaries yet.</p>
        {:else}
          <div class="ap-lex-list">
            {#each sharedLexicons as lx (lx.name)}
              <ToggleRow
                label={lx.name}
                hint={`${lx.count} ${lx.count === 1 ? 'entry' : 'entries'}`}
                checked={draft.lexicons.includes(lx.name)}
                busy={saving}
                onchange={(next) => toggleLexicon(lx.name, next)}
              />
            {/each}
          </div>
        {/if}
      </div>

      <div class="ap-group">
        <span class="ap-group-label">Pauses (seconds)</span>
        <div class="ap-pauses">
          {#each PAUSE_FIELDS as pf (pf.key)}
            <Field
              label={pf.label}
              inputmode="decimal"
              readonly={saving}
              error={fieldErrors[pf.key]}
              bind:value={draft.pauses[pf.key]}
              onkeydown={handlePauseKeydown}
            />
          {/each}
        </div>
      </div>
    </div>
  </Disclosure>
</section>

<style>
  .ap-section {
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ap-body {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
    padding-top: var(--space-2);
  }

  .ap-group {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .ap-group-label {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .ap-speed {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ap-speed-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .ap-speed-val {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
    font-variant-numeric: tabular-nums;
  }

  .ap-speed-row {
    display: flex;
    align-items: center;
    gap: var(--space-2);
  }

  .ap-range {
    flex: 1 1 auto;
    min-width: 0;
    height: var(--tap-min);
    margin: 0;
    accent-color: var(--color-ink);
    cursor: pointer;
    touch-action: manipulation;
  }

  .ap-range:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
  }

  .ap-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .ap-lex-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ap-pauses {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--space-3);
  }

  @media (min-width: 640px) {
    .ap-pauses {
      grid-template-columns: repeat(3, minmax(0, 1fr));
    }
  }
</style>
