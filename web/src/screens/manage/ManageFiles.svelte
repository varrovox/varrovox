<script lang="ts">
  import { api, type BookDetail, type JobRow, type ServerMeta } from '../../lib/api';
  import { computeManageFilesState, findActivePackageJobs } from '../../lib/manage';
  import { Button, ProgressBar } from '../../lib/ui';

  interface Props {
    slug: string;
    detail: BookDetail;
    meta: ServerMeta | null;
    jobs: readonly JobRow[];
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { slug, detail, meta, jobs, onNotify }: Props = $props();

  type FileAction =
    | 'pkg-readaloud'
    | 'pkg-m4b'
    | 'export-readaloud'
    | 'export-m4b'
    | null;

  let activeAction = $state<FileAction>(null);
  let readaloudError = $state('');
  let m4bError = $state('');

  let files = $derived(computeManageFilesState(detail, meta));
  let activePkgJobs = $derived(findActivePackageJobs(jobs, slug));

  $effect(() => {
    void slug;
    readaloudError = '';
    m4bError = '';
    activeAction = null;
  });

  async function runPackage(
    kind: 'readaloud' | 'm4b',
    opts: { m4b: boolean; readaloud: boolean; publish?: boolean }
  ) {
    if (activeAction) return;
    const actionKey: FileAction = kind === 'readaloud' ? 'pkg-readaloud' : 'pkg-m4b';
    activeAction = actionKey;
    if (kind === 'readaloud') readaloudError = '';
    else m4bError = '';
    try {
      await api.startPackage(slug, opts);
      const isRepublish = Boolean(
        opts.publish && opts.m4b && !opts.readaloud && detail.published_m4b
      );
      onNotify(
        isRepublish
          ? 'Republishing the M4B to your library.'
          : 'Building. It will appear here when ready.'
      );
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not start build.';
      if (kind === 'readaloud') readaloudError = msg;
      else m4bError = msg;
      onNotify(msg, true);
    } finally {
      activeAction = null;
    }
  }

  async function runExport(format: 'readaloud' | 'm4b') {
    if (activeAction) return;
    const actionKey: FileAction = format === 'readaloud' ? 'export-readaloud' : 'export-m4b';
    activeAction = actionKey;
    if (format === 'readaloud') readaloudError = '';
    else m4bError = '';
    try {
      const res = await api.exportToDir(slug, format);
      onNotify(`Exported to ${res.exported_to}.`);
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not export file.';
      if (format === 'readaloud') readaloudError = msg;
      else m4bError = msg;
      onNotify(msg, true);
    } finally {
      activeAction = null;
    }
  }
</script>

{#if files.hasAny}
  <section class="mf-section" aria-labelledby="mb-files-heading">
    <h2 id="mb-files-heading" class="mf-heading">Files</h2>

    <div class="mf-list">
      {#if files.readaloud.visible}
        {@const pkgBusy = activeAction === 'pkg-readaloud'}
        {@const expBusy = activeAction === 'export-readaloud'}
        {@const job = activePkgJobs.readaloud}
        <div class="mf-row">
          <div class="mf-copy">
            <p class="mf-title">Read-along EPUB</p>
            <p class="mf-meta">Text with synced audio</p>
            {#if files.readaloud.disabledReason}
              <p class="mf-reason">{files.readaloud.disabledReason}</p>
            {/if}
          </div>

          {#if job}
            <div class="mf-progress">
              <ProgressBar
                value={job.progress_pct}
                indeterminate={job.status === 'queued'}
                tone="neutral"
                label="Building Read-along EPUB"
              />
              <p class="mf-progress-line">
                {job.progress_msg || (job.status === 'queued' ? 'Queued…' : 'Building…')}
                {#if job.status === 'running' && job.progress_pct > 0}
                  {' '}· {Math.round(job.progress_pct)}%
                {/if}
              </p>
            </div>
          {/if}

          {#if readaloudError}
            <p class="mf-alert" role="alert">{readaloudError}</p>
          {/if}

          <div class="mf-actions">
            <Button
              variant={files.readaloud.hasFile ? 'ghost' : 'secondary'}
              busy={pkgBusy}
              disabled={!files.readaloud.canBuild || (Boolean(activeAction) && !pkgBusy)}
              ariaLabel={`${files.readaloud.buildLabel} Read-along EPUB`}
              onclick={() => void runPackage('readaloud', files.readaloud.buildOpts)}
            >
              {pkgBusy ? 'Starting…' : files.readaloud.buildLabel}
            </Button>
            {#if files.readaloud.canSendToFolder}
              <Button
                variant="secondary"
                busy={expBusy}
                disabled={Boolean(activeAction) && !expBusy}
                ariaLabel="Send Read-along EPUB to folder"
                onclick={() => void runExport('readaloud')}
              >
                {expBusy ? 'Sending…' : 'Send to folder'}
              </Button>
            {/if}
            {#if files.readaloud.hasFile}
              <Button
                variant="secondary"
                href={files.readaloud.downloadHref}
                ariaLabel="Download Read-along EPUB"
              >
                Download
              </Button>
            {/if}
          </div>
        </div>
      {/if}

      {#if files.m4b.visible}
        {@const pkgBusy = activeAction === 'pkg-m4b'}
        {@const expBusy = activeAction === 'export-m4b'}
        {@const job = activePkgJobs.m4b}
        <div class="mf-row">
          <div class="mf-copy">
            <p class="mf-title">Audiobook (M4B)</p>
            <p class="mf-meta">{files.m4b.stateText}</p>
            {#if files.m4b.disabledReason}
              <p class="mf-reason">{files.m4b.disabledReason}</p>
            {/if}
          </div>

          {#if job}
            <div class="mf-progress">
              <ProgressBar
                value={job.progress_pct}
                indeterminate={job.status === 'queued'}
                tone="neutral"
                label="Building Audiobook (M4B)"
              />
              <p class="mf-progress-line">
                {job.progress_msg || (job.status === 'queued' ? 'Queued…' : 'Building…')}
                {#if job.status === 'running' && job.progress_pct > 0}
                  {' '}· {Math.round(job.progress_pct)}%
                {/if}
              </p>
            </div>
          {/if}

          {#if m4bError}
            <p class="mf-alert" role="alert">{m4bError}</p>
          {/if}

          <div class="mf-actions">
            {#if files.m4b.canShowBuild}
              <Button
                variant={files.m4b.isOutOfDate || !files.m4b.hasFile ? 'secondary' : 'ghost'}
                busy={pkgBusy}
                disabled={!files.m4b.canBuild || (Boolean(activeAction) && !pkgBusy)}
                ariaLabel={`${files.m4b.buildLabel} Audiobook (M4B)`}
                onclick={() => void runPackage('m4b', files.m4b.buildOpts)}
              >
                {pkgBusy ? 'Starting…' : files.m4b.buildLabel}
              </Button>
            {/if}
            {#if files.m4b.canSendToFolder}
              <Button
                variant="secondary"
                busy={expBusy}
                disabled={Boolean(activeAction) && !expBusy}
                ariaLabel="Send Audiobook (M4B) to folder"
                onclick={() => void runExport('m4b')}
              >
                {expBusy ? 'Sending…' : 'Send to folder'}
              </Button>
            {/if}
            {#if files.m4b.hasFile}
              <Button
                variant="secondary"
                href={files.m4b.downloadHref}
                ariaLabel="Download Audiobook (M4B)"
              >
                Download
              </Button>
            {/if}
          </div>
        </div>
      {/if}

      {#if files.original.visible}
        <div class="mf-row">
          <div class="mf-copy">
            <p class="mf-title">Original EPUB</p>
            <p class="mf-meta">The file you added, unchanged</p>
          </div>
          <div class="mf-actions">
            <Button
              variant="secondary"
              href={files.original.downloadHref}
              ariaLabel="Download Original EPUB"
            >
              Download
            </Button>
          </div>
        </div>
      {/if}
    </div>
  </section>
{/if}

<style>
  .mf-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-6) 0;
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .mf-heading {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .mf-list {
    display: flex;
    flex-direction: column;
  }

  .mf-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .mf-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .mf-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .mf-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .mf-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .mf-reason {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
  }

  .mf-progress {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .mf-progress-line {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    font-variant-numeric: tabular-nums;
  }

  .mf-alert {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    overflow-wrap: anywhere;
  }

  .mf-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .mf-actions > :global(.vv-btn-ghost:first-child) {
    margin-left: calc(var(--space-3) * -1);
  }
</style>
