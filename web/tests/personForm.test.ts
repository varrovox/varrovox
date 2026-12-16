import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildPersonUpsertPayload,
  formatPersonActivity,
} from '../src/lib/personForm.ts';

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
  assert.equal(res.ok, false);
  if (!res.ok) {
    assert.equal(res.field, 'shelves');
    assert.ok(res.error.length > 0);
  }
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
  assert.equal(res.ok, false);
  if (!res.ok) {
    assert.equal(res.field, 'shelves');
    assert.ok(res.error.length > 0);
  }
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
  assert.equal(res.ok, false);
  if (!res.ok) {
    assert.equal(res.field, 'email');
    assert.ok(res.error.length > 0);
  }
});

test('buildPersonUpsertPayload allows selected shelves when at least one tag is chosen', () => {
  const res = buildPersonUpsertPayload({
    mode: 'add',
    email: '  Leo@Example.com ',
    name: '',
    effectiveRole: 'reader',
    shelfScope: 'selected',
    selectedTags: [' Kids ', 'family', '', '  ', 'KIDS', 'Family'],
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

test('formatPersonActivity treats equal last_seen_at/created_at as pre-added rather than signed-in', () => {
  const fmt = (iso?: string) => (iso ? '2d ago' : '');
  const preAddedEqual = formatPersonActivity(
    { created_at: '2026-12-10T00:00:00Z', last_seen_at: '2026-12-10T00:00:00Z' },
    fmt
  );
  const preAddedNoSeen = formatPersonActivity(
    { created_at: '2026-12-10T00:00:00Z', last_seen_at: '' },
    fmt
  );
  const signedInLater = formatPersonActivity(
    { created_at: '2026-12-01T00:00:00Z', last_seen_at: '2026-12-10T00:00:00Z' },
    fmt
  );
  const emptyTimestamps = formatPersonActivity({ created_at: '', last_seen_at: '' }, fmt);

  assert.equal(preAddedEqual, preAddedNoSeen);
  assert.ok(preAddedEqual.includes('2d ago'));
  assert.notEqual(signedInLater, preAddedEqual);
  assert.ok(signedInLater.includes('2d ago'));
  assert.ok(emptyTimestamps.length > 0 && !emptyTimestamps.includes('2d ago'));
});
