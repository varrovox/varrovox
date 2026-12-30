<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    formatImportLabel,
    type ActiveImportState,
    type AdminActivityEntry,
    type BookRequestRow,
    type BookSummary,
    type JobRow,
    type UserRow,
  } from '../../lib/api';
  import { formatActivityProgress, formatAuthModeLabel, formatDeviceLabel } from '../../lib/admin';
  import { covers } from '../../lib/covers.svelte';
  import { displayBookTitle, fmtRelativeTime, fmtRelativeTimeInline } from '../../lib/format';
  import { ACCEPTED_EBOOK_EXTENSIONS, isSupportedEbookFilename } from '../../lib/importFormats';
  import { formatPersonAccessStatus, formatPersonActivity, formatPersonMeta } from '../../lib/personForm';
  import { handleNavLink } from '../../lib/router';
  import {
    Button,
    ConfirmDialog,
    Cover,
    Disclosure,
    Icon,
    ProgressBar,
    Skeleton,
    focusAfterRowRemoval,
  } from '../../lib/ui';
  import PersonFormDialog from '../../shell/PersonFormDialog.svelte';
  import UserAccessDialog from '../../shell/UserAccessDialog.svelte';

  interface Props {
    currentUserId: string;
    books: BookSummary[];
    activeGutenbergImports: Record<number, ActiveImportState>;
    activeRequestImports: Record<string, ActiveImportState>;
    onImportGutenberg: (req: {
      gutenberg_id: number;
      title?: string;
      author?: string;
      request_id?: string;
    }) => Promise<boolean>;
    onJobCreated: (job: JobRow) => void;
    onOpenBook: (slug: string) => void;
    onRequestsCountChange: (pendingCount: number) => void;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    currentUserId,
    books,
    activeGutenbergImports,
    activeRequestImports,
    onImportGutenberg,
    onJobCreated,
    onOpenBook,
    onRequestsCountChange,
    onNotify,
  }: Props = $props();

  let users = $state<UserRow[]>([]);
  let allTags = $state<string[]>([]);
  let authMode = $state('none');
  let requests = $state<BookRequestRow[]>([]);
  let loading = $state(false);
  let hasLoadedOnce = $state(false);
  let loadError = $state('');

  let expandedUserId = $state('');
  let userActivityById = $state<Record<string, AdminActivityEntry[]>>({});
  let loadingUserActivityId = $state('');
  let userActivityError = $state('');

  let formOpen = $state(false);
  let formMode = $state<'add' | 'edit'>('add');
  let editingUser = $state<UserRow | null>(null);

  let accessOpen = $state(false);
  let accessTargetId = $state('');
  let accessTarget = $derived(users.find((u) => u.id === accessTargetId) ?? null);
  let currentActorIsEnvAdmin = $derived(
    Boolean(users.find((u) => u.id === currentUserId)?.env_admin)
  );
  let existingUserIds = $derived(users.map((u) => u.id));

  let removeTarget = $state<UserRow | null>(null);
  let removeConfirmOpen = $state(false);
  let removeFocusIdx = 0;

  type RequestBusyAction = { id: string; kind: 'gutenberg' | 'upload' | 'dismiss' | 'remove' };
  let busyReqAction = $state<RequestBusyAction | null>(null);
  let historyOpen = $state(false);
  let uploadInput = $state<HTMLInputElement | null>(null);
  let uploadTarget = $state<BookRequestRow | null>(null);

  let scopeEl = $state<HTMLDivElement | null>(null);
  let loadSeq = 0;
  let historyInit = false;

  let booksBySlug = $derived(new Map(books.map((b) => [b.slug, b])));
  let pendingRequests = $derived(requests.filter((r) => r.status === 'pending'));
  let historyRequests = $derived(requests.filter((r) => r.status !== 'pending'));

  function isReqBusy(id: string, kind: RequestBusyAction['kind']): boolean {
    return busyReqAction?.id === id && busyReqAction.kind === kind;
  }

  function requestImportState(r: BookRequestRow): ActiveImportState | undefined {
    if (r.gutenberg_id > 0 && activeGutenbergImports[r.gutenberg_id]) {
      return activeGutenbergImports[r.gutenberg_id];
    }
    return activeRequestImports[r.id];
  }

  function formatReadingCounts(u: UserRow): string {
    const inProg = u.in_progress_count ?? 0;
    const fin = u.finished_count ?? 0;
    const parts: string[] = [];
    if (inProg > 0) parts.push(`${inProg} reading`);
    if (fin > 0) parts.push(`${fin} finished`);
    return parts.join(' · ');
  }

  export async function reload(silent = false) {
    const seq = ++loadSeq;
    if (!silent) {
      loading = true;
      loadError = '';
    }
    try {
      const [userRes, reqRes] = await Promise.all([api.listUsers(), api.listRequests()]);
      if (seq !== loadSeq) return;
      users = userRes.users || [];
      allTags = userRes.all_tags || [];
      authMode = userRes.auth_mode || 'none';
      const list = reqRes.requests || [];
      requests = list;
      if (!historyInit) {
        historyInit = true;
        historyOpen = list.length > 0 && list.every((r) => r.status !== 'pending');
      }
      onRequestsCountChange(reqRes.pending_count || 0);
      hasLoadedOnce = true;
      loadError = '';
    } catch (e: unknown) {
      if (seq === loadSeq) {
        const msg = e instanceof Error && e.message ? e.message : 'Failed to load people and requests';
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
    void reload(false);
  });

  async function toggleUserActivity(userId: string) {
    if (expandedUserId === userId) {
      expandedUserId = '';
      userActivityError = '';
      return;
    }
    expandedUserId = userId;
    userActivityError = '';
    loadingUserActivityId = userId;
    try {
      const res = await api.getAdminUserActivity(userId);
      userActivityById = { ...userActivityById, [userId]: res.items || [] };
    } catch (e: unknown) {
      if (expandedUserId === userId) {
        userActivityError =
          e instanceof Error && e.message ? e.message : 'Could not load reading activity';
      }
    } finally {
      if (loadingUserActivityId === userId) loadingUserActivityId = '';
    }
  }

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

  function openAccessDialog(u: UserRow) {
    accessTargetId = u.id;
    accessOpen = true;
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
    if (expandedUserId === u.id) expandedUserId = '';
    onNotify(`Removed ${u.display_name || u.id}`);
    await reload(true);
  }

  function handleRemoveDone() {
    removeTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(scopeEl, '[data-focus-action="user-remove"]', removeFocusIdx, '#ap-people-heading');
    });
  }

  async function importGutenberg(r: BookRequestRow) {
    if (!r.gutenberg_id || busyReqAction || requestImportState(r)) return;
    busyReqAction = { id: r.id, kind: 'gutenberg' };
    try {
      await onImportGutenberg({
        gutenberg_id: r.gutenberg_id,
        title: r.title,
        author: r.author,
        request_id: r.id,
      });
    } finally {
      busyReqAction = null;
    }
  }

  function triggerUploadFor(r: BookRequestRow) {
    if (busyReqAction || requestImportState(r)) return;
    uploadTarget = r;
    uploadInput?.click();
  }

  async function handleUploadFile(files: FileList | null) {
    const target = uploadTarget;
    uploadTarget = null;
    if (!files || files.length === 0 || !target) return;
    const f = files[0];
    if (!isSupportedEbookFilename(f.name)) {
      onNotify('Unsupported file format — choose an EPUB, AZW3, MOBI, FB2, document, or PDF', true);
      if (uploadInput) uploadInput.value = '';
      return;
    }
    busyReqAction = { id: target.id, kind: 'upload' };
    try {
      const job = await api.importBook(f, undefined, target.id);
      onJobCreated(job);
      onNotify(`Adding “${target.title}” — request will mark fulfilled when ready`);
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Upload failed', true);
    } finally {
      busyReqAction = null;
      if (uploadInput) uploadInput.value = '';
    }
  }

  async function dismissRequest(r: BookRequestRow) {
    if (busyReqAction) return;
    const idx = Math.max(
      0,
      pendingRequests.findIndex((x) => x.id === r.id)
    );
    busyReqAction = { id: r.id, kind: 'dismiss' };
    try {
      await api.updateRequest(r.id, { status: 'dismissed' });
      await reload(true);
      busyReqAction = null;
      await tick();
      focusAfterRowRemoval(scopeEl, '[data-focus-action="dismiss"]', idx, '#ap-requests-heading');
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not dismiss request', true);
    } finally {
      busyReqAction = null;
    }
  }

  async function removeRequest(r: BookRequestRow) {
    if (busyReqAction) return;
    const idx = Math.max(
      0,
      historyRequests.findIndex((x) => x.id === r.id)
    );
    busyReqAction = { id: r.id, kind: 'remove' };
    try {
      await api.deleteRequest(r.id);
      await reload(true);
      busyReqAction = null;
      await tick();
      focusAfterRowRemoval(scopeEl, '[data-focus-action="remove-history"]', idx, '#ap-requests-heading');
    } catch (e: unknown) {
      onNotify(e instanceof Error && e.message ? e.message : 'Could not remove request', true);
    } finally {
      busyReqAction = null;
    }
  }

  function coverForEntry(item: AdminActivityEntry): string | null {
    const known = booksBySlug.get(item.book_slug);
    if (known) return covers.forBook(known);
    return covers.forBook({
      slug: item.book_slug,
      cover_path: item.cover_path,
      updated_at: item.book_updated_at,
    });
  }
</script>

<input
  bind:this={uploadInput}
  type="file"
  accept={ACCEPTED_EBOOK_EXTENSIONS}
  hidden
  onchange={(e) => void handleUploadFile((e.target as HTMLInputElement).files)}
/>

<div class="ap-scope" bind:this={scopeEl}>
  {#if loading && !hasLoadedOnce && !loadError}
    <div class="ap-loading" role="status" aria-busy="true">
      <span class="sr-only">Loading people and requests</span>
      <Skeleton width="title" />
      <Skeleton width="full" size="sm" />
      <Skeleton width="title" />
      <Skeleton width="short" size="sm" />
    </div>
  {:else if loadError && !hasLoadedOnce}
    <div class="ap-error" role="alert">
      <p class="ap-error-text">{loadError}</p>
      <Button variant="primary" busy={loading} onclick={() => void reload(false)}>
        {loading ? 'Trying again…' : 'Try again'}
      </Button>
    </div>
  {:else}
    <div class="ap-stack">
      <!-- Household and users -->
      <section class="ap-section" aria-labelledby="ap-people-heading">
        <div class="ap-head">
          <div class="ap-head-copy">
            <div class="ap-head-line">
              <h2 id="ap-people-heading" class="ap-title" tabindex="-1">Family and users</h2>
              <span class="ap-count">{users.length}</span>
            </div>
            <p class="ap-sub">{formatAuthModeLabel(authMode)}</p>
          </div>
          <Button variant="secondary" onclick={openAddDialog}>Add person</Button>
        </div>

        <p class="ap-hint">
          {#if authMode === 'none'}
            Everyone using this device is the admin. People you add here take effect once the server uses sign-in.
          {:else if authMode === 'local'}
            Add family members with an invite link or password, choose their role, or limit them to certain shelves.
          {:else}
            People appear here the first time they sign in. Add someone ahead of time to choose their role or limit them to certain shelves.
          {/if}
        </p>

        {#if users.length === 0}
          <p class="ap-empty">No one has signed in yet.</p>
        {:else}
          <div class="ap-list">
            {#each users as u (u.id)}
              {@const displayName = u.display_name || u.id}
              {@const isSelf = u.id === currentUserId}
              {@const counts = formatReadingCounts(u)}
              {@const accessStatus = formatPersonAccessStatus(u, authMode)}
              {@const totalBooks = (u.in_progress_count ?? 0) + (u.finished_count ?? 0)}
              {@const isExpanded = expandedUserId === u.id}
              {@const userItems = userActivityById[u.id] ?? []}
              <div class="ap-user-row">
                <div class="ap-user-main">
                  <div class="ap-user-info">
                    <p class="ap-name">
                      <span>{displayName}</span>
                      {#if isSelf}
                        <span class="ap-self">You</span>
                      {/if}
                    </p>
                    {#if u.display_name && u.display_name !== u.id}
                      <p class="ap-id">{u.id}</p>
                    {/if}
                    <p class="ap-meta">{formatPersonMeta(u)}{accessStatus ? ` · ${accessStatus}` : ''}</p>
                    <p class="ap-seen ap-tabular">
                      {formatPersonActivity(u, fmtRelativeTimeInline)}{counts ? ` · ${counts}` : ''}
                    </p>
                  </div>

                  <div class="ap-actions">
                    {#if totalBooks > 0}
                      <Button
                        variant="ghost"
                        ariaLabel={`${isExpanded ? 'Hide' : 'Show'} reading history for ${displayName}`}
                        onclick={() => void toggleUserActivity(u.id)}
                      >
                        {isExpanded ? 'Hide books' : `Books (${totalBooks})`}
                      </Button>
                    {/if}
                    {#if authMode === 'local' && !isSelf && u.id !== 'default' && (!u.env_admin || currentActorIsEnvAdmin)}
                      <Button
                        variant="ghost"
                        ariaLabel={`Manage sign-in for ${displayName}`}
                        onclick={() => openAccessDialog(u)}
                      >
                        Sign-in
                      </Button>
                    {/if}
                    <Button
                      variant="ghost"
                      ariaLabel={`Edit ${displayName}`}
                      onclick={() => openEditDialog(u)}
                    >
                      Edit
                    </Button>
                    {#if !u.env_admin && !isSelf}
                      <span class="ap-focus-slot" data-focus-action="user-remove">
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

                {#if isExpanded}
                  <div class="ap-user-activity">
                    {#if loadingUserActivityId === u.id && userItems.length === 0}
                      <p class="ap-meta">Loading reading activity…</p>
                    {:else if userActivityError}
                      <p class="ap-error-text">{userActivityError}</p>
                    {:else if userItems.length === 0}
                      <p class="ap-meta">No reading or listening history yet.</p>
                    {:else}
                      <div class="ap-activity-list">
                        {#each userItems as item (item.book_slug)}
                          {@const title =
                            displayBookTitle(item.book_title, item.book_subtitle, item.book_series) ||
                            item.book_title}
                          {@const coverSrc = coverForEntry(item)}
                          {@const href = `#/books/${encodeURIComponent(item.book_slug)}`}
                          <a
                            class="ap-activity-row"
                            {href}
                            onclick={(e) => handleNavLink(e, () => onOpenBook(item.book_slug))}
                          >
                            <Cover
                              size="thumb"
                              src={coverSrc}
                              {title}
                              decorative
                              onerror={() => covers.markFailed(item.book_slug, coverSrc)}
                            />
                            <div class="ap-activity-copy">
                              <div class="ap-activity-top">
                                <span class="ap-activity-title">{title}</span>
                                <span class="ap-seen ap-tabular">{fmtRelativeTime(item.updated_at)}</span>
                              </div>
                              <p class="ap-meta ap-tabular">
                                {formatActivityProgress(item)} · {formatDeviceLabel(item.device)}
                              </p>
                              {#if !item.finished_at && item.percent > 0}
                                <div class="ap-bar">
                                  <ProgressBar
                                    value={item.percent}
                                    label={`${title} progress`}
                                    tone="narrator"
                                  />
                                </div>
                              {/if}
                            </div>
                          </a>
                        {/each}
                      </div>
                    {/if}
                  </div>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </section>

      <!-- Book requests -->
      <section class="ap-section" aria-labelledby="ap-requests-heading">
        <div class="ap-head">
          <div class="ap-head-line">
            <h2 id="ap-requests-heading" class="ap-title" tabindex="-1">Book requests</h2>
            {#if pendingRequests.length > 0}
              <span class="ap-count">{pendingRequests.length} pending</span>
            {/if}
          </div>
        </div>

        {#if requests.length === 0}
          <p class="ap-empty">
            When family members search for a book that isn't in your library yet, their requests appear here.
          </p>
        {:else}
          {#if pendingRequests.length > 0}
            <div class="ap-list">
              {#each pendingRequests as r (r.id)}
                {@const impState = requestImportState(r)}
                {@const anyBusy = Boolean(busyReqAction)}
                {@const gutBusy = isReqBusy(r.id, 'gutenberg')}
                {@const uploadBusy = isReqBusy(r.id, 'upload')}
                {@const dismissBusy = isReqBusy(r.id, 'dismiss')}
                <div class="ap-req-row">
                  <div class="ap-req-top">
                    <Cover
                      size="thumb"
                      src={covers.forExternalUrl(`req:${r.id}`, r.cover_url)}
                      title={r.title}
                      decorative
                      onerror={() => covers.markExternalFailed(`req:${r.id}`, r.cover_url)}
                    />
                    <div class="ap-req-info">
                      <p class="ap-name">{r.title}</p>
                      <p class="ap-meta ap-tabular">
                        {r.author || 'Unknown author'}{r.year ? ` · ${r.year}` : ''}
                      </p>
                      <p class="ap-seen">
                        Requested by <span class="ap-req-user">{r.user_name || r.user_id}</span> · {fmtRelativeTime(
                          r.created_at
                        )}
                      </p>
                      {#if r.note}
                        <p class="ap-req-note">“{r.note}”</p>
                      {/if}
                    </div>
                  </div>

                  <div class="ap-req-actions">
                    {#if r.gutenberg_id > 0}
                      <Button
                        variant={impState ? 'secondary' : 'primary'}
                        busy={gutBusy}
                        disabled={(anyBusy && !gutBusy) || Boolean(impState)}
                        onclick={() => void importGutenberg(r)}
                      >
                        {#if impState}
                          {formatImportLabel(impState, false)}
                        {:else if gutBusy}
                          Adding…
                        {:else}
                          Add free EPUB
                        {/if}
                      </Button>
                    {/if}
                    <Button
                      variant={r.gutenberg_id === 0 && !impState ? 'primary' : 'secondary'}
                      busy={uploadBusy}
                      disabled={(anyBusy && !uploadBusy) || Boolean(impState)}
                      onclick={() => triggerUploadFor(r)}
                    >
                      {#if r.gutenberg_id === 0 && impState}
                        {formatImportLabel(impState, false)}
                      {:else if uploadBusy}
                        Uploading…
                      {:else}
                        Upload EPUB
                      {/if}
                    </Button>
                    <span class="ap-focus-slot" data-focus-action="dismiss">
                      <Button
                        variant="ghost"
                        busy={dismissBusy}
                        disabled={(anyBusy && !dismissBusy) || Boolean(impState)}
                        onclick={() => void dismissRequest(r)}
                      >
                        {dismissBusy ? 'Dismissing…' : 'Dismiss'}
                      </Button>
                    </span>
                  </div>

                  {#if r.links && r.links.length > 0}
                    <div class="ap-req-links">
                      {#each r.links.slice(0, 4) as lk (lk.id)}
                        <a
                          class="ap-ext-link"
                          href={lk.url}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          <span>{lk.label}</span>
                          <Icon name="external" size="sm" />
                          <span class="sr-only">{' (opens in a new tab)'}</span>
                        </a>
                      {/each}
                    </div>
                  {/if}
                </div>
              {/each}
            </div>
          {:else}
            <p class="ap-empty">No pending book requests.</p>
          {/if}

          {#if historyRequests.length > 0}
            <div class="ap-req-history">
              <Disclosure label={`Recent requests (${historyRequests.length})`} bind:open={historyOpen}>
                <div class="ap-list">
                  {#each historyRequests as r (r.id)}
                    {@const removeBusy = isReqBusy(r.id, 'remove')}
                    <div class="ap-req-row">
                      <div class="ap-req-history-head">
                        <div class="ap-req-info">
                          <p class="ap-name">{r.title}</p>
                          <p class="ap-meta ap-tabular">
                            {r.author || 'Unknown author'} · {r.user_name || r.user_id} · {fmtRelativeTime(
                              r.updated_at || r.created_at
                            )}
                          </p>
                        </div>
                        <span class="ap-status">
                          {#if r.status === 'fulfilled'}
                            <Icon name="check" size="sm" />
                            <span>Added</span>
                          {:else}
                            <span>Dismissed</span>
                          {/if}
                        </span>
                      </div>
                      <div class="ap-req-actions">
                        {#if r.status === 'fulfilled' && r.book_slug}
                          <Button variant="secondary" onclick={() => onOpenBook(r.book_slug)}>
                            Open book
                          </Button>
                        {/if}
                        <span class="ap-focus-slot" data-focus-action="remove-history">
                          <Button
                            variant="ghost"
                            busy={removeBusy}
                            disabled={Boolean(busyReqAction) && !removeBusy}
                            onclick={() => void removeRequest(r)}
                          >
                            {removeBusy ? 'Removing…' : 'Remove'}
                          </Button>
                        </span>
                      </div>
                    </div>
                  {/each}
                </div>
              </Disclosure>
            </div>
          {/if}
        {/if}
      </section>
    </div>
  {/if}
</div>

<PersonFormDialog
  bind:open={formOpen}
  mode={formMode}
  {authMode}
  user={editingUser}
  {existingUserIds}
  {currentUserId}
  {allTags}
  onSaved={() => reload(true)}
  {onNotify}
/>

<UserAccessDialog
  bind:open={accessOpen}
  user={accessTarget}
  onChanged={() => reload(true)}
  {onNotify}
/>

<ConfirmDialog
  bind:open={removeConfirmOpen}
  title={removeTarget ? `Remove ${removeTarget.display_name || removeTarget.id}?` : 'Remove person?'}
  message={removeTarget ? `${removeTarget.id} loses access, and their reading history is deleted.` : ''}
  confirmLabel="Remove"
  tone="danger"
  onconfirm={confirmRemove}
  onafterconfirm={handleRemoveDone}
  oncancel={() => {
    removeTarget = null;
  }}
/>

<style>
  .ap-scope {
    display: contents;
  }

  .ap-focus-slot {
    display: contents;
  }

  .ap-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .ap-error {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .ap-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
  }

  .ap-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .ap-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ap-section:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ap-head {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .ap-head-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ap-head-line {
    display: inline-flex;
    align-items: baseline;
    gap: var(--space-2);
  }

  .ap-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .ap-title:focus {
    outline: none;
  }

  .ap-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ap-sub {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .ap-count {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-variant-numeric: tabular-nums;
    color: var(--color-ink-tertiary);
  }

  .ap-hint,
  .ap-empty {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .ap-list {
    display: flex;
    flex-direction: column;
  }

  .ap-user-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ap-user-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ap-user-main {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .ap-user-info {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .ap-name {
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

  .ap-self {
    font-size: var(--text-xs);
    font-weight: var(--weight-regular);
    color: var(--color-ink-secondary);
  }

  .ap-id,
  .ap-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: break-word;
  }

  .ap-seen {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-tertiary);
  }

  .ap-tabular {
    font-variant-numeric: tabular-nums;
  }

  .ap-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-1);
    margin-left: calc(var(--space-3) * -1);
  }

  .ap-user-activity {
    padding-left: var(--space-4);
    border-left: var(--border-indicator) solid var(--color-line);
  }

  .ap-activity-list {
    display: flex;
    flex-direction: column;
  }

  .ap-activity-row {
    display: flex;
    align-items: center;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    color: inherit;
    text-decoration: none;
    touch-action: manipulation;
  }

  .ap-activity-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ap-activity-row:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ap-activity-copy {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ap-activity-top {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .ap-activity-title {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
    overflow-wrap: break-word;
  }

  .ap-bar {
    margin-top: var(--space-1);
    max-width: var(--search-desktop-w);
  }

  .ap-req-row {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .ap-req-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .ap-req-top,
  .ap-req-history-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--space-3);
  }

  .ap-req-info {
    flex: 1 1 auto;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ap-req-user {
    color: var(--color-ink);
    font-weight: var(--weight-medium);
  }

  .ap-req-note {
    margin: var(--space-1) 0 0;
    font-family: var(--font-serif);
    font-size: var(--text-sm);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .ap-req-actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .ap-req-links {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-3);
  }

  .ap-ext-link {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    min-height: var(--tap-min);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
    text-decoration: none;
  }

  .ap-ext-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .ap-status {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    flex-shrink: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .ap-req-history {
    margin-top: var(--space-2);
  }

  @media (min-width: 640px) {
    .ap-user-main {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
    }

    .ap-actions {
      margin-left: 0;
      flex-shrink: 0;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .ap-activity-row:hover .ap-activity-title,
    .ap-ext-link:hover {
      color: var(--color-ink);
      text-decoration: underline;
      text-decoration-color: var(--color-line-strong);
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
