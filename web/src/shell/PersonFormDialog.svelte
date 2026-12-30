<script lang="ts">
  import { tick } from 'svelte';
  import { api, type CreatedAuthInvite, type UserRow } from '../lib/api';
  import { createCopyFeedback, selectOnFocus } from '../lib/clipboard.svelte';
  import { isIMEComposing } from '../lib/format';
  import { buildPersonUpsertPayload, MIN_LOCAL_PASSWORD_LEN } from '../lib/personForm';
  import {
    Button,
    Dialog,
    Field,
    RadioList,
    ToggleRow,
    focusFirstInvalidField,
    type RadioOption,
  } from '../lib/ui';
  import ShelfPicker from '../components/ShelfPicker.svelte';

  interface Props {
    open?: boolean;
    /** Parent sheet open state; Add-mode draft is preserved while the sheet stays open. */
    sheetOpen?: boolean;
    mode: 'add' | 'edit';
    authMode?: string;
    user?: UserRow | null;
    existingUserIds?: readonly string[];
    currentUserId: string;
    allTags: readonly string[];
    onSaved: () => void | Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    sheetOpen = true,
    mode,
    authMode = 'none',
    user = null,
    existingUserIds = [],
    currentUserId,
    allTags,
    onSaved,
    onNotify,
  }: Props = $props();

  let email = $state('');
  let emailError = $state('');
  let shelvesError = $state('');
  let passwordError = $state('');
  let submitError = $state('');
  let name = $state('');
  let role = $state<'admin' | 'reader'>('reader');
  let shelfScope = $state<'all' | 'selected'>('all');
  let selectedTags = $state<string[]>([]);
  let customTag = $state('');
  let canDiscover = $state(true);
  let discoverTouched = $state(false);
  let credentialMode = $state<'invite' | 'password'>('invite');
  let password = $state('');
  let createdInvite = $state<CreatedAuthInvite | null>(null);
  let createdPersonId = $state('');
  let createdPersonName = $state('');
  let inviteRetryError = $state('');
  let inviteAnnouncement = $state('');
  let inviteRevealEl = $state<HTMLDivElement | null>(null);
  let formEl = $state<HTMLDivElement | null>(null);
  let saving = $state(false);
  let wasOpen = false;

  const copyFeedback = createCopyFeedback({
    durationMs: 1800,
    onNotify: (msg, isErr) => onNotify(msg, isErr),
  });

  const credentialOptions: readonly RadioOption[] = [
    {
      value: 'invite',
      label: 'Create an invite link',
      hint: 'Let them choose their own password',
    },
    {
      value: 'password',
      label: 'Set a password now',
      hint: 'Good for setting up a child’s tablet',
    },
  ];

  type PersonAddDraft = {
    email: string;
    name: string;
    role: 'admin' | 'reader';
    shelfScope: 'all' | 'selected';
    selectedTags: string[];
    customTag: string;
    canDiscover: boolean;
    discoverTouched: boolean;
  };
  function emptyAddDraft(): PersonAddDraft {
    return {
      email: '',
      name: '',
      role: 'reader',
      shelfScope: 'all',
      selectedTags: [],
      customTag: '',
      canDiscover: true,
      discoverTouched: false,
    };
  }
  let addDraft: PersonAddDraft = emptyAddDraft();
  let lastOpenedMode: 'add' | 'edit' = 'add';
  let clearedDraftOnSubmit = false;

  let isLocalAuth = $derived(authMode === 'local');
  let isEdit = $derived(mode === 'edit' && user !== null);
  let editDisplayName = $derived(user ? user.display_name || user.id : '');
  let isPostCreateInviteStep = $derived(Boolean(createdInvite) || Boolean(inviteRetryError));
  let dialogTitle = $derived(
    createdInvite
      ? `Invite link for ${createdPersonName}`
      : inviteRetryError
        ? `Added ${createdPersonName}`
        : isEdit
          ? `Edit ${editDisplayName}`
          : 'Add a person'
  );
  let roleLocked = $derived(
    isEdit && Boolean(user && (user.env_admin || user.id === currentUserId))
  );
  let roleDisabledReason = $derived.by(() => {
    if (!isEdit || !user) return undefined;
    if (user.env_admin) return 'Set in server config';
    if (user.id === currentUserId) return 'You can’t change your own role';
    return undefined;
  });
  let effectiveRole = $derived<'admin' | 'reader'>(
    isEdit && user?.env_admin ? 'admin' : role
  );

  let roleOptions = $derived<RadioOption[]>([
    {
      value: 'reader',
      label: 'Reader',
      hint: 'Read, listen and take notes',
      disabled: roleLocked,
    },
    {
      value: 'admin',
      label: 'Admin',
      hint: 'Also add books and manage everything',
      disabled: roleLocked,
    },
  ]);

  const scopeOptions: readonly RadioOption[] = [
    { value: 'all', label: 'All books' },
    { value: 'selected', label: 'Only these shelves' },
  ];

  function initForm() {
    emailError = '';
    shelvesError = '';
    passwordError = '';
    submitError = '';
    password = '';
    credentialMode = 'invite';
    createdInvite = null;
    createdPersonId = '';
    createdPersonName = '';
    inviteRetryError = '';
    inviteAnnouncement = '';
    copyFeedback.reset();
    clearedDraftOnSubmit = false;
    if (mode === 'edit' && user) {
      lastOpenedMode = 'edit';
      email = user.id;
      name = user.display_name || '';
      role = user.role;
      const tags = [...(user.allowed_tags || [])];
      selectedTags = tags;
      shelfScope = tags.length > 0 ? 'selected' : 'all';
      customTag = '';
      canDiscover = user.can_discover;
      discoverTouched = user.discover_override !== undefined && user.discover_override !== null;
    } else {
      lastOpenedMode = 'add';
      email = addDraft.email;
      name = addDraft.name;
      role = addDraft.role;
      shelfScope = addDraft.shelfScope;
      selectedTags = [...addDraft.selectedTags];
      customTag = addDraft.customTag;
      canDiscover = addDraft.canDiscover;
      discoverTouched = addDraft.discoverTouched;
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
      // Clear any revealed secret or password immediately on close.
      createdInvite = null;
      createdPersonId = '';
      createdPersonName = '';
      inviteRetryError = '';
      inviteAnnouncement = '';
      password = '';
      copyFeedback.reset();
      // Keep what was typed only while the sheet stays open; a closing sheet has just cleared it.
      if (lastOpenedMode === 'add' && !clearedDraftOnSubmit && sheetOpen) {
        addDraft = {
          email,
          name,
          role,
          shelfScope,
          selectedTags: [...selectedTags],
          customTag,
          canDiscover,
          discoverTouched,
        };
      }
    }
    wasOpen = open;
  });

  function setTags(next: string[]) {
    selectedTags = next;
    if (next.length > 0 && shelvesError) {
      shelvesError = '';
    }
    if (!discoverTouched) {
      canDiscover = next.length === 0;
    }
  }

  function handleScopeChange(nextScope: string) {
    if (nextScope !== 'all' && nextScope !== 'selected') return;
    shelfScope = nextScope;
    if (nextScope === 'all') {
      shelvesError = '';
      setTags([]);
    }
  }

  async function retryCreateInvite() {
    if (!createdPersonId || saving) return;
    saving = true;
    inviteRetryError = '';
    try {
      createdInvite = await api.createUserInvite(createdPersonId, {
        purpose: 'invite',
        expires_in_days: 7,
      });
      inviteAnnouncement = `Invite link ready for ${createdPersonName}`;
      await onSaved();
      await tick();
      inviteRevealEl?.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true });
    } catch (e: unknown) {
      inviteRetryError =
        e instanceof Error && e.message
          ? e.message
          : 'Could not create an invite link. You can try again or open Sign-in later.';
    } finally {
      saving = false;
    }
  }

  async function handleSubmit() {
    if (saving || isPostCreateInviteStep) return;
    const built = buildPersonUpsertPayload({
      mode: isEdit ? 'edit' : 'add',
      authMode,
      existingUserId: user?.id,
      existingUserIds,
      email,
      name,
      effectiveRole,
      shelfScope,
      selectedTags,
      canDiscover,
      discoverTouched,
      password,
      requirePassword: isLocalAuth && credentialMode === 'password',
    });
    if (!built.ok) {
      emailError = built.field === 'email' ? built.error : '';
      shelvesError = built.field === 'shelves' ? built.error : '';
      passwordError = built.field === 'password' ? built.error : '';
      await tick();
      focusFirstInvalidField(formEl);
      return;
    }

    emailError = '';
    shelvesError = '';
    passwordError = '';
    submitError = '';
    inviteRetryError = '';
    saving = true;
    let saved = false;
    let generatedInvite: CreatedAuthInvite | null = null;
    let inviteErr = '';
    try {
      await api.upsertUser(built.payload);
      saved = true;
      if (!isEdit && isLocalAuth && credentialMode === 'invite') {
        try {
          generatedInvite = await api.createUserInvite(built.payload.id, {
            purpose: 'invite',
            expires_in_days: 7,
          });
        } catch (invErr: unknown) {
          inviteErr =
            invErr instanceof Error && invErr.message
              ? invErr.message
              : 'Could not create an invite link';
        }
      }
    } catch (e: unknown) {
      const msg =
        e instanceof Error && e.message
          ? e.message
          : isEdit
            ? 'Update failed'
            : 'Failed to add user';
      submitError = msg;
    } finally {
      saving = false;
    }
    if (saved) {
      if (!isEdit) {
        addDraft = emptyAddDraft();
        clearedDraftOnSubmit = true;
        password = '';
      }
      if (generatedInvite) {
        createdInvite = generatedInvite;
        createdPersonId = built.payload.id;
        createdPersonName = built.payload.display_name || built.payload.id;
        inviteAnnouncement = `Invite link ready for ${createdPersonName}`;
        onNotify(`Added ${createdPersonName}`);
        try {
          await onSaved();
        } catch {}
        await tick();
        inviteRevealEl?.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true });
      } else if (inviteErr) {
        createdPersonId = built.payload.id;
        createdPersonName = built.payload.display_name || built.payload.id;
        inviteRetryError = inviteErr;
        try {
          await onSaved();
        } catch {}
      } else {
        open = false;
        onNotify(isEdit ? `Updated ${built.payload.display_name}` : `Added ${built.payload.display_name}`);
        try {
          await onSaved();
        } catch {
          // The sheet reports its own reload failure; a rejection here must not go unhandled.
        }
      }
    }
  }

  function handleFieldKeydown(e: KeyboardEvent) {
    if (e.key === 'Enter' && !isIMEComposing(e) && !saving) {
      e.preventDefault();
      void handleSubmit();
    }
  }
</script>

<Dialog bind:open title={dialogTitle} busy={saving}>
  <span class="sr-only" aria-live="polite">
    {copyFeedback.announcement || inviteAnnouncement}
  </span>

  {#if createdInvite}
    <div class="pf-form" bind:this={inviteRevealEl}>
      <p class="pf-invite-copy">
        Share this one-time link with {createdPersonName} so they can choose a password and sign in.
      </p>
      <div class="pf-invite-row" onfocusin={selectOnFocus}>
        <div class="pf-invite-input">
          <Field label="Invite link" value={createdInvite.invite_url} readonly mono />
        </div>
        <div class="pf-invite-btn">
          <Button
            variant="primary"
            icon={copyFeedback.isCopied('invite') ? 'check' : 'copy'}
            onclick={() =>
              void copyFeedback.copy(createdInvite!.invite_url, {
                key: 'invite',
                label: 'Invite link',
              })}
          >
            {copyFeedback.isCopied('invite') ? 'Copied' : 'Copy link'}
          </Button>
        </div>
      </div>
      <p class="pf-invite-note">
        Shown once and expires after 7 days. You can create a fresh link anytime from Sign-in.
      </p>
    </div>
  {:else if inviteRetryError}
    <div class="pf-form">
      <p class="pf-invite-copy">
        {createdPersonName} was added to your library, but creating their invite link failed.
      </p>
      <p class="pf-submit-error" role="alert">{inviteRetryError}</p>
      <p class="pf-invite-note">
        You can try creating the link again now, or close and open Sign-in on their row later.
      </p>
    </div>
  {:else}
    <div class="pf-form" bind:this={formEl}>
      {#if isEdit && user}
        <p class="pf-id" dir="ltr">{user.id}</p>
      {:else}
        <Field
          label={isLocalAuth ? 'Username or email' : 'Sign-in email'}
          type={isLocalAuth ? 'text' : 'email'}
          placeholder={isLocalAuth ? 'leo or leo@example.com' : 'kid@example.com'}
          autocapitalize="none"
          spellcheck={false}
          bind:value={email}
          error={emailError}
          readonly={saving}
          autofocus
          oninput={() => {
            if (emailError) emailError = '';
            if (submitError) submitError = '';
          }}
          onkeydown={handleFieldKeydown}
        />
      {/if}

      <Field
        label="Name"
        placeholder="Leo"
        bind:value={name}
        readonly={saving}
        autofocus={isEdit}
        oninput={() => {
          if (submitError) submitError = '';
        }}
        onkeydown={handleFieldKeydown}
      />

      {#if !isEdit && isLocalAuth}
        <RadioList
          legend="Sign-in setup"
          options={credentialOptions}
          value={credentialMode}
          onchange={(v) => {
            if (saving) return;
            if (v === 'invite' || v === 'password') {
              credentialMode = v;
              if (v === 'invite') password = '';
              passwordError = '';
              submitError = '';
            }
          }}
        />

        {#if credentialMode === 'password'}
          <Field
            label="Password"
            name="person-initial-password"
            type="password"
            hint={`At least ${MIN_LOCAL_PASSWORD_LEN} characters`}
            autocomplete="off"
            ignorePasswordManager
            bind:value={password}
            error={passwordError}
            readonly={saving}
            oninput={() => {
              if (passwordError) passwordError = '';
              if (submitError) submitError = '';
            }}
            onkeydown={handleFieldKeydown}
          />
        {/if}
      {/if}

      <RadioList
        legend="Role"
        hint={roleDisabledReason}
        options={roleOptions}
        value={role}
        onchange={(v) => {
          if (saving) return;
          if (v === 'reader' || v === 'admin') {
            role = v;
            if (v === 'admin') shelvesError = '';
          }
        }}
      />

      {#if effectiveRole === 'reader'}
        <RadioList
          legend="Can see"
          options={scopeOptions}
          value={shelfScope}
          onchange={(v) => {
            if (saving) return;
            handleScopeChange(v);
          }}
        />

        {#if shelfScope === 'selected'}
          <div class="pf-shelves" data-invalid={shelvesError ? 'true' : undefined}>
            <ShelfPicker
              {selectedTags}
              {allTags}
              bind:customTag
              busy={saving}
              error={shelvesError}
              onChange={setTags}
            />
          </div>
        {/if}

        <div class="pf-discover">
          <ToggleRow
            label="Allow discovery and requests"
            hint="Search Open Library and Project Gutenberg, and ask for books"
            checked={canDiscover}
            busy={saving}
            onchange={(v) => {
              canDiscover = v;
              discoverTouched = true;
            }}
          />
        </div>
      {/if}

      {#if submitError}
        <p class="pf-submit-error" role="alert">{submitError}</p>
      {/if}
    </div>
  {/if}

  {#snippet footer()}
    {#if createdInvite}
      <Button variant="primary" onclick={() => (open = false)}>Done</Button>
    {:else if inviteRetryError}
      <Button variant="ghost" disabled={saving} onclick={() => (open = false)}>Done</Button>
      <Button variant="primary" busy={saving} onclick={() => void retryCreateInvite()}>
        {saving ? 'Creating link…' : 'Try creating link again'}
      </Button>
    {:else}
      <Button variant="ghost" disabled={saving} onclick={() => (open = false)}>Cancel</Button>
      <Button variant="primary" busy={saving} onclick={() => void handleSubmit()}>
        {#if isEdit}
          {saving ? 'Saving…' : 'Save'}
        {:else}
          {saving ? 'Adding…' : 'Add person'}
        {/if}
      </Button>
    {/if}
  {/snippet}
</Dialog>

<style>
  .pf-form {
    display: flex;
    flex-direction: column;
    gap: var(--space-4);
  }

  .pf-id {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-snug);
    color: var(--color-ink-secondary);
    overflow-wrap: anywhere;
  }

  .pf-shelves {
    padding-top: var(--space-1);
  }

  .pf-discover {
    border-top: var(--border-hairline) solid var(--color-line);
    padding-top: var(--space-1);
  }

  .pf-submit-error {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-danger);
    max-width: var(--prose-max);
  }

  .pf-invite-copy {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-sm);
    line-height: var(--leading-normal);
    color: var(--color-ink);
    max-width: var(--prose-max);
  }

  .pf-invite-row {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--space-2);
  }

  .pf-invite-input {
    flex: 1 1 var(--cover-hero-lg);
    min-width: 0;
  }

  .pf-invite-btn {
    flex-shrink: 0;
  }

  .pf-invite-note {
    margin: 0;
    font-family: var(--font-sans);
    font-size: var(--text-xs);
    line-height: var(--leading-normal);
    color: var(--color-ink-secondary);
  }
</style>
