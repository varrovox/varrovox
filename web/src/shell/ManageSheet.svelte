<script lang="ts">
  import { Dialog, Icon, ListRow } from '../lib/ui';

  interface Props {
    open?: boolean;
    isAdmin: boolean;
    isDesktop?: boolean;
    authExpired?: boolean;
    authMode?: string | null;
    sourceUrl?: string;
    showIdentity: boolean;
    userName: string;
    offlineSupported: boolean;
    savedOfflineCount: number;
    isOffline: boolean;
    isStandalone: boolean;
    discoverEnabled: boolean;
    pendingRequests: number;
    pendingMatches: number;
    unresolvedFlags?: number;
    activeJobsCount: number;
    failedJobsCount: number;
    onOpenAdmin: () => void;
    onOpenOffline: () => void;
    onReconnect: () => void;
    onOpenSync: () => void;
    onInstall: () => void;
    onOpenRequests: () => void;
    onOpenAddBook: () => void;
    onChooseBooks: () => void;
    onOpenAccount?: () => void;
    onSignOut?: () => void;
  }

  let {
    open = $bindable(false),
    isAdmin,
    isDesktop = false,
    authExpired = false,
    authMode = null,
    sourceUrl = 'https://github.com/varrovox/varrovox',
    showIdentity,
    userName,
    offlineSupported,
    savedOfflineCount,
    isOffline,
    isStandalone,
    discoverEnabled,
    pendingRequests,
    pendingMatches,
    unresolvedFlags = 0,
    activeJobsCount,
    failedJobsCount,
    onOpenAdmin,
    onOpenOffline,
    onReconnect,
    onOpenSync,
    onInstall,
    onOpenRequests,
    onOpenAddBook,
    onChooseBooks,
    onOpenAccount,
    onSignOut,
  }: Props = $props();

  let dialogTitle = $derived(isAdmin && !isDesktop ? 'Manage' : 'More');
  let dialogSubtitle = $derived(
    showIdentity && userName ? `${userName} · ${isAdmin ? 'Admin' : 'Reader'}` : undefined
  );

  let showReaderRequests = $derived(
    !isAdmin && !isOffline && !authExpired && (discoverEnabled || pendingRequests > 0)
  );
  let showAdminSections = $derived(isAdmin && !isOffline && !authExpired);
  let showLocalAccount = $derived(authMode === 'local' && !authExpired && Boolean(onSignOut));
  let resolvedSourceUrl = $derived(
    /^https?:\/\//i.test(sourceUrl) ? sourceUrl : 'https://github.com/varrovox/varrovox'
  );

  let attentionCount = $derived(pendingRequests + pendingMatches + unresolvedFlags);
  let requestsMeta = $derived(pendingRequests > 0 ? `${pendingRequests} pending` : '');
  let savedMeta = $derived(`${savedOfflineCount} on this device`);

  function run(action: () => void) {
    open = false;
    action();
  }
</script>

{#snippet chevronMeta(text = '')}
  <span class="qs-trailing">
    {#if text}
      <span class="qs-meta-neutral">{text}</span>
    {/if}
    <Icon name="chevron-right" size="sm" />
  </span>
{/snippet}

{#snippet thisDeviceSection()}
  <section class="qs-sheet-group">
    <h3 class="qs-sheet-group-title">This device</h3>
    <div class="qs-sheet-rows">
      {#if authExpired}
        <ListRow title="Reload to sign in" onclick={() => window.location.reload()}>
          {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
        </ListRow>
      {:else}
        {#if offlineSupported}
          <ListRow title="Saved offline" onclick={() => run(onOpenOffline)}>
            {#snippet leading()}<Icon name="download" size="md" />{/snippet}
            {#snippet trailing()}{@render chevronMeta(savedMeta)}{/snippet}
          </ListRow>
        {/if}

        {#if isOffline}
          <ListRow title="Reconnect" onclick={() => run(onReconnect)}>
            {#snippet leading()}<Icon name="refresh" size="md" />{/snippet}
          </ListRow>
        {:else}
          <ListRow
            title="Connect an e-reader"
            subtitle="OPDS · Kobo · KOReader"
            onclick={() => run(onOpenSync)}
          >
            {#snippet leading()}<Icon name="device" size="md" />{/snippet}
            {#snippet trailing()}{@render chevronMeta()}{/snippet}
          </ListRow>

          {#if !isStandalone}
            <ListRow title="Install app" onclick={() => run(onInstall)}>
              {#snippet leading()}<Icon name="install" size="md" />{/snippet}
              {#snippet trailing()}{@render chevronMeta()}{/snippet}
            </ListRow>
          {/if}
        {/if}
      {/if}
    </div>
  </section>
{/snippet}

<Dialog bind:open title={dialogTitle} subtitle={dialogSubtitle}>
  {#if showAdminSections}
    <section class="qs-sheet-group qs-mobile-admin-group">
      <h3 class="qs-sheet-group-title">Server</h3>
      <div class="qs-sheet-rows">
        <ListRow
          title="Admin dashboard"
          subtitle="Activity, people, libraries, jobs and system"
          onclick={() => run(onOpenAdmin)}
        >
          {#snippet leading()}<Icon name="sliders" size="md" />{/snippet}
          {#snippet trailing()}
            <span class="qs-trailing">
              {#if failedJobsCount > 0}
                <span class="qs-meta-danger">{failedJobsCount} failed</span>
              {:else if activeJobsCount > 0}
                <span class="qs-meta-neutral">{activeJobsCount} running</span>
              {:else if attentionCount > 0}
                <span class="qs-meta-neutral">{attentionCount} waiting</span>
              {/if}
              <Icon name="chevron-right" size="sm" />
            </span>
          {/snippet}
        </ListRow>
      </div>
    </section>

    <section class="qs-sheet-group">
      <h3 class="qs-sheet-group-title">Quick actions</h3>
      <div class="qs-sheet-rows">
        <ListRow
          title="Add book"
          subtitle="Ebook, document or audiobook"
          onclick={() => run(onOpenAddBook)}
        >
          {#snippet leading()}<Icon name="plus" size="md" />{/snippet}
          {#snippet trailing()}{@render chevronMeta()}{/snippet}
        </ListRow>

        <ListRow
          title="Choose books"
          subtitle="Add several to a series, a collection or a shelf"
          onclick={() => run(onChooseBooks)}
        >
          {#snippet leading()}<Icon name="check" size="md" />{/snippet}
        </ListRow>
      </div>
    </section>

    {@render thisDeviceSection()}
  {:else}
    {@render thisDeviceSection()}

    {#if showReaderRequests}
      <section class="qs-sheet-group">
        <h3 class="qs-sheet-group-title">Library</h3>
        <div class="qs-sheet-rows">
          <ListRow title="My requests" onclick={() => run(onOpenRequests)}>
            {#snippet leading()}<Icon name="request" size="md" />{/snippet}
            {#snippet trailing()}{@render chevronMeta(requestsMeta)}{/snippet}
          </ListRow>
        </div>
      </section>
    {/if}
  {/if}

  {#if showLocalAccount}
    <section class="qs-sheet-group">
      <h3 class="qs-sheet-group-title">Account</h3>
      <div class="qs-sheet-rows">
        {#if !isOffline && onOpenAccount}
          <ListRow
            title="Change password"
            subtitle="Password and signed-in devices"
            onclick={() => run(onOpenAccount)}
          >
            {#snippet leading()}<Icon name="lock" size="md" />{/snippet}
            {#snippet trailing()}{@render chevronMeta()}{/snippet}
          </ListRow>
        {/if}
        {#if onSignOut}
          <ListRow
            title="Sign out"
            subtitle={isOffline ? 'Locks this device now; clears server session when back online' : undefined}
            onclick={() => run(onSignOut)}
          >
            {#snippet leading()}<Icon name="log-out" size="md" />{/snippet}
          </ListRow>
        {/if}
      </div>
    </section>
  {/if}

  <footer class="qs-sheet-about">
    <span class="qs-sheet-about-copy">Varrovox · © 2026 Varrovox contributors · Free software under GNU AGPL-3.0 (no warranty)</span>
    <span class="qs-sheet-about-links">
      <a
        class="qs-sheet-about-link"
        href="/legal/license"
        target="_blank"
        rel="noopener noreferrer"
      >
        GNU AGPL-3.0
      </a>
      <span aria-hidden="true">·</span>
      <a
        class="qs-sheet-about-link"
        href="/legal/notices"
        target="_blank"
        rel="noopener noreferrer"
      >
        Notices
      </a>
      <span aria-hidden="true">·</span>
      <a
        class="qs-sheet-about-link"
        href={resolvedSourceUrl}
        target="_blank"
        rel="noopener noreferrer"
      >
        Source
      </a>
    </span>
  </footer>
</Dialog>

<style>
  .qs-sheet-group {
    padding: var(--space-4) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .qs-sheet-group:first-child {
    padding-top: 0;
  }

  .qs-sheet-group:last-of-type {
    padding-bottom: 0;
    border-bottom: 0;
  }

  .qs-sheet-group-title {
    margin: 0 0 var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .qs-sheet-rows {
    display: flex;
    flex-direction: column;
  }

  .qs-trailing {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    color: var(--color-ink-tertiary);
    white-space: nowrap;
  }

  .qs-meta-neutral {
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  .qs-meta-danger {
    font-size: var(--text-xs);
    font-weight: var(--weight-medium);
    color: var(--color-danger);
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }

  .qs-sheet-about {
    margin-top: var(--space-4);
    padding-top: var(--space-3);
    border-top: var(--border-hairline) solid var(--color-line);
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .qs-sheet-about-links {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
  }

  .qs-sheet-about-link {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    color: var(--color-ink-secondary);
    text-decoration: none;
  }

  @media (min-width: 960px) {
    .qs-mobile-admin-group {
      display: none;
    }

    .qs-mobile-admin-group + .qs-sheet-group {
      padding-top: 0;
    }
  }

  @media (hover: hover) and (pointer: fine) {
    .qs-sheet-about-link:hover {
      color: var(--color-ink);
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
