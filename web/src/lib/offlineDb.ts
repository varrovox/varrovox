import type { AlignmentFile, AnnotationRow, BookDetail, BookSummary, ServerMeta } from './api';

const DEFAULT_DB_NAME = 'varrovox_offline_v1';
const USER_DB_PREFIX = 'varrovox_offline_v2_';
const DB_VERSION = 1;

export function normalizeOfflineUserId(userId: string | null | undefined): string {
  return (userId || 'default').trim().toLowerCase() || 'default';
}

export function offlineDbNameForUser(userId: string | null | undefined): string {
  const norm = normalizeOfflineUserId(userId);
  return norm === 'default' ? DEFAULT_DB_NAME : `${USER_DB_PREFIX}${encodeURIComponent(norm)}`;
}

export interface OfflineAudioEntry {
  fname: string;
  bytes: number;
  content_type: string;
  last_modified?: string;
  downloaded_at: string;
}

export interface OfflineBookRecord {
  slug: string;
  user_id: string;
  detail: BookDetail;
  alignment: AlignmentFile | null;
  annotations: AnnotationRow[];
  has_epub: boolean;
  epub_bytes: number;
  has_cover: boolean;
  cover_bytes: number;
  audio_files: Record<string, OfflineAudioEntry>;
  total_bytes: number;
  status: 'downloading' | 'complete' | 'partial';
  expected_audio_count: number;
  saved_at: string;
  updated_at: string;
  rendered_chapters_at_save: number;
  total_duration_ms_at_save: number;
  voice_at_save: string;
  lang_at_save: string;
  speed_at_save: number;
}

export interface OfflineBlobRecord {
  key: string;
  slug: string;
  kind: 'epub' | 'cover' | 'audio';
  blob: Blob;
  bytes: number;
  content_type: string;
}

export type SyncOp =
  | {
      id: string; // `progress:${user_id}:${slug}`
      kind: 'progress';
      user_id: string;
      slug: string;
      chapter_file: string;
      sentence_id: string;
      position_ms: number;
      finished?: boolean;
      finished_at?: string;
      updated_at: string;
      created_at: string;
    }
  | {
      id: string; // `progress:${user_id}:${slug}`
      kind: 'progress_reset';
      user_id: string;
      slug: string;
      created_at: string;
    }
  | {
      id: string;
      kind: 'annotation_create';
      user_id: string;
      slug: string;
      local_id: string;
      payload: {
        kind: 'highlight' | 'bookmark' | 'pronunciation_flag';
        chapter_file: string;
        sentence_id: string;
        quote_text: string;
        note?: string;
        color?: string;
      };
      created_at: string;
    }
  | {
      id: string;
      kind: 'annotation_update';
      user_id: string;
      slug: string;
      annotation_id: string;
      patch: { note?: string; color?: string; resolved?: boolean };
      created_at: string;
    }
  | {
      id: string;
      kind: 'annotation_delete';
      user_id: string;
      slug: string;
      annotation_id: string;
      created_at: string;
    };

export interface MetaCacheEntry {
  key: 'server_meta' | 'books_snapshot';
  value: ServerMeta | BookSummary[];
  updated_at: string;
}

export function epubBlobKey(slug: string): string {
  return `epub:${slug}`;
}

export function coverBlobKey(slug: string): string {
  return `cover:${slug}`;
}

export function audioBlobKey(slug: string, fname: string): string {
  return `audio:${slug}:${fname}`;
}

let activeDbUser = 'default';
let dbDetached = false;
let dbPromise: Promise<IDBDatabase> | null = null;

export function getOfflineDbUser(): string {
  return activeDbUser;
}

export function isOfflineDbDetached(): boolean {
  return dbDetached;
}

/** Synchronously mark offline IndexedDB access locked before async handle cleanup runs. */
export function markOfflineDbDetached(): void {
  dbDetached = true;
}

/**
 * Detach and close the active IndexedDB handle without deleting stored records so an
 * expired session on a shared device cannot read or delete the previous user's offline data.
 */
export async function detachOfflineDbSession(): Promise<void> {
  dbDetached = true;
  const prev = dbPromise;
  dbPromise = null;
  if (prev) {
    try {
      const db = await prev;
      db.close();
    } catch {
      // ignore failed previous open
    }
  }
}

/**
 * Switch the active IndexedDB database to the specified user so multi-user
 * households sharing one browser/tablet never mix offline books, annotations,
 * cached server metadata, or pending sync ops.
 */
export async function setOfflineDbUser(userId: string | null | undefined): Promise<void> {
  const norm = normalizeOfflineUserId(userId);
  if (!dbDetached && norm === activeDbUser) return;
  const prev = dbPromise;
  dbPromise = null;
  activeDbUser = norm;
  dbDetached = false;
  if (prev) {
    try {
      const db = await prev;
      db.close();
    } catch {
      // ignore failed previous open
    }
  }
}

export function isIndexedDBAvailable(): boolean {
  return typeof indexedDB !== 'undefined';
}

function openDB(): Promise<IDBDatabase> {
  if (!isIndexedDBAvailable()) {
    return Promise.reject(new Error('Offline storage (IndexedDB) is not available in this browser'));
  }
  if (dbDetached) {
    return Promise.reject(new Error('Offline storage is locked while signed out'));
  }
  if (dbPromise) return dbPromise;
  const expectedUser = activeDbUser;
  const dbName = offlineDbNameForUser(expectedUser);
  const p = new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(dbName, DB_VERSION);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains('books')) {
        db.createObjectStore('books', { keyPath: 'slug' });
      }
      if (!db.objectStoreNames.contains('blobs')) {
        const store = db.createObjectStore('blobs', { keyPath: 'key' });
        store.createIndex('by_slug', 'slug', { unique: false });
      }
      if (!db.objectStoreNames.contains('sync_queue')) {
        const store = db.createObjectStore('sync_queue', { keyPath: 'id' });
        store.createIndex('by_slug', 'slug', { unique: false });
      }
      if (!db.objectStoreNames.contains('meta_cache')) {
        db.createObjectStore('meta_cache', { keyPath: 'key' });
      }
    };
    req.onsuccess = () => {
      const db = req.result;
      if (dbDetached) {
        db.close();
        if (dbPromise === p) dbPromise = null;
        reject(new Error('Offline storage is locked while signed out'));
        return;
      }
      if (activeDbUser !== expectedUser) {
        db.close();
        resolve(openDB());
        return;
      }
      db.onversionchange = () => {
        db.close();
        if (dbPromise === p) dbPromise = null;
      };
      resolve(db);
    };
    req.onerror = () => {
      if (dbPromise === p) dbPromise = null;
      reject(req.error || new Error('Failed to open offline database'));
    };
  });
  dbPromise = p;
  return p;
}

function reqPromise<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error || new Error('IndexedDB request failed'));
  });
}

function txDone(tx: IDBTransaction): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error || new Error('IndexedDB transaction failed'));
    tx.onabort = () => reject(tx.error || new Error('IndexedDB transaction aborted'));
  });
}

export async function idbListBooks(): Promise<OfflineBookRecord[]> {
  const db = await openDB();
  const tx = db.transaction('books', 'readonly');
  return reqPromise(tx.objectStore('books').getAll());
}

export async function idbGetBook(slug: string): Promise<OfflineBookRecord | null> {
  const db = await openDB();
  const tx = db.transaction('books', 'readonly');
  const res = await reqPromise(tx.objectStore('books').get(slug));
  return res || null;
}

export async function idbPutBook(rec: OfflineBookRecord): Promise<void> {
  const db = await openDB();
  const tx = db.transaction('books', 'readwrite');
  tx.objectStore('books').put(rec);
  await txDone(tx);
}

/**
 * Atomic read-modify-write of one book row, in a single transaction. `fn` gets the stored
 * row (or null) and returns the row to store, or null to leave the store untouched. It must
 * be synchronous. Use this instead of idbGetBook + idbPutBook whenever another writer (the
 * reader saving progress, a background download) may touch the same row in between.
 */
export async function idbUpdateBook(
  slug: string,
  fn: (cur: OfflineBookRecord | null) => OfflineBookRecord | null
): Promise<OfflineBookRecord | null> {
  const db = await openDB();
  return new Promise<OfflineBookRecord | null>((resolve, reject) => {
    const tx = db.transaction('books', 'readwrite');
    const store = tx.objectStore('books');
    let next: OfflineBookRecord | null = null;
    let failure: unknown = null;
    const req = store.get(slug);
    req.onsuccess = () => {
      try {
        next = fn(req.result || null);
        if (next) store.put(next);
      } catch (e) {
        failure = e;
        tx.abort();
      }
    };
    tx.oncomplete = () => resolve(next);
    tx.onerror = () => reject(failure || tx.error || new Error('IndexedDB transaction failed'));
    tx.onabort = () => reject(failure || tx.error || new Error('IndexedDB transaction aborted'));
  });
}

export async function idbPutBlob(rec: OfflineBlobRecord): Promise<void> {
  const db = await openDB();
  const tx = db.transaction('blobs', 'readwrite');
  tx.objectStore('blobs').put(rec);
  await txDone(tx);
}

export async function idbHasBlob(key: string): Promise<boolean> {
  const db = await openDB();
  const tx = db.transaction('blobs', 'readonly');
  const count = await reqPromise(tx.objectStore('blobs').count(key));
  return count > 0;
}

export async function idbGetBlob(key: string): Promise<Blob | null> {
  const db = await openDB();
  const tx = db.transaction('blobs', 'readonly');
  const rec = (await reqPromise(tx.objectStore('blobs').get(key))) as OfflineBlobRecord | undefined;
  if (!rec || !(rec.blob instanceof Blob)) return null;
  if (rec.content_type && rec.blob.type !== rec.content_type) {
    return rec.blob.slice(0, rec.blob.size, rec.content_type);
  }
  return rec.blob;
}

export async function idbDeleteBlob(key: string): Promise<void> {
  const db = await openDB();
  const tx = db.transaction('blobs', 'readwrite');
  tx.objectStore('blobs').delete(key);
  await txDone(tx);
}

export async function idbDeleteBookAndBlobs(slug: string): Promise<void> {
  const db = await openDB();
  const tx = db.transaction(['books', 'blobs'], 'readwrite');
  tx.objectStore('books').delete(slug);
  const blobStore = tx.objectStore('blobs');
  const index = blobStore.index('by_slug');
  const keys = await reqPromise(index.getAllKeys(IDBKeyRange.only(slug)));
  for (const k of keys) {
    blobStore.delete(k);
  }
  await txDone(tx);
}

export async function idbListSyncOps(): Promise<SyncOp[]> {
  const db = await openDB();
  const tx = db.transaction('sync_queue', 'readonly');
  const items = (await reqPromise(tx.objectStore('sync_queue').getAll())) as SyncOp[];
  items.sort((a, b) => a.created_at.localeCompare(b.created_at));
  return items;
}

export async function idbPutSyncOp(op: SyncOp): Promise<void> {
  const db = await openDB();
  const tx = db.transaction('sync_queue', 'readwrite');
  tx.objectStore('sync_queue').put(op);
  await txDone(tx);
}

export async function idbDeleteSyncOp(id: string): Promise<void> {
  const db = await openDB();
  const tx = db.transaction('sync_queue', 'readwrite');
  tx.objectStore('sync_queue').delete(id);
  await txDone(tx);
}

/**
 * Atomically delete a sync op only if it has not been replaced by a newer write
 * (identified by its `created_at` stamp) while the network request was in flight.
 */
export async function idbDeleteSyncOpIfUnchanged(id: string, expectedCreatedAt: string): Promise<boolean> {
  const db = await openDB();
  return new Promise<boolean>((resolve, reject) => {
    const tx = db.transaction('sync_queue', 'readwrite');
    const store = tx.objectStore('sync_queue');
    let deleted = false;
    const req = store.get(id);
    req.onsuccess = () => {
      const cur = req.result as SyncOp | undefined;
      if (cur && cur.created_at === expectedCreatedAt) {
        store.delete(id);
        deleted = true;
      }
    };
    tx.oncomplete = () => resolve(deleted);
    tx.onerror = () => reject(tx.error || new Error('IndexedDB transaction failed'));
    tx.onabort = () => reject(tx.error || new Error('IndexedDB transaction aborted'));
  });
}

/**
 * Atomic read-modify-write for a single sync queue entry (e.g. merging consecutive
 * offline annotation edits so updating `color` after `note` keeps both).
 */
export async function idbUpdateSyncOp(
  id: string,
  fn: (cur: SyncOp | null) => SyncOp | null
): Promise<SyncOp | null> {
  const db = await openDB();
  return new Promise<SyncOp | null>((resolve, reject) => {
    const tx = db.transaction('sync_queue', 'readwrite');
    const store = tx.objectStore('sync_queue');
    let next: SyncOp | null = null;
    let failure: unknown = null;
    const req = store.get(id);
    req.onsuccess = () => {
      try {
        next = fn((req.result as SyncOp | undefined) || null);
        if (next) store.put(next);
      } catch (e) {
        failure = e;
        tx.abort();
      }
    };
    tx.oncomplete = () => resolve(next);
    tx.onerror = () => reject(failure || tx.error || new Error('IndexedDB transaction failed'));
    tx.onabort = () => reject(failure || tx.error || new Error('IndexedDB transaction aborted'));
  });
}

export async function idbGetMetaCache<T>(key: MetaCacheEntry['key']): Promise<T | null> {
  const db = await openDB();
  const tx = db.transaction('meta_cache', 'readonly');
  const entry = (await reqPromise(tx.objectStore('meta_cache').get(key))) as MetaCacheEntry | undefined;
  return entry ? (entry.value as T) : null;
}

export async function idbPutMetaCache(key: MetaCacheEntry['key'], value: ServerMeta | BookSummary[]): Promise<void> {
  const db = await openDB();
  const tx = db.transaction('meta_cache', 'readwrite');
  const entry: MetaCacheEntry = { key, value, updated_at: new Date().toISOString() };
  tx.objectStore('meta_cache').put(entry);
  await txDone(tx);
}

export async function idbClearCurrentUserDatabase(): Promise<void> {
  const db = await openDB();
  const tx = db.transaction(['books', 'blobs', 'sync_queue', 'meta_cache'], 'readwrite');
  tx.objectStore('books').clear();
  tx.objectStore('blobs').clear();
  tx.objectStore('sync_queue').clear();
  tx.objectStore('meta_cache').clear();
  await txDone(tx);
}
