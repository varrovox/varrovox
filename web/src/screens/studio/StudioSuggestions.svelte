<script lang="ts">
  import { tick } from 'svelte';
  import type { ChapterScriptView, JobRow, ProposalRow, SayOverride } from '../../lib/api';
  import type { AudioPreviewController } from '../../lib/audioPreview.svelte';
  import { sliceStudioWindow, STUDIO_PAGE_SIZE, summarizeProposal } from '../../lib/studio';
  import { Button, ConfirmDialog, ProgressBar, focusIsLost } from '../../lib/ui';

  interface Props {
    proposals: readonly ProposalRow[];
    scriptsByChapter?: Readonly<Record<string, ChapterScriptView | null | undefined>>;
    llmEnabled: boolean;
    prepJob: JobRow | null;
    prepBusy?: boolean;
    scanned?: boolean;
    preview: AudioPreviewController;
    onSuggest?: () => void;
    onListen: (key: string, text: string, override?: SayOverride) => void;
    onApplyOne: (id: string, action: 'accept' | 'reject') => Promise<void>;
    onApplyAll: (action: 'accept' | 'reject') => Promise<void>;
    /** Owned by the screen: the loop outlives this view when another tab is opened. */
    bulkBusy?: boolean;
    onRestoreFocus?: () => void;
  }

  let {
    proposals,
    scriptsByChapter,
    llmEnabled,
    prepJob,
    prepBusy = false,
    scanned = false,
    preview,
    onSuggest,
    onListen,
    onApplyOne,
    onApplyAll,
    bulkBusy = false,
    onRestoreFocus,
  }: Props = $props();

  let busyId = $state('');
  let expanded = $state(false);
  let rejectAllOpen = $state(false);

  let summaries = $derived(proposals.map((p) => summarizeProposal(p, scriptsByChapter)));
  let pendingCount = $derived(proposals.filter((p) => p.status === 'pending').length);
  let windowed = $derived(sliceStudioWindow(summaries, expanded, STUDIO_PAGE_SIZE));

  async function runOne(id: string, action: 'accept' | 'reject') {
    if (busyId || bulkBusy) return;
    busyId = id;
    try {
      await onApplyOne(id, action);
    } finally {
      busyId = '';
      await tick();
      if (focusIsLost()) {
        onRestoreFocus?.();
      }
    }
  }

  async function runAcceptAll() {
    if (bulkBusy || busyId) return;
    await onApplyAll('accept');
    await tick();
    if (focusIsLost()) onRestoreFocus?.();
  }

  async function confirmBulkReject() {
    await onApplyAll('reject');
  }
</script>

{#if prepJob}
  <div class="sg-progress" role="status">
    <div class="sg-progress-head">
      <span>{prepJob.progress_msg || 'Suggesting pronunciation fixes…'}</span>
      {#if prepJob.status === 'running' && prepJob.progress_pct > 0}
        <span class="sg-pct">{Math.round(prepJob.progress_pct)}%</span>
      {/if}
    </div>
    <ProgressBar
      label="Suggesting pronunciation fixes"
      tone="neutral"
      value={prepJob.progress_pct || 0}
      indeterminate={prepJob.status === 'queued' || (prepJob.progress_pct || 0) <= 0}
    />
  </div>
{/if}

{#if summaries.length === 0}
  <div class="sg-empty">
    <p class="sg-copy">
      {#if llmEnabled}
        No suggestions yet. Scan and check this book to find pronunciation and wording fixes you can
        accept all at once or review one by one.
      {:else}
        Automatic suggestions are turned off in this server’s settings.
      {/if}
    </p>
    {#if llmEnabled && onSuggest && !prepJob}
      <Button variant="secondary" busy={prepBusy} onclick={onSuggest}>
        {prepBusy ? 'Checking…' : scanned ? 'Suggest fixes' : 'Find & suggest fixes'}
      </Button>
    {/if}
  </div>
{:else}
  {#if pendingCount > 1}
    <div class="sg-bulk">
      <span class="sg-bulk-count">{pendingCount} pending</span>
      <div class="sg-bulk-actions">
        <Button
          variant="secondary"
          busy={bulkBusy}
          disabled={Boolean(busyId)}
          onclick={() => void runAcceptAll()}
        >
          {bulkBusy ? 'Accepting…' : `Accept all (${pendingCount})`}
        </Button>
        <Button
          variant="ghost"
          disabled={bulkBusy || Boolean(busyId)}
          onclick={() => (rejectAllOpen = true)}
        >
          Reject all
        </Button>
      </div>
    </div>
  {/if}

  <div class="sg-list">
    {#each windowed.visible as s (s.id)}
      {@const key = `prop:${s.id}`}
      {@const beforeKey = `prop-before:${s.id}`}
      {@const isLoading = preview.isLoading(key)}
      {@const isPlaying = preview.isPlaying(key)}
      {@const beforeLoading = preview.isLoading(beforeKey)}
      {@const beforePlaying = preview.isPlaying(beforeKey)}
      {@const previewErr = preview.errorFor(key) || preview.errorFor(beforeKey)}
      {@const rowBusy = busyId === s.id}
      <div class="sg-row">
        <div class="sg-meta">
          <span class="sg-kind">{s.kindLabel}</span>
          <span class="sg-sep" aria-hidden="true">·</span>
          <span class={['sg-status', { 'sg-status-pending': s.status === 'pending' }]}>
            {s.statusLabel}
          </span>
        </div>

        <p class="sg-summary">{s.summary}</p>

        {#if s.beforeText || s.afterText}
          <dl class="sg-diff">
            {#if s.beforeText}
              <div class="sg-diff-line">
                <dt class="sg-diff-label">Before</dt>
                <dd class="sg-diff-val">{s.beforeText}</dd>
              </div>
            {/if}
            {#if s.afterText}
              <div class="sg-diff-line">
                <dt class="sg-diff-label">After</dt>
                <dd class={['sg-diff-val', { 'sg-mono': s.kind === 'lexicon' && s.afterText === s.phonemes }]} dir={s.kind === 'lexicon' && s.afterText === s.phonemes ? 'ltr' : undefined}>
                  {s.afterText}
                </dd>
              </div>
            {/if}
          </dl>
        {/if}

        {#if s.phonemes && s.afterText !== s.phonemes}
          <p class="sg-phonemes" dir="ltr">{s.phonemes}</p>
        {/if}

        {#if s.example}
          <p class="sg-example">“{s.example}”</p>
        {/if}

        {#if s.rationale}
          <p class="sg-rationale">{s.rationale}</p>
        {/if}

        {#if beforePlaying}
          <p class="sg-playing" role="status">Playing current pronunciation</p>
        {:else if isPlaying}
          <p class="sg-playing" role="status">Playing suggested pronunciation</p>
        {/if}
        {#if previewErr}
          <p class="sg-error" role="alert">{previewErr}</p>
        {/if}

        {#if s.canListen || s.status === 'pending'}
          <div class={['sg-actions', { 'sg-actions-ghost-start': s.canListen }]}>
            {#if s.canListenBefore}
              <Button
                variant="ghost"
                busy={beforeLoading}
                ariaLabel={beforePlaying ? `Stop current ${s.target}` : `Hear current ${s.target}`}
                onclick={() => {
                  if (beforePlaying) preview.stop();
                  else onListen(beforeKey, s.listenText);
                }}
              >
                {beforeLoading ? 'Preparing…' : beforePlaying ? 'Stop' : 'Hear current'}
              </Button>
            {/if}
            {#if s.canListen}
              <Button
                variant="ghost"
                busy={isLoading}
                ariaLabel={isPlaying ? `Stop ${s.target}` : s.canListenBefore ? `Hear suggested ${s.target}` : `Listen to ${s.target}`}
                onclick={() => {
                  if (isPlaying) preview.stop();
                  else onListen(key, s.listenText, s.listenOverride);
                }}
              >
                {isLoading ? 'Preparing…' : isPlaying ? 'Stop' : s.canListenBefore ? 'Hear suggested' : 'Listen'}
              </Button>
            {/if}
            {#if s.status === 'pending'}
              <Button
                variant="secondary"
                busy={rowBusy}
                disabled={bulkBusy || (Boolean(busyId) && !rowBusy)}
                onclick={() => void runOne(s.id, 'accept')}
              >
                Accept
              </Button>
              <Button
                variant="ghost"
                disabled={bulkBusy || Boolean(busyId)}
                onclick={() => void runOne(s.id, 'reject')}
              >
                Reject
              </Button>
            {/if}
          </div>
        {/if}
      </div>
    {/each}
  </div>

  {#if windowed.hasMore}
    <div class="sg-more">
      <Button variant="secondary" onclick={() => (expanded = true)}>
        Show all {windowed.total}
      </Button>
    </div>
  {/if}
{/if}

<ConfirmDialog
  bind:open={rejectAllOpen}
  title={`Reject ${pendingCount} suggestions?`}
  message={`Dismiss all ${pendingCount} pending suggestions? Your fixes and scripts stay unchanged.`}
  confirmLabel="Reject all"
  tone="danger"
  onconfirm={confirmBulkReject}
  onafterconfirm={() => {
    if (focusIsLost()) onRestoreFocus?.();
  }}
/>

<style>
  .sg-progress {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .sg-progress-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
  }

  .sg-pct {
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .sg-bulk {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .sg-bulk-count {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .sg-bulk-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .sg-list {
    display: flex;
    flex-direction: column;
  }

  .sg-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .sg-row:last-child {
    border-bottom: 0;
  }

  .sg-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .sg-kind {
    color: var(--color-ink-secondary);
    font-weight: var(--weight-medium);
  }

  .sg-status-pending {
    color: var(--color-ink);
  }

  .sg-summary {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .sg-diff {
    margin: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .sg-diff-line {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
    min-width: 0;
  }

  .sg-diff-label {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink-tertiary);
    min-width: var(--space-12);
    flex-shrink: 0;
  }

  .sg-diff-val {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    overflow-wrap: anywhere;
    min-width: 0;
    flex: 1 1 auto;
  }

  .sg-mono,
  .sg-phonemes {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    user-select: text;
    -webkit-user-select: text;
    overflow-wrap: anywhere;
  }

  .sg-phonemes,
  .sg-example,
  .sg-rationale {
    margin: 0;
  }

  .sg-example {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .sg-rationale {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
    overflow-wrap: anywhere;
  }

  .sg-playing {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
  }

  .sg-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .sg-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .sg-actions-ghost-start {
    margin-left: calc(var(--space-3) * -1);
  }

  .sg-empty {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-6) 0;
  }

  .sg-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .sg-more {
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
  }
</style>
