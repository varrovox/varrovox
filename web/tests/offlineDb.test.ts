import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

// Minimal synchronous-microtask in-memory IndexedDB shim supporting multiple
// named databases so offlineDb.ts atomic helpers and per-user DB isolation can
// be unit-tested in Node with zero dependencies.
function installFakeIndexedDB() {
  const databases = new Map<string, Map<string, { keyPath: string; rows: Map<string, any> }>>();

  function makeReq<T>(resultFn: () => T) {
    const req: any = { result: undefined, error: null, onsuccess: null, onerror: null };
    queueMicrotask(() => {
      try {
        req.result = resultFn();
        req.onsuccess?.();
      } catch (err) {
        req.error = err;
        req.onerror?.();
      }
    });
    return req;
  }

  function getOrCreateDB(name: string) {
    let stores = databases.get(name);
    if (!stores) {
      stores = new Map();
      databases.set(name, stores);
    }
    const dbStores = stores;
    return {
      name,
      objectStoreNames: {
        contains: (storeName: string) => dbStores.has(storeName),
      },
      createObjectStore: (storeName: string, opts: { keyPath: string }) => {
        const store = { keyPath: opts.keyPath, rows: new Map<string, any>() };
        dbStores.set(storeName, store);
        return { createIndex: () => ({}) };
      },
      close: () => {},
      onversionchange: null,
      transaction: (names: string | string[]) => {
        const nameList = Array.isArray(names) ? names : [names];
        let aborted = false;
        let pending = 0;
        let finishScheduled = false;
        const tx: any = {
          error: null,
          oncomplete: null,
          onerror: null,
          onabort: null,
          abort: () => {
            aborted = true;
            queueMicrotask(() => tx.onabort?.());
          },
          objectStore: (storeName: string) => {
            if (!nameList.includes(storeName)) throw new Error(`Unknown store in tx: ${storeName}`);
            const s = dbStores.get(storeName)!;
            const scheduleComplete = () => {
              if (finishScheduled) return;
              finishScheduled = true;
              queueMicrotask(() => {
                queueMicrotask(() => {
                  if (!aborted && pending === 0) tx.oncomplete?.();
                });
              });
            };
            return {
              get: (key: string) => {
                pending++;
                const req: any = { result: undefined, error: null, onsuccess: null, onerror: null };
                queueMicrotask(() => {
                  const v = s.rows.get(key);
                  req.result = v === undefined ? undefined : structuredClone(v);
                  pending--;
                  if (!aborted) req.onsuccess?.();
                  scheduleComplete();
                });
                return req;
              },
              getAll: () => {
                const req = makeReq(() => Array.from(s.rows.values()).map((v) => structuredClone(v)));
                scheduleComplete();
                return req;
              },
              put: (val: any) => {
                s.rows.set(val[s.keyPath], structuredClone(val));
                scheduleComplete();
              },
              delete: (key: string) => {
                s.rows.delete(key);
                scheduleComplete();
              },
              count: (key: string) => {
                const req = makeReq(() => (s.rows.has(key) ? 1 : 0));
                scheduleComplete();
                return req;
              },
            };
          },
        };
        return tx;
      },
    };
  }

  (globalThis as any).indexedDB = {
    open: (name: string) => {
      const db = getOrCreateDB(name);
      const req: any = { result: db, error: null, onupgradeneeded: null, onsuccess: null, onerror: null };
      queueMicrotask(() => {
        req.onupgradeneeded?.();
        req.onsuccess?.();
      });
      return req;
    },
  };
  return {
    clearStores() {
      for (const stores of databases.values()) {
        for (const s of stores.values()) {
          s.rows.clear();
        }
      }
    },
  };
}

const fakeIdb = installFakeIndexedDB();

const {
  idbDeleteSyncOpIfUnchanged,
  idbGetBook,
  idbGetMetaCache,
  idbListBooks,
  idbListSyncOps,
  idbPutBook,
  idbPutMetaCache,
  idbPutSyncOp,
  idbUpdateBook,
  idbUpdateSyncOp,
  offlineDbNameForUser,
  setOfflineDbUser,
} = await import('../src/lib/offlineDb.ts');

beforeEach(async () => {
  await setOfflineDbUser('default');
  fakeIdb.clearStores();
});

test('idbUpdateBook performs atomic read-modify-write', async () => {
  await idbPutBook({
    slug: 'demo',
    user_id: 'u1',
    detail: { summary: { slug: 'demo', title: 'Old' } } as any,
    alignment: null,
    annotations: [],
    has_epub: true,
    epub_bytes: 100,
    has_cover: false,
    cover_bytes: 0,
    audio_files: {},
    total_bytes: 100,
    status: 'complete',
    expected_audio_count: 1,
    saved_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    rendered_chapters_at_save: 1,
    total_duration_ms_at_save: 1000,
    voice_at_save: 'bm_lewis',
    lang_at_save: 'b',
    speed_at_save: 1.0,
  });

  const updated = await idbUpdateBook('demo', (cur) => {
    assert.ok(cur);
    return { ...cur, total_bytes: 250 };
  });
  assert.equal(updated?.total_bytes, 250);
  const stored = await idbGetBook('demo');
  assert.equal(stored?.total_bytes, 250);

  // Returning null leaves existing row untouched
  const untouched = await idbUpdateBook('demo', () => null);
  assert.equal(untouched, null);
  assert.equal((await idbGetBook('demo'))?.total_bytes, 250);

  // Throwing inside updater aborts the transaction and leaves stored row intact
  await assert.rejects(
    () =>
      idbUpdateBook('demo', () => {
        throw new Error('updater failed');
      }),
    /updater failed/
  );
  assert.equal((await idbGetBook('demo'))?.total_bytes, 250);
});

test('idbDeleteSyncOpIfUnchanged skips delete when a newer write superseded the op mid-flight', async () => {
  const id = 'progress:u1:demo';
  await idbPutSyncOp({
    id,
    kind: 'progress',
    user_id: 'u1',
    slug: 'demo',
    chapter_file: '01.md',
    sentence_id: 'p001-s0001',
    position_ms: 1000,
    updated_at: '2026-05-01T00:00:01Z',
    created_at: '2026-05-01T00:00:01Z',
  });

  // Simulate user advancing further while first sync request was in flight
  await idbPutSyncOp({
    id,
    kind: 'progress',
    user_id: 'u1',
    slug: 'demo',
    chapter_file: '01.md',
    sentence_id: 'p001-s0005',
    position_ms: 8500,
    updated_at: '2026-05-01T00:00:09Z',
    created_at: '2026-05-01T00:00:09Z',
  });

  // Old flush must NOT delete the newer queued progress op
  const deletedOld = await idbDeleteSyncOpIfUnchanged(id, '2026-05-01T00:00:01Z');
  assert.equal(deletedOld, false);
  const remaining = await idbListSyncOps();
  assert.equal(remaining.length, 1);
  assert.equal(remaining[0].kind, 'progress');
  if (remaining[0].kind === 'progress') {
    assert.equal(remaining[0].position_ms, 8500);
  }

  // Flushing the current stamp succeeds and deletes it
  const deletedCur = await idbDeleteSyncOpIfUnchanged(id, '2026-05-01T00:00:09Z');
  assert.equal(deletedCur, true);
  assert.equal((await idbListSyncOps()).length, 0);
});

test('idbUpdateSyncOp merges consecutive offline annotation patch fields', async () => {
  const id = 'ann-update:u1:demo:ann-1';
  await idbUpdateSyncOp(id, (cur) => ({
    id,
    kind: 'annotation_update',
    user_id: 'u1',
    slug: 'demo',
    annotation_id: 'ann-1',
    patch: { ...(cur && cur.kind === 'annotation_update' ? cur.patch : {}), note: 'Great passage' },
    created_at: '2026-05-01T00:00:01Z',
  }));

  await idbUpdateSyncOp(id, (cur) => ({
    id,
    kind: 'annotation_update',
    user_id: 'u1',
    slug: 'demo',
    annotation_id: 'ann-1',
    patch: { ...(cur && cur.kind === 'annotation_update' ? cur.patch : {}), color: 'green' },
    created_at: '2026-05-01T00:00:02Z',
  }));

  const ops = await idbListSyncOps();
  assert.equal(ops.length, 1);
  assert.equal(ops[0].kind, 'annotation_update');
  if (ops[0].kind === 'annotation_update') {
    assert.deepEqual(ops[0].patch, { note: 'Great passage', color: 'green' });
  }
});

test('setOfflineDbUser partitions books, sync ops, and server_meta across users', async () => {
  assert.equal(offlineDbNameForUser('default'), 'varrovox_offline_v1');
  assert.equal(offlineDbNameForUser('Parent@Example.com'), 'varrovox_offline_v2_parent%40example.com');

  await setOfflineDbUser('parent@example.com');
  await idbPutBook({
    slug: 'adult-book',
    user_id: 'parent@example.com',
    detail: { summary: { slug: 'adult-book', title: 'Private Book' } } as any,
    alignment: null,
    annotations: [{ id: 'a1', note: 'private note' } as any],
    has_epub: true,
    epub_bytes: 100,
    has_cover: false,
    cover_bytes: 0,
    audio_files: {},
    total_bytes: 100,
    status: 'complete',
    expected_audio_count: 1,
    saved_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    rendered_chapters_at_save: 1,
    total_duration_ms_at_save: 1000,
    voice_at_save: 'bm_lewis',
    lang_at_save: 'b',
    speed_at_save: 1.0,
  });
  await idbPutMetaCache('server_meta', { is_admin: true, current_user: { id: 'parent@example.com' } } as any);

  // Switching to a restricted kid user on the same device must isolate all cached data.
  await setOfflineDbUser('kid@example.com');
  assert.equal(await idbGetBook('adult-book'), null);
  assert.deepEqual(await idbListBooks(), []);
  assert.equal(await idbGetMetaCache('server_meta'), null);

  // Switching back restores the parent's offline partition intact.
  await setOfflineDbUser('parent@example.com');
  const restored = await idbGetBook('adult-book');
  assert.equal(restored?.slug, 'adult-book');
  assert.equal((await idbGetMetaCache<any>('server_meta'))?.is_admin, true);
});
