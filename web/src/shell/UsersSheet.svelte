<script lang="ts">
  import { tick } from 'svelte';
  import { api, fmtRelativeTimeInline, type UserRow } from '../lib/api';
  import { formatPersonActivity, formatPersonMeta } from '../lib/personForm';
  import {
    Button,
    ConfirmDialog,
    Dialog,
    Skeleton,
    focusAfterRowRemoval,
  } from '../lib/ui';
  import PersonFormDialog from './PersonFormDialog.svelte';

  interface Props {
    open?: boolean;
    currentUserId?: string;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    currentUserId = 'default',
    onNotify,
  }: Props = $props();

  let users = $state<UserRow[]>([]);
  let allTags = $state<string[]>([]);
  let authMode = $state('none');
  let loading = $state(false);
  let hasLoadedOnce = $state(false);
  let loadError = $state('');

  let formOpen = $state(false);
  let formMode = $state<'add' | 'edit'>('add');
  let editingUser = $state<UserRow | null>(null);

  let removeTarget = $state<UserRow | null>(null);
  let removeConfirmOpen = $state(false);
  let removeFocusIdx = 0;

  let sheetScopeEl = $state<HTMLDivElement | null>(null);
  let loadSeq = 0;
  let wasOpen = false;

  function authLabel(mode: string): string {
    if (mode === 'cloudflare') return 'Sign-in via Cloudflare Access';
    if (mode === 'proxy') return 'Sign-in via proxy';
    return 'Local mode · no sign-in';
  }

  function personMeta(u: UserRow): string {
    return formatPersonMeta(u);
  }

  function lastSeenText(u: UserRow): string {
    return formatPersonActivity(u, fmtRelativeTimeInline);
  }

  async function load(silent = false) {
    const seq = ++loadSeq;
    const retryingFromError = !silent && !hasLoadedOnce && Boolean(loadError);
    if (!silent) {
      loading = true;
    }
    try {
      const res = await api.listUsers();
      if (seq !== loadSeq) return;
      users = res.users || [];
      allTags = res.all_tags || [];
      authMode = res.auth_mode || 'none';
      hasLoadedOnce = true;
      loadError = '';
      if (retryingFromError) {
        await tick();
        const heading = sheetScopeEl?.querySelector<HTMLElement>('dialog[open] .vv-dialog-title');
        heading?.focus({ preventScroll: true });
      }
    } catch (e: unknown) {
      if (seq === loadSeq) {
        const msg = e instanceof Error && e.message ? e.message : 'Failed to load users';
        if (!hasLoadedOnce) {
          loadError = msg;
        } else if (!silent) {
          onNotify(msg, true);
        }
      }
    } finally {
      if (seq === loadSeq) loading = false;
    }
  }

  $effect(() => {
    if (open && !wasOpen) {
      loadError = '';
      void load(false);
    } else if (!open && wasOpen) {
      loadSeq++;
      loading = false;
      formOpen = false;
      editingUser = null;
      removeConfirmOpen = false;
      removeTarget = null;
    }
    wasOpen = open;
  });

  function openAddDialog() {
    formMode = 'add';
    editingUser = null;
    formOpen = true;
  }

  function openEditDialog(u: UserRow) {
    formMode = 'edit';
    editingUser = u;
    formOpen = true;
  }

  function requestRemove(u: UserRow) {
    removeTarget = u;
    removeFocusIdx = Math.max(
      0,
      users.filter((x) => !x.env_admin && x.id !== currentUserId).findIndex((x) => x.id === u.id)
    );
    removeConfirmOpen = true;
  }

  async function confirmRemove() {
    const u = removeTarget;
    if (!u) return;
    await api.deleteUser(u.id);
    users = users.filter((x) => x.id !== u.id);
    onNotify(`Removed ${u.display_name || u.id}`);
    await load(true);
  }

  function handleRemoveDone() {
    removeTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(sheetScopeEl, '[data-focus-action="user-remove"]', removeFocusIdx);
    });
  }
</script>

<div class="usr-sheet-scope" bind:this={sheetScopeEl}>
  <Dialog
    bind:open
    title="Family and users"
    subtitle={hasLoadedOnce ? authLabel(authMode) : undefined}
    placement="end"
  >
    {#if loading && !hasLoadedOnce && !loadError}
      <div class="usr-loading" role="status" aria-busy="true">
        <span class="usr-sr-only">Loading people</span>
        <div class="usr-sk-row">
          <Skeleton width="title" />
          <Skeleton width="short" size="sm" />
        </div>
        <div class="usr-sk-row">
          <Skeleton width="full" />
          <Skeleton width="short" size="sm" />
        </div>
      </div>
    {:else if loadError && !hasLoadedOnce}
      <div class="usr-error-box" role="alert">
        <p class="usr-error-text">{loadError}</p>
        <Button variant="primary" busy={loading} onclick={() => void load(false)}>
          {loading ? 'Trying again…' : 'Try again'}
        </Button>
      </div>
    {:else}
      <p class="usr-hint">
        {#if authMode === 'none'}
          Everyone using this device is the admin. People you add here take effect once the server is behind a sign-in.
        {:else}
          People appear here the first time they sign in. Add someone ahead of time to choose their role or limit them to certain shelves.
        {/if}
      </p>

      <section class="usr-section" aria-labelledby="usr-people-heading">
        <div class="usr-section-head">
          <div class="usr-section-label">
            <h3 id="usr-people-heading" class="usr-section-title">People</h3>
            <span class="usr-section-count">{users.length}</span>
          </div>
          <Button variant="secondary" onclick={openAddDialog}>Add person</Button>
        </div>

        {#if users.length === 0}
          <p class="usr-empty">No one has signed in yet.</p>
        {:else}
          <div class="usr-list">
            {#each users as u (u.id)}
              {@const displayName = u.display_name || u.id}
              {@const isSelf = u.id === currentUserId}
              <div class="usr-row">
                <p class="usr-name">
                  <span>{displayName}</span>
                  {#if isSelf}
                    <span class="usr-self">You</span>
                  {/if}
                </p>
                {#if u.display_name && u.display_name !== u.id}
                  <p class="usr-id">{u.id}</p>
                {/if}
                <p class="usr-meta">{personMeta(u)}</p>
                <p class="usr-seen usr-tabular">{lastSeenText(u)}</p>
                <div class="usr-actions">
                  <Button
                    variant="ghost"
                    ariaLabel={`Edit ${displayName}`}
                    onclick={() => openEditDialog(u)}
                  >
                    Edit
                  </Button>
                  {#if !u.env_admin && !isSelf}
                    <span class="usr-focus-slot" data-focus-action="user-remove">
                      <Button
                        variant="ghost"
                        ariaLabel={`Remove ${displayName}`}
                        onclick={() => requestRemove(u)}
                      >
                        Remove
                      </Button>
                    </span>
                  {/if}
                </div>
              </div>
            {/each}
          </div>
        {/if}
      </section>
    {/if}
  </Dialog>
</div>

<PersonFormDialog
  bind:open={formOpen}
  sheetOpen={open}
  mode={formMode}
  user={editingUser}
  {currentUserId}
  {allTags}
  onSaved={() => load(true)}
  {onNotify}
/>

<ConfirmDialog
  bind:open={removeConfirmOpen}
  title={removeTarget ? `Remove ${removeTarget.display_name || removeTarget.id}?` : 'Remove person?'}
  message={removeTarget
    ? `${removeTarget.id} loses access, and their reading history is deleted.`
    : ''}
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmRemove}
  onafterconfirm={handleRemoveDone}
  oncancel={() => {
    removeTarget = null;
  }}
/>

<style>
  .usr-sheet-scope {
    display: contents;
    --dialog-side-w: var(--dialog-side-w-wide);
  }

  .usr-focus-slot {
    display: contents;
  }

  .usr-sr-only {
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

  .usr-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .usr-sk-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-bottom: var(--space-4);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .usr-sk-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .usr-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .usr-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .usr-hint {
    margin: 0 0 var(--space-4);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .usr-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .usr-section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .usr-section-label {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .usr-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .usr-section-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
    font-variant-numeric: tabular-nums;
  }

  .usr-empty {
    margin: var(--space-2) 0 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .usr-list {
    display: flex;
    flex-direction: column;
  }

  .usr-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    min-width: 0;
  }

  .usr-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .usr-name {
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .usr-self {
    font-size: var(--text-xs);
    font-weight: var(--weight-regular);
    color: var(--color-ink-secondary);
  }

  .usr-id {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .usr-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .usr-seen {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .usr-tabular {
    font-variant-numeric: tabular-nums;
  }

  .usr-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    margin-top: var(--space-1);
    margin-left: calc(var(--space-3) * -1);
  }
</style>
