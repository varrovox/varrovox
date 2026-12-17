<script lang="ts">
  import { tick } from 'svelte';
  import {
    api,
    type APITokenInfo,
    type CreatedAPIToken,
    type RemoteWorkerInfo,
    type ServerMeta,
  } from '../../lib/api';
  import { formatAuthModeLabel } from '../../lib/admin';
  import { createCopyFeedback, selectOnFocus } from '../../lib/clipboard.svelte';
  import { fmtRelativeTime } from '../../lib/format';
  import {
    Button,
    ConfirmDialog,
    Field,
    RadioList,
    Skeleton,
    focusAfterRowRemoval,
    focusFirstInvalidField,
    type FieldOption,
    type RadioOption,
  } from '../../lib/ui';

  interface Props {
    meta: ServerMeta | null;
    remoteWorkers: readonly RemoteWorkerInfo[];
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { meta, remoteWorkers, onNotify }: Props = $props();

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

  const expiryOptions: readonly FieldOption[] = [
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
  let revokeConfirmOpen = $state(false);
  let revokeIndex = $state(-1);
  let revoking = $state(false);
  let tokenFormEl = $state<HTMLFormElement | null>(null);
  let tokensSectionEl = $state<HTMLElement | null>(null);

  const copyFeedback = createCopyFeedback({
    durationMs: 1800,
    onNotify: (msg, isErr) => onNotify(msg, isErr),
  });

  let origin = $derived(typeof window !== 'undefined' ? window.location.origin : '');
  let setupCommand = $derived(
    created && origin
      ? `vv config init --url ${origin} --token-stdin`
      : 'vv config init --token-stdin'
  );
  let authMode = $derived(meta?.auth_mode ?? 'none');
  let resolvedSourceUrl = $derived(
    meta?.source_url && /^https?:\/\//i.test(meta.source_url)
      ? meta.source_url
      : 'https://github.com/varrovox/varrovox'
  );

  let workerStatusLabel = $derived.by(() => {
    const w = meta?.worker;
    if (!w) return 'Unknown';
    if (w.mode === 'disabled' || w.mode === 'remote-only') return 'Local worker off';
    return w.running ? 'Warm and ready' : 'On demand (idle)';
  });

  let autoPrepLabel = $derived.by(() => {
    if (!meta?.llm_enabled) return 'Local Auto-Prep only';
    return meta.llm_provider ? `Local + ${meta.llm_provider}` : 'Local + cloud LLM';
  });

  async function load() {
    loading = true;
    errMsg = '';
    try {
      tokens = await api.listMyTokens();
    } catch (e: unknown) {
      errMsg = e instanceof Error && e.message ? e.message : 'Failed to load API tokens';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
    return () => {
      created = null;
      copyFeedback.reset();
    };
  });

  async function handleCreate(e: SubmitEvent) {
    e.preventDefault();
    const trimmed = nameInput.trim();
    if (!trimmed) {
      nameError = 'Enter a name for this token';
      void tick().then(() => focusFirstInvalidField(tokenFormEl));
      return;
    }
    if (trimmed.length > 80) {
      nameError = 'Name must be 80 characters or fewer';
      void tick().then(() => focusFirstInvalidField(tokenFormEl));
      return;
    }
    nameError = '';
    creating = true;
    try {
      const scope = scopeInput === 'read' ? 'read' : 'write';
      const expiresInDays = Number.parseInt(expiryInput, 10) || 0;
      const res = await api.createMyToken({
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
    revokeConfirmOpen = true;
  }

  async function confirmRevoke() {
    if (!revokeTarget) return;
    const target = revokeTarget;
    revoking = true;
    try {
      await api.revokeMyToken(target.id);
      tokens = tokens.filter((t) => t.id !== target.id);
      if (created?.id === target.id) {
        created = null;
      }
      onNotify(`Revoked “${target.name}”`);
    } catch (err: unknown) {
      onNotify(err instanceof Error && err.message ? err.message : 'Failed to revoke token', true);
      throw err;
    } finally {
      revoking = false;
    }
  }

  function handleAfterRevoke() {
    const removedAt = revokeIndex;
    revokeTarget = null;
    void tick().then(() => {
      focusAfterRowRemoval(tokensSectionEl, '[data-token-revoke]', removedAt, '#as-tokens-heading');
    });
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
</script>

<span class="sr-only" aria-live="polite">{copyFeedback.announcement}</span>

<div class="as-stack">
  <!-- Server configuration summary -->
  <section class="as-section" aria-labelledby="as-server-heading">
    <h2 id="as-server-heading" class="as-title">Server overview</h2>
    <dl class="as-ledger">
      <div class="as-ledger-row">
        <dt>Sign-in</dt>
        <dd>{formatAuthModeLabel(authMode)}</dd>
      </div>
      <div class="as-ledger-row">
        <dt>Local conversion worker</dt>
        <dd>{workerStatusLabel}</dd>
      </div>
      <div class="as-ledger-row">
        <dt>Remote workers</dt>
        <dd class="as-tabular">
          {remoteWorkers.length > 0
            ? `${remoteWorkers.length} connected`
            : 'None connected'}
        </dd>
      </div>
      <div class="as-ledger-row">
        <dt>Auto-Prep</dt>
        <dd>{autoPrepLabel}</dd>
      </div>
      <div class="as-ledger-row">
        <dt>Watch folder</dt>
        <dd>{meta?.watch_dir_enabled ? 'Enabled' : 'Not configured'}</dd>
      </div>
      <div class="as-ledger-row">
        <dt>Auto-export folders</dt>
        <dd>
          {meta?.export_m4b_enabled || meta?.export_readaloud_enabled
            ? [
                meta?.export_m4b_enabled ? 'M4B' : '',
                meta?.export_readaloud_enabled ? 'Read-along EPUB' : '',
              ]
                .filter(Boolean)
                .join(' · ')
            : 'Not configured'}
        </dd>
      </div>
      <div class="as-ledger-row">
        <dt>Book discovery</dt>
        <dd>{meta?.discover_enabled ? 'Enabled' : 'Disabled'}</dd>
      </div>
    </dl>
  </section>

  <!-- API tokens -->
  <section class="as-section" aria-labelledby="as-tokens-heading" bind:this={tokensSectionEl}>
    <div class="as-head-copy">
      <h2 id="as-tokens-heading" class="as-title" tabindex="-1">API tokens</h2>
      <p class="as-copy">Connect command-line tools and library assistants.</p>
    </div>

    {#if created}
      <section class="as-reveal" aria-labelledby="as-reveal-heading">
        <div class="as-reveal-head">
          <h3 id="as-reveal-heading" class="as-subtitle">Save your new token</h3>
          <Button variant="ghost" onclick={() => (created = null)}>Dismiss</Button>
        </div>
        <p class="as-copy">
          Copy this token now. For your security, it will not be shown again once you leave this page.
        </p>

        <div class="as-field-row" onfocusin={selectOnFocus}>
          <div class="as-field-input">
            <Field label="API token" value={created.token} readonly mono />
          </div>
          <div class="as-copy-action">
            <Button
              variant="primary"
              icon={copyFeedback.isCopied('raw') ? 'check' : 'copy'}
              onclick={() => void copyFeedback.copy(created!.token, { key: 'raw', label: 'API token' })}
            >
              {copyFeedback.isCopied('raw') ? 'Copied' : 'Copy'}
            </Button>
          </div>
        </div>

        <div class="as-field-row" onfocusin={selectOnFocus}>
          <div class="as-field-input">
            <Field
              label="Setup command"
              hint="Run this in your terminal and paste the token when prompted."
              value={setupCommand}
              readonly
              mono
            />
          </div>
          <div class="as-copy-action">
            <Button
              variant="secondary"
              icon={copyFeedback.isCopied('cmd') ? 'check' : 'copy'}
              onclick={() => void copyFeedback.copy(setupCommand, { key: 'cmd', label: 'Setup command' })}
            >
              {copyFeedback.isCopied('cmd') ? 'Copied' : 'Copy'}
            </Button>
          </div>
        </div>

        {#if authMode === 'cloudflare'}
          <p class="as-meta">
            Remote access through Cloudflare Access also requires a Cloudflare service token in your local configuration.
          </p>
        {/if}
      </section>
    {/if}

    <form class="as-form" onsubmit={handleCreate} novalidate bind:this={tokenFormEl}>
      <h3 class="as-subtitle">Create a token</h3>

      <Field
        label="Token name"
        placeholder="MacBook CLI or library assistant"
        bind:value={nameInput}
        error={nameError}
        maxlength={80}
      />

      <RadioList legend="Permissions" options={scopeOptions} bind:value={scopeInput} />

      <div class="as-create-row">
        <div class="as-expiry-wrap">
          <Field as="select" label="Expiration" options={expiryOptions} bind:value={expiryInput} />
        </div>
        <div class="as-submit-wrap">
          <Button type="submit" variant="primary" busy={creating}>
            {creating ? 'Creating…' : 'Create token'}
          </Button>
        </div>
      </div>
    </form>

    <div class="as-active-tokens">
      <h3 class="as-subtitle">Active tokens</h3>

      {#if loading && tokens.length === 0}
        <div class="as-loading" role="status">
          <span class="sr-only">Loading API tokens</span>
          <Skeleton variant="line" width="title" size="sm" />
          <Skeleton variant="line" width="full" size="md" />
        </div>
      {:else if errMsg && tokens.length === 0}
        <div class="as-error" role="alert">
          <p class="as-error-text">{errMsg}</p>
          <Button variant="secondary" onclick={() => void load()}>Try again</Button>
        </div>
      {:else if tokens.length === 0}
        <p class="as-copy">
          No active API tokens yet. Create one above to connect command-line tools or automation.
        </p>
      {:else}
        <ul class="as-token-list">
          {#each tokens as tok, i (tok.id)}
            <li class="as-token-row">
              <div class="as-token-copy">
                <div class="as-token-title-line">
                  <span class="as-token-name">{tok.name}</span>
                  <code class="as-prefix">{tok.token_prefix}…</code>
                </div>
                <span class="as-meta as-tabular">{tokenMetaLine(tok)}</span>
              </div>
              <div class="as-token-action" data-token-revoke>
                <Button
                  variant="ghost"
                  ariaLabel={`Revoke ${tok.name}`}
                  onclick={() => askRevoke(tok, i)}
                >
                  Revoke
                </Button>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  </section>

  <!-- About & legal -->
  <section class="as-section" aria-labelledby="as-about-heading">
    <h2 id="as-about-heading" class="as-title">About Varrovox</h2>
    <p class="as-copy">
      Varrovox · © 2026 Varrovox contributors · Free software under GNU AGPL-3.0 (no warranty)
    </p>
    <div class="as-about-links">
      <a class="as-about-link" href="/legal/license" target="_blank" rel="noopener noreferrer">
        GNU AGPL-3.0
      </a>
      <span aria-hidden="true">·</span>
      <a class="as-about-link" href="/legal/notices" target="_blank" rel="noopener noreferrer">
        Notices
      </a>
      <span aria-hidden="true">·</span>
      <a class="as-about-link" href={resolvedSourceUrl} target="_blank" rel="noopener noreferrer">
        Source
      </a>
    </div>
  </section>
</div>

<ConfirmDialog
  bind:open={revokeConfirmOpen}
  title={revokeTarget ? `Revoke “${revokeTarget.name}”?` : 'Revoke token?'}
  message="Any tool using this token will lose access immediately."
  confirmLabel={revoking ? 'Revoking…' : 'Revoke token'}
  tone="danger"
  busy={revoking}
  onconfirm={confirmRevoke}
  onafterconfirm={handleAfterRevoke}
  oncancel={() => {
    revokeTarget = null;
  }}
/>

<style>
  .as-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-8);
  }

  .as-section {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding-bottom: var(--space-6);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .as-section:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .as-head-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .as-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .as-title:focus {
    outline: none;
  }

  .as-title:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  .as-subtitle {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    color: var(--color-ink);
  }

  .as-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
    max-width: var(--prose-max);
  }

  .as-meta {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
  }

  .as-tabular {
    font-variant-numeric: tabular-nums;
  }

  .as-ledger {
    margin: 0;
    display: flex;
    flex-direction: column;
    max-width: var(--prose-max);
  }

  .as-ledger-row {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-2) var(--space-4);
    padding: var(--space-2) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
    font-family: var(--font-sans);
    font-size: var(--text-sm);
  }

  .as-ledger-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .as-ledger-row dt {
    color: var(--color-ink-secondary);
    font-weight: var(--weight-medium);
  }

  .as-ledger-row dd {
    margin: 0;
    color: var(--color-ink);
  }

  .as-reveal {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
    padding: var(--space-1) 0 var(--space-5) var(--space-4);
    border-left: var(--border-indicator) solid var(--color-ink);
    border-bottom: var(--border-hairline) solid var(--color-line);
    max-width: var(--prose-max);
  }

  .as-reveal-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
  }

  .as-field-row {
    display: flex;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .as-field-input {
    flex: 1 1 auto;
    min-width: 0;
  }

  .as-copy-action {
    flex-shrink: 0;
  }

  .as-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
    max-width: var(--prose-max);
  }

  .as-create-row {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-3);
  }

  .as-expiry-wrap {
    flex: 1 1 var(--cover-min-w);
    min-width: 0;
  }

  .as-submit-wrap {
    flex-shrink: 0;
  }

  .as-active-tokens {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    margin-top: var(--space-3);
    padding-top: var(--space-4);
    border-top: var(--border-hairline) solid var(--color-line);
    max-width: var(--prose-max);
  }

  .as-loading {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .as-error {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--space-3);
  }

  .as-error-text {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
  }

  .as-token-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
  }

  .as-token-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-3);
    padding: var(--space-3) 0;
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .as-token-row:last-child {
    border-bottom: 0;
    padding-bottom: 0;
  }

  .as-token-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    min-width: 0;
  }

  .as-token-title-line {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--space-2);
  }

  .as-token-name {
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    color: var(--color-ink);
  }

  .as-prefix {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .as-token-action {
    flex-shrink: 0;
  }

  .as-about-links {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-2);
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-tertiary);
  }

  .as-about-link {
    display: inline-flex;
    align-items: center;
    min-height: var(--tap-min);
    color: var(--color-ink-secondary);
    text-decoration: none;
  }

  .as-about-link:focus-visible {
    outline: var(--border-indicator) solid var(--color-ink);
    outline-offset: var(--focus-offset);
    border-radius: var(--radius-sm);
  }

  @media (hover: hover) and (pointer: fine) {
    .as-about-link:hover {
      color: var(--color-ink);
      text-decoration: underline;
      text-underline-offset: var(--underline-offset);
    }
  }
</style>
