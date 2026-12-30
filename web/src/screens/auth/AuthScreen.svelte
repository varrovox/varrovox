<script lang="ts">
  import { tick } from 'svelte';
  import BrandMark from '../../components/BrandMark.svelte';
  import { api, isNetworkError, type AuthInviteInfo } from '../../lib/api';
  import {
    MIN_LOCAL_PASSWORD_LEN,
    validateAccountIdentifier,
    validateLocalPassword,
  } from '../../lib/personForm';
  import { Button, Field, Skeleton, ToggleRow, focusFirstInvalidField } from '../../lib/ui';

  interface Props {
    mode: 'setup' | 'login' | 'invite' | 'recovery';
    canMigrateDefault?: boolean;
    inviteToken?: string;
    signedInUserLabel?: string;
    onAuthenticated: () => Promise<void>;
    onBackToSignIn?: () => void;
    onInvitePurposeChange?: (purpose?: 'invite' | 'reset') => void;
  }

  let {
    mode,
    canMigrateDefault = false,
    inviteToken = '',
    signedInUserLabel = '',
    onAuthenticated,
    onBackToSignIn,
    onInvitePurposeChange,
  }: Props = $props();

  let pageEl = $state<HTMLElement | null>(null);
  let formEl = $state<HTMLFormElement | null>(null);

  let identifier = $state('');
  let displayName = $state('');
  let password = $state('');
  let confirmPassword = $state('');
  let migrateDefault = $state(true);
  let setupCode = $state('');

  let setupCodeError = $state('');
  let idError = $state('');
  let passwordError = $state('');
  let confirmError = $state('');
  let submitError = $state('');
  let submitting = $state(false);

  let inviteLoading = $state(false);
  let inviteInfo = $state<AuthInviteInfo | null>(null);
  let inviteError = $state('');
  let inviteRetryable = $state(false);
  let inviteLoadSeq = 0;

  function loadInvite(rawToken: string) {
    const tok = rawToken.trim();
    const seq = ++inviteLoadSeq;
    inviteInfo = null;
    inviteError = '';
    inviteRetryable = false;
    onInvitePurposeChange?.(undefined);
    if (!tok) {
      inviteLoading = false;
      inviteError = 'This invitation link is incomplete or expired.';
      return;
    }
    inviteLoading = true;
    void api
      .inspectAuthInvite(tok)
      .then((info) => {
        if (seq !== inviteLoadSeq) return;
        inviteInfo = info;
        onInvitePurposeChange?.(info.purpose);
        if (info.purpose === 'invite') {
          displayName = info.display_name || '';
        }
      })
      .catch((e: unknown) => {
        if (seq !== inviteLoadSeq) return;
        inviteRetryable = isNetworkError(e);
        inviteError = inviteRetryable
          ? 'Could not reach the server. Check your connection and try again.'
          : e instanceof Error && e.message
            ? e.message
            : 'This link is invalid or has expired. Ask an admin for a fresh link.';
      })
      .finally(() => {
        if (seq === inviteLoadSeq) inviteLoading = false;
      });
  }

  $effect(() => {
    void mode;
    void inviteToken;
    setupCodeError = '';
    idError = '';
    passwordError = '';
    confirmError = '';
    submitError = '';
    password = '';
    confirmPassword = '';
    if (mode !== 'invite') {
      displayName = '';
      inviteInfo = null;
      inviteError = '';
      inviteLoading = false;
      inviteRetryable = false;
      onInvitePurposeChange?.(undefined);
    } else {
      loadInvite(inviteToken);
    }
  });

  // Programmatically move focus on mount and state transitions since HTML autofocus only fires on initial document load.
  $effect(() => {
    const m = mode;
    const settledInvite = m !== 'invite' || (!inviteLoading && (Boolean(inviteInfo) || Boolean(inviteError)));
    if (!settledInvite) return;
    void tick().then(() => {
      if (!pageEl) return;
      const target =
        pageEl.querySelector<HTMLElement>('input:not([type="hidden"]):not([readonly]):not([disabled]):not(.sr-only)') ??
        pageEl.querySelector<HTMLElement>('h1[tabindex="-1"]');
      target?.focus({ preventScroll: true });
    });
  });

  let isInviteChecking = $derived(mode === 'invite' && !inviteInfo && !inviteError);
  let backLabel = $derived(signedInUserLabel ? 'Back to library' : 'Back to sign in');

  let heading = $derived.by(() => {
    if (mode === 'setup') return 'Set up your library';
    if (mode === 'recovery') return 'Server password required';
    if (mode === 'invite') {
      if (isInviteChecking) return 'Checking your link';
      if (inviteError) return 'Link unavailable';
      return inviteInfo?.purpose === 'reset'
        ? 'Choose a new password'
        : 'Finish setting up your account';
    }
    return 'Sign in';
  });

  let lead = $derived.by(() => {
    if (mode === 'setup') {
      return 'Create the first admin account to protect your library and manage household shelves. The setup code proves you run this server.';
    }
    if (mode === 'recovery') {
      return 'This library already has user accounts without local passwords. Reset an existing admin password from the server console, then reload this page.';
    }
    if (mode === 'invite') {
      if (isInviteChecking) return 'Verifying your one-time invitation link…';
      if (inviteError) return '';
      if (inviteInfo) {
        return inviteInfo.purpose === 'reset'
          ? `Set a new password for ${inviteInfo.display_name || inviteInfo.user_id}.`
          : `Welcome, ${inviteInfo.display_name || inviteInfo.user_id}. Choose a password to sign in.`;
      }
      return '';
    }
    return 'Enter your username or email and password to open your shelf.';
  });

  async function focusInvalid() {
    await tick();
    focusFirstInvalidField(formEl);
  }

  async function handleSubmit(e: Event) {
    e.preventDefault();
    if (submitting || mode === 'recovery') return;
    setupCodeError = '';
    idError = '';
    passwordError = '';
    confirmError = '';
    submitError = '';

    if (mode === 'login') {
      if (!identifier.trim()) {
        idError = 'Enter your username or email';
        await focusInvalid();
        return;
      }
      if (!password) {
        passwordError = 'Enter your password';
        await focusInvalid();
        return;
      }
      submitting = true;
      try {
        await api.authLogin({ id: identifier.trim(), password });
        password = '';
        await onAuthenticated();
      } catch (err: unknown) {
        submitError =
          err instanceof Error && err.message ? err.message : 'Could not sign in';
      } finally {
        submitting = false;
      }
      return;
    }

    if (mode === 'setup') {
      if (!setupCode.trim()) {
        setupCodeError = 'Enter the setup code from the server log';
        await focusInvalid();
        return;
      }
      const iErr = validateAccountIdentifier(identifier, false);
      if (iErr) {
        idError = iErr;
        await focusInvalid();
        return;
      }
      const pErr = validateLocalPassword(password);
      if (pErr) {
        passwordError = pErr;
        await focusInvalid();
        return;
      }
      if (password !== confirmPassword) {
        confirmError = 'Passwords do not match';
        await focusInvalid();
        return;
      }
      submitting = true;
      try {
        await api.authSetup({
          id: identifier.trim(),
          display_name: displayName.trim() || undefined,
          password,
          setup_code: setupCode.trim(),
          migrate_default: canMigrateDefault ? migrateDefault : true,
        });
        password = '';
        confirmPassword = '';
        await onAuthenticated();
      } catch (err: unknown) {
        submitError =
          err instanceof Error && err.message ? err.message : 'Could not create admin account';
      } finally {
        submitting = false;
      }
      return;
    }

    if (mode === 'invite' && inviteInfo) {
      const pErr = validateLocalPassword(password);
      if (pErr) {
        passwordError = pErr;
        await focusInvalid();
        return;
      }
      if (password !== confirmPassword) {
        confirmError = 'Passwords do not match';
        await focusInvalid();
        return;
      }
      submitting = true;
      try {
        await api.acceptAuthInvite({
          token: inviteToken.trim(),
          password,
          display_name: inviteInfo.purpose === 'invite' ? displayName.trim() || undefined : undefined,
        });
        password = '';
        confirmPassword = '';
        await onAuthenticated();
      } catch (err: unknown) {
        submitError =
          err instanceof Error && err.message ? err.message : 'Could not set password';
      } finally {
        submitting = false;
      }
    }
  }
</script>

<main class="auth-page" bind:this={pageEl}>
  <div class="auth-column">
    <div class="auth-brand">
      <BrandMark size={22} />
      <span class="auth-brand-name">Varrovox</span>
    </div>

    <header class="auth-head">
      <h1 class="auth-title" tabindex="-1">{heading}</h1>
      {#if lead}
        <p class="auth-lead">{lead}</p>
      {/if}
    </header>

    {#if mode === 'recovery'}
      <div class="auth-actions">
        <Button variant="primary" fullWidth onclick={() => window.location.reload()}>
          Reload
        </Button>
      </div>
    {:else if isInviteChecking}
      <div class="auth-loading" role="status" aria-busy="true">
        <span class="sr-only">Checking invitation link</span>
        <Skeleton width="full" size="md" />
        <Skeleton width="short" size="sm" />
      </div>
    {:else if mode === 'invite' && inviteError}
      <div class="auth-invite-error">
        <p class="auth-error-copy" role="alert">{inviteError}</p>
        <div class="auth-actions">
          {#if inviteRetryable}
            <Button variant="primary" fullWidth onclick={() => loadInvite(inviteToken)}>
              Try again
            </Button>
          {/if}
          {#if onBackToSignIn}
            <Button variant="secondary" fullWidth onclick={onBackToSignIn}>{backLabel}</Button>
          {/if}
        </div>
      </div>
    {:else if mode !== 'invite' || inviteInfo}
      <form class="auth-form" bind:this={formEl} novalidate onsubmit={handleSubmit}>
        {#if mode === 'login'}
          <Field
            label="Username or email"
            name="username"
            type="text"
            placeholder="alex or alex@example.com"
            autocomplete="username"
            autocapitalize="none"
            spellcheck={false}
            bind:value={identifier}
            error={idError}
            readonly={submitting}
            oninput={() => {
              if (idError) idError = '';
              if (submitError) submitError = '';
            }}
          />

          <Field
            label="Password"
            name="password"
            type="password"
            autocomplete="current-password"
            bind:value={password}
            error={passwordError}
            readonly={submitting}
            oninput={() => {
              if (passwordError) passwordError = '';
              if (submitError) submitError = '';
            }}
          />
        {:else if mode === 'setup'}
          <Field
            label="Setup code"
            name="setup-code"
            type="text"
            placeholder="XXXX-XXXX-XXXX"
            hint="Printed in the server log at startup (Docker: docker compose logs varrovox)"
            autocomplete="off"
            autocapitalize="characters"
            spellcheck={false}
            bind:value={setupCode}
            error={setupCodeError}
            readonly={submitting}
            oninput={() => {
              if (setupCodeError) setupCodeError = '';
              if (submitError) submitError = '';
            }}
          />

          <Field
            label="Username or email"
            name="username"
            type="text"
            placeholder="admin or you@example.com"
            hint="Used to sign in on your devices"
            autocomplete="username"
            autocapitalize="none"
            spellcheck={false}
            bind:value={identifier}
            error={idError}
            readonly={submitting}
            oninput={() => {
              if (idError) idError = '';
              if (submitError) submitError = '';
            }}
          />

          <Field
            label="Display name"
            name="name"
            type="text"
            placeholder="Optional"
            autocomplete="name"
            bind:value={displayName}
            readonly={submitting}
          />

          <Field
            label="Password"
            name="new-password"
            type="password"
            hint={`At least ${MIN_LOCAL_PASSWORD_LEN} characters`}
            autocomplete="new-password"
            bind:value={password}
            error={passwordError}
            readonly={submitting}
            oninput={() => {
              if (passwordError) passwordError = '';
              if (confirmError) confirmError = '';
              if (submitError) submitError = '';
            }}
          />

          <Field
            label="Confirm password"
            name="confirm-password"
            type="password"
            autocomplete="new-password"
            bind:value={confirmPassword}
            error={confirmError}
            readonly={submitting}
            oninput={() => {
              if (confirmError) confirmError = '';
              if (submitError) submitError = '';
            }}
          />

          {#if canMigrateDefault}
            <div class="auth-divider">
              <ToggleRow
                label="Keep existing reading progress and notes"
                hint="Move local single-user history onto this admin account"
                bind:checked={migrateDefault}
                busy={submitting}
              />
            </div>
          {/if}
        {:else if mode === 'invite' && inviteInfo}
          <!-- Hidden readonly username input lets password managers associate the new password with this account. -->
          <input
            type="text"
            name="username"
            autocomplete="username"
            value={inviteInfo.user_id}
            readonly
            tabindex="-1"
            aria-hidden="true"
            class="sr-only"
          />

          {#if signedInUserLabel}
            <p class="auth-switch-note">
              You’re currently signed in as {signedInUserLabel}. Continuing will switch accounts.
            </p>
          {/if}

          <div class="auth-account-pill">
            <span class="auth-account-label">Account</span>
            <span class="auth-account-id" dir="ltr">{inviteInfo.user_id}</span>
          </div>

          {#if inviteInfo.purpose === 'invite'}
            <Field
              label="Display name"
              name="name"
              type="text"
              autocomplete="name"
              bind:value={displayName}
              readonly={submitting}
            />
          {/if}

          <Field
            label="New password"
            name="new-password"
            type="password"
            hint={`At least ${MIN_LOCAL_PASSWORD_LEN} characters`}
            autocomplete="new-password"
            bind:value={password}
            error={passwordError}
            readonly={submitting}
            oninput={() => {
              if (passwordError) passwordError = '';
              if (confirmError) confirmError = '';
              if (submitError) submitError = '';
            }}
          />

          <Field
            label="Confirm password"
            name="confirm-password"
            type="password"
            autocomplete="new-password"
            bind:value={confirmPassword}
            error={confirmError}
            readonly={submitting}
            oninput={() => {
              if (confirmError) confirmError = '';
              if (submitError) submitError = '';
            }}
          />
        {/if}

        {#if submitError}
          <p class="auth-error-copy" role="alert">{submitError}</p>
        {/if}

        <div class="auth-actions">
          <Button type="submit" variant="primary" fullWidth busy={submitting}>
            {#if mode === 'setup'}
              {submitting ? 'Creating account…' : 'Create admin account'}
            {:else if mode === 'invite'}
              {submitting ? 'Saving password…' : 'Set password and sign in'}
            {:else}
              {submitting ? 'Signing in…' : 'Sign in'}
            {/if}
          </Button>
          {#if mode === 'invite' && onBackToSignIn}
            <Button variant="ghost" fullWidth disabled={submitting} onclick={onBackToSignIn}>
              {backLabel}
            </Button>
          {/if}
        </div>
      </form>
    {/if}
  </div>
</main>

<style>
  .auth-page {
    flex: 1 0 auto;
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: calc(var(--space-8) + var(--safe-top)) var(--space-5)
      calc(var(--space-8) + var(--safe-bottom));
    background: var(--color-bg);
  }

  .auth-column {
    width: 100%;
    max-width: var(--dialog-side-w);
    display: flex;
    flex-direction: column;
    gap: var(--space-6);
  }

  .auth-brand {
    display: inline-flex;
    align-items: center;
    gap: var(--space-2);
    color: var(--color-ink);
  }

  .auth-brand-name {
    font-family: var(--font-sans);
    font-size: var(--text-md);
    font-weight: var(--weight-semibold);
    letter-spacing: var(--tracking-tight);
    line-height: var(--leading-tight);
  }

  .auth-head {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .auth-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-lg);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-tight);
    letter-spacing: var(--tracking-tight);
    color: var(--color-ink);
  }

  .auth-title:focus {
    outline: none;
  }

  .auth-lead,
  .auth-switch-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .auth-form,
  .auth-loading,
  .auth-invite-error {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .auth-divider {
    padding-top: var(--space-2);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .auth-account-pill {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
    padding: var(--space-3) 0;
    border-top: var(--border-hairline) solid var(--color-line);
    border-bottom: var(--border-hairline) solid var(--color-line);
  }

  .auth-account-label {
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    color: var(--color-ink-secondary);
  }

  .auth-account-id {
    font-family: var(--font-mono);
    font-size: var(--text-sm);
    color: var(--color-ink);
    overflow-wrap: anywhere;
  }

  .auth-error-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .auth-actions {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
    padding-top: var(--space-2);
  }
</style>
