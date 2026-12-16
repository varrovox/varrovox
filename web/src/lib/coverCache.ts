import { BoundedCache } from './navMemory.ts';

const MAX_LOADED_COVERS = 300;
const loadedCoverUrls = new BoundedCache<string, true>(MAX_LOADED_COVERS);

function isCacheableCoverUrl(src?: string | null): src is string {
  if (!src) return false;
  // blob: URLs are ephemeral object URLs managed by CoverStore and revoked on offline removal or invalidation.
  return !src.startsWith('blob:');
}

/**
 * True when this cover URL has already finished loading in the current browser session.
 */
function isCoverLoaded(src?: string | null): boolean {
  if (!isCacheableCoverUrl(src)) return false;
  return loadedCoverUrls.get(src) === true;
}

/**
 * Record a cover URL as loaded so remounted library screens can paint it from the
 * browser's cache immediately without lazy-load deferral or async-decode flashes.
 */
export function markCoverLoaded(src?: string | null): void {
  if (!isCacheableCoverUrl(src)) return;
  loadedCoverUrls.set(src, true);
}

/**
 * Remove a cover URL from the loaded set (e.g. if an image subsequently fails to load).
 */
export function evictLoadedCover(src?: string | null): void {
  if (!src) return;
  loadedCoverUrls.delete(src);
}

/**
 * Choose img `loading` and `decoding` attributes: newly seen covers stay lazy + async,
 * while already-loaded immutable covers mount eager + sync so Back navigation paints
 * without blank placeholder flashes.
 */
export function coverImageAttrs(
  src?: string | null,
  requestedLoading: 'lazy' | 'eager' = 'lazy'
): { loading: 'lazy' | 'eager'; decoding: 'sync' | 'async' } {
  if (isCoverLoaded(src)) {
    return { loading: 'eager', decoding: 'sync' };
  }
  return { loading: requestedLoading, decoding: 'async' };
}
