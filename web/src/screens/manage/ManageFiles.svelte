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
  let rowErrors = $state<Record<'readaloud' | 'm4b', string>>({ readaloud: '', m4b: '' });

  let files = $derived(computeManageFilesState(detail, meta));
  let activePkgJobs = $derived(findActivePackageJobs(jobs, slug));

  $effect(() => {
    void slug;
    rowErrors = { readaloud: '', m4b: '' };
    activeAction = null;
  });

  async function runPackage(
    kind: 'readaloud' | 'm4b',
    opts: { m4b: boolean; readaloud: boolean; publish?: boolean }
  ) {
    if (activeAction) return;
    activeAction = kind === 'readaloud' ? 'pkg-readaloud' : 'pkg-m4b';
    rowErrors = { ...rowErrors, [kind]: '' };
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
      rowErrors = { ...rowErrors, [kind]: msg };
      onNotify(msg, true);
    } finally {
      activeAction = null;
    }
  }

  async function runExport(format: 'readaloud' | 'm4b') {
    if (activeAction) return;
    activeAction = format === 'readaloud' ? 'export-readaloud' : 'export-m4b';
    rowErrors = { ...rowErrors, [format]: '' };
    try {
      const res = await api.exportToDir(slug, format);
      onNotify(`Exported to ${res.exported_to}.`);
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not export file.';
      rowErrors = { ...rowErrors, [format]: msg };
      onNotify(msg, true);
    } finally {
      activeAction = null;
    }
  }

  let packageRows = $derived([
    {
      kind: 'readaloud' as const,
      visible: files.readaloud.visible,
      title: 'Read-along EPUB',
      meta: 'Text with synced audio',
      disabledReason: files.readaloud.disabledReason,
      job: activePkgJobs.readaloud,
      error: rowErrors.readaloud,
      canShowBuild: true,
      buildVariant: (files.readaloud.hasFile ? 'ghost' : 'secondary') as 'ghost' | 'secondary',
      canBuild: files.readaloud.canBuild,
      buildLabel: files.readaloud.buildLabel,
      buildOpts: files.readaloud.buildOpts,
      canSendToFolder: files.readaloud.canSendToFolder,
      hasFile: files.readaloud.hasFile,
      downloadHref: files.readaloud.downloadHref,
    },
    {
      kind: 'm4b' as const,
      visible: files.m4b.visible,
      title: 'Audiobook (M4B)',
      meta: files.m4b.stateText,
      disabledReason: files.m4b.disabledReason,
      job: activePkgJobs.m4b,
      error: rowErrors.m4b,
      canShowBuild: files.m4b.canShowBuild,
      buildVariant: (files.m4b.isOutOfDate || !files.m4b.hasFile ? 'secondary' : 'ghost') as
        | 'ghost'
        | 'secondary',
      canBuild: files.m4b.canBuild,
      buildLabel: files.m4b.buildLabel,
      buildOpts: files.m4b.buildOpts,
      canSendToFolder: files.m4b.canSendToFolder,
      hasFile: files.m4b.hasFile,
      downloadHref: files.m4b.downloadHref,
    },
  ]);
</script>

{#if files.hasAny}
  <section class="mf-section" aria-labelledby="mb-files-heading">
    <h2 id="mb-files-heading" class="mf-heading">Files</h2>

    <div class="mf-list">
      {#each packageRows as row (row.kind)}
        {#if row.visible}
          {@const pkgBusy = activeAction === `pkg-${row.kind}`}
          {@const expBusy = activeAction === `export-${row.kind}`}
          <div class="mf-row">
            <div class="mf-copy">
              <p class="mf-title">{row.title}</p>
              <p class="mf-meta">{row.meta}</p>
              {#if row.disabledReason}
                <p class="mf-reason">{row.disabledReason}</p>
              {/if}
            </div>

            {#if row.job}
              <div class="mf-progress">
                <ProgressBar
                  value={row.job.progress_pct}
                  indeterminate={row.job.status === 'queued'}
                  tone="neutral"
                  label={`Building ${row.title}`}
                />
                <p class="mf-progress-line">
                  {row.job.progress_msg || (row.job.status === 'queued' ? 'Queued…' : 'Building…')}
                  {#if row.job.status === 'running' && row.job.progress_pct > 0}
                    {' '}· {Math.round(row.job.progress_pct)}%
                  {/if}
                </p>
              </div>
            {/if}

            {#if row.error}
              <p class="mf-alert" role="alert">{row.error}</p>
            {/if}

            <div class="mf-actions">
              {#if row.canShowBuild}
                <Button
                  variant={row.buildVariant}
                  busy={pkgBusy}
                  disabled={!row.canBuild || Boolean(row.job) || (Boolean(activeAction) && !pkgBusy)}
                  ariaLabel={`${row.buildLabel} ${row.title}`}
                  onclick={() => void runPackage(row.kind, row.buildOpts)}
                >
                  {pkgBusy ? 'Starting…' : row.buildLabel}
                </Button>
              {/if}
              {#if row.canSendToFolder}
                <Button
                  variant="secondary"
                  busy={expBusy}
                  disabled={Boolean(activeAction) && !expBusy}
                  ariaLabel={`Send ${row.title} to folder`}
                  onclick={() => void runExport(row.kind)}
                >
                  {expBusy ? 'Sending…' : 'Send to folder'}
                </Button>
              {/if}
              {#if row.hasFile}
                <Button
                  variant="secondary"
                  href={row.downloadHref}
                  download
                  ariaLabel={`Download ${row.title}`}
                >
                  Download
                </Button>
              {/if}
            </div>
          </div>
        {/if}
      {/each}

      {#if files.original.visible}
        <div class="mf-row">
          <div class="mf-copy">
            <p class="mf-title">Original EPUB</p>
            <p class="mf-meta">Standard EPUB file</p>
            {#if detail.summary.missing}
              <p class="mf-reason">Ebook file is missing from the library</p>
            {/if}
          </div>
          <div class="mf-actions">
            <Button
              variant="secondary"
              href={files.original.downloadHref}
              download
              disabled={Boolean(detail.summary.missing)}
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
