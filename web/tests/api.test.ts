import test from 'node:test';
import assert from 'node:assert/strict';

import {
  ApiError,
  bookCoverUrl,
  clampVoiceSpeed,
  fmtBytes,
  fmtClock,
  fmtDuration,
  fmtRelativeTimeInline,
  jobKindLabel,
  parseApiResponse,
  voicePreviewKey,
} from '../src/lib/api.ts';

test('parseApiResponse parses valid JSON and empty 204 bodies', () => {
  assert.deepEqual(parseApiResponse<{ ok: boolean }>(200, true, 'application/json', '{"ok":true}'), { ok: true });
  assert.equal(parseApiResponse(204, true, '', ''), null);
});

test('parseApiResponse turns HTTP 200 HTML (CF Access login redirect) into 401 ApiError', () => {
  assert.throws(
    () => parseApiResponse(200, true, 'text/html; charset=utf-8', '<!DOCTYPE html><html>Sign in</html>'),
    (err: unknown) => err instanceof ApiError && err.status === 401 && !err.isNetwork
  );

  // Even without text/html Content-Type, HTML document body is detected
  assert.throws(
    () => parseApiResponse(200, true, 'text/plain', '  <!doctype html><html>Cloudflare Access</html>'),
    (err: unknown) => err instanceof ApiError && err.status === 401
  );
});

test('parseApiResponse turns malformed JSON on 200 into 502 ApiError and surfaces server errors', () => {
  assert.throws(
    () => parseApiResponse(200, true, 'application/json', 'not-json-payload'),
    (err: unknown) => err instanceof ApiError && err.status === 502
  );

  assert.throws(
    () => parseApiResponse(403, false, 'application/json', '{"error":"admin required"}'),
    (err: unknown) => err instanceof ApiError && err.status === 403 && err.message === 'admin required'
  );

  assert.throws(
    () => parseApiResponse(500, false, 'text/plain', 'upstream boom'),
    (err: unknown) => err instanceof ApiError && err.status === 500 && err.message === 'upstream boom'
  );
});

test('formatting and voice helpers handle boundaries cleanly', () => {
  assert.equal(fmtDuration(0), '0m');
  assert.equal(fmtDuration(45_000), '45s');
  assert.equal(fmtDuration(125_000), '2m 5s');
  assert.equal(fmtDuration(3_720_000), '1h 2m');

  assert.equal(fmtClock(-5), '0:00');
  assert.equal(fmtClock(65), '1:05');
  assert.equal(fmtClock(3661), '1:01:01');

  assert.equal(fmtBytes(0), '0 B');
  assert.equal(fmtBytes(512), '512 B');
  assert.equal(fmtBytes(1536), '1.5 KB');
  assert.equal(fmtBytes(5 * 1024 * 1024), '5.0 MB');
  assert.equal(fmtBytes(2.5 * 1024 * 1024 * 1024), '2.50 GB');

  assert.equal(clampVoiceSpeed(NaN), 1.0);
  assert.equal(clampVoiceSpeed(0.1), 0.5);
  assert.equal(clampVoiceSpeed(3.0), 2.0);
  assert.equal(clampVoiceSpeed(1.256), 1.26);

  const baseKey = voicePreviewKey({ voice: 'bm_lewis', lang: 'b', speed: 1.1, text: 'Hello', raw: true });
  assert.equal(
    voicePreviewKey({ voice: 'bm_lewis', lang: 'b', speed: 1.1004, text: '  Hello  ', raw: true }),
    baseKey
  );
  assert.notEqual(
    voicePreviewKey({ voice: 'bf_emma', lang: 'b', speed: 1.1, text: 'Hello', raw: true }),
    baseKey
  );
  assert.notEqual(
    voicePreviewKey({ voice: 'bm_lewis', lang: 'a', speed: 1.1, text: 'Hello', raw: true }),
    baseKey
  );
  assert.notEqual(
    voicePreviewKey({ voice: 'bm_lewis', lang: 'b', speed: 1.2, text: 'Hello', raw: true }),
    baseKey
  );
  assert.notEqual(
    voicePreviewKey({ voice: 'bm_lewis', lang: 'b', speed: 1.1, text: 'Hello', raw: false }),
    baseKey
  );

  assert.equal(fmtRelativeTimeInline(new Date().toISOString()), 'just now');
  assert.equal(fmtRelativeTimeInline(new Date(Date.now() - 25 * 3600_000).toISOString()), 'yesterday');
});

test('jobKindLabel formats known, legacy, and unknown job kinds in sentence case', () => {
  assert.equal(jobKindLabel('render', true), 'Generating audio');
  assert.equal(jobKindLabel('render', false), 'Audio');
  assert.equal(jobKindLabel('voice_design', true), 'Designing voice');
  assert.equal(jobKindLabel('voice_design', false), 'Voice design');
  assert.equal(jobKindLabel('cast_analyze', true), 'Analyzing cast');
  assert.equal(jobKindLabel('cast_analyze', false), 'Cast analysis');
  assert.equal(jobKindLabel('custom_pipeline_step', false), 'Custom pipeline step');
  assert.equal(jobKindLabel('  ', false), 'Job');
});

test('bookCoverUrl builds canonical versioned cover URLs', () => {
  assert.equal(
    bookCoverUrl('dune', '2026-12-10T10:00:00Z', 'cover-a1b2c3d4.jpg'),
    '/api/books/dune/cover?v=2026-12-10T10%3A00%3A00Z%7Ccover-a1b2c3d4.jpg'
  );
  assert.equal(
    bookCoverUrl('dune', '2026-12-10T10:00:00Z', '@cache/covers/dune-9f8e7d6c.jpg'),
    '/api/books/dune/cover?v=2026-12-10T10%3A00%3A00Z%7Cdune-9f8e7d6c.jpg'
  );
  assert.equal(
    bookCoverUrl('dune', '2026-12-10T10:00:00Z'),
    '/api/books/dune/cover?v=2026-12-10T10%3A00%3A00Z'
  );
  assert.equal(bookCoverUrl('dune'), '/api/books/dune/cover');
  assert.equal(bookCoverUrl('dune', '', ''), '/api/books/dune/cover');
});
