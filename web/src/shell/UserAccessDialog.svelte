<script lang="ts">
  import { tick } from 'svelte';
  import { api, type CreatedAuthInvite, type UserRow } from '../lib/api';
  import { createCopyFeedback, selectOnFocus } from '../lib/clipboard.svelte';
  import { MIN_LOCAL_PASSWORD_LEN, validateLocalPassword } from '../lib/personForm';
  import { Button, Dialog, Field, focusFirstInvalidField } from '../lib/ui';

  interface Props {
    open?: boolean;
    user: UserRow | null;
    onChanged: () => void | Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let { open = $bindable(false), user, onChanged, onNotify }: Props = $props();

  let invite = $state<CreatedAuthInvite | null>(null);
  let inviteStatusAnnouncement = $state('');
  let creatingInvite = $state(false);
  let password = $state('');
  let passwordError = $state('');
  let settingPassword = $state(false);
  let revokingSessions = $state(false);
  let errMsg = $state('');
  let pwFormEl = $state<HTMLFormElement | null>(null);
  let revealEl = $state<HTMLDivElement | null>(null);
  let wasOpen = false;
  let lastUserId = '';

  const copyFeedback = createCopyFeedback({
    durationMs: 1800,
    onNotify: (msg, isErr) => onNotify(msg, isErr),
  });

  function clearState() {
    invite = null;
    inviteStatusAnnouncement = '';
    password = '';
    passwordError = '';
    errMsg = '';
    copyFeedback.reset();
  }

  $effect(() => {
    const uid = user?.id ?? '';
    if ((!open && wasOpen) || (open && !wasOpen) || (open && uid !== lastUserId)) {
      clearState();
    }
    wasOpen = open;
    lastUserId = uid;
  });

  let busy = $derived(creatingInvite || settingPassword || revokingSessions);
  let displayName = $derived(user ? user.display_name || user.id : '');
  let hasPassword = $derived(Boolean(user?.has_password));

  async function generateInvite() {
    if (!user || busy) return;
    creatingInvite = true;
    errMsg = '';
    try {
      invite = await api.createUserInvite(user.id, {
        purpose: hasPassword ? 'reset' : 'invite',
        expires_in_days: 7,
      });
      inviteStatusAnnouncement = `One-time link ready for ${displayName}`;
      await onChanged();
      await tick();
      revealEl?.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true });
    } catch (e: unknown) {
      errMsg = e instanceof Error && e.message ? e.message : 'Could not create link';
    } finally {
      creatingInvite = false;
    }
  }

  async function handleSetPassword(e: Event) {
    e.preventDefault();
    if (!user || busy) return;
    passwordError = '';
    errMsg = '';
    const pErr = validateLocalPassword(password);
    if (pErr) {
      passwordError = pErr;
      await tick();
      focusFirstInvalidField(pwFormEl);
      return;
    }
    settingPassword = true;
    try {
      await api.setUserPassword(user.id, password);
      password = '';
      invite = null;
      inviteStatusAnnouncement = '';
      onNotify(`Updated password for ${displayName}`);
      await onChanged();
    } catch (e: unknown) {
      errMsg = e instanceof Error && e.message ? e.message : 'Could not set password';
    } finally {
      settingPassword = false;
    }
  }

  async function handleRevokeSessions() {
    if (!user || busy) return;
    revokingSessions = true;
    errMsg = '';
    try {
      await api.revokeUserSessions(user.id);
      invite = null;
      inviteStatusAnnouncement = '';
      onNotify(`Signed out ${displayName} on all devices`);
      await onChanged();
    } catch (e: unknown) {
      errMsg = e instanceof Error && e.message ? e.message : 'Could not sign out devices';
    } finally {
      revokingSessions = false;
    }
  }
</script>

<Dialog
  bind:open
  title={user ? `Sign-in for ${displayName}` : 'Sign-in access'}
  subtitle={user && user.display_name && user.display_name !== user.id ? user.id : undefined}
  placement="center"
  {busy}
>
  <span class="sr-only" aria-live="polite">
    {copyFeedback.announcement || inviteStatusAnnouncement}
  </span>

  <div class="ua-stack">
    <section class="ua-section">
      <div class="ua-copy-block">
        <h3 class="ua-title">
          {hasPassword ? 'One-time password reset link' : 'One-time invite link'}
        </h3>
        <p class="ua-hint">
          {hasPassword
            ? 'Share this link so they can choose a new password themselves. Creating a new link replaces any earlier link.'
            : 'Share this link so they can choose their own password and sign in. Expires after 7 days.'}
        </p>
      </div>

      {#if invite}
        <div class="ua-reveal" bind:this={revealEl}>
          <div class="ua-copy-row" onfocusin={selectOnFocus}>
            <div class="ua-copy-input">
              <Field label="One-time link" value={invite.invite_url} readonly mono />
            </div>
            <div class="ua-copy-btn">
              <Button
                variant="primary"
                icon={copyFeedback.isCopied('invite') ? 'check' : 'copy'}
                onclick={() =>
                  void copyFeedback.copy(invite!.invite_url, {
                    key: 'invite',
                    label: 'One-time sign-in link',
                  })}
              >
                {copyFeedback.isCopied('invite') ? 'Copied' : 'Copy link'}
              </Button>
            </div>
          </div>
          <p class="ua-note">
            Shown once. Anyone with this link can set a password for {displayName} until it is used or expires in 7 days.
          </p>
        </div>
      {/if}

      <div class="ua-actions">
        <Button
          variant={invite ? 'secondary' : 'primary'}
          busy={creatingInvite}
          disabled={busy && !creatingInvite}
          onclick={() => void generateInvite()}
        >
          {#if creatingInvite}
            Creating link…
          {:else if invite}
            Generate a new link
          {:else}
            {hasPassword ? 'Create reset link' : 'Create invite link'}
          {/if}
        </Button>
      </div>
    </section>

    <section class="ua-section">
      <form class="ua-form" bind:this={pwFormEl} novalidate onsubmit={handleSetPassword}>
        <div class="ua-copy-block">
          <h3 class="ua-title">Set a password directly</h3>
          <p class="ua-hint">
            Handy for setting up a child’s tablet. This signs the person out everywhere and disconnects their
            API tokens and e-reader sync links.
          </p>
        </div>

        <Field
          label="New password"
          name="member-temporary-password"
          type="password"
          hint={`At least ${MIN_LOCAL_PASSWORD_LEN} characters`}
          autocomplete="off"
          ignorePasswordManager
          bind:value={password}
          error={passwordError}
          readonly={busy}
          oninput={() => {
            if (passwordError) passwordError = '';
            if (errMsg) errMsg = '';
          }}
        />

        <div class="ua-actions">
          <Button
            type="submit"
            variant="secondary"
            busy={settingPassword}
            disabled={busy && !settingPassword}
          >
            {settingPassword ? 'Saving…' : 'Set password'}
          </Button>
        </div>
      </form>
    </section>

    <section class="ua-section">
      <div class="ua-copy-block">
        <h3 class="ua-title">Active sessions</h3>
        <p class="ua-hint">
          Immediately sign {displayName} out of browsers and installed apps, and revoke their API tokens,
          e-reader sync links, and any unused invite links.
        </p>
      </div>
      <div class="ua-actions">
        <Button
          variant="secondary"
          busy={revokingSessions}
          disabled={busy && !revokingSessions}
          onclick={() => void handleRevokeSessions()}
        >
          {revokingSessions ? 'Signing out…' : 'Sign out all devices'}
        </Button>
      </div>
    </section>

    {#if errMsg}
      <p class="ua-error" role="alert">{errMsg}</p>
    {/if}
  </div>
</Dialog>

<style>
  .ua-stack {
    display: flex;
    flex-direction: column;
    gap: var(--space-5);
  }

  .ua-section,
  .ua-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-3);
  }

  .ua-section + .ua-section {
    padding-top: var(--space-5);
    border-top: var(--border-hairline) solid var(--color-line);
  }

  .ua-copy-block {
    display: flex;
    flex-direction: column;
    gap: var(--space-1);
  }

  .ua-title {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    font-weight: var(--weight-semibold);
    line-height: var(--leading-snug);
    color: var(--color-ink);
  }

  .ua-hint,
  .ua-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }

  .ua-reveal {
    display: flex;
    flex-direction: column;
    gap: var(--space-2);
  }

  .ua-copy-row {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .ua-copy-input {
    flex: 1 1 var(--cover-hero-lg);
    min-width: 0;
  }

  .ua-copy-btn {
    flex-shrink: 0;
  }

  .ua-actions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-2);
  }

  .ua-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    color: var(--color-danger);
  }
</style>
