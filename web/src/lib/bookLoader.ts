import {
  api,
  isNetworkError,
  type AlignmentFile,
  type AnnotationRow,
  type BookDetail,
} from './api';
import { covers } from './covers.svelte';
import { fmtBytes } from './format';
import { offline } from './offline.svelte';
import type { OfflineBookRecord } from './offlineDb';

const RAW_NETWORK_ERR_RE =
  /^(?:failed to fetch|load failed|networkerror\b|network request failed|network unavailable)/i;

export interface OfflineFirstBookResult {
  cancelled: boolean;
  fromOffline: boolean;
  localRec: OfflineBookRecord | null;
  localAudioFiles: Set<string>;
  detail: BookDetail | null;
  alignment: AlignmentFile | null;
  annotations: AnnotationRow[];
}

export async function loadBookOfflineFirst(
  slug: string,
  opts: {
    includeAlignment?: boolean;
    allowMissingAlignment?: boolean;
    includeAnnotations?: boolean;
    syncCache?: boolean;
    isCancelled?: () => boolean;
  } = {}
): Promise<OfflineFirstBookResult> {
  const cancelled = (): OfflineFirstBookResult => ({
    cancelled: true,
    fromOffline: false,
    localRec: null,
    localAudioFiles: new Set(),
    detail: null,
    alignment: null,
    annotations: [],
  });

  await offline.init();
  if (opts.isCancelled?.()) return cancelled();

  let localRec = await offline.getBookRecord(slug);
  if (opts.isCancelled?.()) return cancelled();

  let localAudioFiles = new Set(Object.keys(localRec?.audio_files || {}));
  if (localRec?.has_cover) {
    covers.ensureOffline(slug, { eager: true });
  }

  if (!offline.isOffline) {
    try {
      // Confirm live signed-in user identity before flushing queued offline edits or
      // merging server metadata into IndexedDB (prevents cross-user contamination on shared devices).
      const userVerified = await offline.verifyCurrentUser();
      if (opts.isCancelled?.()) return cancelled();
      if (userVerified) {
        localRec = await offline.getBookRecord(slug);
        if (opts.isCancelled?.()) return cancelled();
        localAudioFiles = new Set(Object.keys(localRec?.audio_files || {}));
        await offline.flushSyncQueue({ slug }).catch(() => {});
        if (opts.isCancelled?.()) return cancelled();
      }

      const detailPromise = api.getBook(slug);
      const annotationsPromise = opts.includeAnnotations
        ? api.listAnnotations(slug).then((r) => r.annotations || [])
        : Promise.resolve(localRec?.annotations || []);
      const alignmentPromise = opts.includeAlignment
        ? api.getAlignment(slug).catch((e) => {
            if (!opts.allowMissingAlignment || isNetworkError(e)) throw e;
            return null;
          })
        : Promise.resolve<AlignmentFile | null>(null);

      const [detail, annotations, alignment] = await Promise.all([
        detailPromise,
        annotationsPromise,
        alignmentPromise,
      ]);
      if (opts.isCancelled?.()) return cancelled();

      offline.setServerReachable(true);
      if (userVerified && localRec && opts.syncCache) {
        await offline.syncCachedBookMetadata(slug, detail, alignment, annotations);
      }

      return {
        cancelled: false,
        fromOffline: false,
        localRec,
        localAudioFiles,
        detail,
        alignment,
        annotations,
      };
    } catch (e) {
      if (opts.isCancelled?.()) return cancelled();
      if (!isNetworkError(e)) throw e;
      offline.setServerReachable(false);
    }
  }

  return {
    cancelled: false,
    fromOffline: true,
    localRec,
    localAudioFiles,
    detail: localRec?.detail ?? null,
    alignment: localRec?.alignment ?? null,
    annotations: localRec?.annotations ?? [],
  };
}

function formatOfflineSaveError(e: unknown): string {
  const rawMsg = e instanceof Error ? e.message.trim() : '';
  if (isNetworkError(e) || RAW_NETWORK_ERR_RE.test(rawMsg)) {
    return 'Couldn’t save for offline. Check your connection and try again.';
  }
  return rawMsg || 'Offline save failed';
}

export async function saveBookOfflineWithFeedback(
  slug: string,
  opts: {
    forceRefresh?: boolean;
    notify?: (msg: string, isErr?: boolean) => void;
    suppressNotify?: boolean | (() => boolean);
    isCancelled?: () => boolean;
  } = {}
): Promise<{
  record: OfflineBookRecord | null;
  localAudioFiles: Set<string> | null;
  error?: string;
}> {
  const isSuppressed = () =>
    typeof opts.suppressNotify === 'function' ? opts.suppressNotify() : Boolean(opts.suppressNotify);
  try {
    const rec = await offline.saveBookOffline(slug, { forceRefresh: opts.forceRefresh });
    if (opts.isCancelled?.()) {
      return { record: null, localAudioFiles: null };
    }
    if (rec) {
      if (rec.has_cover) {
        if (opts.forceRefresh) covers.invalidate(slug);
        covers.ensureOffline(slug, { eager: true });
      }
      if (!isSuppressed()) {
        opts.notify?.(`Saved offline (${fmtBytes(rec.total_bytes)})`);
      }
      return { record: rec, localAudioFiles: new Set(Object.keys(rec.audio_files || {})) };
    }
    if (!isSuppressed()) {
      opts.notify?.('Offline download cancelled');
    }
    return { record: null, localAudioFiles: null };
  } catch (e) {
    if (opts.isCancelled?.()) {
      return { record: null, localAudioFiles: null };
    }
    const msg = formatOfflineSaveError(e);
    if (!isSuppressed()) {
      opts.notify?.(msg, true);
    }
    return { record: null, localAudioFiles: null, error: msg };
  }
}

export async function removeBookOfflineWithFeedback(
  slug: string,
  opts: {
    notify?: (msg: string, isErr?: boolean) => void;
    isCancelled?: () => boolean;
  } = {}
): Promise<boolean> {
  try {
    await offline.removeBookOffline(slug);
    covers.invalidate(slug);
    if (opts.isCancelled?.()) return false;
    opts.notify?.('Removed offline copy from this device');
    return true;
  } catch (e) {
    if (!opts.isCancelled?.()) {
      opts.notify?.(e instanceof Error && e.message ? e.message : 'Could not remove offline copy', true);
    }
    return false;
  }
}
