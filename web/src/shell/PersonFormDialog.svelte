<script lang="ts">
  import { tick } from 'svelte';
  import { api, type UserRow } from '../lib/api';
  import { pushBackLayer } from '../lib/backStack';
  import { buildPersonUpsertPayload } from '../lib/personForm';
  import {
    Button,
    Dialog,
    Field,
    RadioList,
    ToggleRow,
    focusFirstInvalidField,
    type RadioOption,
  } from '../lib/ui';
  import ShelfPicker from './ShelfPicker.svelte';

  interface Props {
    open?: boolean;
    /** Parent sheet open state; Add-mode draft is preserved while the sheet stays open. */
    sheetOpen?: boolean;
    mode: 'add' | 'edit';
    user?: UserRow | null;
    currentUserId: string;
    allTags: readonly string[];
    onSaved: () => void | Promise<void>;
    onNotify: (msg: string, isErr?: boolean) => void;
  }

  let {
    open = $bindable(false),
    sheetOpen = true,
    mode,
    user = null,
    currentUserId,
    allTags,
    onSaved,
    onNotify,
  }: Props = $props();

  let email = $state('');
  let emailError = $state('');
  let shelvesError = $state('');
  let submitError = $state('');
  let name = $state('');
  let role = $state<'admin' | 'reader'>('reader');
  let shelfScope = $state<'all' | 'selected'>('all');
  let selectedTags = $state<string[]>([]);
  let customTag = $state('');
  let canDiscover = $state(true);
  let discoverTouched = $state(false);
  let formEl = $state<HTMLDivElement | null>(null);
  let saving = $state(false);
  let backTick = $state(0);
  let emailWrapEl = $state<HTMLDivElement | null>(null);
  let shelfPickerRef = $state<ShelfPicker | null>(null);
  let wasOpen = false;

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

  let isEdit = $derived(mode === 'edit' && user !== null);
  let editDisplayName = $derived(user ? user.display_name || user.id : '');
  let dialogTitle = $derived(isEdit ? `Edit ${editDisplayName}` : 'Add a person');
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
    submitError = '';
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

  async function handleSubmit() {
    if (saving) return;
    const built = buildPersonUpsertPayload({
      mode: isEdit ? 'edit' : 'add',
      existingUserId: user?.id,
      email,
      name,
      effectiveRole,
      shelfScope,
      selectedTags,
      canDiscover,
      discoverTouched,
    });
    if (!built.ok) {
      if (built.field === 'email') {
        emailError = built.error;
        shelvesError = '';
      } else {
        emailError = '';
        shelvesError = built.error;
      }
      await tick();
      focusFirstInvalidField(formEl);
      return;
    }

    emailError = '';
    shelvesError = '';
    submitError = '';
    saving = true;
    let saved = false;
    try {
      await api.upsertUser(built.payload);
      saved = true;
    } catch (e: unknown) {
      const msg =
        e instanceof Error && e.message
          ? e.message
          : isEdit
            ? 'Update failed'
            : 'Failed to add user';
      submitError = msg;
      onNotify(msg, true);
    } finally {
      saving = false;
    }
    if (saved) {
      if (!isEdit) {
        addDraft = emptyAddDraft();
        clearedDraftOnSubmit = true;
      }
      open = false;
      onNotify(isEdit ? `Updated ${built.payload.display_name}` : `Added ${built.payload.id}`);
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
  <div class="pf-form" bind:this={formEl}>
    {#if isEdit && user}
      <p class="pf-id">{user.id}</p>
    {:else}
      <div class="pf-field-wrap" bind:this={emailWrapEl}>
        <Field
          label="Sign-in email"
          type="email"
          placeholder="kid@example.com"
          bind:value={email}
          error={emailError}
          readonly={saving}
          autofocus
          oninput={() => {
            if (emailError) emailError = '';
          }}
          onkeydown={handleFieldKeydown}
        />
      </div>
    {/if}

    <Field
      label="Name"
      placeholder="Leo"
      bind:value={name}
      readonly={saving}
      autofocus={isEdit}
      onkeydown={handleFieldKeydown}
    />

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
            bind:this={shelfPickerRef}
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

  {#snippet footer()}
    <Button variant="ghost" disabled={saving} onclick={() => (open = false)}>Cancel</Button>
    <Button variant="primary" busy={saving} onclick={() => void handleSubmit()}>
      {#if isEdit}
        {saving ? 'Saving…' : 'Save'}
      {:else}
        {saving ? 'Adding…' : 'Add person'}
      {/if}
    </Button>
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

  .pf-field-wrap {
    display: contents;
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
</style>
