<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import { api, type BookDetail } from '../../lib/api';
  import { pushBackLayer } from '../../lib/backStack';
  import { leaveGuard } from '../../lib/leaveGuard';
  import {
    formatChapterAudioState,
    shouldCollapseAudioChapters,
    type ManageAudioState,
  } from '../../lib/manageAudio';
  import { Button, focusIsLost } from '../../lib/ui';
  import SaveBar from '../../shell/SaveBar.svelte';

  interface Props {
    slug: string;
    detail: BookDetail;
    state: ManageAudioState;
    choosing?: boolean;
    onBeforeRender?: () => Promise<boolean>;
    onRenderStarted: () => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    slug,
    detail,
    state: audioState,
    choosing = $bindable(false),
    onBeforeRender,
    onRenderStarted,
    onNotify,
  }: Props = $props();

  let selected = $state<Set<number>>(new Set());
  let expanded = $state(false);
  let starting = $state(false);
  let renderError = $state('');
  let headingEl = $state<HTMLHeadingElement | null>(null);
  let sectionEl = $state<HTMLElement | null>(null);
  let chooseBtnWrapEl = $state<HTMLDivElement | null>(null);

  let shouldCollapse = $derived(
    shouldCollapseAudioChapters(detail.chapters, audioState.isImported, audioState.hasEPUB)
  );
  let listVisible = $derived(!shouldCollapse || expanded);
  const leaveGuardId = leaveGuard.createId('audio-chapters');

  onDestroy(() => {
    leaveGuard.unregister(leaveGuardId);
  });

  $effect(() => {
    leaveGuard.setDirty(leaveGuardId, choosing && selected.size > 0, () => {
      choosing = false;
      selected = new Set();
      renderError = '';
    });
  });

  $effect(() => {
    void slug;
    choosing = false;
    selected = new Set();
    expanded = false;
    starting = false;
    renderError = '';
  });

  // A reload can change the chapter list under a selection; drop what is no longer there.
  $effect(() => {
    const known = new Set(detail.chapters.map((c) => c.index));
    untrack(() => {
      if ([...selected].some((i) => !known.has(i))) {
        selected = new Set([...selected].filter((i) => known.has(i)));
      }
    });
  });

  // Back button exits chapter-choosing mode first.
  $effect(() => {
    if (!choosing) return;
    return pushBackLayer(() => {
      void exitChoosing(true);
    });
  });

  function enterChoosing() {
    choosing = true;
    selected = new Set();
    renderError = '';
    if (shouldCollapse) expanded = true;
    void tick().then(() => {
      sectionEl?.querySelector<HTMLElement>('input[type="checkbox"]')?.focus({ preventScroll: true });
    });
  }

  async function exitChoosing(restoreFocus = false) {
    choosing = false;
    selected = new Set();
    renderError = '';
    if (restoreFocus) {
      await tick();
      if (focusIsLost()) {
        const trigger = chooseBtnWrapEl?.querySelector<HTMLElement>('button');
        if (trigger) {
          trigger.focus({ preventScroll: true });
        } else {
          headingEl?.focus({ preventScroll: true });
        }
      }
    }
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (!choosing || e.key !== 'Escape') return;
    if (document.querySelector('dialog[open]')) return;
    e.preventDefault();
    void exitChoosing(true);
  }

  function toggleChapter(idx: number) {
    const next = new Set(selected);
    if (next.has(idx)) next.delete(idx);
    else next.add(idx);
    selected = next;
  }

  function selectMissing() {
    selected = new Set(detail.chapters.filter((c) => !c.rendered).map((c) => c.index));
  }

  function selectAll() {
    selected = new Set(detail.chapters.map((c) => c.index));
  }

  function clearSelected() {
    selected = new Set();
    void tick().then(() => {
      if (focusIsLost()) {
        sectionEl?.querySelector<HTMLElement>('input[type="checkbox"], button')?.focus({
          preventScroll: true,
        });
      }
    });
  }

  async function handleExpandAll() {
    expanded = true;
    await tick();
    if (focusIsLost()) {
      headingEl?.focus({ preventScroll: true });
    }
  }

  async function handleRenderSelected() {
    const only = Array.from(selected).sort((a, b) => a - b);
    if (only.length === 0 || starting) return;
    starting = true;
    renderError = '';
    try {
      if (onBeforeRender) {
        const savedOk = await onBeforeRender();
        if (!savedOk) return;
      }
      await api.startRender(slug, only);
      onRenderStarted();
      onNotify(`Generating audio for ${only.length} chapter${only.length === 1 ? '' : 's'}.`);
      await exitChoosing(true);
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not start audio generation.';
      renderError = msg;
      onNotify(msg, true);
    } finally {
      starting = false;
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<section class="ac-section" aria-labelledby="ma-chapters-heading" bind:this={sectionEl}>
  <div class="ac-head">
    <div class="ac-title-wrap">
      <h2 id="ma-chapters-heading" class="ac-heading" tabindex="-1" bind:this={headingEl}>
        Chapters
      </h2>
      <span class="ac-count">{detail.chapters.length}</span>
    </div>
    {#if audioState.canChooseChapters && !choosing}
      <div class="ac-head-action" bind:this={chooseBtnWrapEl}>
        <Button variant="ghost" onclick={enterChoosing}>Choose chapters</Button>
      </div>
    {/if}
  </div>

  {#if choosing}
    <div class="ac-picks">
      {#if audioState.unrenderedCount > 0}
        <Button variant="ghost" onclick={selectMissing}>
          Missing audio ({audioState.unrenderedCount})
        </Button>
      {/if}
      <Button variant="ghost" onclick={selectAll}>Select all</Button>
      {#if selected.size > 0}
        <Button variant="ghost" onclick={clearSelected}>Clear</Button>
      {/if}
    </div>
  {/if}

  {#if !listVisible}
    <div class="ac-collapse">
      <Button variant="secondary" onclick={() => void handleExpandAll()}>
        Show all {detail.chapters.length} chapters
      </Button>
    </div>
  {:else}
    <div class="ac-list">
      {#each detail.chapters as ch (ch.file)}
        {@const stateText = formatChapterAudioState(ch, audioState.isImported, audioState.hasEPUB)}
        {@const isChecked = selected.has(ch.index)}

        {#if choosing}
          <label class={['ac-row', 'ac-row-check', { 'ac-row-selected': isChecked }]}>
            <input
              class="ac-chk"
              type="checkbox"
              checked={isChecked}
              onchange={() => toggleChapter(ch.index)}
            />
            <span class="ac-num">{String(ch.index).padStart(2, '0')}</span>
            <span class="ac-title">{ch.title}</span>
            <span class="ac-state">{stateText}</span>
          </label>
        {:else}
          <div class="ac-row">
            <span class="ac-num">{String(ch.index).padStart(2, '0')}</span>
            <span class="ac-title">{ch.title}</span>
            <span class="ac-state">{stateText}</span>
          </div>
        {/if}
      {/each}
    </div>
  {/if}

  {#if choosing}
    <SaveBar
      ariaLabel="Generate chosen chapters"
      label={selected.size === 1 ? '1 chosen' : `${selected.size} chosen`}
      error={renderError}
      secondaryLabel="Cancel"
      primaryLabel={starting
        ? 'Starting…'
        : selected.size === 1
          ? 'Generate 1 chapter'
          : `Generate ${selected.size} chapters`}
      primaryBusy={starting}
      primaryDisabled={selected.size === 0}
      onSecondary={() => void exitChoosing(true)}
      onPrimary={() => void handleRenderSelected()}
    />
  {/if}
</section>

<style>
  .ac-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ac-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .ac-title-wrap {
    display: flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .ac-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .ac-heading:focus {
    outline: none;
  }

  .ac-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .ac-head-action {
    flex-shrink: 0;
  }

  .ac-head-action :global(.vv-btn-ghost) {
    margin-right: calc(var(--space-3) * -1);
  }

  .ac-picks {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-1);
    margin-left: calc(var(--space-3) * -1);
  }

  .ac-collapse {
    display: flex;
    align-items: center;
  }

  .ac-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ac-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ac-row:last-child {
    border-bottom: 0;
  }

  .ac-row-check {
    cursor: pointer;
    touch-action: manipulation;
    user-select: none;
    -webkit-user-select: none;
    -webkit-touch-callout: none;
    transition: background var(--duration-press) var(--ease-out);
  }

  .ac-row-check:has(.ac-chk:focus-visible) {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ac-chk {
    width: var(--space-5);
    height: var(--space-5);
    margin: 0;
    flex-shrink: 0;
    accent-color: var(--color-ink);
    cursor: pointer;
  }

  .ac-num {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
    min-width: var(--space-6);
  }

  .ac-title {
    flex: 1 1 auto;
    min-width: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .ac-row-selected .ac-title {
    font-weight: var(--weight-medium);
  }

  .ac-state {
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    text-align: right;
    font-variant-numeric: tabular-nums;
  }

  @media (hover: hover) and (pointer: fine) {
    .ac-row-check:hover {
      background: var(--color-surface-subtle);
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .ac-row-check {
      transition-duration: 0.01ms;
    }
  }
</style>
