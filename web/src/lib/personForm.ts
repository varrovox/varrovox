import type { UserRow } from './api';
import { normalizeTags } from './format.ts';

export const MIN_LOCAL_PASSWORD_LEN = 8;

const VALID_USER_ID_RE = /^[a-z0-9](?:[a-z0-9._@+-]{0,118}[a-z0-9])?$/;

export function validateAccountIdentifier(raw: string, requireEmailStyle = false): string | null {
  const id = raw.trim().toLowerCase();
  if (!id) {
    return requireEmailStyle ? 'Enter an email address' : 'Enter a username or email';
  }
  if (id === 'default') {
    return 'Choose a different username';
  }
  if (id.length < 2 || id.length > 120) {
    return 'Must be between 2 and 120 characters';
  }
  if (id.includes('..')) {
    return 'Cannot contain consecutive dots';
  }
  if ((id.match(/@/g)?.length ?? 0) > 1) {
    return 'Use at most one @ symbol';
  }
  if (!VALID_USER_ID_RE.test(id)) {
    return 'Start and end with a letter or number; use only letters, numbers, and . _ - + @';
  }
  return null;
}

export function validateLocalPassword(password: string): string | null {
  if (!password.trim()) return 'Enter a password';
  if (Array.from(password).length < MIN_LOCAL_PASSWORD_LEN) {
    return `Use at least ${MIN_LOCAL_PASSWORD_LEN} characters`;
  }
  return null;
}

export interface PersonFormInput {
  mode: 'add' | 'edit';
  authMode?: string;
  existingUserId?: string;
  existingUserIds?: readonly string[];
  email: string;
  name: string;
  effectiveRole: 'admin' | 'reader';
  shelfScope: 'all' | 'selected';
  selectedTags: readonly string[];
  canDiscover: boolean;
  discoverTouched: boolean;
  password?: string;
  requirePassword?: boolean;
}

export interface PersonUpsertPayload {
  id: string;
  display_name: string;
  role: 'admin' | 'reader';
  allowed_tags: string[];
  can_discover: boolean | null;
  password?: string;
  create_only?: boolean;
}

export type PersonFormResult =
  | { ok: true; payload: PersonUpsertPayload }
  | { ok: false; field: 'email' | 'shelves' | 'password'; error: string };

export function buildPersonUpsertPayload(input: PersonFormInput): PersonFormResult {
  const isEdit = input.mode === 'edit' && Boolean(input.existingUserId);
  const normalizedEmail = input.email.trim().toLowerCase();
  const isLocal = input.authMode === 'local';
  if (!isEdit) {
    const idErr = isLocal
      ? validateAccountIdentifier(normalizedEmail, false)
      : !normalizedEmail
        ? 'Enter an email address'
        : normalizedEmail === 'default'
          ? 'Choose a different identifier'
          : null;
    if (idErr) {
      return {
        ok: false,
        field: 'email',
        error: idErr,
      };
    }
    if (
      input.existingUserIds &&
      input.existingUserIds.some((u) => u.trim().toLowerCase() === normalizedEmail)
    ) {
      return {
        ok: false,
        field: 'email',
        error: 'This account already exists — edit them from the list instead',
      };
    }
  }

  const normalizedTags = normalizeTags(input.selectedTags);
  if (input.effectiveRole === 'reader' && input.shelfScope === 'selected' && normalizedTags.length === 0) {
    return {
      ok: false,
      field: 'shelves',
      error: 'Choose at least one shelf, or pick All books',
    };
  }

  const password = input.password ?? '';
  if (!isEdit && isLocal && input.requirePassword) {
    const pwErr = validateLocalPassword(password);
    if (pwErr) {
      return {
        ok: false,
        field: 'password',
        error: pwErr,
      };
    }
  }

  const id = isEdit ? (input.existingUserId as string) : normalizedEmail;
  const trimmedName = input.name.trim();
  const displayName = isEdit
    ? trimmedName || id
    : trimmedName || normalizedEmail.split('@')[0];

  const allowedTags =
    input.effectiveRole === 'admin' || input.shelfScope === 'all' ? [] : normalizedTags;
  const canDiscoverPayload =
    input.effectiveRole === 'admin' ? null : input.discoverTouched ? input.canDiscover : null;

  const payload: PersonUpsertPayload = {
    id,
    display_name: displayName,
    role: input.effectiveRole,
    allowed_tags: allowedTags,
    can_discover: canDiscoverPayload,
  };
  if (!isEdit && input.existingUserIds) {
    payload.create_only = true;
  }
  if (!isEdit && isLocal && input.requirePassword && password) {
    payload.password = password;
  }

  return {
    ok: true,
    payload,
  };
}

/**
 * Format the role, shelf scope, and effective discovery line for a person row.
 * - Admins: "Admin" (or "Admin · set in server config")
 * - Readers with all books: adds "· discovery off" only when can_discover is false
 * - Readers limited to shelves: always states "· discovery on" or "· discovery off"
 */
export function formatPersonMeta(u: Pick<UserRow, 'role' | 'env_admin' | 'allowed_tags' | 'can_discover'>): string {
  if (u.role === 'admin') {
    return u.env_admin ? 'Admin · set in server config' : 'Admin';
  }
  const tags = u.allowed_tags || [];
  if (tags.length === 0) {
    return u.can_discover ? 'Reader · all books' : 'Reader · all books · discovery off';
  }
  return `Reader · ${tags.join(', ')} · ${u.can_discover ? 'discovery on' : 'discovery off'}`;
}

export function formatPersonAccessStatus(
  u: Pick<UserRow, 'has_password' | 'invite_expires_at'>,
  authMode: string
): string {
  if (authMode !== 'local') return '';
  if (u.invite_expires_at) {
    return u.has_password ? 'reset link active' : 'invite pending';
  }
  if (u.has_password === false) {
    return 'no password set';
  }
  return '';
}

/**
 * Format the activity line for a person row.
 * Because the server stamps last_seen_at equal to created_at when a user is pre-added,
 * equal timestamps read "Added {relative}" instead of claiming they signed in.
 */
export function formatPersonActivity(
  u: Pick<UserRow, 'created_at' | 'last_seen_at'>,
  formatRelative: (iso: string) => string
): string {
  if (!u.last_seen_at) {
    const addedRel = u.created_at ? formatRelative(u.created_at) : '';
    return addedRel ? `Added ${addedRel}` : 'Has not signed in yet';
  }
  if (u.created_at && u.last_seen_at === u.created_at) {
    const addedRel = formatRelative(u.created_at);
    return addedRel ? `Added ${addedRel}` : 'Has not signed in yet';
  }
  const seenRel = formatRelative(u.last_seen_at);
  return seenRel ? `Last seen ${seenRel}` : 'Has not signed in yet';
}
