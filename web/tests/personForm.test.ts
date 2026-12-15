import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildPersonUpsertPayload,
  formatPersonActivity,
  formatPersonMeta,
  normalizeShelfTags,
} from '../src/lib/personForm.ts';

test('normalizeShelfTags trims, lowercases, drops blanks and deduplicates', () => {
  assert.deepEqual(normalizeShelfTags([' Kids ', 'family', '', '  ', 'KIDS', 'Family']), [
    'kids',
    'family',
  ]);
});

test('buildPersonUpsertPayload refuses adding a shelf-restricted reader with zero shelves', () => {
  const res = buildPersonUpsertPayload({
    mode: 'add',
    email: 'kid@example.com',
    name: 'Leo',
    effectiveRole: 'reader',
    shelfScope: 'selected',
    selectedTags: [],
    canDiscover: false,
    discoverTouched: false,
  });
  assert.deepEqual(res, {
    ok: false,
    field: 'shelves',
    error: 'Choose at least one shelf, or pick All books',
  });
});

test('buildPersonUpsertPayload refuses editing a shelf-restricted reader when all shelves are toggled off', () => {
  const res = buildPersonUpsertPayload({
    mode: 'edit',
    existingUserId: 'leo@example.com',
    email: 'leo@example.com',
    name: 'Leo',
    effectiveRole: 'reader',
    shelfScope: 'selected',
    selectedTags: ['   '],
    canDiscover: false,
    discoverTouched: false,
  });
  assert.deepEqual(res, {
    ok: false,
    field: 'shelves',
    error: 'Choose at least one shelf, or pick All books',
  });
});

test('buildPersonUpsertPayload refuses adding a person with an empty email before checking shelves', () => {
  const res = buildPersonUpsertPayload({
    mode: 'add',
    email: '   ',
    name: 'Leo',
    effectiveRole: 'reader',
    shelfScope: 'selected',
    selectedTags: [],
    canDiscover: false,
    discoverTouched: false,
  });
  assert.deepEqual(res, {
    ok: false,
    field: 'email',
    error: 'Enter an email address',
  });
});

test('buildPersonUpsertPayload allows selected shelves when at least one tag is chosen', () => {
  const res = buildPersonUpsertPayload({
    mode: 'add',
    email: '  Leo@Example.com ',
    name: '',
    effectiveRole: 'reader',
    shelfScope: 'selected',
    selectedTags: ['Kids', 'family', 'kids'],
    canDiscover: false,
    discoverTouched: false,
  });
  assert.deepEqual(res, {
    ok: true,
    payload: {
      id: 'leo@example.com',
      display_name: 'leo',
      role: 'reader',
      allowed_tags: ['kids', 'family'],
      can_discover: null,
    },
  });
});

test('buildPersonUpsertPayload sends empty allowed_tags when All books is chosen', () => {
  const res = buildPersonUpsertPayload({
    mode: 'edit',
    existingUserId: 'leo@example.com',
    email: 'leo@example.com',
    name: 'Leo',
    effectiveRole: 'reader',
    shelfScope: 'all',
    selectedTags: ['kids'],
    canDiscover: false,
    discoverTouched: true,
  });
  assert.deepEqual(res, {
    ok: true,
    payload: {
      id: 'leo@example.com',
      display_name: 'Leo',
      role: 'reader',
      allowed_tags: [],
      can_discover: false,
    },
  });
});

test('buildPersonUpsertPayload ignores shelf scope and discovery override for admins', () => {
  const res = buildPersonUpsertPayload({
    mode: 'edit',
    existingUserId: 'admin@example.com',
    email: 'admin@example.com',
    name: '',
    effectiveRole: 'admin',
    shelfScope: 'selected',
    selectedTags: [],
    canDiscover: false,
    discoverTouched: true,
  });
  assert.deepEqual(res, {
    ok: true,
    payload: {
      id: 'admin@example.com',
      display_name: 'admin@example.com',
      role: 'admin',
      allowed_tags: [],
      can_discover: null,
    },
  });
});

test('formatPersonMeta shows effective discovery for shelf-limited readers and off-override all-books readers', () => {
  assert.equal(
    formatPersonMeta({ role: 'admin', env_admin: false, allowed_tags: [], can_discover: true }),
    'Admin'
  );
  assert.equal(
    formatPersonMeta({ role: 'admin', env_admin: true, allowed_tags: [], can_discover: true }),
    'Admin · set in server config'
  );
  assert.equal(
    formatPersonMeta({ role: 'reader', allowed_tags: [], can_discover: true }),
    'Reader · all books'
  );
  assert.equal(
    formatPersonMeta({ role: 'reader', allowed_tags: [], can_discover: false }),
    'Reader · all books · discovery off'
  );
  assert.equal(
    formatPersonMeta({ role: 'reader', allowed_tags: ['kids', 'family'], can_discover: false }),
    'Reader · kids, family · discovery off'
  );
  assert.equal(
    formatPersonMeta({ role: 'reader', allowed_tags: ['kids'], can_discover: true }),
    'Reader · kids · discovery on'
  );
});

test('formatPersonActivity says Added when last_seen_at equals created_at and Last seen otherwise', () => {
  const fmt = (iso?: string) => (iso ? '2d ago' : '');
  assert.equal(
    formatPersonActivity(
      { created_at: '2026-12-10T00:00:00Z', last_seen_at: '2026-12-10T00:00:00Z' },
      fmt
    ),
    'Added 2d ago'
  );
  assert.equal(
    formatPersonActivity(
      { created_at: '2026-12-01T00:00:00Z', last_seen_at: '2026-12-10T00:00:00Z' },
      fmt
    ),
    'Last seen 2d ago'
  );
  assert.equal(
    formatPersonActivity({ created_at: '2026-12-10T00:00:00Z', last_seen_at: '' }, fmt),
    'Added 2d ago'
  );
  assert.equal(
    formatPersonActivity({ created_at: '', last_seen_at: '' }, fmt),
    'Has not signed in yet'
  );
});
