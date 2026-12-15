import type { UserRow } from './api';

export interface PersonFormInput {
  mode: 'add' | 'edit';
  existingUserId?: string;
  email: string;
  name: string;
  effectiveRole: 'admin' | 'reader';
  shelfScope: 'all' | 'selected';
  selectedTags: readonly string[];
  canDiscover: boolean;
  discoverTouched: boolean;
}

export interface PersonUpsertPayload {
  id: string;
  display_name: string;
  role: 'admin' | 'reader';
  allowed_tags: string[];
  can_discover: boolean | null;
}

export type PersonFormResult =
  | { ok: true; payload: PersonUpsertPayload }
  | { ok: false; field: 'email' | 'shelves'; error: string };

/**
 * Normalize and deduplicate shelf tags (trimmed, lowercased, non-empty).
 */
export function normalizeShelfTags(tags: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of tags) {
    const t = raw.trim().toLowerCase();
    if (!t || seen.has(t)) continue;
    seen.add(t);
    out.push(t);
  }
  return out;
}

/**
 * Validate and build the upsert payload for a person form submission.
 * Refuses to submit a shelf-restricted reader with no shelves enabled because
 * the server treats an empty `allowed_tags` list as unrestricted access to all books.
 */
export function buildPersonUpsertPayload(input: PersonFormInput): PersonFormResult {
  const isEdit = input.mode === 'edit' && Boolean(input.existingUserId);
  const normalizedEmail = input.email.trim().toLowerCase();
  if (!isEdit && !normalizedEmail) {
    return {
      ok: false,
      field: 'email',
      error: 'Enter an email address',
    };
  }

  const normalizedTags = normalizeShelfTags(input.selectedTags);
  if (input.effectiveRole === 'reader' && input.shelfScope === 'selected' && normalizedTags.length === 0) {
    return {
      ok: false,
      field: 'shelves',
      error: 'Choose at least one shelf, or pick All books',
    };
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

  return {
    ok: true,
    payload: {
      id,
      display_name: displayName,
      role: input.effectiveRole,
      allowed_tags: allowedTags,
      can_discover: canDiscoverPayload,
    },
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
