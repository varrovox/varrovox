import test from 'node:test';
import assert from 'node:assert/strict';

import worker, { parseByteRange } from '../../site-worker.mjs';

const PAYLOAD = new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);

function makeEnv(status = 200, extraHeaders: Record<string, string | null> = {}) {
  return {
    ASSETS: {
      async fetch(req: Request) {
        if (status !== 200) {
          return new Response('Not found', { status });
        }
        const hdrs: Record<string, string> = {
          'Content-Type': 'audio/mpeg',
          'Cache-Control': 'public, max-age=604800',
          'X-Content-Type-Options': 'nosniff',
          ETag: '"demo-etag"',
          'Last-Modified': 'Tue, 15 Dec 2026 12:00:00 GMT',
        };
        for (const [k, v] of Object.entries(extraHeaders)) {
          if (v === null) delete hdrs[k];
          else hdrs[k] = v;
        }
        return new Response(req.method === 'HEAD' ? null : PAYLOAD, {
          status: 200,
          headers: hdrs,
        });
      },
    },
  };
}

test('parseByteRange handles valid, open-ended, suffix, and invalid byte ranges', () => {
  assert.deepEqual(parseByteRange('bytes=0-1', 10), { kind: 'range', start: 0, end: 1 });
  assert.deepEqual(parseByteRange('BYTES=0-1', 10), { kind: 'range', start: 0, end: 1 });
  assert.deepEqual(parseByteRange('Bytes=4-', 10), { kind: 'range', start: 4, end: 9 });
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

  // Unsatisfiable range returns 416 with Content-Range: bytes */total and non-cacheable headers
  const res416 = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', { headers: { Range: 'bytes=50-60' } }),
    env
  );
  assert.equal(res416.status, 416);
  assert.equal(res416.headers.get('Content-Range'), 'bytes */10');
  assert.equal(res416.headers.get('Cache-Control'), 'no-store');
  assert.equal(res416.headers.get('ETag'), null);
  assert.equal(res416.headers.get('Content-Type'), null);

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

  // Weak ETag in If-Range or response must fall back to full 200 OK (RFC 9110 §13.1.5)
  const resWeakReq = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1', 'If-Range': 'W/"demo-etag"' },
    }),
    env
  );
  assert.equal(resWeakReq.status, 200);

  const resWeakAsset = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1', 'If-Range': '"demo-etag"' },
    }),
    makeEnv(200, { ETag: 'W/"demo-etag"' })
  );
  assert.equal(resWeakAsset.status, 200);

  // Missing ETag with ETag-form If-Range must fall back to 200 OK
  const resMissingEtag = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1', 'If-Range': '"demo-etag"' },
    }),
    makeEnv(200, { ETag: null })
  );
  assert.equal(resMissingEtag.status, 200);

  // Matching HTTP-date If-Range returns 206; mismatched date returns 200
  const resDateMatch = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1', 'If-Range': 'Tue, 15 Dec 2026 12:00:00 GMT' },
    }),
    env
  );
  assert.equal(resDateMatch.status, 206);

  const resDateMismatch = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1', 'If-Range': 'Mon, 14 Dec 2026 12:00:00 GMT' },
    }),
    env
  );
  assert.equal(resDateMismatch.status, 200);

  // Multi-range fallback strips Content-Encoding when serving decoded arrayBuffer
  const resMulti = await worker.fetch(
    new Request('https://varrovox.com/assets/demo-passage.mp3', {
      headers: { Range: 'bytes=0-1, 4-5' },
    }),
    makeEnv(200, { 'Content-Encoding': 'gzip' })
  );
  assert.equal(resMulti.status, 200);
  assert.equal(resMulti.headers.get('Content-Encoding'), null);
});
