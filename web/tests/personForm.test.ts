import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildPersonUpsertPayload,
  formatPersonAccessStatus,
  formatPersonActivity,
  validateAccountIdentifier,
  validateLocalPassword,
} from '../src/lib/personForm.ts';

test('buildPersonUpsertPayload refuses adding a shelf-restricted reader with zero shelves', () => {
  const res = buildPersonUpsertPayload({
    mode: 'add',
    email: 'kid@example.com',
    name: 'Sam',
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
    existingUserId: 'sam@example.com',
    email: 'sam@example.com',
    name: 'Sam',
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
    name: 'Sam',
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
    email: '  Sam@Example.com ',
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
      id: 'sam@example.com',
      display_name: 'sam',
      role: 'reader',
      allowed_tags: ['kids', 'family'],
      can_discover: null,
    },
  });
});

test('buildPersonUpsertPayload sends empty allowed_tags when All books is chosen', () => {
  const res = buildPersonUpsertPayload({
    mode: 'edit',
    existingUserId: 'sam@example.com',
    email: 'sam@example.com',
    name: 'Sam',
    effectiveRole: 'reader',
    shelfScope: 'all',
    selectedTags: ['kids'],
    canDiscover: false,
    discoverTouched: true,
  });
  assert.deepEqual(res, {
    ok: true,
    payload: {
      id: 'sam@example.com',
      display_name: 'Sam',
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

test('local auth person form supports usernames, initial passwords, and access status labels', () => {
  assert.equal(validateAccountIdentifier('leo', false), null);
  assert.equal(validateAccountIdentifier('mom@example.com', false), null);
  assert.ok(validateAccountIdentifier('default', false));
  assert.ok(validateAccountIdentifier('a', false));
  assert.ok(validateAccountIdentifier('bad user', false));

  assert.equal(validateLocalPassword('correct-horse'), null);
  assert.ok(validateLocalPassword('short'));
  assert.ok(validateLocalPassword('        '));

  const pwMissing = buildPersonUpsertPayload({
    mode: 'add',
    authMode: 'local',
    email: 'leo',
    name: 'Leo',
    effectiveRole: 'reader',
    shelfScope: 'all',
    selectedTags: [],
    canDiscover: true,
    discoverTouched: false,
    password: 'short',
    requirePassword: true,
  });
  assert.equal(pwMissing.ok, false);
  if (!pwMissing.ok) {
    assert.equal(pwMissing.field, 'password');
  }

  const withPw = buildPersonUpsertPayload({
    mode: 'add',
    authMode: 'local',
    email: 'Leo',
    name: '',
    effectiveRole: 'reader',
    shelfScope: 'selected',
    selectedTags: ['kids'],
    canDiscover: false,
    discoverTouched: false,
    password: 'leo-password-123',
    requirePassword: true,
  });
  assert.deepEqual(withPw, {
    ok: true,
    payload: {
      id: 'leo',
      display_name: 'leo',
      role: 'reader',
      allowed_tags: ['kids'],
      can_discover: null,
      password: 'leo-password-123',
    },
  });

  assert.equal(
    formatPersonAccessStatus({ has_password: false, invite_expires_at: '2026-12-23T00:00:00Z' }, 'local'),
    'invite pending'
  );
  assert.equal(
    formatPersonAccessStatus({ has_password: true, invite_expires_at: '2026-12-23T00:00:00Z' }, 'local'),
    'reset link active'
  );
  assert.equal(formatPersonAccessStatus({ has_password: false }, 'local'), 'no password set');
  assert.equal(formatPersonAccessStatus({ has_password: true }, 'local'), '');
  assert.equal(formatPersonAccessStatus({ has_password: false }, 'cloudflare'), '');
});

test('buildPersonUpsertPayload prevents overwriting existing accounts when existingUserIds is provided', () => {
  const dup = buildPersonUpsertPayload({
    mode: 'add',
    authMode: 'local',
    existingUserIds: ['admin', 'Leo'],
    email: '  leo  ',
    name: 'Leo',
    effectiveRole: 'reader',
    shelfScope: 'all',
    selectedTags: [],
    canDiscover: true,
    discoverTouched: false,
  });
  assert.equal(dup.ok, false);
  if (!dup.ok) {
    assert.equal(dup.field, 'email');
    assert.ok(dup.error.includes('already exists'));
  }

  const fresh = buildPersonUpsertPayload({
    mode: 'add',
    authMode: 'local',
    existingUserIds: ['admin', 'leo'],
    email: 'maya',
    name: 'Maya',
    effectiveRole: 'reader',
    shelfScope: 'all',
    selectedTags: [],
    canDiscover: true,
    discoverTouched: false,
  });
  assert.deepEqual(fresh, {
    ok: true,
    payload: {
      id: 'maya',
      display_name: 'Maya',
      role: 'reader',
      allowed_tags: [],
      can_discover: null,
      create_only: true,
    },
  });
});

test('buildPersonUpsertPayload preserves non-local SSO identifiers in proxy/cloudflare mode', () => {
  const proxyId = buildPersonUpsertPayload({
    mode: 'add',
    authMode: 'proxy',
    email: "google-oauth2|o'brien@example.com",
    name: "O'Brien",
    effectiveRole: 'reader',
    shelfScope: 'all',
    selectedTags: [],
    canDiscover: true,
    discoverTouched: false,
  });
  assert.deepEqual(proxyId, {
    ok: true,
    payload: {
      id: "google-oauth2|o'brien@example.com",
      display_name: "O'Brien",
      role: 'reader',
      allowed_tags: [],
      can_discover: null,
    },
  });
});
