<script lang="ts">
  import { onDestroy, tick } from 'svelte';
  import {
    createMyToken,
    fmtRelativeTime,
    listMyTokens,
    revokeMyToken,
    type APITokenInfo,
    type CreatedAPIToken,
  } from '../lib/api';
  import {
    Button,
    ConfirmDialog,
    Dialog,
    Field,
    RadioList,
    Select,
    Skeleton,
    focusAfterRowRemoval,
    type RadioOption,
    type SelectOption,
  } from '../lib/ui';

  interface Props {
    open?: boolean;
    authMode?: string;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), authMode = '', onNotify }: Props = $props();

  const scopeOptions: readonly RadioOption[] = [
    {
      value: 'read',
      label: 'Read only',
      hint: 'Inspect books, series, pronunciation scans, and job status',
    },
    {
      value: 'write',
      label: 'Read and write',
      hint: 'Organize series, edit metadata and lexicons, and start audio jobs',
    },
  ];

  const expiryOptions: readonly SelectOption[] = [
    { value: '0', label: 'Never expires' },
    { value: '30', label: '30 days' },
    { value: '90', label: '90 days' },
    { value: '365', label: '1 year' },
  ];

  let tokens = $state<APITokenInfo[]>([]);
  let loading = $state(false);
  let errMsg = $state('');

  let nameInput = $state('');
  let nameError = $state('');
  let scopeInput = $state<string>('write');
  let expiryInput = $state<string>('90');
  let creating = $state(false);
  let created = $state<CreatedAPIToken | null>(null);

  let revokeTarget = $state<APITokenInfo | null>(null);
  let revokeIndex = $state(-1);
  let revoking = $state(false);
  let listContainer = $state<HTMLElement | null>(null);

  let copiedKey = $state('');
  let copyAnnouncement = $state('');
  let copyTimer: ReturnType<typeof setTimeout> | null = null;

  let origin = $derived(typeof window !== 'undefined' ? window.location.origin : '');
  let setupCommand = $derived(
    created && origin
      ? `vv config init --url ${origin} --token-stdin`
      : 'vv config init --token-stdin'
  );

  let wasOpen = false;
  $effect(() => {
    if (open && !wasOpen) {
      void load();
    } else if (!open && wasOpen) {
      // Clear sensitive one-time token state immediately when closed.
      created = null;
      nameError = '';
      revokeTarget = null;
      copiedKey = '';
      copyAnnouncement = '';
    }
    wasOpen = open;
  });

  async function load() {
    loading = true;
    errMsg = '';
    try {
      tokens = await listMyTokens();
    } catch (e: unknown) {
      errMsg = e instanceof Error && e.message ? e.message : 'Failed to load API tokens';
    } finally {
      loading = false;
    }
  }

  async function handleCreate(e: SubmitEvent) {
    e.preventDefault();
    const trimmed = nameInput.trim();
    if (!trimmed) {
      nameError = 'Enter a name for this token';
      return;
    }
    if (trimmed.length > 80) {
      nameError = 'Name must be 80 characters or fewer';
      return;
    }
    nameError = '';
    creating = true;
    try {
      const scope = scopeInput === 'read' ? 'read' : 'write';
      const expiresInDays = Number.parseInt(expiryInput, 10) || 0;
      const res = await createMyToken({
        name: trimmed,
        scope,
        expires_in_days: expiresInDays,
      });
      created = res;
      nameInput = '';
      tokens = [
        {
          id: res.id,
          user_id: res.user_id,
          name: res.name,
          token_prefix: res.token_prefix,
          scope: res.scope,
          created_at: res.created_at,
          last_used_at: res.last_used_at,
          expires_at: res.expires_at,
        },
        ...tokens,
      ];
      onNotify('API token created');
    } catch (err: unknown) {
      onNotify(err instanceof Error && err.message ? err.message : 'Failed to create token', true);
    } finally {
      creating = false;
    }
  }

  function askRevoke(tok: APITokenInfo, idx: number) {
    revokeTarget = tok;
    revokeIndex = idx;
  }

  async function confirmRevoke() {
    if (!revokeTarget) return;
    const target = revokeTarget;
    const removedAt = revokeIndex;
    revoking = true;
    try {
      await revokeMyToken(target.id);
      tokens = tokens.filter((t) => t.id !== target.id);
      if (created?.id === target.id) {
        created = null;
      }
      revokeTarget = null;
      onNotify(`Revoked “${target.name}”`);
      await tick();
      focusAfterRowRemoval(listContainer, '[data-token-revoke]', removedAt);
    } catch (err: unknown) {
      onNotify(err instanceof Error && err.message ? err.message : 'Failed to revoke token', true);
    } finally {
      revoking = false;
    }
  }

  async function copyText(key: string, label: string, value: string) {
    try {
      await navigator.clipboard.writeText(value);
      copiedKey = key;
      copyAnnouncement = `${label} copied`;
      if (copyTimer) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => {
        copyTimer = null;
        if (copiedKey === key) copiedKey = '';
        copyAnnouncement = '';
      }, 1800);
    } catch {
      onNotify('Could not copy to clipboard', true);
    }
  }

  function handleFieldFocus(e: FocusEvent) {
    const target = e.target;
    if (target instanceof HTMLInputElement) {
      target.select();
    }
  }

  function formatDateShort(iso?: string): string {
    if (!iso) return '';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '';
    return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' });
  }

  function tokenMetaLine(tok: APITokenInfo): string {
    const parts: string[] = [tok.scope === 'read' ? 'Read only' : 'Read and write'];
    if (tok.last_used_at) {
      parts.push(`Used ${fmtRelativeTime(tok.last_used_at)}`);
    } else if (tok.created_at) {
      parts.push(`Created ${formatDateShort(tok.created_at)}`);
    }
    if (tok.expires_at) {
      parts.push(`Expires ${formatDateShort(tok.expires_at)}`);
    }
    return parts.join(' · ');
  }

  onDestroy(() => {
    if (copyTimer) {
      clearTimeout(copyTimer);
      copyTimer = null;
    }
  });
</script>

<Dialog
  bind:open
  title="API tokens"
  subtitle="Connect command-line tools and library assistants"
  placement="center"
>
  <span class="tok-sr-only" aria-live="polite">{copyAnnouncement}</span>

  {#if created}
    <section class="tok-reveal" aria-labelledby="tok-reveal-heading">
      <div class="tok-reveal-head">
        <h3 id="tok-reveal-heading" class="tok-section-title">Save your new token</h3>
        <Button variant="ghost" onclick={() => (created = null)}>Dismiss</Button>
      </div>
      <p class="tok-copy">
        Copy this token now. For your security, it will not be shown again once you close this
        dialog.
      </p>

      <div class="tok-field-row" onfocusin={handleFieldFocus}>
        <div class="tok-field-input">
          <Field label="API token" value={created.token} readonly mono />
        </div>
        <div class="tok-copy-action">
          <Button
            variant="primary"
            icon={copiedKey === 'raw' ? 'check' : 'copy'}
            onclick={() => void copyText('raw', 'API token', created!.token)}
          >
            {copiedKey === 'raw' ? 'Copied' : 'Copy'}
          </Button>
        </div>
      </div>

      <div class="tok-field-row" onfocusin={handleFieldFocus}>
        <div class="tok-field-input">
          <Field
            label="Setup command"
            hint="Run this in your terminal and paste the token when prompted."
            value={setupCommand}
            readonly
            mono
          />
        </div>
        <div class="tok-copy-action">
          <Button
            variant="secondary"
            icon={copiedKey === 'cmd' ? 'check' : 'copy'}
            onclick={() => void copyText('cmd', 'Setup command', setupCommand)}
          >
            {copiedKey === 'cmd' ? 'Copied' : 'Copy'}
          </Button>
        </div>
      </div>

      {#if authMode === 'cloudflare'}
        <p class="tok-note">
          Remote access through Cloudflare Access also requires a Cloudflare service token in your
          local configuration.
        </p>
      {/if}
    </section>
  {/if}

  <form class="tok-section" onsubmit={handleCreate} novalidate>
    <h3 class="tok-section-title">Create a token</h3>

    <Field
      label="Token name"
      placeholder="MacBook CLI or library assistant"
      bind:value={nameInput}
      error={nameError}
      maxlength={80}
    />

    <RadioList legend="Permissions" options={scopeOptions} bind:value={scopeInput} />

    <div class="tok-create-row">
      <div class="tok-expiry-wrap">
        <Select label="Expiration" options={expiryOptions} bind:value={expiryInput} />
      </div>
      <div class="tok-submit-wrap">
        <Button type="submit" variant="primary" busy={creating}>
          {creating ? 'Creating…' : 'Create token'}
        </Button>
      </div>
    </div>
  </form>

  <section class="tok-section tok-section-divided" aria-labelledby="tok-active-heading">
    <h3 id="tok-active-heading" class="tok-section-title">Active tokens</h3>

    {#if loading && tokens.length === 0}
      <div class="tok-loading" role="status">
        <span class="tok-sr-only">Loading API tokens</span>
        <Skeleton variant="line" width="title" size="sm" />
        <Skeleton variant="line" width="full" size="md" />
      </div>
    {:else if errMsg && tokens.length === 0}
      <div class="tok-error-box" role="alert">
        <p class="tok-error-text">{errMsg}</p>
        <Button variant="secondary" onclick={() => void load()}>Try again</Button>
      </div>
    {:else if tokens.length === 0}
      <p class="tok-copy">
        No active API tokens yet. Create one above to connect command-line tools or automation.
      </p>
    {:else}
      <ul class="tok-list" bind:this={listContainer}>
        {#each tokens as tok, i (tok.id)}
          <li class="tok-row">
            <div class="tok-row-copy">
              <div class="tok-row-title-line">
                <span class="tok-row-name">{tok.name}</span>
                <code class="tok-prefix">{tok.token_prefix}…</code>
              </div>
              <span class="tok-row-meta">{tokenMetaLine(tok)}</span>
            </div>
            <div class="tok-row-action" data-token-revoke>
              <Button variant="ghost" onclick={() => askRevoke(tok, i)}>
                Revoke
              </Button>
            </div>
          </li>
        {/each}
      </ul>
    {/if}
  </section>
</Dialog>

<ConfirmDialog
  open={revokeTarget !== null}
  title={revokeTarget ? `Revoke “${revokeTarget.name}”?` : 'Revoke token?'}
  message="Any tool using this token will lose access immediately."
  confirmLabel={revoking ? 'Revoking…' : 'Revoke token'}
  tone="danger"
  busy={revoking}
  onconfirm={confirmRevoke}
  oncancel={() => (revokeTarget = null)}
/>

<style>
  .tok-sr-only {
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

  .tok-reveal {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    margin-bottom: var(--space-5);
    padding: var(--space-4);
    border-radius: var(--radius-md);
    border: var(--border-hairline) solid var(--color-line-strong);
    background: var(--color-surface-subtle);
  }

  .tok-reveal-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .tok-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .tok-section-divided {
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .tok-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .tok-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .tok-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-tertiary);
  }

  .tok-field-row {
    display: flex;
    align-items: flex-end;
    gap: var(--space-2);
    min-width: 0;
  }

  .tok-field-input {
    flex: 1;
    min-width: 0;
  }

  .tok-copy-action {
    flex-shrink: 0;
  }

  .tok-create-row {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-3);
  }

  .tok-expiry-wrap {
    flex: 1 1 12rem;
    min-width: 0;
  }

  .tok-submit-wrap {
    flex-shrink: 0;
  }

  .tok-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .tok-error-box {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .tok-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
  }

  .tok-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
  }

  .tok-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    min-height: var(--tap-min);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .tok-row:last-child {
    border-bottom: 0;
  }

  .tok-row-copy {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .tok-row-title-line {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
  }

  .tok-row-name {
    font-family: var(--font-sans);
    font-size: var(--text-base);
    font-weight: var(--weight-medium);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .tok-prefix {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .tok-row-meta {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .tok-row-action {
    flex-shrink: 0;
  }
</style>
