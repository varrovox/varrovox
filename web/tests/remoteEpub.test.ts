import test from 'node:test';
import assert from 'node:assert/strict';

import { createRemoteEPUBLoader, type EPUBManifest } from '../src/lib/remoteEpub.ts';

test('createRemoteEPUBLoader encodes slug, entry path, and optional version in request URLs', async () => {
  const urls: string[] = [];
  const fakeFetch: typeof fetch = async (input) => {
    urls.push(String(input));
    return new Response('<html/>', { status: 200 });
  };

  const versioned = createRemoteEPUBLoader(
    'yearning for god',
    { version: 'abc-123', sizes: { 'OPS/chap 17.xml': 7 }, inline: {} },
    { fetchFn: fakeFetch }
  );
  await versioned.loadText('OPS/chap 17.xml');

  const unversioned = createRemoteEPUBLoader(
    'demo',
    { version: '', sizes: { 'OPS/ch1.xhtml': 7 }, inline: {} },
    { fetchFn: fakeFetch }
  );
  await unversioned.loadText('OPS/ch1.xhtml');

  assert.deepEqual(urls, [
    '/api/books/yearning%20for%20god/epub/file?path=OPS%2Fchap+17.xml&v=abc-123',
    '/api/books/demo/epub/file?path=OPS%2Fch1.xhtml',
  ]);
});

test('createRemoteEPUBLoader serves inline XML and absent files with zero fetches', async () => {
  const calls: string[] = [];
  const fakeFetch: typeof fetch = async (input) => {
    calls.push(String(input));
    throw new Error('unexpected network call');
  };

  const manifest: EPUBManifest = {
    version: 'v1',
    sizes: {
      'META-INF/container.xml': 42,
      'OPS/db.opf': 120,
      'OPS/chap_17.xml': 9874,
    },
    inline: {
      'META-INF/container.xml': '<container/>',
      'OPS/db.opf': '<package/>',
    },
  };

  const loader = createRemoteEPUBLoader('my-book', manifest, { fetchFn: fakeFetch });
  assert.equal(loader.getSize('OPS/chap_17.xml'), 9874);
  assert.equal(loader.getSize('META-INF/encryption.xml'), 0);

  assert.equal(await loader.loadText('META-INF/container.xml'), '<container/>');
  assert.equal(await loader.loadText('OPS/db.opf'), '<package/>');
  assert.equal(await loader.loadText('META-INF/encryption.xml'), null);
  assert.equal(await loader.loadBlob('META-INF/com.apple.ibooks.display-options.xml'), null);

  const inlineBlob = await loader.loadBlob('OPS/db.opf');
  assert.ok(inlineBlob);
  assert.equal(await inlineBlob.text(), '<package/>');
  assert.equal(calls.length, 0);
});

test('createRemoteEPUBLoader fetches chapters & images lazily, caches text, and deduplicates inflight calls', async () => {
  const calls: string[] = [];
  const fakeFetch: typeof fetch = async (input) => {
    const url = String(input);
    calls.push(url);
    if (url.includes('chap_17.xml')) {
      return new Response('<html>Chapter 17</html>', { status: 200 });
    }
    if (url.includes('28.jpg')) {
      return new Response(new Uint8Array([1, 2, 3, 4]), { status: 200 });
    }
    if (url.includes('missing.xml')) {
      return new Response('not found', { status: 404 });
    }
    return new Response('boom', { status: 500 });
  };

  const manifest: EPUBManifest = {
    version: 'v42',
    sizes: {
      'OPS/chap_17.xml': 23,
      'OPS/images/28.jpg': 4,
      'OPS/missing.xml': 10,
      'OPS/broken.xml': 10,
    },
    inline: {},
  };

  const loader = createRemoteEPUBLoader('my-book', manifest, { fetchFn: fakeFetch });

  // Concurrent text reads deduplicate into one fetch and populate the text cache.
  const [t1, t2] = await Promise.all([loader.loadText('OPS/chap_17.xml'), loader.loadText('OPS/chap_17.xml')]);
  assert.equal(t1, '<html>Chapter 17</html>');
  assert.equal(t2, '<html>Chapter 17</html>');
  assert.equal(await loader.loadText('OPS/chap_17.xml'), '<html>Chapter 17</html>');
  assert.equal(calls.length, 1);

  // Concurrent blob reads deduplicate into one fetch.
  const [b1, b2] = await Promise.all([loader.loadBlob('OPS/images/28.jpg'), loader.loadBlob('OPS/images/28.jpg')]);
  assert.ok(b1 && b2);
  assert.deepEqual(Array.from(new Uint8Array(await b1.arrayBuffer())), [1, 2, 3, 4]);
  assert.equal(calls.length, 2);

  // 404 returns null; 500 rejects with a clear error.
  assert.equal(await loader.loadText('OPS/missing.xml'), null);
  await assert.rejects(() => loader.loadText('OPS/broken.xml'), /HTTP 500/);
});

test('createRemoteEPUBLoader strips BOM and pre-prolog whitespace for WebKit XML while keeping non-XML indentation', async () => {
  const fakeFetch: typeof fetch = async () =>
    new Response('  \n<?xml version="1.0"?><html/>', { status: 200 });

  const manifest: EPUBManifest = {
    version: 'v1',
    sizes: {
      'OEBPS/9781434000316.opf': 64,
      'OEBPS/toc.ncx': 48,
      'OEBPS/ch1.xhtml': 32,
      'OEBPS/styles.css': 32,
    },
    inline: {
      'OEBPS/9781434000316.opf': '\uFEFF<?xml version="1.0" encoding="UTF-8"?><package/>',
      'OEBPS/toc.ncx': '\uFEFF\uFEFF\r\n<?xml version="1.0"?><ncx/>',
      'OEBPS/styles.css': '\uFEFF  .titlepage { display: block; }',
    },
  };

  const loader = createRemoteEPUBLoader('pride-and-prejudice', manifest, { fetchFn: fakeFetch });
  assert.equal(
    await loader.loadText('OEBPS/9781434000316.opf'),
    '<?xml version="1.0" encoding="UTF-8"?><package/>'
  );
  assert.equal(await loader.loadText('OEBPS/toc.ncx'), '<?xml version="1.0"?><ncx/>');
  assert.equal(await loader.loadText('OEBPS/ch1.xhtml'), '<?xml version="1.0"?><html/>');
  assert.equal(await loader.loadText('OEBPS/styles.css'), '  .titlepage { display: block; }');

  const opfBlob = await loader.loadBlob('OEBPS/9781434000316.opf');
  assert.ok(opfBlob);
  assert.equal(await opfBlob.text(), '<?xml version="1.0" encoding="UTF-8"?><package/>');
});

test('createRemoteEPUBLoader rejects HTTP 200 text/html auth-proxy login pages with 401 without caching', async () => {
  let calls = 0;
  const fakeFetch: typeof fetch = async () => {
    calls++;
    return new Response('<!doctype html><html>Sign in</html>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  };
  const manifest: EPUBManifest = {
    version: 'v1',
    sizes: { 'OEBPS/ch1.xhtml': 100, 'OEBPS/img.jpg': 200 },
    inline: {},
  };
  const loader = createRemoteEPUBLoader('demo', manifest, { fetchFn: fakeFetch });
  await assert.rejects(() => loader.loadText('OEBPS/ch1.xhtml'), (err: any) => err?.status === 401);
  await assert.rejects(() => loader.loadBlob('OEBPS/img.jpg'), (err: any) => err?.status === 401);
  // Confirm failed HTML response was not cached as valid chapter text.
  await assert.rejects(() => loader.loadText('OEBPS/ch1.xhtml'), (err: any) => err?.status === 401);
  assert.equal(calls, 3);
});
