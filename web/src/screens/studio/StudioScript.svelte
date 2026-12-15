<script lang="ts">
  import { onDestroy, tick } from 'svelte';
  import type { ChapterScriptView, ChapterStatus, ScriptSentence } from '../../lib/api';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import {
    countScriptStates,
    filterScriptSentences,
    sliceStudioWindow,
    STUDIO_PAGE_SIZE,
    type ScriptFilterMode,
  } from '../../lib/studio';
  import {
    Button,
    ConfirmDialog,
    Field,
    IconButton,
    RadioList,
    Select,
    type RadioOption,
  } from '../../lib/ui';

  interface Props {
    chapters: readonly ChapterStatus[];
    activeChapter: string;
    scriptView: ChapterScriptView | null;
    loading?: boolean;
    preview: AudioPreviewController;
    onListen: (key: string, text: string) => void;
    onSaveEdit: (segId: string, nextText: string) => Promise<boolean>;
    onRestoreSentence: (segId: string) => Promise<boolean>;
    onSkipSentence: (segId: string) => Promise<boolean>;
    onDirtyChange?: (dirty: boolean) => void;
  }

  let {
    chapters,
    activeChapter = $bindable(''),
    scriptView,
    loading = false,
    preview,
    onListen,
    onSaveEdit,
    onRestoreSentence,
    onSkipSentence,
    onDirtyChange,
  }: Props = $props();

  let filterMode = $state<ScriptFilterMode>('all');
  let query = $state('');
  let expanded = $state(false);
  let editingSegId = $state<string | null>(null);
  let editingText = $state('');
  let editingOriginalText = $state('');
  let busySegId = $state('');
  let listEl = $state<HTMLDivElement | null>(null);
  let searchWrapEl = $state<HTMLDivElement | null>(null);
  let selectedChapter = $state('');

  type PendingDiscardAction =
    | { kind: 'chapter'; chapterFile: string }
    | { kind: 'sentence'; sentence: ScriptSentence };
  let pendingDiscardAction = $state<PendingDiscardAction | null>(null);
  let discardConfirmOpen = $state(false);

  let hasDirtyEdit = $derived(Boolean(editingSegId && editingText !== editingOriginalText));

  $effect(() => {
    onDirtyChange?.(hasDirtyEdit);
  });

  onDestroy(() => {
    onDirtyChange?.(false);
  });

  $effect(() => {
    selectedChapter = activeChapter;
  });

  async function clearSearch() {
    query = '';
    await tick();
    searchWrapEl?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true });
  }

  async function resetFilters() {
    filterMode = 'all';
    query = '';
    await tick();
    searchWrapEl?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true });
  }

  $effect(() => {
    void activeChapter;
    expanded = false;
    editingSegId = null;
    editingText = '';
    editingOriginalText = '';
    busySegId = '';
  });

  $effect(() => {
    void filterMode;
    void query;
    expanded = false;
  });

  let chapterOptions = $derived(
    chapters.map((ch) => ({
      value: ch.file,
      label: `${String(ch.index).padStart(2, '0')} · ${ch.title}`,
    }))
  );

  let sentences = $derived(scriptView?.sentences || []);
  let counts = $derived(countScriptStates(sentences));
  let modeOptions = $derived<RadioOption[]>([
    { value: 'all', label: 'All', count: counts.all },
    { value: 'edited', label: 'Edited', count: counts.edited },
    { value: 'skipped', label: 'Skipped', count: counts.skipped },
  ]);

  let filtered = $derived(filterScriptSentences(sentences, filterMode, query));
  let windowed = $derived(sliceStudioWindow(filtered, expanded, STUDIO_PAGE_SIZE));

  export function getActiveEdit(): { segId: string; chapterFile: string; dirty: boolean } | null {
    if (!editingSegId) return null;
    return {
      segId: editingSegId,
      chapterFile: activeChapter,
      dirty: editingText !== editingOriginalText,
    };
  }

  export function discardActiveEdit(): void {
    editingSegId = null;
    editingText = '';
    editingOriginalText = '';
  }

  export async function focusAndEditSentence(segId: string) {
    filterMode = 'all';
    query = '';
    const all = scriptView?.sentences || [];
    const idx = all.findIndex((s) => s.seg_id === segId);
    if (idx >= STUDIO_PAGE_SIZE) {
      expanded = true;
    }
    const target = idx >= 0 ? all[idx] : null;
    if (target && !target.skipped) {
      if (editingSegId !== segId) {
        const baseline = target.script_text || target.source_text;
        editingSegId = segId;
        editingText = baseline;
        editingOriginalText = baseline;
      }
    } else {
      editingSegId = null;
      editingText = '';
      editingOriginalText = '';
    }
    await tick();
    const row = document.getElementById(`seg-${segId}`);
    if (row) {
      row.scrollIntoView({ block: 'center', inline: 'nearest' });
      const textarea = row.querySelector<HTMLTextAreaElement>('textarea');
      if (textarea) {
        textarea.focus({ preventScroll: true });
      } else {
        row.focus({ preventScroll: true });
      }
    }
  }

  async function applyStartEdit(s: ScriptSentence) {
    if (!s.seg_id) return;
    const baseline = s.script_text || s.source_text;
    editingSegId = s.seg_id;
    editingText = baseline;
    editingOriginalText = baseline;
    await tick();
    const row = document.getElementById(`seg-${s.seg_id}`);
    row?.querySelector<HTMLTextAreaElement>('textarea')?.focus({ preventScroll: true });
  }

  async function startEdit(s: ScriptSentence) {
    if (!s.seg_id || busySegId) return;
    if (hasDirtyEdit && editingSegId !== s.seg_id) {
      pendingDiscardAction = { kind: 'sentence', sentence: s };
      discardConfirmOpen = true;
      return;
    }
    await applyStartEdit(s);
  }

  function handleChapterSelect(e: Event) {
    const sel = e.currentTarget as HTMLSelectElement;
    const next = sel.value;
    if (next === activeChapter) return;
    if (hasDirtyEdit) {
      selectedChapter = activeChapter;
      sel.value = activeChapter;
      pendingDiscardAction = { kind: 'chapter', chapterFile: next };
      discardConfirmOpen = true;
      return;
    }
    activeChapter = next;
  }

  function handleConfirmDiscard() {
    const action = pendingDiscardAction;
    pendingDiscardAction = null;
    editingSegId = null;
    editingText = '';
    editingOriginalText = '';
    if (!action) return;
    if (action.kind === 'chapter') {
      activeChapter = action.chapterFile;
      selectedChapter = action.chapterFile;
    } else {
      void applyStartEdit(action.sentence);
    }
  }

  async function cancelEdit(segId: string) {
    editingSegId = null;
    editingText = '';
    editingOriginalText = '';
    await tick();
    const row = document.getElementById(`seg-${segId}`);
    const editBtn = Array.from(row?.querySelectorAll<HTMLButtonElement>('button') || []).find(
      (b) => b.textContent?.trim() === 'Edit'
    );
    (editBtn ?? row)?.focus({ preventScroll: true });
  }

  async function handleSave(segId: string) {
    if (busySegId) return;
    busySegId = segId;
    try {
      const ok = await onSaveEdit(segId, editingText);
      if (ok) {
        editingSegId = null;
        editingText = '';
        editingOriginalText = '';
        await tick();
        const row = document.getElementById(`seg-${segId}`);
        const editBtn = Array.from(row?.querySelectorAll<HTMLButtonElement>('button') || []).find(
          (b) => b.textContent?.trim() === 'Edit'
        );
        (editBtn ?? row)?.focus({ preventScroll: true });
      }
    } finally {
      busySegId = '';
    }
  }

  async function handleRestore(segId: string) {
    if (busySegId) return;
    busySegId = segId;
    try {
      const ok = await onRestoreSentence(segId);
      if (ok) {
        if (editingSegId === segId) {
          editingSegId = null;
          editingText = '';
          editingOriginalText = '';
        }
        await tick();
        const row = document.getElementById(`seg-${segId}`);
        const firstBtn = row?.querySelector<HTMLButtonElement>('button');
        (firstBtn ?? row)?.focus({ preventScroll: true });
      }
    } finally {
      busySegId = '';
    }
  }

  async function handleSkip(segId: string) {
    if (busySegId) return;
    busySegId = segId;
    try {
      const ok = await onSkipSentence(segId);
      if (ok) {
        if (editingSegId === segId) {
          editingSegId = null;
          editingText = '';
          editingOriginalText = '';
        }
        await tick();
        const row = document.getElementById(`seg-${segId}`);
        const firstBtn = row?.querySelector<HTMLButtonElement>('button');
        (firstBtn ?? row)?.focus({ preventScroll: true });
      }
    } finally {
      busySegId = '';
    }
  }
</script>

{#if chapters.length === 0}
  <p class="ss-copy ss-pad">This book has no chapter scripts yet.</p>
{:else}
  <div class="ss-controls">
    <Select
      label="Chapter"
      options={chapterOptions}
      bind:value={selectedChapter}
      onchange={handleChapterSelect}
    />

    <RadioList
      legend="Show"
      layout="inline"
      options={modeOptions}
      value={filterMode}
      onchange={(v) => (filterMode = v as ScriptFilterMode)}
    />

    <div class={['ss-search', { 'ss-search-clearable': Boolean(query) }]} bind:this={searchWrapEl}>
      <Field
        label="Search sentences"
        hideLabel
        type="search"
        inputmode="search"
        leadingIcon="search"
        placeholder="Search sentence or ID"
        bind:value={query}
      />
      {#if query}
        <span class="ss-clear-btn">
          <IconButton icon="x" label="Clear search" variant="ghost" onclick={() => void clearSearch()} />
        </span>
      {/if}
    </div>
  </div>

  {#if loading && !scriptView}
    <p class="ss-copy ss-pad" role="status">Loading chapter script…</p>
  {:else if filtered.length === 0}
    <div class="ss-empty">
      <p class="ss-copy">
        {query.trim() || filterMode !== 'all'
          ? 'No matching sentences in this chapter.'
          : 'No sentences in this chapter.'}
      </p>
      {#if query.trim() || filterMode !== 'all'}
        <Button variant="ghost" onclick={() => void resetFilters()}>
          Show all sentences
        </Button>
      {/if}
    </div>
  {:else}
    <div class="ss-list" bind:this={listEl}>
      {#each windowed.visible as s, idx (`${s.seg_id}:${idx}`)}
        {@const key = `script:${activeChapter}:${s.seg_id || idx}`}
        {@const isLoading = preview.isLoading(key)}
        {@const isPlaying = preview.isPlaying(key)}
        {@const previewErr = preview.errorFor(key)}
        {@const rowBusy = Boolean(s.seg_id && busySegId === s.seg_id)}
        {@const stateLabel = s.skipped ? 'Skipped' : s.modified ? 'Edited' : ''}
        <div
          id={s.seg_id ? `seg-${s.seg_id}` : undefined}
          tabindex="-1"
          class={['ss-row', { 'ss-row-skipped': s.skipped }]}
        >
          <div class="ss-meta">
            <span class="ss-seg-id" dir="ltr">{s.seg_id || 'Spoken only'}</span>
            {#if stateLabel}
              <span class={['ss-state', { 'ss-state-edited': s.modified && !s.skipped }]}>
                {stateLabel}
              </span>
            {/if}
          </div>

          {#if s.seg_id && editingSegId === s.seg_id}
            <div class="ss-editor">
              <Field
                as="textarea"
                label="Spoken sentence"
                rows={3}
                readonly={rowBusy}
                bind:value={editingText}
              />
              {#if s.source_text}
                <p class="ss-original">Original: {s.source_text}</p>
              {/if}
              <div class="ss-edit-actions">
                <Button variant="primary" busy={rowBusy} onclick={() => void handleSave(s.seg_id)}>
                  Save
                </Button>
                <Button
                  variant="ghost"
                  disabled={rowBusy}
                  onclick={() => void cancelEdit(s.seg_id)}
                >
                  Cancel
                </Button>
              </div>
            </div>
          {:else}
            <p class={['ss-text', { 'ss-text-skipped': s.skipped }]}>
              {s.skipped ? s.source_text : s.script_text}
            </p>
            {#if s.modified && !s.skipped && s.source_text}
              <p class="ss-original">Original: {s.source_text}</p>
            {/if}

            {#if isPlaying}
              <p class="ss-playing" role="status">Playing</p>
            {/if}
            {#if previewErr}
              <p class="ss-error" role="alert">{previewErr}</p>
            {/if}

            <div class="ss-actions">
              {#if !s.skipped}
                <Button
                  variant="ghost"
                  busy={isLoading}
                  ariaLabel={isPlaying
                    ? `Stop ${s.seg_id || 'sentence'}`
                    : `Listen to ${s.seg_id || 'sentence'}`}
                  onclick={() => {
                    if (isPlaying) preview.stop();
                    else onListen(key, s.script_text);
                  }}
                >
                  {isLoading ? 'Preparing…' : isPlaying ? 'Stop' : 'Listen'}
                </Button>
              {/if}

              {#if s.seg_id}
                {#if !s.skipped}
                  <Button variant="ghost" disabled={rowBusy} onclick={() => void startEdit(s)}>
                    Edit
                  </Button>
                {/if}
                {#if s.modified && !s.skipped}
                  <Button
                    variant="ghost"
                    busy={rowBusy}
                    onclick={() => void handleRestore(s.seg_id)}
                  >
                    Restore the original
                  </Button>
                {/if}
                <Button
                  variant="ghost"
                  busy={rowBusy}
                  onclick={() =>
                    s.skipped ? void handleRestore(s.seg_id) : void handleSkip(s.seg_id)}
                >
                  {s.skipped ? 'Include again' : 'Skip'}
                </Button>
              {/if}
            </div>
          {/if}
        </div>
      {/each}
    </div>

    {#if windowed.hasMore}
      <div class="ss-more">
        <Button variant="secondary" onclick={() => (expanded = true)}>
          Show all {windowed.total}
        </Button>
      </div>
    {/if}
  {/if}
{/if}

<ConfirmDialog
  bind:open={discardConfirmOpen}
  title="Discard unsaved sentence edit?"
  message={pendingDiscardAction?.kind === 'chapter'
    ? 'Switching chapters will discard your unsaved sentence edit.'
    : 'Editing another sentence will discard your unsaved sentence edit.'}
  confirmLabel={pendingDiscardAction?.kind === 'chapter' ? 'Discard and switch' : 'Discard and edit'}
  cancelLabel="Keep editing"
  tone="danger"
  onconfirm={() => {}}
  onafterconfirm={handleConfirmDiscard}
  oncancel={() => {
    pendingDiscardAction = null;
  }}
/>

<style>
  .ss-controls {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-4) 0 var(--space-2);
  }

  .ss-search {
    position: relative;
  }

  .ss-search-clearable :global(.vv-control) {
    padding-right: var(--space-10);
  }

  .ss-search :global(.vv-control::-webkit-search-cancel-button),
  .ss-search :global(.vv-control::-webkit-search-decoration) {
    -webkit-appearance: none;
    appearance: none;
  }

  .ss-clear-btn {
    position: absolute;
    top: 0;
    right: 0;
    display: inline-flex;
  }

  .ss-list {
    display: flex;
    flex-direction: column;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ss-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .ss-row:focus {
    outline: none;
  }

  .ss-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ss-row:last-child {
    border-bottom: 0;
  }

  .ss-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
  }

  .ss-seg-id {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .ss-state {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .ss-state-edited {
    color: var(--color-ink);
  }

  .ss-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .ss-text-skipped {
    color: var(--color-ink-tertiary);
    text-decoration: line-through;
  }

  .ss-original {
    margin: 0;
    padding-left: var(--space-3);
    border-left: var(--border-indicator) solid var(--color-line-strong);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .ss-editor {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .ss-edit-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .ss-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-1) var(--space-2);
    margin-left: calc(var(--space-3) * -1);
  }

  .ss-playing {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .ss-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .ss-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-6) 0;
  }

  .ss-pad {
    padding: var(--space-6) 0;
  }

  .ss-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .ss-more {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
