<script lang="ts">
  import { tick } from 'svelte';
  import { api } from '../lib/api';
  import { MIN_LOCAL_PASSWORD_LEN, validateLocalPassword } from '../lib/personForm';
  import { Button, Dialog, Field, focusFirstInvalidField } from '../lib/ui';

  interface Props {
    open?: boolean;
    userId: string;
    userName: string;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), userId, userName, onNotify }: Props = $props();

  let currentPassword = $state('');
  let newPassword = $state('');
  let confirmPassword = $state('');
  let currentError = $state('');
  let newError = $state('');
  let confirmError = $state('');
  let passwordSubmitError = $state('');
  let sessionsError = $state('');
  let saving = $state(false);
  let revokingOthers = $state(false);
  let formEl = $state<HTMLFormElement | null>(null);
  let wasOpen = false;

  $effect(() => {
    if ((open && !wasOpen) || (!open && wasOpen)) {
      resetFields();
    }
    wasOpen = open;
  });

  function resetFields() {
    currentPassword = '';
    newPassword = '';
    confirmPassword = '';
    currentError = '';
    newError = '';
    confirmError = '';
    passwordSubmitError = '';
    sessionsError = '';
  }

  async function handleSave(e: Event) {
    e.preventDefault();
    if (saving || revokingOthers) return;
    currentError = '';
    newError = '';
    confirmError = '';
    passwordSubmitError = '';

    if (!currentPassword) {
      currentError = 'Enter your current password';
      await tick();
      focusFirstInvalidField(formEl);
      return;
    }
    const pErr = validateLocalPassword(newPassword);
    if (pErr) {
      newError = pErr;
      await tick();
      focusFirstInvalidField(formEl);
      return;
    }
    if (newPassword !== confirmPassword) {
      confirmError = 'Passwords do not match';
      await tick();
      focusFirstInvalidField(formEl);
      return;
    }

    saving = true;
    try {
      await api.authChangePassword({
        current_password: currentPassword,
        new_password: newPassword,
      });
      resetFields();
      open = false;
      onNotify('Password updated and other devices signed out');
    } catch (err: unknown) {
      passwordSubmitError =
        err instanceof Error && err.message ? err.message : 'Could not update password';
    } finally {
      saving = false;
    }
  }

  async function handleSignOutOthers() {
    if (saving || revokingOthers) return;
    revokingOthers = true;
    sessionsError = '';
    try {
      await api.authLogoutAll(true);
      onNotify('Signed out other devices');
    } catch (err: unknown) {
      sessionsError =
        err instanceof Error && err.message ? err.message : 'Could not sign out other devices';
    } finally {
      revokingOthers = false;
    }
  }
</script>

<Dialog
  bind:open
  title="Account security"
  subtitle={userName && userName !== userId ? `${userName} · ${userId}` : userId}
  placement="center"
  busy={saving || revokingOthers}
>
  <div class="acct-stack">
    <form class="acct-form" bind:this={formEl} novalidate onsubmit={handleSave}>
      <h3 class="acct-section-title">Change password</h3>
      <p class="acct-hint">
        This also signs out your other devices and disconnects your API tokens and e-reader sync links.
      </p>

      <input
        type="text"
        name="username"
        autocomplete="username"
        value={userId}
        readonly
        tabindex="-1"
        aria-hidden="true"
        class="sr-only"
      />

      <Field
        label="Current password"
        name="current-password"
        type="password"
        autocomplete="current-password"
        bind:value={currentPassword}
        error={currentError}
        readonly={saving || revokingOthers}
        autofocus
        oninput={() => {
          if (currentError) currentError = '';
          if (passwordSubmitError) passwordSubmitError = '';
        }}
      />

      <Field
        label="New password"
        name="new-password"
        type="password"
        hint={`At least ${MIN_LOCAL_PASSWORD_LEN} characters`}
        autocomplete="new-password"
        bind:value={newPassword}
        error={newError}
        readonly={saving || revokingOthers}
        oninput={() => {
          if (newError) newError = '';
          if (confirmError) confirmError = '';
          if (passwordSubmitError) passwordSubmitError = '';
        }}
      />

      <Field
        label="Confirm new password"
        name="confirm-password"
        type="password"
        autocomplete="new-password"
        bind:value={confirmPassword}
        error={confirmError}
        readonly={saving || revokingOthers}
        oninput={() => {
          if (confirmError) confirmError = '';
          if (passwordSubmitError) passwordSubmitError = '';
        }}
      />

      {#if passwordSubmitError}
        <p class="acct-error" role="alert">{passwordSubmitError}</p>
      {/if}

      <div class="acct-btn-row">
        <Button type="submit" variant="primary" busy={saving} disabled={revokingOthers}>
          {saving ? 'Updating…' : 'Update password'}
        </Button>
      </div>
    </form>

    <section class="acct-sessions">
      <div class="acct-sessions-copy">
        <h3 class="acct-section-title">Signed-in devices</h3>
        <p class="acct-hint">
          Sign out everywhere except this browser if you lost a phone or signed in on a shared device.
        </p>
      </div>
      {#if sessionsError}
        <p class="acct-error" role="alert">{sessionsError}</p>
      {/if}
      <div class="acct-btn-row">
        <Button
          variant="secondary"
          busy={revokingOthers}
          disabled={saving}
          onclick={() => void handleSignOutOthers()}
        >
          {revokingOthers ? 'Signing out…' : 'Sign out other devices'}
        </Button>
      </div>
    </section>
  </div>
</Dialog>

<style>
  .acct-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-6);
  }

  .acct-form,
  .acct-sessions {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .acct-sessions {
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .acct-sessions-copy {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .acct-section-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .acct-hint {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .acct-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
  }

  .acct-btn-row {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
  }
</style>
