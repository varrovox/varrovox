<script lang="ts">
  import { tick } from 'svelte';
  import { api, type LibraryRootRow } from '../lib/api';
  import { pushBackLayer } from '../lib/backStack';
  import {
    Button,
    Dialog,
    Field,
    Icon,
    ListRow,
    RadioList,
    Skeleton,
    ToggleRow,
    focusFirstInvalidField,
    type RadioOption,
  } from '../lib/ui';

  interface Props {
    open?: boolean;
    /** Parent sheet open state; Add-mode draft is preserved while the sheet stays open. */
    sheetOpen?: boolean;
    mode: 'add' | 'edit';
    root?: LibraryRootRow | null;
    mediaRoot?: string;
    onSaved: () => void | Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    sheetOpen = true,
    mode,
    root = null,
    mediaRoot = '',
    onSaved,
    onNotify,
  }: Props = $props();

  let pathValue = $state('');
  let pathError = $state('');
  let submitError = $state('');
  let nameValue = $state('');
  let kindValue = $state<'ebooks' | 'audiobooks' | 'mixed'>('audiobooks');
  let excludesValue = $state('');
  let enabledValue = $state(true);
  let publishTarget = $state(false);
  let formEl = $state<HTMLDivElement | null>(null);
  let saving = $state(false);
  let backTick = $state(0);

  type FolderAddDraft = {
    pathValue: string;
    nameValue: string;
    kindValue: 'ebooks' | 'audiobooks' | 'mixed';
    excludesValue: string;
    publishTarget: boolean;
  };
  function emptyAddDraft(): FolderAddDraft {
    return {
      pathValue: '',
      nameValue: '',
      kindValue: 'audiobooks',
      excludesValue: '',
      publishTarget: false,
    };
  }
  let addDraft: FolderAddDraft = emptyAddDraft();
  let lastOpenedMode: 'add' | 'edit' = 'add';
  let clearedDraftOnSubmit = false;

  // Inline directory browser (Add mode)
  let browseOpen = $state(false);
  let browseLoading = $state(false);
  let browsePath = $state('');
  let browseParent = $state('');
  let browseWritable = $state(false);
  let browseDirs = $state<Array<{ name: string; path: string }>>([]);
  let browseSeq = 0;

  let pathWrapEl = $state<HTMLDivElement | null>(null);
  let browserEl = $state<HTMLElement | null>(null);
  let wasOpen = false;

  let isEdit = $derived(mode === 'edit' && root !== null);
  let dialogTitle = $derived(isEdit ? 'Edit folder' : 'Add folder');
  let kindLocked = $derived(isEdit && Boolean(root?.from_env));
  let kindOptions = $derived<RadioOption[]>([
    { value: 'ebooks', label: 'Ebooks', hint: 'Calibre, EPUB', disabled: kindLocked },
    { value: 'audiobooks', label: 'Audiobooks', hint: 'Plex, Audiobookshelf', disabled: kindLocked },
    { value: 'mixed', label: 'Mixed', hint: 'Both', disabled: kindLocked },
  ]);

  let editPublishHint = $derived.by(() => {
    if (!isEdit || !root) return 'Needs the folder mounted read-write';
    if (!root.writable) return 'Mounted read-only. Remount read-write to publish here.';
    if (!enabledValue) return 'Enable this folder to publish finished M4Bs here';
    return 'Needs the folder mounted read-write';
  });

  function parseGlobs(raw: string): string[] {
    return raw
      .split(/[\n,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
  }

  function initForm() {
    pathError = '';
    submitError = '';
    clearedDraftOnSubmit = false;
    browseSeq++;
    browseOpen = false;
    browseLoading = false;
    browsePath = '';
    browseParent = '';
    browseWritable = false;
    browseDirs = [];
    if (mode === 'edit' && root) {
      lastOpenedMode = 'edit';
      pathValue = root.path;
      nameValue = root.name;
      kindValue =
        root.kind === 'ebooks' || root.kind === 'audiobooks' || root.kind === 'mixed'
          ? root.kind
          : 'mixed';
      excludesValue = (root.exclude_globs || []).join(', ');
      enabledValue = root.enabled;
      publishTarget = root.publish_target;
    } else {
      lastOpenedMode = 'add';
      pathValue = addDraft.pathValue;
      nameValue = addDraft.nameValue;
      kindValue = addDraft.kindValue;
      excludesValue = addDraft.excludesValue;
      enabledValue = true;
      publishTarget = addDraft.publishTarget;
    }
  }

  $effect(() => {
    if (!sheetOpen) {
      addDraft = emptyAddDraft();
    }
  });

  $effect(() => {
    if (open && !wasOpen) {
      initForm();
    } else if (!open && wasOpen) {
      // Keep what was typed only while the sheet stays open; a closing sheet has just cleared it.
      if (lastOpenedMode === 'add' && !clearedDraftOnSubmit && sheetOpen) {
        addDraft = {
          pathValue,
          nameValue,
          kindValue,
          excludesValue,
          publishTarget,
        };
      }
      browseSeq++;
      browseOpen = false;
    }
    wasOpen = open;
  });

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

  async function focusPathInput() {
    await tick();
    pathWrapEl?.querySelector<HTMLElement>('input')?.focus({ preventScroll: true });
  }

  async function focusBrowserFirstTarget() {
    await tick();
    const firstRow = browserEl?.querySelector<HTMLElement>('.ff-browser-list button');
    if (firstRow) {
      firstRow.focus({ preventScroll: true });
      return;
    }
    const useBtn = browserEl?.querySelector<HTMLElement>('[data-focus-action="use-folder"] button');
    useBtn?.focus({ preventScroll: true });
  }

  async function openBrowser(targetPath?: string) {
    if (saving) return;
    if (browseLoading && targetPath !== undefined) return;
    const seq = ++browseSeq;
    browseOpen = true;
    browseLoading = true;
    const requested = targetPath ?? (pathValue.trim() || mediaRoot || undefined);
    let loaded = false;
    try {
      let res;
      try {
        res = await api.browseLibraryDirs(requested);
      } catch (firstErr: unknown) {
        if (targetPath === undefined && requested && requested !== (mediaRoot || undefined)) {
          res = await api.browseLibraryDirs(mediaRoot || undefined);
        } else {
          throw firstErr;
        }
      }
      if (seq !== browseSeq) return;
      browsePath = res.path;
      browseParent = res.parent || '';
      browseWritable = Boolean(res.writable);
      browseDirs = res.dirs || [];
      loaded = true;
    } catch (e: unknown) {
      if (seq !== browseSeq) return;
      if (!browsePath) browseOpen = false;
      onNotify(e instanceof Error && e.message ? e.message : 'Could not browse directory', true);
    } finally {
      if (seq === browseSeq) browseLoading = false;
    }
    if (loaded && seq === browseSeq && browseOpen) {
      await focusBrowserFirstTarget();
    }
  }

  function closeBrowser() {
    browseSeq++;
    browseLoading = false;
    browseOpen = false;
    void focusPathInput();
  }

  function useBrowsedFolder() {
    if (!browsePath || browseLoading) return;
    pathValue = browsePath;
    pathError = '';
    if (!nameValue.trim()) {
      const segs = browsePath.replace(/\/+$/, '').split('/').filter(Boolean);
      nameValue = segs[segs.length - 1] || '';
    }
    if (!browseWritable) {
      publishTarget = false;
    }
    browseSeq++;
    browseLoading = false;
    browseOpen = false;
    void focusPathInput();
  }

  async function handleSubmit() {
    if (saving) return;
    submitError = '';
    if (isEdit && root) {
      saving = true;
      let saved = false;
      const nextName = nameValue.trim() || root.name;
      try {
        await api.updateLibrary(root.id, {
          name: nextName,
          ...(root.from_env ? {} : { kind: kindValue }),
          enabled: enabledValue,
          exclude_globs: parseGlobs(excludesValue),
          publish_target: enabledValue && kindValue !== 'ebooks' && root.writable && publishTarget,
        });
        saved = true;
      } catch (e: unknown) {
        const msg =
          e instanceof Error && e.message ? e.message : 'Could not update library folder';
        submitError = msg;
        onNotify(msg, true);
      } finally {
        saving = false;
      }
      if (saved) {
        open = false;
        onNotify(`Saved ${nextName}`);
        try {
          await onSaved();
        } catch {
          // The sheet reports its own reload failure; a rejection here must not go unhandled.
        }
      }
      return;
    }

    const p = pathValue.trim();
    if (!p) {
      pathError = 'Enter or browse to a folder';
      await tick();
      focusFirstInvalidField(formEl, 'input');
      return;
    }
    pathError = '';
    saving = true;
    let added = false;
    try {
      await api.createLibrary({
        name: nameValue.trim() || undefined,
        path: p,
        kind: kindValue,
        exclude_globs: parseGlobs(excludesValue),
        publish_target: kindValue !== 'ebooks' && publishTarget,
        scan_now: true,
      });
      added = true;
    } catch (e: unknown) {
      const msg = e instanceof Error && e.message ? e.message : 'Could not add library folder';
      submitError = msg;
      onNotify(msg, true);
    } finally {
      saving = false;
    }
    if (added) {
      addDraft = emptyAddDraft();
      clearedDraftOnSubmit = true;
      open = false;
      onNotify('Folder added. Scanning in the background.');
      try {
        await onSaved();
      } catch {
        // The sheet reports its own reload failure; a rejection here must not go unhandled.
      }
    }
  }

  function handleFieldKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229 && !saving) {
      e.preventDefault();
      void handleSubmit();
    }
  }
</script>

<Dialog bind:open title={dialogTitle} dismissible={!saving}>
  <div class="ff-form" bind:this={formEl}>
    {#if isEdit && root}
      <p class="ff-edit-path">{root.path}</p>
    {:else}
      <div class="ff-field-wrap" bind:this={pathWrapEl}>
        <Field
          label="Folder path"
          mono
          placeholder={mediaRoot ? `${mediaRoot}/audiobooks` : '/media/audiobooks'}
          bind:value={pathValue}
          error={pathError}
          readonly={saving}
          autofocus
          oninput={() => {
            if (pathError) pathError = '';
          }}
          onkeydown={handleFieldKeydown}
        >
          {#snippet action()}
            <Button
              variant="secondary"
              busy={browseLoading || saving}
              onclick={() => void openBrowser()}
            >
              Browse
            </Button>
          {/snippet}
        </Field>
      </div>

      {#if browseOpen}
        <section class="ff-browser" aria-label="Browse server folders" bind:this={browserEl}>
          <div class="ff-browser-head">
            <div class="ff-browser-path-col">
              <p class="ff-browser-path">{browsePath || '/'}</p>
              {#if browsePath}
                <p class="ff-browser-mode">{browseWritable ? 'Read-write' : 'Read-only'}</p>
              {/if}
            </div>
            {#if browseParent}
              <Button
                variant="ghost"
                busy={browseLoading}
                onclick={() => void openBrowser(browseParent)}
              >
                Up
              </Button>
            {/if}
          </div>

          {#if browseLoading && !browsePath}
            <div class="ff-browser-loading" role="status" aria-busy="true">
              <span class="ff-sr-only">Reading folders</span>
              <Skeleton width="title" size="sm" />
              <Skeleton width="short" size="sm" />
            </div>
          {:else if browseDirs.length === 0}
            <p class="ff-browser-empty" aria-busy={browseLoading ? 'true' : undefined}>
              No subfolders here.
            </p>
          {:else}
            <div
              class={['ff-browser-list', { 'ff-browser-busy': browseLoading }]}
              aria-busy={browseLoading ? 'true' : undefined}
            >
              {#each browseDirs as d (d.path)}
                <ListRow
                  title={d.name}
                  onclick={() => {
                    if (!browseLoading) void openBrowser(d.path);
                  }}
                >
                  {#snippet leading()}
                    <Icon name="folder" size="md" />
                  {/snippet}
                </ListRow>
              {/each}
            </div>
          {/if}

          <div class="ff-browser-actions">
            <span class="ff-field-wrap" data-focus-action="use-folder">
              <Button
                variant="primary"
                disabled={!browsePath}
                busy={browseLoading}
                onclick={useBrowsedFolder}
              >
                Use this folder
              </Button>
            </span>
            <Button variant="ghost" onclick={closeBrowser}>Close</Button>
          </div>
        </section>
      {/if}
    {/if}

    <Field
      label={isEdit ? 'Name' : 'Display name (optional)'}
      placeholder="Plex Audiobooks"
      bind:value={nameValue}
      readonly={saving}
      autofocus={isEdit}
      onkeydown={handleFieldKeydown}
    />

    <RadioList
      legend="Library type"
      hint={kindLocked ? 'Set in server config' : undefined}
      options={kindOptions}
      value={kindValue}
      onchange={(v) => {
        if (saving) return;
        if (v === 'ebooks' || v === 'audiobooks' || v === 'mixed') {
          kindValue = v;
        }
      }}
    />

    <Field
      label="Folders to ignore (optional)"
      hint="Comma-separated names or globs"
      placeholder="Comics, Magazines, Podcasts/*"
      bind:value={excludesValue}
      readonly={saving}
      onkeydown={handleFieldKeydown}
    />

    <div class="ff-toggles">
      {#if isEdit}
        <ToggleRow
          label="Enabled"
          checked={enabledValue}
          busy={saving}
          onchange={(v) => {
            enabledValue = v;
            if (!v) publishTarget = false;
          }}
        />
      {/if}

      {#if kindValue !== 'ebooks'}
        <ToggleRow
          label="Publish finished M4Bs here"
          hint={editPublishHint}
          bind:checked={publishTarget}
          busy={saving}
          disabled={isEdit && (!root?.writable || !enabledValue)}
        />
      {/if}
    </div>
    {#if submitError}
      <p class="ff-submit-error" role="alert">{submitError}</p>
    {/if}
  </div>

  {#snippet footer()}
    <Button variant="ghost" disabled={saving} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" busy={saving} onclick={() => void handleSubmit()}>
      {#if isEdit}
        {saving ? 'Saving…' : 'Save'}
      {:else}
        {saving ? 'Adding…' : 'Add and scan'}
      {/if}
    </Button>
  {/snippet}
</Dialog>

<style>
  .ff-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .ff-edit-path {
    margin: 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .ff-browser {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ff-browser-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .ff-browser-path-col {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ff-browser-path {
    margin: 0;
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .ff-browser-mode {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .ff-browser-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-2) 0;
  }

  .ff-browser-empty {
    margin: 0;
    padding: var(--space-2) 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
  }

  .ff-field-wrap {
    display: contents;
  }

  .ff-browser-list {
    max-height: calc(var(--tap-min) * 5);
    overflow-y: auto;
    overscroll-behavior: contain;
    display: flex;
    flex-direction: column;
  }

  .ff-browser-busy {
    opacity: var(--opacity-disabled);
  }

  .ff-browser-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    padding-top: var(--space-2);
  }

  .ff-toggles {
    display: flex;
    flex-direction: column;
  }

  .ff-submit-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
  }

  .ff-sr-only {
    position: absolute;
    width: var(--border-hairline);
    height: var(--border-hairline);
    padding: 0;
    margin: calc(var(--border-hairline) * -1);
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
    border: 0;
  }
</style>
