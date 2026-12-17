import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import {
  formatActivityProgress,
  formatAuthModeLabel,
  formatDeviceLabel,
  formatPopularReaders,
  totalAdminAttentionCount,
} from '../src/lib/admin.ts';
import { adminTabPath, parseAdminTab, parseRouteHash, routesEqual } from '../src/lib/router.ts';

describe('admin dashboard helpers & routing', () => {
  it('parses and formats admin hash routes', () => {
    assert.deepEqual(parseRouteHash('#/admin'), { name: 'admin', tab: 'overview' });
    assert.deepEqual(parseRouteHash('#/admin/people'), { name: 'admin', tab: 'people' });
    assert.deepEqual(parseRouteHash('#/admin/libraries'), { name: 'admin', tab: 'libraries' });
    assert.deepEqual(parseRouteHash('#/admin/organize'), { name: 'admin', tab: 'organize' });
    assert.deepEqual(parseRouteHash('#/admin/jobs'), { name: 'admin', tab: 'jobs' });
    assert.deepEqual(parseRouteHash('#/admin/system'), { name: 'admin', tab: 'system' });
    assert.deepEqual(parseRouteHash('#/admin/unknown'), { name: 'admin', tab: 'overview' });

    assert.equal(parseAdminTab('PEOPLE'), 'people');
    assert.equal(parseAdminTab(''), 'overview');
    assert.equal(adminTabPath('overview'), '/admin');
    assert.equal(adminTabPath('jobs'), '/admin/jobs');

    assert.equal(
      routesEqual({ name: 'admin', tab: 'people' }, { name: 'admin', tab: 'people' }),
      true
    );
    assert.equal(
      routesEqual({ name: 'admin', tab: 'people' }, { name: 'admin', tab: 'jobs' }),
      false
    );
  });

  it('formats device labels, activity progress, popular readers, and attention counts', () => {
    assert.equal(formatDeviceLabel(''), 'Varrovox');
    assert.equal(formatDeviceLabel('varrovox'), 'Varrovox');
    assert.equal(formatDeviceLabel('Kobo'), 'Kobo');
    assert.equal(formatDeviceLabel('KOReader'), 'KOReader');

    assert.equal(
      formatActivityProgress({
        finished_at: '2026-12-16T10:00:00Z',
        percent: 100,
        chapter_title: 'Epilogue',
        chapter_index: 12,
      }),
      'Finished'
    );
    assert.equal(
      formatActivityProgress(
        {
          finished_at: '',
          percent: 42,
          chapter_title: 'Chapter 4',
          chapter_index: 4,
          mode: 'listening',
        },
        true
      ),
      'Listening · Chapter 4 · 42%'
    );
    assert.equal(
      formatActivityProgress({
        finished_at: '',
        percent: 0,
        chapter_title: '',
        chapter_index: 0,
      }),
      'Started'
    );

    assert.equal(
      formatPopularReaders({ total_readers: 3, active_readers: 1, finished_readers: 2 }),
      '3 readers · 1 reading, 2 finished'
    );
    assert.equal(
      formatPopularReaders({ total_readers: 1, active_readers: 1, finished_readers: 0 }),
      '1 reader · 1 reading'
    );

    assert.equal(formatAuthModeLabel('local'), 'Built-in accounts');
    assert.equal(formatAuthModeLabel('cloudflare'), 'Cloudflare Access');
    assert.equal(formatAuthModeLabel('proxy'), 'Reverse proxy header');
    assert.equal(formatAuthModeLabel('none'), 'Local mode · no sign-in');

    assert.deepEqual(parseRouteHash('#/invite/vvi_abc123'), { name: 'invite', token: 'vvi_abc123' });
    assert.deepEqual(parseRouteHash('#/invite'), { name: 'invite', token: '' });
    assert.deepEqual(parseRouteHash('#/invite/'), { name: 'invite', token: '' });
    assert.equal(
      routesEqual({ name: 'invite', token: 'vvi_abc123' }, { name: 'invite', token: 'vvi_abc123' }),
      true
    );
    assert.equal(
      routesEqual({ name: 'invite', token: 'vvi_abc123' }, { name: 'invite', token: 'vvi_other' }),
      false
    );

    assert.equal(
      totalAdminAttentionCount({
        failedJobs: 2,
        pendingRequests: 1,
        pendingMatches: 3,
        unresolvedFlags: 4,
      }),
      10
    );
  });
});
