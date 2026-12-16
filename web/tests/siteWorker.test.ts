import test from 'node:test';
import assert from 'node:assert/strict';

import worker, { parseByteRange } from '../../site-worker.mjs';

const PAYLOAD = new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);

function makeEnv(status = 200) {
  return {
    ASSETS: {
      async fetch(req: Request) {
        if (status !== 200) {
          return new Response('Not found', { status });
        }
        return new Response(req.method === 'HEAD' ? null : PAYLOAD, {
          status: 200,
          headers: {
            'Content-Type': 'audio/mpeg',
            'Cache-Control': 'public, max-age=604800',
            'X-Content-Type-Options': 'nosniff',
            ETag: '"demo-etag"',
          },
        });
      },
    },
  };
}

test('parseByteRange handles valid, open-ended, suffix, and invalid byte ranges', () => {
  assert.deepEqual(parseByteRange('bytes=0-1', 10), { kind: 'range', start: 0, end: 1 });
  assert.deepEqual(parseByteRange('bytes=4-', 10), { kind: 'range', start: 4, end: 9 });
  assert.deepEqual(parseByteRange('bytes=8-999', 10), { kind: 'range', start: 8, end: 9 });
  assert.deepEqual(parseByteRange('bytes=-3', 10), { kind: 'range', start: 7, end: 9 });
  assert.deepEqual(parseByteRange('bytes=-999', 10), { kind: 'range', start: 0, end: 9 });
  assert.deepEqual(parseByteRange('bytes=10-12', 10), { kind: 'unsatisfiable' });
  assert.deepEqual(parseByteRange('bytes=5-2', 10), { kind: 'unsatisfiable' });
  assert.deepEqual(parseByteRange('bytes=-0', 10), { kind: 'unsatisfiable' });
  assert.deepEqual(parseByteRange('bytes=0-1, 4-5', 10), { kind: 'none' });
  assert.deepEqual(parseByteRange('items=0-1', 10), { kind: 'none' });
});

test('site worker serves Safari-compatible 206 Partial Content and preserves headers', async () => {
  const env = makeEnv();

  // Safari probe Range: bytes=0-1
  const res206 = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', { headers: { Range: 'bytes=0-1' } }),
    env
  );
  assert.equal(res206.status, 206);
  assert.equal(res206.headers.get('Accept-Ranges'), 'bytes');
  assert.equal(res206.headers.get('Content-Range'), 'bytes 0-1/10');
  assert.equal(res206.headers.get('Content-Length'), '2');
  assert.equal(res206.headers.get('X-Content-Type-Options'), 'nosniff');
  assert.deepEqual(new Uint8Array(await res206.arrayBuffer()), new Uint8Array([0, 1]));

  // Unsatisfiable range returns 416 with Content-Range: bytes */total
  const res416 = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', { headers: { Range: 'bytes=50-60' } }),
    env
  );
  assert.equal(res416.status, 416);
  assert.equal(res416.headers.get('Content-Range'), 'bytes */10');

  // If-Range ETag mismatch returns full 200 OK
  const resMismatch = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1', 'If-Range': '"stale-etag"' },
    }),
    env
  );
  assert.equal(resMismatch.status, 200);
  assert.equal(resMismatch.headers.get('Accept-Ranges'), 'bytes');
  assert.equal((await resMismatch.arrayBuffer()).byteLength, 10);

  // HEAD advertises Accept-Ranges: bytes
  const resHead = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', { method: 'HEAD' }),
    env
  );
  assert.equal(resHead.status, 200);
  assert.equal(resHead.headers.get('Accept-Ranges'), 'bytes');

  // 404 passes through untouched
  const res404 = await worker.fetch(
    new Request('https://varrovox.com/assets/missing.mp3', { headers: { Range: 'bytes=0-1' } }),
    makeEnv(404)
  );
  assert.equal(res404.status, 404);
});
